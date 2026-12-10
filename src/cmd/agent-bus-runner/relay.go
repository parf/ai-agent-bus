package main

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/parf/ai-agent-bus/internal/api"
	"github.com/parf/ai-agent-bus/internal/relay"
)

// startRelay opens the relay when the runner reaches its bus over TCP, an
// edge runner's case (Plans/R1.2/runner.md#edge-runners): a sandboxed agent
// has no network, so it is given the relay's socket, <host>/relay/bus.sock,
// which carries its bytes, its own token among them, to that bus and nothing
// else. A bus on a local socket needs none. The returned stop closes it.
func (r *runner) startRelay() (func(), error) {
	if !api.IsTCP(r.addr) {
		return func() {}, nil
	}
	dial, err := relay.Target(r.addr)
	if err != nil {
		return nil, err
	}
	dir := filepath.Join(r.host, "relay")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("the relay: %w", err)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return nil, fmt.Errorf("the relay: %w", err)
	}
	rl, err := relay.Listen(filepath.Join(dir, "bus.sock"), dial, relay.Options{Log: func(s string) { fmt.Fprintf(r.say, "%s: %s\n", r.name, s) }})
	if err != nil {
		return nil, fmt.Errorf("the relay: %w", err)
	}
	go func() {
		if err := rl.Serve(); err != nil {
			fmt.Fprintf(r.say, "%s: the relay stopped: %v\n", r.name, err)
		}
	}()
	r.relay = rl.Path()
	return func() { rl.Close() }, nil
}

// childAddr is the bus address an agent is given: the relay's socket when
// there is one, else the runner's own address.
func (r *runner) childAddr() string {
	if r.relay != "" {
		return r.relay
	}
	return r.addr
}
