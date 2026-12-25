package launcher

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"

	"github.com/parf/ai-agent-bus/internal/private"
)

// A session's bus tools run under Claude, not under the launcher. Each such
// process, a face, marks itself in the launcher's run directory: "face-<pid>"
// says when it started, and "fork-face-<pid>" of a fork also which session file
// it reads. These rules are the light client's (internal/lightclient/connector,
// session.go), copied until both can use one package.

var (
	faceMark = regexp.MustCompile(`^face-([1-9][0-9]*)$`)
	forkFile = regexp.MustCompile(`^fork-[0-9A-Fa-f]{8}(-[0-9A-Fa-f]{4}){3}-[0-9A-Fa-f]{12}\.json$`)
)

// letGo asks every face of the session in dir that reads name to stop reading
// it. Only one whose mark is certainly its own is signalled, and all is looked at
// again right before. Never another session's: by now the new one may read name.
func letGo(dir, name string, signal func(pid int, s syscall.Signal) error) {
	files, _ := os.ReadDir(dir)
	for _, f := range files {
		mark := faceMark.FindStringSubmatch(f.Name())
		if mark == nil {
			continue
		}
		pid, err := strconv.ParseInt(mark[1], 10, 32)
		if err != nil || pid == 1 || int(pid) == os.Getpid() {
			continue
		}
		if who := look(dir, int(pid), name); who != "" && look(dir, int(pid), name) == who {
			_ = signal(int(pid), syscall.SIGUSR2) // it may be gone
		}
	}
}

// look is reads, but for a test.
var look = reads

// reads is what tells the face pid of dir apart if it lives and reads name, and
// "" if it does not or nobody can say.
func reads(dir string, pid int, name string) string {
	if info, err := os.Lstat(dir); err != nil || !info.IsDir() || !private.Is(info) {
		return ""
	}
	number := strconv.Itoa(pid)
	started, err := private.Read(filepath.Join(dir, "face-"+number), 128)
	if err != nil || started == "" {
		return ""
	}
	file := "bus-env.json"
	// Only a missing mark makes a face its launcher's own session.
	fork, err := private.Read(filepath.Join(dir, "fork-face-"+number), 128)
	if err == nil {
		when, base, ok := strings.Cut(fork, "\n")
		if !ok || when != started || !forkFile.MatchString(base) {
			return ""
		}
		file = base
	} else if !errors.Is(err, fs.ErrNotExist) {
		return ""
	}
	text, err := private.Read(filepath.Join(dir, file), 1<<20)
	var env struct {
		Name string `json:"AGENT_BUS_NAME"`
	}
	if err != nil || json.Unmarshal([]byte(text), &env) != nil || env.Name != name || running(pid) != started {
		return ""
	}
	return started + "\n" + file
}

// running is a process's start time, "" once it has died, also before its parent
// has noticed.
func running(pid int) string {
	text, _ := os.ReadFile(filepath.Join(proc, strconv.Itoa(pid), "stat"))
	stat := string(text)
	if fields := strings.Fields(stat[strings.LastIndexByte(stat, ')')+1:]); len(fields) > 0 && fields[0] == "Z" {
		return ""
	}
	return startTime(pid)
}
