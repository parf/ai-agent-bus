package askai

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"syscall"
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
	var dirs []string
	for _, dir := range filepath.SplitList(path) {
		if filepath.IsAbs(dir) && !slices.Contains(macTmuxDirs, filepath.Clean(dir)) {
			dirs = append(dirs, filepath.Clean(dir))
		}
	}
	return findTmux(dirs, macTmuxDirs, uid)
}

// A tmux from the person's own PATH must belong to root or to the person. One
// from a package directory may also belong to that directory's owner. No
// accepted tmux is writable by group or others.
func findTmux(own, packaged []string, uid int) (string, error) {
	for i, dir := range append(slices.Clone(own), packaged...) {
		path := filepath.Join(dir, "tmux")
		// Homebrew links its bin directory into the package's own files.
		resolved, err := filepath.EvalSymlinks(path)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return "", fmt.Errorf("Ask AI cannot use tmux at %s: %v", path, err)
		}
		info, err := os.Stat(resolved)
		if err != nil {
			return "", fmt.Errorf("Ask AI cannot use tmux at %s: %v", path, err)
		}
		if info.IsDir() {
			continue
		}
		stat, ok := info.Sys().(*syscall.Stat_t)
		if !ok || !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 || info.Mode().Perm()&0022 != 0 {
			return "", fmt.Errorf("Ask AI will not run tmux at %s: it must be an executable file "+
				"with no write permission for group or others.", resolved)
		}
		trusted := stat.Uid == 0 || int(stat.Uid) == uid
		if !trusted && i >= len(own) {
			if parent, err := os.Stat(dir); err == nil {
				owner, ok := parent.Sys().(*syscall.Stat_t)
				trusted = ok && owner.Uid == stat.Uid
			}
		}
		if !trusted {
			return "", fmt.Errorf("Ask AI will not run tmux at %s: it belongs to user ID %d, not to root, to you "+
				"or to the owner of a package directory.", resolved, stat.Uid)
		}
		return resolved, nil
	}
	return "", errors.New("Ask AI requires tmux, and none is installed. Install it, for example with `brew install tmux`, then try again.")
}
