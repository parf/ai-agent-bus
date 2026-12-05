package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

type darwinDetachedProcess struct {
	PID     int   `json:"pid"`
	Seconds int64 `json:"start_sec"`
	Micros  int64 `json:"start_usec"`
}

type darwinUserProcessOps struct {
	inspect func(int) (darwinDetachedProcess, error)
	term    func(int) error
}

// Darwin supplies the kernel identity lookup. Linux fixtures replace this
// seam and never inspect or signal a host process.
var inspectDarwinDetachedProcess = func(int) (darwinDetachedProcess, error) {
	return darwinDetachedProcess{}, errors.New("detached daemon ownership is available only on macOS")
}

func hostDarwinUserProcess() darwinUserProcessOps {
	return darwinUserProcessOps{inspect: inspectDarwinDetachedProcess, term: func(pid int) error {
		return syscall.Kill(pid, syscall.SIGTERM)
	}}
}

func (l darwinLayout) detachedRecordPath() string {
	return filepath.Join(l.run, ".detached-daemon.json")
}

func (l darwinLayout) recordDetachedUserDaemon(pid int) error {
	identity, err := inspectDarwinDetachedProcess(pid)
	if err != nil {
		return fmt.Errorf("record detached daemon PID %d: %w", pid, err)
	}
	data, err := json.Marshal(identity)
	if err != nil {
		return err
	}
	return l.writeUserDaemonFile(l.detachedRecordPath(), append(data, '\n'))
}

func (l darwinLayout) readDetachedUserDaemon() (darwinDetachedProcess, error) {
	var identity darwinDetachedProcess
	path := l.detachedRecordPath()
	if err := l.checkUserDaemonFile(path); err != nil {
		return identity, err
	}
	f, err := os.OpenFile(path, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return identity, err
	}
	defer f.Close()
	if info, err := f.Stat(); err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0o600 ||
		info.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) {
		return identity, fmt.Errorf("%s must be a private daemon PID record owned by the login", path)
	}
	data, err := io.ReadAll(io.LimitReader(f, 1025))
	if err != nil || len(data) > 1024 || json.Unmarshal(data, &identity) != nil || identity.PID <= 1 || identity.Seconds <= 0 || identity.Micros < 0 || identity.Micros >= 1_000_000 {
		return identity, fmt.Errorf("invalid detached daemon PID record %s", path)
	}
	return identity, nil
}

func (l darwinLayout) stopDetachedUserDaemon(ctx context.Context, service darwinUserServiceOps, process darwinUserProcessOps) error {
	identity, err := l.readDetachedUserDaemon()
	if errors.Is(err, os.ErrNotExist) {
		_, probeErr := service.identity(ctx, l.userDaemonSocket())
		if userDaemonNotServing(probeErr) {
			return nil
		}
		return fmt.Errorf("cannot stop the detached user daemon: no PID and start-time record at %s", l.detachedRecordPath())
	}
	if err != nil {
		return err
	}
	actual, err := process.inspect(identity.PID)
	if err == nil {
		if actual != identity {
			return fmt.Errorf("refusing to stop PID %d: start time differs from %s", identity.PID, l.detachedRecordPath())
		}
		if err := process.term(identity.PID); err != nil && !errors.Is(err, syscall.ESRCH) {
			return fmt.Errorf("stop detached user daemon PID %d: %w", identity.PID, err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	for ctx.Err() == nil {
		_, probeErr := service.identity(ctx, l.userDaemonSocket())
		actual, err = process.inspect(identity.PID)
		if userDaemonNotServing(probeErr) && (errors.Is(err, os.ErrNotExist) || err == nil && actual != identity) {
			if err := os.Remove(l.detachedRecordPath()); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
			return nil
		}
		launchdRetry(ctx, 100*time.Millisecond)
	}
	return fmt.Errorf("detached user daemon PID %d did not stop serving %s before the deadline", identity.PID, l.userDaemonSocket())
}

func userDaemonNotServing(err error) bool {
	return errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ECONNREFUSED)
}
