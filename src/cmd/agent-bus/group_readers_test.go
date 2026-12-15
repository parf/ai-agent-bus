package main

import (
	"context"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/parf/ai-agent-bus/internal/api"
	"github.com/parf/ai-agent-bus/internal/auth"
	"github.com/parf/ai-agent-bus/internal/core"
	"github.com/parf/ai-agent-bus/internal/protocol"
	"github.com/parf/ai-agent-bus/internal/store/memory"
)

// agent-bus group @g lists its members, then its (secrets) entries apart:
// readers of the Group's private values, never members
// (docs/02-access.md#acl).
func TestGroupListsSecretsReadersApartFromMembers(t *testing.T) {
	b := core.New()
	tokens, err := auth.Load(memory.NewTokens())
	if err != nil {
		t.Fatal(err)
	}
	daemon := api.New(b, tokens, "owner@h")
	defer daemon.Close()
	if err := b.EstablishDaemonAgent("h"); err != nil {
		t.Fatal(err)
	}
	defer daemon.ServeDaemonAgent(context.Background())()
	server := httptest.NewServer(daemon.Handler())
	defer server.Close()
	token, err := tokens.Issue("owner@h")
	if err != nil {
		t.Fatal(err)
	}
	for _, u := range []string{"alice@h", "bob@h"} {
		if _, err := b.SetUser("owner@h", protocol.User{Name: u, Status: protocol.StatusActive}, true); err != nil {
			t.Fatal(err)
		}
	}
	if err := b.SetGroup("owner@h", "@devs", []string{"bob@h"}); err != nil {
		t.Fatal(err)
	}
	if err := b.SetGroup("owner@h", "@team", []string{"alice@h"}); err != nil {
		t.Fatal(err)
	}
	acl := []string{"alice@h", "bob@h(secrets)", "@devs(secrets)"}
	if _, err := b.Manage("owner@h", core.Management{Name: "@team", Allow: &acl}); err != nil {
		t.Fatal(err)
	}
	deadline, stop := context.WithTimeout(context.Background(), 10*time.Second)
	defer stop()
	cmd := exec.CommandContext(deadline, os.Args[0], "-test.run=^TestFlagCLIHelper$", "--", "group", "@team")
	env := []string{}
	for _, v := range os.Environ() {
		if !strings.HasPrefix(v, "AGENT_BUS_") {
			env = append(env, v)
		}
	}
	cmd.Env = append(env, "AB_CLI_FLAG_HELPER=1", "AGENT_BUS_ADDR="+server.URL, "AGENT_BUS_TOKEN="+token, "XDG_CACHE_HOME="+t.TempDir())
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("group @team: %v\n%s%s", err, out, stderr.String())
	}
	// stdout stays one member per line; the readers go to stderr.
	if string(out) != "alice@h\n" {
		t.Fatalf("group @team printed %q on stdout, want only its member", out)
	}
	if want := "readers, not members: bob@h(secrets) @devs(secrets)\n"; stderr.String() != want {
		t.Fatalf("group @team printed %q on stderr, want %q", stderr.String(), want)
	}
}
