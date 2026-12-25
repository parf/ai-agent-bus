// Package private says what is this account's alone, and reads it.
package private

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"strings"
	"syscall"
)

// ErrNot is Read's error for a file that is there and may not be trusted.
var ErrNot = errors.New("not a private file of a session")

// Is says that only this account can use what info is of.
func Is(info fs.FileInfo) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && int(stat.Uid) == os.Geteuid() && info.Mode().Perm()&0o077 == 0
}

// Read reads a small file that is this account's alone, never through a link.
func Read(path string, most int64) (string, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return "", err
	}
	defer f.Close()
	if info, err := f.Stat(); err != nil || !info.Mode().IsRegular() || !Is(info) {
		return "", ErrNot
	}
	text, err := io.ReadAll(io.LimitReader(f, most+1))
	if err != nil || int64(len(text)) > most {
		return "", ErrNot
	}
	return strings.TrimSuffix(string(text), "\n"), nil
}
