//go:build linux || darwin

package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/parf/ai-agent-bus/internal/askai"
)

func mustOwnAskAIDir(path string, uid int, forbid fs.FileMode) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok || int(st.Uid) != uid || !info.IsDir() || info.Mode().Perm()&forbid != 0 {
		return fmt.Errorf("Ask AI needs a private directory owned by the runner user: %s", path)
	}
	return nil
}

func makeAskAIDir(path string, uid int, forbid fs.FileMode) error {
	if err := os.Mkdir(path, 0700); err != nil && !errors.Is(err, fs.ErrExist) {
		return err
	}
	return mustOwnAskAIDir(path, uid, forbid)
}

// Give Ask AI private state outside the normal Claude profile and Bus state.
func askAIStateDir(home string, uid int) (string, error) {
	resolved, err := filepath.EvalSymlinks(home)
	if err != nil || resolved != home || !filepath.IsAbs(home) || home == "/" {
		return "", errors.New("Ask AI requires a real absolute home for the runner login.")
	}
	if err := mustOwnAskAIDir(home, uid, 0022); err != nil {
		return "", err
	}
	path := home
	parts := strings.Split(askai.StateDirRelative, "/")
	for i, part := range parts {
		path = filepath.Join(path, part)
		forbid := fs.FileMode(0022)
		if i == len(parts)-1 {
			forbid = 0077
		}
		if err := makeAskAIDir(path, uid, forbid); err != nil {
			return "", err
		}
	}
	return path, nil
}

// askAIWorkDir makes Ask AI's working directory under a real home, each folder
// the login's own and closed to others' writes, the last one private.
func askAIWorkDir(home string, uid int) (string, error) {
	resolved, err := filepath.EvalSymlinks(home)
	if err != nil || resolved != home || !filepath.IsAbs(home) || home == "/" {
		return "", errors.New("Ask AI requires a real absolute home for the runner login.")
	}
	path := home
	for i, part := range askai.WorkDirParts {
		path = filepath.Join(path, part)
		forbid := fs.FileMode(0022)
		if i == len(askai.WorkDirParts)-1 {
			forbid = 0077
		}
		if err := makeAskAIDir(path, uid, forbid); err != nil {
			return "", err
		}
	}
	return path, nil
}
