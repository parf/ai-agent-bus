package launcher

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// Without the light client there is no start: the plugin has to know it.
func TestALightSessionNeedsItsPlugin(t *testing.T) {
	const good = `if [ \"$AGENT_BUS_FACE\" = light ]; then exec agent-bus connector; fi`
	for _, c := range []struct{ what, known, installed, manifest, want string }{
		{"all there", "source", "x", good, ""},
		{"no marketplace", "", "x", good, "is not installed in"},
		{"not installed", "source", "", good, "is not installed in"},
		{"an old plugin", "source", "x", "exec bun", "does not know the light client"},
	} {
		dir := t.TempDir()
		if c.known != "" {
			write(t, filepath.Join(dir, "plugins/known_marketplaces.json"), `{"agent-bus-local":{"source":{"source":"directory","path":"`+filepath.Join(dir, c.known)+`"}}}`)
		}
		entries := ""
		if c.installed != "" {
			entries = "{}"
		}
		write(t, filepath.Join(dir, "plugins/installed_plugins.json"), `{"plugins":{"agent-bus@agent-bus-local":[`+entries+`]}}`)
		write(t, filepath.Join(dir, "source/plugin/.claude-plugin/plugin.json"), c.manifest)
		err := LightPlugin(dir)
		if c.want == "" && err != nil || c.want != "" && !strings.Contains(said(err), c.want) {
			t.Errorf("%s: %v, want %q", c.what, err, c.want)
		}
	}
}

// The agent-bus on PATH is the session's bus tools. An old one would lose what the
// bus gives to a runtime without a channel, and nobody would notice.
func TestASessionNeedsAnAgentBusThatServesIt(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ what, runtime, version, hands, want string }{
		{"the same", "claude", "1.2.3", "exit 1", ""},
		{"a later one", "claude", "1.10.0", "exit 1", ""},
		{"an older one", "claude", "1.2.2", "echo yes", "is not of version 1.2.3 or later; AB_LAUNCHER=old ab-claude starts without it"},
		{"one without a version", "claude", "what", "echo yes", "is not of version 1.2.3 or later; AB_LAUNCHER=old ab-claude starts without it"},
		{"none", "agy", "", "", "there is no agent-bus on PATH; AB_LAUNCHER=old ab-agy starts without it"},
		{"one that hands messages over", "codex", "1.2.3", "echo yes", ""},
		{"an older one that says it does", "codex", "1.2.2", "echo yes", "is not of version 1.2.3 or later; AB_LAUNCHER=old ab-codex starts without it"},
		{"one that knows nothing of it", "codex", "1.2.3", "echo yes; exit 1", "cannot hand messages to this launcher; AB_LAUNCHER=old ab-codex starts without it"},
		{"one that starts as a connector", "opencode", "1.2.3", "exit 0", "cannot hand messages to this launcher; AB_LAUNCHER=old ab-opencode starts without it"},
	} {
		dir := t.TempDir()
		if c.version != "" {
			script := "#!/bin/sh\n[ \"$*\" = 'connector --hands-over' ] && { " + c.hands + "; exit; }\n[ \"$*\" = --version ] && echo " + c.version + " && echo build_info: x\n"
			if err := writeProgram(filepath.Join(dir, "agent-bus"), script); err != nil {
				t.Fatal(err)
			}
		}
		err := busProgram(t.Context(), []string{"PATH=" + dir + ":/usr/bin:/bin"}, c.runtime, "1.2.3")
		if c.want == "" && err != nil || c.want != "" && !strings.HasSuffix(said(err), c.want) {
			t.Errorf("%s: %v, want %q", c.what, err, c.want)
		}
	}
}

// writeProgram writes a program that a test starts. Without the lock a program that
// another test starts meanwhile has the file open too, and then it is "text file busy".
func writeProgram(path, script string) error {
	syscall.ForkLock.RLock()
	defer syscall.ForkLock.RUnlock()
	return os.WriteFile(path, []byte(script), 0o700)
}

func TestASlowAgentBus(t *testing.T) {
	if programWait < 15*time.Second {
		t.Error("it has only", programWait)
	}
	defer func(was time.Duration) { programWait = was }(programWait)
	for _, c := range []struct {
		script, want string
		wait         time.Duration
	}{
		{"exec sleep 50", "agent-bus did not answer --version in 0.2s; AB_LAUNCHER=old ab-codex starts without it", 200 * time.Millisecond},
		{"[ $1 = --version ] && { echo 1.2.3; exit; }; exec sleep 50", "agent-bus did not answer connector --hands-over in 2s; AB_LAUNCHER=old ab-codex starts without it", 2 * time.Second},
	} {
		dir := t.TempDir()
		if err := writeProgram(filepath.Join(dir, "agent-bus"), "#!/bin/sh\n"+c.script+"\n"); err != nil {
			t.Fatal(err)
		}
		programWait = c.wait
		if err := busProgram(t.Context(), []string{"PATH=" + dir + ":/usr/bin:/bin"}, "codex", "1.2.3"); err == nil || !strings.HasSuffix(err.Error(), c.want) {
			t.Errorf("got %v, want %s", err, c.want)
		}
	}
}
