package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/parf/ai-agent-bus/internal/version"
)

// The user install wires UI.3's terminal tools: offline, the release's tmux
// is linked through current into ~/.local/bin, the kitty warning reaches the
// terminal and the install goes on; uninstall removes that link. A tmux the
// function cannot provide fails the install.
func TestUserInstallLinksTmuxAndWarnsWithoutKitty(t *testing.T) {
	if defaultTerminalOps().warnings != os.Stderr {
		t.Fatal("terminal tool warnings must reach stderr, not be swallowed")
	}
	install := func(t *testing.T, prepare func(home string)) (darwinLayout, string, string, error) {
		_, home := userInstallFixture(t)
		l, err := darwinUserLayout(home, 501, "alice")
		if err != nil {
			t.Fatal(err)
		}
		recordCommands(t)
		host := newFakeTerminalHost(t)
		host.fetchErr = errors.New("offline")
		var warnings bytes.Buffer
		saved := darwinUserTerminalOps
		darwinUserTerminalOps = func() terminalOps { return host.ops(&warnings) }
		t.Cleanup(func() { darwinUserTerminalOps = saved })
		if prepare != nil {
			prepare(home)
		}
		bundle := fixtureBundleInventory(t, version.String, "user", append(slices.Clone(bundleFiles), "tools/tmux"))
		service := darwinUserServiceOps{
			launchd: func(context.Context, ...string) error { return errLaunchdNoDomain },
			port:    func(string) error { return nil },
			out:     io.Discard,
		}
		err = darwinUserSetup(l, darwinUserOps{home: home, login: "alice", uid: 501, euid: 501, bundleDir: bundle,
			terminalTools: darwinUserTerminalTools, service: service}, alice(t), false)
		return l, home, warnings.String(), err
	}

	t.Run("offline", func(t *testing.T) {
		l, home, warnings, err := install(t, nil)
		if err != nil {
			t.Fatalf("an offline kitty failed the install: %v", err)
		}
		p := l.releasePaths()
		link := filepath.Join(home, ".local", "bin", "tmux")
		if target, err := os.Readlink(link); err != nil || target != filepath.Join(p.root, "current", "tools", "tmux") {
			t.Fatalf("tmux link = %q, %v; want it through current", target, err)
		}
		if !strings.Contains(warnings, "kitty not installed:") || !strings.Contains(warnings, "offline") {
			t.Fatalf("kitty warning was not printed: %q", warnings)
		}
		if err := p.removeOwnCommandLinks(); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Lstat(link); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("uninstall left the tmux link: %v", err)
		}
	})

	t.Run("no tmux", func(t *testing.T) {
		_, _, _, err := install(t, func(home string) {
			bin := filepath.Join(home, ".local", "bin")
			if err := os.MkdirAll(bin, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(bin, "tmux"), []byte("mine\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		})
		if err == nil || !strings.Contains(err.Error(), "terminal tools:") {
			t.Fatalf("a tmux the install cannot link did not fail it: %v", err)
		}
	})
}
