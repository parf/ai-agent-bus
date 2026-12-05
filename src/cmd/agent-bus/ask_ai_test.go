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
	for _, state := range []string{askai.Ready, askai.Starting, askai.Disabled, "signin"} {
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
			if state != askai.Disabled && err != nil || state == askai.Disabled && (err == nil || err.Error() != askai.DisabledMessage) {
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

func TestAskAICLIAttachesWhereTheRunnerPutTheSession(t *testing.T) {
	never := func(int, string) (string, error) { t.Error("Linux looked for a macOS tmux"); return "", nil }
	noTemp := func(int) (string, error) { t.Error("Linux asked for a macOS temp directory"); return "", nil }
	got, err := askAITerminalFor("linux", 1001, "/opt/bin", never, noTemp)
	if want := (askAITerminal{tmux: "/usr/bin/tmux", socket: "/run/user/1001/agent-bus-ask-ai/tmux.sock", host: "Linux host"}); err != nil || got != want {
		t.Errorf("the Linux attach changed: %+v, %v", got, err)
	}
	tmux := func(uid int, path string) (string, error) {
		if uid != 501 || path != "/opt/homebrew/bin:/usr/bin" {
			t.Errorf("tmux lookup for user %d on %q", uid, path)
		}
		return "/opt/homebrew/Cellar/tmux/3.5/bin/tmux", nil
	}
	temp := func(int) (string, error) { return "/private/var/folders/zz/pat/T", nil }
	got, err = askAITerminalFor("darwin", 501, "/opt/homebrew/bin:/usr/bin", tmux, temp)
	if want := (askAITerminal{tmux: "/opt/homebrew/Cellar/tmux/3.5/bin/tmux", socket: "/private/var/folders/zz/pat/T/agent-bus-ask-ai/tmux.sock", host: "Mac"}); err != nil || got != want {
		t.Errorf("the macOS attach = %+v, %v", got, err)
	}
	// The same socket the runner binds from the same directory.
	if got.socket != askai.TmuxSocketIn("/private/var/folders/zz/pat/T") {
		t.Error("the CLI and the runner disagree on the session's socket")
	}
	missing := func(int, string) (string, error) {
		return "", errors.New("Ask AI requires tmux, and none is installed. Install it, for example with `brew install tmux`, then try again.")
	}
	if _, err := askAITerminalFor("darwin", 501, "", missing, temp); err == nil || !strings.Contains(err.Error(), "requires tmux") || !strings.Contains(err.Error(), "brew install tmux") {
		t.Errorf("a Mac with no tmux was not refused by name with the install hint: %v", err)
	}
	unsafe := func(int) (string, error) { return "", errors.New("directory is group- or other-writable") }
	if _, err := askAITerminalFor("darwin", 501, "/opt/homebrew/bin:/usr/bin", tmux, unsafe); err == nil || !strings.Contains(err.Error(), "private macOS temporary directory") {
		t.Errorf("an unusable temp directory was not refused by name: %v", err)
	}
	if _, err := askAITerminalFor("windows", 1, "", never, noTemp); err == nil || err.Error() != askai.DisabledMessage {
		t.Errorf("a system with no Ask AI session did not answer that it is off: %v", err)
	}
}
