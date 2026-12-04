//go:build linux || darwin

package askai

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/parf/ai-agent-bus/internal/execpath"
)

type ProgramStat = execpath.ProgramStat

func StatProgram(path string) (int, fs.FileMode, error) {
	return execpath.StatProgram(path)
}

func CheckProgramDir(dir string, uid int, stat ProgramStat) error {
	return execpath.CheckProgramDir(dir, uid, stat)
}

func CheckProgramDirFor(dir string, uid, also int, stat ProgramStat) error {
	return execpath.CheckProgramDirFor(dir, uid, also, stat)
}

// CheckProgram is one program a launch runs, resolved by the runner to its
// canonical file and checked: a regular file owned by root or the person,
// not writable by group or others, under a directory chain no other login can
// change, and executable by the person when it is run. The launch gets this
// canonical path and runs it as given, so no link or name is followed later.
func CheckProgram(path string, uid int, run bool, resolve func(string) (string, error), stat ProgramStat) (string, error) {
	return CheckProgramFor(path, uid, -1, run, resolve, stat)
}

// CheckProgramFor also accepts a program, and its directories, that also
// owns, when it is not -1: on macOS the admin login that owns Homebrew.
func CheckProgramFor(path string, uid, also int, run bool, resolve func(string) (string, error), stat ProgramStat) (string, error) {
	return checkProgram(path, uid, also, run, resolve, stat, CheckProgramDirFor, nil)
}

// CheckHomebrewProgram checks a personal tmux or Claude program. For tmux,
// allowPackageOwner also permits a file owned by the verified Homebrew owner.
func CheckHomebrewProgram(path string, uid int, allowPackageOwner bool, resolve func(string) (string, error), stat ProgramStat) (string, error) {
	var packageOwner func(string) (int, error)
	if allowPackageOwner {
		packageOwner = execpath.HomebrewOwner
	}
	return checkProgram(path, uid, -1, true, resolve, stat, execpath.CheckHomebrewProgramDirFor, packageOwner)
}

func checkProgram(path string, uid, also int, run bool, resolve func(string) (string, error), stat ProgramStat,
	checkDir func(string, int, int, ProgramStat) error, packageOwner func(string) (int, error)) (string, error) {
	if !filepath.IsAbs(path) {
		return "", fmt.Errorf("%s is not an absolute path", path)
	}
	canonical, err := resolve(path)
	if err != nil {
		return "", fmt.Errorf("%s cannot be resolved: %v", path, err)
	}
	if packageOwner != nil {
		also, err = packageOwner(canonical)
		if err != nil {
			// A personal tmux can pass on its own when Homebrew cannot
			// vouch for it. Keep both ownership and directory checks strict.
			also = -1
			checkDir = CheckProgramDirFor
		}
	}
	owner, mode, err := stat(canonical)
	perm := mode.Perm()
	switch {
	case err != nil:
		err = fmt.Errorf("%s cannot be checked: %v", canonical, err)
	case !mode.IsRegular():
		err = fmt.Errorf("%s is not a regular file", canonical)
	case owner != 0 && owner != uid && (also < 0 || owner != also):
		err = fmt.Errorf("%s is owned by uid %d, not by you or root", canonical, owner)
	case perm&0o022 != 0:
		err = fmt.Errorf("%s is writable by group or others (mode %#o)", canonical, perm)
	case run && (owner == uid && perm&0o100 == 0 || owner != uid && perm&0o011 == 0):
		err = fmt.Errorf("%s is not executable by you", canonical)
	default:
		err = checkDir(filepath.Dir(canonical), uid, also, stat)
	}
	if err != nil {
		return "", err
	}
	return canonical, nil
}

// FirstProgram is the first candidate that exists, for the runner to resolve:
// a name the runner looks up itself, never one the launch looks up later.
func FirstProgram(candidates []string, lookPath func(string) (string, error)) string {
	for _, candidate := range candidates {
		if found, err := lookPath(candidate); err == nil && filepath.IsAbs(found) {
			return found
		}
	}
	return ""
}

// LinuxTmuxPath is the system tmux used by the Linux runner and attach CLI.
const LinuxTmuxPath = "/usr/bin/tmux"

const ProgramHeadSize = 256

// ReadProgramHead reads the start of a runtime file, where a script names its interpreter.
func ReadProgramHead(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	head := make([]byte, ProgramHeadSize)
	n, err := f.Read(head)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	return head[:n], nil
}

// ScriptInterpreter is the interpreter a runtime script names on its first
// line, as "#!/absolute/path" or "#!/usr/bin/env NAME": the runner finds NAME
// on its own PATH, then resolves and checks it as it does the runtime, so the
// launch runs it by canonical path under its fixed PATH. A native program has
// none; any other first line is refused.
func ScriptInterpreter(script string, uid int, head func(string) ([]byte, error), lookPath func(string) (string, error),
	resolve func(string) (string, error), stat ProgramStat) (string, error) {
	return scriptInterpreter(script, head, lookPath, func(path string) (string, error) {
		return CheckProgram(path, uid, true, resolve, stat)
	})
}

// ClaudeInterpreter applies the same Homebrew directory rule as Claude.
func ClaudeInterpreter(script string, uid int, head func(string) ([]byte, error), lookPath func(string) (string, error),
	resolve func(string) (string, error), stat ProgramStat) (string, error) {
	return scriptInterpreter(script, head, lookPath, func(path string) (string, error) {
		return CheckHomebrewProgram(path, uid, false, resolve, stat)
	})
}

func scriptInterpreter(script string, head func(string) ([]byte, error), lookPath func(string) (string, error),
	check func(string) (string, error)) (string, error) {
	start, err := head(script)
	if err != nil {
		return "", fmt.Errorf("%s cannot be read: %v", script, err)
	}
	if !bytes.HasPrefix(start, []byte("#!")) {
		return "", nil
	}
	line, _, found := bytes.Cut(start[2:], []byte("\n"))
	fields := strings.Fields(string(line))
	var named string
	switch {
	case !found && len(start) == ProgramHeadSize:
		err = fmt.Errorf("%s has a first line too long to name an interpreter", script)
	case len(fields) == 1 && filepath.IsAbs(fields[0]) && fields[0] != "/usr/bin/env":
		named = fields[0]
	case len(fields) == 2 && fields[0] == "/usr/bin/env" && fields[1] != "" && !strings.ContainsAny(fields[1], "-=/"):
		if named, err = lookPath(fields[1]); err == nil && !filepath.IsAbs(named) {
			err = fmt.Errorf("%s is not on an absolute PATH directory", fields[1])
		}
	default:
		err = fmt.Errorf("%s starts with %q: Ask AI runs a script only under #!/absolute/path or #!/usr/bin/env NAME", script, "#!"+string(line))
	}
	if err != nil {
		return "", err
	}
	return check(named)
}
