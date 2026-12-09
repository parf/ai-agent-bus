package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"strings"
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
