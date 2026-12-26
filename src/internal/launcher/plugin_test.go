package launcher

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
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

// The agent-bus on PATH is the session's bus tools, for a launcher that has none itself.
// An old one would lose what the bus gives to a runtime without a channel, and nobody
// would notice.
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
		_, _, err := busTools(t.Context(), []string{"PATH=" + dir + ":/usr/bin:/bin"}, c.runtime, "1.2.3", t.TempDir(), func(string) {})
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
	dir := t.TempDir()
	try := func(ctx context.Context, script, want string) {
		t.Helper()
		if err := writeProgram(filepath.Join(dir, "agent-bus"), "#!/bin/sh\n"+script+"\n"); err != nil {
			t.Fatal(err)
		}
		if _, _, err := busTools(ctx, []string{"PATH=" + dir + ":/usr/bin:/bin"}, "codex", "1.2.3", t.TempDir(), func(string) {}); err == nil || !strings.HasSuffix(err.Error(), want+"; AB_LAUNCHER=old ab-codex starts without it") {
			t.Errorf("got %v, want %s", err, want)
		}
	}
	programWait = 200 * time.Millisecond
	try(t.Context(), "exec sleep 50", "agent-bus did not answer --version in 0.2s")

	// However slow the host is, the second question is asked before the time is over.
	programWait = time.Minute
	ctx, over := context.WithCancel(t.Context())
	defer over()
	asked := filepath.Join(dir, "asked")
	go func() {
		for ctx.Err() == nil {
			if _, err := os.Stat(asked); err == nil {
				over()
			}
			time.Sleep(10 * time.Millisecond)
		}
	}()
	try(ctx, "[ $1 = --version ] && { echo 1.2.3; exit; }; >'"+asked+"'; exec sleep 50", "agent-bus did not answer connector --hands-over in "+spoken(programWait))
}

// Whatever agent-bus is on PATH, a session has one that serves it: this launcher's own
// steps in, by its place and by its name, and only when it has to.
func TestTheLaunchersOwnAgentBus(t *testing.T) {
	defer func(was func() string, wait, slow time.Duration) {
		ownProgram, programWait, programSlow = was, wait, slow
	}(ownProgram, programWait, programSlow)
	const good = "[ \"$*\" = 'connector --hands-over' ] && echo yes || echo 1.2.3"
	place := filepath.Join(t.TempDir(), "a place")
	if err := os.Mkdir(place, 0o700); err != nil {
		t.Fatal(err)
	}
	own := filepath.Join(place, "agent-bus")
	write := func(file, script string) {
		t.Helper()
		if err := writeProgram(file+".new", "#!/bin/sh\n"+script+"\n"); err != nil {
			t.Fatal(err)
		} else if err := os.Rename(file+".new", file); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct {
		what, there, own string
		wait             time.Duration
		used             string // "own", "there" or an error's end
		said             []string
	}{
		{"a good one", good, "exit 1", time.Minute, "there", nil},
		{"none", "", good, time.Minute, "own", nil},
		{"an old one", "echo 1.2.2", good, time.Minute, "own", []string{"/agent-bus is not of version 1.2.3 or later; this session uses " + own}},
		{"one that hands nothing over", "echo 1.2.3", good, time.Minute, "own", []string{"/agent-bus cannot hand messages to this launcher; this session uses " + own}},
		{"one that hangs", "exec sleep 50", good, 2 * time.Second, "own", []string{"waiting up to 2s for ", "/agent-bus did not answer --version in 2s; this session uses " + own}},
		{"an own one that is old too", "", "echo 1.2.2", time.Minute, own + " is not of version 1.2.3 or later", nil},
	} {
		dir, run := t.TempDir(), t.TempDir()
		if c.there != "" {
			write(filepath.Join(dir, "agent-bus"), c.there)
		}
		write(own, c.own)
		ownProgram, programWait, programSlow = func() string { return own }, c.wait, c.wait/4
		if c.wait == time.Minute {
			programSlow = c.wait
		}
		var mu sync.Mutex
		var said []string
		was := dir + ":/usr/bin:/bin"
		program, path, err := busTools(t.Context(), []string{"PATH=" + was}, "codex", "1.2.3", run, func(line string) {
			mu.Lock()
			defer mu.Unlock()
			said = append(said, line)
		})
		mu.Lock()
		if len(said) != len(c.said) {
			t.Errorf("%s: it says %q", c.what, said)
		} else {
			for i, want := range c.said {
				if !strings.Contains(said[i], want) {
					t.Errorf("%s: it says %q, want %q", c.what, said[i], want)
				}
			}
		}
		mu.Unlock()
		switch c.used {
		case "there":
			if _, gone := os.Stat(filepath.Join(run, "bin")); err != nil || program != filepath.Join(dir, "agent-bus") || path != "" || gone == nil {
				t.Errorf("%s: %q, PATH %q, %v", c.what, program, path, err)
			}
		case "own":
			if err != nil || program != own || path != filepath.Join(run, "bin")+":"+was {
				t.Errorf("%s: %q, PATH %q, %v", c.what, program, path, err)
				continue
			}
			// By its name, as a plugin starts it, and also when a build has replaced it meanwhile.
			write(own, "echo the new build")
			cmd := exec.CommandContext(t.Context(), "/bin/sh", "-c", "exec agent-bus connector")
			cmd.Env = []string{"PATH=" + path}
			if text, err := cmd.CombinedOutput(); string(text) != "the new build\n" {
				t.Errorf("%s: the session's agent-bus says %q, %v", c.what, text, err)
			}
		default:
			if !strings.HasSuffix(fmt.Sprint(err), c.used) {
				t.Errorf("%s: %v, want %q", c.what, err, c.used)
			}
		}
	}
	write(own, good)
	if _, path, err := busTools(t.Context(), nil, "claude", "1.2.2", t.TempDir(), func(string) {}); err != nil || strings.Contains(path, ":") {
		t.Errorf("without a PATH: %q, %v", path, err)
	}
}

// A launcher that was started from such a session does not count on that session's folder.
func TestAnAgentBusOfAnOuterSession(t *testing.T) {
	defer func(was func() string) { ownProgram = was }(ownProgram)
	const good = "#!/bin/sh\n[ \"$*\" = 'connector --hands-over' ] && echo yes || echo 1.2.3\n"
	runs, there, own := t.TempDir(), t.TempDir(), filepath.Join(t.TempDir(), "agent-bus")
	outer, inner := filepath.Join(runs, "agy-1"), filepath.Join(runs, "agy-2")
	for _, dir := range []string{outer, inner} {
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	old := filepath.Join(there, "agent-bus")
	for file, script := range map[string]string{own: good, old: "#!/bin/sh\necho 1.0.0\n"} {
		if err := writeProgram(file, script); err != nil {
			t.Fatal(err)
		}
	}
	ownProgram = func() string { return own }
	rest := there + "::/usr/bin:/bin" // an empty entry stays too
	start := func(path, dir string) string {
		t.Helper()
		program, path, err := busTools(t.Context(), []string{"PATH=" + path}, "agy", "1.2.3", dir, func(string) {})
		if err != nil || program != own {
			t.Fatalf("%q, %v", program, err)
		}
		return path
	}
	path := start(start(rest, outer), inner)
	if err := os.RemoveAll(outer); err != nil {
		t.Fatal(err)
	}
	if found, err := lookIn([]string{"PATH=" + path}, "agent-bus"); path != inner+"/bin:"+rest || found != inner+"/bin/agent-bus" {
		t.Errorf("after the outer session: %q in %q, %v", found, path, err)
	}

	// The one on PATH has become good: it serves, and the folder is left out all the same.
	if err := os.Rename(own, old); err != nil {
		t.Fatal(err)
	}
	if program, path, err := busTools(t.Context(), []string{"PATH=" + inner + "/bin:" + rest}, "agy", "1.2.3", filepath.Join(runs, "agy-3"), func(string) {}); program != old || path != rest || err != nil {
		t.Errorf("a good one: %q, PATH %q, %v", program, path, err)
	}

	// A folder that PATH cannot name.
	if err := writeProgram(own, good); err != nil {
		t.Fatal(err)
	}
	if _, _, err := busTools(t.Context(), []string{"PATH=/usr/bin:/bin"}, "agy", "1.2.3", mkdir(t, filepath.Join(runs, "a:b")), func(string) {}); err == nil || !strings.Contains(err.Error(), "cannot stand in PATH") {
		t.Errorf("a colon in its place: %v", err)
	}
}

func mkdir(t *testing.T, dir string) string {
	t.Helper()
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	return dir
}
