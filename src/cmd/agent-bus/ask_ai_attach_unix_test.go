//go:build linux || darwin

package main

import (
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/parf/ai-agent-bus/internal/askai"
)

// agent-bus cli attaches to the server the fixed name records, never to
// whatever else the name or its link points at.
func TestAskAICLIAttachesOnlyToTheRecordedServer(t *testing.T) {
	// Socket fixtures cannot inherit TMPDIR: deep checkouts exceed sun_path.
	dir, err := os.MkdirTemp("/tmp", "ab-go-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	name := askai.SessionName("alice", "parf.us")
	terminal := askAITerminal{tmux: "/usr/bin/tmux", socket: filepath.Join(dir, "tmux.sock"), session: name}
	if _, err := terminal.attach(); err == nil || !strings.Contains(err.Error(), "no tmux server to attach to") {
		t.Fatalf("no record = %v", err)
	}
	own := filepath.Join(dir, "tmux-0123abcd.sock")
	l, err := net.Listen("unix", own)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	if err := os.Symlink(own, terminal.socket); err != nil {
		t.Fatal(err)
	}
	args, err := terminal.attach()
	if err != nil || !slices.Equal(args, []string{"-f", "/dev/null", "-S", own, "attach-session", "-t", askai.TmuxTarget(name)}) {
		t.Fatalf("attach = %q, %v", args, err)
	}
	// A record whose target is not a socket is refused.
	file := filepath.Join(dir, "tmux-00000001.sock")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(terminal.socket); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(file, terminal.socket); err != nil {
		t.Fatal(err)
	}
	if args, err := terminal.attach(); err == nil {
		t.Fatalf("attach through a record to a file = %q", args)
	}
}
