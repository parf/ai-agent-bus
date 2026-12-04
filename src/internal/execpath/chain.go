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
	return programOwnerMode(path, statProgramWithGroup)
}

type programGroupStat func(string) (owner, gid int, mode fs.FileMode, err error)

func programOwnerMode(path string, stat programGroupStat) (int, fs.FileMode, error) {
	owner, _, mode, err := stat(path)
	return owner, mode, err
}

func statProgramWithGroup(path string) (int, int, fs.FileMode, error) {
	return programMetadata(path, os.Stat)
}

func lstatProgramWithGroup(path string) (int, int, fs.FileMode, error) {
	return programMetadata(path, os.Lstat)
}

func programMetadata(path string, stat func(string) (fs.FileInfo, error)) (int, int, fs.FileMode, error) {
	info, err := stat(path)
	if err != nil {
		return -1, -1, 0, err
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return -1, -1, 0, errors.New("owner unknown")
	}
	return int(st.Uid), int(st.Gid), info.Mode(), nil
}

func withinPrefix(path, prefix string) bool {
	return path == prefix || strings.HasPrefix(path, prefix+"/")
}

func homebrewPrefix(goos, path string) string {
	if goos != "darwin" {
		return ""
	}
	for _, prefix := range []string{"/opt/homebrew", "/usr/local"} {
		if withinPrefix(path, prefix) {
			return prefix
		}
	}
	return ""
}

// HomebrewOwner returns the verified owner of bin in the canonical path's
// macOS Homebrew prefix, or -1 when the path is outside those prefixes.
func HomebrewOwner(canonical string) (int, error) {
	return homebrewOwner(runtime.GOOS, canonical, lstatProgramWithGroup)
}

func homebrewOwner(goos, canonical string, lstat programGroupStat) (int, error) {
	prefix := homebrewPrefix(goos, canonical)
	if prefix == "" {
		return -1, nil
	}
	return packageDirectoryOwner(goos, prefix+"/bin", -1, lstat)
}

const macAdminGID = 80

// A package directory can vouch for its owner only after its own chain
// passes the check. For Homebrew, all ancestors above the prefix must
// belong to root. The prefix and bin must be real directories.
func packageDirectoryOwner(goos, dir string, uid int, lstat programGroupStat) (int, error) {
	owner, _, mode, err := lstat(dir)
	switch {
	case err != nil:
		return -1, fmt.Errorf("%s cannot be checked: %w", dir, err)
	case !mode.IsDir():
		return -1, fmt.Errorf("%s is not a directory", dir)
	}
	prefix := homebrewPrefix(goos, dir)
	homebrewBin := prefix != "" && dir == prefix+"/bin"
	stat := func(path string) (int, fs.FileMode, error) {
		actualOwner, _, actualMode, err := lstat(path)
		if err == nil && path == dir && (actualOwner != owner || actualMode != mode) {
			err = errors.New("package directory changed during the check")
		}
		return actualOwner, actualMode, err
	}
	trustedOwner := func(path string, id int) bool {
		if homebrewBin && !withinPrefix(path, prefix) {
			return id == 0
		}
		return id == 0 || id == uid || id == owner
	}
	var allowGroupWrite directoryWriteCheck
	if homebrewBin {
		allowGroupWrite = homebrewDirectoryWrite(prefix, owner, lstat)
	}
	if err := checkDirectoryChain(dir, stat, trustedOwner, allowGroupWrite); err != nil {
		return -1, err
	}
	return owner, nil
}

type directoryWriteCheck func(path string, owner int, mode fs.FileMode) bool

func homebrewDirectoryWrite(prefix string, brewOwner int, lstat programGroupStat) directoryWriteCheck {
	return func(path string, owner int, mode fs.FileMode) bool {
		if brewOwner < 0 || owner != brewOwner || !withinPrefix(path, prefix) || mode.Perm()&0o022 != 0o020 {
			return false
		}
		actualOwner, gid, actualMode, err := lstat(path)
		return err == nil && actualOwner == owner && actualMode == mode && gid == macAdminGID
	}
}

// CheckProgramDir names the first directory, from / down to dir, that a login
// other than the person or root could change, and why.
func CheckProgramDir(dir string, uid int, stat ProgramStat) error {
	return CheckProgramDirFor(dir, uid, -1, stat)
}

// CheckProgramDirFor also accepts directories that also owns, when it is not -1.
func CheckProgramDirFor(dir string, uid, also int, stat ProgramStat) error {
	return checkProgramDirFor(dir, uid, also, stat, nil)
}

// ProgramDirectoryPolicy supplies the platform and optional no-follow
// metadata lookup for callers that must choose a directory trust rule.
type ProgramDirectoryPolicy struct {
	GOOS  string
	Lstat func(string) (owner, gid int, mode fs.FileMode, err error)
}

func (p ProgramDirectoryPolicy) CheckStrict(dir string, uid, also int, stat ProgramStat) error {
	return CheckProgramDirFor(dir, uid, also, stat)
}

func (p ProgramDirectoryPolicy) CheckHomebrew(dir string, uid, also int, stat ProgramStat) error {
	lstat := p.Lstat
	if lstat == nil {
		lstat = lstatProgramWithGroup
	}
	return checkHomebrewProgramDirFor(p.GOOS, dir, uid, also, stat, lstat)
}

// CheckHomebrewProgramDirFor opts a personal program into the macOS
// Homebrew admin-group directory rule. Shared programs use CheckProgramDirFor.
func CheckHomebrewProgramDirFor(dir string, uid, also int, stat ProgramStat) error {
	return (ProgramDirectoryPolicy{GOOS: runtime.GOOS}).CheckHomebrew(dir, uid, also, stat)
}

func checkHomebrewProgramDirFor(goos, dir string, uid, also int, stat ProgramStat, lstat programGroupStat) error {
	var allowGroupWrite directoryWriteCheck
	if prefix := homebrewPrefix(goos, dir); prefix != "" {
		// The check can still pass on the ordinary owner and mode rules if
		// there is no verified Homebrew package directory for this path.
		if owner, err := homebrewOwner(goos, dir, lstat); err == nil {
			allowGroupWrite = homebrewDirectoryWrite(prefix, owner, lstat)
		}
	}
	return checkProgramDirFor(dir, uid, also, stat, allowGroupWrite)
}

func checkProgramDirFor(dir string, uid, also int, stat ProgramStat, allowGroupWrite directoryWriteCheck) error {
	return checkDirectoryChain(dir, stat, func(_ string, owner int) bool {
		return owner == 0 || owner == uid || also >= 0 && owner == also
	}, allowGroupWrite)
}

func checkDirectoryChain(dir string, stat ProgramStat, trustedOwner func(string, int) bool, allowGroupWrite directoryWriteCheck) error {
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
		case !trustedOwner(d, owner):
			return fmt.Errorf("%s is owned by uid %d, not by you or root", d, owner)
		case mode.Perm()&0o022 != 0 && (allowGroupWrite == nil || !allowGroupWrite(d, owner, mode)):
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
