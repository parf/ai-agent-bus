//go:build linux || darwin

package main

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/parf/ai-agent-bus/internal/askai"
	"github.com/parf/ai-agent-bus/internal/askaiexec"
)

func TestAskAIMacSocketsFitTheSystemLimit(t *testing.T) {
	// The longest per-user directory macOS hands out, behind the /private alias.
	const base = "/private/var/folders/zz/zyxvpxvq6csfxvn_n0000000000000/T"
	place := askAIMacPlace(base, "/opt/homebrew/bin/tmux")
	tmux := askai.TmuxSocketIn(place.base)
	// os.MkdirTemp appends at most ten digits to the pattern.
	bridge := filepath.Join(filepath.Dir(tmux), place.job+"4294967295", place.bridge)
	if place.maxSocket != 103 {
		t.Fatalf("macOS binds at most 103 bytes of socket path, not %d", place.maxSocket)
	}
	own := filepath.Join(filepath.Dir(tmux), "tmux-00000000.sock")
	if len(tmux) > place.maxSocket || len(bridge) > place.maxSocket || len(own) > place.maxSocket {
		t.Errorf("a macOS Ask AI socket is too long to bind: %d, %d and %d bytes (%s)", len(tmux), len(bridge), len(own), bridge)
	}
	// The layout check itself: a home that deep is refused, not half-bound.
	uid := os.Geteuid()
	deep := filepath.Join(t.TempDir(), strings.Repeat("d", 60))
	if err := os.Mkdir(deep, 0700); err != nil {
		t.Fatal(err)
	}
	launch := func(context.Context, askaiexec.LauncherOptions) (askAIProcess, error) {
		t.Fatal("an unbindable layout reached the launch")
		return nil, nil
	}
	_, err := launchLauncherAskAI(t.Context(), uid, askAIMacPlace(deep, "/usr/bin/tmux"), "codex", askaiexec.LauncherOptions{}, launch, askAIPeerUID, askAIRunAs)
	if err == nil || !strings.Contains(err.Error(), "longer than this system allows") {
		t.Errorf("an unbindable socket path was not refused by name: %v", err)
	}
	if !askAISupported("linux") || !askAISupported("darwin") || askAISupported("windows") {
		t.Error("Ask AI answers on Linux and macOS, and nowhere else")
	}
}

func TestAskAISaysWhyALoginIsLeftOut(t *testing.T) {
	for _, tc := range []struct{ goos, person, name, want string }{
		{"darwin", "John.Smith", "#runner/John.Smith-user@h", "at most 31 characters"},
		{"darwin", strings.Repeat("j", 32), "#runner/" + strings.Repeat("j", 32) + "-user@h", "at most 31 characters"},
		{"linux", "john.smith", "#runner/john.smith-user@h", "at most 22 characters"},
		{"darwin", "john.smith", "#runner/john.smith-user@h", ""},
		// Another runner of the same person only reports Ask AI as off.
		{"darwin", "John.Smith", "#runner@h", ""},
		{"linux", "alice", "#runner/alice-user@h", ""},
		{"freebsd", "John.Smith", "#runner/John.Smith-user@h", ""},
		// A runner registered bare is the person's own all the same (SN1).
		{"darwin", "John.Smith", "#runner/John.Smith-user", "at most 31 characters"},
		{"darwin", "John.Smith", "#runner", ""},
	} {
		got := askAILoginRefusal(tc.goos, tc.person, nameRealm(tc.name), tc.name)
		if (tc.want == "") != (got == "") || !strings.Contains(got, tc.want) || (got != "" && !strings.Contains(got, tc.person)) {
			t.Errorf("the %s runner %s of %q answers %q, want it to hold %q", tc.goos, tc.name, tc.person, got, tc.want)
		}
		if tc.want != "" && !strings.HasSuffix(got, "\nUse an eligible local login and ask the node administrator to set up its user-account runner.\n"+askai.RunnerSetupURL) {
			t.Errorf("the %s refusal lacks the action and guide: %q", tc.goos, got)
		}
	}
}

// The peer check reads the system's own credential call: SO_PEERCRED on
// Linux, LOCAL_PEERCRED on macOS.
func TestAskAIBridgeReadsTheUnixPeerUID(t *testing.T) {
	// A short directory: a Mac binds at most 103 bytes of socket path.
	dir, err := os.MkdirTemp("", "pu")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	path := filepath.Join(dir, "bridge")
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
