package sqlite

import (
	"bytes"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/parf/ai-agent-bus/internal/ports"
	"github.com/parf/ai-agent-bus/internal/protocol"
	"github.com/parf/ai-agent-bus/internal/version"
)

func open(t *testing.T) (*Store, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "bus.db")
	s, err := Open(path, true)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s, path
}

// A database that is not there is not made unless asked for: a daemon that
// silently started an empty node would look healthy with everything gone.
func TestMissingDatabaseIsNotCreatedUnasked(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bus.db")
	if _, err := Open(path, false); !errors.Is(err, ErrMissing) {
		t.Fatalf("got %v", err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("a refused open left a database behind")
	}
}

func TestDatabaseIsPrivate(t *testing.T) {
	_, path := open(t)
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", st.Mode().Perm())
	}
}

func TestCommitThenLoad(t *testing.T) {
	s, path := open(t)
	owner := "admin@h"
	user := protocol.User{ID: 7, Name: "admin@h", Status: "active", Email: "a@example.com"}
	rec := protocol.Record{ID: 9, Name: "svc@h", Kind: protocol.KindAgent, Owner: "admin@h", Allow: []string{"@ops"}}
	group := protocol.Record{ID: 10, Name: "@ops", Kind: protocol.KindGroup, Owner: "admin@h", Allow: []string{"admin@h"}}
	nextRec, nextUser := uint32(11), uint32(8)
	if err := s.Commit(ports.Change{
		NextRecordID: &nextRec, NextUserID: &nextUser,
		Owner:    &owner,
		Accounts: map[string]string{"parf": "admin@h"},
		Users:    map[string]*protocol.User{user.Name: &user},
		Records:  map[string]*protocol.Record{rec.Name: &rec, group.Name: &group},
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveQueues([]ports.Queue{{Name: "svc@h", In: 3, Out: 1, Dropped: 1, Messages: []protocol.Envelope{{ID: "m1", Body: "one"}, {ID: "m2", Body: "two"}}}}, nil, true); err != nil {
		t.Fatal(err)
	}
	s.Close()
	s2, err := Open(path, false)
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	snap, err := s2.Load()
	if err != nil {
		t.Fatal(err)
	}
	if !snap.OwnerEstablished || snap.Owner != owner || !snap.AccountsEstablished || len(snap.Accounts) != 1 || !snap.Clean {
		t.Fatalf("meta %+v", snap)
	}
	if len(snap.Users) != 1 || snap.Users[0].Email != "a@example.com" || snap.Users[0].ID != 7 {
		t.Fatalf("users %+v", snap.Users)
	}
	// A Group is a record: its membership is its allow list, stored as one.
	byName := map[string]protocol.Record{}
	for _, r := range snap.Records {
		byName[r.Name] = r
	}
	if r := byName["svc@h"]; len(snap.Records) != 2 || r.Allow[0] != "@ops" || r.ID != 9 {
		t.Fatalf("records %+v", snap.Records)
	}
	if g := byName["@ops"]; g.Kind != protocol.KindGroup || len(g.Allow) != 1 || g.Allow[0] != "admin@h" || g.ID != 10 {
		t.Fatalf("group %+v", g)
	}
	if snap.NextRecordID != 11 || snap.NextUserID != 8 {
		t.Fatalf("high-water marks %d %d", snap.NextRecordID, snap.NextUserID)
	}
	if len(snap.Queues) != 1 || snap.Queues[0].In != 3 || len(snap.Queues[0].Messages) != 2 || snap.Queues[0].Messages[1].ID != "m2" {
		t.Fatalf("queues %+v", snap.Queues)
	}
}

// Removing a record in one change removes its queue in the same change.
func TestDropQueueGoesWithTheRecord(t *testing.T) {
	s, _ := open(t)
	rec := protocol.Record{ID: 1, Name: "svc@h", Kind: protocol.KindAgent, Owner: "admin@h"}
	if err := s.Commit(ports.Change{Records: map[string]*protocol.Record{rec.Name: &rec}}); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveQueues([]ports.Queue{{Name: "svc@h", In: 1, Messages: []protocol.Envelope{{ID: "m"}}}}, nil, false); err != nil {
		t.Fatal(err)
	}
	if err := s.Commit(ports.Change{Records: map[string]*protocol.Record{rec.Name: nil}, DropQueues: []string{"svc@h"}}); err != nil {
		t.Fatal(err)
	}
	snap, err := s.Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.Records) != 0 || len(snap.Queues) != 0 {
		t.Fatalf("left %+v", snap)
	}
}

// A commit that fails part-way leaves nothing of itself behind.
func TestFailedCommitWritesNothing(t *testing.T) {
	s, _ := open(t)
	good := protocol.Record{ID: 1, Name: "a@h", Kind: protocol.KindAgent, Owner: "admin@h"}
	// The queue drop runs after the record statement, so the refusal fails
	// the transaction with the record already written inside it.
	if _, err := s.db.Exec(`CREATE TRIGGER refuse BEFORE DELETE ON messages BEGIN SELECT RAISE(ABORT, 'refused'); END`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`INSERT INTO queues (name, in_count, out_count, dropped, expired) VALUES ('q@h', 1, 0, 0, 0); INSERT INTO messages (queue, seq, body) VALUES ('q@h', 0, '{}')`); err != nil {
		t.Fatal(err)
	}
	err := s.Commit(ports.Change{
		Records:    map[string]*protocol.Record{good.Name: &good},
		DropQueues: []string{"q@h"},
	})
	if err == nil {
		t.Fatal("the commit should have failed")
	}
	snap, err := s.Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.Records) != 0 {
		t.Fatal("a failed commit kept part of itself")
	}
}

func TestCredentials(t *testing.T) {
	s, _ := open(t)
	tok := s.Tokens()
	pair := ports.CredentialPair{UserID: 3, AgentID: 7}
	if err := tok.Put(ports.Credential{Name: "#a@h", Current: "c", Previous: "p", CredentialPair: pair}); err != nil {
		t.Fatal(err)
	}
	if err := tok.Put(ports.Credential{Name: "b@h", Current: "d", CredentialPair: ports.CredentialPair{UserID: 4}}); err != nil {
		t.Fatal(err)
	}
	used := time.Date(2026, 9, 22, 12, 0, 0, 0, time.UTC)
	// A last use read under another token is not written: the row was
	// forgotten and issued anew since (J109).
	if err := tok.Touch(map[string]ports.LastUse{"#a@h": {Current: "c", At: used}, "b@h": {Current: "stale", At: used}}); err != nil {
		t.Fatal(err)
	}
	got, err := tok.Load()
	if err != nil || len(got) != 2 || got[0].Name != "#a@h" || got[0].Previous != "p" || got[0].CredentialPair != pair || !got[0].Used.Equal(used) {
		t.Fatalf("%+v %v", got, err)
	}
	if !got[1].Used.IsZero() {
		t.Fatalf("a last use read under another token was written: %+v", got[1])
	}
	// One row at a time: dropping one leaves the other.
	if err := tok.Drop("#a@h"); err != nil {
		t.Fatal(err)
	}
	if got, _ := tok.Load(); len(got) != 1 || got[0].Name != "b@h" {
		t.Fatalf("after a drop: %+v", got)
	}
}

// A transfer rebinds, and a removal deletes, credentials in the change's own
// transaction; a change that fails writes neither.
func TestCommitCarriesCredentials(t *testing.T) {
	s, _ := open(t)
	tok := s.Tokens()
	for _, n := range []string{"#moved@h", "#gone@h"} {
		if err := tok.Put(ports.Credential{Name: n, Current: n, CredentialPair: ports.CredentialPair{UserID: 1, AgentID: 2}}); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Commit(ports.Change{Credentials: map[string]*ports.CredentialPair{
		"#moved@h": {UserID: 9, AgentID: 2}, "#gone@h": nil,
	}}); err != nil {
		t.Fatal(err)
	}
	got, _ := tok.Load()
	if len(got) != 1 || got[0].Name != "#moved@h" || got[0].UserID != 9 {
		t.Fatalf("after the commit: %+v", got)
	}
	// The queue drop runs after the credential statement, so a refusal there
	// fails the transaction with the rebind already applied inside it.
	if _, err := s.db.Exec(`CREATE TRIGGER refuse BEFORE DELETE ON messages BEGIN SELECT RAISE(ABORT, 'refused'); END`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`INSERT INTO messages (queue, seq, body) VALUES ('q@h', 0, '{}')`); err != nil {
		t.Fatal(err)
	}
	if err := s.Commit(ports.Change{
		Credentials: map[string]*ports.CredentialPair{"#moved@h": {UserID: 5, AgentID: 2}},
		DropQueues:  []string{"q@h"},
	}); err == nil {
		t.Fatal("the commit should have failed")
	}
	if got, _ := tok.Load(); got[0].UserID != 9 {
		t.Fatalf("a failed commit rebound a credential: %+v", got)
	}
}

func TestRetiredSchemaFourRefusedWithoutMigration(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bus.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	for _, stmt := range schema4 {
		if _, err := db.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	db.Close()
	if st, err := Open(path, false); err == nil {
		st.Close()
		t.Fatal("retired schema 4 was accepted")
	}
	db, err = sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var version int
	if err := db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil || version != 4 {
		t.Fatalf("refusal changed schema: %d %v", version, err)
	}
	var body string
	if err := db.QueryRow(`SELECT body FROM messages WHERE queue = 'svc@h'`).Scan(&body); err != nil || body != `{"id":"m1","body":"kept"}` {
		t.Fatalf("refusal changed data: %q %v", body, err)
	}
}

// A state a newer release wrote, met after a downgrade, is refused by its
// format number and this release's name, and left as that release wrote it
// (docs/administration.md#state-format).
func TestANewerStateFormatIsRefusedAndKept(t *testing.T) {
	s, path := open(t)
	if _, err := s.db.Exec(`INSERT INTO meta (key, value) VALUES ('newer', 'kept')`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(fmt.Sprintf(`PRAGMA user_version = %d`, schema+1)); err != nil {
		t.Fatal(err)
	}
	s.Close()
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	want := fmt.Sprintf("state %s is format %d; this agent-bus %s reads format %d: run a newer agent-bus, or restore the backup taken before the upgrade", path, schema+1, version.String, schema)
	if st, err := Open(path, false); err == nil || err.Error() != want {
		if st != nil {
			st.Close()
		}
		t.Fatalf("got  %v\nwant %s", err, want)
	}
	// Not a byte of the file is written: an older release never writes into
	// a later one's state.
	if after, err := os.ReadFile(path); err != nil || !bytes.Equal(after, before) {
		t.Fatalf("refusal wrote into the state: %d bytes, then %d (%v)", len(before), len(after), err)
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var found int
	if err := db.QueryRow(`PRAGMA user_version`).Scan(&found); err != nil || found != schema+1 {
		t.Fatalf("refusal changed the format: %d %v", found, err)
	}
	var v string
	if err := db.QueryRow(`SELECT value FROM meta WHERE key = 'newer'`).Scan(&v); err != nil || v != "kept" {
		t.Fatalf("refusal changed data: %q %v", v, err)
	}
}

// A newer release that stopped uncleanly leaves its write-ahead log beside
// the file, holding the format change itself. The refusal reads the format
// through the log and leaves both files as they were: closing a connection
// that could write would checkpoint the log into the file.
func TestANewerStateWithItsLogIsRefusedAndKept(t *testing.T) {
	s, path := open(t)
	s.Close()
	db, err := sql.Open("sqlite", path+"?_pragma=locking_mode(EXCLUSIVE)&_pragma=journal_mode(WAL)&_pragma=wal_autocheckpoint(0)")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(fmt.Sprintf(`INSERT INTO meta (key, value) VALUES ('newer', 'logged'); PRAGMA user_version = %d`, schema+1)); err != nil {
		t.Fatal(err)
	}
	// Copied while still open: the copy is that release's unclean stop.
	stopped := filepath.Join(t.TempDir(), "bus.db")
	for _, suffix := range []string{"", "-wal"} {
		raw, err := os.ReadFile(path + suffix)
		if err != nil {
			t.Fatal(err)
		}
		if suffix == "-wal" && len(raw) == 0 {
			t.Fatal("the newer release left no log to keep")
		}
		if err := os.WriteFile(stopped+suffix, raw, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	db.Close()
	before := map[string][]byte{}
	for _, suffix := range []string{"", "-wal"} {
		before[suffix], _ = os.ReadFile(stopped + suffix)
	}
	want := fmt.Sprintf("state %s is format %d; this agent-bus %s reads format %d: run a newer agent-bus, or restore the backup taken before the upgrade", stopped, schema+1, version.String, schema)
	if st, err := Open(stopped, false); err == nil || err.Error() != want {
		if st != nil {
			st.Close()
		}
		t.Fatalf("got  %v\nwant %s", err, want)
	}
	for _, suffix := range []string{"", "-wal"} {
		if after, err := os.ReadFile(stopped + suffix); err != nil || !bytes.Equal(after, before[suffix]) {
			t.Fatalf("refusal wrote into bus.db%s: %d bytes, then %d (%v)", suffix, len(before[suffix]), len(after), err)
		}
	}
}

// An older format other than the one converted on open is named, not read.
func TestAnOlderStateFormatIsRefused(t *testing.T) {
	s, path := open(t)
	if _, err := s.db.Exec(`PRAGMA user_version = 10`); err != nil {
		t.Fatal(err)
	}
	s.Close()
	want := fmt.Sprintf("state %s is format 10; this agent-bus %s reads format %d and does not convert an older one", path, version.String, schema)
	if _, err := Open(path, false); err == nil || err.Error() != want {
		t.Fatalf("got  %v\nwant %s", err, want)
	}
}

func TestDamagedDatabaseIsRefused(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bus.db")
	if err := os.WriteFile(path, []byte("this is not a database, it is a file somebody wrote"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(path, false); err == nil {
		t.Fatal("a damaged database opened")
	}
}

// A second daemon on the same database cannot serve. Checked across
// processes, because the lock is the operating system's.
func TestSecondOpenerIsRefused(t *testing.T) {
	if os.Getenv("SQLITE_HOLDER") != "" {
		s, err := Open(os.Getenv("SQLITE_HOLDER"), false)
		if err != nil {
			os.Exit(3)
		}
		os.Stdout.WriteString("held\n")
		var b [1]byte
		os.Stdin.Read(b[:])
		s.Close()
		os.Exit(0)
	}
	s, path := open(t)
	s.Close()
	holder := exec.Command(os.Args[0], "-test.run", "^TestSecondOpenerIsRefused$")
	holder.Env = append(os.Environ(), "SQLITE_HOLDER="+path)
	stdin, _ := holder.StdinPipe()
	stdout, _ := holder.StdoutPipe()
	if err := holder.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { stdin.Close(); holder.Wait() }()
	var buf [5]byte
	if _, err := stdout.Read(buf[:]); err != nil || string(buf[:4]) != "held" {
		t.Fatalf("holder did not take the database: %q %v", buf, err)
	}
	if second, err := Open(path, false); err == nil {
		second.Close()
		t.Fatal("a second opener got the database while the first held it")
	} else if want := fmt.Sprintf("database %s is in use by another daemon: ", path); !strings.HasPrefix(err.Error(), want) {
		t.Fatalf("refused for the wrong reason: %v", err)
	}
	stdin.Close()
	holder.Wait()
	// Released on close: the next start gets it.
	third, err := Open(path, false)
	if err != nil {
		t.Fatalf("a released database stayed locked: %v", err)
	}
	third.Close()
}

// schema4 is the layout 0.8.11 and earlier wrote, verbatim.
var schema4 = []string{
	`CREATE TABLE meta (key TEXT PRIMARY KEY, value TEXT NOT NULL)`,
	`CREATE TABLE users (name TEXT PRIMARY KEY, id INTEGER NOT NULL UNIQUE, body TEXT NOT NULL)`,
	`CREATE TABLE records (name TEXT PRIMARY KEY, id INTEGER NOT NULL UNIQUE, kind TEXT NOT NULL, body TEXT NOT NULL)`,
	`CREATE TABLE accounts (account TEXT PRIMARY KEY, principal TEXT NOT NULL)`,
	`CREATE TABLE queues (name TEXT PRIMARY KEY, in_count INTEGER NOT NULL, out_count INTEGER NOT NULL, dropped INTEGER NOT NULL, expired INTEGER NOT NULL)`,
	`CREATE TABLE messages (queue TEXT NOT NULL, seq INTEGER NOT NULL, body TEXT NOT NULL, PRIMARY KEY (queue, seq))`,
	`CREATE TABLE credentials (name TEXT PRIMARY KEY, current TEXT NOT NULL, previous TEXT NOT NULL, issued TEXT NOT NULL, used TEXT NOT NULL DEFAULT '', user_id INTEGER NOT NULL DEFAULT 0, agent_id INTEGER NOT NULL DEFAULT 0)`,
	`INSERT INTO meta (key, value) VALUES ('owner', 'admin@h'), ('clean', '1')`,
	`INSERT INTO users (name, id, body) VALUES ('admin@h', 1, '{"name":"admin@h","status":"active"}')`,
	`INSERT INTO records (name, id, kind, body) VALUES ('svc@h', 2, 'agent', '{"name":"svc@h","kind":"agent","owner":"admin@h"}')`,
	`INSERT INTO queues (name, in_count, out_count, dropped, expired) VALUES ('svc@h', 5, 4, 0, 1)`,
	`INSERT INTO messages (queue, seq, body) VALUES ('svc@h', 0, '{"id":"m1","body":"kept"}')`,
	`INSERT INTO credentials (name, current, previous, issued) VALUES ('admin@h', 'hash', '', '')`,
	`PRAGMA user_version = 4`,
}

// Retired database layouts are refused without conversion.
func TestSchemaFourIsRefused(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bus.db")
	old, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	for _, stmt := range schema4 {
		if _, err := old.Exec(stmt); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	old.Close()
	if s, err := Open(path, false); err == nil {
		s.Close()
		t.Fatal("retired schema was accepted")
	}
}

// Retired database layouts are refused without conversion.
func TestOldSchemasAreRefused(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bus.db")
	old, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	for _, stmt := range schema4 {
		if _, err := old.Exec(stmt); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	old.Close()
	if s, err := Open(path, false); err == nil {
		s.Close()
		t.Fatal("retired schema was accepted")
	}
}

func TestActivityDaysAreKeptByDateAndName(t *testing.T) {
	s, _ := open(t)
	day := func(d int, n string, b ...byte) ports.ActivityDay {
		return ports.ActivityDay{Date: d, Name: n, Slots: b}
	}
	if err := s.SaveActivityDays([]ports.ActivityDay{day(260922, "a", 1), day(260923, "a", 2), day(260924, "a", 3), day(260924, "", 4), day(260924, "b", 5)}); err != nil {
		t.Fatal(err)
	}
	// Written again whole: the new bytes replace the old.
	if err := s.SaveActivityDays([]ports.ActivityDay{day(260924, "a", 7)}); err != nil {
		t.Fatal(err)
	}
	got, err := s.ActivityDays(260923, 260924, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := []ports.ActivityDay{day(260923, "a", 2), day(260924, "", 4), day(260924, "a", 7), day(260924, "b", 5)}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("range 260923–260924:\n got  %v\n want %v", got, want)
	}
	// An empty day removes its row.
	if err := s.SaveActivityDays([]ports.ActivityDay{day(260924, "b")}); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.ActivityDays(260924, 260924, nil); len(got) != 2 {
		t.Fatalf("after the empty write: %v", got)
	}
	if err := s.PruneActivity(260923); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.ActivityDays(0, 999999, nil); len(got) != 3 || got[0].Date != 260923 {
		t.Fatalf("after pruning before 260923: %v", got)
	}
	// Removing the name's queue removes its history in the same commit.
	if err := s.Commit(ports.Change{DropQueues: []string{"a"}}); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.ActivityDays(0, 999999, nil); len(got) != 1 || got[0].Name != "" {
		t.Fatalf("after removing a: %v", got)
	}
}

// A path holding ?, # and % is the database's name and nothing else: the
// file at that path is the database, private, and no other file appears
// (issues/done/2026-10/2026-10-17.md#C4).
func TestAPathIsANameNotAQuery(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "a?mode=rwc&x=1%41#b.db")
	s, err := Open(path, true)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Commit(ports.Change{Records: map[string]*protocol.Record{"a@h": record("a@h", 1)}}); err != nil {
		t.Fatal(err)
	}
	s.Close()
	fi, err := os.Stat(path)
	if err != nil || fi.Size() == 0 || fi.Mode().Perm() != 0o600 {
		t.Fatalf("the database is not the private file at its path: %v %v", fi, err)
	}
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if !strings.HasPrefix(e.Name(), filepath.Base(path)) {
			t.Fatalf("a file %q appeared beside the database", e.Name())
		}
	}
	again, err := Open(path, false)
	if err != nil {
		t.Fatal(err)
	}
	defer again.Close()
	if snap, err := again.Load(); err != nil || len(snap.Records) != 1 {
		t.Fatalf("the reopened database: %d records, %v", len(snap.Records), err)
	}
}

// An empty file an interrupted create left behind is that create's to
// finish: -create makes the schema in it, and without -create the refusal
// says it is empty. A file holding anything is never taken for one
// (issues/done/2026-10/2026-10-17.md#C3).
func TestAnEmptyDatabaseFileIsFinishedByCreate(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bus.db")
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(path, false); err == nil || !strings.Contains(err.Error(), "is empty") {
		t.Fatalf("an empty file without -create: %v", err)
	}
	s, err := Open(path, true)
	if err != nil {
		t.Fatalf("an empty file with -create: %v", err)
	}
	s.Close()
	s, err = Open(path, false)
	if err != nil {
		t.Fatalf("the finished file reopened: %v", err)
	}
	s.Close()

	other := filepath.Join(t.TempDir(), "other.db")
	db, err := sql.Open("sqlite", other)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE theirs (x INTEGER)`); err != nil {
		t.Fatal(err)
	}
	db.Close()
	if _, err := Open(other, true); err == nil || !strings.Contains(err.Error(), "is format 0;") {
		t.Fatalf("a database holding a table of its own, with -create: %v", err)
	}
}
