package main

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/parf/ai-agent-bus/internal/agentmeta"
)

// packageDigest describes the installed tree, not its timestamps. WalkDir is
// ordered and never follows links outside the package; a link's target is part
// of the digest. Permission changes matter just as code changes do.
func packageDigest(dir string) (string, error) {
	h := sha256.New()
	err := filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		return hashPackageEntry(h, path, filepath.ToSlash(rel), entry, agentmeta.OpenFile, os.Readlink)
	})
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", h.Sum(nil)), nil
}

// checkoutSupportDigest uses paths relative to src as labels. Opening src as
// a root keeps reads inside the checkout, even if a support path is a link.
func checkoutSupportDigest(agents string) (string, error) {
	src, err := os.OpenRoot(filepath.Dir(agents))
	if err != nil {
		return "", err
	}
	defer src.Close()

	h := sha256.New()
	open := func(path string) (*os.File, error) {
		f, err := src.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
		if err != nil {
			return nil, err
		}
		info, err := f.Stat()
		if err == nil && !info.Mode().IsRegular() {
			err = fmt.Errorf("%s: not a regular file", path)
		}
		if err != nil {
			f.Close()
			return nil, err
		}
		return f, nil
	}
	appendEntry := func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		return hashPackageEntry(h, path, path, entry, open, src.Readlink)
	}
	for _, name := range []string{
		"agents/shared",
		"agents/VERSION",
		"clients/python/agent_bus",
		"clients/typescript/src",
		"internal/version/VERSION",
	} {
		info, err := src.Lstat(name)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return "", fmt.Errorf("checkout support %s: %w", name, err)
		}
		if info.IsDir() {
			err = fs.WalkDir(src.FS(), name, appendEntry)
		} else {
			// WalkDir follows the root if it is a link; record just its target.
			err = appendEntry(name, fs.FileInfoToDirEntry(info), nil)
		}
		if err != nil {
			return "", fmt.Errorf("checkout support %s: %w", name, err)
		}
	}
	return fmt.Sprintf("%x", h.Sum(nil)), nil
}

func hashPackageEntry(h io.Writer, path, label string, entry fs.DirEntry, open func(string) (*os.File, error), readlink func(string) (string, error)) error {
	name := entry.Name()
	ignored := name == ".git" || (entry.IsDir() && name == "__pycache__") ||
		strings.HasSuffix(name, ".pyc") || strings.Contains(name, ".local")
	// A linked package's root can have any basename.
	if label != "." && ignored {
		if entry.IsDir() {
			return fs.SkipDir
		}
		return nil
	}
	info, err := entry.Info()
	if err != nil {
		return err
	}
	fmt.Fprintf(h, "%q %v\n", label, info.Mode())
	switch {
	case info.IsDir():
		return nil // Directory sizes depend on the filesystem, not the contents.
	case info.Mode().IsRegular():
		fmt.Fprintf(h, "%d\n", info.Size())
		f, err := open(path)
		if err != nil {
			return err
		}
		_, err = io.Copy(h, f)
		closeErr := f.Close()
		if err != nil {
			return err
		}
		return closeErr
	case info.Mode()&os.ModeSymlink != 0:
		target, err := readlink(path)
		if err != nil {
			return err
		}
		fmt.Fprintf(h, "%q", target)
		return nil
	default:
		return fmt.Errorf("%s: not a package file", path)
	}
}
