// Package sqlite is the default durable store: registry records, users,
// groups, the daemon Owner, the local-account map, credentials and queue
// state, in one SQLite database behind the store ports
// (docs/constitution.md#persistence-and-loading).
//
// It takes SQLite's exclusive lock when it opens and keeps it for as long as
// it is open, so a second daemon pointed at the same file cannot serve. A
// missing database is created only when asked for; an unreadable, damaged or
// incompatible one is an error, never an empty node.
package sqlite

import (
	"bytes"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/parf/ai-agent-bus/internal/jsonshape"
	"github.com/parf/ai-agent-bus/internal/ports"
	"github.com/parf/ai-agent-bus/internal/protocol"
	"github.com/parf/ai-agent-bus/internal/version"

	_ "modernc.org/sqlite"
)

// schema is the state format: the only database layout this daemon reads and
// writes, kept in SQLite's user_version.
const schema = 13

var tables = []string{
	`CREATE TABLE meta (key TEXT PRIMARY KEY, value TEXT NOT NULL)`,
	`CREATE TABLE users (name TEXT PRIMARY KEY, id INTEGER NOT NULL UNIQUE, body TEXT NOT NULL)`,
	`CREATE TABLE records (name TEXT PRIMARY KEY, id INTEGER NOT NULL UNIQUE, kind TEXT NOT NULL, body TEXT NOT NULL, owner_id INTEGER NOT NULL DEFAULT 0)`,
	`CREATE TABLE accounts (account TEXT PRIMARY KEY, principal TEXT NOT NULL)`,
	`CREATE TABLE queues (name TEXT PRIMARY KEY, in_count INTEGER NOT NULL, out_count INTEGER NOT NULL, dropped INTEGER NOT NULL, expired INTEGER NOT NULL, activity BLOB NOT NULL DEFAULT x'')`,
	`CREATE TABLE messages (queue TEXT NOT NULL, seq INTEGER NOT NULL, body TEXT NOT NULL, PRIMARY KEY (queue, seq))`,
	`CREATE TABLE activity_days (day INTEGER NOT NULL, name TEXT NOT NULL, slots BLOB NOT NULL, PRIMARY KEY (day, name))`,
	`CREATE TABLE credentials (name TEXT PRIMARY KEY, current TEXT NOT NULL, previous TEXT NOT NULL, issued TEXT NOT NULL, used TEXT NOT NULL DEFAULT '', user_id INTEGER NOT NULL DEFAULT 0, agent_id INTEGER NOT NULL DEFAULT 0)`,
	`CREATE TABLE kv (record_id INTEGER NOT NULL, name TEXT NOT NULL, value BLOB NOT NULL, PRIMARY KEY (record_id, name)) WITHOUT ROWID`,
	`CREATE TABLE kv_int (record_id INTEGER NOT NULL, name TEXT NOT NULL, value INTEGER NOT NULL, PRIMARY KEY (record_id, name)) WITHOUT ROWID`,
	`CREATE TABLE kv_json (record_id INTEGER NOT NULL, name TEXT NOT NULL, value TEXT NOT NULL, PRIMARY KEY (record_id, name)) WITHOUT ROWID`,
	bigfilesTable,
	eventSubsTable,
	eventSubsIndex,
	eventLogsTable,
	eventAlertsTable,
}

func init() { tables = append(tables, scheduleTables...) }

// bigfilesTable is the bigfile index: one row per bigfile held in a file, the
// source of truth for which exist (Plans/R1.0-Release/bigfile.md#trust-and-durability).
const bigfilesTable = `CREATE TABLE bigfiles (record_id INTEGER NOT NULL, name TEXT NOT NULL, file TEXT NOT NULL, size INTEGER NOT NULL, sha256 TEXT NOT NULL, held TEXT NOT NULL, expires INTEGER NOT NULL, PRIMARY KEY (record_id, name)) WITHOUT ROWID`

// ErrMissing is a database that is not there and was not asked to be made.
var ErrMissing = errors.New("no database")

// Store is one open database, held exclusively.
type Store struct {
	eventMu     sync.Mutex
	eventIssues map[uint32]bool
	db          *sql.DB
	path        string
}

// Open opens the database at path, creating it only when create is set.
func Open(path string, create bool) (*Store, error) {
	fresh := false
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		if !create {
			return nil, fmt.Errorf("%w at %s: initialize it with agent-bus-setup, or start the daemon with --create", ErrMissing, path)
		}
		// Made here, empty and private, so SQLite never creates it with a
		// wider mode; its journal takes the same mode as the database.
		f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err != nil {
			return nil, err
		}
		f.Close()
		fresh = true
	} else if err != nil {
		return nil, err
	}
	// locking_mode comes first: set before WAL is entered, SQLite keeps the
	// lock for the life of the connection and needs no shared-memory file.
	// The path goes in as a URI path: a ?, # or % in it is part of the
	// name, never a query of SQLite's own or an escape.
	uri := (&url.URL{Scheme: "file", Opaque: url.PathEscape(path)}).String()
	// A newer format is refused on a read-only probe, before the daemon's own
	// connection opens: an older release never writes into state a later one
	// made, not even by checkpointing that release's write-ahead log on close.
	if !fresh {
		if err := refuseNewer(uri, path); err != nil {
			return nil, err
		}
	}
	dsn := uri +
		"?_pragma=locking_mode(EXCLUSIVE)" +
		"&_pragma=busy_timeout(0)" +
		"&_pragma=journal_mode(WAL)" +
		"&_pragma=synchronous(FULL)" +
		"&_txlock=immediate"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	// One connection: the exclusive lock belongs to a connection, and a
	// second one in the same pool would be refused by the first.
	db.SetMaxOpenConns(1)
	s := &Store{db: db, path: path}
	if err := s.claim(); err != nil {
		db.Close()
		return nil, err
	}
	// A file a create left empty — interrupted before its schema committed —
	// is that create's to finish, not a schema this daemon cannot read
	// (issues/done/2026-10/2026-10-17.md#C3).
	if !fresh {
		empty, err := s.empty()
		if err != nil {
			db.Close()
			return nil, err
		}
		if empty && !create {
			db.Close()
			return nil, fmt.Errorf("database %s is empty: initialize it with agent-bus-setup, or start the daemon with --create", path)
		}
		fresh = empty
	}
	if err := s.prepare(fresh); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

// empty says whether the database holds nothing at all: no schema version
// and no table.
func (s *Store) empty() (bool, error) {
	var version, tables int
	if err := s.db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil {
		return false, fmt.Errorf("database %s: %w", s.path, err)
	}
	if err := s.db.QueryRow(`SELECT count(*) FROM sqlite_master`).Scan(&tables); err != nil {
		return false, fmt.Errorf("database %s: %w", s.path, err)
	}
	return version == 0 && tables == 0, nil
}

// refuseNewer refuses a later release's state, met after a downgrade, by
// reading its format alone, and says which way out exists
// (docs/administration.md#state-format).
//
// The probe is its own read-only connection: one that cannot write cannot
// checkpoint a write-ahead log into the file either.
func refuseNewer(uri, path string) error {
	db, err := sql.Open("sqlite", uri+"?mode=ro&_pragma=busy_timeout(0)")
	if err != nil {
		return err
	}
	defer db.Close()
	var found int
	if err := db.QueryRow(`PRAGMA user_version`).Scan(&found); err != nil {
		if strings.Contains(err.Error(), "locked") || strings.Contains(err.Error(), "busy") {
			return fmt.Errorf("database %s is in use by another daemon: %w", path, err)
		}
		return fmt.Errorf("database %s: %w", path, err)
	}
	if found > schema {
		return fmt.Errorf("state %s is format %d; this agent-bus %s reads format %d: run a newer agent-bus, or restore the backup taken before the upgrade", path, found, version.String, schema)
	}
	return nil
}

// renameInactive is format 12 to 13: a record's `inactive` status becomes
// `down`, in one transaction with the format number. A User's status is
// another field and keeps `inactive`.
func (s *Store) renameInactive() error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`UPDATE records SET body = json_set(body, '$.status', 'down') WHERE json_extract(body, '$.status') = 'inactive'`); err != nil {
		return err
	}
	if _, err := tx.Exec(`PRAGMA user_version = 13`); err != nil {
		return err
	}
	return tx.Commit()
}

// claim takes the exclusive lock with a write, which in EXCLUSIVE locking
// mode is held until Close.
func (s *Store) claim() error {
	if _, err := s.db.Exec(`CREATE TABLE IF NOT EXISTS lock_claim (x INTEGER); DROP TABLE lock_claim`); err != nil {
		if strings.Contains(err.Error(), "locked") || strings.Contains(err.Error(), "busy") {
			return fmt.Errorf("database %s is in use by another daemon: %w", s.path, err)
		}
		return fmt.Errorf("database %s: %w", s.path, err)
	}
	return nil
}

func (s *Store) prepare(fresh bool) error {
	var found int
	if err := s.db.QueryRow(`PRAGMA user_version`).Scan(&found); err != nil {
		return fmt.Errorf("database %s: %w", s.path, err)
	}
	if fresh && found == 0 {
		tx, err := s.db.Begin()
		if err != nil {
			return err
		}
		defer tx.Rollback()
		for _, t := range tables {
			if _, err := tx.Exec(t); err != nil {
				return fmt.Errorf("create schema: %w", err)
			}
		}
		if _, err := tx.Exec(fmt.Sprintf(`PRAGMA user_version = %d`, schema)); err != nil {
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
		found = schema
	}
	// 1.0's schema 11 gains the schedule tables and nothing else changes
	// (Plans/R1.0-Release/cron-in-core.md#storage).
	if found == 11 {
		if err := s.addSchedules(); err != nil {
			return fmt.Errorf("database %s: add schedules: %w", s.path, err)
		}
		found = 12
	}
	// Schema 12 stores a record taken out of service as `inactive`; 13 calls
	// it `down`, beside `retired`, and refuses the old word
	// (Plans/R1.2/records.md#down-and-retired).
	if found == 12 {
		if err := s.renameInactive(); err != nil {
			return fmt.Errorf("database %s: rename inactive records to down: %w", s.path, err)
		}
		found = schema
	}
	if found != schema {
		return fmt.Errorf("state %s is format %d; this agent-bus %s reads format %d and does not convert an older one", s.path, found, version.String, schema)
	}
	var check string
	if err := s.db.QueryRow(`PRAGMA quick_check`).Scan(&check); err != nil {
		return fmt.Errorf("database %s: %w", s.path, err)
	}
	if check != "ok" {
		return fmt.Errorf("database %s failed its integrity check: %s", s.path, check)
	}
	return nil
}

// Close releases the database and its lock.
func (s *Store) Close() error { return s.db.Close() }

func meta(tx interface {
	QueryRow(string, ...any) *sql.Row
}, key string) (string, bool, error) {
	var v string
	err := tx.QueryRow(`SELECT value FROM meta WHERE key = ?`, key).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	return v, err == nil, err
}

func setMeta(tx *sql.Tx, key, value string) error {
	_, err := tx.Exec(`INSERT INTO meta (key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value`, key, value)
	return err
}

// Load reads the whole durable state.
func (s *Store) Load() (ports.Snapshot, error) {
	var snap ports.Snapshot
	tx, err := s.db.Begin()
	if err != nil {
		return snap, err
	}
	defer tx.Rollback()
	issues, err := eventIDIssues(tx)
	if err != nil {
		return snap, err
	}
	s.eventMu.Lock()
	s.eventIssues = issues
	s.eventMu.Unlock()
	for id := range issues {
		snap.EventIDIssues = append(snap.EventIDIssues, id)
	}
	if owner, has, err := meta(tx, "owner"); err != nil {
		return snap, err
	} else if has {
		snap.OwnerEstablished, snap.Owner = true, owner
	}
	if _, has, err := meta(tx, "accounts_established"); err != nil {
		return snap, err
	} else {
		snap.AccountsEstablished = has
	}
	if v, _, err := meta(tx, "clean"); err != nil {
		return snap, err
	} else {
		snap.Clean = v == "1"
	}
	if v, has, err := meta(tx, "at"); err != nil {
		return snap, err
	} else if has {
		snap.At, _ = time.Parse(time.RFC3339Nano, v)
	}
	if v, has, err := meta(tx, "activity"); err != nil {
		return snap, err
	} else if has {
		if snap.Activity, err = base64.StdEncoding.DecodeString(v); err != nil {
			return snap, fmt.Errorf("meta activity: %w", err)
		}
	}
	rows, err := tx.Query(`SELECT account, principal FROM accounts ORDER BY account`)
	if err != nil {
		return snap, err
	}
	for rows.Next() {
		var m protocol.AccountMapping
		if err := rows.Scan(&m.Account, &m.Principal); err != nil {
			rows.Close()
			return snap, err
		}
		snap.Accounts = append(snap.Accounts, m)
	}
	rows.Close()
	if err := eachIDBody(tx, `SELECT name, id, body FROM users ORDER BY name`, func(name string, id uint32, body []byte) error {
		var u protocol.User
		if err := jsonshape.Decode(bytes.NewReader(body), &u); err != nil {
			return fmt.Errorf("user %s: %w", name, err)
		}
		if u.Name != name {
			return fmt.Errorf("user %s: body name differs", name)
		}
		u.ID = id
		snap.Users = append(snap.Users, u)
		return nil
	}); err != nil {
		return snap, err
	}
	if err := eachIDBody(tx, `SELECT name, id, body FROM records ORDER BY name`, func(name string, id uint32, body []byte) error {
		var r protocol.Record
		if err := jsonshape.Decode(bytes.NewReader(body), &r); err != nil {
			return fmt.Errorf("record %s: %w", name, err)
		}
		if r.Name != name {
			return fmt.Errorf("record %s: body name differs", name)
		}
		r.ID = id
		snap.Records = append(snap.Records, r)
		return nil
	}); err != nil {
		return snap, err
	}
	owners, err := tx.Query(`SELECT name, owner_id FROM records`)
	if err != nil {
		return snap, err
	}
	ownerOf := map[string]uint32{}
	for owners.Next() {
		var name string
		var id int64
		if err := owners.Scan(&name, &id); err != nil {
			owners.Close()
			return snap, err
		}
		if id < 0 || id > math.MaxUint32 {
			owners.Close()
			return snap, fmt.Errorf("record %s: owner_id %d out of range", name, id)
		}
		ownerOf[name] = uint32(id)
	}
	owners.Close()
	for i := range snap.Records {
		snap.Records[i].OwnerID = ownerOf[snap.Records[i].Name]
	}
	for key, into := range map[string]*uint32{"next_record_id": &snap.NextRecordID, "next_user_id": &snap.NextUserID} {
		v, has, err := meta(tx, key)
		if err != nil {
			return snap, err
		}
		if has {
			n, err := strconv.ParseUint(v, 10, 32)
			if err != nil {
				return snap, fmt.Errorf("meta %s: %w", key, err)
			}
			*into = uint32(n)
		}
	}
	queues := map[string]*ports.Queue{}
	var order []string
	rows, err = tx.Query(`SELECT name, in_count, out_count, dropped, expired, activity FROM queues ORDER BY name`)
	if err != nil {
		return snap, err
	}
	for rows.Next() {
		q := &ports.Queue{}
		if err := rows.Scan(&q.Name, &q.In, &q.Out, &q.Dropped, &q.Expired, &q.Activity); err != nil {
			rows.Close()
			return snap, err
		}
		queues[q.Name] = q
		order = append(order, q.Name)
	}
	rows.Close()
	rows, err = tx.Query(`SELECT queue, body FROM messages ORDER BY queue, seq`)
	if err != nil {
		return snap, err
	}
	for rows.Next() {
		var name string
		var body []byte
		if err := rows.Scan(&name, &body); err != nil {
			rows.Close()
			return snap, err
		}
		q, known := queues[name]
		if !known {
			rows.Close()
			return snap, fmt.Errorf("messages stored for queue %s, which has no queue row", name)
		}
		var e protocol.Envelope
		if err := jsonshape.Decode(bytes.NewReader(body), &e); err != nil {
			rows.Close()
			return snap, fmt.Errorf("queue %s: %w", name, err)
		}
		q.Messages = append(q.Messages, e)
	}
	rows.Close()
	for _, name := range order {
		snap.Queues = append(snap.Queues, *queues[name])
	}
	return snap, tx.Commit()
}

func eachIDBody(tx *sql.Tx, query string, each func(string, uint32, []byte) error) error {
	rows, err := tx.Query(query)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var name string
		var id int64
		var body []byte
		if err := rows.Scan(&name, &id, &body); err != nil {
			return err
		}
		if id <= 0 || id > 1<<32-1 {
			return fmt.Errorf("%s has an id out of range: %d", name, id)
		}
		if err := each(name, uint32(id), body); err != nil {
			return err
		}
	}
	return rows.Err()
}

func eachBody(tx *sql.Tx, query string, each func(string, []byte) error) error {
	rows, err := tx.Query(query)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var name string
		var body []byte
		if err := rows.Scan(&name, &body); err != nil {
			return err
		}
		if err := each(name, body); err != nil {
			return err
		}
	}
	return rows.Err()
}

// Commit writes one management change as one transaction.
func (s *Store) Commit(c ports.Change) error {
	if c.Empty() {
		return nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if c.Owner != nil {
		if err := setMeta(tx, "owner", *c.Owner); err != nil {
			return err
		}
	}
	if c.Accounts != nil {
		if _, err := tx.Exec(`DELETE FROM accounts`); err != nil {
			return err
		}
		accounts := make([]string, 0, len(c.Accounts))
		for account := range c.Accounts {
			accounts = append(accounts, account)
		}
		sort.Strings(accounts)
		for _, account := range accounts {
			if _, err := tx.Exec(`INSERT INTO accounts (account, principal) VALUES (?, ?)`, account, c.Accounts[account]); err != nil {
				return err
			}
		}
		if err := setMeta(tx, "accounts_established", "1"); err != nil {
			return err
		}
	}
	for name, u := range c.Users {
		if u == nil {
			if _, err := tx.Exec(`DELETE FROM users WHERE name = ?`, name); err != nil {
				return err
			}
			// A removed User's subscriptions go with it: a name registered again
			// by somebody else is not the author of what the old one made.
			if _, err := tx.Exec(`DELETE FROM event_subs WHERE CASE WHEN json_valid(body) THEN json_extract(body, '$.created_by') END = ?`, name); err != nil {
				return err
			}
			continue
		}
		body, err := json.Marshal(u)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO users (name, id, body) VALUES (?, ?, ?) ON CONFLICT(name) DO UPDATE SET id = excluded.id, body = excluded.body`, name, u.ID, body); err != nil {
			return err
		}
	}
	for name, r := range c.Records {
		// A record's store goes with it, and a name stored again under a new
		// ID starts empty: the old ID's values are nobody's now.
		var keep uint32
		if r != nil {
			keep = r.ID
		}
		if err := dropKV(tx, name, keep); err != nil {
			return err
		}
		if err := dropEventSubs(tx, name, keep); err != nil {
			return err
		}
		if err := dropEventAlerts(tx, name, keep); err != nil {
			return err
		}
		if err := dropSchedules(tx, name, keep); err != nil {
			return err
		}
		if r == nil {
			if _, err := tx.Exec(`DELETE FROM records WHERE name = ?`, name); err != nil {
				return err
			}
			continue
		}
		body, err := json.Marshal(r)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO records (name, id, kind, body, owner_id) VALUES (?, ?, ?, ?, ?) ON CONFLICT(name) DO UPDATE SET id = excluded.id, kind = excluded.kind, body = excluded.body, owner_id = excluded.owner_id`, name, r.ID, r.Kind, body, r.OwnerID); err != nil {
			return err
		}
	}
	if c.NextRecordID != nil {
		if err := setMeta(tx, "next_record_id", strconv.FormatUint(uint64(*c.NextRecordID), 10)); err != nil {
			return err
		}
	}
	if c.NextUserID != nil {
		if err := setMeta(tx, "next_user_id", strconv.FormatUint(uint64(*c.NextUserID), 10)); err != nil {
			return err
		}
	}
	for name, p := range c.Credentials {
		if p == nil {
			if _, err := tx.Exec(`DELETE FROM credentials WHERE name = ?`, name); err != nil {
				return err
			}
		} else if _, err := tx.Exec(`UPDATE credentials SET user_id = ?, agent_id = ? WHERE name = ?`, p.UserID, p.AgentID, name); err != nil {
			return err
		}
	}
	for id, entries := range c.ImportKV {
		for _, table := range kvTables {
			if _, err := tx.Exec("DELETE FROM "+table+" WHERE record_id = ?", id); err != nil {
				return err
			}
		}
		for _, entry := range entries {
			table, err := kvTable(entry.Kind)
			if err != nil {
				return err
			}
			value := kvArg(entry.Kind, entry.Value)
			if _, err := tx.Exec("INSERT INTO "+table+" (record_id,name,value) VALUES (?,?,?)", id, entry.Name, value); err != nil {
				return err
			}
		}
	}
	for id, list := range c.ImportSchedules {
		for _, t := range []string{"schedules", "schedule_outcomes"} {
			if _, err := tx.Exec("DELETE FROM "+t+" WHERE record_id = ?", id); err != nil {
				return err
			}
		}
		for _, v := range list {
			v.Record = id
			body, err := json.Marshal(v)
			if err != nil {
				return err
			}
			if _, err := tx.Exec(`INSERT INTO schedules (id, record_id, once, enabled, next, in_flight, body) VALUES (?, ?, ?, ?, ?, ?, ?)`, v.ID, id, boolInt(v.Once), boolInt(v.Enabled), v.Next, v.InFlight, body); err != nil {
				return err
			}
		}
	}
	for _, credential := range c.ImportCredentials {
		if _, err := tx.Exec(`INSERT INTO credentials (name,current,previous,issued,used,user_id,agent_id) VALUES (?,?,?,?,?,?,?) ON CONFLICT(name) DO UPDATE SET current=excluded.current,previous=excluded.previous,issued=excluded.issued,used=excluded.used,user_id=excluded.user_id,agent_id=excluded.agent_id`, credential.Name, credential.Current, credential.Previous, formatTime(credential.Issued), formatTime(credential.Used), credential.UserID, credential.AgentID); err != nil {
			return err
		}
	}
	for _, name := range c.DropQueues {
		if _, err := tx.Exec(`DELETE FROM messages WHERE queue = ?`, name); err != nil {
			return err
		}
		if _, err := tx.Exec(`DELETE FROM queues WHERE name = ?`, name); err != nil {
			return err
		}
		// Its history goes with it: every stored reference to the name does.
		if _, err := tx.Exec(`DELETE FROM activity_days WHERE name = ?`, name); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// SaveQueues replaces the given queues' state, and the node's activity, as
// one batch.
func (s *Store) SaveQueues(qs []ports.Queue, activity []byte, clean bool) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, q := range qs {
		if _, err := tx.Exec(`DELETE FROM messages WHERE queue = ?`, q.Name); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO queues (name, in_count, out_count, dropped, expired, activity) VALUES (?, ?, ?, ?, ?, ?)
			ON CONFLICT(name) DO UPDATE SET in_count = excluded.in_count, out_count = excluded.out_count, dropped = excluded.dropped, expired = excluded.expired, activity = excluded.activity`,
			q.Name, q.In, q.Out, q.Dropped, q.Expired, blob(q.Activity)); err != nil {
			return err
		}
		for i, e := range q.Messages {
			body, err := json.Marshal(e)
			if err != nil {
				return err
			}
			if _, err := tx.Exec(`INSERT INTO messages (queue, seq, body) VALUES (?, ?, ?)`, q.Name, i, body); err != nil {
				return err
			}
		}
	}
	c := "0"
	if clean {
		c = "1"
	}
	if err := setMeta(tx, "clean", c); err != nil {
		return err
	}
	if activity != nil {
		if err := setMeta(tx, "activity", base64.StdEncoding.EncodeToString(activity)); err != nil {
			return err
		}
	}
	if err := setMeta(tx, "at", time.Now().UTC().Format(time.RFC3339Nano)); err != nil {
		return err
	}
	return tx.Commit()
}

// SaveActivityDays writes the given days whole, in one transaction.
func (s *Store) SaveActivityDays(days []ports.ActivityDay) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, d := range days {
		if len(d.Slots) == 0 {
			if _, err := tx.Exec(`DELETE FROM activity_days WHERE day = ? AND name = ?`, d.Date, d.Name); err != nil {
				return err
			}
			continue
		}
		if _, err := tx.Exec(`INSERT INTO activity_days (day, name, slots) VALUES (?, ?, ?)
			ON CONFLICT(day, name) DO UPDATE SET slots = excluded.slots`, d.Date, d.Name, d.Slots); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// ActivityDays reads every row from one date to another, both included, of
// the names given or of all of them.
func (s *Store) ActivityDays(from, to int, names []string) ([]ports.ActivityDay, error) {
	var out []ports.ActivityDay
	read := func(q string, args ...any) error {
		rows, err := s.db.Query(q, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var d ports.ActivityDay
			if err := rows.Scan(&d.Date, &d.Name, &d.Slots); err != nil {
				return err
			}
			out = append(out, d)
		}
		return rows.Err()
	}
	if names == nil {
		return out, read(`SELECT day, name, slots FROM activity_days WHERE day BETWEEN ? AND ? ORDER BY day, name`, from, to)
	}
	// In batches, under SQLite's bound-parameter limit.
	for len(names) > 0 {
		n := min(len(names), 500)
		args := []any{from, to}
		for _, name := range names[:n] {
			args = append(args, name)
		}
		q := `SELECT day, name, slots FROM activity_days WHERE day BETWEEN ? AND ? AND name IN (?` + strings.Repeat(",?", n-1) + `)`
		if err := read(q, args...); err != nil {
			return nil, err
		}
		names = names[n:]
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Date != out[j].Date {
			return out[i].Date < out[j].Date
		}
		return out[i].Name < out[j].Name
	})
	return out, nil
}

// PruneActivity drops the rows older than before.
func (s *Store) PruneActivity(before int) error {
	_, err := s.db.Exec(`DELETE FROM activity_days WHERE day < ?`, before)
	return err
}

// Tokens is the credential half of the same database, behind the token port.
func (s *Store) Tokens() ports.TokenStore { return tokens{s} }

type tokens struct{ s *Store }

func (t tokens) Load() ([]ports.Credential, error) {
	rows, err := t.s.db.Query(`SELECT name, current, previous, issued, used, user_id, agent_id FROM credentials ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ports.Credential
	for rows.Next() {
		var c ports.Credential
		var issued, used string
		if err := rows.Scan(&c.Name, &c.Current, &c.Previous, &issued, &used, &c.UserID, &c.AgentID); err != nil {
			return nil, err
		}
		if c.Issued, err = parseTime(issued); err != nil {
			return nil, fmt.Errorf("credential %s: %w", c.Name, err)
		}
		if c.Used, err = parseTime(used); err != nil {
			return nil, fmt.Errorf("credential %s: %w", c.Name, err)
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (t tokens) Put(c ports.Credential) error {
	_, err := t.s.db.Exec(`INSERT INTO credentials (name, current, previous, issued, used, user_id, agent_id) VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(name) DO UPDATE SET current = excluded.current, previous = excluded.previous, issued = excluded.issued,
		used = excluded.used, user_id = excluded.user_id, agent_id = excluded.agent_id`,
		c.Name, c.Current, c.Previous, formatTime(c.Issued), formatTime(c.Used), c.UserID, c.AgentID)
	return err
}

func (t tokens) Drop(name string) error {
	_, err := t.s.db.Exec(`DELETE FROM credentials WHERE name = ?`, name)
	return err
}

func (t tokens) Touch(used map[string]ports.LastUse) error {
	if len(used) == 0 {
		return nil
	}
	tx, err := t.s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for name, u := range used {
		if _, err := tx.Exec(`UPDATE credentials SET used = ? WHERE name = ? AND current = ?`, formatTime(u.At), name, u.Current); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// blob is never NULL, which the column refuses.
func blob(b []byte) []byte {
	if b == nil {
		return []byte{}
	}
	return b
}

func formatTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339Nano)
}

func parseTime(s string) (time.Time, error) {
	if s == "" {
		return time.Time{}, nil
	}
	return time.Parse(time.RFC3339Nano, s)
}
