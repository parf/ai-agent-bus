//go:build linux

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/parf/ai-agent-bus/internal/api"
	"github.com/parf/ai-agent-bus/internal/auth"
	"github.com/parf/ai-agent-bus/internal/core"
	"github.com/parf/ai-agent-bus/internal/protocol"
	"github.com/parf/ai-agent-bus/internal/store/memory"
)

// cliStdin runs the CLI like cliPresentation, with stdin given.
func cliStdin(t *testing.T, address, token, stdin string, args ...string) (string, string, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], append([]string{"-test.run=^TestFlagCLIHelper$", "--"}, args...)...)
	for _, entry := range os.Environ() {
		if !strings.HasPrefix(entry, "AGENT_BUS_") {
			cmd.Env = append(cmd.Env, entry)
		}
	}
	cmd.Env = append(cmd.Env, "AB_CLI_FLAG_HELPER=1", "AB_SESSION_FILE_FIXTURE=1", "GORACE=atexit_sleep_ms=0",
		"XDG_CACHE_HOME="+t.TempDir(), "XDG_STATE_HOME="+filepath.Join(t.TempDir(), "state"),
		"AGENT_BUS_ADDR="+address, "AGENT_BUS_TOKEN="+token)
	var stdout, stderr bytes.Buffer
	cmd.Stdin, cmd.Stdout, cmd.Stderr = strings.NewReader(stdin), &stdout, &stderr
	err := cmd.Run()
	return stdout.String(), stderr.String(), err
}

func TestCallDashSendsStdinAsTheBody(t *testing.T) {
	b := core.New()
	tokens, err := auth.Load(memory.NewTokens())
	if err != nil {
		t.Fatal(err)
	}
	daemon := api.New(b, tokens, "owner@h")
	defer daemon.Close()
	var sentSize atomic.Int64
	handler := daemon.Handler()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" && r.URL.Path == "/send" {
			sentSize.Store(r.ContentLength)
		}
		handler.ServeHTTP(w, r)
	}))
	defer server.Close()
	if _, err := b.SetUser("owner@h", protocol.User{Name: "bob@h", PersonName: "Bob"}, true); err != nil {
		t.Fatal(err)
	}
	token, err := tokens.Issue("bob@h")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.Register(protocol.Record{Name: "#echo@h", Kind: protocol.KindAgent, Owner: "owner@h", Allow: []string{"bob@h"}}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			e, err := b.Consume(ctx, "#echo@h", "", "", false, false)
			if err != nil {
				return
			}
			if _, err := b.Send(protocol.Envelope{From: e.To, To: e.From, Topic: e.Topic, Tag: e.Tag, Re: e.ID, Body: e.Body}); err != nil {
				return
			}
		}
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Error("echo agent failed to stop")
		}
	})
	// Past the 128 KiB a single argument may hold, as base64 audio soon is.
	big := strings.Repeat("QUJD", 50000) + "\n"
	for _, c := range []struct{ name, stdin, want string }{
		{"long body from stdin", big, big},
		{"stdin as given, newline kept", "status\n", "status\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			out, stderr, err := cliStdin(t, server.URL, token, c.stdin, "call", "#echo@h", "-", "--body", "--wait=2s")
			if err != nil || stderr != "" || out != c.want+"\n" {
				t.Fatalf("call - must send stdin: err=%v stderr=%q got %d bytes %q", err, stderr, len(out), out[:min(len(out), 40)])
			}
		})
	}
	// A dash among other words is text, and stdin is not read.
	out, _, err := cliStdin(t, server.URL, token, "ignored", "call", "#echo@h", "a", "-", "--body", "--wait=2s")
	if err != nil || out != "a -\n" {
		t.Fatalf("a dash among words is text: err=%v out=%q", err, out)
	}
	t.Run("escaping exceeds the wire limit", func(t *testing.T) {
		sentSize.Store(0)
		out, stderr, err := cliStdin(t, server.URL, token, strings.Repeat("<", 200000), "call", "#echo@h", "-", "--wait=2s")
		size := sentSize.Load()
		want := fmt.Sprintf("JSON request body is %d bytes; limit is 1048576 bytes", size)
		if err == nil || out != "" || size <= 1<<20 || !strings.Contains(stderr, want) {
			t.Fatalf("escaped request size %d: err=%v stdout=%q stderr=%q, want %q", size, err, out, stderr, want)
		}
	})
	t.Run("oversized stdin is refused before send", func(t *testing.T) {
		sentSize.Store(0)
		out, stderr, err := cliStdin(t, server.URL, token, strings.Repeat("x", 2<<20), "call", "#echo@h", "-", "--wait=2s")
		if err == nil || out != "" || sentSize.Load() != 0 || !strings.Contains(stderr, "stdin body is at least 1048577 bytes; JSON request limit is 1048576 bytes") {
			t.Fatalf("oversized stdin: err=%v sent=%d stdout=%q stderr=%q", err, sentSize.Load(), out, stderr)
		}
	})
}

func TestSendDashSendsStdinAsTheBody(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{"single dash", []string{"-"}, "probe\nsecond line\n"},
		{"dash among words", []string{"event", "-"}, "event -"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := protocolTestServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var e protocol.Envelope
				if r.Method != "POST" || r.URL.Path != "/send" || json.NewDecoder(r.Body).Decode(&e) != nil {
					t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
				} else if e.Body != tc.want || e.Topic != "watch-probe" {
					t.Errorf("topic %q body %q, want watch-probe %q", e.Topic, e.Body, tc.want)
				}
				_, _ = w.Write([]byte(`{"message_id":"fixture","to":"#svc@h","readers":1}`))
			}))
			defer server.Close()
			args := append([]string{"send", "#svc@h", "--topic=watch-probe"}, tc.args...)
			_, stderr, err := cliStdin(t, server.URL, "fixture", "probe\nsecond line\n", args...)
			if err != nil || stderr != "" {
				t.Fatalf("send: err=%v stderr=%q", err, stderr)
			}
		})
	}
}
