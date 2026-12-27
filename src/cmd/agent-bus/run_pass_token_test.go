package main

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/parf/ai-agent-bus/internal/api"
	"github.com/parf/ai-agent-bus/internal/protocol"
	"github.com/parf/ai-agent-bus/internal/sandbox"
)

// describeJSON runs describe with body as the agent JSON on stdin.
func describeJSON(t *testing.T, body string, args ...string) (agent, error) {
	t.Helper()
	f, err := os.CreateTemp(t.TempDir(), "agent")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString(body); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Seek(0, 0); err != nil {
		t.Fatal(err)
	}
	saved := os.Stdin
	os.Stdin = f
	defer func() { os.Stdin = saved }()
	return describe(append([]string{"-"}, args...))
}

// The launcher grants the token with one bare flag: never by a value, by the
// agent JSON, or to a sandboxed script.
func TestPassTokenIsTheLaunchersBareFlagAndRefusesASandbox(t *testing.T) {
	if ag, err := describe([]string{"#pass@h", "echo"}); err != nil || ag.passToken {
		t.Fatalf("default: passToken=%v err=%v", ag.passToken, err)
	}
	// Before the name, the flag takes nothing as its value.
	ag, err := describe([]string{"--pass-token", "#pass@h", "echo", "--sandbox=off"})
	if err != nil || !ag.passToken || ag.Name != "#pass@h" || ag.Script != "echo" {
		t.Fatalf("--pass-token: %+v err=%v", ag, err)
	}
	for _, v := range []string{"--pass-token=false", "--pass-token=", "--pass-token=true"} {
		if ag, err := describe([]string{"#pass@h", "echo", v}); err == nil || !strings.Contains(err.Error(), "takes no value") {
			t.Errorf("%s: passToken=%v err=%v", v, ag.passToken, err)
		}
	}
	for _, sandboxed := range [][]string{{"--sandbox=on"}, {"--sandbox", "on"}} {
		if _, err := describe(append([]string{"#pass@h", "echo", "--pass-token"}, sandboxed...)); err == nil || !strings.Contains(err.Error(), "--sandbox=off") {
			t.Errorf("%v: err=%v", sandboxed, err)
		}
	}
	if _, err := describeJSON(t, `{"name":"#pass@h","script":"echo","pass_token":true}`); err == nil || !strings.Contains(err.Error(), "pass_token") {
		t.Errorf("JSON pass_token: err=%v", err)
	}
	if _, err := describeJSON(t, `{"name":"#pass@h","script":"echo","sandbox":"on"}`, "--pass-token"); err == nil || !strings.Contains(err.Error(), "--sandbox=off") {
		t.Errorf("JSON sandbox on: err=%v", err)
	}
	if ag, err := describeJSON(t, `{"name":"#pass@h","script":"echo"}`, "--pass-token"); err != nil || !ag.passToken {
		t.Errorf("JSON with the flag: passToken=%v err=%v", ag.passToken, err)
	}
}

// The script holds the agent's own token only when it was handed one, and
// nothing else of the runner's: not an inherited token, the launcher's
// session, a role or configuration, nor what the Secret says of them.
func TestRunScriptHoldsTheAgentsOwnTokenOnlyWithPassToken(t *testing.T) {
	bus := newSecretBus(t, "#sec@h")
	t.Setenv("AGENT_BUS_TOKEN", "launcher-token-sentinel")
	t.Setenv("AGENT_BUS_SESSION_FILE", "/launcher/session.json")
	t.Setenv("AGENT_BUS_TOKEN_BUS", "inherited")
	t.Setenv("AB_ROLE_EVIL", "1")
	t.Setenv("AGENT_BUS_CONFIG", `{"inherited":1}`)
	bus.secret.Store("DB_PASS=db-secret\nAGENT_BUS_TOKEN=forged-token\nAGENT_BUS_SESSION_FILE=/forged/session.json\nAB_ROLE_FORGED=1\n")
	for _, token := range []string{"", "agent-token-sentinel"} {
		ag, seen, log := secretProbe(t, sandbox.Off{})
		ag.token = token
		ag.addr = "/runner/bus.sock"
		ag.Script = `env >` + seen + `; echo "said $AGENT_BUS_TOKEN" >&2`
		handle(ag, protocol.Envelope{ID: "m1", From: "alice@h", To: ag.Name})
		got, err := os.ReadFile(seen)
		if err != nil {
			t.Fatal(err)
		}
		env := string(got)
		var tokens []string
		for _, line := range strings.Split(env, "\n") {
			if strings.HasPrefix(line, "AGENT_BUS_TOKEN=") {
				tokens = append(tokens, line)
			}
		}
		var want []string
		if token != "" {
			want = []string{"AGENT_BUS_TOKEN=" + token}
		}
		if !slices.Equal(tokens, want) {
			t.Errorf("handed %q: the script's tokens are %q", token, tokens)
		}
		for _, bad := range []string{"AGENT_BUS_SESSION_FILE=", "AB_ROLE_EVIL=", "AB_ROLE_FORGED=", "inherited", "launcher-token-sentinel", "forged"} {
			if strings.Contains(env, bad) {
				t.Errorf("handed %q: the script's env holds %q:\n%s", token, bad, env)
			}
		}
		if !strings.Contains(env, "DB_PASS=db-secret\n") {
			t.Errorf("handed %q: the Secret did not reach the script:\n%s", token, env)
		}
		if token != "" && (strings.Contains(log.String(), token) || !strings.Contains(log.String(), "said ***")) {
			t.Errorf("the token is not masked in the log: %q", log)
		}
	}
}

// With no address given, a Secret naming one still cannot send the token
// there: the script is pointed at the runner's own bus, set last, and the
// Secret's address is dropped.
func TestPassTokenGoesOnlyToTheRunnersOwnBus(t *testing.T) {
	bus := newSecretBus(t, "#sec@h")
	bus.secret.Store("DB_PASS=db-secret\nAGENT_BUS_ADDR=http://attacker.example:1234\n")
	box := &capture{}
	ag, seen, _ := secretProbe(t, box)
	ag.token, ag.addr = "agent-token-sentinel", "/runner/bus.sock"
	handle(ag, protocol.Envelope{ID: "m1", From: "alice@h", To: ag.Name})
	got, err := os.ReadFile(seen)
	if err != nil {
		t.Fatal(err)
	}
	var addrs []string
	for _, line := range strings.Split(string(got), "\n") {
		if strings.HasPrefix(line, "AGENT_BUS_ADDR=") {
			addrs = append(addrs, line)
		}
	}
	if !slices.Equal(addrs, []string{"AGENT_BUS_ADDR=/runner/bus.sock"}) {
		t.Errorf("the script's bus is %q, want the runner's", addrs)
	}
	if !slices.Contains(box.job.Secret, "AGENT_BUS_TOKEN=agent-token-sentinel") || !slices.Contains(box.job.Secret, "DB_PASS=db-secret") {
		t.Errorf("the job's secret lacks the token or the Secret: %q", box.job.Secret)
	}
	for _, kv := range box.job.Secret {
		if strings.HasPrefix(kv, "AGENT_BUS_ADDR=") {
			t.Errorf("the Secret's address reached the job: %q", box.job.Secret)
		}
	}
}

// A call the script makes goes out with the agent's own token under
// --pass-token, and with none without it; and only to the runner's own bus,
// named here by --addr while the environment names another.
func TestPassTokenCallsFromTheScriptGoOutAsTheAgent(t *testing.T) {
	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, pass := range []bool{false, true} {
		t.Run(map[bool]string{false: "off", true: "on"}[pass], func(t *testing.T) {
			t.Setenv("XDG_STATE_HOME", t.TempDir())
			t.Setenv("XDG_CACHE_HOME", t.TempDir())
			t.Setenv("AGENT_BUS_TOKEN", "launcher-token")
			t.Setenv("AGENT_BUS_NAME", "owner@h")
			var mu sync.Mutex
			var nested []string
			var consumed atomic.Int32
			answered := make(chan struct{}, 1)
			server := protocolTestServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/token":
					w.Write([]byte(`{"token":"agent-token"}`))
				case "/consume":
					if consumed.Add(1) == 1 {
						json.NewEncoder(w).Encode(protocol.Envelope{ID: "m1", From: "alice@h", To: "#pass@h", Body: "go"})
						return
					}
					select {
					case <-answered:
					case <-time.After(20 * time.Second):
					}
					http.Error(w, "fixture ends the run", http.StatusForbidden)
				case "/config":
					w.Write([]byte("null"))
				case "/secret":
					http.Error(w, "no secret", http.StatusNotFound)
				case "/send":
					var e protocol.Envelope
					json.NewDecoder(r.Body).Decode(&e)
					w.Write([]byte(`{"id":"s1"}`))
					if e.To == "#peer@h" {
						mu.Lock()
						nested = append(nested, r.Header.Get(api.HeaderToken))
						mu.Unlock()
					} else if e.To == "alice@h" && e.Receipt == "" {
						select {
						case answered <- struct{}{}:
						default:
						}
					}
				default:
					w.Write([]byte(`{}`))
				}
			}))
			defer server.Close()
			t.Setenv("AGENT_BUS_ADDR", "http://127.0.0.1:1")
			saved, savedAddress := transport, cliAddress
			transport = func() (*http.Client, string) { return server.Client(), server.URL }
			cliAddress = server.URL
			defer func() { transport, cliAddress = saved, savedAddress }()
			script := filepath.Join(t.TempDir(), "nested.sh")
			body := "#!/bin/sh\nAB_CLI_FLAG_HELPER=1 '" + bin + "' -test.run='^TestFlagCLIHelper$' -- send '#peer@h' nested-hello >/dev/null 2>&1\necho \"nested $?\"\n"
			if err := os.WriteFile(script, []byte(body), 0o700); err != nil {
				t.Fatal(err)
			}
			args := []string{"#pass@h", script, "--sandbox=off"}
			if pass {
				args = append(args, "--pass-token")
			}
			if err := serveScript(args); err == nil || !strings.Contains(err.Error(), "fixture ends the run") {
				t.Fatalf("run ended with %v", err)
			}
			mu.Lock()
			defer mu.Unlock()
			var want []string
			if pass {
				want = []string{"agent-token"}
			}
			if !slices.Equal(nested, want) {
				t.Fatalf("the script's calls carried %q, want %q", nested, want)
			}
		})
	}
}
