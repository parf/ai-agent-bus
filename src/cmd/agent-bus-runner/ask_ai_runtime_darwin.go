package main

import (
	"context"
	"net"
	"os"
	"os/user"
	"strconv"
	"strings"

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

func prepareRunnerAskAI(ctx context.Context, home string, uid int) (*askai.Session, error) {
	account, err := user.LookupId(strconv.Itoa(uid))
	if err != nil {
		return nil, &askai.Prerequisite{Hint: "The runner could not identify its local macOS login."}
	}
	return prepareMacAskAI(ctx, home, account.Username, uid, os.Getenv("AGENT_BUS_ASK_AI_RUNTIME"), askAIMacParts())
}

// A launcher session: the person's private temporary directory for its
// sockets, their own tmux, and their home to start in.
func askAILauncherPlace(uid int, home string) (askAIPlace, error) {
	tmux, err := askai.MacTmux(uid, os.Getenv("PATH"))
	if err != nil {
		return askAIPlace{}, &askai.Prerequisite{Hint: err.Error()}
	}
	base, err := api.DarwinUserTempDir(uid)
	if err != nil {
		return askAIPlace{}, &askai.Prerequisite{Hint: "Ask AI requires your private macOS temporary directory, and it is not usable: " + err.Error()}
	}
	return askAIPlace{base: base, job: "ch-", bridge: "c.sock", maxSocket: askAIMacSocketMax, tmux: tmux, workdir: home}, nil
}

// The Mac's own parts of a session start.
func askAIMacParts() askAIMacHost {
	return askAIMacHost{
		tempDir: api.DarwinUserTempDir, tmux: askai.MacTmux, claude: resolveAskAIClaude, entry: askAIChannelEntry,
		loggedIn: func(ctx context.Context, claude string, env []string, dir string) (bool, error) {
			return askAILoginState(askAIMacCommand(ctx, claude, env, dir, "auth", "status", "--json"))
		},
		version: func(ctx context.Context, claude string, env []string, dir string) string {
			out, err := askAIMacCommand(ctx, claude, env, dir, "--version")
			if err != nil || strings.TrimSpace(string(out)) == "" {
				return "Claude Code, version unknown"
			}
			return "Claude Code " + strings.TrimSpace(string(out))
		},
		launch: launchRunnerAskAI,
	}
}
