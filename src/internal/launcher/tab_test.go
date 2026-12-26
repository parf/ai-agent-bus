package launcher

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestLabelsAreCleanAndShort(t *testing.T) {
	coder := "👩‍💻"
	for text, want := range map[string]string{
		"hello\a\x1b]2;bad\u009c\n":                   "hello]2;bad",
		"a\x1b[31mred\u009b0m\u202eevil\u2066x\u200f": "a[31mred0mevilx",
		"  W1B\t\tT-35  ":                             "W1B T-35",
		"\x1b\a  ":                                    "",
		"a\xffb":                                      "ab",
		strings.Repeat(coder, 30):                     strings.Repeat(coder, 19), // five units each, 95 of 96
		strings.Repeat("🔶", 30):                       strings.Repeat("🔶", 24),
		strings.Repeat("x", 30):                       strings.Repeat("x", 24),
		strings.Repeat("🇩🇪", 30):                      strings.Repeat("🇩🇪", 24),
		strings.Repeat("👍🏽", 30):                      strings.Repeat("👍🏽", 24),
		"ab" + strings.Repeat("\u0301", 3000):         "a",
		strings.Repeat("é", 10) + "a" + strings.Repeat("\u0301", 90): strings.Repeat("é", 10),
		strings.Repeat("x", 23) + " y":                               strings.Repeat("x", 23),
	} {
		if got := cleanLabel(text); got != want {
			t.Errorf("%q: %q, want %q", text, got, want)
		}
	}
	for name, want := range map[string]string{"#ab-w1b": "ab-w1b", "#claude/home@node.example": "home", "#a/b/c@x": "b/c", "": ""} {
		if got := busLabel(name); got != want {
			t.Errorf("%q: %q", name, got)
		}
	}
}

// tab is one whose terminal is written down, with the given settings.
func tab(t *testing.T, runtime, cwd string, env map[string]string) (*Tab, func() []string) {
	var mu sync.Mutex
	var wrote []string
	if env["HOME"] == "" {
		env["HOME"] = t.TempDir()
	}
	tab := OpenTab(runtime, cwd, "/home/me", env["TERM"] != "", func(name string) string { return env[name] }, func(text string) { mu.Lock(); defer mu.Unlock(); wrote = append(wrote, text) })
	t.Cleanup(tab.Close)
	return tab, func() []string { mu.Lock(); defer mu.Unlock(); return slices.Clone(wrote) }
}

func TestWhatATabShows(t *testing.T) {
	for _, c := range []struct{ runtime, variable, home, want string }{
		{"claude", "", "", "✴️ x"},
		{"claude", "CLAUDE_CONFIG_DIR", "/home/me/.claude2", "🔶 x"},
		{"claude", "CLAUDE_CONFIG_DIR", "/home/me/.claude5/", "💠 x"},
		{"claude", "CLAUDE_CONFIG_DIR", "/home/me/.claude6", "✴️ x"},
		{"claude", "CLAUDE_CONFIG_DIR", "/home/me/cfg2", "✴️ x"},
		{"codex", "CLAUDE_CONFIG_DIR", "/home/me/.claude2", "❇️ x"},
		{"codex", "CODEX_HOME", "/home/me/.codex2/", "✳️ x"},
		{"opencode", "", "", "👾 x"},
		{"agy", "AGY_HOME", "/home/me/.agy2", "🚀 x"},
		{"agy", "AGY_HOME", "/home/me/.agy1", "🪐 x"},
	} {
		tab, wrote := tab(t, c.runtime, "/x", map[string]string{"TERM": "xterm", c.variable: c.home})
		tab.Close()
		tab.Close()
		if got, want := wrote(), []string{"\x1b[22;0t", "\x1b]0;" + c.want + "\a", "\x1b]0;\a\x1b[23;0t"}; !slices.Equal(got, want) {
			t.Errorf("%s in %s: %q", c.runtime, c.home, got)
		}
	}
	tab, wrote := tab(t, "claude", "/work/x\x1b]0;pwn\ay\u202ez"+strings.Repeat("q", 80), map[string]string{"TERM": "xterm"})
	tab.Bus("#claude/home@node")
	tab.Bus("#claude/home@node") // the same is not written again
	tab.State(MarkAsk)
	tab.Deaf(true)
	tab.State(MarkStop)
	tab.Deaf(false)
	label := "W1B"
	if got, err := tab.Label(&label); err != nil || got != (Labels{"W1B", "home"}) {
		t.Error(got, err)
	}
	tab.State(MarkNone)
	tab.Close()
	tab.State(MarkAsk) // too late
	want := []string{"\x1b[22;0t", "\x1b]0;✴️ x]0;pwnyz" + strings.Repeat("q", 15) + "\a", "\x1b]0;✴️ home\a", "\x1b]0;✴️ ❓ home\a", "\x1b]0;✴️ 🔇 home\a", "\x1b]0;✴️ 🟥 home\a", "\x1b]0;✴️ 🟥 W1B\a", "\x1b]0;✴️ W1B\a", "\x1b]0;\a\x1b[23;0t"}
	if got := wrote(); !slices.Equal(got, want) {
		t.Errorf("%q", got)
	}
}

// Without a terminal of its own the launcher writes nothing, and still knows its label.
func TestAnAccountThatAFlagChose(t *testing.T) {
	tab, wrote := tab(t, "agy", "/x", map[string]string{"TERM": "xterm"})
	tab.Account(2)
	tab.Close()
	if got := strings.Join(wrote(), ""); !strings.Contains(got, "🚀 x") {
		t.Errorf("the tab shows %q", got)
	}
}

func TestATabThatIsNotTheLaunchers(t *testing.T) {
	outer := exec.Command("sh", "-c", "sleep 50; : launcher")
	if err := outer.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { outer.Process.Kill(); outer.Wait() }()
	for text := []byte(nil); len(text) == 0; time.Sleep(time.Millisecond) { // it is empty just after a start
		var err error
		if text, err = os.ReadFile(filepath.Join(proc, strconv.Itoa(outer.Process.Pid), "cmdline")); err != nil {
			break // a system without it
		}
	}
	for what, env := range map[string]map[string]string{
		"no terminal": {}, "a dumb one": {"TERM": "dumb"}, "another launcher's": {"TERM": "xterm", "AGENT_BUS_TITLE_OWNER": strconv.Itoa(outer.Process.Pid)},
	} {
		tab, wrote := tab(t, "claude", "/home/me", env)
		if got, _ := tab.Label(nil); got.Current != "~" {
			t.Error(what, got)
		}
		tab.Bus("#ab-w1b")
		if got, _ := tab.Label(nil); got.Current != "ab-w1b" || tab.Env() != nil {
			t.Error(what, got, tab.Env())
		}
		tab.Close()
		if got := wrote(); len(got) != 0 {
			t.Errorf("%s: %q", what, got)
		}
	}
	for _, env := range []map[string]string{{"TERM": "xterm", "AGENT_BUS_TITLE_OWNER": "0"}, {"TERM": "xterm", "AB_TAB_TITLE": "CEO"}} {
		tab, _ := tab(t, "claude", "/", env)
		tab.Bus("#x")
		got, _ := tab.Label(nil)
		if want := env["AB_TAB_TITLE"]; want != "" && got.Current != want || !slices.Contains(tab.Env(), "AGENT_BUS_TITLE_OWNER="+strconv.Itoa(os.Getpid())) {
			t.Error(env, got, tab.Env())
		}
	}
	herdr, _ := tab(t, "claude", "/", map[string]string{"TERM": "xterm", "HC_TERMINAL_ID": "1", "HC_TERMINAL_SOCKET": "/s"})
	plain, _ := tab(t, "claude", "/", map[string]string{"TERM": "xterm"})
	const off = "CLAUDE_CODE_DISABLE_TERMINAL_TITLE=1"
	if slices.Contains(herdr.Env(), off) || !slices.Contains(plain.Env(), off) {
		t.Error(herdr.Env(), plain.Env())
	}
}

// A window of tmux gets its name back, also the one that a killed launcher has left,
// and never from a launcher beside another that runs.
func TestTmuxWindowsKeepTheirName(t *testing.T) {
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("no tmux")
	}
	dir, err := os.MkdirTemp("", "lct-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	socket := filepath.Join(dir, "s")
	tmux := func(args ...string) string {
		out, _ := exec.Command("tmux", append([]string{"-S", socket}, args...)...).Output()
		return strings.TrimSpace(string(out))
	}
	t.Setenv("TMUX", "")
	tmux("-f", "/dev/null", "new-session", "-d", "-s", "t", "-x", "80", "-y", "24")
	defer tmux("kill-server")
	t.Setenv("TMUX", socket+",1,0") // the commands read it too
	t.Setenv("TMUX_PANE", tmux("display-message", "-p", "-t", "t", "#{pane_id}"))
	name := func() string { return tmux("display-message", "-p", "-t", "t", "#{window_name}") }
	waits := func(want string) {
		t.Helper()
		for end := time.Now().Add(5 * time.Second); name() != want; time.Sleep(10 * time.Millisecond) {
			if time.Now().After(end) {
				t.Fatalf("the window is called %q, want %q", name(), want)
			}
		}
	}
	open := func() *Tab {
		tab, _ := tab(t, "claude", "/x", map[string]string{"TERM": "xterm", "TMUX": os.Getenv("TMUX"), "TMUX_PANE": os.Getenv("TMUX_PANE")})
		return tab
	}
	tmux("rename-window", "-t", "t", "w##(x)") // tmux would run #(x)
	first := open()
	waits("w#(x) ✴️")
	first.State(MarkAsk)
	waits("w#(x) ✴️ ❓")
	first.Close()
	if name() != "w#(x)" || tmux("show-options", "-wqv", "-t", "t", "@ab_title_owner") != "" || tmux("show-options", "-wq", "-t", "t", "automatic-rename") != "automatic-rename off" {
		t.Errorf("given back as %q", name())
	}
	// One that was killed.
	tmux("rename-window", "-t", "t", "w ✴️")
	tmux("set-option", "-w", "-t", "t", "@ab_title_owner", "999999999:%0")
	tmux("set-option", "-w", "-t", "t", "@ab_title_orig", "-w")
	next := open()
	waits("-w ✴️")
	next.Close()
	if name() != "-w" {
		t.Errorf("given back as %q", name())
	}
	other := exec.Command("sh", "-c", "sleep 50; : launcher")
	if err := other.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { other.Process.Kill(); other.Wait() }()
	tmux("rename-window", "-t", "t", "outer")
	tmux("set-option", "-w", "-t", "t", "@ab_title_owner", strconv.Itoa(other.Process.Pid)+":%9")
	beside := open()
	beside.State(MarkAsk)
	time.Sleep(200 * time.Millisecond)
	beside.Close()
	if name() != "outer" || tmux("show-options", "-wqv", "-t", "t", "@ab_title_owner") == "" {
		t.Errorf("another launcher's window is called %q", name())
	}
}

// A command that hangs holds up neither the title nor the end for long.
func TestATerminalsCommandThatHangs(t *testing.T) {
	defer func(was time.Duration) { tabWait = was }(tabWait)
	tabWait = 400 * time.Millisecond
	bin := t.TempDir()
	if err := writeProgram(filepath.Join(bin, "kitty"), "#!/bin/sh\nsleep 50\n"); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	began := time.Now()
	tab, wrote := tab(t, "claude", "/x", map[string]string{"TERM": "xterm", "KITTY_WINDOW_ID": "42"})
	tab.Bus("#home")
	if took := time.Since(began); took > 200*time.Millisecond || len(wrote()) != 3 {
		t.Error("the title took", took, wrote())
	}
	tab.Close()
	if took := time.Since(began); took > 2*tabWait {
		t.Error("the end took", took)
	}
}

// In Herdr Claude writes a title too, whenever it likes: the launcher's comes again after
// every event, a few times more, and then no more.
func TestTheLaunchersTitleIsTheLastInHerdr(t *testing.T) {
	defer func(old []time.Duration) { titleAgain = old }(titleAgain)
	titleAgain = []time.Duration{20 * time.Millisecond, 30 * time.Millisecond}
	herdr := func() map[string]string {
		return map[string]string{"TERM": "xterm", "HC_TERMINAL_ID": "1", "HC_TERMINAL_SOCKET": "/s"}
	}
	const ours = "\x1b]0;✴️ x\a"
	settled := func(wrote func() []string, before, want int) {
		t.Helper()
		for end := time.Now().Add(5 * time.Second); len(wrote()) < before+want && time.Now().Before(end); {
			time.Sleep(time.Millisecond)
		}
		time.Sleep(150 * time.Millisecond) // it stops
		got := wrote()[before:]
		if len(got) != want || slices.ContainsFunc(got, func(s string) bool { return s != ours }) {
			t.Errorf("%q, want ours %d times", got, want)
		}
	}
	shared, wrote := tab(t, "claude", "/x", herdr())
	settled(wrote, 1, 3) // after what keeps the terminal's
	for what, event := range map[string]func(){
		"a start": shared.Again, "a mark that stays": func() { shared.State(MarkNone) }, "the same label": func() { x := "x"; shared.Label(&x) },
	} {
		t.Log(what)
		before := len(wrote())
		event()
		settled(wrote, before, 3)
	}
	titleAgain = []time.Duration{500 * time.Millisecond, 30 * time.Millisecond} // a busy machine stops here for a while
	before := len(wrote())
	shared.Again()
	shared.Again()
	settled(wrote, before, 4) // one row of repeats, however many events
	before = len(wrote())
	shared.Again()
	shared.Close()
	time.Sleep(700 * time.Millisecond)
	if got := wrote()[before:]; len(got) != 2 || got[1] != "\x1b]0;\a\x1b[23;0t" {
		t.Errorf("after its end: %q", got)
	}
	titleAgain = []time.Duration{10 * time.Millisecond}
	for what, env := range map[string]map[string]string{"claude": {"TERM": "xterm"}, "codex": herdr()} {
		alone, wrote := tab(t, what, "/x", env)
		alone.Again()
		alone.State(MarkNone)
		time.Sleep(50 * time.Millisecond)
		if got := wrote(); len(got) != 2 {
			t.Errorf("%s has the title to itself: %q", what, got)
		}
		alone.Again() // the program before it may have cleared the title
		alone.State(MarkNone)
		time.Sleep(50 * time.Millisecond)
		if got := wrote(); len(got) != 3 || got[2] != got[1] {
			t.Errorf("%s starts again: %q", what, got)
		}
	}
}
