package sqlite

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/parf/ai-agent-bus/internal/ports"
	"github.com/parf/ai-agent-bus/internal/protocol"
)

// BarePlan is one run of the bare-names migration (Plans/R1.2/short-names.md#shape):
// which own-realm names lose their realm. Only lists them by exact name; All
// takes every one, for a node with nothing to keep.
type BarePlan struct {
	Daemon string          // the daemon's own record, whose configuration names the realm
	Only   map[string]bool // exact names, either spelling
	All    bool
	DryRun bool
}

// BareChange is one stored value the run changes, or would.
type BareChange struct{ Where, From, To string }

// BareReport is what a run found: the realm, each change, the names asked for
// that nothing holds, and the records it left with their realm because the
// bare name is taken.
type BareReport struct {
	Realm      string
	Changes    []BareChange
	Unused     []string
	Collisions []string
	Candidates []string // every record the realm could move, asked for or not
}

// BareNames renames this node's own-realm names to their bare spelling: each
// record, and every place that names one. A name moves only when asked for,
// never a User's, a group's, a mounted or foreign one, and never one whose
// instance itself ends in a realm. One transaction; a collision refuses all
// of it, and a dry run writes nothing.
func (s *Store) BareNames(p BarePlan) (BareReport, error) {
	var rep BareReport
	tx, err := s.db.Begin()
	if err != nil {
		return rep, err
	}
	defer tx.Rollback()
	var daemonBody string
	if err := tx.QueryRow(`SELECT body FROM records WHERE name = ?`, p.Daemon).Scan(&daemonBody); err != nil {
		return rep, fmt.Errorf("the daemon's record %s: %w", p.Daemon, err)
	}
	var d protocol.Record
	if err := json.Unmarshal([]byte(daemonBody), &d); err != nil {
		return rep, err
	}
	var cfg struct {
		Realm string `json:"realm"`
	}
	_ = json.Unmarshal(d.Config, &cfg)
	if rep.Realm = cfg.Realm; rep.Realm == "" {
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
	type stored struct {
		name, body string
	}
	var records []stored
	held := map[string]bool{}
	if err := eachRow(tx, `SELECT name, body FROM records ORDER BY name`, func(r rowScanner) error {
		var x stored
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
	asked := map[string]bool{}
	// Either spelling may be asked for: a bare one stands for its full one.
	for n := range p.Only {
		if _, ok := bareOf(n); !ok {
			if full := n + "@" + rep.Realm; protocol.WithoutRealm(full, rep.Realm) == n {
				n = full
			}
		}
		asked[n] = true
	}
	used := map[string]bool{}
	moves := func(name string) (string, bool) {
		bare, ok := bareOf(name)
		if !ok || !(p.All || asked[name]) {
			return name, false
		}
		used[name] = true
		return bare, true
	}
	change := func(where, from, to string) {
		rep.Changes = append(rep.Changes, BareChange{where, from, to})
	}
	// A list entry is an actor, perhaps with its roles: the actor moves, the
	// roles stay as written.
	entry := func(where, raw string) string {
		actor, roles, err := protocol.ParseACLTerm(raw)
		if err != nil {
			return raw
		}
		to, ok := moves(actor)
		if !ok {
			return raw
		}
		out := to
		if len(roles) != 0 {
			out = to + raw[strings.IndexByte(raw, '('):]
		}
		change(where, raw, out)
		return out
	}
	list := func(where string, xs []string) []string {
		for i, x := range xs {
			xs[i] = entry(where, x)
		}
		return xs
	}
	// Records first: collisions are known before anything is written.
	type rewrite struct {
		from, to string
		body     []byte
	}
	var rewrites []rewrite
	for _, x := range records {
		if _, ok := bareOf(x.name); ok {
			rep.Candidates = append(rep.Candidates, x.name)
		}
		var r protocol.Record
		if err := json.Unmarshal([]byte(x.body), &r); err != nil {
			return rep, fmt.Errorf("record %s: %w", x.name, err)
		}
		to, renamed := moves(x.name)
		if renamed && (held[to] || users[to]) {
			rep.Collisions = append(rep.Collisions, fmt.Sprintf("%s and %s", x.name, to))
			continue
		}
		if renamed {
			change("record "+x.name, x.name, to)
			r.Name = to
		}
		if o, ok := moves(r.Owner); ok {
			change("record "+x.name+" owner", r.Owner, o)
			r.Owner = o
		}
		r.Allow = list("record "+x.name+" allow", r.Allow)
		r.Maintainers = list("record "+x.name+" maintainers", r.Maintainers)
		r.Subs = list("record "+x.name+" subs", r.Subs)
		body, err := json.Marshal(r)
		if err != nil {
			return rep, err
		}
		if renamed || string(body) != x.body {
			rewrites = append(rewrites, rewrite{x.name, to, body})
		}
	}
	if len(rep.Collisions) != 0 {
		return rep, fmt.Errorf("%d bare names are already taken; nothing was changed", len(rep.Collisions))
	}
	for _, w := range rewrites {
		if _, err := tx.Exec(`UPDATE records SET name = ?, body = ? WHERE name = ?`, w.to, string(w.body), w.from); err != nil {
			return rep, err
		}
	}
	// Tables keyed by a record's name move with it.
	for _, t := range []struct{ table, column string }{
		{"credentials", "name"}, {"accounts", "principal"}, {"queues", "name"}, {"messages", "queue"}, {"activity_days", "name"},
	} {
		var names []string
		if err := eachRow(tx, `SELECT DISTINCT `+t.column+` FROM `+t.table, func(r rowScanner) error {
			var n string
			err := r.Scan(&n)
			names = append(names, n)
			return err
		}); err != nil {
			return rep, err
		}
		for _, n := range names {
			to, ok := moves(n)
			if !ok {
				continue
			}
			change(t.table+"."+t.column, n, to)
			if _, err := tx.Exec(`UPDATE `+t.table+` SET `+t.column+` = ? WHERE `+t.column+` = ?`, to, n); err != nil {
				return rep, err
			}
		}
	}
	// A schedule names its target and its creator.
	if err := rewriteBodies(tx, `SELECT id, body FROM schedules`, `UPDATE schedules SET body = ? WHERE id = ?`, func(id string, body []byte) ([]byte, error) {
		var v ports.Schedule
		if err := json.Unmarshal(body, &v); err != nil {
			return nil, fmt.Errorf("schedule %s: %w", id, err)
		}
		moved := false
		if to, ok := moves(v.Target); ok {
			change("schedule "+id+" target", v.Target, to)
			v.Target, moved = to, true
		}
		if to, ok := moves(v.Creator); ok {
			change("schedule "+id+" creator", v.Creator, to)
			v.Creator, moved = to, true
		}
		if !moved {
			return nil, nil
		}
		return json.Marshal(v)
	}); err != nil {
		return rep, err
	}
	// An event subscription names its target, its creator, and in its
	// selector perhaps a sender.
	if err := rewriteBodies(tx, `SELECT id, body FROM event_subs`, `UPDATE event_subs SET body = ? WHERE id = ?`, func(id string, body []byte) ([]byte, error) {
		var v map[string]json.RawMessage
		if err := json.Unmarshal(body, &v); err != nil {
			return nil, fmt.Errorf("event subscription %s: %w", id, err)
		}
		moved := false
		for _, field := range []string{"target", "created_by"} {
			var n string
			if json.Unmarshal(v[field], &n) != nil {
				continue
			}
			if to, ok := moves(n); ok {
				change("event subscription "+id+" "+field, n, to)
				v[field], _ = json.Marshal(to)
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
			for _, k := range keys {
				if to, ok := moves(sel[k]); ok {
					change("event subscription "+id+" selector "+k, sel[k], to)
					sel[k] = to
					moved = true
				}
			}
			v["selector"], _ = json.Marshal(sel)
		}
		if !moved {
			return nil, nil
		}
		return json.Marshal(v)
	}); err != nil {
		return rep, err
	}
	for n := range asked {
		if !used[n] {
			rep.Unused = append(rep.Unused, n)
		}
	}
	sort.Strings(rep.Unused)
	if p.DryRun {
		return rep, nil
	}
	return rep, tx.Commit()
}

type rowScanner interface{ Scan(...any) error }

// rewriteBodies reads every (id, body) row first, then writes the bodies fix
// changes; a nil body is no change.
func rewriteBodies(tx *sql.Tx, query, update string, fix func(id string, body []byte) ([]byte, error)) error {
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
		if _, err := tx.Exec(update, string(body), x.id); err != nil {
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
