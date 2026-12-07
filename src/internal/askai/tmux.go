package askai

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// MacTmux is the tmux a macOS Ask AI session runs under, for the runner and
// for agent-bus cli: the one the installed release carries as tools/tmux
// beside the running program, exe. It is never taken from PATH: a Homebrew
// tmux before 3.8 renames a session whose name has dots, and the session is
// then never found again (J216). A release without it is refused by name.
func MacTmux(uid int, exe string) (string, error) {
	return releaseTmux(uid, exe, filepath.EvalSymlinks, os.Lstat, StatProgram)
}

func releaseTmux(uid int, exe string, resolve func(string) (string, error), lstat func(string) (fs.FileInfo, error), stat ProgramStat) (string, error) {
	real, err := resolve(exe)
	if err != nil {
		return "", fmt.Errorf("Ask AI cannot find its own program %s: %w", exe, err)
	}
	path := filepath.Join(filepath.Dir(real), "tools", "tmux")
	if _, err := lstat(path); errors.Is(err, fs.ErrNotExist) {
		return "", fmt.Errorf("Ask AI requires the tmux its agent-bus release carries, %s, and this release has none. Install a full macOS release with agent-bus-setup, then try again.", path)
	}
	checked, err := CheckProgram(path, uid, true, resolve, stat)
	if err != nil {
		return "", fmt.Errorf("Ask AI refuses the tmux of its release: %w", err)
	}
	return checked, nil
}
