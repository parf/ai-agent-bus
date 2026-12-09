package main

import (
	"bytes"
	"context"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/parf/ai-agent-bus/internal/auth"
	"github.com/parf/ai-agent-bus/internal/core"
	"github.com/parf/ai-agent-bus/internal/ports"
	"github.com/parf/ai-agent-bus/internal/protocol"
	"github.com/parf/ai-agent-bus/internal/store/sqlite"
)

func bareDB(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "bus.db")
	st, err := sqlite.Open(path, true)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	bus := core.New()
	if err := bus.Persistence(st); err != nil {
		t.Fatal(err)
	}
	if err := bus.EstablishDaemon("parf", map[string]string{}); err != nil {
		t.Fatal(err)
	}
	if err := bus.EstablishDaemonAgent("parf.us"); err != nil {
		t.Fatal(err)
	}
	for _, r := range []protocol.Record{
		{Name: "#voyage@parf.us", Kind: protocol.KindAgent, Owner: "parf"},
		{Name: "#mdhouse@parf.us", Kind: protocol.KindAgent, Owner: "parf", Allow: []string{"#voyage@parf.us(write)"}},
	} {
		if _, err := bus.Register(r); err != nil {
			t.Fatal(err)
		}
	}
	return path
}

func runBare(t *testing.T, args ...string) (int, string) {
	t.Helper()
	var out, errs bytes.Buffer
	code := bareNames(args, &out, &errs)
	return code, out.String() + errs.String()
}

func names(t *testing.T, path string) string {
	t.Helper()
	st, err := sqlite.Open(path, false)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	snap, err := st.Load()
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, r := range snap.Records {
		out = append(out, r.Name+" "+strings.Join(r.Allow, ","))
	}
	return strings.Join(out, "; ")
}

// A daemon that answers on its socket is never migrated under: the run stops
// before it opens the database.
func TestBareNamesRefusesWhileTheDaemonAnswers(t *testing.T) {
	path := bareDB(t)
	sock := filepath.Join(t.TempDir(), "bus.sock")
	l, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	before := names(t, path)
	code, out := runBare(t, "--db="+path, "--socket="+sock, "--only=#voyage")
	if code != 1 || !strings.Contains(out, "a daemon answers on "+sock) {
		t.Fatalf("%d %s", code, out)
	}
	if names(t, path) != before {
		t.Fatal("changed under a live daemon")
	}
}

func TestBareNamesNeedsItsNamesAndListsCandidatesWithoutThem(t *testing.T) {
	path := bareDB(t)
	sock := filepath.Join(t.TempDir(), "none.sock")
	before := names(t, path)
	if code, out := runBare(t, "--db="+path, "--socket="+sock); code != 2 || !strings.Contains(out, "name the names to move") {
		t.Fatalf("%d %s", code, out)
	}
	code, out := runBare(t, "--db="+path, "--socket="+sock, "--dry-run")
	if code != 0 || !strings.Contains(out, "#mdhouse@parf.us\n#voyage@parf.us\n2 records could move; nothing was written") {
		t.Fatalf("%d %s", code, out)
	}
	if names(t, path) != before {
		t.Fatal("a listing wrote")
	}
}

func TestBareNamesMovesTheNamesInItsFile(t *testing.T) {
	path := bareDB(t)
	file := filepath.Join(t.TempDir(), "only")
	if err := os.WriteFile(file, []byte("# tomorrow's names\n#voyage\n\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, out := runBare(t, "--db="+path, "--socket=", "--only-file="+file)
	if code != 0 || !strings.Contains(out, "record #voyage@parf.us: #voyage@parf.us -> #voyage") || !strings.Contains(out, "record #mdhouse@parf.us allow: #voyage@parf.us(write) -> #voyage(write)") || !strings.Contains(out, "the daemon loads the result") {
		t.Fatalf("%d %s", code, out)
	}
	if got := names(t, path); !strings.Contains(got, "#voyage ") || !strings.Contains(got, "#mdhouse@parf.us #voyage(write)") {
		t.Fatal(got)
	}
}

// The migrated store is the daemon's again: it restores it as it does at
// start, a token issued and rotated before the run names the bare record,
// old and new alike, a message queued before is consumed under the bare
// name, a send to the old spelling reaches the same queue, and a second run
// finds nothing to move.
func TestTheDaemonServesAMigratedStore(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bus.db")
	st, err := sqlite.Open(path, true)
	if err != nil {
		t.Fatal(err)
	}
	bus := core.New()
	if err := bus.Persistence(st); err != nil {
		t.Fatal(err)
	}
	if err := bus.EstablishDaemon("parf", map[string]string{}); err != nil {
		t.Fatal(err)
	}
	if err := bus.EstablishDaemonAgent("parf.us"); err != nil {
		t.Fatal(err)
	}
	rec, err := bus.Register(protocol.Record{Name: "#voyage@parf.us", Kind: protocol.KindAgent, Owner: "parf"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := bus.Send(protocol.Envelope{From: "parf", To: "#voyage@parf.us", Body: "queued before"}); err != nil {
		t.Fatal(err)
	}
	if err := bus.FlushQueues(true); err != nil {
		t.Fatal(err)
	}
	snap, err := st.Load()
	if err != nil {
		t.Fatal(err)
	}
	var pair ports.CredentialPair
	for _, u := range snap.Users {
		if u.Name == "parf" {
			pair.UserID = u.ID
		}
	}
	pair.AgentID = rec.ID
	tokens, err := auth.Load(st.Tokens())
	if err != nil {
		t.Fatal(err)
	}
	first, err := tokens.IssuePair("#voyage@parf.us", pair)
	if err != nil {
		t.Fatal(err)
	}
	second, err := tokens.IssuePair("#voyage@parf.us", pair)
	if err != nil {
		t.Fatal(err)
	}
	st.Close()

	if code, out := runBare(t, "--db="+path, "--socket=", "--only=#voyage"); code != 0 || !strings.Contains(out, "messages.queue: #voyage@parf.us -> #voyage (1 rows)") {
		t.Fatalf("%d %s", code, out)
	}

	st, err = sqlite.Open(path, false)
	if err != nil {
		t.Fatal(err)
	}
	snap, err = st.Load()
	if err != nil {
		t.Fatal(err)
	}
	bus = core.New()
	if err := bus.Restore(snap); err != nil {
		t.Fatalf("the daemon refuses the migrated store: %v", err)
	}
	tokens, err = auth.Load(st.Tokens())
	if err != nil {
		t.Fatalf("the daemon refuses the migrated credentials: %v", err)
	}
	for _, tok := range []string{first, second} {
		if who, ok := tokens.Principal(tok); !ok || who != "#voyage" {
			t.Errorf("a token issued before names %q %v", who, ok)
		}
	}
	consume := func() string {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		e, err := bus.Consume(ctx, "#voyage", "", "", false, false)
		if err != nil {
			t.Fatalf("consume as #voyage: %v", err)
		}
		return e.Body
	}
	if got := consume(); got != "queued before" {
		t.Fatalf("queued before the run: %q", got)
	}
	if _, err := bus.Send(protocol.Envelope{From: "parf", To: "#voyage@parf.us", Body: "old spelling"}); err != nil {
		t.Fatalf("a send to the old spelling: %v", err)
	}
	if got := consume(); got != "old spelling" {
		t.Fatalf("sent to the old spelling: %q", got)
	}
	st.Close()
	if code, out := runBare(t, "--db="+path, "--socket=", "--only=#voyage"); code != 0 || !strings.Contains(out, "0 changes written") {
		t.Fatalf("a second run: %d %s", code, out)
	}
}

// A listing that cannot be made is a failure, never an empty success.
func TestBareNamesListingFailsWithTheRun(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bus.db")
	st, err := sqlite.Open(path, true)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Commit(ports.Change{Users: map[string]*protocol.User{"parf": {Name: "parf", ID: 100}}, Records: map[string]*protocol.Record{
		core.DaemonAgent: {Name: core.DaemonAgent, ID: 1, Owner: "parf", Kind: protocol.KindAgent},
	}}); err != nil {
		t.Fatal(err)
	}
	st.Close()
	if code, out := runBare(t, "--db="+path, "--dry-run"); code != 1 || !strings.Contains(out, "no realm") {
		t.Fatalf("%d %s", code, out)
	}
}

// Grants keep their meaning across the run: the daemon, restoring the
// migrated store, admits a moved caller through an unmoved record's ACL,
// an unmoved caller through the moved record's, and a moved group member
// through a group grant.
func TestTheDaemonAdmitsTheSameCallersAfterTheRun(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bus.db")
	st, err := sqlite.Open(path, true)
	if err != nil {
		t.Fatal(err)
	}
	bus := core.New()
	if err := bus.Persistence(st); err != nil {
		t.Fatal(err)
	}
	if err := bus.EstablishDaemon("parf", map[string]string{}); err != nil {
		t.Fatal(err)
	}
	if err := bus.EstablishDaemonAgent("parf.us"); err != nil {
		t.Fatal(err)
	}
	for _, r := range []protocol.Record{
		{Name: "#voyage@parf.us", Kind: protocol.KindAgent, Owner: "parf"},
		{Name: "#mdhouse@parf.us", Kind: protocol.KindAgent, Owner: "parf", Allow: []string{"#voyage@parf.us(write)"}},
		{Name: "@crew", Kind: protocol.KindGroup, Owner: "parf", Allow: []string{"#voyage@parf.us"}},
		{Name: "#crewonly@parf.us", Kind: protocol.KindAgent, Owner: "parf", Allow: []string{"@crew"}},
	} {
		if _, err := bus.Register(r); err != nil {
			t.Fatalf("%s: %v", r.Name, err)
		}
	}
	if _, err := bus.Manage("parf", core.Management{Name: "#voyage@parf.us", Allow: &[]string{"#mdhouse@parf.us"}}); err != nil {
		t.Fatal(err)
	}
	admitted := func(b *core.Bus, from, to string) bool {
		_, err := b.Send(protocol.Envelope{From: from, To: to, Body: "x"})
		return err == nil
	}
	cases := []struct {
		from, to string
		want     bool
	}{
		{"#voyage@parf.us", "#mdhouse@parf.us", true},
		{"#mdhouse@parf.us", "#voyage@parf.us", true},
		{"#voyage@parf.us", "#crewonly@parf.us", true},
		{"#mdhouse@parf.us", "#crewonly@parf.us", false},
	}
	for _, c := range cases {
		if got := admitted(bus, c.from, c.to); got != c.want {
			t.Fatalf("before the run, %s to %s: %v", c.from, c.to, got)
		}
	}
	if err := bus.FlushQueues(true); err != nil {
		t.Fatal(err)
	}
	st.Close()
	if code, out := runBare(t, "--db="+path, "--socket=", "--only=#voyage", "--only=#crewonly"); code != 0 {
		t.Fatalf("%d %s", code, out)
	}
	st, err = sqlite.Open(path, false)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	snap, err := st.Load()
	if err != nil {
		t.Fatal(err)
	}
	bus = core.New()
	if err := bus.Restore(snap); err != nil {
		t.Fatal(err)
	}
	moved := map[string]string{"#voyage@parf.us": "#voyage", "#crewonly@parf.us": "#crewonly"}
	for _, c := range cases {
		from, to := c.from, c.to
		if m, ok := moved[from]; ok {
			from = m
		}
		if m, ok := moved[to]; ok {
			to = m
		}
		if got := admitted(bus, from, to); got != c.want {
			t.Errorf("after the run, %s to %s: %v, want %v", from, to, got, c.want)
		}
	}
}
