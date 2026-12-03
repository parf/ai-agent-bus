//go:build linux

package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"time"

	"github.com/parf/ai-agent-bus/internal/askai"
	"github.com/parf/ai-agent-bus/internal/askaiexec"
	"golang.org/x/sys/unix"
)

func askAIRuntimeRoot(uid int) string {
	return filepath.Join("/run/user", strconv.Itoa(uid))
}

// The Linux session keeps its sockets in the login's runtime directory and
// sees the sandbox's own paths.
func askAILinuxPlace(uid int) (askAIPlace, error) {
	base := askAIRuntimeRoot(uid)
	if resolved, err := filepath.EvalSymlinks(base); err != nil || resolved != base {
		return askAIPlace{}, &askai.Prerequisite{Hint: "Ask AI requires the Linux login's private runtime directory at " + base + "."}
	}
	if err := mustOwnAskAIDir(base, uid, 0077); err != nil {
		return askAIPlace{}, &askai.Prerequisite{Hint: "Ask AI requires a private runtime directory owned by the runner login: " + base + "."}
	}
	return askAIPlace{base: base, job: "channel-", bridge: "channel.sock", tmux: "/usr/bin/tmux", workdir: claudeHomeInside}, nil
}

// A launcher session keeps the same sockets and starts in the person's home.
func askAILauncherPlace(uid int, home string) (askAIPlace, error) {
	place, err := askAILinuxPlace(uid)
	place.workdir = home
	return place, err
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

func prepareRunnerAskAI(ctx context.Context, home string, uid int) (*askai.Session, error) {
	selected, err := selectAskAIRuntime(home, os.Getenv("AGENT_BUS_ASK_AI_RUNTIME"))
	if err != nil {
		return nil, err
	}
	if selected.runtime != "" {
		return prepareNativeAskAI(ctx, home, uid, selected)
	}
	claude := selected.path
	profile, err := askAIProfile(home, uid)
	if err != nil {
		return nil, fmt.Errorf("provisioning dedicated Ask AI profile: %w", err)
	}
	if err := checkAskAIProfile(profile, uid); err != nil {
		return nil, &askai.Prerequisite{Hint: "Ask AI's dedicated Claude profile contains an unsafe entry. Review the profile at " + profile + "."}
	}
	state := filepath.Dir(profile)
	if err := checkAskAIClaudeSinks(state, profile); err != nil {
		return nil, err
	}
	if err := checkAskAIClaudeState(profile); err != nil {
		return nil, err
	}
	// The sinks exist, runner-written, before anything runs against the profile.
	if err := provisionAskAIClaudeSinks(state, profile, askAISandboxView); err != nil {
		return nil, fmt.Errorf("provisioning the approved Ask AI plugin: %w", err)
	}
	if err := checkAskAIProfile(profile, uid); err != nil {
		return nil, err
	}
	loggedIn, err := askAIClaudeLoggedIn(ctx, claude, profile)
	if err != nil {
		return nil, &askai.Prerequisite{Hint: err.Error()}
	}
	if !loggedIn {
		return nil, &askai.Prerequisite{
			Hint:  "Sign in to Claude Code using the dedicated Claude profile at " + profile + " on the runner host, then reopen Ask AI.",
			Login: "Sign-in required", Runtime: "Claude Code",
		}
	}
	entry, err := askAIChannelEntry()
	if err != nil {
		return nil, err
	}
	place, err := askAILinuxPlace(uid)
	if err != nil {
		return nil, err
	}
	return launchRunnerAskAI(ctx, uid, place, askaiexec.Options{
		ClaudePath: claude, ClaudeConfigDir: profile, ChannelEntry: entry,
	})
}

// Read only the boolean from the CLI status command. This probe has a private
// root and no network or inherited settings. It cannot start a login flow.
func askAIClaudeLoggedIn(ctx context.Context, claude, profile string) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	args := []string{"--unshare-all", "--unshare-user", "--disable-userns", "--die-with-parent", "--clearenv",
		"--dev", "/dev", "--proc", "/proc", "--tmpfs", "/tmp",
		"--ro-bind", "/usr/bin", "/usr/bin", "--ro-bind", "/bin", "/bin"}
	for _, path := range []string{"/usr/lib", "/usr/lib64", "/lib", "/lib64"} {
		args = append(args, "--ro-bind-try", path, path)
	}
	// The probe gets the session's view: state writable, sinks read-only.
	sinks, err := askaiexec.SinkBinds("", profile, claudeProfileInside)
	if err != nil {
		return false, err
	}
	args = append(append(args, "--bind", profile, claudeProfileInside), sinks...)
	args = append(args, "--ro-bind", claude, "/opt/ask-ai/claude",
		"--setenv", "HOME", claudeHomeInside, "--setenv", "CLAUDE_CONFIG_DIR", claudeProfileInside,
		"--setenv", "PATH", "/usr/bin", "--setenv", "DISABLE_TELEMETRY", "1", "--chdir", claudeHomeInside,
		"--", "/opt/ask-ai/claude", "auth", "status", "--json")
	argv := askaiexec.PrivateUmask(append([]string{"/usr/bin/bwrap"}, args...)...)
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Env = []string{"PATH=/usr/bin:/bin", "LANG=C.UTF-8"}
	out, err := cmd.Output()
	if signedIn, known := askAILoginState(out, err); known == nil || err == nil {
		return signedIn, known
	}
	return false, errors.New("Ask AI could not check the dedicated Claude login in isolation.")
}
