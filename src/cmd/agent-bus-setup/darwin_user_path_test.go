package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// T-106b: the user install puts ~/.local/bin on PATH for every zsh through a
// marked ~/.zshenv block, once, and uninstall removes only that block. Every
// test runs in a temporary home, never the real one.
func zshenvHome(t *testing.T, content string, mode os.FileMode) (home, path string) {
	t.Helper()
	home = t.TempDir()
	path = filepath.Join(home, ".zshenv")
	if content != "" {
		if err := os.WriteFile(path, []byte(content), mode); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(path, mode); err != nil {
			t.Fatal(err)
		}
	}
	return home, path
}

func readZshenv(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestZshenvBlockIsAddedOnceAndKeepsTheFile(t *testing.T) {
	home, path := zshenvHome(t, "export EDITOR=vi", 0o600)
	var out bytes.Buffer
	if err := ensureZshenvPath(home, &out); err != nil {
		t.Fatal(err)
	}
	want := "export EDITOR=vi\n" + zshenvBegin + "\n" + zshenvLine + "\n" + zshenvEnd + "\n"
	if got := readZshenv(t, path); got != want {
		t.Fatalf("after install:\n%s", got)
	}
	if info, _ := os.Stat(path); info.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %v, want 0600 kept", info.Mode().Perm())
	}
	if !strings.Contains(out.String(), "open a new shell") {
		t.Fatalf("output: %q", out.String())
	}
	// A second install or an upgrade adds nothing.
	out.Reset()
	if err := ensureZshenvPath(home, &out); err != nil || readZshenv(t, path) != want || out.Len() != 0 {
		t.Fatalf("second run: %q, %v", out.String(), err)
	}
	if leftovers, _ := filepath.Glob(filepath.Join(home, ".zshenv.agent-bus-*")); len(leftovers) != 0 {
		t.Fatalf("temporary files left: %v", leftovers)
	}
}

func TestZshenvHandMadePathLineIsLeftAlone(t *testing.T) {
	for _, line := range []string{
		`case ":$PATH:" in *":$HOME/.local/bin:"*) ;; *) PATH="$HOME/.local/bin:$PATH" ;; esac`,
		`export PATH=$HOME/.local/bin:$PATH`,
		`path=(~/.local/bin $path); export PATH`,
		`path=($HOME/.local/bin $path)`,
		`path+=(~/.local/bin)`,
	} {
		home, path := zshenvHome(t, line+"\n", 0o644)
		if err := ensureZshenvPath(home, &bytes.Buffer{}); err != nil {
			t.Fatal(err)
		}
		if got := readZshenv(t, path); got != line+"\n" {
			t.Fatalf("%q was changed to %q", line, got)
		}
		// Uninstall never removes a line it did not write.
		if err := removeZshenvPath(home, &bytes.Buffer{}); err != nil || readZshenv(t, path) != line+"\n" {
			t.Fatalf("uninstall touched %q: %v", line, err)
		}
	}
	// A commented-out line does not count.
	home, path := zshenvHome(t, "# export PATH=$HOME/.local/bin:$PATH\n", 0o644)
	if err := ensureZshenvPath(home, &bytes.Buffer{}); err != nil || !strings.Contains(readZshenv(t, path), zshenvBegin) {
		t.Fatalf("a comment counted as a PATH line: %v", err)
	}
}

func TestZshenvUninstallRemovesOnlyTheBlock(t *testing.T) {
	home, path := zshenvHome(t, "export A=1\n", 0o640)
	if err := ensureZshenvPath(home, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(readZshenv(t, path)+"export B=2\n"), 0o640); err != nil {
		t.Fatal(err)
	}
	if err := removeZshenvPath(home, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	if got := readZshenv(t, path); got != "export A=1\nexport B=2\n" {
		t.Fatalf("after uninstall: %q", got)
	}
	if info, _ := os.Stat(path); info.Mode().Perm() != 0o640 {
		t.Fatalf("mode = %v, want 0640 kept", info.Mode().Perm())
	}
	// A file setup created holding only its block is removed with it.
	home, path = zshenvHome(t, "", 0)
	if err := ensureZshenvPath(home, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	if info, _ := os.Stat(path); info.Mode().Perm() != 0o644 {
		t.Fatalf("new file mode = %v", info.Mode().Perm())
	}
	if err := removeZshenvPath(home, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		t.Fatalf("an only-block file stayed: %v", err)
	}
	// The block and a hand-made PATH line together: uninstall takes the block and keeps the hand line.
	home, path = zshenvHome(t, "export A=1\n", 0o644)
	if err := ensureZshenvPath(home, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	hand := `export PATH="$HOME/.local/bin:$PATH"`
	if err := os.WriteFile(path, []byte(readZshenv(t, path)+hand+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := removeZshenvPath(home, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	if got := readZshenv(t, path); got != "export A=1\n"+hand+"\n" {
		t.Fatalf("uninstall with a hand line: %q", got)
	}
	// A block whose end marker was edited away is left as it is.
	broken := "export A=1\n" + zshenvBegin + "\n" + zshenvLine + "\nexport C=3\n"
	home, path = zshenvHome(t, broken, 0o644)
	if err := removeZshenvPath(home, &bytes.Buffer{}); err != nil || readZshenv(t, path) != broken {
		t.Fatalf("a broken block was edited: %v", err)
	}
}

func TestZshenvLinkIsFollowedOnlyInsideHome(t *testing.T) {
	home, _ := zshenvHome(t, "", 0)
	dotfiles := filepath.Join(home, "dotfiles")
	if err := os.Mkdir(dotfiles, 0o755); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(dotfiles, "zshenv")
	if err := os.WriteFile(target, []byte("export A=1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(home, ".zshenv")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	if err := ensureZshenvPath(home, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Lstat(link); fi.Mode()&os.ModeSymlink == 0 {
		t.Fatal("the link was replaced by a file")
	}
	if !strings.Contains(readZshenv(t, target), zshenvBegin) {
		t.Fatal("the linked file did not get the block")
	}
	// A link out of the home folder is refused, and nothing is written there.
	outside := filepath.Join(t.TempDir(), "zshenv")
	if err := os.WriteFile(outside, []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	if err := ensureZshenvPath(home, &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), "links outside") {
		t.Fatalf("a link outside home: %v", err)
	}
	if readZshenv(t, outside) != "x\n" {
		t.Fatal("a file outside home was written")
	}
}
