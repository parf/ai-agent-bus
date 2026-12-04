package execpath

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// ProgramStat reads a program or directory owner and mode.
type ProgramStat func(string) (owner int, mode fs.FileMode, err error)

// StatProgram reads owner and mode, following links.
func StatProgram(dir string) (int, fs.FileMode, error) {
	info, err := os.Stat(dir)
	if err != nil {
		return -1, 0, err
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return -1, 0, errors.New("owner unknown")
	}
	return int(st.Uid), info.Mode(), nil
}

// CheckProgramDir names the first directory, from / down to dir, that a login
// other than the person or root could change, and why.
func CheckProgramDir(dir string, uid int, stat ProgramStat) error {
	return CheckProgramDirFor(dir, uid, -1, stat)
}

// CheckProgramDirFor also accepts directories that also owns, when it is not -1.
func CheckProgramDirFor(dir string, uid, also int, stat ProgramStat) error {
	if !filepath.IsAbs(dir) {
		return fmt.Errorf("%s is not an absolute directory", dir)
	}
	var chain []string
	for d := filepath.Clean(dir); ; d = filepath.Dir(d) {
		chain = append([]string{d}, chain...)
		if d == "/" {
			break
		}
	}
	for _, d := range chain {
		owner, mode, err := stat(d)
		switch {
		case err != nil:
			return fmt.Errorf("%s cannot be checked: %v", d, err)
		case !mode.IsDir():
			return fmt.Errorf("%s is not a directory", d)
		case owner != 0 && owner != uid && (also < 0 || owner != also):
			return fmt.Errorf("%s is owned by uid %d, not by you or root", d, owner)
		case mode.Perm()&0o022 != 0:
			problem := fmt.Errorf("%s is writable by group or others (mode %#o)", d, mode.Perm())
			if mode.Perm()&0o022 == 0o020 {
				quoted := "'" + strings.ReplaceAll(d, "'", "'\\''") + "'"
				return fmt.Errorf("%w; run chmod g-w %s", problem, quoted)
			}
			return problem
		}
	}
	return nil
}
