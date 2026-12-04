package execpath

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
)

// ProgramStat reads a program or directory owner and mode.
type ProgramStat func(string) (owner int, mode fs.FileMode, err error)

// StatProgram reads owner and mode, following links.
func StatProgram(path string) (int, fs.FileMode, error) {
	owner, _, mode, err := statProgramWithGroup(path)
	return owner, mode, err
}

type programGroupStat func(string) (owner, gid int, mode fs.FileMode, err error)

func statProgramWithGroup(path string) (int, int, fs.FileMode, error) {
	info, err := os.Stat(path)
	if err != nil {
		return -1, -1, 0, err
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return -1, -1, 0, errors.New("owner unknown")
	}
	return int(st.Uid), int(st.Gid), info.Mode(), nil
}

// HomebrewOwner returns the owner of bin in the path's macOS Homebrew
// prefix, or -1 when there is no such directory.
func HomebrewOwner(goos, path string, stat ProgramStat) int {
	if goos != "darwin" {
		return -1
	}
	for _, prefix := range []string{"/opt/homebrew", "/usr/local"} {
		if path == prefix || strings.HasPrefix(path, prefix+"/") {
			if owner, mode, err := stat(prefix + "/bin"); err == nil && mode.IsDir() {
				return owner
			}
		}
	}
	return -1
}

func homebrewAdminDirectory(goos, path string, owner int, mode fs.FileMode, stat ProgramStat, groupStat programGroupStat) bool {
	if mode.Perm()&0o022 != 0o020 {
		return false
	}
	brewOwner := HomebrewOwner(goos, path, stat)
	if brewOwner < 0 || owner != brewOwner {
		return false
	}
	// Use the gid only when it describes the directory whose owner and mode
	// the walk checked. On macOS the system admin group has gid 80.
	actualOwner, gid, actualMode, err := groupStat(path)
	return err == nil && actualOwner == owner && actualMode == mode && gid == 80
}

// CheckProgramDir names the first directory, from / down to dir, that a login
// other than the person or root could change, and why.
func CheckProgramDir(dir string, uid int, stat ProgramStat) error {
	return CheckProgramDirFor(dir, uid, -1, stat)
}

// CheckProgramDirFor also accepts directories that also owns, when it is not -1.
func CheckProgramDirFor(dir string, uid, also int, stat ProgramStat) error {
	return checkProgramDirFor(runtime.GOOS, dir, uid, also, stat, statProgramWithGroup)
}

func checkProgramDirFor(goos, dir string, uid, also int, stat ProgramStat, groupStat programGroupStat) error {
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
		case mode.Perm()&0o022 != 0 && !homebrewAdminDirectory(goos, d, owner, mode, stat, groupStat):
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
