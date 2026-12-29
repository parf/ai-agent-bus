//go:build linux || darwin

package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"net"
	"os"
	"os/user"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/parf/ai-agent-bus/internal/askai"
	"github.com/parf/ai-agent-bus/internal/askaiexec"
)

// The launcher is Ask AI's only start: no setting of the runner's Ask AI
// environment, cleared or set to anything, leads anywhere else.
func TestAskAIOpenAlwaysTakesTheLauncher(t *testing.T) {
	me, err := user.Current()
	if err != nil {
		t.Fatal(err)
	}
	launcher := askAIStartLauncher
	t.Cleanup(func() { askAIStartLauncher = launcher })
	var took string
	askAIStartLauncher = func(_ context.Context, _, login string, _ int, _ askai.RuntimeChoice) (*askai.Session, error) {
		took = "launcher:" + login
		return nil, nil
	}
	// Every Ask AI variable the runner's own code reads, so a gate added
	// anywhere in it is found here without being named.
	sources, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, file := range sources {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		for _, name := range regexp.MustCompile(`AGENT_BUS_ASK_AI_[A-Z0-9_]+`).FindAllString(string(data), -1) {
			if !slices.Contains(names, name) {
				names = append(names, name)
			}
		}
	}
	if len(names) == 0 {
		t.Fatal("the runner's source names no Ask AI variable to set")
	}
	for _, value := range []string{"", "0", "1", "true"} {
		for _, name := range names {
			t.Setenv(name, value)
			if value == "" {
				os.Unsetenv(name)
			}
		}
		took = ""
		if _, err := startRunnerAskAI(context.Background(), me.Username, askai.Claude); err != nil || took != "launcher:"+me.Username {
			t.Fatalf("with the Ask AI environment at %q the start took %q (%v)", value, took, err)
		}
	}
}

// A file tree for the program and chain checks: an entry is a file or a
// directory with its owner and mode; any other ancestor of an entry is a
// root-owned 0755 directory, and anything else does not exist.
type fakeDirs map[string]struct {
	owner int
	mode  fs.FileMode
}

func (f fakeDirs) stat(path string) (int, fs.FileMode, error) {
	if d, ok := f[path]; ok {
		return d.owner, d.mode, nil
	}
	for entry := range f {
		if path == "/" || strings.HasPrefix(entry, path+"/") {
			return 0, fs.ModeDir | 0o755, nil
		}
	}
	return -1, 0, fs.ErrNotExist
}

// resolve follows the test's links, and finds only what the tree holds.
func (f fakeDirs) resolver(links map[string]string) func(string) (string, error) {
	return func(path string) (string, error) {
		if target, ok := links[path]; ok {
			path = target
		}
		if _, _, err := f.stat(path); err != nil {
			return "", err
		}
		return path, nil
	}
}

func TestAskAIRefusesADirectoryAnotherLoginCanChange(t *testing.T) {
	const me = 1000
	dirs := fakeDirs{
		"/home/alice":            {me, fs.ModeDir | 0o700},
		"/home/alice/.local":     {me, fs.ModeDir | 0o755},
		"/home/alice/.local/bin": {me, fs.ModeDir | 0o755},
		"/srv/shared":            {0, fs.ModeDir | 0o775},
		"/srv/shared/bin":        {me, fs.ModeDir | 0o755},
		"/opt/world":             {0, fs.ModeDir | 0o757},
		"/home/bob":              {1001, fs.ModeDir | 0o755},
		"/home/bob/bin":          {1001, fs.ModeDir | 0o755},
	}
	if err := askai.CheckProgramDir("/home/alice/.local/bin", me, dirs.stat); err != nil {
		t.Fatalf("the person's own directory was refused: %v", err)
	}
	for dir, want := range map[string]string{
		"/srv/shared/bin": "/srv/shared is writable by group or others",
		"/opt/world":      "/opt/world is writable by group or others",
		"/home/bob/bin":   "/home/bob is owned by uid 1001, not by you or root",
	} {
		if err := askai.CheckProgramDir(dir, me, dirs.stat); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: refusal = %v, want it to name %q", dir, err, want)
		}
	}
}

func TestAskAIRunsAProgramOnlyByItsCheckedCanonicalPath(t *testing.T) {
	const me = 1000
	exe := fs.FileMode(0o755)
	files := fakeDirs{
		"/usr/bin/tmux": {0, exe},
		"/home/alice/.local/share/claude/versions/2/claude": {me, exe},
		"/home/alice/bin/notes":                             {me, 0o644},
		"/home/alice/bin/codex":                             {me, 0o775},
		"/home/alice/bin/mine":                              {me, 0o700},
		"/opt/root-only/tool":                               {0, 0o700},
		"/srv/bob/claude":                                   {1001, exe},
		"/srv/open":                                         {0, fs.ModeDir | 0o777},
		"/srv/open/claude":                                  {me, exe},
	}
	resolve := files.resolver(map[string]string{
		// The person's tool directory holds a link: the launch gets its target.
		"/home/alice/.local/bin/claude": "/home/alice/.local/share/claude/versions/2/claude",
		"/home/alice/bin/evil":          "/srv/bob/claude",
		"/home/alice/bin/loose":         "/srv/open/claude",
	})
	for path, want := range map[string]string{
		"/usr/bin/tmux":                 "/usr/bin/tmux",
		"/home/alice/.local/bin/claude": "/home/alice/.local/share/claude/versions/2/claude",
		"/home/alice/bin/mine":          "/home/alice/bin/mine",
	} {
		if got, err := askai.CheckProgram(path, me, true, resolve, files.stat); err != nil || got != want {
			t.Errorf("%s = %q, %v; want %q", path, got, err, want)
		}
	}
	// A script the launcher's interpreter reads needs no execute bit.
	if _, err := askai.CheckProgram("/home/alice/bin/notes", me, false, resolve, files.stat); err != nil {
		t.Errorf("a script that is only read was refused: %v", err)
	}
	for path, want := range map[string]string{
		"claude":                "claude is not an absolute path",
		"/home/alice/bin/evil":  "/srv/bob/claude is owned by uid 1001, not by you or root",
		"/home/alice/bin/loose": "/srv/open is writable by group or others",
		"/home/alice/bin/codex": "/home/alice/bin/codex is writable by group or others",
		"/home/alice/bin/notes": "/home/alice/bin/notes is not executable by you",
		"/opt/root-only/tool":   "/opt/root-only/tool is not executable by you",
		"/home/alice/bin":       "/home/alice/bin is not a regular file",
		"/home/alice/bin/gone":  "/home/alice/bin/gone cannot be resolved",
	} {
		if _, err := askai.CheckProgram(path, me, true, resolve, files.stat); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: refusal = %v, want %q", path, err, want)
		}
	}
}

// The tmux-only allowance is applied after verifying the package owner.
func TestAskAIAcceptsATmuxOwnedByItsVerifiedPackageOwner(t *testing.T) {
	const me, admin = 502, 501
	tmux := "/opt/homebrew/Cellar/tmux/3.5a/bin/tmux"
	files := fakeDirs{
		"/opt/homebrew":                      {admin, fs.ModeDir | 0o755},
		"/opt/homebrew/bin":                  {admin, fs.ModeDir | 0o755},
		"/opt/homebrew/Cellar":               {admin, fs.ModeDir | 0o755},
		"/opt/homebrew/Cellar/tmux":          {admin, fs.ModeDir | 0o755},
		"/opt/homebrew/Cellar/tmux/3.5a":     {admin, fs.ModeDir | 0o755},
		"/opt/homebrew/Cellar/tmux/3.5a/bin": {admin, fs.ModeDir | 0o755},
		tmux:                                 {admin, 0o755},
		"/opt/homebrew/bin/other":            {503, 0o755},
	}
	check := func(path string, tree fakeDirs) error {
		_, err := askai.CheckProgramFor(path, me, admin, true, tree.resolver(nil), tree.stat)
		return err
	}
	if err := check(tmux, files); err != nil {
		t.Fatalf("the admin's Homebrew tmux was refused: %v", err)
	}
	for _, c := range []struct {
		name, path, want string
		change           fakeDirs
	}{
		{"an other-writable Homebrew directory", tmux, "/opt/homebrew/Cellar is writable by group or others",
			fakeDirs{"/opt/homebrew/Cellar": {admin, fs.ModeDir | 0o777}}},
		{"another login's program there", "/opt/homebrew/bin/other", "is owned by uid 503", nil},
	} {
		tree := maps.Clone(files)
		maps.Copy(tree, c.change)
		if err := check(c.path, tree); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want a refusal naming %q", c.name, err, c.want)
		}
	}
	// The allowance is the tmux's alone: the runtime keeps the root-or-you rule.
	if _, err := askai.CheckProgram(tmux, me, true, files.resolver(nil), files.stat); err == nil {
		t.Fatal("a program owned by the Homebrew admin passed the runtime's check")
	}
}

// The person's machine as askAILaunchFor sees it: a release and a checkout,
// each with the ab-* scripts beside the launcher, and the runtimes.
func askAILaunchTree(me int) (fakeDirs, map[string]string) {
	exe, read := fs.FileMode(0o755), fs.FileMode(0o644)
	return fakeDirs{
			"/opt/agent-bus/bin/agent-bus-runner":           {0, exe},
			"/opt/agent-bus/bin/agent-bus-ts":               {0, exe},
			"/opt/agent-bus/bin/agent-bus":                  {0, exe},
			"/home/alice/src/ab/src/agent-bus":              {me, exe},
			"/home/alice/src/ab/src/mcp":                    {me, fs.ModeDir | 0o755},
			"/home/alice/src/ab/src/mcp/server.ts":          {me, read},
			"/opt/agent-bus/bin/launchers/ab-claude":        {0, exe},
			"/home/alice":                                   {me, fs.ModeDir | 0o700},
			"/home/alice/src":                               {me, fs.ModeDir | 0o755},
			"/home/alice/src/ab":                            {me, fs.ModeDir | 0o755},
			"/home/alice/src/ab/src":                        {me, fs.ModeDir | 0o755},
			"/home/alice/src/ab/src/go.mod":                 {me, read},
			"/home/alice/src/ab/src/agent-bus-runner":       {me, exe},
			"/home/alice/src/ab/src/agent-bus-ts":           {me, exe},
			"/home/alice/src/ab/src/launchers":              {me, fs.ModeDir | 0o755},
			"/home/alice/src/ab/src/launchers/launcher.ts":  {me, read},
			"/home/alice/src/ab/src/launchers/ab-codex":     {me, exe},
			"/home/alice/.bun/bin/bun":                      {me, exe},
			"/home/alice/.local/share/claude/versions/2/cl": {me, exe},
			"/usr/lib/node_modules/codex/bin/codex.js":      {0, exe},
			"/srv/bob/opencode":                             {1001, exe},
		}, map[string]string{
			"/home/alice/.local/bin/claude": "/home/alice/.local/share/claude/versions/2/cl",
			"/usr/bin/codex":                "/usr/lib/node_modules/codex/bin/codex.js",
			"/usr/bin/opencode":             "/srv/bob/opencode",
		}
}

// lookPath as the runner's own: an absolute candidate is taken if it exists,
// a name is found among the links the tree puts on PATH.
func askAILookPath(files fakeDirs, links map[string]string) func(string) (string, error) {
	return func(name string) (string, error) {
		candidates := []string{name}
		if !filepath.IsAbs(name) {
			candidates = []string{"/usr/bin/" + name}
		}
		for _, c := range candidates {
			if _, ok := links[c]; ok {
				return c, nil
			}
			if _, _, err := files.stat(c); err == nil {
				return c, nil
			}
		}
		return "", fs.ErrNotExist
	}
}

// OpenCode's installer puts it in ~/.opencode/bin, which the runner's PATH
// lacks: it is found there, before PATH, and checked like any program.
func TestAskAIFindsOpenCodeInItsOwnInstallDirectory(t *testing.T) {
	const me = 1000
	exe := fs.FileMode(0o755)
	files, links := askAILaunchTree(me)
	files["/home/alice/.opencode"] = struct {
		owner int
		mode  fs.FileMode
	}{me, fs.ModeDir | 0o755}
	files["/home/alice/.opencode/bin"] = struct {
		owner int
		mode  fs.FileMode
	}{me, fs.ModeDir | 0o755}
	files["/home/alice/.opencode/bin/opencode"] = struct {
		owner int
		mode  fs.FileMode
	}{me, exe}
	got, err := askAILaunchFor("/opt/agent-bus/bin/agent-bus-runner", "opencode", "/home/alice", me, askAILookPath(files, links), files.resolver(links), files.stat, nativeHead)
	if err != nil || got.runtime != "/home/alice/.opencode/bin/opencode" {
		t.Fatalf("got %q, %v; want ~/.opencode/bin/opencode ahead of the PATH one", got.runtime, err)
	}
	// The same trust check: a directory others can change refuses it.
	files["/home/alice/.opencode/bin"] = struct {
		owner int
		mode  fs.FileMode
	}{me, fs.ModeDir | 0o777}
	if _, err := askAILaunchFor("/opt/agent-bus/bin/agent-bus-runner", "opencode", "/home/alice", me, askAILookPath(files, links), files.resolver(links), files.stat, nativeHead); err == nil ||
		!strings.Contains(err.Error(), "Ask AI refuses OpenCode: /home/alice/.opencode/bin is writable by group or others") {
		t.Fatalf("got %v; want the writable-directory refusal", err)
	}
	// Only OpenCode is looked for there.
	if slices.Contains(askAIRuntimeCandidates("codex", "/home/alice"), "/home/alice/.opencode/bin/codex") {
		t.Fatal("codex is looked for in OpenCode's directory")
	}
}

func TestAskAILaunchRunsTheLauncherAndRuntimeByCanonicalPathNeverAnAbScript(t *testing.T) {
	const me = 1000
	files, links := askAILaunchTree(me)
	resolve, look := files.resolver(links), askAILookPath(files, links)
	for _, c := range []struct {
		exe, runtime string
		command      []string
		binary       string
	}{
		{"/opt/agent-bus/bin/agent-bus-runner", "claude", []string{"/opt/agent-bus/bin/agent-bus", "launcher", "claude"},
			"/home/alice/.local/share/claude/versions/2/cl"},
		// A checkout runs launcher.ts with bun, even where a built agent-bus-ts sits beside it.
		{"/home/alice/src/ab/src/agent-bus-runner", "codex", []string{"/home/alice/.bun/bin/bun", "/home/alice/src/ab/src/launchers/launcher.ts", "codex"},
			"/usr/lib/node_modules/codex/bin/codex.js"},
	} {
		got, err := askAILaunchFor(c.exe, c.runtime, "/home/alice", me, look, resolve, files.stat, nativeHead)
		if err != nil {
			t.Fatalf("%s %s: %v", c.exe, c.runtime, err)
		}
		if !slices.Equal(got.command, c.command) || got.runtime != c.binary {
			t.Fatalf("%s %s = %q running %q; want %q running %q", c.exe, c.runtime, got.command, got.runtime, c.command, c.binary)
		}
		for _, arg := range got.command {
			if strings.Contains(arg, "/launchers/ab-") {
				t.Fatalf("the launch runs an ab-* script: %q", got.command)
			}
		}
	}
	for _, c := range []struct {
		name, exe, runtime, want string
		files                    fakeDirs
		hidden                   string // a program the runner's lookup does not find
	}{
		{"a runtime another login owns", "/opt/agent-bus/bin/agent-bus-runner", "opencode",
			"Ask AI refuses OpenCode: /srv/bob/opencode is owned by uid 1001", nil, ""},
		{"no runtime", "/opt/agent-bus/bin/agent-bus-runner", "codex", "Install Codex (codex)", nil, "codex"},
		{"a runner under a directory another login can change", "/opt/agent-bus/bin/agent-bus-runner", "claude",
			"Ask AI refuses this runner's own installation: /opt/agent-bus is writable by group or others",
			fakeDirs{"/opt/agent-bus": {0, fs.ModeDir | 0o775}}, ""},
		{"a checkout's launcher another login can change", "/home/alice/src/ab/src/agent-bus-runner", "claude",
			"Ask AI refuses the agent-bus CLI: /home/alice/src/ab/src/agent-bus is writable by group or others",
			fakeDirs{"/home/alice/src/ab/src/agent-bus": {me, 0o775}}, ""},
		{"a checkout without bun", "/home/alice/src/ab/src/agent-bus-runner", "claude", "Install bun", nil, "bun"},
	} {
		tree := fakeDirs{}
		maps.Copy(tree, files)
		maps.Copy(tree, c.files)
		lookAt := askAILookPath(tree, links)
		if c.hidden != "" {
			lookAt = func(name string) (string, error) {
				if filepath.Base(name) == c.hidden {
					return "", fs.ErrNotExist
				}
				return askAILookPath(tree, links)(name)
			}
		}
		_, err := askAILaunchFor(c.exe, c.runtime, "/home/alice", me, lookAt, tree.resolver(links), tree.stat, nativeHead)
		var prerequisite *askai.Prerequisite
		if !errors.As(err, &prerequisite) || !strings.Contains(prerequisite.Hint, c.want) {
			t.Errorf("%s: %v, want a prerequisite naming %q", c.name, err, c.want)
		}
	}
}

func TestAskAILauncherForEachRuntime(t *testing.T) {
	const me = 1000
	files, links := askAILaunchTree(me)
	files["/srv/bob/opencode"] = files["/opt/agent-bus/bin/agent-bus-ts"]
	for _, own := range []string{"/opt/agent-bus/bin/agent-bus", "/home/alice/src/ab/src/agent-bus"} {
		files[own] = files["/opt/agent-bus/bin/agent-bus-ts"]
	}
	for _, runtime := range []askai.RuntimeChoice{askai.Claude, askai.Codex, askai.OpenCode} {
		for exe, want := range map[string][]string{
			"/opt/agent-bus/bin/agent-bus-runner":     {"/opt/agent-bus/bin/agent-bus-ts", "launcher", string(runtime)},
			"/home/alice/src/ab/src/agent-bus-runner": {"/home/alice/.bun/bin/bun", "/home/alice/src/ab/src/launchers/launcher.ts", string(runtime)},
		} {
			if runtime == askai.Claude || runtime == askai.OpenCode {
				want = []string{filepath.Join(filepath.Dir(exe), "agent-bus"), "launcher", string(runtime)}
			}
			got, err := askAILaunchFor(exe, string(runtime), "/home/alice", me, askAILookPath(files, links), files.resolver(links), files.stat, nativeHead)
			if err != nil || !slices.Equal(got.command, want) {
				t.Errorf("%s, %s: %q, %v, want %q", exe, runtime, got.command, err, want)
			}
		}
	}
}

// Every runtime in the tree is a native program unless a test says otherwise.
func nativeHead(string) ([]byte, error) { return []byte("\x7fELF\x02\x01"), nil }

func TestAskAILaunchRunsAScriptRuntimeUnderItsCheckedInterpreter(t *testing.T) {
	const me = 1000
	files, links := askAILaunchTree(me)
	maps.Copy(files, fakeDirs{
		"/usr/bin/node-22":  {0, 0o755},
		"/usr/bin/python3":  {0, 0o755},
		"/srv/bob/node":     {1001, 0o755},
		"/srv/open":         {0, fs.ModeDir | 0o777},
		"/srv/open/python3": {0, 0o755},
	})
	links = maps.Clone(links)
	links["/usr/bin/node"] = "/usr/bin/node-22"
	firsts := map[string]string{}
	head := func(path string) ([]byte, error) {
		if line, ok := firsts[path]; ok {
			return []byte(line + "\nrest of the script\n"), nil
		}
		return nativeHead(path)
	}
	launch := func(first, lookup string) (askAILaunch, error) {
		firsts["/usr/lib/node_modules/codex/bin/codex.js"] = first
		look := askAILookPath(files, links)
		if lookup != "" {
			look = func(name string) (string, error) {
				if name == "node" {
					return lookup, nil
				}
				return askAILookPath(files, links)(name)
			}
		}
		return askAILaunchFor("/opt/agent-bus/bin/agent-bus-runner", "codex", "/home/alice", me, look, files.resolver(links), files.stat, head)
	}
	for first, want := range map[string]string{
		"#!/usr/bin/env node": "/usr/bin/node-22",
		"#! /usr/bin/python3": "/usr/bin/python3",
	} {
		got, err := launch(first, "")
		if err != nil || got.interpreter != want || got.runtime != "/usr/lib/node_modules/codex/bin/codex.js" {
			t.Errorf("%s: %+v, %v; want interpreter %s", first, got, err, want)
		}
	}
	for _, c := range []struct{ first, lookup, want string }{
		{"#!/usr/bin/env node", "/srv/bob/node", "/srv/bob/node is owned by uid 1001"},
		{"#!/srv/open/python3", "", "/srv/open is writable by group or others"},
		{"#!/usr/bin/env -S node --no-warnings", "", "runs a script only under #!/absolute/path or #!/usr/bin/env NAME"},
		{"#!/usr/bin/python3 -u", "", "runs a script only under"},
		{"#!python3", "", "runs a script only under"},
		// env with no name would run env itself.
		{"#!/usr/bin/env", "", "runs a script only under #!/absolute/path or #!/usr/bin/env NAME"},
		{"#!/usr/bin/env ", "", "runs a script only under"},
		{"#!/usr/bin/env node", "node", "node is not on an absolute PATH directory"},
	} {
		_, err := launch(c.first, c.lookup)
		var prerequisite *askai.Prerequisite
		if !errors.As(err, &prerequisite) || !strings.Contains(prerequisite.Hint, "Ask AI refuses Codex's interpreter") ||
			!strings.Contains(prerequisite.Hint, c.want) {
			t.Errorf("%s: %v, want a refusal naming %q", c.first, err, c.want)
		}
	}
	// A first line longer than the runner reads names no interpreter.
	endless := []byte("#!/usr/bin/" + strings.Repeat("x", askai.ProgramHeadSize))[:askai.ProgramHeadSize]
	if _, err := askAILaunchFor("/opt/agent-bus/bin/agent-bus-runner", "codex", "/home/alice", me, askAILookPath(files, links), files.resolver(links), files.stat,
		func(path string) ([]byte, error) {
			if path == "/usr/lib/node_modules/codex/bin/codex.js" {
				return endless, nil
			}
			return nativeHead(path)
		}); err == nil || !strings.Contains(err.Error(), "too long") {
		t.Errorf("an endless first line = %v", err)
	}
	// The launch names the interpreter beside the runtime; an inherited one never reaches it.
	got, err := launch("#!/usr/bin/env node", "")
	if err != nil {
		t.Fatal(err)
	}
	opts := askAILauncherOptions(t.Context(), got, "codex", []string{"CODEX_INTERPRETER=/srv/bob/node"}, "/home/alice", "alice", "/run/b.sock", "/usr/bin/tmux", "/opt/agent-bus/bin/agent-bus")
	if !slices.Contains(opts.Env, "CODEX_INTERPRETER=/usr/bin/node-22") || !slices.Contains(opts.Env, "CODEX_BIN=/usr/lib/node_modules/codex/bin/codex.js") ||
		slices.Contains(opts.Env, "CODEX_INTERPRETER=/srv/bob/node") {
		t.Fatalf("launch environment %q", opts.Env)
	}
}

func TestAskAILauncherGetsThePersonsEnvironmentWithoutTheRunnersCredential(t *testing.T) {
	environ := []string{
		"PATH=/home/alice/bin:/srv/shared/bin:/usr/bin", "HOME=/elsewhere", "USER=other", "AGENT_BUS_TOKEN=runner-secret",
		"AGENT_BUS_ADDR=/run/agent-bus/bus.sock", "ASK_AI_PROPOSAL_AUTH=Bearer stale", "NOTIFY_SOCKET=/run/systemd/notify", "INVOCATION_ID=x",
		"CLAUDE_BIN=/srv/other/claude", "OPENCODE_BIN=opencode", "KITTY_WINDOW_ID=3", "KONSOLE_DBUS_SERVICE=:1.2", "TMUX=/tmp/tmux-1000/default,1,0",
		"TMUX_PANE=%1", "XDG_RUNTIME_DIR=/run/user/1000", "CLAUDE_CONFIG_DIR=/home/alice/.claude-work", "LANG=en_US.UTF-8",
	}
	env := askAILauncherEnv(environ, "/home/alice", "alice", "linux")
	for _, gone := range []string{"AGENT_BUS_TOKEN", "AGENT_BUS_ADDR", "ASK_AI_PROPOSAL_AUTH", "NOTIFY_SOCKET", "INVOCATION_ID",
		"CLAUDE_BIN", "OPENCODE_BIN", "KITTY_WINDOW_ID", "KONSOLE_DBUS_SERVICE", "TMUX", "TMUX_PANE"} {
		if slices.ContainsFunc(env, func(kv string) bool { return strings.HasPrefix(kv, gone+"=") }) {
			t.Fatalf("%s reached the launcher: %q", gone, env)
		}
	}
	for _, kept := range []string{"XDG_RUNTIME_DIR=/run/user/1000", "CLAUDE_CONFIG_DIR=/home/alice/.claude-work", "LANG=en_US.UTF-8",
		"HOME=/home/alice", "USER=alice", "LOGNAME=alice", "TERM=xterm-256color", "PATH=/usr/bin:/bin"} {
		if !slices.Contains(env, kept) {
			t.Fatalf("%s missing from the launcher environment %q", kept, env)
		}
	}
	if paths := slices.DeleteFunc(slices.Clone(env), func(kv string) bool { return !strings.HasPrefix(kv, "PATH=") }); len(paths) != 1 {
		t.Fatalf("the launcher environment has PATH %q", paths)
	}
	if darwin := askAILauncherEnv(environ, "/Users/alice", "alice", "darwin"); !slices.Contains(darwin, "PATH=/usr/bin:/bin:/usr/sbin:/sbin") {
		t.Fatalf("macOS launcher environment %q", darwin)
	}
}

// A short private base in the checkout's tmp/: a test's own temporary
// directory can make the bridge path longer than a Unix socket allows.
func shortAskAIBase(t *testing.T) string {
	t.Helper()
	root, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		if info, err := os.Stat(filepath.Join(root, ".git")); err == nil && info.IsDir() {
			break
		}
		if parent := filepath.Dir(root); parent != root {
			root = parent
			continue
		}
		t.Fatal("could not find the checkout for the bridge's scratch directory")
	}
	if err := os.MkdirAll(filepath.Join(root, "tmp"), 0700); err != nil {
		t.Fatal(err)
	}
	dir, err := os.MkdirTemp(filepath.Join(root, "tmp"), "aai-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	base, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	return base
}

type fakeLauncherProcess struct {
	done     chan struct{}
	once     sync.Once
	closed   atomic.Bool
	closeErr error // a server that did not stop
}

func (p *fakeLauncherProcess) Done() <-chan struct{} { return p.done }
func (p *fakeLauncherProcess) Socket() string        { return "" }
func (p *fakeLauncherProcess) Close() error {
	p.once.Do(func() { p.closed.Store(true); close(p.done) })
	return p.closeErr
}

// A channel's end of the bridge: dial, say ready, and report whether the runner kept it.
func dialBridge(t *testing.T, path string) (net.Conn, *bufio.Reader) {
	t.Helper()
	conn, err := net.Dial("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
	t.Cleanup(func() { conn.Close() })
	return conn, bufio.NewReader(conn)
}

func sayReady(t *testing.T, conn net.Conn) {
	t.Helper()
	if err := json.NewEncoder(conn).Encode(map[string]string{"kind": "ready"}); err != nil {
		t.Fatal(err)
	}
}

// refused: the runner closed the connection. A connection it kept only times out.
func refused(r *bufio.Reader) bool {
	_, err := r.ReadByte()
	var timeout net.Error
	return err != nil && !(errors.As(err, &timeout) && timeout.Timeout())
}

func waitAskAIState(t *testing.T, c *askai.Controller, want string) {
	t.Helper()
	for deadline := time.Now().Add(3 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		got := c.Dispatch(context.Background(), askai.Request{Action: askai.Status})
		if got.State == want {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("Ask AI state = %+v, want %q", got, want)
		}
	}
}

func TestAskAILauncherBridgeKeepsOneConnectionLive(t *testing.T) {
	base := shortAskAIBase(t)
	uid := os.Geteuid()
	place := askAIPlace{base: base, job: "ch-", bridge: "c.sock", tmux: "/nonexistent/tmux"}
	var got askaiexec.LauncherOptions
	proc := &fakeLauncherProcess{done: make(chan struct{})}
	launch := func(_ context.Context, opts askaiexec.LauncherOptions) (askAIProcess, error) {
		got = opts
		go func() {
			conn, err := net.Dial("unix", opts.BridgeSocket)
			if err == nil {
				_ = json.NewEncoder(conn).Encode(map[string]string{"kind": "ready"})
				<-proc.done
				conn.Close()
			}
		}()
		return proc, nil
	}
	peer := func(*net.UnixConn) (int, error) { return uid, nil }
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var started *askai.Session
	controller := testAskAIController(ctx, time.Hour, func(ctx context.Context) (*askai.Session, error) {
		s, err := launchLauncherAskAI(ctx, uid, place, "claude", askaiexec.LauncherOptions{Command: []string{"/opt/agent-bus-ts", "launcher", "claude"}, Env: []string{"CLAUDE_BIN=/opt/claude/claude"}, WorkDir: base}, launch, peer, signedIn)
		started = s
		return s, err
	}, nil)
	defer controller.Close()
	controller.Dispatch(ctx, askai.Request{Action: askai.Open})
	waitAskAIState(t, controller, askai.Ready)
	if started == nil || got.SessionID == "" || !strings.HasPrefix(got.BridgeSocket, base+"/") || got.WorkDir != base {
		t.Fatalf("launcher options = %+v", got)
	}

	// While the launcher's connection is live, a second of the person's own is
	// refused: the runner closes it, and the test only reads it.
	if _, secondRows := dialBridge(t, got.BridgeSocket); !refused(secondRows) {
		t.Fatal("a second connection was served while one is live")
	}
	waitAskAIState(t, controller, askai.Ready)
	if proc.closed.Load() {
		t.Fatal("the launcher was stopped by a refused connection")
	}
	controller.Close()
	if !proc.closed.Load() {
		t.Fatal("closing the session left the launcher running")
	}
	// The bridge is closed with the session: its accept loop ends, so the session does.
	select {
	case <-started.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("the session's bridge kept accepting after the session closed")
	}
	if _, err := os.Stat(filepath.Dir(got.BridgeSocket)); !os.IsNotExist(err) {
		t.Fatalf("the bridge directory outlived the session: %v", err)
	}
}

func TestAskAILauncherBridgeChecksEveryConnectionAndTakesTheChannelBack(t *testing.T) {
	base := shortAskAIBase(t)
	uid := os.Geteuid()
	place := askAIPlace{base: base, job: "ch-", bridge: "c.sock", tmux: "/nonexistent/tmux"}
	proc := &fakeLauncherProcess{done: make(chan struct{})}
	first := make(chan net.Conn, 1)
	var bridge string
	// Peers in the order they connect: the launcher, another login, the person's restarted channel.
	var order atomic.Int32
	peers := []int{uid, uid + 1, uid}
	peer := func(*net.UnixConn) (int, error) {
		if n := int(order.Add(1)) - 1; n < len(peers) {
			return peers[n], nil
		}
		return uid, nil
	}
	launch := func(_ context.Context, opts askaiexec.LauncherOptions) (askAIProcess, error) {
		bridge = opts.BridgeSocket
		go func() {
			conn, err := net.Dial("unix", opts.BridgeSocket)
			if err == nil {
				_ = json.NewEncoder(conn).Encode(map[string]string{"kind": "ready"})
				first <- conn
			}
		}()
		return proc, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	controller := testAskAIController(ctx, time.Hour, func(ctx context.Context) (*askai.Session, error) {
		return launchLauncherAskAI(ctx, uid, place, "codex", askaiexec.LauncherOptions{Command: []string{"/opt/agent-bus-ts", "launcher", "codex"}, WorkDir: base}, launch, peer, signedIn)
	}, nil)
	defer controller.Close()
	controller.Dispatch(ctx, askai.Request{Action: askai.Open})
	waitAskAIState(t, controller, askai.Ready)
	// The channel process restarts: its connection ends and a new one comes.
	(<-first).Close()
	waitAskAIState(t, controller, askai.Starting)
	// Every connection is checked: another login's is refused even with none live.
	if _, foreignRows := dialBridge(t, bridge); !refused(foreignRows) {
		t.Fatal("a connection from another login was served")
	}
	again, rows := dialBridge(t, bridge)
	sayReady(t, again)
	waitAskAIState(t, controller, askai.Ready)
	_ = again.SetReadDeadline(time.Now().Add(100 * time.Millisecond))
	if _, err := rows.ReadByte(); err == nil || !strings.Contains(err.Error(), "timeout") {
		t.Fatalf("the reconnected channel was closed: %v", err)
	}
}

// Every start has its own post socket, for the person alone, and it ends with
// the session: a client left over from one session cannot post in the next.
func TestAskAIPostSocketIsTheSessionsOwnAndThePersonsOnly(t *testing.T) {
	base, uid := shortAskAIBase(t), os.Geteuid()
	place := askAIPlace{base: base, job: "ch-", bridge: "c.sock", tmux: "/nonexistent/tmux"}
	jobs, err := askai.OpenJobs(t.TempDir(), "alice")
	if err != nil {
		t.Fatal(err)
	}
	var foreign atomic.Bool
	peer := func(*net.UnixConn) (int, error) {
		if foreign.Load() {
			return uid + 1, nil
		}
		return uid, nil
	}
	sockets := make(chan string, 2)
	launch := func(_ context.Context, opts askaiexec.LauncherOptions) (askAIProcess, error) {
		sockets <- opts.PostSocket
		go func() {
			if conn, err := net.Dial("unix", opts.BridgeSocket); err == nil {
				_ = json.NewEncoder(conn).Encode(map[string]string{"kind": "ready"})
				t.Cleanup(func() { conn.Close() })
			}
		}()
		return &fakeLauncherProcess{done: make(chan struct{})}, nil
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	controller := testAskAIController(ctx, time.Hour, func(ctx context.Context) (*askai.Session, error) {
		return launchLauncherAskAI(ctx, uid, place, "codex", askaiexec.LauncherOptions{Command: []string{"/opt/agent-bus-ts", "launcher", "codex"}, WorkDir: base}, launch, peer, signedIn)
	}, jobs)
	defer controller.Close()
	post := func(path, text string) string {
		conn, rows := dialBridge(t, path)
		defer conn.Close()
		_ = json.NewEncoder(conn).Encode(map[string]string{"text": text})
		line, _ := rows.ReadString('\n')
		return strings.TrimSpace(line)
	}
	texts := func() (out []string) {
		if posts := controller.Dispatch(ctx, askai.Request{Action: askai.History}).Posts; posts != nil {
			for _, p := range *posts {
				out = append(out, p.Text)
			}
		}
		return out
	}

	controller.Dispatch(ctx, askai.Request{Action: askai.Open})
	waitAskAIState(t, controller, askai.Ready)
	first := <-sockets
	socket, err := os.Stat(first)
	if err != nil || socket.Mode().Perm() != 0600 {
		t.Fatalf("post socket: %v %v", socket, err)
	}
	if dir, err := os.Stat(filepath.Dir(first)); err != nil || dir.Mode().Perm() != 0700 {
		t.Fatalf("its directory: %v %v", dir, err)
	}
	if got := post(first, "mine"); got != "{}" {
		t.Fatalf("the person's own post: %q", got)
	}
	foreign.Store(true)
	if got := post(first, "theirs"); got != "" {
		t.Fatalf("another login was answered: %q", got)
	}
	foreign.Store(false)

	controller.Dispatch(ctx, askai.Request{Action: askai.Stop})
	if _, err := net.Dial("unix", first); err == nil {
		t.Fatal("an ended session's post socket still answers")
	}
	if _, err := os.Stat(first); !os.IsNotExist(err) {
		t.Fatalf("an ended session's post socket is still there: %v", err)
	}
	controller.Dispatch(ctx, askai.Request{Action: askai.Open})
	waitAskAIState(t, controller, askai.Ready)
	second := <-sockets
	if second == first {
		t.Fatal("the next session reuses the post socket")
	}
	if got := post(second, "next"); got != "{}" {
		t.Fatalf("a post in the next session: %q", got)
	}
	if got := strings.Join(texts(), " "); got != "mine next" {
		t.Fatalf("kept posts: %q", got)
	}
}

// The runner's options say Retire only for Reset's start, as the controller marks it.
func TestAskAILauncherRetiresASurvivingServerOnlyOnReset(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	launch := askAILaunch{command: []string{"/opt/agent-bus/bin/agent-bus", "launcher", "claude"}, runtime: "/opt/claude/claude"}
	retire := make(chan askaiexec.LauncherOptions, 2)
	controller := testAskAIController(ctx, askAILease, func(start context.Context) (*askai.Session, error) {
		retire <- askAILauncherOptions(start, launch, "claude", nil, "/home/alice", "alice", "/run/user-alice.sock", "/usr/bin/tmux", "/opt/agent-bus/bin/agent-bus")
		return nil, &askai.Prerequisite{Hint: askaiexec.ErrSessionRunning.Error()}
	}, nil)
	defer controller.Close()
	for _, c := range []struct {
		action string
		want   bool
	}{{askai.Open, false}, {askai.Reset, true}} {
		controller.Dispatch(ctx, askai.Request{Action: c.action})
		select {
		case opts := <-retire:
			if opts.Retire != c.want || !slices.Contains(opts.Env, "CLAUDE_BIN=/opt/claude/claude") || !slices.Equal(opts.Command, launch.command) {
				t.Fatalf("%s handed the launch %+v, want Retire %v", c.action, opts, c.want)
			}
		case <-ctx.Done():
			t.Fatalf("%s never started", c.action)
		}
		waitAskAIState(t, controller, askai.Failed)
	}
}

// The runner's stop passes the launcher's stop error on, so the person is told
// the session may still be running.
func TestAskAILauncherStopSaysWhenTheServerDidNotStop(t *testing.T) {
	base := shortAskAIBase(t)
	uid := os.Geteuid()
	place := askAIPlace{base: base, job: "st-", bridge: "c.sock", tmux: "/nonexistent/tmux"}
	proc := &fakeLauncherProcess{done: make(chan struct{}), closeErr: errors.New("kill-server refused")}
	launch := func(_ context.Context, opts askaiexec.LauncherOptions) (askAIProcess, error) {
		go func() {
			if conn, err := net.Dial("unix", opts.BridgeSocket); err == nil {
				_ = json.NewEncoder(conn).Encode(map[string]string{"kind": "ready"})
				<-proc.done
				conn.Close()
			}
		}()
		return proc, nil
	}
	peer := func(*net.UnixConn) (int, error) { return uid, nil }
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	controller := testAskAIController(ctx, time.Hour, func(ctx context.Context) (*askai.Session, error) {
		return launchLauncherAskAI(ctx, uid, place, "claude", askaiexec.LauncherOptions{Command: []string{"/opt/agent-bus-ts", "launcher", "claude"}, Env: []string{"CLAUDE_BIN=/opt/claude/claude"}, WorkDir: base}, launch, peer, signedIn)
	}, nil)
	defer controller.Close()
	controller.Dispatch(ctx, askai.Request{Action: askai.Open})
	waitAskAIState(t, controller, askai.Ready)
	if got := controller.Dispatch(ctx, askai.Request{Action: askai.Stop}); !proc.closed.Load() || !strings.Contains(got.Message, "did not stop cleanly") {
		t.Fatalf("stop over a server that did not stop = %+v", got)
	}
}

// J181: a channel that connects but never says ready (its MCP server could
// not start) leaves the session starting; at the first-ready deadline the
// panel and status say it failed, why, and Start again, and the launcher the
// runner started is stopped.
func TestAskAILauncherSessionThatNeverGetsReadyFailsAndIsStopped(t *testing.T) {
	defer func(was time.Duration) { askAILauncherReady = was }(askAILauncherReady)
	askAILauncherReady = 300 * time.Millisecond
	base := shortAskAIBase(t)
	uid := os.Geteuid()
	place := askAIPlace{base: base, job: "nr-", bridge: "c.sock", tmux: "/nonexistent/tmux"}
	proc := &fakeLauncherProcess{done: make(chan struct{})}
	launch := func(_ context.Context, opts askaiexec.LauncherOptions) (askAIProcess, error) {
		go func() {
			if conn, err := net.Dial("unix", opts.BridgeSocket); err == nil {
				<-proc.done // connected, and silent until stopped
				conn.Close()
			}
		}()
		return proc, nil
	}
	peer := func(*net.UnixConn) (int, error) { return uid, nil }
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	controller := testAskAIController(ctx, time.Hour, func(ctx context.Context) (*askai.Session, error) {
		return launchLauncherAskAI(ctx, uid, place, "claude", askaiexec.LauncherOptions{Command: []string{"/opt/agent-bus-ts", "launcher", "claude"}, Env: []string{"CLAUDE_BIN=/opt/claude/claude"}, WorkDir: base}, launch, peer, signedIn)
	}, nil)
	defer controller.Close()
	controller.Dispatch(ctx, askai.Request{Action: askai.Open})
	waitAskAIState(t, controller, askai.Starting)
	waitAskAIState(t, controller, askai.Failed)
	got := controller.Dispatch(ctx, askai.Request{Action: askai.Status})
	if !strings.Contains(got.Message, "connected but did not get ready") || !strings.Contains(got.Message, "attach -t ") || got.Runtime != "Claude Code" || !got.StartAgain {
		t.Fatalf("status of a session that never got ready = %+v", got)
	}
	// The stop follows the failure.
	select {
	case <-proc.done:
	case <-time.After(3 * time.Second):
		t.Fatal("the launcher of a session that never got ready was left running")
	}
}

// signedIn stands for a Claude that says the person is signed in.
func signedIn(context.Context, []string, []string, string) ([]byte, error) {
	return []byte(`{"loggedIn":true}`), nil
}

// A signed-out Claude is refused before the launch with the sign-in text, as
// Codex and OpenCode refuse over their bridge; the check runs the runtime the
// launch names, as the launch runs it.
func TestAskAIClaudeStartChecksTheSignInFirst(t *testing.T) {
	base := shortAskAIBase(t)
	calls := filepath.Join(base, "calls")
	claude := filepath.Join(base, "claude")
	write := func(answer string, code int) {
		t.Helper()
		script := fmt.Sprintf("#!/bin/sh\necho \"$PWD $*\" >> '%s'\necho '%s'\nexit %d\n", calls, answer, code)
		if err := os.WriteFile(claude, []byte(script), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	env := []string{"HOME=" + base, "PATH=/usr/bin:/bin", "CLAUDE_BIN=" + claude}
	ctx := t.Context()
	write(`{"loggedIn":true,"authMethod":"claude.ai"}`, 0)
	if err := askAIClaudeSignIn(ctx, env, base, askAIRunAs); err != nil {
		t.Fatalf("a signed-in Claude was refused: %v", err)
	}
	if got, _ := os.ReadFile(calls); strings.TrimSpace(string(got)) != base+" auth status --json" {
		t.Fatalf("the check ran %q", got)
	}
	for _, c := range []struct {
		name, answer string
		code         int
	}{
		{"signed out", `{"loggedIn":false,"authMethod":"none"}`, 1},
		{"signed out with a clean exit", `{"loggedIn":false}`, 0},
		{"an answer that is not the status", `Welcome`, 0},
		{"a failed check whatever it printed", `{"loggedIn":true}`, 1},
	} {
		write(c.answer, c.code)
		var prerequisite *askai.Prerequisite
		if err := askAIClaudeSignIn(ctx, env, base, askAIRunAs); !errors.As(err, &prerequisite) ||
			prerequisite.Hint != "Sign in to Claude: run `agent-bus cli` in a terminal on your runner host and finish signing in there; Ask AI goes on by itself." || prerequisite.Login != "Sign-in required" {
			t.Errorf("%s: %v", c.name, err)
		}
	}
	// A script runtime is asked through its checked interpreter.
	write(`{"loggedIn":true}`, 0)
	if err := os.Chmod(claude, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := askAIClaudeSignIn(ctx, append(slices.Clone(env), "CLAUDE_INTERPRETER=/bin/sh"), base, askAIRunAs); err != nil {
		t.Fatalf("a script Claude under its interpreter was refused: %v", err)
	}
	if err := askAIClaudeSignIn(ctx, []string{"HOME=" + base}, base, askAIRunAs); err == nil {
		t.Fatal("a launch that names no Claude passed the sign-in check")
	}

	// A check that does not answer in time ends on time, even when a child it
	// left keeps its output open, and says it was slow, not signed out.
	wait := askAISignInWait
	t.Cleanup(func() { askAISignInWait = wait })
	askAISignInWait = 100 * time.Millisecond
	if err := os.WriteFile(claude, []byte("#!/bin/sh\nsleep 5 &\nsleep 5\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(claude, 0o700); err != nil {
		t.Fatal(err)
	}
	began := time.Now()
	err := askAIClaudeSignIn(ctx, env, base, askAIRunAs)
	if took := time.Since(began); took > time.Second {
		t.Errorf("a check that did not answer returned after %s", took)
	}
	var slow *askai.Prerequisite
	if !errors.As(err, &slow) || slow.Hint != "Claude's sign-in check did not answer in 100ms; try again, or run `agent-bus cli` in a terminal to see why." || slow.Login != "" {
		t.Errorf("a check that did not answer was refused with %#v", err)
	}
	// A check that exits at once but leaves a child holding its output is
	// as slow, not signed out.
	if err := os.WriteFile(claude, []byte("#!/bin/sh\nsleep 5 &\necho '{\"loggedIn\":false}'\nexit 0\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	askAISignInWait = 3 * time.Second
	began = time.Now()
	err = askAIClaudeSignIn(ctx, env, base, askAIRunAs)
	if took := time.Since(began); took > time.Second {
		t.Errorf("a check whose child held its output returned after %s", took)
	}
	if !errors.As(err, &slow) || slow.Hint != "Claude's sign-in check did not answer in 3s; try again, or run `agent-bus cli` in a terminal to see why." || slow.Login != "" {
		t.Errorf("a check whose child held its output was refused with %#v", err)
	}
	askAISignInWait = wait
	if got := askAISignInSlow(askAISignInWait); got != "Claude's sign-in check did not answer in 10s; try again, or run `agent-bus cli` in a terminal to see why." {
		t.Errorf("the slow check says %q", got)
	}

	// In the start: a signed-out Claude still starts, says where to sign in
	// while it waits for askAISignInWindow, and stays; Codex is not asked.
	write(`{"loggedIn":false}`, 1)
	if err := os.Chmod(claude, 0o700); err != nil {
		t.Fatal(err)
	}
	defer func(was time.Duration) { askAISignInWindow = was }(askAISignInWindow)
	askAISignInWindow = 300 * time.Millisecond
	launched := 0
	proc := &fakeLauncherProcess{done: make(chan struct{})}
	launch := func(context.Context, askaiexec.LauncherOptions) (askAIProcess, error) {
		launched++
		return proc, nil
	}
	place := askAIPlace{base: base, job: "si-", bridge: "c.sock", tmux: "/nonexistent/tmux"}
	peer := func(*net.UnixConn) (int, error) { return os.Geteuid(), nil }
	var note *askai.Prerequisite
	noted := askai.WithStartNote(ctx, func(p *askai.Prerequisite) { note = p })
	name := askai.SessionName("alice", "parf.us")
	_, err = launchLauncherAskAI(noted, os.Geteuid(), place, "claude", askaiexec.LauncherOptions{Env: env, WorkDir: base, TmuxSession: name}, launch, peer, askAIRunAs)
	if launched != 1 || note == nil || note.Login != askai.SignInRequired ||
		!strings.HasPrefix(note.Hint, "Sign in to Claude: run `agent-bus cli` in a terminal on your runner host and finish signing in there; Ask AI goes on by itself.") ||
		!strings.Contains(note.Hint, "'/nonexistent/tmux' -S ") || !strings.Contains(note.Hint, "attach -t '=#bus/ask-ai-alice@parf_us:'") || strings.Contains(note.Hint, "ab-claude") {
		t.Fatalf("a signed-out Claude start launched %d, noted %#v", launched, note)
	}
	if err == nil || !strings.Contains(err.Error(), "did not connect to Ask AI within 300ms") || proc.closed.Load() {
		t.Fatalf("a sign-in never finished = %v, session stopped %v", err, proc.closed.Load())
	}
	proc.Close()
	asked := false
	_, _ = launchLauncherAskAI(ctx, os.Geteuid(), place, "codex", askaiexec.LauncherOptions{Env: env, WorkDir: base}, launch, peer,
		func(context.Context, []string, []string, string) ([]byte, error) { asked = true; return nil, nil })
	if asked || launched != 2 {
		t.Fatalf("a Codex start asked Claude's sign-in (%v) or did not launch (%d)", asked, launched)
	}
}

// The fixed PATH holds no agent-bus, so the launch gets the CLI beside the
// runner, resolved through the installed link and checked like any program.
func TestAskAIHandsTheLauncherTheCheckedCLIBesideTheRunner(t *testing.T) {
	const me = 1000
	files := fakeDirs{
		"/srv/ab/src/agent-bus-runner":    {0, 0o755},
		"/srv/ab/src/agent-bus":           {0, 0o755},
		"/usr/local/bin/agent-bus-runner": {0, 0o755},
	}
	links := map[string]string{"/usr/local/bin/agent-bus-runner": "/srv/ab/src/agent-bus-runner"}
	cli, err := askAICLIFor("/usr/local/bin/agent-bus-runner", me, files.resolver(links), files.stat)
	if err != nil || cli != "/srv/ab/src/agent-bus" {
		t.Fatalf("got %q, %v; want the CLI beside the runner", cli, err)
	}
	opts := askAILauncherOptions(t.Context(), askAILaunch{runtime: "/usr/bin/claude"}, "claude", nil, "/home/alice", "alice", "/run/b.sock", "/usr/bin/tmux", cli)
	if !slices.Contains(opts.Env, "ASK_AI_CLI=/srv/ab/src/agent-bus") || !slices.Contains(opts.Env, "PATH=/usr/bin:/bin") {
		t.Fatalf("launch environment %q", opts.Env)
	}
	for name, change := range map[string]fakeDirs{
		"missing":          {"/srv/ab/src/agent-bus": {-1, 0}},
		"another's":        {"/srv/ab/src/agent-bus": {1001, 0o755}},
		"group-writable":   {"/srv/ab/src/agent-bus": {0, 0o775}},
		"unsafe directory": {"/srv/ab/src": {1001, fs.ModeDir | 0o755}},
	} {
		tree := maps.Clone(files)
		for k, v := range change {
			if v.owner == -1 {
				delete(tree, k)
			} else {
				tree[k] = v
			}
		}
		_, err := askAICLIFor("/usr/local/bin/agent-bus-runner", me, tree.resolver(links), tree.stat)
		var refusal *askai.Prerequisite
		if !errors.As(err, &refusal) || !strings.HasPrefix(refusal.Hint, "Ask AI refuses the agent-bus CLI: ") {
			t.Errorf("%s CLI: %v, want the CLI refused", name, err)
		}
	}
}
