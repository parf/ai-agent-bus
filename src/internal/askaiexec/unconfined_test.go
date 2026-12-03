//go:build linux || darwin

package askaiexec

import (
	"context"
	"encoding/json"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

// The test binary stands in for Claude: the unconfined session starts it by
// the Claude command line, at a path of its own.
func isUnconfinedFake() bool {
	return len(os.Args) > 2 && os.Args[1] == "--session-id" && strings.HasSuffix(os.Args[0], ".test")
}

type unconfinedReport struct {
	Argv    []string
	Env     []string
	Cwd     string
	Created fs.FileMode
}

// createdMode is the mode a runtime's own new file gets when it asks for
// 0666: what its umask leaves of it.
func createdMode(dir string) fs.FileMode {
	path := filepath.Join(dir, ".umask-probe")
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0666)
	if err != nil {
		return 0
	}
	file.Close()
	defer os.Remove(path)
	if stat, err := os.Stat(path); err == nil {
		return stat.Mode().Perm()
	}
	return 0
}

func runUnconfinedFake() {
	cwd, _ := os.Getwd()
	profile := os.Getenv("CLAUDE_CONFIG_DIR")
	out, _ := json.Marshal(unconfinedReport{Argv: os.Args, Env: os.Environ(), Cwd: cwd, Created: createdMode(profile)})
	if os.WriteFile(filepath.Join(profile, ".result"), out, 0600) == nil {
		os.Rename(filepath.Join(profile, ".result"), filepath.Join(profile, "result.json"))
	}
	time.Sleep(30 * time.Second)
}

func unconfinedTmux(t *testing.T) string {
	t.Helper()
	for _, dir := range []string{"/usr/bin", "/bin", "/opt/homebrew/bin", "/usr/local/bin", "/opt/local/bin"} {
		if path, err := filepath.EvalSymlinks(filepath.Join(dir, "tmux")); err == nil {
			return path
		}
	}
	t.Skip("SKIP the unconfined Ask AI launch: tmux is not installed")
	return ""
}

func TestUnconfinedSessionRunsClaudeWithTheSharedLimits(t *testing.T) {
	// A runner started by hand keeps its shell's umask (J169). The umask is
	// the process's, so this test does not run in parallel.
	previous := syscall.Umask(0o002)
	t.Cleanup(func() { syscall.Umask(previous) })
	tmux := unconfinedTmux(t)
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := testScratch(t)
	home, profile, work, run := filepath.Join(dir, "home"), filepath.Join(dir, "home", "state", "claude"), filepath.Join(dir, "home", "state", "work"), filepath.Join(dir, "run")
	for _, path := range []string{profile, work, run} {
		if err := os.MkdirAll(path, 0700); err != nil {
			t.Fatal(err)
		}
	}
	bridge := filepath.Join(run, "b.sock")
	listener, err := net.Listen("unix", bridge)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	// Nothing of the runner's own environment may reach the session.
	for _, key := range []string{"AGENT_BUS_TOKEN", "AGENT_BUS_SESSION_FILE", "ANTHROPIC_API_KEY", "SSH_AUTH_SOCK", "HTTPS_PROXY"} {
		t.Setenv(key, "runner-only")
	}
	const session = "72300000-0000-4000-8000-000000000005"
	opts := Options{ClaudeSessionID: session, ClaudePath: self, ClaudeConfigDir: profile, BridgeSocket: bridge,
		TmuxSocket: filepath.Join(run, "tmux.sock"), TmuxSession: "unconfined-test", TmuxPath: tmux,
		User: "pat", Home: home, WorkDir: work}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()

	// The home here is empty apart from Ask AI's own state, as the check that
	// keeps a session out of it must not lean on the directory being full.
	bare := filepath.Join(dir, "bare-home")
	if err := os.Mkdir(bare, 0700); err != nil {
		t.Fatal(err)
	}
	for _, refusal := range []struct {
		name, want string
		change     func(*Options)
	}{
		{"the home as working directory", "apart from the home", func(o *Options) { o.Home, o.WorkDir = bare, bare }},
		{"a directory above the home", "apart from the home", func(o *Options) { o.Home, o.WorkDir = filepath.Join(bare, "pat"), bare }},
		{"the profile as working directory", "apart from the home and the Claude profile", func(o *Options) { o.WorkDir = profile }},
		{"a working directory holding a file", "empty working directory", func(o *Options) { o.WorkDir = run }},
		{"a native runtime", "Claude Code only", func(o *Options) { o.Runtime = Codex }},
		{"a relative tmux", "tmux executable requires an absolute", func(o *Options) { o.TmuxPath = "tmux" }},
		{"a missing bridge", "existing Unix socket", func(o *Options) { o.BridgeSocket = filepath.Join(run, "absent.sock") }},
		{"a login name that sets a variable", "login name", func(o *Options) { o.User = "pat=x" }},
		{"a session ID that is not one", "session ID", func(o *Options) { o.ClaudeSessionID = "--dangerously-skip-permissions" }},
	} {
		refused := opts
		refusal.change(&refused)
		process, err := launchUnconfined(ctx, refused)
		if err == nil {
			process.Close()
		}
		if err == nil || !strings.Contains(err.Error(), refusal.want) {
			t.Errorf("an unconfined session with %s was not refused for that reason (%q): %v", refusal.name, refusal.want, err)
		}
	}
	if entries, _ := os.ReadDir(profile); len(entries) != 0 {
		t.Fatalf("a refused launch still ran the runtime: %v", entries)
	}

	has := func() bool {
		return exec.Command(tmux, "-f", "/dev/null", "-S", opts.TmuxSocket, "has-session", "-t", "="+opts.TmuxSession).Run() == nil
	}
	// Start, stop and start again: the second start is the acceptance's too.
	for round := range 2 {
		process, err := launchUnconfined(ctx, opts)
		if err != nil {
			t.Fatalf("start %d of the unconfined session: %v", round+1, err)
		}
		var got unconfinedReport
		result := filepath.Join(profile, "result.json")
		for {
			data, err := os.ReadFile(result)
			if err == nil {
				if err := json.Unmarshal(data, &got); err != nil {
					t.Fatal(err)
				}
				break
			}
			select {
			case <-process.Done():
				t.Fatal("the session ended before its runtime reported")
			case <-ctx.Done():
				t.Fatal("the runtime did not report by the deadline")
			case <-time.After(20 * time.Millisecond):
			}
		}
		wantArgv := []string{self, "--session-id", session, "--channels", "plugin:agent-bus@agent-bus-local",
			"--tools", "WebSearch,WebFetch,Read,Glob,Grep",
			"--allowedTools", "WebSearch,WebFetch,Read,Glob,Grep,mcp__plugin_agent-bus_agent-bus__reply,mcp__plugin_agent-bus_agent-bus__propose"}
		if !slices.Equal(got.Argv, wantArgv) {
			t.Errorf("unconfined Claude argv = %q, want %q", got.Argv, wantArgv)
		}
		wantEnv := []string{
			"AGENT_BUS_ASK_AI_BRIDGE=" + bridge, "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1", "CLAUDE_CONFIG_DIR=" + profile,
			"DISABLE_AUTOUPDATER=1", "DISABLE_ERROR_REPORTING=1", "DISABLE_TELEMETRY=1", "ENABLE_CLAUDEAI_MCP_SERVERS=false",
			"HOME=" + home, "LANG=C.UTF-8", "LOGNAME=pat", "MCP_PROTOCOL_NEGOTIATION=legacy",
			"PATH=/usr/bin:/bin:/usr/sbin:/sbin", "TERM=xterm-256color", "USER=pat",
		}
		slices.Sort(got.Env)
		if !slices.Equal(got.Env, wantEnv) {
			t.Errorf("unconfined Claude environment = %q, want exactly %q", got.Env, wantEnv)
		}
		if got.Created != 0600 {
			t.Errorf("under a runner umask of 002 the unconfined runtime created its file as %#o, want 0600", got.Created)
		}
		if cwd, _ := filepath.EvalSymlinks(work); got.Cwd != work && got.Cwd != cwd {
			t.Errorf("unconfined Claude started in %s, want the dedicated %s", got.Cwd, work)
		}
		if !has() {
			t.Error("the session is not on the Ask AI tmux socket for agent-bus cli to attach")
		}
		if err := process.Close(); err != nil {
			t.Fatalf("stop %d of the unconfined session: %v", round+1, err)
		}
		if has() {
			t.Error("the tmux session outlived its stop")
		}
		if err := os.Remove(result); err != nil {
			t.Fatal(err)
		}
	}
}

func testScratch(t *testing.T) string {
	t.Helper()
	root, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	// Use the main checkout's tmp so paths stay short, even in worktrees.
	for {
		if info, err := os.Stat(filepath.Join(root, ".git")); err == nil && info.IsDir() {
			break
		}
		parent := filepath.Dir(root)
		if parent == root {
			t.Fatal("could not find the checkout for scratch-only confinement fixtures")
		}
		root = parent
	}
	base := filepath.Join(root, "tmp")
	if err := os.MkdirAll(base, 0700); err != nil {
		t.Fatal(err)
	}
	dir, err := os.MkdirTemp(base, "ask-ai-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(dir); err != nil {
			t.Error(err)
		}
	})
	return dir
}
