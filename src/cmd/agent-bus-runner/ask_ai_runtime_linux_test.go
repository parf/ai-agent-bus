//go:build linux

package main

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"os/user"
	"path/filepath"
	"strings"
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
		if _, err := askAILoginUID(test.person, account, test.real, test.effective); err == nil ||
			!strings.HasSuffix(err.Error(), "\nUse the login that owns the runner. If the names differ, ask the node administrator to fix the account mapping and runner setup.\n"+askai.RunnerSetupURL) {
			t.Fatalf("runner outside the owner's Linux UID: %+v got %v", test, err)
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
	addr := &net.UnixAddr{Name: filepath.Join(shortSocketDir(t), "bridge"), Net: "unix"}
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

// The keys Claude's terminal gets: Ctrl+S sets a draft aside before /compact,
// and a stop is one Escape.
func TestAskAICompactAndInterruptUseThePrivateTerminal(t *testing.T) {
	if _, err := os.Stat("/usr/bin/tmux"); err != nil {
		t.Skip("tmux unavailable")
	}
	dir := t.TempDir()
	socket := filepath.Join(shortSocketDir(t), "tmux.sock")
	note := filepath.Join(dir, "command")
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	t.Cleanup(func() { _, _ = askAITmux(context.Background(), "/usr/bin/tmux", socket, "kill-server") })
	// A raw terminal, as Claude's is, passes on every key; dd has room for one more than expected.
	script := `stty raw -echo; : > "$1.ready"; dd bs=1 count=12 2>/dev/null > "$1"; sleep 1`
	// The session is named by its bus name, whose realm has dots: every target must be exact.
	defer func(was string) { askAITmuxName = was }(askAITmuxName)
	askAITmuxName = askai.SessionName("Alice", "parf.us")
	if askAITmuxName != "#bus/ask-ai-alice@parf.us" {
		t.Fatalf("session name = %q", askAITmuxName)
	}
	if _, err := askAITmux(ctx, "/usr/bin/tmux", socket, "new-session", "-d", "-s", askai.TmuxSessionName(askAITmuxName), "/bin/sh", "-c", script, "compact-fixture", note); err != nil {
		t.Fatalf("starting private tmux fixture: %v", err)
	}
	if askAITerminalAttached(ctx, "/usr/bin/tmux", socket) {
		t.Fatal("the detached Ask AI terminal was reported attached")
	}
	for {
		if _, err := os.Stat(note + ".ready"); err == nil {
			break
		}
		if ctx.Err() != nil {
			t.Fatal("the terminal fixture never started")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if err := compactAskAITerminal(ctx, "/usr/bin/tmux", socket); err != nil {
		t.Fatal(err)
	}
	if err := interruptAskAITerminal(ctx, "/usr/bin/tmux", socket); err != nil {
		t.Fatal(err)
	}
	const want = "\x13/compact\r\x1b"
	for {
		got, err := os.ReadFile(note)
		if err == nil && string(got) == want {
			time.Sleep(100 * time.Millisecond)
			if got, _ = os.ReadFile(note); string(got) != want {
				t.Fatalf("the Ask AI terminal received %q after %q", got, want)
			}
			return
		}
		select {
		case <-ctx.Done():
			t.Fatalf("the Ask AI terminal received %q, want %q: %v", got, want, err)
		case <-time.After(10 * time.Millisecond):
		}
	}
}
