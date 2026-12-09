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

// After the store migration the daemon names a moved record bare: its token
// moves to the bare file and the runner names the agent bare. A record left
// in its realm, one the daemon does not know, one it cannot answer for, and a
// bare file already kept all stay as they are (SN1).
func TestATokenMovesToItsBareFileOnceTheDaemonNamesItsRecordBare(t *testing.T) {
	var mu sync.Mutex
	asked := map[string]string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		n := req.URL.Query().Get("name")
		mu.Lock()
		asked[n] = req.Header.Get(api.HeaderToken)
		mu.Unlock()
		switch n {
		case "#old@h":
			io.WriteString(w, `{"name":"#old","owner":"alice@h"}`)
		case "#kept@h":
			io.WriteString(w, `{"name":"#kept@h","owner":"alice@h"}`)
		case "#busy@h":
			http.Error(w, `{"error":"the store is busy"}`, http.StatusServiceUnavailable)
		default:
			http.Error(w, `{"error":"no such name"}`, http.StatusNotFound)
		}
	}))
	defer srv.Close()
	var said strings.Builder
	r := &runner{name: "#runner", realm: "h", pairs: true, host: t.TempDir(), say: &said, bus: &client{http: srv.Client(), base: srv.URL, token: "tok-runner"}}
	dir := filepath.Join(r.host, "tokens")
	for file, tok := range map[string]string{"%23old@h": "tok-old", "%23kept@h": "tok-kept", "%23gone@h": "tok-gone", "%23busy@h": "tok-busy", "%23both@h": "tok-stale", "%23both": "tok-both"} {
		if err := keep(filepath.Join(dir, file), tok); err != nil {
			t.Fatal(err)
		}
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
	if asked["#old@h"] != "tok-old" {
		t.Fatalf("asked with %q, not the agent's own token", asked["#old@h"])
	}
	for file, tok := range map[string]string{"%23kept@h": "tok-kept", "%23gone@h": "tok-gone", "%23busy@h": "tok-busy", "%23both@h": "tok-stale", "%23both": "tok-both"} {
		if read(file) != tok {
			t.Errorf("%s changed: %q", file, read(file))
		}
	}
	for _, file := range []string{"%23kept", "%23gone", "%23busy"} {
		if read(file) != "" {
			t.Errorf("%s was made", file)
		}
	}
	if _, both := asked["#both@h"]; both {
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
	// A runner whose daemon does not pair asks nothing and moves nothing.
	unpaired := *r
	unpaired.pairs = false
	before := len(asked)
	unpaired.bareTokenFiles(nil)
	if len(asked) != before {
		t.Error("an unpaired runner asked")
	}
}

// The start and every reload make the move before the agents are served.
func TestReloadMovesATokenToItsBareFile(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Query().Get("name") == "#old@h" {
			io.WriteString(w, `{"name":"#old","owner":"alice@h"}`)
			return
		}
		http.Error(w, `{"error":"no such name"}`, http.StatusNotFound)
	}))
	defer srv.Close()
	r := &runner{name: "#runner", realm: "h", pairs: true, host: t.TempDir(), agents: t.TempDir(), say: io.Discard, served: map[string]*served{}, bus: &client{http: srv.Client(), base: srv.URL, token: "tok-runner"}}
	if err := keep(filepath.Join(r.host, "tokens", "%23old@h"), "tok-old"); err != nil {
		t.Fatal(err)
	}
	r.reload()
	if _, err := os.Stat(filepath.Join(r.host, "tokens", "%23old")); err != nil {
		t.Fatalf("reload left the token under #old@h: %v", err)
	}
}

