//go:build linux || darwin

package main

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/parf/ai-agent-bus/internal/askai"
	"github.com/parf/ai-agent-bus/internal/askaiexec"
)

// The macOS session is the Linux one without the sandbox (RD194): the same
// profile, provisioning, bridge and jobs. This file builds on Linux too, so
// its decisions are tested there with the host's parts replaced.

// macOS binds a socket path of at most 103 bytes.
const askAIMacSocketMax = 103

// One short Claude command against the dedicated profile: the login check
// and the version. It builds on Linux so a test there can run it.
func askAIMacCommand(ctx context.Context, claude string, env []string, dir string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	argv := askaiexec.PrivateUmask(append([]string{claude}, args...)...)
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Env, cmd.Dir = env, dir
	return cmd.Output()
}

func askAIMacPlace(base, tmux, workdir string) askAIPlace {
	return askAIPlace{base: base, job: "ch-", bridge: "c.sock", maxSocket: askAIMacSocketMax, tmux: tmux, workdir: workdir,
		policy: " in " + askaiexec.ManagedSettingsMac}
}

type askAIMacHost struct {
	tempDir  func(uid int) (string, error)
	tmux     func(uid int, path string) (string, error)
	claude   func(home string) (string, error)
	entry    func() (string, error)
	loggedIn func(ctx context.Context, claude string, env []string, dir string) (bool, error)
	version  func(ctx context.Context, claude string, env []string, dir string) string
	launch   func(ctx context.Context, uid int, place askAIPlace, opts askaiexec.Options) (*askai.Session, error)
}

func prepareMacAskAI(ctx context.Context, home, user string, uid int, selected string, host askAIMacHost) (*askai.Session, error) {
	if selected != "" && selected != "claude" {
		return nil, &askai.Prerequisite{Hint: "Ask AI on macOS runs Claude Code only. Unset AGENT_BUS_ASK_AI_RUNTIME on your user-account runner, or set it to claude."}
	}
	claude, err := host.claude(home)
	if err != nil {
		var missing *askai.Prerequisite
		if errors.As(err, &missing) {
			return nil, err
		}
		// Homebrew installs for the administrator who ran it, so on a shared
		// Mac the copy on PATH is often another login's.
		return nil, &askai.Prerequisite{Runtime: "Claude Code", Hint: err.Error() +
			" Install Claude Code as your own login: a copy owned by another login, such as an administrator's Homebrew copy, is refused."}
	}
	tmux, err := host.tmux(uid, os.Getenv("PATH"))
	if err != nil {
		return nil, &askai.Prerequisite{Hint: err.Error()}
	}
	base, err := host.tempDir(uid)
	if err != nil {
		return nil, &askai.Prerequisite{Hint: "Ask AI requires your private macOS temporary directory, and it is not usable: " + err.Error()}
	}
	profile, err := askAIProfile(home, uid)
	if err != nil {
		return nil, err
	}
	state := filepath.Dir(profile)
	// Claude takes its working directory as the project. In the home it would
	// load the person's own project settings and hooks; this one stays empty.
	// It is the runner's own, so each start empties it: a project settings
	// file left there by a session would outrank the profile.
	workdir := filepath.Join(state, "work")
	if err := emptyAskAIDir(state, "work", uid); err != nil {
		return nil, &askai.Prerequisite{Hint: "Ask AI could not empty its working directory " + workdir + ": " + err.Error()}
	}
	if err := checkAskAIProfile(profile, uid); err != nil {
		return nil, &askai.Prerequisite{Hint: "Ask AI's dedicated Claude profile contains an unsafe entry. Review the profile at " + profile + "."}
	}
	if err := checkAskAIClaudeState(profile); err != nil {
		return nil, err
	}
	entry, err := host.entry()
	if err != nil {
		return nil, err
	}
	// Without a sandbox the session can write its own settings and plugins,
	// so a changed one is no sign of an escape: each start puts the runner's
	// content back and what a session wrote lasts until then.
	if err := provisionAskAIClaudeSinks(state, profile, askAIClaudeView{home: home, profile: profile, channel: entry}); err != nil {
		return nil, err
	}
	env := askaiexec.ClaudeEnv(user, home, profile)
	loggedIn, err := host.loggedIn(ctx, claude, env, workdir)
	if err != nil {
		return nil, &askai.Prerequisite{Hint: err.Error()}
	}
	if !loggedIn {
		return nil, &askai.Prerequisite{
			Hint: "Sign in to Claude Code from Terminal on this Mac using the dedicated Claude profile at " + profile +
				", then reopen Ask AI.",
			Login: "Sign-in required", Runtime: "Claude Code",
		}
	}
	if err := recordAskAITrust(profile, workdir, func() string { return host.version(ctx, claude, env, workdir) }); err != nil {
		return nil, err
	}
	return host.launch(ctx, uid, askAIMacPlace(base, tmux, workdir), askaiexec.Options{
		ClaudePath: claude, ClaudeConfigDir: profile, ChannelEntry: entry,
		TmuxPath: tmux, User: user, Home: home, WorkDir: workdir,
	})
}

// Remove and recreate one directory of the Ask AI state. Only a private
// directory of the runner user is emptied, and no link is followed out of it.
func emptyAskAIDir(state, name string, uid int) error {
	if err := makeAskAIDir(filepath.Join(state, name), uid, 0077); err != nil {
		return err
	}
	dir, err := os.OpenRoot(state)
	if err != nil {
		return err
	}
	defer dir.Close()
	if err := dir.RemoveAll(name); err != nil {
		return err
	}
	return makeAskAIDir(filepath.Join(state, name), uid, 0077)
}

// Ask AI answers on the two systems that have a session.
func askAISupported(goos string) bool { return goos == "linux" || goos == "darwin" }
