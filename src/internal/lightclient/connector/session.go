// Package connector joins one runtime's MCP stdio to the local backend.
package connector

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/parf/ai-agent-bus/internal/lightclient/link"
)

var errSession = errors.New("cannot read the private launcher session file; restart this session")

// sessionFileWait is as long as today's bus tools wait (src/mcp/server.ts).
const sessionFileWait = 8 * time.Second

// awaitFile returns once file is there, or when nothing is to be hoped for any
// more: reading it then says so.
func awaitFile(ctx context.Context, file string, most time.Duration) {
	ctx, cancel := context.WithTimeout(ctx, most)
	defer cancel()
	for {
		if _, err := os.Lstat(file); !errors.Is(err, fs.ErrNotExist) {
			return
		}
		select {
		case <-time.After(25 * time.Millisecond):
		case <-ctx.Done():
			return
		}
	}
}

// Reopen the launcher's atomic snapshot on every attach, including after a
// rename. Neither the ambient bus identity nor a previous token is a fallback.
func readSession(file, runtimeID string) (link.Attach, error) {
	f, err := os.OpenFile(file, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return link.Attach{}, errSession
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !private(st) || !st.Mode().IsRegular() || st.Size() > link.MaxPiece {
		return link.Attach{}, errSession
	}
	data, err := io.ReadAll(io.LimitReader(f, link.MaxPiece+1))
	var env map[string]string
	if err != nil || len(data) > link.MaxPiece || json.Unmarshal(data, &env) != nil ||
		env["AGENT_BUS_NAME"] == "" || env["AGENT_BUS_TOKEN"] == "" {
		return link.Attach{}, errSession
	}
	a := link.Attach{
		Level: link.Level, Name: env["AGENT_BUS_NAME"], Token: link.NewSecret(env["AGENT_BUS_TOKEN"]),
		Addr: env["AGENT_BUS_ADDR"], Fingerprint: env["AGENT_BUS_TLS_FINGERPRINT"], Route: link.NewSecret(env["AGENT_BUS_ROUTE"]),
		Dir: env["AGENT_BUS_CWD"], BigfileDir: env["AGENT_BUS_BIGFILE_DIR"],
		Runtime: env["AGENT_BUS_RUNTIME"], SessionID: env["AGENT_BUS_SESSION_ID"], RuntimeID: runtimeID,
		Description: env["AGENT_BUS_DESCR"], TabLabel: env["AGENT_BUS_TAB_LABEL"],
		ControlAddr: env["AGENT_BUS_CONTROL_ADDR"], Control: link.NewSecret(env["AGENT_BUS_CONTROL_TOKEN"]),
		ResetProof: link.NewSecret(env["AGENT_BUS_RESET_PROOF"]),
		TakeOver:   env["AGENT_BUS_TAKEOVER"] == "1", SwitchesAccount: env["AGENT_BUS_RESET_ACCOUNT"] == "1",
	}
	if env["AGENT_BUS_LOST"] == "1" {
		return a, errLost
	}
	return a, nil
}

// errLost comes with the session it is about: its launcher has passed the name
// on to another one (--take-over). A connector that starts after that, as an
// MCP reconnect does, never attaches under the name.
var errLost = errors.New("another session took this name over")

func private(st os.FileInfo) bool {
	stat, ok := st.Sys().(*syscall.Stat_t)
	return ok && int(stat.Uid) == os.Geteuid() && st.Mode().Perm()&0077 == 0
}

var uuid = regexp.MustCompile(`^[0-9A-Fa-f]{8}-[0-9A-Fa-f]{4}-[0-9A-Fa-f]{4}-[0-9A-Fa-f]{4}-[0-9A-Fa-f]{12}$`)

// An unconfirmed delivery follows this connector across reconnects. A
// new process or a fork starts with neither the old ID nor the old state.
func (s *session) newAttachment() {
	s.attachment = rand.Text()
	s.block = link.Block{}
}

func (s *session) fork() bool {
	if s.forked || !uuid.MatchString(s.runtimeID) {
		return false
	}
	s.forked = true
	s.file = filepath.Join(filepath.Dir(s.file), "fork-"+s.runtimeID+".json")
	s.newAttachment()
	return true
}

// Field 22, counted from the final ')' because the process name can contain
// spaces and parentheses. The launcher's mark is empty on systems without proc.
func startTime() string { return processStart(os.Getpid()) }

func processStart(pid int) string {
	data, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err == nil {
		stat := string(data)
		fields := strings.Fields(stat[strings.LastIndexByte(stat, ')')+1:])
		if len(fields) > 19 && fields[0] != "Z" {
			return fields[19]
		}
	}
	return ""
}

// Publish complete marks, replacing any old file without following it.
func publish(path, text string) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".face-")
	if err != nil {
		return errSession
	}
	defer os.Remove(f.Name())
	_, err = f.WriteString(text)
	if f.Close() != nil || err != nil || os.Rename(f.Name(), path) != nil {
		return errSession
	}
	return nil
}

func forkFile(name string) bool {
	return strings.HasPrefix(name, "fork-") && strings.HasSuffix(name, ".json") &&
		uuid.MatchString(strings.TrimSuffix(strings.TrimPrefix(name, "fork-"), ".json"))
}

func forkMark(file string) string {
	return filepath.Join(filepath.Dir(file), "fork-face-"+strconv.Itoa(os.Getpid()))
}

func publishFork(file string) error {
	name := filepath.Base(file)
	if !forkFile(name) {
		return errSession
	}
	return publish(forkMark(file), startTime()+"\n"+name+"\n")
}

func mark(file string) (string, error) {
	dir := filepath.Dir(file)
	info, err := os.Lstat(dir)
	if file == "" || err != nil || !info.IsDir() || !private(info) {
		return "", errSession
	}
	path := filepath.Join(dir, "face-"+strconv.Itoa(os.Getpid()))
	if forkFile(filepath.Base(file)) {
		if err := publishFork(file); err != nil {
			return "", err
		}
	} else if err := os.Remove(forkMark(file)); err != nil && !os.IsNotExist(err) {
		return "", errSession
	}
	if err := publish(path, startTime()); err != nil {
		_ = os.Remove(forkMark(file))
		return "", err
	}
	return path, nil
}

func readMark(path string) (string, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return "", err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || !private(st) || st.Size() > 128 {
		return "", errSession
	}
	data, err := io.ReadAll(io.LimitReader(f, 129))
	if err != nil || len(data) > 128 {
		return "", errSession
	}
	return strings.TrimSuffix(string(data), "\n"), nil
}

// Only an absent fork mark means the launcher's own session. A stale or
// unreadable one cannot tell us whose name this process is holding.
func holderIdentity(dir, suffix, name string) string {
	stat, err := os.Lstat(dir)
	if err != nil || !stat.IsDir() || !private(stat) {
		return ""
	}
	start, err := readMark(filepath.Join(dir, "face-"+suffix))
	if err != nil || start == "" {
		return ""
	}
	file := "bus-env.json"
	fork, err := readMark(filepath.Join(dir, "fork-face-"+suffix))
	if err == nil {
		when, base, ok := strings.Cut(fork, "\n")
		if !ok || when != start || !forkFile(base) {
			return ""
		}
		file = base
	} else if !os.IsNotExist(err) {
		return ""
	}
	holder, err := readSession(filepath.Join(dir, file), "")
	if err != nil && !errors.Is(err, errLost) || holder.Name != name {
		return ""
	}
	pid, _ := strconv.Atoi(suffix)
	if processStart(pid) != start {
		return ""
	}
	return start + "\n" + file
}

// second says whether another connector of this very session is running, a fork's
// aside.
func (s *session) second(name string) bool {
	dir := filepath.Dir(s.file)
	marks, _ := os.ReadDir(dir)
	for _, m := range marks {
		pid, ok := strings.CutPrefix(m.Name(), "face-")
		if ok && pid != strconv.Itoa(os.Getpid()) && strings.HasSuffix(holderIdentity(dir, pid, name), "\n"+filepath.Base(s.file)) {
			return true
		}
	}
	return false
}

// Recheck both marks and the selected name immediately before signalling.
// A missing /proc or different session ids (also after /clear) gives no
// certain match.
func evictHolders(file string, a link.Attach, signal func(int, syscall.Signal) error) {
	if a.RuntimeID != a.SessionID {
		return
	}
	root := filepath.Dir(filepath.Dir(file))
	dirs, _ := os.ReadDir(root)
	sent := map[int]bool{}
	for _, dir := range dirs {
		if !dir.IsDir() {
			continue
		}
		path := filepath.Join(root, dir.Name())
		marks, _ := os.ReadDir(path)
		for _, m := range marks {
			suffix, ok := strings.CutPrefix(m.Name(), "face-")
			if !ok || !m.Type().IsRegular() {
				continue
			}
			n, err := strconv.ParseInt(suffix, 10, 32)
			pid := int(n)
			if err != nil || pid <= 1 || strconv.Itoa(pid) != suffix || pid == os.Getpid() || sent[pid] {
				continue
			}
			selected := holderIdentity(path, suffix, a.Name)
			if selected != "" && holderIdentity(path, suffix, a.Name) == selected {
				sent[pid] = true
				_ = signal(pid, syscall.SIGUSR2)
			}
		}
	}
}
