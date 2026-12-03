//go:build linux || darwin

package main

import (
	"context"
	"os"
	"path/filepath"

	"github.com/parf/ai-agent-bus/internal/askai"
	"github.com/parf/ai-agent-bus/internal/askaiexec"
)

// The macOS session is the Linux one without the sandbox (RD194): the same
// profile, provisioning, bridge and jobs. This file builds on Linux too, so
// its decisions are tested there with the host's parts replaced.

// macOS binds a socket path of at most 103 bytes.
const askAIMacSocketMax = 103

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
	version  func(ctx context.Context, claude string, env []string) string
	launch   func(ctx context.Context, uid int, place askAIPlace, opts askaiexec.Options) (*askai.Session, error)
}

func prepareMacAskAI(ctx context.Context, home, user string, uid int, selected string, host askAIMacHost) (*askai.Session, error) {
	if selected != "" && selected != "claude" {
		return nil, &askai.Prerequisite{Hint: "Ask AI on macOS runs Claude Code only. Unset AGENT_BUS_ASK_AI_RUNTIME on your user-account runner, or set it to claude."}
	}
	claude, err := host.claude(home)
	if err != nil {
		return nil, err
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
	workdir := filepath.Join(state, "work")
	if err := makeAskAIDir(workdir, uid, 0077); err != nil {
		return nil, err
	}
	if entries, err := os.ReadDir(workdir); err != nil || len(entries) != 0 {
		return nil, &askai.Prerequisite{Hint: "Ask AI's working directory must be empty. Review and empty " + workdir + ", then reopen Ask AI."}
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
	if err := recordAskAITrust(profile, workdir, func() string { return host.version(ctx, claude, env) }); err != nil {
		return nil, err
	}
	return host.launch(ctx, uid, askAIMacPlace(base, tmux, workdir), askaiexec.Options{
		ClaudePath: claude, ClaudeConfigDir: profile, ChannelEntry: entry,
		TmuxPath: tmux, User: user, Home: home, WorkDir: workdir,
	})
}

// Ask AI answers on the two systems that have a session.
func askAISupported(goos string) bool { return goos == "linux" || goos == "darwin" }
