package main

import (
	"fmt"
	"os"

	"golang.org/x/sys/unix"
)

func init() { inspectDarwinDetachedProcess = kernelDarwinDetachedProcess }

func kernelDarwinDetachedProcess(pid int) (darwinDetachedProcess, error) {
	rows, err := unix.SysctlKinfoProcSlice("kern.proc.pid", pid)
	if err != nil {
		return darwinDetachedProcess{}, fmt.Errorf("inspect detached daemon PID %d: %w", pid, err)
	}
	if len(rows) == 0 {
		return darwinDetachedProcess{}, os.ErrNotExist
	}
	if len(rows) != 1 || int(rows[0].Proc.P_pid) != pid || rows[0].Eproc.Ucred.Uid != uint32(os.Geteuid()) {
		return darwinDetachedProcess{}, fmt.Errorf("detached daemon PID %d is not owned by this login", pid)
	}
	start := rows[0].Proc.P_starttime
	return darwinDetachedProcess{PID: pid, Seconds: int64(start.Sec), Micros: int64(start.Usec)}, nil
}
