package main

import (
	"bytes"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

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
	daemon := &protocol.Record{Name: core.DaemonAgent, ID: 1, Owner: "parf", Kind: protocol.KindAgent, Config: json.RawMessage(`{"realm":"parf.us"}`)}
	ch := ports.Change{Users: map[string]*protocol.User{"parf": {Name: "parf", ID: 100}}, Records: map[string]*protocol.Record{
		daemon.Name:        daemon,
		"#voyage@parf.us":  {Name: "#voyage@parf.us", ID: 2, Owner: "parf", Kind: protocol.KindAgent},
		"#mdhouse@parf.us": {Name: "#mdhouse@parf.us", ID: 3, Owner: "parf", Kind: protocol.KindAgent, Allow: []string{"#voyage@parf.us(write)"}},
	}}
	if err := st.Commit(ch); err != nil {
		t.Fatal(err)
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
	if code != 0 || !strings.Contains(out, "record #voyage@parf.us: #voyage@parf.us -> #voyage") || !strings.Contains(out, "record #mdhouse@parf.us allow: #voyage@parf.us(write) -> #voyage(write)") {
		t.Fatalf("%d %s", code, out)
	}
	if got := names(t, path); !strings.Contains(got, "#voyage ") || !strings.Contains(got, "#mdhouse@parf.us #voyage(write)") {
		t.Fatal(got)
	}
}
