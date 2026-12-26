package launcher

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// home is a scratch Claude home, with the marketplace at known and the plugin when installed says so.
func claudeHome(t *testing.T, known string, installed bool) string {
	dir := t.TempDir()
	if known != "" {
		write(t, filepath.Join(dir, "plugins/known_marketplaces.json"), `{"agent-bus-local":{"source":{"source":"directory","path":"`+known+`"}}}`)
	}
	if installed {
		write(t, filepath.Join(dir, "plugins/installed_plugins.json"), `{"plugins":{"agent-bus@agent-bus-local":[{}]}}`)
	}
	return dir
}

func TestWhatAPluginCommandSaysAtItsEnd(t *testing.T) {
	for script, want := range map[string]string{
		"sleep 5 & exit 0": "", // the child keeps the output open
		"echo progress; printf '%0400d\\nthe reason\\n' 0 >&2; exit 3": "claude plugin install x failed: exit status 3: " + strings.Repeat("0", 289) + " the reason",
		"echo only here; exit 3": "claude plugin install x failed: exit status 3: only here",
	} {
		c := &Claude{program: []string{"/bin/sh", "-c", script}, cwd: t.TempDir()}
		if err := c.plugin(t.Context(), []string{"install", "x"}); said(err) != want {
			t.Errorf("%s: %v", script, err)
		}
	}
}

func TestWhichPluginStepsAStartNeeds(t *testing.T) {
	for _, c := range []struct {
		known     string
		installed bool
		source    string
		release   bool
		want      string
	}{
		{"", false, "/new", true, "marketplace add /new; install agent-bus@agent-bus-local --scope user"},
		{"", false, "/new", false, "marketplace add /new; install agent-bus@agent-bus-local --scope user"},
		{"/old", true, "/new", true, "uninstall agent-bus@agent-bus-local; marketplace remove agent-bus-local; marketplace add /new; install agent-bus@agent-bus-local --scope user"},
		{"/old", false, "/new", true, "marketplace remove agent-bus-local; marketplace add /new; install agent-bus@agent-bus-local --scope user"},
		{"/old", false, "/new", false, "install agent-bus@agent-bus-local --scope user"},
		{"/old", true, "/new", false, ""},
		{"/new", true, "/new", true, ""},
		{"/old", true, "", false, ""},
	} {
		steps, err := pluginSteps(claudeHome(t, c.known, c.installed), c.source, c.release)
		var got []string
		for _, step := range steps {
			got = append(got, strings.Join(step, " "))
		}
		if err != nil || strings.Join(got, "; ") != c.want {
			t.Errorf("%+v: %q, %v", c, got, err)
		}
	}
	for file, bad := range map[string]string{"known_marketplaces.json": `{"agent-bus-local":{}}`, "installed_plugins.json": `{"plugins":[]}`} {
		home := claudeHome(t, "", false)
		write(t, filepath.Join(home, "plugins", file), bad)
		if steps, err := pluginSteps(home, "/new", true); err == nil || steps != nil {
			t.Errorf("%s %s: %q, %v", file, bad, steps, err)
		}
	}
}

// fakeClaude is a program that keeps the plugin files as Claude does, says each step
// to home/steps and fails when home/fail names the step.
func fakeClaude(t *testing.T, home string) *Claude {
	program := filepath.Join(home, "claude")
	script := `#!/bin/sh
cd "$CLAUDE_CONFIG_DIR/plugins"; shift; echo "$*" >>../steps
[ "$(cat ../fail 2>/dev/null)" = "$1" ] && { echo "no luck" >&2; exit 1; }
sleep 0.05
case "$*" in
"marketplace add "*) echo '{"agent-bus-local":{"source":{"path":"'"$3"'"}}}' >known_marketplaces.json ;;
"marketplace remove "*) echo '{}' >known_marketplaces.json ;;
install*) echo '{"plugins":{"agent-bus@agent-bus-local":[{}]}}' >installed_plugins.json ;;
uninstall*) echo '{"plugins":{}}' >installed_plugins.json ;;
esac
`
	if err := writeProgram(program, script); err != nil {
		t.Fatal(err)
	}
	return &Claude{program: []string{program}, home: home, cwd: home, env: []string{"PATH=/usr/bin:/bin", "CLAUDE_CONFIG_DIR=" + home}}
}

func TestThePluginIsInstalledOnce(t *testing.T) {
	home := claudeHome(t, "/old", true)
	c := fakeClaude(t, home)
	var all sync.WaitGroup
	var mu sync.Mutex
	var told []string
	for range 4 {
		all.Go(func() {
			if err := c.ensurePlugin(t.Context(), "/new", true, func(line string) { mu.Lock(); defer mu.Unlock(); told = append(told, line) }); err != nil {
				t.Error(err)
			}
		})
	}
	all.Wait()
	if steps := strings.Count(text(t, filepath.Join(home, "steps")), "\n"); steps != 4 || len(told) != 1 {
		t.Errorf("%d steps, and the person was told %q", steps, told)
	}
	if left, _ := filepath.Glob(filepath.Join(home, "plugins/.agent-bus*")); len(left) != 0 {
		t.Errorf("%q are left", left)
	}

	home = claudeHome(t, "/old", true)
	c = fakeClaude(t, home)
	write(t, filepath.Join(home, "fail"), "uninstall")
	if err := c.ensurePlugin(t.Context(), "/new", true, func(string) {}); err != nil {
		t.Errorf("what is to be removed is gone already: %v", err)
	}
	home = claudeHome(t, "", false)
	c = fakeClaude(t, home)
	write(t, filepath.Join(home, "fail"), "install")
	if err := c.ensurePlugin(t.Context(), "/new", true, func(string) {}); !strings.HasSuffix(said(err), "failed: exit status 1: no luck") {
		t.Errorf("a failed install: %v", err)
	}
}

func TestAPluginLockWhoseHolderHasExited(t *testing.T) {
	gone := exec.Command("true")
	if err := gone.Run(); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		what, text string
		taken      bool
	}{
		{"an exited one's", fmt.Sprintf("%d %s x", gone.Process.Pid, pluginSpace()), true},
		{"a running one's", fmt.Sprintf("%d %s x", os.Getpid(), pluginSpace()), false},
		{"one of another pid space", fmt.Sprintf("%d pid:[1] x", gone.Process.Pid), false},
		{"one just made", "", false},
	} {
		dir := t.TempDir()
		lock := filepath.Join(dir, ".agent-bus-plugin.lock")
		write(t, lock, c.text)
		ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
		unlock, err := lockPlugins(ctx, dir)
		cancel()
		if (err == nil) != c.taken {
			t.Errorf("%s: %v", c.what, err)
		}
		if unlock != nil {
			unlock()
		} else if text(t, lock) != c.text {
			t.Errorf("%s is changed", c.what)
		}
		if left, _ := os.ReadDir(dir); c.taken != (len(left) == 0) {
			t.Errorf("%s: %v are left", c.what, left)
		}
	}
}

func TestWhereThePluginComesFrom(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	program, link := filepath.Join(dir, "ours/ab-claude"), filepath.Join(dir, "ab-claude")
	write(t, program, "x")
	if err := os.Symlink(program, link); err != nil {
		t.Fatal(err)
	}
	if source, _ := PluginSource(link); source != "" {
		t.Errorf("none is there, but %s", source)
	}
	write(t, filepath.Join(dir, "ours/.claude-plugin/marketplace.json"), "{}")
	if source, release := PluginSource(link); source != filepath.Join(dir, "ours") || !release {
		t.Errorf("a release: %s, %v", source, release)
	}
	write(t, filepath.Join(dir, "ours/go.mod"), "x")
	if source, release := PluginSource(link); source != filepath.Join(dir, "ours") || release {
		t.Errorf("a checkout: %s, %v", source, release)
	}
}

// A new account's home is made, its session is Claude's of that home, and Claude is asked nothing.
func TestAnotherAccount(t *testing.T) {
	person := t.TempDir()
	fake := fakeClaude(t, person)
	source := t.TempDir()
	write(t, filepath.Join(source, ".claude-plugin/marketplace.json"), "{}")
	write(t, filepath.Join(source, "plugin/.claude-plugin/plugin.json"), "exec agent-bus connector")
	write(t, filepath.Join(source, "ab-claude"), "x")
	write(t, filepath.Join(person, ".claude3/.claude.json"), `{}`)
	claim := &Claim{Cwd: person, Runtime: "claude"}
	c, err := NewClaude(claim, fake.program, []string{"-3"}, []string{"PATH=/usr/bin:/bin"}, nil, person)
	if err != nil {
		t.Fatal(err)
	}
	var told []string
	if err := c.Ready(filepath.Join(source, "ab-claude"), func(line string) { told = append(told, line) })(t.Context()); err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(person, ".claude3")
	want := []string{Good("account 3: " + home), Good("trusted " + person + " in " + home + "/.claude.json"), Good("installed the agent-bus@agent-bus-local channel plugin in " + home)}
	if !slices.Equal(told, want) || claim.Account != 3 || !slices.Contains(c.env, "CLAUDE_CONFIG_DIR="+home) || !strings.HasPrefix(c.transcripts, home) {
		t.Errorf("%q\naccount %d, %q", told, claim.Account, c.env)
	}
	if !strings.Contains(text(t, filepath.Join(home, "settings.json")), `"skipAutoPermissionPrompt": true`) {
		t.Error("the auto-mode notice comes")
	}
	if _, err := os.Stat(filepath.Join(person, ".claude")); err == nil {
		t.Error("the first account's home was made")
	}
}

// A checkout's start leaves the account's plugin alone. One that is too old for the
// session ends the start, and the commands that it names bring the account to this one.
func TestAPluginThatIsTooOld(t *testing.T) {
	person := t.TempDir()
	home := filepath.Join(person, ".claude3")
	fake := fakeClaude(t, person)
	place := func(name, manifest string) string {
		dir := filepath.Join(person, name)
		write(t, filepath.Join(dir, ".claude-plugin/marketplace.json"), "{}")
		write(t, filepath.Join(dir, "plugin/.claude-plugin/plugin.json"), manifest)
		return dir
	}
	old, source := place("old", "exec bun"), place("it's new", "exec agent-bus connector")
	write(t, filepath.Join(source, "go.mod"), "x")
	write(t, filepath.Join(source, "agent-bus"), "x")
	write(t, filepath.Join(home, "plugins/known_marketplaces.json"), `{"agent-bus-local":{"source":{"path":"`+old+`"}}}`)
	write(t, filepath.Join(home, "plugins/installed_plugins.json"), `{"plugins":{"agent-bus@agent-bus-local":[{}]}}`)
	start := func() error {
		c, err := NewClaude(&Claim{Cwd: person, Runtime: "claude"}, fake.program, []string{"-3"}, []string{"PATH=/usr/bin:/bin"}, nil, person)
		if err != nil {
			t.Fatal(err)
		}
		return c.Ready(filepath.Join(source, "agent-bus"), func(string) {})(t.Context())
	}
	why, commands, _ := strings.Cut(said(start()), "; update it: ")
	if why != "the agent-bus plugin at "+old+"/plugin/.claude-plugin/plugin.json does not know the light client" {
		t.Error(why)
	}
	if _, err := os.Stat(filepath.Join(home, "steps")); err == nil {
		t.Error("the start changed the account's plugin")
	}
	cmd := exec.CommandContext(t.Context(), "/bin/sh", "-c", commands)
	cmd.Env = []string{"PATH=/usr/bin:/bin"}
	write(t, filepath.Join(home, "fail"), "uninstall") // it is gone already
	if text, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%s: %v: %s", commands, err, text)
	}
	if err := start(); err != nil {
		t.Errorf("after %s: %v", commands, err)
	}
}
