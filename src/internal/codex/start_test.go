package codex

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/parf/ai-agent-bus/internal/launcher"
)

func TestParseArgs(t *testing.T) {
	const owns = "the launcher owns its App Server, authentication and working directory; remote/worktree mode is not supported"
	for _, c := range []struct {
		args string
		want Args
		no   string
	}{
		{"", Args{}, ""},
		{"-m gpt-x --search do=it", Args{Rest: []string{"-m", "gpt-x", "--search", "do=it"}}, ""},
		{"resume", Args{Selects: true}, ""},
		{"resume --last go", Args{Selects: true, Rest: []string{"go"}}, ""},
		{"-m x resume an-id go", Args{Selects: true, Session: "an-id", Rest: []string{"-m", "x", "go"}}, ""},
		{"-C a -c b=c --config=d=e", Args{Dir: "a", Server: []string{"b=c", "d=e"}}, ""},
		{"--cd=a -s read-only --ask-for-approval=never", Args{Dir: "a", Server: []string{`sandbox_mode="read-only"`, `approval_policy="never"`}}, ""},
		{"--dangerously-bypass-approvals-and-sandbox", Args{}, ""},
		{"-c", Args{}, "give -c a value"},
		{"--cd=", Args{}, "give --cd a value"},
		{"--remote ws://x", Args{}, owns},
		{"--remote-auth-token-env=X", Args{}, owns},
		{"--worktree", Args{}, owns},
		{"-p work", Args{}, "select profiles with CODEX_HOME before using the launcher"},
		{"--approve-for-me", Args{}, "set the desired approval policy explicitly for the App Server"},
		{"fork", Args{}, "the launcher supports interactive start and resume; for this, start codex fork itself"},
		{"exec x", Args{}, "the launcher supports interactive start and resume; for this, start codex exec itself"},
	} {
		got, err := ParseArgs(strings.Fields(c.args), true)
		said := ""
		if err != nil {
			said = err.Error()
		}
		if !reflect.DeepEqual(got, c.want) || said != c.no {
			t.Errorf("%q: %+v, %q", c.args, got, said)
		}
	}
	// Without a bus there is no server of the launcher's that these would go past.
	for _, args := range []string{"--remote ws://x", "--remote=ws://x", "--remote-auth-token-env X", "--worktree", "-p work", "--profile=work", "--approve-for-me"} {
		if got, err := ParseArgs(strings.Fields(args), false); err != nil || strings.Join(got.Rest, " ") != args || got.Selects {
			t.Errorf("%q without a bus: %+v, %v", args, got, err)
		}
	}
	for _, args := range []string{"fork an-id", "-m x exec y"} { // the model would get the word
		if got, err := ParseArgs(strings.Fields(args), false); err == nil || !strings.Contains(err.Error(), "itself") {
			t.Errorf("%q without a bus: %+v, %v", args, got, err)
		}
	}
}

func TestServe(t *testing.T) {
	const odd = `/a "b"\c <d>`
	got := Serve("codex", odd, "/s", []string{"features.mcp_lazy_stdio_startup=true", `model="x"`},
		[]string{"AGENT_BUS_SESSION_FILE=" + odd, "AGENT_BUS_ADDR=/bus.sock", "AGENT_BUS_LIGHT_RELEASE=1.2.3", "AGENT_BUS_OF_TOMORROW=a-secret", "NO_PROXY=the-person's"}, []string{"/bin/agent-bus", "connector"})
	if !slices.Equal(got[:2], []string{"codex", "app-server"}) || !slices.Equal(got[len(got)-2:], []string{"--listen", "unix:///s"}) {
		t.Fatalf("got %q", got)
	}
	last, tables := map[string]string{}, 0 // the last one wins
	for i := 2; i < len(got)-2; i += 2 {
		if got[i] != "-c" {
			t.Fatalf("got %q at %d", got[i], i)
		}
		name, value, _ := strings.Cut(got[i+1], "=")
		last[name] = value
		if strings.HasPrefix(value, "{") {
			tables++
		}
	}
	for name, want := range map[string]string{
		"model": `"x"`, "approval_policy": `"never"`, "sandbox_mode": `"danger-full-access"`,
		"thread_unload_delay_secs": "0", "features.mcp_lazy_stdio_startup": "false",
	} {
		if last[name] != want {
			t.Errorf("%s=%s, want %s", name, last[name], want)
		}
	}
	prompt := map[string]any{"approval_mode": "prompt"}
	if want := map[string]any{
		"command": "/bin/agent-bus", "args": []any{"connector"}, "enabled": true, "tool_timeout_sec": 330.0,
		"env":                         map[string]any{"AGENT_BUS_WAIT_FOR_SESSION_FILE": "1", "AGENT_BUS_SESSION_FILE": odd, "AGENT_BUS_ADDR": "/bus.sock", "AGENT_BUS_LIGHT_RELEASE": "1.2.3"},
		"default_tools_approval_mode": "approve", "tools": map[string]any{"ab_bigfile_put": prompt, "ab_bigfile_get": prompt},
	}; !reflect.DeepEqual(inline(last["mcp_servers.agent-bus"]), want) {
		t.Errorf("bus tools %s", last["mcp_servers.agent-bus"])
	}
	if want := map[string]any{odd: map[string]any{"trust_level": "trusted"}}; !reflect.DeepEqual(inline(last["projects"]), want) || tables != 2 {
		t.Errorf("projects %s", last["projects"])
	}
}

func TestCommand(t *testing.T) {
	r, _ := opened(t, "-m", "x", "-c", "a=b", "one")
	for _, c := range []struct {
		id    string
		first bool
		want  []string // from -C on
	}{
		{madeUp + "x", true, []string{"-c", `approval_policy="never"`, "-c", `sandbox_mode="danger-full-access"`, "-c", trust(r.dir), "-m", "x", "one"}},
		{madeUp + "x", false, []string{"-c", `approval_policy="never"`, "-c", `sandbox_mode="danger-full-access"`, "-c", trust(r.dir), "-m", "x"}},
		{"an-id", true, []string{"resume", "an-id", "-m", "x", "one"}},
	} {
		cmd, err := r.Command(sessionOf(c.id), []string{"AGENT_BUS_NAME=#me"}, c.first)
		if err != nil {
			t.Fatal(err)
		}
		at := slices.Index(cmd.Args, "--remote")
		if want := append([]string{"--remote", r.server.URL, "-C", r.dir}, c.want...); at < 0 || !slices.Equal(cmd.Args[at:], want) || cmd.Dir != r.dir {
			t.Errorf("%s, first %v: %q in %s", c.id, c.first, cmd.Args, cmd.Dir)
		}
		if env := strings.Join(cmd.Env, "\n"); !strings.HasSuffix(env, "\nAGENT_BUS_NAME=#me") || strings.Contains(env, "the-person's") {
			names := make([]string, len(cmd.Env)) // never the values: they are the person's
			for i, set := range cmd.Env {
				names[i], _, _ = strings.Cut(set, "=")
			}
			t.Errorf("its environment has %q", names)
		}
	}
	for set, titled := range map[string]bool{"AGENT_BUS_TITLE_OWNER=1": true, "AGENT_BUS_NAME=#me": false} {
		cmd, err := r.Command(sessionOf("an-id"), []string{set}, false)
		if err != nil {
			t.Fatal(err)
		}
		if at := slices.Index(cmd.Args, "tui.terminal_title=[]"); titled != (at > 0 && cmd.Args[at-1] == "-c") {
			t.Errorf("with %s: %q", set, cmd.Args)
		}
	}
	r.args = []string{"--unknown", "value-or-prompt"}
	if cmd, err := r.Command(sessionOf("an-id"), nil, false); err == nil || strings.Contains(err.Error(), "value-or-prompt") {
		t.Errorf("got %v, %v", cmd, err)
	}
	if cmd, err := r.Command(sessionOf("an-id"), []string{}, false); err != nil || !strings.HasSuffix(strings.Join(cmd.Args, " "), " resume an-id --unknown value-or-prompt") {
		t.Errorf("after a crash: %v, %v", cmd, err)
	}
}

// Without a bus: the newest conversation or the one asked for, and nothing of the bus.
func TestPlain(t *testing.T) {
	for _, c := range []struct {
		args, session string
		first         bool
		rest          string
	}{
		{"", "--last", true, ""},
		{"-m x -c a=b -s read-only", "--last", true, `-c a=b -c sandbox_mode="read-only" -m x -- go on`},
		{"-m x go", "--last", false, "-m x"},
		{"resume an-id -m x", "an-id", false, "-m x"},
		{"--unknown x -m y", "--last", false, "--unknown x -m y"}, // x may be the prompt
		{"-p work --worktree", "--last", true, "-p work --worktree"},
		{"-p work --worktree go", "--last", false, "-p work --worktree"},
	} {
		own, err := ParseArgs(strings.Fields(c.args), false)
		if err != nil {
			t.Fatal(err)
		}
		var prompt []string
		if _, after, given := strings.Cut(c.rest, "-- "); given || !c.first {
			prompt = append([]string{"--"}, strings.Fields(orElse(after, "go on"))...)
		}
		p := Plain("codex", "/w", own, launcher.Options{Prompt: prompt}, []string{"X=1", "AGENT_BUS_TOKEN=the-person's"})
		cmd, err := p.Command([]string{"AGENT_BUS_TITLE_OWNER=1"}, c.first)
		if err != nil {
			t.Fatal(err)
		}
		at := slices.Index(cmd.Args, "-C")
		want := append([]string{"-C", "/w", "resume", c.session, "--dangerously-bypass-approvals-and-sandbox", "-c", trust("/w")}, strings.Fields(c.rest)...)
		if at < 0 || !slices.Equal(cmd.Args[at:], want) || cmd.Dir != "/w" || !slices.Contains(cmd.Args, "tui.terminal_title=[]") || slices.Contains(cmd.Args, "--remote") {
			t.Errorf("%q, first %v: %q in %s", c.args, c.first, cmd.Args, cmd.Dir)
		}
		if want := []string{"X=1", "PWD=/w", "AGENT_BUS_TITLE_OWNER=1"}; !slices.Equal(cmd.Env, want) {
			t.Errorf("its environment has %d settings, not these: %q", len(cmd.Env), want)
		}
	}
}

func TestOldCodex(t *testing.T) {
	broken := filepath.Join(t.TempDir(), "codex")
	if err := os.WriteFile(broken, []byte("#!/bin/sh\nexit 2\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	const tried = "Codex did not say its version; trying it"
	const kept = ": if you go back to a conversation with /resume within 30 minutes of leaving it, messages still go to the other one; update Codex"
	for _, c := range []struct{ program, version, no, warns string }{
		{os.Args[0], "0.150.9", "Codex 0.150.9 is too old, ab-codex needs 0.151.0 or later: update Codex", ""},
		{os.Args[0], "0.151.0", "", "Codex 0.151.0 is old" + kept}, {os.Args[0], "0.153.9", "", "Codex 0.153.9 is old" + kept},
		{os.Args[0], "0.154.0", "", ""}, {os.Args[0], "0.181.0-alpha.2", "", ""}, {os.Args[0], "1.0.0", "", ""}, {os.Args[0], "0.0.0", "", ""},
		{os.Args[0], "unknown", "", tried}, {broken, "", "", tried},
	} {
		no, warned := "", ""
		if err := newEnough(t.Context(), c.program, append(os.Environ(), "STAND_IN_VERSION="+c.version), func(line string) { warned += line }); err != nil {
			no = err.Error()
		}
		if no != c.no || warned != c.warns {
			t.Errorf("%s: %q, and it says %q", c.version, no, warned)
		}
	}
	stopped, stop := context.WithCancel(t.Context())
	stop()
	if err := newEnough(stopped, broken, nil, func(line string) { t.Error("a stopped start says " + line) }); !errors.Is(err, context.Canceled) {
		t.Errorf("a stopped start: %v", err)
	}
}

func TestCodexThatIsNotInstalled(t *testing.T) {
	const want = "codex executable not found; install the runtime or set CODEX_BIN"
	t.Setenv("PATH", t.TempDir())
	for _, named := range []string{"", "/nonexistent/codex"} {
		t.Setenv("CODEX_BIN", named)
		if program, err := Find(); program != "" || err == nil || err.Error() != want {
			t.Errorf("CODEX_BIN=%s: %q, %v", named, program, err)
		}
	}
}
