// Package execpath finds host executables that may receive private data.
package execpath

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"syscall"
)

// FindTrusted looks in absolute PATH directories, then the known package
// directories. It returns the resolved executable path. A package directory
// may vouch for its owner's programs. Other entries must belong to root or uid.
func FindTrusted(name string, pathDirs, packaged []string, uid int) (string, error) {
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
			return "", fmt.Errorf("cannot use %s at %s: %v", name, path, err)
		}
		info, err := os.Stat(resolved)
		if err != nil {
			return "", fmt.Errorf("cannot use %s at %s: %v", name, path, err)
		}
		if info.IsDir() {
			continue
		}
		stat, ok := info.Sys().(*syscall.Stat_t)
		if !ok || !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 || info.Mode().Perm()&0022 != 0 {
			return "", fmt.Errorf("will not run %s at %s: it must be an executable file "+
				"with no write permission for group or others.", name, resolved)
		}
		trusted := stat.Uid == 0 || int(stat.Uid) == uid
		if !trusted && i >= len(own) {
			if parent, err := os.Stat(dir); err == nil {
				owner, ok := parent.Sys().(*syscall.Stat_t)
				trusted = ok && owner.Uid == stat.Uid
			}
		}
		if !trusted {
			return "", fmt.Errorf("will not run %s at %s: it belongs to user ID %d, not to root, to you "+
				"or to the owner of a package directory.", name, resolved, stat.Uid)
		}
		return resolved, nil
	}
	return "", fs.ErrNotExist
}
