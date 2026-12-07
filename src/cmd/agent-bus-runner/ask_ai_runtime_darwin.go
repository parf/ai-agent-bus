package main

import (
	"net"
	"os"

	"github.com/parf/ai-agent-bus/internal/api"
	"github.com/parf/ai-agent-bus/internal/askai"
	"golang.org/x/sys/unix"
)

// The peer's user ID from macOS's own credential call. It keeps other logins
// off the bridge; the person's own processes are not kept out (RD194).
func askAIPeerUID(conn *net.UnixConn) (int, error) {
	raw, err := conn.SyscallConn()
	if err != nil {
		return -1, err
	}
	var cred *unix.Xucred
	var sockErr error
	if err := raw.Control(func(fd uintptr) {
		cred, sockErr = unix.GetsockoptXucred(int(fd), unix.SOL_LOCAL, unix.LOCAL_PEERCRED)
	}); err != nil {
		return -1, err
	}
	if sockErr != nil {
		return -1, sockErr
	}
	return int(cred.Uid), nil
}

// A launcher session: the person's private temporary directory for its
// sockets, and the tmux this runner's own release carries (J216).
func askAILauncherPlace(uid int) (askAIPlace, error) {
	exe, err := os.Executable()
	if err != nil {
		return askAIPlace{}, &askai.Prerequisite{Hint: "Ask AI cannot find the runner's own program: " + err.Error()}
	}
	tmux, err := askai.MacTmux(uid, exe)
	if err != nil {
		return askAIPlace{}, &askai.Prerequisite{Hint: err.Error()}
	}
	base, err := api.DarwinUserTempDir(uid)
	if err != nil {
		return askAIPlace{}, &askai.Prerequisite{Hint: "Ask AI requires your private macOS temporary directory, and it is not usable: " + err.Error()}
	}
	return askAIMacPlace(base, tmux), nil
}
