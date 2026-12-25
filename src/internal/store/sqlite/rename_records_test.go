package sqlite

import (
	"encoding/json"
	"sort"
	"strings"
	"testing"

	"github.com/parf/ai-agent-bus/internal/ports"
	"github.com/parf/ai-agent-bus/internal/protocol"
)

const (
	renameOld = "#talk/test@parf.us"
	renameNew = "#nc-talk/test@parf.us"
)

func renameRun(s *Store, moves map[string]string, dry bool) (BareReport, error) {
	return s.RenameRecords(RenamePlan{Daemon: "#bus", Moves: moves, DryRun: dry})
}

// renameStore is a node in realm parf.us holding records, and then rows.
func renameStore(t *testing.T, records []*protocol.Record, rows ...string) *Store {
	t.Helper()
	s, _ := open(t)
	daemon := &protocol.Record{Name: "#bus", ID: 1, Owner: "parf", Kind: protocol.KindAgent, Config: json.RawMessage(`{"realm":"parf.us"}`)}
	ch := ports.Change{Records: map[string]*protocol.Record{"#bus": daemon}, Users: map[string]*protocol.User{"parf": {Name: "parf", ID: 100}}, Accounts: map[string]string{}}
	for _, r := range records {
		ch.Records[r.Name] = r
	}
	if err := s.Commit(ch); err != nil {
		t.Fatal(err)
	}
	for _, q := range rows {
		if _, err := s.db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	return s
}

func agent(name string, id uint32, allow ...string) *protocol.Record {
	return &protocol.Record{Name: name, ID: id, Owner: "parf", Kind: protocol.KindAgent, Allow: allow}
}

// renameFixture holds renameOld, in one spelling or the other, in every
// place this format stores a name: its record, a list entry of each kind, a
// resource card's source, a credential, a local account, its queue and a
// message in it, a message elsewhere naming it in every name field, an
// activity day, a schedule, an event subscription on either side, and rows
// keyed by its id. No free text names it, so after a run no column of any
// table may hold "#talk/test".
func renameFixture(t *testing.T) *Store {
	t.Helper()
	talk := agent(renameOld, 2, "parf", "#ab-w2b@parf.us")
	talk.Config = json.RawMessage(`{"server":"https://cloud.example"}`)
	talk.Secret = "TALK_USER=a"
	jobs := &protocol.Record{Name: "jobs@parf.us", ID: 4, Owner: "parf", Kind: protocol.KindQueue, Allow: []string{renameOld}, Subs: []string{"#talk/test"}, Maintainers: protocol.MaintainerList{renameOld + "(write)"}}
	card := agent("#card@parf.us", 5)
	card.Resource = &protocol.Resource{URI: "x://card", Source: "#talk/test"}
	group := &protocol.Record{Name: "@crew", ID: 6, Owner: "parf", Kind: protocol.KindGroup, Allow: []string{renameOld}}
	s := renameStore(t, []*protocol.Record{talk, jobs, card, group, agent("#ab-w2b@parf.us", 3, "#talk/test")},
		`INSERT INTO accounts (account, principal) VALUES ('tk', '#talk/test@parf.us')`,
		`INSERT INTO credentials (name, current, previous, issued) VALUES ('#talk/test@parf.us', 'h1', '', '')`,
		`INSERT INTO queues (name, in_count, out_count, dropped, expired) VALUES ('#talk/test@parf.us', 1, 0, 0, 0), ('#ab-w2b@parf.us', 1, 0, 0, 0)`,
		`INSERT INTO messages (queue, seq, body) VALUES ('#talk/test@parf.us', 0, '{"message_id":"m1","from":"#ab-w2b@parf.us","to":"#talk/test@parf.us","body":"hi","at":"2026-12-09T00:00:00Z"}'), ('#ab-w2b@parf.us', 0, '{"message_id":"m2","from":"#talk/test","to":"#ab-w2b@parf.us","topic":"nc-talk","body":"x","at":"2026-12-09T00:00:00Z","reply_to":{"name":"#talk/test@parf.us","topic":"t"},"original_to":"#talk/test@parf.us","schedule":{"id":"s1","by":"#talk/test@parf.us"}}')`,
		`INSERT INTO activity_days (day, name, slots) VALUES (1, '#talk/test@parf.us', x'')`,
		`INSERT INTO schedules (id, record_id, once, enabled, next, in_flight, body) VALUES ('s1', 2, 0, 1, 0, 0, '{"id":"s1","record":2,"once":false,"target":"#talk/test","body":"tick","creator":"#talk/test@parf.us","enabled":true,"runs":0,"sent":0,"dropped":0}')`,
		`INSERT INTO event_subs (id, source_id, body) VALUES ('e1', 2, '{"id":"e1","target":"#talk/test@parf.us","selector":{"from":"#talk/test"},"created_by":"#talk/test@parf.us"}')`,
		`INSERT INTO kv (record_id, name, value) VALUES (2, 'offset', x'31')`,
		`INSERT INTO kv_json (record_id, name, value) VALUES (2, 'sub:a1', '{"id":"a1"}')`,
	)
	return s
}

// storedTables is every table the database has today.
func storedTables(t *testing.T, s *Store) []string {
	t.Helper()
	rows, err := s.db.Query(`SELECT name FROM sqlite_master WHERE type = 'table' ORDER BY name`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			t.Fatal(err)
		}
		out = append(out, n)
	}
	return out
}

// holding lists every table and column whose stored text contains name.
func holding(t *testing.T, s *Store, name string) []string {
	t.Helper()
	var found []string
	for _, table := range storedTables(t, s) {
		cols, err := s.db.Query(`SELECT name FROM pragma_table_info(?)`, table)
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		for cols.Next() {
			var c string
			if err := cols.Scan(&c); err != nil {
				t.Fatal(err)
			}
			names = append(names, c)
		}
		cols.Close()
		for _, c := range names {
			var n int
			if err := s.db.QueryRow(`SELECT count(*) FROM "`+table+`" WHERE instr(CAST("`+c+`" AS TEXT), ?) > 0`, name).Scan(&n); err != nil {
				t.Fatal(err)
			}
			if n != 0 {
				found = append(found, table+"."+c)
			}
		}
	}
	return found
}

// Every table is classified: the writer moves a name in it, or it holds
// none, keyed by a record's integer id or holding no name. A new table fails
// here until it is put in one list, and applyMoves taught if it holds a name.
var (
	renamedTables = []string{"accounts", "activity_days", "credentials", "event_subs", "messages", "queues", "records", "schedules"}
	nameFree      = []string{"bigfiles", "event_alerts", "event_logs", "kv", "kv_int", "kv_json", "meta", "schedule_outcomes", "users"}
)

func TestEveryTableIsClassifiedForRenames(t *testing.T) {
	s, _ := open(t)
	known := map[string]bool{}
	for _, n := range append(append([]string{}, renamedTables...), nameFree...) {
		known[n] = true
	}
	for _, table := range storedTables(t, s) {
		if !known[table] {
			t.Errorf("table %s is in neither renamedTables nor nameFree", table)
		}
	}
}

// After a rename neither spelling of the old name is in any column of any
// table, the new one is wherever the old one was, and rows keyed by the
// record's id are still its.
func TestRenameRecordsLeavesTheOldNameInNoTable(t *testing.T) {
	s := renameFixture(t)
	before := holding(t, s, "#talk/test")
	sort.Strings(before)
	for _, want := range renamedTables {
		if !strings.Contains(" "+strings.Join(before, " ")+" ", " "+want+".") {
			t.Fatalf("the fixture does not hold #talk/test in %s; it holds it in %v", want, before)
		}
	}
	rep, err := renameRun(s, map[string]string{renameOld: renameNew}, false)
	if err != nil {
		t.Fatal(err)
	}
	if left := holding(t, s, "#talk/test"); len(left) != 0 {
		t.Errorf("#talk/test is still stored in %v", left)
	}
	after := holding(t, s, "#nc-talk/test")
	sort.Strings(after)
	if got := strings.Join(after, " "); got != strings.Join(before, " ") {
		t.Errorf("#nc-talk/test is stored in %s, the old name was in %v", got, before)
	}
	var id uint32
	if err := s.db.QueryRow(`SELECT id FROM records WHERE name = ?`, renameNew).Scan(&id); err != nil || id != 2 {
		t.Fatalf("the renamed record has id %d: %v", id, err)
	}
	if v, ok, err := s.KVGet(ports.KVJSON, id, "sub:a1"); err != nil || !ok {
		t.Errorf("the record's KV row is gone: %v %v %v", v, ok, err)
	}
	snap, err := s.Load()
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]protocol.Record{}
	for _, r := range snap.Records {
		got[r.Name] = r
	}
	if r := got[renameNew]; string(r.Config) != `{"server":"https://cloud.example"}` || r.Secret != "TALK_USER=a" || strings.Join(r.Allow, " ") != "parf #ab-w2b@parf.us" {
		t.Errorf("the record lost its Configuration, Secret or Allow: %+v", r)
	}
	// Each spelling moves to the same spelling of the new name.
	if a := strings.Join(got["#ab-w2b@parf.us"].Allow, " "); a != "#nc-talk/test" {
		t.Errorf("a bare Allow entry became %q", a)
	}
	if a := strings.Join(got["jobs@parf.us"].Allow, " "); a != renameNew {
		t.Errorf("a full Allow entry became %q", a)
	}
	if rep.Moves[renameOld] != renameNew || rep.Moves["#talk/test"] != "#nc-talk/test" {
		t.Errorf("moves: %v", rep.Moves)
	}
	again, err := renameRun(s, map[string]string{renameOld: renameNew}, false)
	if err == nil || !strings.Contains(err.Error(), "no record has this name") || len(again.Changes) != 0 {
		t.Errorf("a second run: %v %v", again.Changes, err)
	}
}

// Names that only look alike, and the name in free text, keep their bytes.
func TestRenameRecordsKeepsNeighboursAndFreeText(t *testing.T) {
	neighbours := []string{"#talk/testing@parf.us", "#talk/test2", "#talk/test@other.org", "#talk/tes"}
	s := renameStore(t, []*protocol.Record{agent(renameOld, 2), agent("#talk/testing@parf.us", 3), agent("#near@parf.us", 4, neighbours...)},
		`INSERT INTO queues (name, in_count, out_count, dropped, expired) VALUES ('#near@parf.us', 1, 0, 0, 0)`,
		`INSERT INTO messages (queue, seq, body) VALUES ('#near@parf.us', 0, '{"message_id":"m1","from":"#near@parf.us","to":"#near@parf.us","topic":"#talk/test@parf.us","tag":"#talk/test","body":"ask #talk/test@parf.us","at":"2026-12-09T00:00:00Z"}')`,
	)
	before := dump(t, s)
	rep, err := renameRun(s, map[string]string{renameOld: renameNew}, false)
	if err != nil {
		t.Fatal(err)
	}
	after := dump(t, s)
	for _, k := range []string{"record #talk/testing@parf.us", "record #near@parf.us", "message #near@parf.us 0"} {
		if after[k] != before[k] {
			t.Errorf("%s changed: %s", k, after[k])
		}
	}
	for _, c := range rep.Changes {
		if !strings.HasPrefix(c.From, "#talk/test@parf.us") && c.From != "#talk/test" {
			t.Errorf("moved a neighbour: %+v", c)
		}
	}
}

// Every refusal says why, and leaves every byte where it was.
func TestRenameRecordsRefusesTheWholeRun(t *testing.T) {
	for _, c := range []struct {
		why   string
		moves map[string]string
		rows  []string
		says  string
	}{
		{"no such record", map[string]string{"#nosuch@parf.us": "#x@parf.us"}, nil, "no record has this name"},
		{"not an agent", map[string]string{"jobs@parf.us": "#jobs@parf.us"}, nil, "not an agent"},
		{"the daemon's record", map[string]string{"#bus": "#bus2"}, nil, "the daemon's own record"},
		{"a mounted name", map[string]string{"#up:talk@parf.us": "#x@parf.us"}, nil, "a mounted name"},
		{"not an agent name", map[string]string{renameOld: "nc-talk@parf.us"}, nil, "not a local agent name"},
		{"not canonical", map[string]string{renameOld: "#NC-talk/test@parf.us"}, nil, "write it as #nc-talk/test@parf.us"},
		{"mounted target", map[string]string{renameOld: "#up:nc-talk@parf.us"}, nil, "not a local agent name"},
		{"another realm", map[string]string{renameOld: "#nc-talk/test@other.org"}, nil, "outside this node's realm"},
		{"a record holds it", map[string]string{renameOld: "#ab-w2b@parf.us"}, nil, "record #ab-w2b@parf.us holds #ab-w2b@parf.us"},
		{"a record holds its other spelling", map[string]string{renameOld: "#ab-w2b"}, nil, "record #ab-w2b@parf.us holds #ab-w2b@parf.us"},
		{"an Allow names it", map[string]string{renameOld: "#n@parf.us"}, nil, "record jobs@parf.us allow holds #n"},
		{"Subs name it", map[string]string{renameOld: "#s"}, nil, "record jobs@parf.us subs holds #s@parf.us"},
		{"a schedule names it", map[string]string{renameOld: "#later"}, nil, "schedule s9 target holds #later@parf.us"},
		{"a credential holds it", map[string]string{renameOld: "#gone"}, nil, "credentials.name holds #gone@parf.us"},
		{"two to one", map[string]string{renameOld: "#n2@parf.us", "#card@parf.us": "#n2"}, nil, "both to"},
		{"a chain", map[string]string{renameOld: "#card@parf.us", "#card@parf.us": "#z@parf.us"}, nil, "record #card@parf.us holds #card@parf.us"},
		{"a swap", map[string]string{renameOld: "#card@parf.us", "#card@parf.us": renameOld}, nil, "holds #talk/test@parf.us"},
		{"same name", map[string]string{renameOld: renameOld}, nil, "holds #talk/test@parf.us"},
	} {
		t.Run(c.why, func(t *testing.T) {
			s := renameFixture(t)
			for _, q := range []string{
				`INSERT INTO credentials (name, current, previous, issued) VALUES ('#gone@parf.us', 'h9', '', '')`,
				`INSERT INTO schedules (id, record_id, once, enabled, next, in_flight, body) VALUES ('s9', 5, 0, 1, 0, 0, '{"id":"s9","record":5,"once":false,"target":"#later@parf.us","body":"tick","creator":"parf","enabled":true,"runs":0,"sent":0,"dropped":0}')`,
				`UPDATE records SET body = json_set(body, '$.allow', json('["#talk/test@parf.us","#n"]'), '$.subs', json('["#talk/test","#s@parf.us"]')) WHERE name = 'jobs@parf.us'`,
			} {
				if _, err := s.db.Exec(q); err != nil {
					t.Fatal(err)
				}
			}
			before := dump(t, s)
			rep, err := renameRun(s, c.moves, false)
			if err == nil || !strings.Contains(err.Error()+" "+strings.Join(rep.Collisions, "; "), c.says) {
				t.Fatalf("%v %v, want %q", err, rep.Collisions, c.says)
			}
			after := dump(t, s)
			for k, v := range before {
				if after[k] != v {
					t.Errorf("a refused run changed %s", k)
				}
			}
		})
	}
}

// Both spellings held as two records are one name the run cannot pick from.
func TestRenameRecordsRefusesBothSpellingsHeldAsRecords(t *testing.T) {
	s := renameStore(t, []*protocol.Record{agent(renameOld, 2), agent("#talk/test", 3)})
	before := dump(t, s)
	_, err := renameRun(s, map[string]string{"#talk/test": "#nc-talk/test"}, false)
	if err == nil || !strings.Contains(err.Error(), "both spellings are records, #talk/test and #talk/test@parf.us") {
		t.Fatalf("%v", err)
	}
	after := dump(t, s)
	for k, v := range before {
		if after[k] != v {
			t.Errorf("a refused run changed %s", k)
		}
	}
}

func TestRenameRecordsDryRunWritesNothing(t *testing.T) {
	s := renameFixture(t)
	before := dump(t, s)
	rep, err := renameRun(s, map[string]string{renameOld: renameNew}, true)
	if err != nil || len(rep.Changes) == 0 {
		t.Fatalf("%v %v", rep.Changes, err)
	}
	after := dump(t, s)
	for k, v := range before {
		if after[k] != v {
			t.Errorf("a dry run changed %s", k)
		}
	}
}
