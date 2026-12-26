package abagy

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/parf/ai-agent-bus/internal/agy"
	"github.com/parf/ai-agent-bus/internal/launcher"
)

func TestMain(m *testing.M) {
	if why := os.Getenv("AB_AGY_FINDS"); why != "" { // the real one would find this machine's own bus
		findBus = func(func(string) string) (string, error) {
			if why == "none" {
				return "", fmt.Errorf("%w: no socket", launcher.ErrNoBus)
			}
			return "", errors.New(why)
		}
	}
	if os.Getenv("AB_AGY_GO") != "" {
		os.Exit(Main(os.Args[1:]))
	}
	os.Exit(m.Run())
}

// What it cannot do is said before anything is asked: the bus is nowhere here,
// and no lock stays.
func TestWhatItRefuses(t *testing.T) {
	home := t.TempDir()
	for _, name := range []string{"agy", "agent-bus"} {
		if err := os.WriteFile(filepath.Join(home, name), []byte("#!/bin/sh\necho it ran\n"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	alone := filepath.Join(home, "alone") // without agent-bus
	if err := errors.Join(os.Mkdir(alone, 0o700), os.Symlink(filepath.Join(home, "agy"), filepath.Join(alone, "agy"))); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		args, env string
		code      int
		want      string
	}{
		{"-p hi", "", 1, "agent-bus: ab-agy starts sessions only; for -p, use agy\n"},
		{"", "AGENT_BUS_ASK_AI_BRIDGE=", 1, "agent-bus: this shell belongs to Ask AI; start ab-agy in a terminal of your own\n"},
		{"models", "", 1, "agent-bus: ab-agy starts sessions only; for this, use agy models\n"},
		{"-c --fresh", "", 1, "agent-bus: --fresh starts a new session; it cannot be combined with a resume selector\n"},
		{bindWord, "", 1, "agent-bus: this is no ab-agy session: AGENT_BUS_SESSION_FILE is not set\n"},
		{"", "PATH=" + alone, 1, "agent-bus: there is no agent-bus on PATH; AB_LAUNCHER=old ab-agy starts without it\n"},
		{"", "HOME= AGY_BIN=/nonexistent/agy", 1, "agent-bus: agy executable not found; install the runtime or set AGY_BIN\n"}, // and not that HOME is missing
		{"--help", "", 0, help},
	} {
		cmd := exec.CommandContext(t.Context(), os.Args[0], strings.Fields(c.args)...)
		cmd.Dir = home
		cmd.Env = []string{"AB_AGY_GO=1", "HOME=" + home, "PATH=" + home, "AGENT_BUS_ADDR=/nonexistent/agent-bus-test.sock"}
		cmd.Env = append(cmd.Env, strings.Fields(c.env)...)
		text, _ := cmd.CombinedOutput()
		if cmd.ProcessState.ExitCode() != c.code || string(text) != c.want {
			t.Errorf("%q %s: %d, %s", c.args, c.env, cmd.ProcessState.ExitCode(), text)
		}
		if locks, _ := filepath.Glob(filepath.Join(home, ".local/state/agent-bus/sessions/*.lock")); len(locks) != 0 {
			t.Errorf("%q leaves %q", c.args, locks)
		}
	}
}

// On a machine without a bus agy runs alone, with what the person asked for and nothing
// that they are not told of. A bus that is there and cannot be used ends the start.
func TestAStartWithoutABus(t *testing.T) {
	const id, none = "11111111-2222-3333-4444-555555555555", "agent-bus: bus is not configured; starting a plain runtime session\n"
	const auto = "<--dangerously-skip-permissions>"
	for _, c := range []struct {
		args, finds string
		code        int
		want        string
	}{
		{"--tag=x -2 --conversation " + id + " --sandbox -- hello --fresh", "none", 7, "HOME=~/.agy2\n" + auto + "<--conversation><" + id + "><--sandbox><--><hello><--fresh>"},
		{"-c --3p -i hi --settings {}", "none", 7, "HOME=~\n" + auto + "<--model><claude-sonnet-5-medium><-c><-i><hi><--settings><{}>"},
		{"-1 -p -2", "none", 7, "HOME=~\n" + auto + "<-p><-2>"},
		{"mcp list", "none", 7, "HOME=~\n" + auto + "<mcp><list>"},
		{"--fresh", "none", 1, "agent-bus: --fresh starts a named session, and the bus is not configured\n"},
		{"-1 -2", "none", 1, "agent-bus: select one account at a time\n"},
		{"-p hi", "connection refused", 1, "agent-bus: connection refused\n"},
		{"", "its directory is open to others", 1, "agent-bus: its directory is open to others\n"},
	} {
		home, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		fake := filepath.Join(home, "agy")
		if err := os.WriteFile(fake, []byte("#!/bin/sh\n[ \"$2\" = models ] || [ $1 = models ] && { echo claude-sonnet-5-medium; exit; }\necho HOME=$HOME; env | grep AGENT_BUS_\nprintf '<%s>' \"$@\"\nexit 7\n"), 0o700); err != nil {
			t.Fatal(err)
		}
		cmd := exec.CommandContext(t.Context(), os.Args[0], strings.Fields(c.args)...)
		cmd.Dir = home
		cmd.Env = []string{"AB_AGY_GO=1", "AB_AGY_FINDS=" + c.finds, "HOME=" + home, "PATH=/usr/bin:/bin", "AGY_BIN=" + fake, "AGENT_BUS_NAME=#agy/x"}
		text, _ := cmd.CombinedOutput()
		said := strings.ReplaceAll(string(text), home, "~")
		if (c.code == 7) != strings.Contains(said, none) {
			t.Errorf("%q does not say whether there is a bus: %s", c.args, said)
		}
		if cmd.ProcessState.ExitCode() != c.code || !strings.HasSuffix(said, c.want) || c.code == 1 && said != c.want {
			t.Errorf("%q: %d, %s\nwant %s", c.args, cmd.ProcessState.ExitCode(), said, c.want)
		}
		if strings.Contains(c.args, "-2 --conv") && !strings.Contains(said, "agent-bus: account 2: ~/.agy2\n") {
			t.Errorf("the account is not named: %s", said)
		}
		if _, err := os.Stat(filepath.Join(home, ".local/state/agent-bus/sessions")); err == nil {
			t.Errorf("%q leaves a session", c.args)
		}
	}
}

// After a crash the conversation that has just ended is opened, without the prompt. What
// is no conversation is done again.
func TestACrashWithoutABus(t *testing.T) {
	for args, want := range map[string]string{
		"--effort high -i hi -- more":         "--dangerously-skip-permissions --effort high --continue",
		"-c -i=hi":                            "--dangerously-skip-permissions -c",
		"--conversation x --settings -i --3p": "--dangerously-skip-permissions --model m --conversation x --settings -i",
		"mcp list":                            "--dangerously-skip-permissions mcp list",
		"-c -p hi -- more":                    "--dangerously-skip-permissions -c -p hi -- more",
		"--print=hi":                          "--dangerously-skip-permissions --print=hi",
	} {
		options, err := launcher.ParseOptions(strings.Fields(args))
		start, err2 := agy.NewPlain(options.Args, "", "/home/p")
		if err := errors.Join(err, err2); err != nil {
			t.Fatal(err)
		}
		start.Model = "m"
		cmd, err := start.Plain(options, "agy", "/work", "/home/p", nil, nil).Command(nil, false)
		if err != nil || strings.Join(cmd.Args[1:], " ") != want {
			t.Errorf("%s: %q, %v", args, cmd.Args, err)
		}
	}
}

func TestWhichSavedConversationIsThisStarts(t *testing.T) {
	bindings, err := launcher.OpenBindings(t.TempDir(), "agy")
	if err != nil {
		t.Fatal(err)
	}
	claim := &launcher.Claim{Bindings: bindings, Runtime: "agy", Cwd: "/work/here"}
	here, there := launcher.AutomaticName("agy", "/work/here", "", nil), launcher.AutomaticName("agy", "/work/there", "", nil)
	for id, b := range map[string]launcher.Binding{"here": {Name: here + "-2", Base: here}, "there": {Name: there, Base: there}} {
		if err := bindings.Save(id, b); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct{ name, want string }{{"", "here"}, {there, "there"}, {here, "here"}, {here + "-2", "here"}, {"#else", ""}} {
		claim.Explicit = c.name
		for _, id := range []string{"here", "there", "unbound"} {
			if got, err := own(claim)(id); err != nil || got != (id == c.want) {
				t.Errorf("a start as %q, conversation %s: %v, %v", c.name, id, got, err)
			}
		}
	}
}

func TestAStartIsPutTogetherFromItsArguments(t *testing.T) {
	const id = "11111111-2222-3333-4444-555555555555"
	home := t.TempDir()
	t.Setenv("XDG_STATE_HOME", filepath.Join(home, "state"))
	t.Setenv("AGY_HOME", "")
	t.Setenv("AGENT_BUS_NAME", "")
	t.Setenv("AGENT_BUS_TOKEN", "")
	claim, err := launcher.NewClaim("agy", "/nonexistent/agent-bus-test.sock", home)
	if err != nil {
		t.Fatal(err)
	}
	defer claim.Owner.Close()
	defer claim.Locks.Close()
	var said []string
	r, err := prepare(claim, "/bin/agy", home, []string{"-2", "--conversation", id, "--", "a", "--fresh"}, []string{"launcher", "agy"}, func(line string) { said = append(said, line) })
	if err != nil {
		t.Fatal(err)
	}
	if got, err := claim.Start.Candidates([]launcher.Session{{ID: "other"}, {ID: id}}, claim.Bindings); err != nil || len(got) != 1 || got[0].ID != id {
		t.Errorf("the launcher is asked for %+v, %v", got, err)
	}
	if !slices.Equal(r.Prompt, []string{"--", "a", "--fresh"}) || r.Start.Resume != id || r.Home != filepath.Join(home, ".agy2") || !strings.HasSuffix(r.Binds, "' launcher agy "+bindWord) {
		t.Errorf("agy is given %+v", r)
	}
	if claim.Account != 2 {
		t.Errorf("the tab is of account %d", claim.Account)
	}
	if len(said) != 2 || said[0] != launcher.Good("account 2: "+r.Home) || !strings.Contains(said[1], "shares account 1's agy login") {
		t.Errorf("account 2 says %q", said)
	}
	for _, path := range []string{"/a b/ab-agy-go", "/it's/$HOME/`x`"} {
		if out, err := exec.Command("sh", "-c", "printf %s "+quoted(path)).Output(); err != nil || string(out) != path {
			t.Errorf("a shell reads %s as %q, %v", path, out, err)
		}
	}
}
