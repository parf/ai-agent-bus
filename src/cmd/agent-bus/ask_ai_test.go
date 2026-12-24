package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/parf/ai-agent-bus/internal/askai"
	"github.com/parf/ai-agent-bus/internal/protocol"
)

func TestAskAICLIOpensTheUserRunnerSession(t *testing.T) {
	const runner = "#runner/alice-user@h"
	old := transport
	t.Cleanup(func() { transport = old })
	t.Setenv("AGENT_BUS_TOKEN", "fixture")
	// signin: a session waiting at Claude's sign-in, which the CLI attaches to at once.
	for _, state := range []string{askai.Ready, askai.Starting, askai.Disabled, "signin", "invalid"} {
		t.Run(state, func(t *testing.T) {
			var sent protocol.Envelope
			var calls int
			client := &http.Client{Transport: setupTransport(func(r *http.Request) (*http.Response, error) {
				body := "{}"
				switch r.URL.Path {
				case "/identity":
					body = `{"protocol":1,"protocol_min":1}`
				case "/send":
					if err := json.NewDecoder(r.Body).Decode(&sent); err != nil {
						t.Fatal(err)
					}
					body = `{"message_id":"m1"}`
				case "/consume":
					action := askai.Open
					if calls > 0 {
						action = askai.Status
					}
					if sent.To != runner || sent.Body != `ask-ai {"action":"`+action+`"}` {
						t.Fatalf("CLI did not ask the user runner to open the panel session: %+v", sent)
					}
					if r.URL.Query().Get("tag") != sent.Tag || sent.Tag == "" || sent.ReplyTo == nil || sent.ReplyTo.Name != "alice" {
						t.Fatal("CLI is not waiting on its own runner call")
					}
					replyState := state
					if state == askai.Starting && calls > 0 {
						replyState = askai.Ready
					}
					calls++
					reply := askai.Result{State: replyState, Message: askai.DisabledMessage}
					if state == "signin" {
						reply = askai.Result{State: askai.Starting, Login: askai.SignInRequired, Message: "Sign in to Claude"}
					}
					result, _ := json.Marshal(reply)
					raw, _ := json.Marshal(protocol.Envelope{From: runner, Body: string(result)})
					body = string(raw)
				default:
					t.Fatalf("unexpected CLI request %s", r.URL.Path)
				}
				return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}, nil
			})}
			transport = func() (*http.Client, string) { return client, "http://fixture" }
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			err := openAskAI(ctx, "alice", runner, time.Second)
			wantRefusal := map[string]string{
				askai.Disabled: askai.DisabledMessage,
				"invalid": "Your user-account runner did not return a usable Ask AI status.\n" +
					"Ask the node administrator to check the runner logs and make sure the runner and the client use the same release.\n" + askai.RunnerSetupURL,
			}[state]
			if (err == nil) != (wantRefusal == "") || err != nil && err.Error() != wantRefusal {
				t.Fatalf("CLI open on %s = %v", state, err)
			}
			if state == "signin" && calls != 1 {
				t.Fatalf("a session waiting at sign-in was not attached at once: %d calls", calls)
			}
			if state == askai.Starting && calls != 2 {
				t.Fatalf("a starting runtime needs one open and one status call, got %d", calls)
			}
		})
	}
}

func TestAskAICLILocalAccountRefusals(t *testing.T) {
	old := cliAddress
	t.Cleanup(func() { cliAddress = old })
	cliAddress = "http://fixture"
	for _, tc := range []struct {
		name string
		err  error
		want string
	}{
		{"socket", askAILocalAccount(), "Ask AI requires your local account socket.\nRun agent-bus cli on your runner host as its owner, without a token, session file or address override."},
		{"identity", askAIIdentity("bob", "alice", 1001), "The user-account runner's owner and its local login must be the same person.\nUse the login that owns the runner. If the names differ, ask the node administrator to fix the account mapping and runner setup."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.err == nil || tc.err.Error() != tc.want+"\n"+askai.RunnerSetupURL {
				t.Fatalf("CLI refusal = %v", tc.err)
			}
		})
	}
}

func TestAskAICLIRunnerContactRefusals(t *testing.T) {
	old := transport
	t.Cleanup(func() { transport = old })
	t.Setenv("AGENT_BUS_TOKEN", "fixture")
	client := &http.Client{Transport: setupTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/identity" {
			return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"protocol":1,"protocol_min":1}`))}, nil
		}
		return nil, errors.New("fixture runner connection failed")
	})}
	transport = func() (*http.Client, string) { return client, "http://fixture" }
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	const runner = "#runner/alice-user@fixture"
	_, err := askAICall(ctx, "alice", runner, askai.Open, time.Second)
	if err == nil || !strings.HasPrefix(err.Error(), "Your user-account runner could not be reached.") ||
		!strings.Contains(err.Error(), "fixture runner connection failed") ||
		!strings.HasSuffix(err.Error(), "\nCheck that your user-account runner is running on its host, then try again.\n"+askai.RunnerSetupURL) {
		t.Fatalf("unreachable runner refusal = %v", err)
	}
	cancel()
	_, err = askAICall(ctx, "alice", runner, askai.Open, time.Second)
	if err == nil || !strings.HasPrefix(err.Error(), "Your user-account runner did not answer.") ||
		!strings.Contains(err.Error(), "the work may have been done; check before you send it again") ||
		!strings.HasSuffix(err.Error(), "\nCheck that your user-account runner is running on its host, then check Ask AI in the panel.\n"+askai.RunnerSetupURL) {
		t.Fatalf("unanswered runner refusal = %v", err)
	}
}

func TestAskAICLIAttachesWhereTheRunnerPutTheSession(t *testing.T) {
	never := func(int, string) (string, error) { t.Error("Linux looked for a macOS tmux"); return "", nil }
	noTemp := func(int) (string, error) { t.Error("Linux asked for a macOS temp directory"); return "", nil }
	got, err := askAITerminalFor("linux", 1001, "/usr/local/lib/agent-bus/current/agent-bus", never, noTemp)
	if want := (askAITerminal{tmux: "/usr/bin/tmux", socket: "/run/user/1001/agent-bus-ask-ai/tmux.sock"}); err != nil || got != want {
		t.Errorf("the Linux attach changed: %+v, %v", got, err)
	}
	// J216: the tmux comes from beside the running program, never from PATH.
	const exe = "/usr/local/lib/agent-bus/current/agent-bus"
	tmux := func(uid int, from string) (string, error) {
		if uid != 501 || from != exe {
			t.Errorf("tmux lookup for user %d from %q", uid, from)
		}
		return "/usr/local/lib/agent-bus/releases/1.1.1/tools/tmux", nil
	}
	temp := func(int) (string, error) { return "/private/var/folders/zz/pat/T", nil }
	got, err = askAITerminalFor("darwin", 501, exe, tmux, temp)
	if want := (askAITerminal{tmux: "/usr/local/lib/agent-bus/releases/1.1.1/tools/tmux", socket: "/private/var/folders/zz/pat/T/agent-bus-ask-ai/tmux.sock"}); err != nil || got != want {
		t.Errorf("the macOS attach = %+v, %v", got, err)
	}
	// The same socket the runner binds from the same directory.
	if got.socket != askai.TmuxSocketIn("/private/var/folders/zz/pat/T") {
		t.Error("the CLI and the runner disagree on the session's socket")
	}
	missing := func(int, string) (string, error) {
		return "", errors.New("Ask AI requires the tmux its agent-bus release carries, /x/tools/tmux, and this release has none.")
	}
	if _, err := askAITerminalFor("darwin", 501, exe, missing, temp); err == nil || !strings.Contains(err.Error(), "this release has none") {
		t.Errorf("a release with no tmux was not refused by name: %v", err)
	}
	unsafe := func(int) (string, error) { return "", errors.New("directory is group- or other-writable") }
	if _, err := askAITerminalFor("darwin", 501, exe, tmux, unsafe); err == nil || !strings.Contains(err.Error(), "private macOS temporary directory") {
		t.Errorf("an unusable temp directory was not refused by name: %v", err)
	}
	if _, err := askAITerminalFor("windows", 1, "", never, noTemp); err == nil || err.Error() !=
		"Ask AI is unavailable on this platform.\nUse your own user-account runner on Linux or macOS.\n"+askai.RunnerSetupURL {
		t.Errorf("a system with no Ask AI session did not answer that it is off: %v", err)
	}
}
