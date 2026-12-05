package main

import (
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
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
	before, err := darwinEntryInfo(parent, name)
	created := errors.Is(err, os.ErrNotExist)
	switch {
	case created:
		if err := checkDarwinRootACL(parent); err != nil {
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

	f, err := openDarwinAt(parent, name, unix.O_RDONLY|unix.O_DIRECTORY, 0)
	if err != nil {
		return nil, err
	}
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
	if err := checkDarwinRootACL(f); err != nil {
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

func prepareDarwinRoleDir(path string, uid, gid int, mode os.FileMode, check func(string) error) (*os.File, error) {
	parent, err := openDarwinManagedParent(path, check)
	if err != nil {
		return nil, err
	}
	defer parent.Close()
	return openDarwinInstallDir(parent, filepath.Base(path), uid, gid, mode)
}

func openDarwinSetupJob(path string) (*os.File, error) {
	parent, err := openDarwinSetupDirectory(filepath.Dir(path))
	if err != nil {
		return nil, err
	}
	defer parent.Close()
	f, err := openDarwinAt(parent, filepath.Base(path), unix.O_RDONLY|unix.O_NONBLOCK, 0)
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
	return checkDarwinRootACL(f)
}

func stageDarwinSetupJob(path, job string, check func(string) error) (string, error) {
	parent, err := openDarwinManagedParent(path, check)
	if err != nil {
		return "", err
	}
	defer parent.Close()
	name := ".agent-bus-job-" + rand.Text() + ".plist"
	f, err := openDarwinAt(parent, name, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL, 0o600)
	if err != nil {
		return "", err
	}
	_, writeErr := f.WriteString(job)
	if err := errors.Join(writeErr, f.Chmod(0o644), f.Sync(), f.Close()); err != nil {
		_ = unix.Unlinkat(int(parent.Fd()), name, 0)
		return "", err
	}
	return filepath.Join(parent.Name(), name), nil
}

func publishDarwinSetupJob(staged, path string, check func(string) error) error {
	parent, err := openDarwinManagedParent(path, check)
	if err != nil {
		return err
	}
	defer parent.Close()
	if filepath.Dir(staged) != parent.Name() {
		return fmt.Errorf("%s is outside the launchd job directory", staged)
	}
	name, stagedName := filepath.Base(path), filepath.Base(staged)
	if err := inspectDarwinSetupJob(parent, name); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := inspectDarwinSetupJob(parent, stagedName); err != nil {
		return err
	}
	return unix.Renameat(int(parent.Fd()), stagedName, int(parent.Fd()), name)
}

func inspectDarwinSetupJob(parent *os.File, name string) error {
	f, err := openDarwinAt(parent, name, unix.O_RDONLY|unix.O_NONBLOCK, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	return validateDarwinSetupJob(f)
}

func removeDarwinSetupJob(path string, check func(string) error) error {
	parent, err := openDarwinManagedParent(path, check)
	if err != nil {
		return err
	}
	defer parent.Close()
	name := filepath.Base(path)
	if err := inspectDarwinSetupJob(parent, name); err != nil {
		return err
	}
	return unix.Unlinkat(int(parent.Fd()), name, 0)
}

func openDarwinProtectedExecutable(path string, check func(string) error) (*os.File, error) {
	parent, err := openDarwinManagedParent(path, check)
	if err != nil {
		return nil, err
	}
	defer parent.Close()
	return openDarwinAt(parent, filepath.Base(path), unix.O_RDONLY|unix.O_NONBLOCK, 0)
}

func checkDarwinInstallExe(id string) (string, error) {
	return protectedDarwinReleaseExe(id, darwinInstallParentChain)
}

func installDarwinBundle(bundle checkedBundle) (string, error) {
	return darwinInstall.installBundle(bundle)
}

// installBundle installs the release into the layout's tree; the root
// install also proves the release executable sits in its protected tree.
func (l darwinLayout) installBundle(bundle checkedBundle) (string, error) {
	return l.releasePaths().installBundleChecked(bundle, func(id string) error {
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

// rootOwnedChain and the descriptor operations in this file enforce the
// managed-tree invariant. Root never acts through a path another principal
// can influence: verify the owner, mode, absence of non-root ACL permits,
// and real directories before opening a child relative to the checked fd.
// Daemon-owned directories are explicitly admitted as daemon state. They
// are never authority for following links or choosing a privileged target.
func rootOwnedChain(path, top string, owner uint32) error {
	return darwinProtectedParents(path, top, owner, false)
}

func darwinProtectedParents(path, top string, owner uint32, allowMissing bool) error {
	rel, err := filepath.Rel(top, filepath.Dir(path))
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return fmt.Errorf("%s is outside the protected directory %s", path, top)
	}
	f, err := openDarwinDirectory(top)
	if err != nil {
		return err
	}
	defer func() { f.Close() }()
	if err := checkDarwinManagedDirectory(f, int(owner)); err != nil {
		return err
	}
	if rel == "." {
		return nil
	}
	for _, name := range strings.Split(rel, string(filepath.Separator)) {
		current := filepath.Join(f.Name(), name)
		next, err := openDarwinAt(f, name, unix.O_RDONLY|unix.O_DIRECTORY, 0)
		if errors.Is(err, os.ErrNotExist) {
			if allowMissing {
				return nil
			}
			return fmt.Errorf("%s is missing; the daemon's install makes it; refusing to prepare %s", current, path)
		}
		if errors.Is(err, unix.ENOTDIR) || errors.Is(err, unix.ELOOP) {
			return fmt.Errorf("%s is not a directory but a link or a file; refusing to prepare %s under it", current, path)
		}
		if err != nil {
			return err
		}
		f.Close()
		f = next
		if err := checkDarwinManagedDirectory(f, int(owner)); err != nil {
			return err
		}
	}
	return nil
}

func checkDarwinManagedDirectory(f *os.File, owner int) error {
	info, err := f.Stat()
	if err != nil {
		return err
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok || !info.IsDir() || int(st.Uid) != owner || info.Mode().Perm()&0o022 != 0 {
		return fmt.Errorf("%s can be changed by an account other than root (owner %d, mode %04o)", f.Name(), darwinFileOwner(st), info.Mode().Perm())
	}
	return checkDarwinRootACL(f)
}

func openDarwinManagedParent(path string, check func(string) error) (*os.File, error) {
	if err := check(path); err != nil {
		return nil, err
	}
	f, err := openDarwinDirectory(filepath.Dir(path))
	if err != nil {
		return nil, err
	}
	if err := checkDarwinManagedDirectory(f, os.Geteuid()); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

func openDarwinAt(parent *os.File, name string, flags int, mode uint32) (*os.File, error) {
	if name == "" || name == "." || name == ".." || filepath.Base(name) != name {
		return nil, fmt.Errorf("invalid file entry %q", name)
	}
	path := filepath.Join(parent.Name(), name)
	fd, err := unix.Openat(int(parent.Fd()), name, flags|unix.O_NOFOLLOW|unix.O_CLOEXEC, mode)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	return os.NewFile(uintptr(fd), path), nil
}

func darwinEntryInfo(parent *os.File, name string) (unix.Stat_t, error) {
	var info unix.Stat_t
	err := unix.Fstatat(int(parent.Fd()), name, &info, unix.AT_SYMLINK_NOFOLLOW)
	return info, err
}

func walkableParents(dir string) error {
	var missing []string
	for p := filepath.Dir(dir); ; p = filepath.Dir(p) {
		if _, err := os.Lstat(p); err == nil {
			break
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		missing = append(missing, p)
	}
	for i := len(missing) - 1; i >= 0; i-- {
		path := missing[i]
		parent, err := openDarwinManagedParent(path, darwinInstallParentChain)
		if err != nil {
			return err
		}
		f, err := openDarwinInstallDir(parent, filepath.Base(path), os.Geteuid(), os.Getegid(), 0o755)
		parent.Close()
		if err != nil {
			return err
		}
		f.Close()
	}
	return nil
}

func openDarwinDirectory(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW, 0)
}

func openDarwinSetupDirectory(path string) (*os.File, error) {
	f, err := openDarwinDirectory(path)
	if err != nil {
		return nil, err
	}
	if err := checkDarwinManagedDirectory(f, os.Geteuid()); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

func createDarwinPrivateRoot(parent *os.File, name string, reuse bool) (*os.File, error) {
	err := unix.Mkdirat(int(parent.Fd()), name, 0o700)
	created := err == nil
	if !created && !(reuse && errors.Is(err, os.ErrExist)) {
		return nil, err
	}
	f, err := openDarwinAt(parent, name, unix.O_RDONLY|unix.O_DIRECTORY, 0)
	if err != nil {
		return nil, err
	}
	if err := verifyDarwinPrivateFD(f, created); err != nil {
		f.Close()
		if created {
			_ = unix.Unlinkat(int(parent.Fd()), name, unix.AT_REMOVEDIR)
		}
		return nil, err
	}
	return f, nil
}

func verifyDarwinPrivateRoot(path string) error {
	f, err := openDarwinDirectory(path)
	if err != nil {
		return err
	}
	defer f.Close()
	return verifyDarwinPrivateFD(f, false)
}

func verifyDarwinPrivateFD(f *os.File, created bool) error {
	info, err := f.Stat()
	if err != nil {
		return err
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok || int(st.Uid) != os.Geteuid() || !info.IsDir() || !created && info.Mode().Perm() != 0o700 {
		return fmt.Errorf("%s must be a real, private setup-owned directory", f.Name())
	}
	if created {
		if err := stripDarwinFileACL(f); err != nil {
			return fmt.Errorf("remove inherited macOS ACL on %s: %w", f.Name(), err)
		}
		if err := f.Chmod(0o700); err != nil {
			return err
		}
	}
	return verifyDarwinEmptyACL(f)
}

func makeDarwinStateStage(parent, prefix string) (string, error) {
	dir, err := openDarwinSetupDirectory(parent)
	if err != nil {
		return "", err
	}
	defer dir.Close()
	private, err := createDarwinPrivateRoot(dir, prefix+rand.Text(), false)
	if err != nil {
		return "", err
	}
	defer private.Close()
	if err := makeDarwinStateDir(private, "home"); err != nil {
		_ = unix.Unlinkat(int(dir.Fd()), filepath.Base(private.Name()), unix.AT_REMOVEDIR)
		return "", err
	}
	return filepath.Join(private.Name(), "home"), nil
}

func makeDarwinStateDir(parent *os.File, name string) error {
	return unix.Mkdirat(int(parent.Fd()), name, 0o700)
}

func removeDarwinStateStage(private string) error {
	if err := verifyDarwinPrivateRoot(private); err != nil {
		return err
	}
	dir, err := os.OpenRoot(filepath.Dir(private))
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.RemoveAll(filepath.Base(private))
}

func publishDarwinSnapshot(stage, destination string) error {
	src, err := openDarwinDirectory(filepath.Dir(stage))
	if err != nil {
		return err
	}
	defer src.Close()
	dst, err := openDarwinDirectory(filepath.Dir(destination))
	if err != nil {
		return err
	}
	defer dst.Close()
	for _, private := range []*os.File{src, dst} {
		if err := verifyDarwinPrivateFD(private, false); err != nil {
			return err
		}
	}
	name := filepath.Base(destination)
	if _, err := darwinEntryInfo(dst, name); !errors.Is(err, os.ErrNotExist) {
		if err != nil {
			return err
		}
		return fmt.Errorf("snapshot %s already exists", destination)
	}
	if err := unix.Renameat(int(src.Fd()), filepath.Base(stage), int(dst.Fd()), name); err != nil {
		return err
	}
	return dst.Sync()
}

func copyDarwinStateLink(src, dst *os.File, name string, info unix.Stat_t) error {
	buf := make([]byte, unix.PathMax)
	n, err := unix.Readlinkat(int(src.Fd()), name, buf)
	if err != nil {
		return err
	}
	if n == len(buf) {
		return fmt.Errorf("symbolic link target is too long")
	}
	if err := unix.Symlinkat(string(buf[:n]), int(dst.Fd()), name); err != nil {
		return err
	}
	return unix.Fchownat(int(dst.Fd()), name, int(info.Uid), int(info.Gid), unix.AT_SYMLINK_NOFOLLOW)
}

func finishDarwinStateCopy(src, dst *os.File) error {
	info, err := src.Stat()
	if err != nil {
		return err
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return fmt.Errorf("cannot read ownership of %s", src.Name())
	}
	if err := dst.Chmod(info.Mode().Perm()); err != nil {
		return err
	}
	if err := dst.Chown(int(st.Uid), int(st.Gid)); err != nil {
		return err
	}
	if !info.IsDir() {
		mtime := unix.NsecToTimeval(info.ModTime().UnixNano())
		if err := unix.Futimes(int(dst.Fd()), []unix.Timeval{mtime, mtime}); err != nil {
			return err
		}
	}
	return dst.Sync()
}

func syncDarwinStage(path string) error {
	f, err := openDarwinDirectory(path)
	if err != nil {
		return err
	}
	defer f.Close()
	if err := verifyDarwinPrivateFD(f, false); err != nil {
		return err
	}
	return f.Sync()
}

func syncDarwinSetupDirectory(path string) error {
	f, err := openDarwinSetupDirectory(path)
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Sync()
}

func exchangeDarwinUpgradeHome(stage, home string) error {
	from, err := openDarwinDirectory(filepath.Dir(stage))
	if err != nil {
		return err
	}
	defer from.Close()
	if err := verifyDarwinPrivateFD(from, false); err != nil {
		return err
	}
	to, err := openDarwinSetupDirectory(filepath.Dir(home))
	if err != nil {
		return err
	}
	defer to.Close()
	fromName, toName := filepath.Base(stage), filepath.Base(home)
	var owner uint32
	for i, side := range []struct {
		parent *os.File
		name   string
	}{{from, fromName}, {to, toName}} {
		f, err := openDarwinAt(side.parent, side.name, unix.O_RDONLY|unix.O_DIRECTORY, 0)
		if err != nil {
			return err
		}
		info, statErr := f.Stat()
		aclErr := checkDarwinRootACL(f)
		f.Close()
		if err := errors.Join(statErr, aclErr); err != nil {
			return err
		}
		st, ok := info.Sys().(*syscall.Stat_t)
		if !ok || info.Mode().Perm() != 0o700 || i > 0 && st.Uid != owner {
			return fmt.Errorf("%s must be a private directory owned by the daemon account", filepath.Join(side.parent.Name(), side.name))
		}
		owner = st.Uid
	}
	return exchangeDarwinEntries(int(from.Fd()), fromName, int(to.Fd()), toName)
}
