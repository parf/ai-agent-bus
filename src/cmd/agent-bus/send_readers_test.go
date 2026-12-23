package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/parf/ai-agent-bus/internal/protocol"
)

func TestSendPrintsTheReaderCountAndWarnsOnObservedZero(t *testing.T) {
	for _, tc := range []struct {
		name, response string
		warning        bool
	}{
		{"idle", `{"message_id":"fixture","to":"#svc@h","readers":0}`, true},
		{"waiting", `{"message_id":"fixture","to":"#svc@h","readers":2}`, false},
		{"mounted", `{"message_id":"fixture","to":"#remote:svc@h"}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := protocolTestServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "POST" || r.URL.Path != "/send" {
					t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
				}
				_, _ = w.Write([]byte(tc.response))
			}))
			defer server.Close()
			ctx := t.Context()
			cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestFlagCLIHelper$", "--", "send", "#svc@h", "hi")
			cmd.Env = append(os.Environ(), "AB_CLI_FLAG_HELPER=1", "AGENT_BUS_ADDR="+server.URL,
				"AGENT_BUS_TOKEN=fixture", "XDG_CACHE_HOME="+t.TempDir())
			var stderr bytes.Buffer
			cmd.Stderr = &stderr
			out, err := cmd.Output()
			var result protocol.SendResult
			if err != nil || json.Unmarshal(out, &result) != nil || string(out) != tc.response {
				t.Fatalf("send result = %q, stderr = %q, err = %v", out, &stderr, err)
			}
			if got := strings.Contains(stderr.String(), "no read is waiting on #svc@h now"); got != tc.warning {
				t.Fatalf("warning = %v (want %v): %s", got, tc.warning, &stderr)
			}
		})
	}
}

func TestCallReportsReaderCutoffWithoutResending(t *testing.T) {
	var sends atomic.Int32
	server := protocolTestServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/status":
			_, _ = w.Write([]byte(`{"you":"#caller@h"}`))
		case "/lookup":
			_, _ = w.Write([]byte(`{"name":"#caller@h"}`))
		case "/send":
			sends.Add(1)
			_, _ = w.Write([]byte(`{"message_id":"keep-me","to":"#svc@h","readers":0}`))
		case "/consume":
			if got := r.URL.Query().Get("call"); got != "keep-me" {
				t.Errorf("call watches message %q, want keep-me", got)
			}
			w.WriteHeader(http.StatusConflict)
			_, _ = w.Write([]byte(`{"error":"no read is waiting on #svc@h now","kind":"no_readers"}`))
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestFlagCLIHelper$", "--", "call", "#svc@h", "--wait=1m", "hi")
	cmd.Env = append(os.Environ(), "AB_CLI_FLAG_HELPER=1", "AGENT_BUS_ADDR="+server.URL, "AGENT_BUS_TOKEN=fixture",
		"AGENT_BUS_NAME=#caller@h", "XDG_CACHE_HOME="+t.TempDir())
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err == nil || len(out) != 0 || !strings.Contains(stderr.String(), "no read is waiting on #svc@h now") ||
		!strings.Contains(stderr.String(), "keep-me") || !strings.Contains(stderr.String(), "still queued") {
		t.Fatalf("call stdout=%q stderr=%q err=%v", out, &stderr, err)
	}
	if n := sends.Load(); n != 1 {
		t.Fatalf("call sent %d requests, want one", n)
	}
}

// A daemon that refuses the wait has already accepted the message: the call has
// no answer, and nothing says the message was refused.
func TestARefusedWaitIsNotARefusedMessage(t *testing.T) {
	for path, group := range map[string]string{"/send": "Refused:", "/consume": "No answer:"} {
		server := protocolTestServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.URL.Path == path:
				w.WriteHeader(http.StatusForbidden)
				_, _ = w.Write([]byte("not for you"))
			case r.URL.Path == "/ls":
				_, _ = w.Write([]byte(`[{"name":"#svc@h","kind":"agent","tags":["fleet"]}]`))
			case r.URL.Path == "/send":
				_, _ = w.Write([]byte(`{"message_id":"kept","to":"#svc@h","readers":1}`))
			default:
				_, _ = w.Write([]byte(`{"you":"#caller@h","name":"#caller@h"}`))
			}
		}))
		cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestFlagCLIHelper$", "--", "call", "--tagged=fleet", "--wait=5s", "hi")
		cmd.Env = append(os.Environ(), "AB_CLI_FLAG_HELPER=1", "AGENT_BUS_ADDR="+server.URL, "AGENT_BUS_TOKEN=fixture",
			"AGENT_BUS_NAME=#caller@h", "XDG_CACHE_HOME="+t.TempDir())
		out, err := cmd.Output()
		server.Close()
		if err == nil || !strings.Contains(string(out), group+"\n- #svc@h: not for you\n") {
			t.Errorf("%s refused: %v, want it under %q: %s", path, err, group, out)
		}
	}
}
