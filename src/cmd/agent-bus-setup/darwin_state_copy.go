package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"syscall"

	"golang.org/x/sys/unix"
)

// Keep the entire tree behind a setup-owned 0700 directory until publication.
// Changing the copied home's owner must never expose a half-populated tree.
func stageDarwinState(source, parent, prefix string) (string, error) {
	private, err := os.MkdirTemp(parent, prefix)
	if err != nil {
		return "", err
	}
	stage := filepath.Join(private, "home")
	if err := os.Mkdir(stage, 0o700); err != nil {
		_ = os.RemoveAll(private)
		return "", err
	}
	if err := copyDarwinState(source, stage); err != nil {
		_ = os.RemoveAll(private)
		return "", err
	}
	if err := syncDir(private); err != nil {
		_ = os.RemoveAll(private)
		return "", err
	}
	return stage, nil
}

func copyDarwinState(source, destination string) error {
	const dirFlags = os.O_RDONLY | unix.O_DIRECTORY | unix.O_NOFOLLOW
	src, err := os.OpenFile(source, dirFlags, 0)
	if err != nil {
		return err
	}
	defer src.Close()
	dst, err := os.OpenFile(destination, dirFlags, 0)
	if err != nil {
		return err
	}
	defer dst.Close()
	return copyDarwinStateDir(src, dst)
}

func copyDarwinStateDir(src, dst *os.File) error {
	entries, err := src.ReadDir(-1)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if err := copyDarwinStateEntry(src, dst, entry.Name()); err != nil {
			return fmt.Errorf("copy daemon state %s: %w", filepath.Join(src.Name(), entry.Name()), err)
		}
	}
	return finishDarwinStateCopy(src, dst)
}

func copyDarwinStateEntry(src, dst *os.File, name string) error {
	var info unix.Stat_t
	if err := unix.Fstatat(int(src.Fd()), name, &info, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return err
	}
	switch info.Mode & unix.S_IFMT {
	case unix.S_IFLNK:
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
	case unix.S_IFDIR, unix.S_IFREG:
	default:
		return fmt.Errorf("refusing special file")
	}

	in, err := openDarwinStateEntry(src, name, unix.O_RDONLY|unix.O_NONBLOCK, 0)
	if err != nil {
		return err
	}
	defer in.Close()
	opened, err := in.Stat()
	if err != nil {
		return err
	}
	if opened.IsDir() && info.Mode&unix.S_IFMT == unix.S_IFDIR {
		if err := unix.Mkdirat(int(dst.Fd()), name, 0o700); err != nil {
			return err
		}
		out, err := openDarwinStateEntry(dst, name, unix.O_RDONLY|unix.O_DIRECTORY, 0)
		if err != nil {
			return err
		}
		defer out.Close()
		return copyDarwinStateDir(in, out)
	}
	if !opened.Mode().IsRegular() || info.Mode&unix.S_IFMT != unix.S_IFREG {
		return fmt.Errorf("file type changed while opening")
	}
	out, err := openDarwinStateEntry(dst, name, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	defer out.Close()
	if _, err := io.Copy(out, in); err != nil {
		return err
	}
	return finishDarwinStateCopy(in, out)
}

func openDarwinStateEntry(parent *os.File, name string, flags int, mode uint32) (*os.File, error) {
	fd, err := unix.Openat(int(parent.Fd()), name, flags|unix.O_NOFOLLOW|unix.O_CLOEXEC, mode)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(fd), filepath.Join(parent.Name(), name)), nil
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

func snapshotDarwinState(source, destination string) error {
	if _, err := os.Lstat(destination); !errors.Is(err, os.ErrNotExist) {
		if err == nil {
			return fmt.Errorf("snapshot %s already exists", destination)
		}
		return err
	}
	parent := filepath.Dir(destination)
	stage, err := stageDarwinState(source, parent, ".mac-snapshot-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(filepath.Dir(stage))
	if err := os.Rename(stage, destination); err != nil {
		return err
	}
	return syncDir(parent)
}
