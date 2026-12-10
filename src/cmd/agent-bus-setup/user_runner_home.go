package main

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/parf/ai-agent-bus/internal/askai"
	"golang.org/x/sys/unix"
)

const runnerDirFlags = unix.O_RDONLY | unix.O_DIRECTORY | unix.O_NOFOLLOW | unix.O_CLOEXEC

// openRunnerHomeDir walks from / using directory descriptors. The home and
// its descendants must be writable only by their owner. A root-owned sticky
// ancestor protects the next entry, whose owner is checked on its descriptor.
func openRunnerHomeDir(home, relative string, create bool) (int, error) {
	home = filepath.Clean(home)
	if home == "/" || !filepath.IsAbs(home) {
		return -1, fmt.Errorf("invalid runner home %s", home)
	}
	homeParts := strings.Split(strings.TrimPrefix(home, "/"), "/")
	parts := append(homeParts, strings.Split(relative, "/")...)
	uid := os.Geteuid()
	dir, err := unix.Open("/", runnerDirFlags, 0)
	if err != nil {
		return -1, err
	}
	defer func() {
		if dir >= 0 {
			_ = unix.Close(dir)
		}
	}()
	path := "/"
	for i, part := range parts {
		path = filepath.Join(path, part)
		next, err := unix.Openat(dir, part, runnerDirFlags, 0)
		if errors.Is(err, unix.ENOENT) && i >= len(homeParts) {
			if !create {
				return -1, os.ErrNotExist
			}
			if err := unix.Mkdirat(dir, part, 0o700); err != nil && !errors.Is(err, unix.EEXIST) {
				return -1, fmt.Errorf("create runner directory %s: %w", path, err)
			}
			next, err = unix.Openat(dir, part, runnerDirFlags, 0)
		}
		if err != nil {
			return -1, fmt.Errorf("unsafe runner directory %s: cannot open a real directory without following links: %w", path, err)
		}
		_ = unix.Close(dir)
		dir = next
		var st unix.Stat_t
		if err := unix.Fstat(dir, &st); err != nil {
			return -1, fmt.Errorf("check runner directory %s: %w", path, err)
		}
		owner := int(st.Uid)
		if owner != uid && (owner != 0 || i == len(parts)-1) {
			return -1, fmt.Errorf("unsafe runner directory %s: owned by uid %d", path, owner)
		}
		stickyAncestor := i < len(homeParts)-1 && owner == 0 && st.Mode&unix.S_ISVTX != 0
		if st.Mode&0o022 != 0 && !stickyAncestor {
			return -1, fmt.Errorf("unsafe runner directory %s: group- or other-writable (mode %#o); run: chmod go-w %s", path, st.Mode&0o777, path)
		}
	}
	result := dir
	dir = -1
	return result, nil
}

// Observe both paths as the login before asking root to plan any writes.
func observeRunnerHome(home string) userSeen {
	var seen userSeen
	for _, check := range []struct {
		rel  string
		kind *string
	}{{userStateRel, &seen.State}, {userAgentsRel, &seen.Agents}} {
		dir, err := openRunnerHomeDir(home, check.rel, false)
		switch {
		case errors.Is(err, os.ErrNotExist):
			*check.kind = "missing"
		case err != nil:
			*check.kind = "other"
			if seen.DirProblem == "" {
				seen.DirProblem = err.Error()
			}
		default:
			*check.kind = "dir"
			if check.rel == userStateRel {
				seen.Token = runnerHomeToken(dir)
			}
			_ = unix.Close(dir)
		}
	}
	return seen
}

// Check both paths before creating anything, and never remode an existing path.
func mkdirPrivateRunnerDirs(home, state, agents string) error {
	var missing []string
	for _, dir := range []string{state, agents} {
		fd, err := openRunnerHomeDir(home, dir, false)
		switch {
		case err == nil:
			_ = unix.Close(fd)
		case errors.Is(err, os.ErrNotExist):
			missing = append(missing, dir)
		default:
			return err
		}
	}
	for _, dir := range missing {
		fd, err := openRunnerHomeDir(home, dir, true)
		if err != nil {
			return err
		}
		_ = unix.Close(fd)
	}
	return nil
}

func runnerHomeToken(dir int) string {
	fd, err := unix.Openat(dir, "runner.env", unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return ""
	}
	file := os.NewFile(uintptr(fd), "runner.env")
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return ""
	}
	b, err := io.ReadAll(io.LimitReader(file, 4096))
	if err != nil || len(b) == 4096 {
		return ""
	}
	return parseEnvToken(b)
}

// Write, sync and replace inside the checked state directory. Neither a
// changed ancestor nor an existing runner.env link can redirect the write.
func writeRunnerHomeToken(home, state, token string) error {
	dir, err := openRunnerHomeDir(home, state, false)
	if err != nil {
		return err
	}
	defer unix.Close(dir)
	var random [16]byte
	if _, err := rand.Read(random[:]); err != nil {
		return err
	}
	name := ".runner-env-" + hex.EncodeToString(random[:])
	fd, err := unix.Openat(dir, name, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0o600)
	if err != nil {
		return err
	}
	defer unix.Unlinkat(dir, name, 0)
	file := os.NewFile(uintptr(fd), name)
	defer file.Close()
	if _, err := file.WriteString("AGENT_BUS_TOKEN=" + token + "\n"); err != nil {
		return err
	}
	if err := file.Sync(); err != nil {
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	return unix.Renameat(dir, name, dir, "runner.env")
}

func removeRunnerHomeData(home, target string) error {
	switch target {
	case "state":
		return os.RemoveAll(filepath.Join(home, userStateRel))
	case "agents":
		return os.RemoveAll(filepath.Join(home, userAgentsRel))
	case "ask-ai":
		if err := removeRunnerHomeTree(home, askai.StateDirRelative); err != nil {
			return err
		}
		return removeRunnerHomeTree(home, askai.WorkDir("."))
	default:
		return fmt.Errorf("helper: remove state, agents or ask-ai")
	}
}

// Work from the checked parent descriptor. A link at the requested name
// can be unlinked, but a symlink in an ancestor or in the tree is never used
// to reach another directory.
func removeRunnerHomeTree(home, relative string) error {
	if !filepath.IsLocal(relative) || filepath.Clean(relative) != relative || relative == "." {
		return fmt.Errorf("invalid runner data path %q", relative)
	}
	parentPath := filepath.Dir(relative)
	fd, err := openRunnerHomeDir(home, parentPath, false)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	parent := os.NewFile(uintptr(fd), filepath.Join(home, parentPath))
	defer parent.Close()
	name := filepath.Base(relative)
	path := filepath.Join(parent.Name(), name)
	var st unix.Stat_t
	switch err := unix.Fstatat(fd, name, &st, unix.AT_SYMLINK_NOFOLLOW); {
	case errors.Is(err, os.ErrNotExist):
		return nil
	case err != nil:
		return fmt.Errorf("check %s: %w", path, err)
	}
	switch st.Mode & unix.S_IFMT {
	case unix.S_IFLNK:
		if err := unix.Unlinkat(fd, name, 0); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("unlink %s: %w", path, err)
		}
		return nil
	case unix.S_IFDIR:
	default:
		return fmt.Errorf("refusing to remove %s: expected a directory or a symlink", path)
	}
	dir, err := openDarwinAt(parent, name, unix.O_RDONLY|unix.O_DIRECTORY, 0)
	if err != nil {
		return err
	}
	defer dir.Close()
	checkMount, err := runnerRemovalMountGuard(parent)
	if err != nil {
		return err
	}
	if err := walkSetupTree(dir, checkMount, true); err != nil {
		return err
	}
	if err := unix.Unlinkat(fd, name, unix.AT_REMOVEDIR); err != nil {
		return fmt.Errorf("remove %s: %w", path, err)
	}
	return nil
}

func runnerRemovalMountGuard(parent *os.File) (func(*os.File) error, error) {
	if runtime.GOOS == "linux" {
		return linuxMountGuard(parent, linuxMountID)
	}
	var parentStat unix.Stat_t
	if err := unix.Fstat(int(parent.Fd()), &parentStat); err != nil {
		return nil, err
	}
	return func(child *os.File) error {
		var childStat unix.Stat_t
		if err := unix.Fstat(int(child.Fd()), &childStat); err != nil {
			return err
		}
		if childStat.Dev != parentStat.Dev {
			return fmt.Errorf("%s is on a separate volume from %s", child.Name(), parent.Name())
		}
		return nil
	}, nil
}
