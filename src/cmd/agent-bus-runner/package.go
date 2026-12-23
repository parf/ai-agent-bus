package main

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"github.com/parf/ai-agent-bus/internal/agentmeta"
)

// packageDigest describes the installed tree, not its timestamps. WalkDir is
// ordered and never follows links outside the package; a link's target is part
// of the digest. Permission changes matter just as code changes do.
func packageDigest(dir string) (string, error) {
	sums, err := packageSums(dir, nil)
	if err != nil {
		return "", err
	}
	return sums.digest(), nil
}

// packageSums is that tree path by path, without the ignored paths and what is below them.
func packageSums(dir string, ignored []string) (pathSums, error) {
	var sums pathSums
	err := filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		label := filepath.ToSlash(rel)
		if slices.Contains(ignored, label) {
			if entry.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		return sums.add(path, label, entry, agentmeta.OpenFile, os.Readlink)
	})
	return sums, err
}

// pathSum is one compared path and the hash of what it is: mode, size and content, or link target.
type pathSum struct{ path, sum string }

type pathSums []pathSum

func (s *pathSums) add(path, label string, entry fs.DirEntry, open func(string) (*os.File, error), readlink func(string) (string, error)) error {
	if skip, err := skipPackageEntry(label, entry); skip {
		return err
	}
	h := sha256.New()
	if err := hashPackageEntry(h, path, label, entry, open, readlink); err != nil {
		return err
	}
	*s = append(*s, pathSum{label, fmt.Sprintf("%x", h.Sum(nil))})
	return nil
}

func (s pathSums) digest() string {
	h := sha256.New()
	for _, p := range s {
		fmt.Fprintf(h, "%q %s\n", p.path, p.sum)
	}
	return fmt.Sprintf("%x", h.Sum(nil))
}

// compared is what a kept agent is compared by at reload: its package, then the
// checkout files it shares, then the shipped files the host overrides.
type compared [3]pathSums

// firstChanged is the first path, by name, added, removed or changed between two loads.
func (c compared) firstChanged(next compared) string {
	for i := range c {
		before := map[string]string{}
		for _, p := range c[i] {
			before[p.path] = p.sum
		}
		var changed []string
		for _, p := range next[i] {
			if sum, ok := before[p.path]; !ok || sum != p.sum {
				changed = append(changed, p.path)
			}
			delete(before, p.path)
		}
		for path := range before {
			changed = append(changed, path)
		}
		if len(changed) > 0 {
			return slices.Min(changed)
		}
	}
	return ""
}

// checkoutSupportSums uses paths relative to src as labels. Opening src as
// a root keeps reads inside the checkout, even if a support path is a link.
func checkoutSupportSums(agents string) (pathSums, error) {
	src, err := os.OpenRoot(filepath.Dir(agents))
	if err != nil {
		return nil, err
	}
	defer src.Close()

	var sums pathSums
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
		return sums.add(path, path, entry, open, src.Readlink)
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
			return nil, fmt.Errorf("checkout support %s: %w", name, err)
		}
		if info.IsDir() {
			err = fs.WalkDir(src.FS(), name, appendEntry)
		} else {
			// WalkDir follows the root if it is a link; record just its target.
			err = appendEntry(name, fs.FileInfoToDirEntry(info), nil)
		}
		if err != nil {
			return nil, fmt.Errorf("checkout support %s: %w", name, err)
		}
	}
	return sums, nil
}

// skipPackageEntry is whether every comparison leaves an entry out; SkipDir also leaves out what is below.
func skipPackageEntry(label string, entry fs.DirEntry) (bool, error) {
	name := entry.Name()
	ignored := name == ".git" || (entry.IsDir() && name == "__pycache__") ||
		strings.HasSuffix(name, ".pyc") || strings.Contains(name, ".local")
	// A linked package's root can have any basename.
	if label == "." || !ignored {
		return false, nil
	}
	if entry.IsDir() {
		return true, fs.SkipDir
	}
	return true, nil
}

func hashPackageEntry(h io.Writer, path, label string, entry fs.DirEntry, open func(string) (*os.File, error), readlink func(string) (string, error)) error {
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
