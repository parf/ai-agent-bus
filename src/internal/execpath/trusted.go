// Package execpath finds host executables that may receive private data.
package execpath

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"syscall"
)

// FindTrusted looks in absolute PATH directories, then the known package
// directories. It returns the resolved executable path. A package directory
// may vouch for its owner's programs and directories. Other entries must
// belong to root or uid. For personal tools such as age, this lookup uses the
// macOS Homebrew rule when it checks the canonical directory chain.
func FindTrusted(name string, pathDirs, packaged []string, uid int) (string, error) {
	return findTrusted(name, pathDirs, packaged, uid, StatProgram, lstatProgramWithGroup)
}

func findTrusted(name string, pathDirs, packaged []string, uid int, stat ProgramStat, lstat programGroupStat) (string, error) {
	resolved, also, err := findTrustedFile(runtime.GOOS, name, pathDirs, packaged, uid, lstat)
	if err != nil {
		return "", err
	}
	if err := checkHomebrewProgramDirFor(runtime.GOOS, filepath.Dir(resolved), uid, also, stat, lstat); err != nil {
		return "", fmt.Errorf("will not run %s at %s: %w", name, resolved, err)
	}
	return resolved, nil
}

// FindTrustedFile checks the resolved executable's own mode and ownership.
// The caller checks the directory chain before running it.
func FindTrustedFile(name string, pathDirs, packaged []string, uid int) (string, error) {
	resolved, _, err := findTrustedFile("", name, pathDirs, packaged, uid, lstatProgramWithGroup)
	return resolved, err
}

// FindHomebrewFile is FindTrustedFile with the macOS Homebrew rule for the
// package owner check. The caller still checks the canonical program's chain.
func FindHomebrewFile(name string, pathDirs, packaged []string, uid int) (string, error) {
	resolved, _, err := findTrustedFile(runtime.GOOS, name, pathDirs, packaged, uid, lstatProgramWithGroup)
	return resolved, err
}

func findTrustedFile(goos, name string, pathDirs, packaged []string, uid int, lstat programGroupStat) (string, int, error) {
	var own []string
	for _, dir := range pathDirs {
		if filepath.IsAbs(dir) && !slices.Contains(packaged, filepath.Clean(dir)) {
			own = append(own, filepath.Clean(dir))
		}
	}
	for i, dir := range append(own, packaged...) {
		path := filepath.Join(dir, name)
		resolved, err := filepath.EvalSymlinks(path)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return "", -1, fmt.Errorf("cannot use %s at %s: %v", name, path, err)
		}
		info, err := os.Stat(resolved)
		if err != nil {
			return "", -1, fmt.Errorf("cannot use %s at %s: %v", name, path, err)
		}
		if info.IsDir() {
			continue
		}
		stat, ok := info.Sys().(*syscall.Stat_t)
		if !ok || !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 || info.Mode().Perm()&0022 != 0 {
			return "", -1, fmt.Errorf("will not run %s at %s: it must be an executable file "+
				"with no write permission for group or others.", name, resolved)
		}
		also := -1
		var packageErr error
		if i >= len(own) {
			also, packageErr = packageDirectoryOwner(goos, dir, uid, lstat)
		}
		if owner := int(stat.Uid); owner != 0 && owner != uid && owner != also {
			if packageErr != nil {
				return "", -1, fmt.Errorf("will not run %s at %s: unsafe package directory: %w", name, resolved, packageErr)
			}
			return "", -1, fmt.Errorf("will not run %s at %s: it belongs to user ID %d, not to root, to you "+
				"or to the owner of a package directory.", name, resolved, stat.Uid)
		}
		return resolved, also, nil
	}
	return "", -1, fs.ErrNotExist
}
