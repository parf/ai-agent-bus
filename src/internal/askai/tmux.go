package askai

import (
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"

	"github.com/parf/ai-agent-bus/internal/execpath"
)

// macOS ships no tmux, so Ask AI takes it from where a package manager or
// the administrator installs it. On a shared Mac the administrator who
// installed Homebrew owns its files, so these directories vouch for their
// own owner's programs.
var macTmuxDirs = []string{"/opt/homebrew/bin", "/usr/local/bin", "/opt/local/bin", "/usr/bin", "/bin"}

// MacTmux finds the tmux a macOS Ask AI session runs under, for the runner
// and for agent-bus cli. The error is the refusal shown to the person.
// It looks on the caller's PATH first, then where Homebrew, MacPorts and the
// system install programs.
func MacTmux(uid int, path string) (string, error) {
	return findTmux(filepath.SplitList(path), macTmuxDirs, uid)
}

// A tmux from the person's own PATH must belong to root or to the person. One
// from a package directory may also belong to that directory's owner. No
// accepted tmux is writable by group or others.
func findTmux(own, packaged []string, uid int) (string, error) {
	// The Ask AI launcher checks the directory chain with its Homebrew owner
	// rule after discovery.
	resolved, err := execpath.FindHomebrewFile("tmux", own, packaged, uid)
	if errors.Is(err, fs.ErrNotExist) {
		return "", errors.New("Ask AI requires tmux, and none is installed. Install it, for example with `brew install tmux`, then try again.")
	}
	if err != nil {
		return "", fmt.Errorf("Ask AI %w", err)
	}
	return resolved, nil
}
