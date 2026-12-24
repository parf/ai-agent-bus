package launcher

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// A launcher's run directory has two files that a take-over needs: "launcher"
// says which process it is, and bus-env.json how to reach it. A launcher in
// either language reads and answers them the same way
// (docs/06-launchers.md#one-live-session-per-name).

const takeOverWait = 5 * time.Second

func nameLock(name string) string  { return "bus:" + name }
func offerLock(name string) string { return "take-over:" + name }

// taker is what a take-over needs of Locks.
type taker interface {
	Lock(key string) (bool, error)
	Holder(key string) (int, error)
	Settle(key, offer string) (bool, error)
}

func mark(pid int) string { return fmt.Sprintf("%d %s\n", pid, startTime(pid)) }

// MarkRun says in a run directory that it is this launcher's.
func MarkRun(dir string) error {
	return writeState(filepath.Join(dir, "launcher"), []byte(mark(os.Getpid())))
}

// takeOver takes the lock on name, and says whether a running launcher passed it
// on. The lock says who has the name, not the answer: a yes can come too late or
// be lost. An error beside true is only something that could not be cleared away.
func takeOver(ctx context.Context, locks taker, runs, name string, warn func(string)) (bool, error) {
	key, offer := nameLock(name), offerLock(name)
	free := func() (bool, error) {
		ok, err := locks.Lock(key)
		if ok {
			if err := loseOrphans(runs, name); err != nil {
				warn(fmt.Sprintf("could not tell the old session that it lost %s: %v. agent-bus in its window's shell still acts as %[1]s; close that window.", name, err))
			}
		}
		return ok, err
	}
	if ok, err := free(); ok || err != nil {
		return false, err // nobody's, or its launcher crashed
	}
	if ok, err := locks.Lock(offer); err != nil {
		return false, err
	} else if !ok {
		return false, fmt.Errorf("another session is taking %s over right now; try again", name)
	}
	why := name + " is changing hands right now; try again"
	pid, err := locks.Holder(key)
	if err == nil && pid != 0 {
		why = ask(ctx, runs, pid, name)
	}
	passed, settled := locks.Settle(key, offer)
	if !passed && settled != nil {
		passed, settled = locks.Settle(key, offer)
	}
	if passed {
		return true, settled
	}
	if err := errors.Join(err, settled, ctx.Err()); err != nil {
		return false, err
	}
	if ok, err := free(); ok || err != nil {
		return false, err // the holder ended meanwhile
	}
	return false, fmt.Errorf("%s; %s was not taken over", why, name)
}

// loseOrphans tells the session of a crashed launcher, which can still run, that
// name is no longer its own: its files say so to every face of it that starts
// later, and to agent-bus in its shell. A living launcher's files are its own.
func loseOrphans(runs, name string) error {
	dirs, err := os.ReadDir(runs)
	if err != nil {
		return unlessGone(err)
	}
	for _, d := range dirs {
		if !d.IsDir() {
			continue
		}
		err = errors.Join(err, loseOrphan(filepath.Join(runs, d.Name()), name))
	}
	return err
}

var sessionFile = regexp.MustCompile(`^(bus-env|fork-.*)\.json$`)

func loseOrphan(dir, name string) error {
	text, err := os.ReadFile(filepath.Join(dir, "launcher"))
	if err != nil {
		return unlessGone(err) // no launcher's, or being removed
	}
	number, started, _ := strings.Cut(strings.TrimSpace(string(text)), " ")
	if pid, _ := strconv.Atoi(number); startTime(pid) == started {
		return nil
	}
	files, err := os.ReadDir(dir)
	err = unlessGone(err)
	for _, f := range files {
		if !sessionFile.MatchString(f.Name()) {
			continue
		}
		file := filepath.Join(dir, f.Name())
		text, readErr := os.ReadFile(file)
		if readErr != nil {
			err = errors.Join(err, unlessGone(readErr))
			continue
		}
		env := map[string]any{}
		if json.Unmarshal(text, &env) != nil {
			// Not the reader's words: they may quote the file, which has a token.
			err = errors.Join(err, fmt.Errorf("%s cannot be read", file))
			continue
		}
		if env["AGENT_BUS_NAME"] != name {
			continue
		}
		env["AGENT_BUS_LOST"] = "1"
		err = errors.Join(err, unlessGone(writeSession(file, env)))
	}
	return err
}

func writeSession[T any](file string, env map[string]T) error {
	text, err := json.Marshal(env)
	if err != nil {
		return err
	}
	return writeState(file, text)
}

func unlessGone(err error) error {
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

// ask asks the launcher that holds name to let go, and gives its answer or what
// kept it from answering, in words for the person.
func ask(ctx context.Context, runs string, pid int, name string) string {
	holder := fmt.Sprintf("the session that holds it (launcher pid %d)", pid)
	dirs, _ := os.ReadDir(runs)
	run := ""
	for _, d := range dirs {
		if text, err := os.ReadFile(filepath.Join(runs, d.Name(), "launcher")); err == nil && string(text) == mark(pid) {
			run = filepath.Join(runs, d.Name())
			break
		}
	}
	if run == "" {
		return holder + " was started by a version that cannot hand it over; end it first"
	}
	var env struct {
		Addr  string `json:"AGENT_BUS_CONTROL_ADDR"`
		Token string `json:"AGENT_BUS_CONTROL_TOKEN"`
	}
	text, _ := os.ReadFile(filepath.Join(run, "bus-env.json"))
	if json.Unmarshal(text, &env) != nil || env.Addr == "" {
		return holder + " is still starting; try again"
	}
	silent := holder + " does not answer; continue it or end it"
	ctx, cancel := context.WithTimeout(ctx, takeOverWait)
	defer cancel()
	body, _ := json.Marshal(map[string]string{"name": name})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, env.Addr+"/take-over", strings.NewReader(string(body)))
	if err != nil {
		return silent
	}
	req.Header.Set("Authorization", "Bearer "+env.Token)
	// Straight to that launcher's own address: no proxy, no redirect.
	straight := &http.Transport{DisableKeepAlives: true}
	client := http.Client{Transport: straight, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return silent
	}
	defer resp.Body.Close()
	said, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if err != nil || len(said) == 0 {
		return silent
	}
	return string(said)
}
