package launcher

import (
	"os"
	"runtime"
	"syscall"
)

// On a Mac ~/projects also opens ~/Projects, and PWD keeps what was typed. Following
// links does not change that, but the system knows the name that the folder has. A
// session's name and Codex's list go by it, and so does the TypeScript launcher.
var (
	anySpelling = runtime.GOOS == "darwin"
	systemsOwn  = syscall.Getwd // unlike os.Getwd it does not ask PWD
)

// asSpelled is dir, whose links have been followed, as the system spells it. It must
// be the working directory; of another one, and elsewhere than on a Mac, it is dir.
func asSpelled(dir string) string {
	if !anySpelling {
		return dir
	}
	own, err := systemsOwn()
	if err != nil {
		return dir
	}
	is, err := os.Stat(dir)
	here, err2 := os.Stat(own)
	if err != nil || err2 != nil || !os.SameFile(is, here) {
		return dir
	}
	return own
}
