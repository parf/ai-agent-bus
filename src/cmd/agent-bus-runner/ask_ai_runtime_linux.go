//go:build linux

package main

import (
	"net"
	"path/filepath"
	"strconv"

	"github.com/parf/ai-agent-bus/internal/askai"
	"golang.org/x/sys/unix"
)

func askAIRuntimeRoot(uid int) string {
	return filepath.Join("/run/user", strconv.Itoa(uid))
}

// A launcher session keeps its sockets in the login's runtime directory and
// starts in the person's home.
func askAILauncherPlace(uid int, home string) (askAIPlace, error) {
	base := askAIRuntimeRoot(uid)
	if resolved, err := filepath.EvalSymlinks(base); err != nil || resolved != base {
		return askAIPlace{}, &askai.Prerequisite{Hint: "Ask AI requires the Linux login's private runtime directory at " + base + "."}
	}
	if err := mustOwnAskAIDir(base, uid, 0077); err != nil {
		return askAIPlace{}, &askai.Prerequisite{Hint: "Ask AI requires a private runtime directory owned by the runner login: " + base + "."}
	}
	return askAIPlace{base: base, job: "channel-", bridge: "channel.sock", tmux: "/usr/bin/tmux", workdir: home}, nil
}

func askAIPeerUID(conn *net.UnixConn) (int, error) {
	raw, err := conn.SyscallConn()
	if err != nil {
		return -1, err
	}
	var cred *unix.Ucred
	var sockErr error
	if err := raw.Control(func(fd uintptr) {
		cred, sockErr = unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED)
	}); err != nil {
		return -1, err
	}
	if sockErr != nil {
		return -1, sockErr
	}
	return int(cred.Uid), nil
}
