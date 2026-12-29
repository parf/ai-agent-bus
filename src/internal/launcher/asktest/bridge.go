// Package asktest stands in for the runner and the account socket during a
// launcher test. No real account, provider or daemon is involved.
package asktest

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const name = "#bus/ask-ai-owner@test"

type Bridge struct {
	Home       string
	Env        []string
	listener   *net.UnixListener
	registered atomic.Bool
}

func Start(t *testing.T, kind, bin string) *Bridge {
	t.Helper()
	home, err := os.MkdirTemp("", "ask-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(home) })
	socket := func(file string) *net.UnixListener {
		l, err := net.ListenUnix("unix", &net.UnixAddr{Name: filepath.Join(home, file), Net: "unix"})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { l.Close() })
		return l
	}
	b := &Bridge{Home: home, listener: socket("bridge")}
	account := socket("user-owner.sock")
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Name  string
			Allow []string
		}
		switch r.URL.Path {
		case "/identity":
			fmt.Fprint(w, `{"protocol":1,"protocol_min":1}`)
		case "/status":
			who := "owner@test"
			if r.Header.Get("X-Agent-Bus-Token") == "fixture" {
				who = name
			}
			json.NewEncoder(w).Encode(map[string]string{"you": who})
		case "/ls":
			fmt.Fprint(w, "[]")
		case "/register":
			if json.NewDecoder(r.Body).Decode(&body) != nil || body.Name != name || body.Allow == nil || len(body.Allow) != 0 {
				t.Error("expected only the fixed, owner-only registration")
			}
			b.registered.Store(true)
			fmt.Fprint(w, "{}")
		case "/token":
			if kind != "claude" || json.NewDecoder(r.Body).Decode(&body) != nil || body.Name != name {
				t.Error("unexpected token request")
			}
			fmt.Fprint(w, `{"token":"fixture"}`)
		default:
			t.Errorf("unexpected bus path %s", r.URL.Path)
			w.WriteHeader(404)
		}
	})}
	go server.Serve(account)
	t.Cleanup(func() { server.Close() })
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	b.Env = []string{"HOME=" + home, "PATH=/usr/bin:/bin", "USER=owner", "LOGNAME=owner",
		strings.ToUpper(kind) + "_BIN=" + bin, "AGENT_BUS_NAME=" + name, "AGENT_BUS_ADDR=" + account.Addr().String(),
		"AGENT_BUS_ASK_AI_BRIDGE=" + b.listener.Addr().String(), "ASK_AI_CLI=" + exe, "ASK_AI_MCP=" + exe, "ASK_AI_MCP_ENTRY=mcp", "ASK_AI_NO_SYSTEM_ADMIN_MCP=1"}
	return b
}

// AcceptRaw takes the bridge's next connection without the ready and prompt
// exchange, for a test that reads the packets themselves. deadline bounds the
// accept and lets the caller bound its reads.
func (b *Bridge) AcceptRaw(deadline time.Time) (net.Conn, error) {
	b.listener.SetDeadline(deadline)
	return b.listener.Accept()
}

func (b *Bridge) Exchange(t *testing.T, wantID, question, wantAnswer string) {	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	b.listener.SetDeadline(deadline)
	conn, err := b.listener.Accept()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	conn.SetDeadline(deadline)
	dec := json.NewDecoder(conn)
	check := func(kind, id, text string) {
		t.Helper()
		var p struct{ Kind, ID, Text string }
		if err := dec.Decode(&p); err != nil {
			t.Fatal(err)
		}
		if p.Kind != kind || p.ID != id || p.Text != text {
			t.Fatalf("expected %s %s %q, got %+v", kind, id, text, p)
		}
	}
	check("ready", wantID, "")
	if !b.registered.Load() {
		t.Fatal("ready before registration")
	}
	const id = "ABCDEFGHIJKLMNOPQRSTUVWXYZ"
	if err := json.NewEncoder(conn).Encode(map[string]string{"kind": "prompt", "id": id, "text": question}); err != nil {
		t.Fatal(err)
	}
	check("answer", id, wantAnswer)
	if err := os.WriteFile(filepath.Join(b.Home, "done"), nil, 0600); err != nil {
		t.Fatal(err)
	}
}
