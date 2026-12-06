package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// The user install's commands live in ~/.local/bin. zsh reads ~/.zshenv for
// every shell, ssh commands included, while ~/.zshrc serves only interactive
// ones, so setup puts the folder on PATH there, in a marked block of its own
// (INSTALL-macos-user.md#what-you-get).
const (
	zshenvBegin = "# >>> agent-bus: ~/.local/bin on PATH >>>"
	zshenvEnd   = "# <<< agent-bus <<<"
	zshenvLine  = `case ":$PATH:" in *":$HOME/.local/bin:"*) ;; *) export PATH="$HOME/.local/bin:$PATH" ;; esac`
)

// loginHome is the login's home folder, the one the layout's command folder sits in.
func (l darwinLayout) loginHome() string { return filepath.Dir(filepath.Dir(l.bin)) }

// zshenvPath is the file to edit: ~/.zshenv, or the file a link there names
// inside the home folder; a link out of it is refused, never followed.
func zshenvPath(home string) (string, error) {
	path := filepath.Join(home, ".zshenv")
	real, err := filepath.EvalSymlinks(path)
	if errors.Is(err, os.ErrNotExist) {
		if _, lerr := os.Lstat(path); lerr == nil {
			return "", fmt.Errorf("%s is a link to a missing file; add ~/.local/bin to PATH yourself", path)
		}
		return path, nil
	}
	if err != nil {
		return "", err
	}
	if real != path && insideHome(home, real) != nil {
		return "", fmt.Errorf("%s links outside %s; add ~/.local/bin to PATH yourself", path, home)
	}
	return real, nil
}

// hasLocalBinOnPath says a line already puts ~/.local/bin on PATH: our block,
// or any uncommented line naming both PATH, or zsh's path array (path=( or
// path+=( ), and .local/bin, such as a hand-made one.
func hasLocalBinOnPath(text string) bool {
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == zshenvBegin {
			return true
		}
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		names := strings.Contains(line, "PATH") || strings.Contains(line, "path=(") || strings.Contains(line, "path+=(")
		if names && strings.Contains(line, ".local/bin") {
			return true
		}
	}
	return false
}

// ensureZshenvPath adds the marked block to ~/.zshenv unless a line there
// already puts ~/.local/bin on PATH; it never adds a second one.
func ensureZshenvPath(home string, out io.Writer) error {
	path, err := zshenvPath(home)
	if err != nil {
		return err
	}
	data, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if hasLocalBinOnPath(string(data)) {
		return nil
	}
	if len(data) > 0 && !bytes.HasSuffix(data, []byte("\n")) {
		data = append(data, '\n')
	}
	data = append(data, zshenvBegin+"\n"+zshenvLine+"\n"+zshenvEnd+"\n"...)
	if err := replaceFileKeepingMode(path, data); err != nil {
		return err
	}
	fmt.Fprintf(out, "Put ~/.local/bin on PATH for every zsh in %s; open a new shell to use it.\n", path)
	return nil
}

// removeZshenvPath removes only setup's own marked block, never another line.
func removeZshenvPath(home string, out io.Writer) error {
	path, err := zshenvPath(home)
	if err != nil {
		return err
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	lines := strings.SplitAfter(string(data), "\n")
	var kept []string
	inside, removed := false, false
	for _, line := range lines {
		switch trimmed := strings.TrimSpace(line); {
		case !inside && trimmed == zshenvBegin:
			inside, removed = true, true
		case inside && trimmed == zshenvEnd:
			inside = false
		case !inside:
			kept = append(kept, line)
		}
	}
	if !removed || inside {
		// No block, or one whose end marker was edited away: leave the file as it is.
		return nil
	}
	rest := strings.Join(kept, "")
	if strings.TrimSpace(rest) == "" {
		// The block was all the file held, as when setup created it: remove the file.
		if err := os.Remove(path); err != nil {
			return err
		}
	} else if err := replaceFileKeepingMode(path, []byte(rest)); err != nil {
		return err
	}
	fmt.Fprintf(out, "Removed agent-bus's PATH block from %s.\n", path)
	return nil
}

// replaceFileKeepingMode writes data through a temporary file in the same
// folder and a rename, keeping an existing file's mode and owner; a new file
// is 0644, the login's own.
func replaceFileKeepingMode(path string, data []byte) error {
	mode := os.FileMode(0o644)
	uid, gid := -1, -1
	if info, err := os.Stat(path); err == nil {
		mode = info.Mode().Perm()
		if st, ok := info.Sys().(*syscall.Stat_t); ok {
			uid, gid = int(st.Uid), int(st.Gid)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".zshenv.agent-bus-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name)
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
		tmp.Close()
		return err
	}
	if uid >= 0 && (uid != os.Geteuid() || gid != os.Getegid()) {
		if err := tmp.Chown(uid, gid); err != nil {
			tmp.Close()
			return err
		}
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(name, path)
}
