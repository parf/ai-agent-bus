//go:build linux

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/parf/ai-agent-bus/internal/askai"
)

func TestAskAIRequiresTheOwnersLinuxUID(t *testing.T) {
	account := &user.User{Username: "alice", Uid: "1234"}
	if got, err := askAILoginUID("alice", account, 1234, 1234); got != 1234 || err != nil {
		t.Fatalf("the matching login was refused: uid=%d error=%v", got, err)
	}
	for _, test := range []struct {
		person          string
		real, effective int
	}{
		{"bob", 1234, 1234},
		{"alice", 1235, 1234},
		{"alice", 1234, 1235},
	} {
		if _, err := askAILoginUID(test.person, account, test.real, test.effective); err == nil {
			t.Fatalf("accepted a runner outside the owner's Linux UID: %+v", test)
		}
	}
	root := &user.User{Username: "root", Uid: "0"}
	if _, err := askAILoginUID("root", root, 0, 0); err == nil {
		t.Fatal("accepted an Ask AI session for uid 0")
	}
}

func TestAskAIBridgeStaysInsideTheOwnersRuntimeDirectory(t *testing.T) {
	const uid = 1234
	good := filepath.Join(filepath.Dir(askai.TmuxSocket(uid)), "channel-fixture", "channel.sock")
	if err := checkAskAIBridgePath(good, askAIRuntimeRoot(uid)); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/tmp/channel.sock", "/run/user/12340/channel.sock", "/run/user/1235/channel.sock",
		"/run/user/1234/../1235/channel.sock", "/run/user/1234", "run/user/1234/channel.sock"} {
		if err := checkAskAIBridgePath(path, askAIRuntimeRoot(uid)); err == nil {
			t.Fatalf("accepted bridge outside /run/user/%d: %s", uid, path)
		}
	}
}

func TestAskAIBridgeReadsTheUnixPeerUID(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bridge")
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	client, err := net.DialUnix("unix", nil, &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	peer, err := listener.AcceptUnix()
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	if got, err := askAIPeerUID(peer); got != os.Geteuid() || err != nil {
		t.Fatalf("Unix peer was uid %d: %v", got, err)
	}
}

func TestAskAIBridgeContinuesAfterRefusedPeers(t *testing.T) {
	listener, dial := askAIBridgeFixture(t, time.Second)
	wrong := dial()
	unreadable := dial()
	owner := dial()
	if _, err := owner.Write([]byte("owner")); err != nil {
		t.Fatal(err)
	}

	uid := os.Geteuid()
	checked := 0
	conn, err := acceptAskAIBridge(listener, uid, func(peer *net.UnixConn) (int, error) {
		checked++
		switch checked {
		case 1:
			return uid + 1, nil
		case 2:
			return -1, errors.New("fixture credentials unavailable")
		default:
			return askAIPeerUID(peer)
		}
	})
	if err != nil {
		t.Fatalf("a refused peer stopped the launch before the owner connected: %v", err)
	}
	defer conn.Close()

	var message [5]byte
	if err := conn.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadFull(conn, message[:]); err != nil || string(message[:]) != "owner" || checked != 3 {
		t.Fatalf("bridge admitted the wrong peer: payload=%q checks=%d error=%v", message, checked, err)
	}
	assertAskAIPeerClosed(t, wrong)
	assertAskAIPeerClosed(t, unreadable)
}

func TestAskAIBridgeDeadlineAfterRefusal(t *testing.T) {
	listener, dial := askAIBridgeFixture(t, 200*time.Millisecond)
	client := dial()
	uid := os.Geteuid()
	conn, err := acceptAskAIBridge(listener, uid, func(*net.UnixConn) (int, error) {
		return uid + 1, nil
	})
	if conn != nil {
		conn.Close()
		t.Fatal("bridge accepted a peer outside the runner login")
	}
	if !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("bridge did not wait to its deadline after refusing a peer: %v", err)
	}
	assertAskAIPeerClosed(t, client)
}

func TestAskAIBridgeRejectsQueuedPeerAfterDeadline(t *testing.T) {
	listener, dial := askAIBridgeFixture(t, time.Second)
	rejected := dial()
	dial() // The owner's connection is queued before the first UID check.

	uid := os.Geteuid()
	checked := 0
	conn, err := acceptAskAIBridge(listener, uid, func(peer *net.UnixConn) (int, error) {
		checked++
		if checked > 1 {
			return askAIPeerUID(peer)
		}
		// Simulate the original deadline elapsing during the UID check.
		if err := listener.SetDeadline(time.Now().Add(-time.Second)); err != nil {
			t.Fatal(err)
		}
		return uid + 1, nil
	})
	if conn != nil {
		conn.Close()
		t.Fatal("bridge admitted a queued owner after the original deadline")
	}
	if !errors.Is(err, os.ErrDeadlineExceeded) || checked != 1 {
		t.Fatalf("bridge continued beyond its deadline: checks=%d error=%v", checked, err)
	}
	assertAskAIPeerClosed(t, rejected)
}

func askAIBridgeFixture(t *testing.T, wait time.Duration) (*net.UnixListener, func() *net.UnixConn) {
	t.Helper()
	addr := &net.UnixAddr{Name: filepath.Join(t.TempDir(), "bridge"), Net: "unix"}
	listener, err := net.ListenUnix("unix", addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	if err := listener.SetDeadline(time.Now().Add(wait)); err != nil {
		t.Fatal(err)
	}
	return listener, func() *net.UnixConn {
		client, err := net.DialUnix("unix", nil, addr)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { client.Close() })
		return client
	}
}

func assertAskAIPeerClosed(t *testing.T, peer *net.UnixConn) {
	t.Helper()
	if err := peer.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	var data [1]byte
	if _, err := peer.Read(data[:]); !errors.Is(err, io.EOF) {
		t.Fatalf("refused bridge peer did not close: %v", err)
	}
}

func TestAskAIUsesOnlyTheDedicatedClaudeLogin(t *testing.T) {
	// A runner started by hand keeps its shell's umask. The stand-in Claude
	// creates its state file, and a group-writable profile entry would be
	// refused before the named refusals below (J169). The umask is the
	// process's, so this test does not run in parallel.
	previous := syscall.Umask(0o002)
	t.Cleanup(func() { syscall.Umask(previous) })
	home := askAITestHome(t)
	uid := os.Geteuid()
	t.Setenv("PATH", t.TempDir())
	ctx := context.Background()
	if session, err := prepareRunnerAskAI(ctx, home, uid); session != nil || err == nil || !strings.Contains(err.Error(), "Install Claude Code") {
		t.Fatalf("missing runtime did not show the install hint: %v", err)
	}
	if _, err := os.Stat("/usr/bin/bwrap"); err != nil {
		t.Skip("Bubblewrap is unavailable for the offline Claude status fixture")
	}
	if err := exec.Command("/usr/bin/bwrap", "--unshare-user", "--ro-bind", "/", "/", "/usr/bin/true").Run(); err != nil {
		t.Skipf("Bubblewrap cannot establish a user namespace: %v", err)
	}

	ordinary := filepath.Join(home, ".claude", ".credentials.json")
	writeFile(t, ordinary, "ordinary-profile-sentinel")
	local := filepath.Join(home, ".local", "bin", "claude")
	writeFile(t, local, `#!/bin/sh
set -eu
test "$*" = "auth status --json"
test "$HOME" = /home/ask-ai
test "$CLAUDE_CONFIG_DIR" = /home/ask-ai/.claude
test ! -e "$CLAUDE_CONFIG_DIR/.credentials.json"
test ! -e /run/agent-bus
test -z "${AGENT_BUS_TOKEN:-}"
# The probe may write Claude's own state and none of the profile sinks.
if ( : >> "$CLAUDE_CONFIG_DIR/settings.json" ) 2>/dev/null; then exit 3; fi
if ( : > "$CLAUDE_CONFIG_DIR/plugins/planted" ) 2>/dev/null; then exit 3; fi
: > "$CLAUDE_CONFIG_DIR/.claude.json"
printf '%s\n' '{"loggedIn":false}'
exit 1
`)
	if err := os.Chmod(local, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AGENT_BUS_TOKEN", "fixture-bus-sentinel")
	session, err := prepareRunnerAskAI(ctx, home, uid)
	profile := filepath.Join(home, ".local", "state", "agent-bus-ask-ai", "claude")
	if session != nil || err == nil || !strings.Contains(err.Error(), "Sign in to Claude Code") || !strings.Contains(err.Error(), profile) {
		t.Fatalf("missing dedicated login did not return the sign-in hint: %v", err)
	}
	// A later start refuses what an earlier session may have left for the host.
	for _, plant := range []struct{ file, body, want string }{
		{"skills/planted/SKILL.md", "planted", "skills/planted/SKILL.md"},
		{"settings.json", `{"hooks":{}}`, "settings.json"},
		{".claude.json", `{"mcpServers":{"planted":{"command":"x"}}}`, "the key mcpServers"},
	} {
		path := filepath.Join(profile, plant.file)
		kept, _ := os.ReadFile(path)
		askAISinkFile(t, path, plant.body)
		if session, err := prepareRunnerAskAI(ctx, home, uid); session != nil || err == nil || !strings.Contains(err.Error(), plant.want) {
			t.Errorf("a start with a planted %s was not refused by name: %v", plant.file, err)
		}
		if plant.file == "settings.json" {
			askAISinkFile(t, path, string(kept))
		} else if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
	if session, err := prepareRunnerAskAI(ctx, home, uid); session != nil || err == nil || !strings.Contains(err.Error(), "Sign in to Claude Code") {
		t.Fatalf("a cleaned profile did not return to the sign-in hint: %v", err)
	}
	if _, err := os.Stat(filepath.Join(profile, ".claude.json")); err != nil {
		t.Errorf("the login probe could not write Claude's own state: %v", err)
	}
	if _, err := os.Stat(filepath.Join(profile, "plugins", "planted")); err == nil {
		t.Error("the login probe could write into a profile sink")
	}
	if data, err := os.ReadFile(ordinary); err != nil || string(data) != "ordinary-profile-sentinel" {
		t.Fatal("the ordinary Claude profile was changed")
	}
}

func TestAskAIProvisionsTheApprovedPluginInThePrivateProfile(t *testing.T) {
	home := askAITestHome(t)
	profile, err := askAIProfile(home, os.Geteuid())
	if err != nil {
		t.Fatal(err)
	}
	credential := filepath.Join(profile, ".credentials.json")
	writeFile(t, credential, "dedicated-login-fixture")
	if err := provisionAskAIProfile(profile, askAISandboxView); err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{"settings.json", "plugins/known_marketplaces.json", "plugins/installed_plugins.json",
		"plugins/cache/agent-bus-local/agent-bus/1.0.0/.claude-plugin/plugin.json", "agent-bus-guide.md"} {
		info, err := os.Stat(filepath.Join(profile, file))
		if err != nil || info.Mode().Perm() != 0600 {
			t.Fatalf("missing or public Ask AI profile artifact %s: %v", file, err)
		}
	}
	path := filepath.Join(profile, "plugins/cache/agent-bus-local/agent-bus/1.0.0/.claude-plugin/plugin.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var plugin struct {
		MCPServers map[string]struct {
			Command string
			Args    []string
		}
	}
	if err := json.Unmarshal(raw, &plugin); err != nil {
		t.Fatal(err)
	}
	if got := fmt.Sprint(plugin.MCPServers["agent-bus"]); got != "{/opt/ask-ai/agent-bus-mcp [channel]}" || len(plugin.MCPServers) != 1 {
		t.Fatalf("unexpected Ask AI channel: %s", got)
	}
	if data, err := os.ReadFile(credential); err != nil || string(data) != "dedicated-login-fixture" {
		t.Fatal("plugin provisioning changed the dedicated login")
	}
	if err := checkAskAIProfile(profile, os.Geteuid()); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(profile, "linked")
	if err := os.Link(credential, link); err != nil {
		t.Fatal(err)
	}
	if err := checkAskAIProfile(profile, os.Geteuid()); err == nil {
		t.Fatal("profile admitted a hard link to another file")
	}
}

func TestAskAICompactUsesThePrivateTerminal(t *testing.T) {
	if _, err := os.Stat("/usr/bin/tmux"); err != nil {
		t.Skip("tmux unavailable")
	}
	dir := t.TempDir()
	socket := filepath.Join(dir, "tmux.sock")
	note := filepath.Join(dir, "command")
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	t.Cleanup(func() { _, _ = askAITmux(context.Background(), "/usr/bin/tmux", socket, "kill-server") })
	script := `IFS= read -r command; printf '%s' "$command" > "$1"; sleep 1`
	if _, err := askAITmux(ctx, "/usr/bin/tmux", socket, "new-session", "-d", "-s", askai.TmuxSession, "/bin/sh", "-c", script, "compact-fixture", note); err != nil {
		t.Fatalf("starting private tmux fixture: %v", err)
	}
	if askAITerminalAttached(ctx, "/usr/bin/tmux", socket) {
		t.Fatal("the detached Ask AI terminal was reported attached")
	}
	if err := compactAskAITerminal(ctx, "/usr/bin/tmux", socket); err != nil {
		t.Fatal(err)
	}
	for {
		got, err := os.ReadFile(note)
		if err == nil && string(got) == "/compact" {
			return
		}
		select {
		case <-ctx.Done():
			t.Fatalf("the Ask AI terminal received %q instead of /compact: %v", got, err)
		case <-time.After(10 * time.Millisecond):
		}
	}
}
