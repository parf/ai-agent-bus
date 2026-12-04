package askai

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMacTmuxComesOnlyFromATrustedInstall(t *testing.T) {
	uid := os.Geteuid()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dirs := []string{filepath.Join(root, "missing"), filepath.Join(root, "brew"), filepath.Join(root, "local")}
	if _, err := findTmux(dirs[:1], dirs[1:], uid); err == nil || !strings.Contains(err.Error(), "requires tmux") || !strings.Contains(err.Error(), "brew install tmux") {
		t.Fatalf("a Mac with no tmux was not refused by name with an install hint: %v", err)
	}
	// Homebrew's layout: bin/tmux links into the package directory.
	real := filepath.Join(root, "Cellar", "tmux", "3.5", "bin", "tmux")
	for _, dir := range []string{filepath.Dir(real), dirs[1], dirs[2]} {
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(real, []byte("#!/bin/sh\n"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, filepath.Join(dirs[1], "tmux")); err != nil {
		t.Fatal(err)
	}
	if got, err := findTmux(nil, dirs, uid); err != nil || got != real {
		t.Fatalf("the person's own tmux behind a link = %q, %v; want %s", got, err, real)
	}
	// The write bits are read on the file the link names, whoever owns it.
	for _, c := range []struct {
		name string
		mode os.FileMode
	}{{"group-writable", 0775}, {"other-writable", 0757}, {"not executable", 0644}} {
		if err := os.Chmod(real, c.mode); err != nil {
			t.Fatal(err)
		}
		for _, person := range []int{uid, uid + 1} {
			got, err := findTmux(nil, dirs, person)
			if err == nil || !strings.Contains(err.Error(), real) {
				t.Errorf("a %s tmux was accepted or not named for user %d: %q, %v", c.name, person, got, err)
			}
		}
	}
	// An untrusted first hit refuses; it does not fall through to a later one.
	if err := os.WriteFile(filepath.Join(dirs[2], "tmux"), []byte("#!/bin/sh\n"), 0755); err != nil {
		t.Fatal(err)
	}
	if got, err := findTmux(nil, dirs, uid); err == nil {
		t.Errorf("an untrusted tmux earlier on the list was skipped for %s", got)
	}
	if err := os.Chmod(real, 0755); err != nil {
		t.Fatal(err)
	}

	// A writable package directory cannot vouch for another login's tmux.
	person := uid + 1
	if uid == 0 {
		t.Skip("root owns the fixture, and root's tmux is always trusted")
	}
	if err := os.Chmod(dirs[1], 0o775); err != nil {
		t.Fatal(err)
	}
	if got, err := findTmux(nil, dirs, person); err == nil || got != "" || !strings.Contains(err.Error(), "unsafe package directory") {
		t.Errorf("another login's tmux from an unsafe package directory = %q, %v; want refusal", got, err)
	}
	got, err := findTmux(dirs, nil, person)
	if err == nil || !strings.Contains(err.Error(), real) || !strings.Contains(err.Error(), fmt.Sprintf("user ID %d", uid)) {
		t.Errorf("another login's tmux on the person's own PATH was accepted, or its owner not named: %q, %v", got, err)
	}
	// PATH entries come first and are the person's own; package directories keep their rule.
	t.Cleanup(func(old []string) func() { return func() { macTmuxDirs = old } }(macTmuxDirs))
	macTmuxDirs = []string{dirs[1]}
	if got, err := MacTmux(person, "relative:"+dirs[1]); err == nil || got != "" || !strings.Contains(err.Error(), "unsafe package directory") {
		t.Errorf("a package directory repeated on PATH bypassed its owner check: %q, %v", got, err)
	}
	if got, err := MacTmux(person, dirs[2]); err == nil {
		t.Errorf("PATH did not come before the package directories: %q", got)
	}
	if ClaudeProject("/home/pat") != "-home-pat" ||
		ClaudeProject("/Users/pat/.config/my_work") != "-Users-pat--config-my-work" {
		t.Error("the transcript directory no longer follows Claude's naming of a working directory")
	}
	if TmuxSocket(1001) != "/run/user/1001/agent-bus-ask-ai/tmux.sock" {
		t.Errorf("the Linux control socket moved: %s", TmuxSocket(1001))
	}
}
