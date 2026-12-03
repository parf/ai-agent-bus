package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/parf/ai-agent-bus/internal/api"
	"github.com/parf/ai-agent-bus/internal/auth"
	"github.com/parf/ai-agent-bus/internal/core"
	"github.com/parf/ai-agent-bus/internal/protocol"
	"github.com/parf/ai-agent-bus/internal/store/memory"
)

func TestManageQueueFlags(t *testing.T) {
	for _, option := range []struct {
		field   string
		valid   string
		json    string
		bad     []string
		refusal string
	}{
		{"bound", "250", "250", []string{"plenty", "0", "-1"}, "a bound is a positive number of messages"},
		{"ttl", "1h15m", `"1h15m"`, []string{"plenty", "0s", "-1s", "1d"}, "a ttl is a duration, like 30s"},
		{"ttl", "", `""`, nil, ""},
		{"overflow", "ring", `"ring"`, []string{"discard", ""}, "overflow is strict or ring"},
		{"overflow", "strict", `"strict"`, nil, ""},
	} {
		t.Run(option.field+"="+option.valid, func(t *testing.T) {
			var requests atomic.Int32
			request := make(chan map[string]json.RawMessage, 1)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				if r.Method == http.MethodGet && r.URL.Path == "/identity" {
					io.WriteString(w, `{"protocol":1,"protocol_min":1}`)
					return
				}
				if r.Method != http.MethodPost || r.URL.Path != "/manage" {
					t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
					http.Error(w, "unexpected request", http.StatusBadRequest)
					return
				}
				var change map[string]json.RawMessage
				if err := json.NewDecoder(r.Body).Decode(&change); err != nil {
					t.Error(err)
					http.Error(w, "invalid body", http.StatusBadRequest)
					return
				}
				select {
				case request <- change:
				default:
					t.Error("more than one manage request")
				}
				io.WriteString(w, `{}`)
			}))
			defer server.Close()
			cliProtocolTransport(t, server)

			for _, bad := range option.bad {
				_, err := captureStdout(t, func() error {
					return manage([]string{"jobs@fixture", "--descr=note", "--" + option.field + "=" + bad})
				})
				if err == nil || !strings.Contains(err.Error(), option.refusal) {
					t.Errorf("invalid --%s=%s must be refused with %q, got %v", option.field, bad, option.refusal, err)
				}
				if n := requests.Load(); n != 0 {
					t.Fatalf("invalid --%s=%s made %d daemon request(s)", option.field, bad, n)
				}
			}
			_, err := captureStdout(t, func() error {
				return manage([]string{"jobs@fixture", "--descr=note", "--" + option.field + "=" + option.valid})
			})
			if err != nil {
				t.Fatal(err)
			}
			select {
			case got := <-request:
				if string(got[option.field]) != option.json {
					t.Errorf("POST /manage field %s = %s, want %s", option.field, got[option.field], option.json)
				}
				if string(got["name"]) != `"jobs@fixture"` || string(got["descr"]) != `"note"` || len(got) != 3 {
					t.Errorf("POST /manage must carry only the named changes, got %s", got)
				}
			default:
				t.Fatal("POST /manage did not arrive")
			}
		})
	}
}

func TestManageTTLRefusalMatchesDaemon(t *testing.T) {
	const owner, queue = "owner@fixture", "jobs@fixture"
	bus := core.New()
	tokens, err := auth.Load(memory.NewTokens())
	if err != nil {
		t.Fatal(err)
	}
	daemon := api.New(bus, tokens, owner)
	defer daemon.Close()
	if _, err := bus.Register(protocol.Record{Name: queue, Kind: protocol.KindQueue, Owner: owner}); err != nil {
		t.Fatal(err)
	}
	token, err := tokens.Issue(owner)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(daemon.Handler())
	defer server.Close()
	cliProtocolTransport(t, server)
	t.Setenv("AGENT_BUS_TOKEN", token)

	const badTTL = "0s"
	_, cliErr := captureStdout(t, func() error {
		return manage([]string{queue, "--ttl=" + badTTL})
	})
	body, status, err := call(http.MethodPost, "/manage", nil, map[string]string{"name": queue, "ttl": badTTL})
	var refusal struct {
		Error string `json:"error"`
		Kind  string `json:"kind"`
	}
	decodeErr := json.Unmarshal(body, &refusal)
	if err != nil || status != http.StatusBadRequest || decodeErr != nil || refusal.Kind != "malformed" {
		t.Fatalf("daemon must refuse the invalid TTL with 400 malformed, got %d %s (%v, %v)", status, body, err, decodeErr)
	}
	if cliErr == nil || cliErr.Error() != refusal.Error || refusal.Error != "a ttl is a duration, like 30s" {
		t.Fatalf("CLI and daemon TTL refusal words differ: CLI %v, daemon %q", cliErr, refusal.Error)
	}
}
