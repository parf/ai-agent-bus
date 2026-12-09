// A hermetic real-daemon fixture for client protocol conformance checks.
// It listens only on ephemeral loopback ports and exits when stdin closes.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"time"

	"github.com/parf/ai-agent-bus/internal/api"
	"github.com/parf/ai-agent-bus/internal/auth"
	"github.com/parf/ai-agent-bus/internal/core"
	"github.com/parf/ai-agent-bus/internal/protocol"
	"github.com/parf/ai-agent-bus/internal/store/bigfile"
	"github.com/parf/ai-agent-bus/internal/store/memory"
)

func must(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func main() { must(run()) }

func run() error {
	dir, err := os.MkdirTemp("", "agent-bus-client-bigfile-")
	if err != nil {
		return err
	}
	// SIGKILL cannot run this cleanup; an agent-bus-client-bigfile-* dir
	// left by a SIGKILLed fixture is accepted.
	defer os.RemoveAll(dir)
	big, err := bigfile.Open(dir, bigfile.NewMemoryIndex(), time.Now())
	if err != nil {
		return err
	}
	bus := core.New()
	if err := bus.Persistence(memory.NewState()); err != nil {
		return err
	}
	if err := bus.EstablishDaemon("owner@fixture", nil); err != nil {
		return err
	}
	bus.SetBigStore(big)
	tokens, err := auth.Load(memory.NewTokens())
	if err != nil {
		return err
	}
	s := api.New(bus, tokens, "owner@fixture")
	defer s.Close()
	credentials := map[string]string{}
	// #twin and #twin@fixture are two records: registered before the realm is
	// set, so the daemon never pairs them (core TestAnExistingPairKeepsItsOwnRecords).
	for _, name := range []string{"owner@fixture", "#caller@fixture", "#worker@fixture", "#helper@fixture", "#outsider@fixture", "#twin", "#twin@fixture"} {
		if name != "owner@fixture" {
			_, err = bus.Register(protocol.Record{Name: name, Owner: "owner@fixture", Kind: protocol.KindAgent,
				Allow: []string{"*"}, Full: protocol.OverflowStrict})
			if err != nil {
				return err
			}
		}
		credentials[name], err = tokens.Issue(name)
		if err != nil {
			return err
		}
	}
	_, err = bus.Register(protocol.Record{Name: "jobs@fixture", Owner: "owner@fixture", Kind: protocol.KindQueue,
		Allow: []string{"*"}, Full: protocol.OverflowStrict})
	if err != nil {
		return err
	}
	for _, name := range []string{"#worker@fixture", "#helper@fixture"} {
		_, err = bus.Configure(name, "owner@fixture", json.RawMessage(`{"workers":1,"label":"fixture"}`))
		if err != nil {
			return err
		}
		_, err = bus.SetSecret(name, "owner@fixture", "TOKEN=dummy-fixture-only\n")
		if err != nil {
			return err
		}
	}
	// The daemon's own #bus agent and its reader, as the real daemon starts
	// them, so event calls reach the landed event verbs and never a fake.
	// Its realm is the fixture's, so @fixture names pair with their bare
	// spelling as on a node (internal/core/spelling.go).
	if err := bus.EstablishDaemonAgent("fixture"); err != nil {
		return err
	}
	stopBus := s.ServeDaemonAgent(context.Background())
	defer stopBus()
	if err := busReady(bus); err != nil {
		return err
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	handler := s.Handler()
	reorder := len(os.Args) == 3 && os.Args[1] == "--reply-first"
	if reorder {
		handler = replyFirst(handler, os.Args[2])
	}
	server := &http.Server{Handler: handler, ConnContext: api.ConnContext, ReadHeaderTimeout: 5 * time.Second}
	defer server.Close()
	go func() { _ = server.Serve(l) }()
	var local *http.Server
	if len(os.Args) > 1 && !reorder {
		unix, e := net.Listen("unix", os.Args[1])
		if e != nil {
			return e
		}
		defer os.Remove(os.Args[1])
		local = &http.Server{Handler: s.HandlerFor(protocol.Name{Local: "owner", Realm: "fixture"}), ReadHeaderTimeout: 5 * time.Second}
		defer local.Close()
		go func() { _ = local.Serve(unix) }()
	}
	if err := json.NewEncoder(os.Stdout).Encode(map[string]any{"addr": "http://" + l.Addr().String(), "tokens": credentials}); err != nil {
		return err
	}
	_, _ = io.Copy(io.Discard, os.Stdin)
	return nil
}

// busReady proves the #bus reader answers before the fixture says it is ready:
// a status call as the daemon Owner, answered into the Owner's own inbox. It
// fails the fixture, with a bounded wait, rather than leave a client to time out.
func busReady(bus *core.Bus) error {
	sent, err := bus.Send(protocol.Envelope{From: "owner@fixture", To: core.DaemonAgent, Body: "status",
		Topic: "ready", Tag: "fixture-ready", Wait: "5s"})
	if err != nil {
		return fmt.Errorf("fixture: #bus refused the readiness call: %w", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	answer, err := bus.Consume(ctx, "owner@fixture", "ready", "fixture-ready", true, false)
	if err != nil || answer.Re != sent.ID {
		return fmt.Errorf("fixture: #bus did not answer its readiness call: %v", err)
	}
	return nil
}
