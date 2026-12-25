package sqlite

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"sort"
	"strings"

	"github.com/parf/ai-agent-bus/internal/ports"
	"github.com/parf/ai-agent-bus/internal/protocol"
)

// BarePlan is one run of the bare-names migration (Plans/R1.2/short-names.md#shape):
// which own-realm records lose their realm. Only lists them by exact name,
// either spelling; All takes every one, for a node with nothing to keep.
type BarePlan struct {
	Daemon string          // the daemon's own record, whose configuration names the realm
	Only   map[string]bool // exact names, either spelling
	All    bool
	DryRun bool
}

// BareChange is one stored value the run changes, or would; Rows counts the
// rows of a table keyed by the name.
type BareChange struct {
	Where, From, To string
	Rows            int
}

// BareReport is what a run found.
type BareReport struct {
	Realm      string
	Moves      map[string]string // each record moved: old name to bare name
	Changes    []BareChange
	Unused     []string // asked for, and no record holds it
	Collisions []string // a record whose bare name a record or a User holds
	Dangling   []string // an entry asked for that names no record: unchanged
	Mentions   []string // free text naming a moved record, kept as written: a Configuration, a filter
	Candidates []string // every record the realm could move, asked for or not
}

// OpenCurrent opens a database this release writes in, for the migration:
// any other format is refused, never upgraded, and a read-only one is opened
// without the daemon's lock, so a dry run changes no byte.
func OpenCurrent(path string, readOnly bool) (*Store, error) {
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("%w at %s", ErrMissing, path)
	} else if err != nil {
		return nil, err
	}
	uri := (&url.URL{Scheme: "file", Opaque: url.PathEscape(path)}).String()
	db, err := sql.Open("sqlite", uri+"?mode=ro&_pragma=busy_timeout(0)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	var found int
	if err := db.QueryRow(`PRAGMA user_version`).Scan(&found); err != nil {
		db.Close()
		if strings.Contains(err.Error(), "locked") || strings.Contains(err.Error(), "busy") {
			return nil, fmt.Errorf("database %s is in use by another daemon: %w", path, err)
		}
		return nil, fmt.Errorf("database %s: %w", path, err)
	}
	if found != schema {
		db.Close()
		return nil, fmt.Errorf("state %s is format %d; this migration reads only format %d: start this release's daemon once, stop it, and run it again", path, found, schema)
	}
	if readOnly {
		return &Store{db: db, path: path}, nil
	}
	db.Close()
	return Open(path, false)
}

// BareNames renames this node's own-realm records to their bare spelling,
// and every stored reference to a renamed record through the same map: one
// built from the records asked for, never a User's, a group's, a mounted or
// foreign name, or one whose instance itself ends in a realm. A bare name a
// record or a User holds refuses the whole run. An entry naming no record
// keeps its spelling. One transaction; a dry run writes nothing.
func (s *Store) BareNames(p BarePlan) (BareReport, error) {
	rep := BareReport{Moves: map[string]string{}}
	tx, err := s.db.Begin()
	if err != nil {
		return rep, err
	}
	defer tx.Rollback()
	if rep.Realm, err = daemonRealm(tx, p.Daemon); err != nil {
		return rep, err
	}
	if rep.Realm == "" {
		return rep, fmt.Errorf("this node has no realm: its names are already bare")
	}
	users := map[string]bool{}
	if err := eachRow(tx, `SELECT name FROM users`, func(r rowScanner) error {
		var n string
		err := r.Scan(&n)
		users[n] = true
		return err
	}); err != nil {
		return rep, err
	}
	var records []storedRecord
	held := map[string]bool{}
	if err := eachRow(tx, `SELECT name, body FROM records ORDER BY name`, func(r rowScanner) error {
		var x storedRecord
		err := r.Scan(&x.name, &x.body)
		records = append(records, x)
		held[x.name] = true
		return err
	}); err != nil {
		return rep, err
	}
	// bareOf is the name's bare spelling when it is one this run may move.
	bareOf := func(name string) (string, bool) {
		if strings.HasPrefix(name, "@") || users[name] {
			return "", false
		}
		n, err := protocol.ParseName(name)
		if err != nil || n.Mount != "" || n.Realm != rep.Realm {
			return "", false
		}
		bare := protocol.WithoutRealm(name, rep.Realm)
		return bare, bare != name
	}
	// Either spelling may be asked for: a bare one stands for its full one.
	asked := map[string]bool{}
	for n := range p.Only {
		if _, ok := bareOf(n); !ok {
			if full := n + "@" + rep.Realm; protocol.WithoutRealm(full, rep.Realm) == n {
				n = full
			}
		}
		asked[n] = true
	}
	selected := func(name string) bool { return p.All || asked[name] }
	// The one map every reference goes through: records asked for whose bare
	// name nothing holds.
	for _, x := range records {
		bare, ok := bareOf(x.name)
		if !ok {
			continue
		}
		rep.Candidates = append(rep.Candidates, x.name)
		if !selected(x.name) {
			continue
		}
		if held[bare] || users[bare] {
			rep.Collisions = append(rep.Collisions, fmt.Sprintf("%s and %s", x.name, bare))
			continue
		}
		rep.Moves[x.name] = bare
	}
	for n := range asked {
		if _, moved := rep.Moves[n]; !moved && !held[n] {
			rep.Unused = append(rep.Unused, n)
		}
	}
	sort.Strings(rep.Unused)
	err = applyMoves(tx, &rep, records, held, func(name string) bool {
		_, own := bareOf(name)
		return selected(name) && own
	}, p.DryRun)
	if errors.Is(err, errTaken) {
		return rep, fmt.Errorf("%d bare names are already taken; nothing was changed", len(rep.Collisions))
	}
	if err != nil {
		return rep, err
	}
	if p.DryRun {
		return rep, nil
	}
	return rep, tx.Commit()
}

// daemonRealm is the realm the daemon's own record names; "" for none.
func daemonRealm(tx *sql.Tx, daemon string) (string, error) {
	var body string
	if err := tx.QueryRow(`SELECT body FROM records WHERE name = ?`, daemon).Scan(&body); err != nil {
		return "", fmt.Errorf("the daemon's record %s: %w", daemon, err)
	}
	var d protocol.Record
	if err := json.Unmarshal([]byte(body), &d); err != nil {
		return "", err
	}
	var cfg struct {
		Realm string `json:"realm"`
	}
	_ = json.Unmarshal(d.Config, &cfg)
	return cfg.Realm, nil
}

// storedRecord is a record row as read: its name and its stored body.
type storedRecord struct{ name, body string }

// errTaken is a run refused because a name it would move to is taken; the
// report's Collisions say where.
var errTaken = errors.New("names are already taken")

// applyMoves moves every record in rep.Moves, and every stored reference to
// one, through that one map; bare-names and rename-record build the map, this
// writes it. A name a move needs that a keyed table or an exact owner,
// maintainer or member already holds refuses the run with errTaken. mayDangle
// says whether an entry naming no record is one the run was asked to move: it
// is reported as dangling and kept. Ints keyed by the record's id (KV,
// bigfiles, schedules' record, event logs and alerts) follow without a write.
// A dry run reads every row and writes none; the caller commits.
func applyMoves(tx *sql.Tx, rep *BareReport, records []storedRecord, held map[string]bool, mayDangle func(string) bool, dryRun bool) error {
	// Every table keyed by a name must have room for the new one: a leftover
	// row under it would fail the write with the daemon stopped.
	movedFrom := make([]string, 0, len(rep.Moves))
	for from := range rep.Moves {
		movedFrom = append(movedFrom, from)
	}
	sort.Strings(movedFrom)
	for _, from := range movedFrom {
		bare := rep.Moves[from]
		for _, t := range []struct{ table, column string }{{"credentials", "name"}, {"queues", "name"}, {"messages", "queue"}, {"activity_days", "name"}} {
			var one int
			err := tx.QueryRow(`SELECT 1 FROM `+t.table+` WHERE `+t.column+` = ? LIMIT 1`, bare).Scan(&one)
			if err == nil {
				rep.Collisions = append(rep.Collisions, fmt.Sprintf("%s and %s in %s", from, bare, t.table))
			} else if !errors.Is(err, sql.ErrNoRows) {
				return err
			}
		}
	}
	// An owner, a maintainer or a group member is matched by its exact
	// spelling: a stale bare reference grants nothing today, and would grant
	// the moved record what it never had. Such a reference is taken too.
	targets := map[string]string{}
	for from, bare := range rep.Moves {
		targets[bare] = from
	}
	for _, x := range records {
		var r protocol.Record
		if err := json.Unmarshal([]byte(x.body), &r); err != nil {
			return fmt.Errorf("record %s: %w", x.name, err)
		}
		refs := map[string][]string{"owner": {r.Owner}, "maintainers": r.Maintainers}
		if r.Kind == protocol.KindGroup {
			refs["members"] = r.Allow
		}
		for _, field := range []string{"owner", "maintainers", "members"} {
			for _, raw := range refs[field] {
				actor := raw
				if a, _, err := protocol.ParseACLTerm(raw); err == nil {
					actor = a
				}
				if from, ok := targets[actor]; ok {
					rep.Collisions = append(rep.Collisions, fmt.Sprintf("%s and %s in record %s %s", from, actor, x.name, field))
				}
			}
		}
	}
	if len(rep.Collisions) != 0 {
		return errTaken
	}
	dangling := map[string]bool{}
	moves := func(name string) (string, bool) {
		to, ok := rep.Moves[name]
		if !ok && !held[name] && mayDangle(name) {
			dangling[name] = true
		}
		return to, ok
	}
	// A dry run reads every row the run would and writes none.
	exec := func(query string, args ...any) error {
		if dryRun {
			return nil
		}
		_, err := tx.Exec(query, args...)
		return err
	}
	change := func(where, from, to string) {
		rep.Changes = append(rep.Changes, BareChange{Where: where, From: from, To: to})
	}
	// A list entry is an actor, perhaps with its roles: the actor moves, the
	// roles stay as written.
	list := func(where string, xs []string) []string {
		for i, raw := range xs {
			actor, roles, err := protocol.ParseACLTerm(raw)
			if err != nil {
				continue
			}
			to, ok := moves(actor)
			if !ok {
				continue
			}
			if len(roles) != 0 {
				to += raw[strings.IndexByte(raw, '('):]
			}
			change(where, raw, to)
			xs[i] = to
		}
		return xs
	}
	name := func(where string, field *string) bool {
		to, ok := moves(*field)
		if ok {
			change(where, *field, to)
			*field = to
		}
		return ok
	}
	// Free text is never rewritten: a moved name in it is reported.
	mention := func(where, text string) {
		for _, from := range movedFrom {
			if strings.Contains(text, from) {
				rep.Mentions = append(rep.Mentions, fmt.Sprintf("%s mentions %s", where, from))
			}
		}
	}
	for _, x := range records {
		var r protocol.Record
		if err := json.Unmarshal([]byte(x.body), &r); err != nil {
			return fmt.Errorf("record %s: %w", x.name, err)
		}
		before := len(rep.Changes)
		to, renamed := rep.Moves[x.name]
		if renamed {
			change("record "+x.name, x.name, to)
			r.Name = to
		} else {
			to = x.name
		}
		name("record "+x.name+" owner", &r.Owner)
		r.Allow = list("record "+x.name+" allow", r.Allow)
		r.Maintainers = list("record "+x.name+" maintainers", r.Maintainers)
		r.Subs = list("record "+x.name+" subs", r.Subs)
		if r.Resource != nil {
			name("record "+x.name+" resource source", &r.Resource.Source)
		}
		mention("record "+x.name+" configuration", string(r.Config))
		// A record nothing moved in is never written: its stored bytes stay.
		if len(rep.Changes) != before {
			body, err := json.Marshal(r)
			if err != nil {
				return err
			}
			if err := exec(`UPDATE records SET name = ?, body = ? WHERE name = ?`, to, string(body), x.name); err != nil {
				return err
			}
		}
	}
	// Tables keyed by a record's name move with it.
	for _, t := range []struct{ table, column string }{
		{"credentials", "name"}, {"accounts", "principal"}, {"queues", "name"}, {"messages", "queue"}, {"activity_days", "name"},
	} {
		counts := map[string]int{}
		if err := eachRow(tx, `SELECT `+t.column+`, count(*) FROM `+t.table+` GROUP BY `+t.column, func(r rowScanner) error {
			var n string
			var c int
			err := r.Scan(&n, &c)
			counts[n] = c
			return err
		}); err != nil {
			return err
		}
		names := make([]string, 0, len(counts))
		for n := range counts {
			names = append(names, n)
		}
		sort.Strings(names)
		for _, n := range names {
			to, ok := rep.Moves[n]
			if !ok {
				continue
			}
			rep.Changes = append(rep.Changes, BareChange{Where: t.table + "." + t.column, From: n, To: to, Rows: counts[n]})
			if err := exec(`UPDATE `+t.table+` SET `+t.column+` = ? WHERE `+t.column+` = ?`, to, n); err != nil {
				return err
			}
		}
	}
	// A queued message names its sender, its receiver, the name it was first
	// sent to, where an answer goes, and its schedule's creator: those move,
	// in every queue; its topic, tag and body never do.
	if err := rewriteRows(tx, exec, `SELECT queue || char(31) || seq, body FROM messages`, `UPDATE messages SET body = ? WHERE queue = ? AND seq = ?`, func(id string, body []byte) ([]byte, error) {
		var e protocol.Envelope
		if err := json.Unmarshal(body, &e); err != nil {
			return nil, fmt.Errorf("message %s: %w", id, err)
		}
		where := "message " + strings.Replace(id, "\x1f", " ", 1)
		moved := name(where+" from", &e.From)
		moved = name(where+" to", &e.To) || moved
		moved = name(where+" original_to", &e.OriginalTo) || moved
		if e.ReplyTo != nil {
			moved = name(where+" reply_to", &e.ReplyTo.Name) || moved
		}
		if e.Schedule != nil {
			moved = name(where+" schedule by", &e.Schedule.By) || moved
		}
		if !moved {
			return nil, nil
		}
		return json.Marshal(e)
	}); err != nil {
		return err
	}
	// A schedule names its target and its creator.
	if err := rewriteRows(tx, exec, `SELECT id, body FROM schedules`, `UPDATE schedules SET body = ? WHERE id = ?`, func(id string, body []byte) ([]byte, error) {
		var v ports.Schedule
		if err := json.Unmarshal(body, &v); err != nil {
			return nil, fmt.Errorf("schedule %s: %w", id, err)
		}
		moved := name("schedule "+id+" target", &v.Target)
		moved = name("schedule "+id+" creator", &v.Creator) || moved
		if !moved {
			return nil, nil
		}
		return json.Marshal(v)
	}); err != nil {
		return err
	}
	// An event subscription names its target, its creator, and in its
	// selector perhaps a sender.
	if err := rewriteRows(tx, exec, `SELECT id, body FROM event_subs`, `UPDATE event_subs SET body = ? WHERE id = ?`, func(id string, body []byte) ([]byte, error) {
		var v map[string]json.RawMessage
		if err := json.Unmarshal(body, &v); err != nil {
			return nil, fmt.Errorf("event subscription %s: %w", id, err)
		}
		var filter string
		if json.Unmarshal(v["filter"], &filter) == nil {
			mention("event subscription "+id+" filter", filter)
		}
		moved := false
		for _, field := range []string{"target", "created_by"} {
			var n string
			if json.Unmarshal(v[field], &n) != nil {
				continue
			}
			if name("event subscription "+id+" "+field, &n) {
				v[field], _ = json.Marshal(n)
				moved = true
			}
		}
		var sel map[string]string
		if json.Unmarshal(v["selector"], &sel) == nil && len(sel) != 0 {
			keys := make([]string, 0, len(sel))
			for k := range sel {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			selMoved := false
			for _, k := range keys {
				n := sel[k]
				if name("event subscription "+id+" selector "+k, &n) {
					sel[k], selMoved = n, true
				}
			}
			if selMoved {
				v["selector"], _ = json.Marshal(sel)
				moved = true
			}
		}
		if !moved {
			return nil, nil
		}
		return json.Marshal(v)
	}); err != nil {
		return err
	}
	for n := range dangling {
		rep.Dangling = append(rep.Dangling, n)
	}
	sort.Strings(rep.Dangling)
	sort.Strings(rep.Mentions)
	return nil
}

type rowScanner interface{ Scan(...any) error }

// rewriteRows reads every (id, body) row first, then writes the bodies fix
// changes; a nil body is no change.
func rewriteRows(tx *sql.Tx, exec func(string, ...any) error, query, update string, fix func(id string, body []byte) ([]byte, error)) error {
	type row struct{ id, body string }
	var rows []row
	if err := eachRow(tx, query, func(r rowScanner) error {
		var x row
		err := r.Scan(&x.id, &x.body)
		rows = append(rows, x)
		return err
	}); err != nil {
		return err
	}
	for _, x := range rows {
		body, err := fix(x.id, []byte(x.body))
		if err != nil {
			return err
		}
		if body == nil {
			continue
		}
		args := []any{string(body)}
		if q, seq, ok := strings.Cut(x.id, "\x1f"); ok {
			args = append(args, q, seq)
		} else {
			args = append(args, x.id)
		}
		if err := exec(update, args...); err != nil {
			return err
		}
	}
	return nil
}

func eachRow(tx *sql.Tx, query string, each func(rowScanner) error) error {
	rows, err := tx.Query(query)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		if err := each(rows); err != nil {
			return err
		}
	}
	return rows.Err()
}
