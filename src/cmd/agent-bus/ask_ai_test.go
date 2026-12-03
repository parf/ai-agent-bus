package main

import (
	"context"
	"encoding/json"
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
	for _, state := range []string{askai.Ready, askai.Starting, askai.Disabled} {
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
					result, _ := json.Marshal(askai.Result{State: replyState, Message: askai.DisabledMessage})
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
			if state == askai.Starting && calls != 2 {
				t.Fatalf("a starting runtime needs one open and one status call, got %d", calls)
			}
		})
	}
}
