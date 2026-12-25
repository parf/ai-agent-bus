package launcher

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode"
	"unicode/utf16"
)

// A glyph leads the title, so that a narrow tab still shows the runtime and the
// account.
var glyphs = map[string][]string{"claude": {"✴️", "🔶", "🌟", "🔷", "💠"}, "codex": {"❇️", "✳️"}, "opencode": {"👾"}, "agy": {"🪐", "🚀"}}

// shades are of kitty's and Konsole's tabs, one after the other for each launcher.
var shades = map[string][]string{
	"claude":   {"#0d47a1", "#00acc1", "#4fc3f7"},
	"codex":    {"#2e7d32", "#00a86b", "#66bb6a"},
	"opencode": {"#512da8", "#7e57c2", "#9575cd"},
	"agy":      {"#b26a00", "#d48806", "#f5a623"},
}

const (
	labelGraphemes = 24
	labelUnits     = 96 // of UTF-16, as in the TypeScript launcher
	tabCommandWait = 500 * time.Millisecond
)

// titleAgain is when the title is written once more where the runtime writes its own
// too: each wait follows the one before.
var titleAgain = []time.Duration{time.Second, 2 * time.Second, 7 * time.Second}

// tabWait is for commands under way when the session ends. A test waits less.
var tabWait = 3 * time.Second

// The marker after the glyph.
const (
	MarkNone = ""
	MarkAsk  = "❓" // it waits for the person
	MarkStop = "🟥" // its last answer ended with the stop marker
	markDeaf = "🔇" // it cannot hear the bus, which matters more than the other two
)

// Labels are what ab_tab_title answers.
type Labels struct {
	Current     string `json:"current"`
	Recommended string `json:"recommended"`
}

// Tab is the title, the colour and the window name around a session: the
// launcher's from its start, and given back at the end. Commands of the terminal's
// own run beside the launcher, one after another; none can hold it up for long.
type Tab struct {
	runtime string
	account int
	getenv  func(string) string
	write   func(text string) // to the terminal, without waiting
	active  bool
	shared  bool // the runtime's program writes a title too

	mu                         sync.Mutex
	chosen, env, bus, dir      string
	state                      string
	deaf                       bool
	shown                      string // the last title written, or "" when it may be gone
	ran                        bool   // a program has run under it
	later                      *time.Timer
	closed                     bool
	changed                    chan struct{} // of one place
	done                       chan struct{} // closed when no command runs any more
	stop                       context.CancelFunc
	kitty, kittyTitle          string // the window, and the title to give back
	konsole                    bool
	qdbus                      string
	formats                    []string // Konsole's own
	window, windowName, rename string   // tmux's: the window, its name, its own automatic-rename
}

// OpenTab takes the tab, before the runtime's program draws anything. terminal says
// whether the launcher has one. A launcher inside another one's session leaves the
// outer one's tab alone, and is told the label all the same.
func OpenTab(runtime, cwd, home string, terminal bool, getenv func(string) string, write func(string)) *Tab {
	t := &Tab{runtime: runtime, account: tabAccount(runtime, getenv), getenv: getenv, write: write, changed: make(chan struct{}, 1), done: make(chan struct{}), stop: func() {}}
	t.env, t.dir = cleanLabel(getenv("AB_TAB_TITLE")), "/"
	if cwd == home {
		t.dir = "~"
	} else if label := cleanLabel(filepath.Base(cwd)); label != "" {
		t.dir = label
	}
	outer, _ := strconv.Atoi(getenv("AGENT_BUS_TITLE_OWNER"))
	t.active = terminal && getenv("TERM") != "dumb" && !liveLauncher(outer)
	if !t.active {
		close(t.done)
		return t
	}
	t.shared = runtime == "claude" && getenv("HC_TERMINAL_ID") != "" && getenv("HC_TERMINAL_SOCKET") != ""
	t.write("\x1b[22;0t") // the terminal keeps its title, before anybody changes it
	t.show()
	ctx, stop := context.WithCancel(context.Background())
	t.stop = stop
	go t.work(ctx)
	return t
}

// Env is for the runtime's program: it leaves the title to the launcher, as does a
// launcher started in the session. Herdr's list of agents needs what Claude turns off
// together with its title: there both write one, and Again has the launcher's last.
func (t *Tab) Env() []string {
	if !t.active {
		return nil
	}
	env := []string{fmt.Sprintf("AGENT_BUS_TITLE_OWNER=%d", os.Getpid()), "OPENCODE_DISABLE_TERMINAL_TITLE=1"}
	if !t.shared {
		env = append(env, "CLAUDE_CODE_DISABLE_TERMINAL_TITLE=1")
	}
	return env
}

// Bus is the session's name on the bus, whose last part is the label that it gets
// when nobody chose one.
func (t *Tab) Bus(name string) { t.set(func() { t.bus = busLabel(name) }) }

// State is one of MarkNone, MarkAsk and MarkStop.
func (t *Tab) State(mark string) { t.set(func() { t.state = mark }) }

// Account is which of the person's accounts the session is on, when the runtime's home
// in the environment does not say it.
func (t *Tab) Account(number int) { t.set(func() { t.account = number }) }

func (t *Tab) Deaf(deaf bool) { t.set(func() { t.deaf = deaf }) }

// Label is what the session wants to be called, only in this tab and only until
// the launcher ends. nil asks alone.
func (t *Tab) Label(text *string) (Labels, error) {
	if text != nil {
		label := cleanLabel(*text)
		if label == "" {
			return Labels{}, errors.New("the label needs printable text")
		}
		t.set(func() { t.chosen = label })
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.labels(), nil
}

func (t *Tab) labels() Labels {
	recommended := t.dir
	for _, label := range []string{t.bus, t.env} {
		if label != "" {
			recommended = label
		}
	}
	if t.chosen != "" {
		return Labels{t.chosen, recommended}
	}
	return Labels{recommended, recommended}
}

func (t *Tab) set(change func()) {
	t.mu.Lock()
	defer t.mu.Unlock()
	change()
	if t.active && !t.closed {
		t.show()
	}
}

// Again is for a program that starts now. The one before it may have cleared the title
// as it ended, as OpenCode does with its own turned off, so the title is written whatever
// it was. Where it is shared, set does the same after every event: Claude writes its title
// at its start and when that changes, which nobody tells the launcher. It never answers
// one of the launcher's, so the two cannot go on in turns.
func (t *Tab) Again() {
	t.set(func() {
		if t.ran {
			t.shown = ""
		}
		t.ran = true
	})
}

// again writes the title after each of the waits, instead of what was still to come.
// The caller has t.mu.
func (t *Tab) again(waits []time.Duration) {
	if !t.shared || len(waits) == 0 {
		return
	}
	if t.later != nil {
		t.later.Stop()
	}
	t.later = time.AfterFunc(waits[0], func() {
		t.mu.Lock()
		defer t.mu.Unlock()
		if !t.closed {
			t.write("\x1b]0;" + t.shown + "\x07")
			t.again(waits[1:])
		}
	})
}

func (t *Tab) glyph() string {
	of := glyphs[t.runtime]
	if t.account > 1 && t.account <= len(of) {
		return of[t.account-1]
	}
	return of[0]
}

func (t *Tab) mark() string {
	if t.deaf {
		return markDeaf
	}
	return t.state
}

// words joins what is not empty: what a narrow tab cuts is the label's end.
func words(of ...string) string {
	return strings.Join(slices.DeleteFunc(of, func(s string) bool { return s == "" }), " ")
}

// show writes the title when it is another one or may be gone, and has the commands
// follow. One that is shared it writes always. The caller has t.mu, or is alone.
func (t *Tab) show() {
	title := words(t.glyph(), t.mark(), t.labels().Current)
	changed := title != t.shown
	t.shown = title
	if changed || t.shared {
		t.write("\x1b]0;" + title + "\x07")
	}
	t.again(titleAgain)
	if !changed {
		return
	}
	select {
	case t.changed <- struct{}{}:
	default:
	}
}

// work runs the commands until ctx ends.
func (t *Tab) work(ctx context.Context) {
	defer close(t.done)
	t.claim()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.changed:
		}
		t.mu.Lock()
		title, window := t.shown, words(t.windowName, t.glyph(), t.mark())
		t.mu.Unlock()
		if t.kitty != "" {
			t.kittyTab("set-tab-title", title)
		}
		// Konsole does not know the terminal's own way to keep a title.
		if len(t.formats) > 0 {
			t.konsoleTab("setTitle", "1", title)
		}
		if t.window != "" {
			t.command("tmux", "rename-window", "-t", t.window, "--", tmuxName(window))
		}
	}
}

var number = regexp.MustCompile(`^[0-9]+$`)

// claim notes what the terminal shows, and gives the tab its colour.
func (t *Tab) claim() {
	if id := t.getenv("KITTY_WINDOW_ID"); number.MatchString(id) {
		t.kitty = id
	}
	t.konsole = t.getenv("KONSOLE_DBUS_SERVICE") != ""
	if t.konsole && t.getenv("KONSOLE_DBUS_SESSION") != "" {
		for _, program := range []string{"qdbus6", "qdbus", "qdbus-qt5"} {
			if _, err := exec.LookPath(program); err == nil {
				t.qdbus = program
				break
			}
		}
	}
	if t.qdbus != "" {
		first, ok := t.konsoleTab("tabTitleFormat", "0")
		second, also := t.konsoleTab("tabTitleFormat", "1")
		if ok && also {
			t.formats = []string{first, second}
		}
	}
	if t.kitty != "" {
		t.kittyTitle = t.kittyOwnTitle()
	}
	if t.kitty != "" || t.konsole {
		shade := t.shade()
		if t.kitty != "" {
			t.kittyTab("set-tab-color", "active_bg="+shade, "inactive_bg="+dim(shade), "active_fg=#ffff00", "inactive_fg=#dddddd")
		} else {
			t.command("konsoleprofile", "TabColor="+shade)
		}
	}
	t.claimWindow()
}

// Close gives the tab back, once the runtime's program has left the screen.
func (t *Tab) Close() {
	t.mu.Lock()
	again := t.closed
	t.closed = true
	t.mu.Unlock()
	if again || !t.active {
		return
	}
	t.stop()
	select {
	case <-t.done:
		t.giveBack()
	case <-time.After(tabWait): // a command hangs, so the others would too
	}
	// The empty title is for a terminal that has kept none.
	t.write("\x1b]0;\x07\x1b[23;0t")
}

func (t *Tab) giveBack() {
	if t.kitty != "" {
		t.kittyTab("set-tab-title", t.kittyTitle)
		t.kittyTab("set-tab-color", "active_fg=NONE", "active_bg=NONE", "inactive_fg=NONE", "inactive_bg=NONE")
	} else if t.konsole {
		t.command("konsoleprofile", "TabColor=")
		for i, format := range t.formats {
			t.konsoleTab("setTabTitleFormat", strconv.Itoa(i), format)
		}
	}
	if t.window == "" {
		return
	}
	t.command("tmux", "rename-window", "-t", t.window, "--", tmuxName(t.windowName))
	if t.rename != "" {
		t.command("tmux", "set-option", "-w", "-t", t.window, "automatic-rename", t.rename)
	} else {
		t.command("tmux", "set-option", "-uw", "-t", t.window, "automatic-rename")
	}
	for _, option := range []string{"@ab_title_owner", "@ab_title_orig", "@ab_title_auto"} {
		t.command("tmux", "set-option", "-uw", "-t", t.window, option)
	}
}

// command runs one of the terminal's. What it cannot do never stops a session.
func (t *Tab) command(program string, args ...string) (string, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), tabCommandWait)
	defer cancel()
	cmd := exec.CommandContext(ctx, program, args...)
	cmd.WaitDelay = tabCommandWait
	out, err := cmd.Output()
	return strings.TrimSuffix(string(out), "\n"), err == nil
}

func (t *Tab) kittyTab(what string, args ...string) {
	t.command("kitty", append([]string{"@", what, "--match", "window_id:" + t.kitty}, args...)...)
}

// konsoleTab is about the launcher's own tab, never the one in front.
func (t *Tab) konsoleTab(method string, args ...string) (string, bool) {
	return t.command(t.qdbus, append([]string{t.getenv("KONSOLE_DBUS_SERVICE"), t.getenv("KONSOLE_DBUS_SESSION"), "org.kde.konsole.Session." + method}, args...)...)
}

// kittyOwnTitle is a title that the person gave the tab, which differs from its
// window's, or "": the tab then follows its window again.
func (t *Tab) kittyOwnTitle() string {
	listing, _ := t.command("kitty", "@", "ls") // it cannot be asked for one window
	var all []struct {
		Tabs []struct {
			Title   string `json:"title"`
			Windows []struct {
				ID    json.Number `json:"id"`
				Title string      `json:"title"`
			} `json:"windows"`
		} `json:"tabs"`
	}
	if json.Unmarshal([]byte(listing), &all) != nil {
		return ""
	}
	for _, os := range all {
		for _, tab := range os.Tabs {
			for _, window := range tab.Windows {
				if window.ID.String() == t.kitty && tab.Title != window.Title {
					return tab.Title
				}
			}
		}
	}
	return ""
}

var (
	paneID   = regexp.MustCompile(`^%[0-9]+$`)
	windowID = regexp.MustCompile(`^@[0-9]+$`)
)

// claimWindow marks tmux's window as this launcher's and notes in it what it was
// called, so that the next launcher can give back what a killed one has left. A
// window that has a launcher already keeps that one's name.
func (t *Tab) claimWindow() {
	pane := t.getenv("TMUX_PANE")
	if t.getenv("TMUX") == "" || !paneID.MatchString(pane) {
		return
	}
	window, _ := t.command("tmux", "display-message", "-p", "-t", pane, "#{window_id}")
	if !windowID.MatchString(window) {
		return
	}
	option := func(name string) string {
		value, _ := t.command("tmux", "show-options", "-wqv", "-t", window, name)
		return value
	}
	owner := option("@ab_title_owner")
	pid, _, _ := strings.Cut(owner, ":")
	if n, _ := strconv.Atoi(pid); liveLauncher(n) {
		return
	}
	name, rename := option("@ab_title_orig"), option("@ab_title_auto")
	if owner == "" {
		name, _ = t.command("tmux", "display-message", "-p", "-t", window, "#{window_name}")
		set, _ := t.command("tmux", "show-options", "-wq", "-t", window, "automatic-rename")
		_, rename, _ = strings.Cut(set, " ") // empty when the window has none of its own
	}
	for _, set := range [][2]string{{"@ab_title_owner", fmt.Sprintf("%d:%s", os.Getpid(), pane)}, {"@ab_title_orig", name}, {"@ab_title_auto", rename}} {
		t.command("tmux", "set-option", "-w", "-t", window, set[0], set[1])
	}
	t.mu.Lock()
	t.window, t.windowName, t.rename = window, name, rename
	t.mu.Unlock()
}

// tmuxName keeps tmux from reading a name as a format, which can run a command.
func tmuxName(name string) string { return strings.ReplaceAll(name, "#", "##") }

// liveLauncher says whether pid is another launcher that runs. Without /proc any
// program with that number counts.
func liveLauncher(pid int) bool {
	if pid <= 0 || pid == os.Getpid() || syscall.Kill(pid, 0) != nil {
		return false
	}
	text, err := os.ReadFile(filepath.Join(proc, strconv.Itoa(pid), "cmdline"))
	if err != nil {
		return true
	}
	program, _, _ := strings.Cut(string(text), "\x00")
	return strings.Contains(string(text), "launcher") || strings.HasPrefix(filepath.Base(program), "ab-")
}

// shade is the next colour of the runtime's, or the first one when it cannot be
// noted whose turn it is.
func (t *Tab) shade() string {
	of := shades[t.runtime]
	cache := t.getenv("XDG_CACHE_HOME")
	if cache == "" {
		cache = filepath.Join(t.getenv("HOME"), ".cache")
	}
	file := filepath.Join(cache, "agent-bus/terminal", t.runtime)
	text, _ := os.ReadFile(file)
	turn, err := strconv.Atoi(strings.TrimSpace(string(text)))
	if err != nil || turn < 0 {
		turn = 0
	}
	turn %= len(of)
	if os.MkdirAll(filepath.Dir(file), 0o700) == nil {
		_ = writeState(file, []byte(strconv.Itoa((turn+1)%len(of))))
	}
	return of[turn]
}

func dim(shade string) string {
	n, _ := strconv.ParseUint(shade[1:], 16, 32)
	part := func(shift int) uint64 { return n >> shift & 0xff * 6 / 10 }
	return fmt.Sprintf("#%02x%02x%02x", part(16), part(8), part(0))
}

var tabHomes = map[string]struct {
	variable string
	home     *regexp.Regexp
}{
	"claude": {"CLAUDE_CONFIG_DIR", regexp.MustCompile(`^\.claude([2-5])$`)},
	"codex":  {"CODEX_HOME", regexp.MustCompile(`^\.codex(2)$`)},
	"agy":    {"AGY_HOME", regexp.MustCompile(`^\.agy(2)$`)},
}

// tabAccount is which of the person's accounts the runtime's home is of.
func tabAccount(runtime string, getenv func(string) string) int {
	of, ok := tabHomes[runtime]
	if !ok {
		return 1
	}
	home := getenv(of.variable)
	if m := of.home.FindStringSubmatch(filepath.Base(home)); home != "" && m != nil {
		n, _ := strconv.Atoi(m[1])
		return n
	}
	return 1
}

// busLabel is the part of a name that tells sessions apart: home of
// #claude/home@node.
func busLabel(name string) string {
	name, _, _ = strings.Cut(strings.TrimPrefix(name, "#"), "@")
	if _, after, ok := strings.Cut(name, "/"); ok {
		name = after
	}
	return cleanLabel(name)
}

// cleanLabel is text as a title may have it, or "". It goes into an escape
// sequence, and may be a model's: no control character, none that changes the
// direction, not long, and nothing cut in the middle of what is one sign to a reader.
func cleanLabel(text string) string {
	text = strings.Join(strings.FieldsFunc(strings.ToValidUTF8(text, ""), func(r rune) bool { return unicode.IsSpace(r) || r == '\ufeff' }), " ")
	left := []rune(strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r) {
			return -1
		}
		return r
	}, text)))
	out, units := "", 0
	for count := 0; count < labelGraphemes && len(left) > 0; count++ {
		n := grapheme(left)
		for _, r := range left[:n] {
			units += utf16.RuneLen(r)
		}
		if units > labelUnits {
			break
		}
		out += string(left[:n])
		left = left[n:]
	}
	return strings.TrimSpace(out)
}

// grapheme says how many of these make the first sign: marks and skin tones belong
// to what is before them, a joiner binds the next emoji, two letters make a flag.
// Scripts whose letters join without a mark are cut between letters.
func grapheme(text []rune) int {
	flag := func(r rune) bool { return r >= 0x1f1e6 && r <= 0x1f1ff }
	n := 1
	if len(text) > 1 && flag(text[0]) && flag(text[1]) {
		n = 2
	}
	for ; n < len(text); n++ {
		r := text[n]
		mark := unicode.Is(unicode.M, r) || r == 0x200c || r == 0x200d || r >= 0x1f3fb && r <= 0x1f3ff || r >= 0xe0020 && r <= 0xe007f
		joined := text[n-1] == 0x200d && unicode.Is(unicode.So, r)
		if !mark && !joined {
			break
		}
	}
	return n
}
