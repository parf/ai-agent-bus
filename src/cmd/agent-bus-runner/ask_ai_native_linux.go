//go:build linux

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"

	"github.com/parf/ai-agent-bus/internal/askai"
	"github.com/parf/ai-agent-bus/internal/askaiexec"
)

type askAIRuntime struct {
	runtime askaiexec.Runtime
	path    string
}

func askAIRuntimeName(runtime askaiexec.Runtime) string {
	switch runtime {
	case askaiexec.Codex:
		return "Codex"
	case askaiexec.OpenCode:
		return "OpenCode"
	default:
		return "Claude Code"
	}
}

func selectAskAIRuntime(home, selected string) (askAIRuntime, error) {
	switch selected {
	case "claude", "":
		claude, err := resolveAskAIClaude(home)
		if err == nil {
			return askAIRuntime{path: claude}, nil
		}
		var missing *askai.Prerequisite
		if selected != "" || !errors.As(err, &missing) {
			return askAIRuntime{}, err
		}
	case string(askaiexec.Codex), string(askaiexec.OpenCode):
		match, err := resolveAskAINative(home, askaiexec.Runtime(selected))
		if errors.Is(err, fs.ErrNotExist) {
			return askAIRuntime{}, &askai.Prerequisite{Hint: err.Error(), Runtime: askAIRuntimeName(askaiexec.Runtime(selected))}
		}
		return match, err
	default:
		return askAIRuntime{}, &askai.Prerequisite{Hint: "Set AGENT_BUS_ASK_AI_RUNTIME on your user-account runner to claude, codex, or opencode."}
	}
	var found []askAIRuntime
	for _, runtime := range []askaiexec.Runtime{askaiexec.Codex, askaiexec.OpenCode} {
		match, err := resolveAskAINative(home, runtime)
		if err == nil {
			found = append(found, match)
		} else if !errors.Is(err, fs.ErrNotExist) {
			return askAIRuntime{}, err
		}
	}
	switch len(found) {
	case 1:
		return found[0], nil
	case 2:
		return askAIRuntime{}, &askai.Prerequisite{Hint: "Codex and OpenCode are installed. Set AGENT_BUS_ASK_AI_RUNTIME on your user-account runner to choose one."}
	default:
		return askAIRuntime{}, &askai.Prerequisite{Hint: "Install Claude Code (claude), Codex (codex), or OpenCode (opencode) on your Linux user-account runner."}
	}
}

type askAIMissingRuntime struct{ runtime askaiexec.Runtime }

func (e *askAIMissingRuntime) Error() string {
	return "Install " + askAIRuntimeName(e.runtime) + " (" + string(e.runtime) + ") on your Linux user-account runner."
}

func (e *askAIMissingRuntime) Unwrap() error { return fs.ErrNotExist }

func resolveAskAINative(home string, runtime askaiexec.Runtime) (askAIRuntime, error) {
	label := askAIRuntimeName(runtime)
	name := string(runtime)
	candidates := []string{filepath.Join(home, ".local", "bin", name)}
	if runtime == askaiexec.OpenCode {
		candidates = append(candidates, filepath.Join(home, ".opencode", "bin", name))
	}
	if path, err := exec.LookPath(name); err == nil {
		candidates = append(candidates, path)
	} else if errors.Is(err, exec.ErrDot) {
		return askAIRuntime{}, &askai.Prerequisite{Hint: label + " must be installed at an absolute path.", Runtime: label}
	}
	for _, candidate := range candidates {
		if _, err := os.Lstat(candidate); errors.Is(err, fs.ErrNotExist) {
			continue
		}
		path, err := resolveAskAIExecutable(candidate)
		if err != nil || !filepath.IsAbs(path) || !askAINativeELF(path) {
			return askAIRuntime{}, &askai.Prerequisite{Hint: label + " requires a trusted native Linux executable for Ask AI.", Runtime: label}
		}
		return askAIRuntime{runtime, path}, nil
	}
	return askAIRuntime{}, &askAIMissingRuntime{runtime}
}

func askAINativeELF(path string) bool {
	file, err := os.Open(path)
	if err != nil {
		return false
	}
	defer file.Close()
	var magic [4]byte
	_, err = io.ReadFull(file, magic[:])
	return err == nil && string(magic[:]) == "\x7fELF"
}

func prepareNativeAskAI(ctx context.Context, home string, uid int, selected askAIRuntime) (*askai.Session, error) {
	label := askAIRuntimeName(selected.runtime)
	state, err := askAIStateDir(home, uid)
	if err != nil {
		return nil, err
	}
	profile := filepath.Join(state, string(selected.runtime))
	if err := makeAskAIDir(profile, uid, 0077); err != nil {
		return nil, fmt.Errorf("provisioning the dedicated %s profile: %w", label, err)
	}
	if err := checkAskAIProfile(profile, uid); err != nil {
		return nil, &askai.Prerequisite{Hint: label + "'s dedicated Ask AI profile has an unsafe entry. Review " + profile + ".", Runtime: label}
	}
	if err := provisionAskAINativeSinks(selected.runtime, profile, uid); err != nil {
		return nil, err
	}
	entry, err := askAIChannelEntry()
	if err != nil {
		return nil, err
	}
	return launchRunnerAskAI(ctx, uid, askaiexec.Options{
		Runtime: selected.runtime, NativePath: selected.path, NativeProfile: profile,
		ChannelEntry: entry, Knowledge: askAIKnowledge,
	})
}
