package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/parf/ai-agent-bus/internal/api"
)

// bareDaemon answers /status as each token's principal and /lookup as the
// migrated store does: #old is bare now, #kept stays in its realm, #stolen
// is bare but only another principal's token sees it, #theirs is bob's.
func bareDaemon(t *testing.T, asked map[string]int, mu *sync.Mutex) *httptest.Server {
	who := map[string]string{"tok-old": "#old", "tok-kept": "#kept@h", "tok-other": "#other", "tok-theirs": "#theirs", "tok-busy": "#busy", "tok-gone": "#gone@h"}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		tok := req.Header.Get(api.HeaderToken)
		if req.URL.Path == "/status" {
			io.WriteString(w, `{"you":"`+who[tok]+`"}`)
			return
		}
		n := req.URL.Query().Get("name")
		mu.Lock()
		asked[n+" "+tok]++
		mu.Unlock()
		switch n {
		case "#old@h":
			io.WriteString(w, `{"name":"#old","owner":"alice@h"}`)
		case "#kept@h":
			io.WriteString(w, `{"name":"#kept@h","owner":"alice@h"}`)
		case "#stolen@h":
			io.WriteString(w, `{"name":"#stolen","owner":"alice@h"}`)
		case "#theirs@h":
			io.WriteString(w, `{"name":"#theirs","owner":"bob@h"}`)
		case "#busy@h":
			http.Error(w, `{"error":"the store is busy"}`, http.StatusServiceUnavailable)
		default:
			http.Error(w, `{"error":"no such name"}`, http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

// After the store migration the daemon names a moved record bare: its token
// moves to the bare file and the runner names the agent bare. A record left
// in its realm, one the daemon does not know, one it cannot answer for, a
// token that is another principal's, a record another person owns, and a
// bare file already kept all stay as they are (SN1).
func TestATokenMovesToItsBareFileOnceTheDaemonNamesItsRecordBare(t *testing.T) {
	var mu sync.Mutex
	asked := map[string]int{}
	srv := bareDaemon(t, asked, &mu)
	var said strings.Builder
	r := &runner{name: "#runner", realm: "h", person: "alice@h", pairs: true, host: t.TempDir(), say: &said, bus: &client{http: srv.Client(), base: srv.URL, token: "tok-runner"}}
	dir := filepath.Join(r.host, "tokens")
	kept := map[string]string{"%23kept@h": "tok-kept", "%23gone@h": "tok-gone", "%23busy@h": "tok-busy", "%23both@h": "tok-stale", "%23both": "tok-both", "%23stolen@h": "tok-other", "%23theirs@h": "tok-theirs"}
	for file, tok := range kept {
		if err := keep(filepath.Join(dir, file), tok); err != nil {
			t.Fatal(err)
		}
	}
	if err := keep(filepath.Join(dir, "%23old@h"), "tok-old"); err != nil {
		t.Fatal(err)
	}
	r.bareTokenFiles(nil)
	read := func(file string) string {
		b, err := os.ReadFile(filepath.Join(dir, file))
		if err != nil {
			return ""
		}
		return strings.TrimSpace(string(b))
	}
	if read("%23old") != "tok-old" || read("%23old@h") != "" {
		t.Fatalf("#old's token did not move: bare %q, old %q", read("%23old"), read("%23old@h"))
	}
	if asked["#old@h tok-old"] != 1 {
		t.Fatalf("not asked with the agent's own token: %v", asked)
	}
	for file, tok := range kept {
		if read(file) != tok {
			t.Errorf("%s changed: %q", file, read(file))
		}
	}
	for _, file := range []string{"%23kept", "%23gone", "%23busy", "%23stolen", "%23theirs"} {
		if read(file) != "" {
			t.Errorf("%s was made", file)
		}
	}
	if asked["#both@h tok-stale"] != 0 {
		t.Error("asked for a name whose bare file is kept")
	}
	if got := r.agentName(installed{Key: "old"}); got != "#old" {
		t.Errorf("moved agent named %s", got)
	}
	if got := r.agentName(installed{Key: "kept"}); got != "#kept@h" {
		t.Errorf("unmoved agent named %s", got)
	}
	if !strings.Contains(said.String(), "#old@h is #old now; its token moved to") || !strings.Contains(said.String(), "whether #busy@h is bare now") {
		t.Errorf("said %q", said.String())
	}
	// A definite answer is not asked for again until the next start; a
	// failed one is.
	r.bareTokenFiles(nil)
	for q, want := range map[string]int{"#kept@h tok-kept": 1, "#stolen@h tok-other": 1, "#theirs@h tok-theirs": 1, "#busy@h tok-busy": 2} {
		if asked[q] != want {
			t.Errorf("%s asked %d times, want %d", q, asked[q], want)
		}
	}
	// A runner whose daemon does not pair asks nothing and moves nothing.
	unpaired := &runner{name: "#runner", realm: "h", pairs: false, host: r.host, say: io.Discard, bus: r.bus}
	before := len(asked)
	unpaired.bareTokenFiles(nil)
	if len(asked) != before {
		t.Error("an unpaired runner asked")
	}
}

// The start and every reload make the move before the agents are served.
func TestReloadMovesATokenToItsBareFile(t *testing.T) {
	var mu sync.Mutex
	srv := bareDaemon(t, map[string]int{}, &mu)
	r := &runner{name: "#runner", realm: "h", person: "alice@h", pairs: true, host: t.TempDir(), agents: t.TempDir(), say: io.Discard, served: map[string]*served{}, bus: &client{http: srv.Client(), base: srv.URL, token: "tok-runner"}}
	if err := keep(filepath.Join(r.host, "tokens", "%23old@h"), "tok-old"); err != nil {
		t.Fatal(err)
	}
	r.reload()
	if _, err := os.Stat(filepath.Join(r.host, "tokens", "%23old")); err != nil {
		t.Fatalf("reload left the token under #old@h: %v", err)
	}
}
