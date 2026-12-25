package codex

import (
	"os"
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
		{"fork", Args{}, "the launcher supports interactive start and resume"},
		{"exec x", Args{}, "the launcher supports interactive start and resume"},
	} {
		got, err := ParseArgs(strings.Fields(c.args))
		said := ""
		if err != nil {
			said = err.Error()
		}
		if !reflect.DeepEqual(got, c.want) || said != c.no {
			t.Errorf("%q: %+v, %q", c.args, got, said)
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
	} {
		own, err := ParseArgs(strings.Fields(c.args))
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
	for version, want := range map[string]string{
		"0.153.9": "Codex 0.153.9 is too old, ab-codex needs 0.154.0: update Codex, or start with AB_LAUNCHER=old", "0.154.0": "", "0.181.0-alpha.2": "", "1.0.0": "", "0.0.0": "", "unknown": "",
	} {
		said := ""
		if err := newEnough(t.Context(), os.Args[0], append(os.Environ(), "STAND_IN_VERSION="+version)); err != nil {
			said = err.Error()
		}
		if said != want {
			t.Errorf("%s: %q", version, said)
		}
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
