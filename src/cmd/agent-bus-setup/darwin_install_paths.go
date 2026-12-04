package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"syscall"

	"golang.org/x/sys/unix"
)

var darwinInstallParentChain = func(path string) error {
	return darwinProtectedParents(path, "/", 0, true)
}

var darwinRoleIDs = func(account string) (int, int, error) {
	u, err := darwinLookupUser(account)
	if err != nil {
		return 0, 0, err
	}
	uid, uidErr := strconv.ParseUint(u.Uid, 10, 32)
	gid, gidErr := strconv.ParseUint(u.Gid, 10, 32)
	if uidErr != nil || gidErr != nil || uid == 0 || gid == 0 {
		return 0, 0, fmt.Errorf("invalid uid or gid for macOS role account %q", account)
	}
	return int(uid), int(gid), nil
}

// mkdirat and openat stay inside the directory setup opened, even when the
// daemon owns it. Never pass a role-owned child path to a root chmod or chown.
func openDarwinInstallDir(parent *os.File, name string, uid, gid int, mode os.FileMode) (*os.File, error) {
	path := filepath.Join(parent.Name(), name)
	var before unix.Stat_t
	err := unix.Fstatat(int(parent.Fd()), name, &before, unix.AT_SYMLINK_NOFOLLOW)
	created := errors.Is(err, os.ErrNotExist)
	switch {
	case created:
		if err := checkDarwinOpenACL(parent); err != nil {
			return nil, err
		}
		if err := unix.Mkdirat(int(parent.Fd()), name, 0o700); err != nil {
			return nil, fmt.Errorf("create %s: %w", path, err)
		}
	case err != nil:
		return nil, fmt.Errorf("inspect %s: %w", path, err)
	case before.Mode&unix.S_IFMT != unix.S_IFDIR:
		return nil, fmt.Errorf("%s must be a directory, not a link or a file", path)
	}

	fd, err := unix.Openat(int(parent.Fd()), name, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, fmt.Errorf("open directory %s: %w", path, err)
	}
	f := os.NewFile(uintptr(fd), path)
	if err := validateDarwinInstallDir(f, uid, gid, mode, created); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

func validateDarwinInstallDir(f *os.File, uid, gid int, mode os.FileMode, created bool) error {
	info, err := f.Stat()
	if err != nil {
		return err
	}
	owner := uid
	if created {
		owner = os.Geteuid()
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok || !info.IsDir() || int(st.Uid) != owner || !created && info.Mode().Perm() != mode {
		return fmt.Errorf("%s must be a real %04o directory owned by uid %d (found %s, owner %d)",
			f.Name(), mode, owner, info.Mode(), darwinFileOwner(st))
	}
	if err := checkDarwinOpenACL(f); err != nil {
		return err
	}
	if !created {
		return nil
	}
	if err := f.Chmod(mode); err != nil {
		return err
	}
	return f.Chown(uid, gid)
}

func darwinFileOwner(st *syscall.Stat_t) int {
	if st == nil {
		return -1
	}
	return int(st.Uid)
}

func prepareDarwinRoleDir(path string, uid, gid int, mode os.FileMode) (*os.File, error) {
	parent, err := os.OpenFile(filepath.Dir(path), os.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW, 0)
	if err != nil {
		return nil, err
	}
	defer parent.Close()
	info, err := parent.Stat()
	if err != nil {
		return nil, err
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok || int(st.Uid) != os.Geteuid() || info.Mode().Perm()&0o022 != 0 {
		return nil, fmt.Errorf("%s is not a protected directory (owner %d, mode %04o)", parent.Name(), darwinFileOwner(st), info.Mode().Perm())
	}
	if err := checkDarwinOpenACL(parent); err != nil {
		return nil, err
	}
	return openDarwinInstallDir(parent, filepath.Base(path), uid, gid, mode)
}

func openDarwinSetupJob(path string) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	if err := validateDarwinSetupJob(f); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

func validateDarwinSetupJob(f *os.File) error {
	info, err := f.Stat()
	if err != nil {
		return err
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok || int(st.Uid) != os.Geteuid() || st.Nlink != 1 || !info.Mode().IsRegular() || info.Mode().Perm()&0o022 != 0 {
		return fmt.Errorf("%s is not a protected launchd job file", f.Name())
	}
	return checkDarwinOpenACL(f)
}

func stageDarwinSetupJob(path, job string) (string, error) {
	f, err := os.CreateTemp(filepath.Dir(path), ".agent-bus-job-*.plist")
	if err != nil {
		return "", err
	}
	name := f.Name()
	_, writeErr := f.WriteString(job)
	if err := errors.Join(writeErr, f.Chmod(0o644), f.Sync(), f.Close()); err != nil {
		_ = os.Remove(name)
		return "", err
	}
	return name, nil
}

func publishDarwinSetupJob(staged, path string) error {
	job, err := openDarwinSetupJob(path)
	if err == nil {
		if err := job.Close(); err != nil {
			return err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return os.Rename(staged, path)
}

func checkDarwinInstallExe(id string) (string, error) {
	return protectedDarwinReleaseExe(id, darwinInstallParentChain)
}

func installDarwinBundle(bundle checkedBundle) (string, error) {
	return installBundleChecked(bundle, func(id string) error {
		_, err := checkDarwinInstallExe(id)
		return err
	})
}

func darwinInstallProgramVersion(account, exe, archiveID string, probe func(string, string) (string, string, error)) (string, string, error) {
	if archiveID != "" {
		var err error
		exe, err = checkDarwinInstallExe(archiveID)
		if err != nil {
			return "", "", err
		}
	}
	return probe(account, exe)
}
