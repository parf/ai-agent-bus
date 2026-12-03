package askaiexec

import (
	_ "embed"
	"errors"
	"os"
	"path/filepath"
)

const (
	nativeHelperArg  = "--agent-bus-ask-ai-native-helper"
	nativeGuide      = "/home/ask-ai/work/AGENTS.md"
	nativeProfile    = "/home/ask-ai/profile"
	nativePolicy     = "native-policy"
	codexPolicyIn    = nativeProfile + "/config.toml"
	openCodePolicyIn = "/opt/ask-ai/opencode.json"
)

//go:embed codex_ask_ai.toml
var codexPolicy []byte

//go:embed opencode_ask_ai.json
var openCodePolicy []byte

func runtimePaths(opts *Options) (label string, executable *string, profile string, ordinary []string, err error) {
	switch opts.Runtime {
	case "":
		return "Claude", &opts.ClaudePath, opts.ClaudeConfigDir, []string{".claude"}, nil
	case Codex:
		return "Codex", &opts.NativePath, opts.NativeProfile, []string{".codex"}, nil
	case OpenCode:
		return "OpenCode", &opts.NativePath, opts.NativeProfile,
			[]string{".config/opencode", ".local/share/opencode", ".local/state/opencode", ".cache/opencode"}, nil
	default:
		return "", nil, "", nil, errors.New("unsupported Ask AI runtime")
	}
}

// Both natives load policy from the trusted adapter. The packed knowledge is
// read-only, and the only persistent mount is the session root of the
// runtime's dedicated login, with its sinks read-only.
func writeNativePolicy(stage string, opts Options) error {
	if len(opts.Knowledge) == 0 {
		return errors.New("Ask AI native session requires its knowledge pack")
	}
	if err := os.WriteFile(filepath.Join(stage, "knowledge.md"), opts.Knowledge, 0600); err != nil {
		return err
	}
	policy := codexPolicy
	if opts.Runtime == OpenCode {
		policy = openCodePolicy
	}
	return os.WriteFile(filepath.Join(stage, nativePolicy), policy, 0600)
}

func nativeSandboxEnv(opts Options, work string) ([]string, error) {
	in := codexPolicyIn
	root, inside := SessionRoot(opts.Runtime, opts.NativeProfile), SessionRoot(opts.Runtime, nativeProfile)
	if opts.Runtime == OpenCode {
		in = openCodePolicyIn
	}
	sinks, err := SinkBinds(opts.Runtime, root, inside)
	if err != nil {
		return nil, err
	}
	// The trusted policy goes last: for Codex it covers the config.toml sink.
	mounts := append([]string{"--unshare-user", "--disable-userns", "--clearenv", "--bind", root, inside}, sinks...)
	return append(mounts,
		"--ro-bind", filepath.Join(filepath.Dir(work), nativePolicy), in,
		"--perms", "0700", "--dir", runtimeInside,
		"--setenv", "PATH", "/usr/bin:/bin",
		"--setenv", "HOME", "/home/ask-ai",
		"--setenv", "XDG_RUNTIME_DIR", runtimeInside,
		"--setenv", "AGENT_BUS_ASK_AI_BRIDGE", bridgeInside,
		"--setenv", "TERM", "xterm-256color",
		"--setenv", "LANG", "C.UTF-8",
	), nil
}
