package stores

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
)

// The model picks a path; the fence decides whether it is allowed. There is no
// default directory: a path a model or an injected message chose must never
// reach the user's whole filesystem (docs/04-messaging.md#bigfiles).

const dirName = "AGENT_BUS_BIGFILE_DIR"

var errOutside = errors.New("the path leads outside the allowed directory")

// allowed is the real path of the configured directory.
func allowed(dir string) (string, error) {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return "", errors.New("bigfile is not configured: set the allowed directory (" + dirName + ")")
	}
	if !filepath.IsAbs(dir) {
		return "", errors.New(dirName + " must be an absolute path")
	}
	real, err := filepath.EvalSymlinks(dir)
	if err == nil {
		var st os.FileInfo
		if st, err = os.Stat(real); err == nil && !st.IsDir() {
			err = syscall.ENOTDIR
		}
	}
	if err != nil {
		return "", errors.New(dirName + " does not name an existing directory")
	}
	return real, nil
}

var separators = regexp.MustCompile(`[\\/]+`)

// lexical places a relative path in the allowed directory, never in a current one.
func lexical(dir, given string) (string, error) {
	if strings.TrimSpace(given) == "" || strings.Contains(given, "\x00") {
		return "", errors.New("the path is required")
	}
	if slices.Contains(separators.Split(given, -1), "..") {
		return "", errors.New("the path may not contain ..")
	}
	if filepath.IsAbs(given) {
		return given, nil
	}
	return filepath.Join(dir, given), nil
}

// within is path as seen from dir, or errOutside.
func within(dir, path string) (string, error) {
	rel, err := filepath.Rel(dir, path)
	if err != nil || !filepath.IsLocal(rel) {
		return "", errOutside
	}
	return rel, nil
}

// input opens a regular file inside the allowed directory. A link that stays
// inside is followed. The checks speak of a path, which may change under them;
// the open itself goes through a root that nothing leaves.
func input(dir, given string) (*os.File, error) {
	dir, err := allowed(dir)
	if err != nil {
		return nil, err
	}
	wanted, err := lexical(dir, given)
	if err != nil {
		return nil, err
	}
	real, err := filepath.EvalSymlinks(wanted)
	if err != nil {
		return nil, errors.New("the file does not exist inside the allowed directory")
	}
	rel, err := within(dir, real)
	if err != nil {
		return nil, err
	}
	notRegular := errors.New("the path is not a regular file")
	if st, err := os.Stat(real); err != nil || !st.Mode().IsRegular() {
		return nil, notRegular
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	f, err := root.OpenFile(rel, os.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, errors.New("the file cannot be opened inside the allowed directory")
	}
	if st, err := f.Stat(); err != nil || !st.Mode().IsRegular() {
		f.Close()
		return nil, notRegular
	}
	return f, nil
}

// output is where a download may be written: a name in a directory that is
// already there, inside the allowed one. What has that name now must be a plain
// file, never a link or a device. The caller closes the root, which is that
// directory.
func output(dir, given string) (*os.Root, string, error) {
	dir, err := allowed(dir)
	if err != nil {
		return nil, "", err
	}
	wanted, err := lexical(dir, given)
	if err != nil {
		return nil, "", err
	}
	name := filepath.Base(wanted)
	parent, err := filepath.EvalSymlinks(filepath.Dir(filepath.Clean(wanted)))
	if err != nil {
		return nil, "", errors.New("the directory does not exist inside the allowed directory")
	}
	rel, err := within(dir, parent)
	if err != nil {
		return nil, "", err
	}
	if name == "." || name == string(filepath.Separator) {
		return nil, "", errors.New("the path must name a file")
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, "", err
	}
	defer root.Close()
	place, err := root.OpenRoot(rel)
	if err != nil {
		return nil, "", errOutside
	}
	if st, err := place.Lstat(name); err == nil && !st.Mode().IsRegular() {
		place.Close()
		return nil, "", errors.New("the target is a link or not a regular file")
	}
	return place, name, nil
}
