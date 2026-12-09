package sqlite

import (
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/parf/ai-agent-bus/internal/ports"
	"github.com/parf/ai-agent-bus/internal/protocol"
)

// bareFixture is a node in realm parf.us whose apps are not ready to move:
// mdhouse and memex keep every spelling they hold, and the senders memex
// compares by name stay as well.
func bareFixture(t *testing.T) *Store {
	t.Helper()
	s, _ := open(t)
	rec := func(name string, id uint32, kind string, allow ...string) *protocol.Record {
		return &protocol.Record{Name: name, ID: id, Owner: "parf", Kind: kind, Allow: allow}
	}
	daemon := rec("#bus", 1, protocol.KindAgent)
	daemon.Config = json.RawMessage(`{"realm":"parf.us"}`)
	voyage := rec("#voyage@parf.us", 2, protocol.KindAgent, "parf", "#ab-w2b@parf.us", "#far@else.org", "box:#y@parf.us", "bob@parf.us")
	voyage.Maintainers = protocol.MaintainerList{"#ab-w2b@parf.us", "@crew"}
	jobs := rec("jobs@parf.us", 13, protocol.KindQueue, "#voyage@parf.us")
	jobs.Subs = []string{"#voyage@parf.us"}
	records := []*protocol.Record{
		daemon, voyage, jobs,
		rec("#ab-w2b@parf.us", 3, protocol.KindAgent),
		rec("#mdhouse@parf.us", 4, protocol.KindAgent),
		rec("#rag/mdhouse@parf.us", 5, protocol.KindAgent, "#filescan/mdhouse@parf.us", "#mdhouse@parf.us"),
		rec("#filescan/mdhouse@parf.us", 6, protocol.KindAgent, "#mdhouse@parf.us", "#mdhouse@parf.us(write)"),
		rec("#memex@parf.us", 7, protocol.KindAgent, "#imap/f1f@parf.us", "#slack@parf.us", "#telegram/parf@parf.us", "#voyage@parf.us"),
		rec("#memex/mail.in@parf.us", 8, protocol.KindAgent),
		rec("#slack@parf.us", 9, protocol.KindAgent),
		rec("#eventlog@parf.us", 10, protocol.KindPubSub, "#memex@parf.us(write)", "#voyage@parf.us(write)"),
		rec("@crew", 11, protocol.KindGroup, "#voyage@parf.us", "#memex@parf.us"),
		rec("#a/b@c@parf.us", 12, protocol.KindAgent),
	}
	ch := ports.Change{Records: map[string]*protocol.Record{}, Users: map[string]*protocol.User{"parf": {Name: "parf", ID: 100}, "bob": {Name: "bob", ID: 101}}, Accounts: map[string]string{"ab": "#voyage@parf.us"}}
	for _, r := range records {
		ch.Records[r.Name] = r
	}
	if err := s.Commit(ch); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO credentials (name, current, previous, issued) VALUES ('#voyage@parf.us', 'h1', '', ''), ('#memex@parf.us', 'h2', '', '')`,
		`INSERT INTO queues (name, in_count, out_count, dropped, expired) VALUES ('#voyage@parf.us', 1, 0, 0, 0), ('#memex@parf.us', 1, 0, 0, 0)`,
		`INSERT INTO messages (queue, seq, body) VALUES ('#voyage@parf.us', 0, '{"message_id":"m1","from":"#memex@parf.us","to":"#voyage@parf.us","body":"hi","at":"2026-12-09T00:00:00Z"}'), ('#memex@parf.us', 0, '{"message_id":"m2","from":"#voyage@parf.us","to":"#memex@parf.us","topic":"#voyage@parf.us","body":"from #voyage@parf.us","at":"2026-12-09T00:00:00Z","reply_to":{"name":"#voyage@parf.us","topic":"t"},"original_to":"#voyage@parf.us"}')`,
		`INSERT INTO activity_days (day, name, slots) VALUES (1, '#voyage@parf.us', x''), (1, '#memex@parf.us', x'')`,
		`INSERT INTO schedules (id, record_id, once, enabled, next, in_flight, body) VALUES ('s1', 2, 0, 1, 0, 0, '{"id":"s1","record":2,"once":false,"target":"#voyage@parf.us","body":"tick","creator":"#ab-w2b@parf.us","enabled":true,"runs":0,"sent":0,"dropped":0}'), ('s2', 7, 0, 1, 0, 0, '{"id":"s2","record":7,"once":false,"target":"#memex@parf.us","body":"tick","creator":"#memex@parf.us","enabled":true,"runs":0,"sent":0,"dropped":0}')`,
		`INSERT INTO event_subs (id, source_id, body) VALUES ('e1', 10, '{"id":"e1","target":"#voyage@parf.us","selector":{"from":"#voyage@parf.us","level":"alert"},"created_by":"#ab-w2b@parf.us"}'), ('e2', 10, '{"id":"e2","target":"#memex@parf.us","selector":{"from":"#slack@parf.us"},"created_by":"#memex@parf.us"}')`,
	} {
		if _, err := s.db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	return s
}

// dump is every stored row that may hold a name, in a stable order.
func dump(t *testing.T, s *Store) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, q := range []string{
		`SELECT 'record ' || name, body FROM records`, `SELECT 'credential ' || name, current FROM credentials`,
		`SELECT 'account ' || account, principal FROM accounts`, `SELECT 'queue ' || name, in_count FROM queues`,
		`SELECT 'message ' || queue || ' ' || seq, body FROM messages`, `SELECT 'day ' || name, day FROM activity_days`,
		`SELECT 'schedule ' || id, body FROM schedules`, `SELECT 'subscription ' || id, body FROM event_subs`,
	} {
		rows, err := s.db.Query(q)
		if err != nil {
			t.Fatal(err)
		}
		for rows.Next() {
			var k, v string
			if err := rows.Scan(&k, &v); err != nil {
				t.Fatal(err)
			}
			out[k] = v
		}
		rows.Close()
	}
	return out
}

// bob@parf.us names no record: asked for, it is dangling, and never becomes
// the User bob.
var tomorrow = map[string]bool{"#voyage@parf.us": true, "#ab-w2b": true, "jobs@parf.us": true, "#eventlog@parf.us": true, "#nosuch": true, "bob@parf.us": true}

func TestBareNamesMovesOnlyTheNamesAskedForAndEveryEntryNamingThem(t *testing.T) {
	s := bareFixture(t)
	before := dump(t, s)
	rep, err := s.BareNames(BarePlan{Daemon: "#bus", Only: tomorrow})
	if err != nil {
		t.Fatal(err)
	}
	after := dump(t, s)
	// Every record of an app that is not moving, and each entry naming one, stays exactly as written.
	for _, k := range []string{"#mdhouse@parf.us", "#rag/mdhouse@parf.us", "#filescan/mdhouse@parf.us", "#memex/mail.in@parf.us", "#slack@parf.us", "#a/b@c@parf.us"} {
		if after["record "+k] != before["record "+k] {
			t.Errorf("%s changed: %s", k, after["record "+k])
		}
	}
	for _, k := range []string{"credential #memex@parf.us", "queue #memex@parf.us", "day #memex@parf.us", "schedule s2", "subscription e2"} {
		if after[k] != before[k] {
			t.Errorf("%s changed: %q → %q", k, before[k], after[k])
		}
	}
	var got map[string]protocol.Record = map[string]protocol.Record{}
	for k, v := range after {
		if name, ok := strings.CutPrefix(k, "record "); ok {
			var r protocol.Record
			if err := json.Unmarshal([]byte(v), &r); err != nil {
				t.Fatal(err)
			}
			if r.Name != name {
				t.Errorf("record %s holds name %s", name, r.Name)
			}
			got[name] = r
		}
	}
	for _, gone := range []string{"#voyage@parf.us", "#ab-w2b@parf.us", "jobs@parf.us", "#eventlog@parf.us"} {
		if _, still := got[gone]; still {
			t.Errorf("%s was not moved", gone)
		}
	}
	want := map[string][]string{
		"#voyage":        {"parf", "#ab-w2b", "#far@else.org", "box:#y@parf.us", "bob@parf.us"},
		"jobs":           {"#voyage"},
		"#memex@parf.us": {"#imap/f1f@parf.us", "#slack@parf.us", "#telegram/parf@parf.us", "#voyage"},
		"#eventlog":      {"#memex@parf.us(write)", "#voyage(write)"},
		"@crew":          {"#voyage", "#memex@parf.us"},
	}
	for name, allow := range want {
		if strings.Join(got[name].Allow, " ") != strings.Join(allow, " ") {
			t.Errorf("%s allow %v, want %v", name, got[name].Allow, allow)
		}
	}
	if m := strings.Join(got["#voyage"].Maintainers, " "); m != "#ab-w2b @crew" {
		t.Errorf("maintainers %s", m)
	}
	if subs := strings.Join(got["jobs"].Subs, " "); subs != "#voyage" {
		t.Errorf("subs %s", subs)
	}
	for k, v := range map[string]string{
		"credential #voyage": "h1", "account ab": "#voyage", "queue #voyage": "1", "day #voyage": "1",
	} {
		if after[k] != v {
			t.Errorf("%s = %q, want %q", k, after[k], v)
		}
	}
	if !strings.Contains(after["schedule s1"], `"target":"#voyage"`) || !strings.Contains(after["schedule s1"], `"creator":"#ab-w2b"`) {
		t.Errorf("schedule s1: %s", after["schedule s1"])
	}
	if e := after["subscription e1"]; !strings.Contains(e, `"target":"#voyage"`) || !strings.Contains(e, `"from":"#voyage"`) || !strings.Contains(e, `"created_by":"#ab-w2b"`) {
		t.Errorf("subscription e1: %s", e)
	}
	if strings.Join(rep.Unused, " ") != "#nosuch@parf.us bob@parf.us" || strings.Join(rep.Dangling, " ") != "bob@parf.us" {
		t.Errorf("unused %v, dangling %v", rep.Unused, rep.Dangling)
	}
	// A queued message's names move in every queue; its topic and body never do.
	var m1, m2 protocol.Envelope
	if json.Unmarshal([]byte(after["message #voyage 0"]), &m1) != nil || json.Unmarshal([]byte(after["message #memex@parf.us 0"]), &m2) != nil {
		t.Fatalf("messages: %v", after)
	}
	if m1.To != "#voyage" || m1.From != "#memex@parf.us" {
		t.Errorf("message in #voyage: %+v", m1)
	}
	if m2.From != "#voyage" || m2.To != "#memex@parf.us" || m2.OriginalTo != "#voyage" || m2.ReplyTo == nil || m2.ReplyTo.Name != "#voyage" || m2.Topic != "#voyage@parf.us" || m2.Body != "from #voyage@parf.us" {
		t.Errorf("message in #memex@parf.us: %+v", m2)
	}
	// What the daemon loads is what it stored: every body still parses.
	if _, err := s.Load(); err != nil {
		t.Fatal(err)
	}
	// Run again: nothing left to move.
	again, err := s.BareNames(BarePlan{Daemon: "#bus", Only: tomorrow})
	if err != nil || len(again.Changes) != 0 {
		t.Fatalf("second run: %v %v", again.Changes, err)
	}
}

func TestBareNamesDryRunWritesNothing(t *testing.T) {
	s := bareFixture(t)
	before := dump(t, s)
	rep, err := s.BareNames(BarePlan{Daemon: "#bus", Only: tomorrow, DryRun: true})
	if err != nil || len(rep.Changes) == 0 {
		t.Fatalf("%v %v", rep, err)
	}
	if after := dump(t, s); len(after) != len(before) {
		t.Fatal("dry run changed rows")
	} else {
		for k, v := range before {
			if after[k] != v {
				t.Errorf("dry run changed %s", k)
			}
		}
	}
}

func TestBareNamesRefusesTheWholeRunWhenABareNameIsTaken(t *testing.T) {
	s := bareFixture(t)
	if err := s.Commit(ports.Change{Records: map[string]*protocol.Record{"#voyage": {Name: "#voyage", ID: 50, Owner: "parf", Kind: protocol.KindAgent}}}); err != nil {
		t.Fatal(err)
	}
	before := dump(t, s)
	rep, err := s.BareNames(BarePlan{Daemon: "#bus", Only: tomorrow})
	if err == nil || strings.Join(rep.Collisions, ",") != "#voyage@parf.us and #voyage" {
		t.Fatalf("%v %v", rep.Collisions, err)
	}
	after := dump(t, s)
	for k, v := range before {
		if after[k] != v {
			t.Errorf("a refused run changed %s", k)
		}
	}
}

// Even asked to move everything, a mounted name, a foreign realm, a group, a
// User and a name whose instance ends in a realm keep their spelling.
func TestBareNamesNeverMovesAMountAForeignRealmAGroupOrAUser(t *testing.T) {
	s := bareFixture(t)
	if _, err := s.BareNames(BarePlan{Daemon: "#bus", All: true}); err != nil {
		t.Fatal(err)
	}
	after := dump(t, s)
	var v protocol.Record
	if err := json.Unmarshal([]byte(after["record #voyage"]), &v); err != nil {
		t.Fatal(err)
	}
	if a := strings.Join(v.Allow, " "); a != "parf #ab-w2b #far@else.org box:#y@parf.us bob@parf.us" {
		t.Errorf("allow %s", a)
	}
	for _, k := range []string{"record @crew", "record #a/b@c@parf.us", "record #memex"} {
		if _, ok := after[k]; !ok {
			t.Errorf("%s missing", k)
		}
	}
}

// The migration reads only the current format, never upgrades another, and
// a dry run through a read-only open changes no byte of the file.
func TestBareNamesOpensOnlyTheCurrentFormatAndADryRunReadsOnly(t *testing.T) {
	s := bareFixture(t)
	path := s.path
	s.Close()
	sum := func() string {
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return fmt.Sprintf("%x", sha256.Sum256(b))
	}
	before := sum()
	ro, err := OpenCurrent(path, true)
	if err != nil {
		t.Fatal(err)
	}
	if rep, err := ro.BareNames(BarePlan{Daemon: "#bus", Only: tomorrow, DryRun: true}); err != nil || len(rep.Changes) == 0 {
		t.Fatalf("%v %v", rep.Changes, err)
	}
	ro.Close()
	if sum() != before {
		t.Fatal("a dry run changed the file")
	}
	old, err := Open(path, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := old.db.Exec(`PRAGMA user_version = 12`); err != nil {
		t.Fatal(err)
	}
	old.Close()
	for _, readOnly := range []bool{true, false} {
		if st, err := OpenCurrent(path, readOnly); err == nil || !strings.Contains(err.Error(), "format 12") {
			if st != nil {
				st.Close()
			}
			t.Fatalf("read-only %v: format 12 opened: %v", readOnly, err)
		}
	}
	db, err := sql.Open("sqlite", "file:"+path+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var v int
	if err := db.QueryRow(`PRAGMA user_version`).Scan(&v); err != nil || v != 12 {
		t.Fatalf("format after the refusals: %d %v", v, err)
	}
}

// A record whose bare name is a User's would hand that User its grants: the
// run is refused, and nothing changes.
func TestBareNamesRefusesABareNameAUserHolds(t *testing.T) {
	s := bareFixture(t)
	if err := s.Commit(ports.Change{Records: map[string]*protocol.Record{"bob@parf.us": {Name: "bob@parf.us", ID: 60, Owner: "parf", Kind: protocol.KindQueue}}}); err != nil {
		t.Fatal(err)
	}
	before := dump(t, s)
	rep, err := s.BareNames(BarePlan{Daemon: "#bus", All: true})
	if err == nil || strings.Join(rep.Collisions, ",") != "bob@parf.us and bob" {
		t.Fatalf("%v %v", rep.Collisions, err)
	}
	after := dump(t, s)
	for k, v := range before {
		if after[k] != v {
			t.Errorf("a refused run changed %s", k)
		}
	}
}

// A leftover row under a bare name in any table keyed by names refuses the
// run before anything is written, as a record holding it does.
func TestBareNamesRefusesABareNameAnyKeyedTableHolds(t *testing.T) {
	for _, q := range []string{
		`INSERT INTO credentials (name, current, previous, issued) VALUES ('#voyage', 'x', '', '')`,
		`INSERT INTO queues (name, in_count, out_count, dropped, expired) VALUES ('#voyage', 0, 0, 0, 0)`,
		`INSERT INTO activity_days (day, name, slots) VALUES (1, '#voyage', x'')`,
	} {
		s := bareFixture(t)
		if _, err := s.db.Exec(q); err != nil {
			t.Fatal(err)
		}
		before := dump(t, s)
		rep, err := s.BareNames(BarePlan{Daemon: "#bus", Only: tomorrow, DryRun: true})
		if err == nil || len(rep.Collisions) != 1 || !strings.HasPrefix(rep.Collisions[0], "#voyage@parf.us and #voyage in ") {
			t.Fatalf("%s: %v %v", q, rep.Collisions, err)
		}
		if _, err := s.BareNames(BarePlan{Daemon: "#bus", Only: tomorrow}); err == nil {
			t.Fatalf("%s: the run went ahead", q)
		}
		after := dump(t, s)
		for k, v := range before {
			if after[k] != v {
				t.Errorf("%s: a refused run changed %s", q, k)
			}
		}
	}
}

// A record nothing moved in keeps its stored bytes, whatever their form; a
// resource's source moves with its record; free text naming a moved record,
// a Configuration or a filter, is reported and kept.
func TestBareNamesKeepsUnmovedBytesAndReportsFreeText(t *testing.T) {
	s := bareFixture(t)
	odd := `{"owner":"parf","kind":"agent","name":"#odd@parf.us","at":"0001-01-01T00:00:00Z"}`
	if _, err := s.db.Exec(`INSERT INTO records (name, id, kind, body, owner_id) VALUES ('#odd@parf.us', 70, 'agent', ?, 100)`, odd); err != nil {
		t.Fatal(err)
	}
	card := &protocol.Record{Name: "#card@parf.us", ID: 71, Owner: "parf", Kind: protocol.KindAgent, Config: json.RawMessage(`{"peer":"#voyage@parf.us"}`), Resource: &protocol.Resource{URI: "bus://card", Source: "#voyage@parf.us"}}
	if err := s.Commit(ports.Change{Records: map[string]*protocol.Record{card.Name: card}}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`INSERT INTO event_subs (id, source_id, body) VALUES ('e3', 10, '{"id":"e3","target":"#memex@parf.us","selector":{},"filter":"from == \"#voyage@parf.us\"","created_by":"#memex@parf.us"}')`); err != nil {
		t.Fatal(err)
	}
	rep, err := s.BareNames(BarePlan{Daemon: "#bus", Only: tomorrow})
	if err != nil {
		t.Fatal(err)
	}
	after := dump(t, s)
	if after["record #odd@parf.us"] != odd {
		t.Errorf("an unmoved record was rewritten: %s", after["record #odd@parf.us"])
	}
	var c protocol.Record
	if err := json.Unmarshal([]byte(after["record #card@parf.us"]), &c); err != nil || c.Resource == nil || c.Resource.Source != "#voyage" || string(c.Config) != `{"peer":"#voyage@parf.us"}` {
		t.Errorf("card: %s %v", after["record #card@parf.us"], err)
	}
	if !strings.Contains(after["subscription e3"], `#voyage@parf.us`) {
		t.Errorf("a filter was rewritten: %s", after["subscription e3"])
	}
	if got := strings.Join(rep.Mentions, "; "); got != "event subscription e3 filter mentions #voyage@parf.us; record #card@parf.us configuration mentions #voyage@parf.us" {
		t.Errorf("mentions: %s", got)
	}
}

// An owner, a maintainer or a group member matches its exact spelling, so a
// stale bare reference grants nothing today; moving the record to that bare
// name would grant it. Such a reference refuses the run as taken; a plain
// allow entry pairs either way and does not.
func TestBareNamesRefusesAStaleBareReferenceThatWouldGrant(t *testing.T) {
	for field, rec := range map[string]*protocol.Record{
		"maintainers": {Name: "#vault@parf.us", ID: 80, Owner: "parf", Kind: protocol.KindAgent, Maintainers: []string{"#voyage"}},
		"owner":       {Name: "#vault@parf.us", ID: 80, Owner: "#voyage", Kind: protocol.KindAgent},
		"members":     {Name: "@vault", ID: 80, Owner: "parf", Kind: protocol.KindGroup, Allow: []string{"#voyage"}},
	} {
		s := bareFixture(t)
		if err := s.Commit(ports.Change{Records: map[string]*protocol.Record{rec.Name: rec}}); err != nil {
			t.Fatal(err)
		}
		before := dump(t, s)
		rep, err := s.BareNames(BarePlan{Daemon: "#bus", Only: tomorrow})
		want := "#voyage@parf.us and #voyage in record " + rec.Name + " " + field
		if err == nil || len(rep.Collisions) != 1 || rep.Collisions[0] != want {
			t.Fatalf("%s: %v %v", field, rep.Collisions, err)
		}
		after := dump(t, s)
		for k, v := range before {
			if after[k] != v {
				t.Errorf("%s: a refused run changed %s", field, k)
			}
		}
	}
	s := bareFixture(t)
	plain := &protocol.Record{Name: "#vault@parf.us", ID: 80, Owner: "parf", Kind: protocol.KindAgent, Allow: []string{"#voyage(write)"}}
	if err := s.Commit(ports.Change{Records: map[string]*protocol.Record{plain.Name: plain}}); err != nil {
		t.Fatal(err)
	}
	if rep, err := s.BareNames(BarePlan{Daemon: "#bus", Only: tomorrow, DryRun: true}); err != nil {
		t.Fatalf("a plain allow entry refused the run: %v %v", rep.Collisions, err)
	}
}
