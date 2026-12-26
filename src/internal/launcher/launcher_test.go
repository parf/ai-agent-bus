package launcher

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

// What the TypeScript launcher makes of each case, written by testdata/examples.ts.
type examples struct {
	Flags []struct {
		Given, Args []string
		Error       string
		Tags        *[]string // absent without --tag
	}
	Descriptions []struct {
		Given, Args []string
		Error       string
		Description *string
	}
	Restarts []struct {
		Given, Args []string
		Error       string
		Delay       int64
	}
	Folders []struct {
		Cwd, Folder string
		Found       int
	}
	Titles   []struct{ What, Text, Title string }
	Written  struct{ File, Text string }
	Bindings []struct {
		Text, Error string
		Saved       *Binding
	}
	Explicit []struct {
		Name, Error string
		Saved       *Binding
	}
	Prompts []string
	Names   []struct{ Where, Realm, Base, Name string }
	Parts   []struct {
		Base, Fork string
		Numbered   []string
	}
	Texts    []string // of the settings files
	Settings []struct {
		Args, Rest []string
		Error      string
		Settings   any
	}
	Environments []struct {
		Args, Opening []string
		Env, Given    map[string]string
	}
	Rooms []struct {
		What        string
		Transcripts []struct {
			ID, Title string
			At        int64
			Bound     *Binding
			Mark      *string // a binding's file as it stands, for one that makes no sense
		}
		Starts []start
	}
	Numbers []struct {
		Config string
		Number int
	}
	Accounts []start
}

type start struct {
	What, Name, Config, Error, Home string
	Args, Claude                    []string
	AskAI                           bool
}

func load(t *testing.T) (e examples) {
	t.Helper()
	text, err := os.ReadFile("testdata/examples.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(text, &e); err != nil {
		t.Fatal(err)
	}
	return e
}

func said(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// here is the TypeScript launcher's error as this package says it: the CLI has
// words of its own for a tag nobody may set.
func here(want string) string {
	return strings.Replace(want, "not a writable tag", "not a record tag", 1)
}

// sameWords compares an error with one from here. Each language's JSON parser
// has its own words, whose place is marked "<parser>"; the launcher's own
// refusal of a binding is not among them. Not an example: a number like 1e999
// is an infinity in TypeScript and a parser's error in Go; both refuse the file.
// Nor a mode left out before the development channels' flag: today's launcher
// takes the flag for the mode and starts; this one refuses it.
func sameWords(err error, want string) bool {
	got := said(err)
	before, after, parser := strings.Cut(want, "<parser>")
	if !parser {
		return got == want
	}
	return len(got) > len(before)+len(after) && strings.HasPrefix(got, before) && strings.HasSuffix(got, after) && !strings.Contains(got, "name and base are required")
}

func write(t *testing.T, file, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestTheExamplesAreTodaysLaunchers(t *testing.T) {
	t.Parallel()
	want, err := os.ReadFile("testdata/examples.json")
	if err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	// Without its packages bun would fetch them, and leave them here.
	needsBun(t)
	cmd := exec.CommandContext(t.Context(), "bun", "--no-install", "testdata/examples.ts")
	cmd.Stderr = &stderr
	got, err := cmd.Output()
	if err != nil {
		t.Fatalf("bun testdata/examples.ts, with the packages installed in src/mcp: %v\n%s", err, stderr.String())
	}
	if !bytes.Equal(got, want) {
		t.Error("src/launchers decides something else now; change this package too, then in src/: bun internal/launcher/testdata/examples.ts --write")
	}
}

func TestTheLaunchersOwnFlags(t *testing.T) {
	e := load(t)
	for _, c := range e.Flags {
		o, err := ParseOptions(c.Given)
		if err == nil && !slices.Equal(o.all(), c.Args) {
			t.Errorf("%q: %q goes on, want %q", c.Given, o.all(), c.Args)
		}
		if want := here(c.Error); !sameWords(err, want) {
			t.Errorf("%q: error %q, want %q", c.Given, said(err), want)
		}
		if o.TagsSet != (c.Tags != nil) || c.Tags != nil && strings.Join(o.Tags, ",") != strings.Join(*c.Tags, ",") {
			t.Errorf("%q: tags %q (%v), want %v", c.Given, o.Tags, o.TagsSet, c.Tags)
		}
	}
	for _, c := range e.Descriptions {
		if o, err := ParseOptions(c.Given); said(err) != c.Error || !reflect.DeepEqual(o.Description, c.Description) || !slices.Equal(o.all(), c.Args) {
			t.Errorf("%q: %v, error %q; want %v, %q", c.Given, o.Description, said(err), c.Description, c.Error)
		}
	}
	for _, c := range e.Restarts {
		if o, err := ParseOptions(c.Given); said(err) != c.Error || o.Restart != time.Duration(c.Delay)*time.Millisecond || !slices.Equal(o.all(), c.Args) {
			t.Errorf("%q: %v, error %q; want %d ms, %q", c.Given, o.Restart, said(err), c.Delay, c.Error)
		}
	}
	o, err := ParseOptions([]string{"--fresh", "x", "--", "--take-over", "--", "-2"})
	if err != nil || !o.Fresh || o.TakeOver || !slices.Equal(o.Args, []string{"x"}) || !slices.Equal(o.Prompt, []string{"--", "--take-over", "--", "-2"}) {
		t.Errorf("a prompt with flags in it: %+v, %v", o, err)
	}
}

func TestALaterStartHasNoPrompt(t *testing.T) {
	cases := load(t).Prompts
	if len(cases) < 150 {
		t.Error("only", len(cases), "cases")
	}
	for _, c := range cases {
		var given, want []string
		var refusal string
		if err := json.Unmarshal([]byte(c), &[]any{&given, &want, &refusal}); err != nil {
			t.Fatal(err)
		}
		if got, err := claudeArity.WithoutPrompt(given); said(err) != refusal || refusal == "" && !slices.Equal(got, want) { // a refusal gives nothing there, and here what a restart has
			t.Errorf("%s: %q, %q", c, got, said(err))
		}
	}
}

// all is what the TypeScript functions return: they leave the prompt in place.
func (o Options) all() []string { return slices.Concat(o.Args, o.Prompt) }

func TestTheAccountFollowsTheConfigurationHome(t *testing.T) {
	for _, c := range load(t).Numbers {
		if _, a, err := SelectAccount(nil, c.Config, "/h"); err != nil || a.Number != c.Number || a.ConfigDir != c.Config || a.Chosen {
			t.Errorf("%q: %+v, %v; want account %d", c.Config, a, err, c.Number)
		}
	}
	if _, a, _ := SelectAccount([]string{"-3"}, "/h/.claude2", "/h"); a.Number != 3 || !a.Chosen {
		t.Errorf("-3: %+v", a)
	}
}

func TestADirectorysSessionsAndTheirTitles(t *testing.T) {
	e := load(t)
	home := t.TempDir()
	for _, c := range e.Folders {
		if got := ProjectDir(home, c.Cwd); got != filepath.Join(home, "projects", c.Folder) || c.Found != 1 {
			t.Errorf("%s: %s, want %s (found %d)", c.Cwd, got, c.Folder, c.Found)
		}
	}
	long := `{"type":"user","text":"` + strings.Repeat("x", 200_000) + `"}`
	const id = "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"
	for _, c := range e.Titles {
		dir := ProjectDir(home, "/titles/"+c.What)
		write(t, filepath.Join(dir, id+".jsonl"), strings.ReplaceAll(c.Text, "<long>", long))
		write(t, filepath.Join(dir, strings.ToUpper(id)+".jsonl"), "") // no transcript of Claude's
		write(t, filepath.Join(dir, "notes.jsonl"), "")
		got, err := Sessions(home, "/titles/"+c.What)
		if want := []Session{{id, c.Title, filepath.Join(dir, id+".jsonl")}}; err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("%s: %+v, %v; want %+v", c.What, got, err, want)
		}
	}
	if got, err := Sessions(home, "/nowhere"); err != nil || len(got) != 0 {
		t.Errorf("a directory without sessions: %v, %v", got, err)
	}
}

func TestASessionsBinding(t *testing.T) {
	e := load(t)
	dir := filepath.Join(t.TempDir(), "sessions")
	if _, err := (Bindings{}).Saved("x"); err == nil {
		t.Error("bindings that were never opened say that a session has none")
	}
	b, err := OpenBindings(dir, "claude")
	if err != nil {
		t.Fatal(err)
	}
	const a, other = "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa", "bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb"
	want := Binding{"#claude/é<&>@h", "#claude/base@h"}
	if err := b.Save(a, Binding{"old", "old"}); err != nil {
		t.Fatal(err)
	}
	if err := b.Save(a, want); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, e.Written.File)
	text, err := os.ReadFile(file)
	if err != nil || string(text) != e.Written.Text {
		t.Errorf("wrote %s, %v; want %s", text, err, e.Written.Text)
	}
	if st, err := os.Stat(file); err != nil || st.Mode().Perm() != 0o600 {
		t.Errorf("a binding is the person's alone: %v, %v", st.Mode(), err)
	}
	if left, _ := os.ReadDir(dir); len(left) != 1 {
		t.Errorf("saving left %v", left)
	}
	if got, err := b.Saved(a); err != nil || got == nil || *got != want {
		t.Errorf("read back %v, %v", got, err)
	}
	for _, c := range e.Bindings {
		write(t, b.file(other), c.Text)
		got, err := b.Saved(other)
		if !sameWords(err, strings.Replace(c.Error, "<marks>", dir, 1)) {
			t.Errorf("%q: error %q, want %q", c.Text, said(err), c.Error)
		}
		if !reflect.DeepEqual(got, c.Saved) {
			t.Errorf("%q: %v, want %v", c.Text, got, c.Saved)
		}
	}
	if err := b.Save(other, Binding{"n", "b"}); err != nil {
		t.Fatal(err)
	}
	for _, c := range e.Explicit {
		if got, err := take(Start{name: c.Name}, Session{ID: other}, b); said(err) != c.Error || !reflect.DeepEqual(got.Saved, c.Saved) {
			t.Errorf("as %q: %v, %v; want %v, %q", c.Name, got.Saved, err, c.Saved, c.Error)
		}
	}
	for range 2 { // a second time there is nothing to forget
		if err := b.Forget(other); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := b.Saved(other); got != nil || err != nil {
		t.Errorf("forgotten, yet %v, %v", got, err)
	}
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenBindings(dir, "claude"); err != nil {
		t.Fatal(err)
	}
	if st, _ := os.Stat(dir); st.Mode().Perm() != 0o700 {
		t.Errorf("an open folder stayed %v", st.Mode())
	}
}

type chosen struct {
	Saved *Binding
	Args  []string
}

// take is Take, and Claude's arguments when it did not refuse.
func take(s Start, session Session, bindings Bindings) (chosen, error) {
	saved, err := s.Take(session, bindings)
	if err != nil {
		return chosen{}, err
	}
	return chosen{saved, s.claudeArgs(session)}, nil
}

// decide goes from a command line to Claude's arguments, as a start will. The
// names and locks between a candidate and its session are not here yet.
func decide(c start, home string, bindings Bindings, cwd string) (args []string, configDir string, err error) {
	o, err := ParseOptions(c.Args)
	if err != nil {
		return nil, "", err
	}
	config := c.Config
	if config != "" {
		config = home + config
	}
	rest, account, err := SelectAccount(o.Args, config, home)
	if err != nil {
		return nil, "", err
	}
	s := Start{}
	if c.AskAI {
		s, err = NewAskAIStart(rest, o.Prompt, o.Fresh, c.Name)
	} else {
		s, err = NewStart(append(rest, "--settings", "<settings>"), o.Prompt, o.Fresh, c.Name)
	}
	if err != nil {
		return nil, "", err
	}
	sessions, err := Sessions(ConfigHome(account.ConfigDir, home), cwd)
	if err != nil {
		return nil, "", err
	}
	candidates, err := s.Candidates(sessions, bindings)
	if err != nil {
		return nil, "", err
	}
	session := Session{ID: "<new>"}
	if len(candidates) > 0 {
		session = candidates[0]
	}
	got, err := take(s, session, bindings)
	if err != nil {
		return nil, "", err
	}
	return got.Args, account.ConfigDir, nil
}

func TestAStartAsksClaudeForTheSameSession(t *testing.T) {
	e := load(t)
	const cwd = "/work/Plans"
	check := func(t *testing.T, c start, home string, b Bindings) {
		t.Helper()
		args, configDir, err := decide(c, home, b, cwd)
		want := strings.Replace(here(c.Error), "<marks>", b.dir, 1)
		if configDir = strings.Replace(configDir, home, "~", 1); !sameWords(err, want) || !reflect.DeepEqual(args, c.Claude) || configDir != c.Home {
			t.Errorf("%s (as %q, Ask AI %v):\n got %q %q %q\nwant %q %q %q", c.What, c.Name, c.AskAI, args, configDir, said(err), c.Claude, c.Home, want)
		}
	}
	for _, room := range e.Rooms {
		t.Run(room.What, func(t *testing.T) {
			home := t.TempDir()
			b, err := OpenBindings(filepath.Join(home, "state"), "claude")
			if err != nil {
				t.Fatal(err)
			}
			for _, s := range room.Transcripts {
				text := "{}\n"
				if s.Title != "" {
					text = `{"type":"custom-title","customTitle":"` + s.Title + "\"}\n"
				}
				file := filepath.Join(ProjectDir(filepath.Join(home, ".claude"), cwd), s.ID+".jsonl")
				write(t, file, text)
				if err := os.Chtimes(file, time.Unix(s.At, 0), time.Unix(s.At, 0)); err != nil {
					t.Fatal(err)
				}
				if s.Bound != nil {
					if err := b.Save(s.ID, *s.Bound); err != nil {
						t.Fatal(err)
					}
				}
				if s.Mark != nil {
					write(t, b.file(s.ID), *s.Mark)
				}
			}
			for _, c := range room.Starts {
				check(t, c, home, b)
			}
		})
	}
	t.Run("accounts", func(t *testing.T) {
		b, err := OpenBindings(t.TempDir(), "claude")
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range e.Accounts {
			check(t, c, "/home/x", b)
		}
	})
}

func TestATranscriptRemovedSinceTheListingStartsAnew(t *testing.T) {
	s, err := NewStart(nil, nil, false, "")
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "gone.jsonl")
	for _, want := range []string{"--session-id", "--resume"} {
		if got, err := take(s, Session{ID: "x", File: file}, Bindings{dir: t.TempDir()}); err != nil || got.Args[0] != want {
			t.Errorf("%q, %v; want %s", got.Args, err, want)
		}
		write(t, file, "")
	}
}

func TestAStartTakesOnlyTheSessionItAsksFor(t *testing.T) {
	const a, other = "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa", "bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb"
	mine, others := Session{a, "one", "/a.jsonl"}, Session{other, "two", "/b.jsonl"}
	b, err := OpenBindings(t.TempDir(), "claude")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		args    []string
		fresh   bool
		yes, no []Session
	}{
		{nil, false, []Session{mine, others, {ID: "new"}}, []Session{{}}},
		{[]string{"-c"}, false, []Session{mine, others, {ID: "new"}}, []Session{{}}},
		{nil, true, []Session{{ID: "new"}}, []Session{{}, mine}},
		{[]string{"--resume", a}, false, []Session{mine}, []Session{{}, others}},
		{[]string{"--resume", "one"}, false, []Session{mine}, []Session{{}, others}},
		{[]string{"-c", "--resume", a}, false, []Session{mine}, []Session{{}, others}},
		{[]string{"--session-id", a}, false, []Session{{ID: a}}, []Session{{}, others}},
	} {
		s, err := NewStart(c.args, nil, c.fresh, "")
		if err != nil {
			t.Fatal(err)
		}
		for _, session := range c.yes {
			if got, err := take(s, session, b); err != nil || len(got.Args) == 0 {
				t.Errorf("%q, fresh %v, does not take %+v: %v", c.args, c.fresh, session, err)
			}
		}
		for _, session := range c.no {
			if got, err := take(s, session, b); err == nil || got.Args != nil {
				t.Errorf("%q, fresh %v, takes %+v: %q", c.args, c.fresh, session, got.Args)
			}
		}
	}
	// A binding that makes no sense: no arguments, however the session was chosen.
	write(t, b.file(a), "{")
	for _, args := range [][]string{nil, {"-c"}, {"--resume", a}, {"--session-id", a}} {
		s, _ := NewStart(args, nil, false, "")
		if got, err := take(s, mine, b); err == nil || got.Args != nil {
			t.Errorf("%q passes over a broken binding: %q", args, got.Args)
		}
	}
}

// Claude's come from whole starts, in the examples; the label is the other runtimes'.
func TestAskAIsSessionsOfEachRuntime(t *testing.T) {
	b, err := OpenBindings(t.TempDir(), "codex")
	if err != nil {
		t.Fatal(err)
	}
	for id, name := range map[string]string{"label": "Ask AI", "named": "#bus/ask-ai-owner@h", "mine": "#codex/Ask AI", "near": "#bus/ask-ai"} {
		if err := b.Save(id, Binding{name, name}); err != nil {
			t.Fatal(err)
		}
	}
	s, _ := NewStart(nil, nil, false, "")
	for id, taken := range map[string]int{"label": 0, "named": 0, "mine": 1, "near": 1} {
		if got, err := s.Candidates([]Session{{ID: id}}, b); err != nil || len(got) != taken {
			t.Errorf("%s: %v, %v; want %d", id, got, err, taken)
		}
	}
	for _, base := range []string{"Ask AI", "#bus/ask-ai-owner@h"} {
		if err := b.Save("base", Binding{"#codex/x", base}); err != nil {
			t.Fatal(err)
		}
		if got, err := s.Candidates([]Session{{ID: "base"}}, b); err != nil || len(got) != 1 {
			t.Errorf("based on %s: %v, %v", base, got, err)
		}
	}
	sessions := []Session{{ID: "label"}, {ID: "named"}, {ID: "near"}, {ID: "mine"}}
	if got, err := s.Candidates(sessions, b); err != nil || len(got) != 1 || got[0].ID != "near" {
		t.Errorf("%v, %v", got, err)
	}
	if len(sessions) != 4 || sessions[0].ID != "label" {
		t.Errorf("the caller's list was changed: %v", sessions)
	}
}

func TestABrokenBindingStopsOnlyAStartThatNeedsIt(t *testing.T) {
	b, err := OpenBindings(t.TempDir(), "claude")
	if err != nil {
		t.Fatal(err)
	}
	write(t, b.file("two"), "{")
	sessions := []Session{{ID: "one"}, {ID: "two"}}
	s, _ := NewStart(nil, nil, false, "")
	if got, err := s.Candidates(sessions, b); err != nil || len(got) != 1 || got[0].ID != "one" {
		t.Errorf("without a name: %v, %v", got, err)
	}
	s, _ = NewStart(nil, nil, false, "#claude/x")
	if _, err := s.Candidates(sessions, b); err == nil || !strings.Contains(err.Error(), b.file("two")) {
		t.Errorf("with a name: %v", err)
	}
}

// Capitals and spaces around AGENT_BUS_NAME do not count, and spaces alone are
// no name, for every use of it.
func TestABusNameIsReadOnceForTheWholeStart(t *testing.T) {
	b, err := OpenBindings(t.TempDir(), "claude")
	if err != nil {
		t.Fatal(err)
	}
	const id = "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"
	for session, name := range map[string]string{"first": "#claude/x", id: "#claude/mine"} {
		if err := b.Save(session, Binding{name, name}); err != nil {
			t.Fatal(err)
		}
	}
	sessions := []Session{{ID: "first"}, {ID: id}}
	for name, want := range map[string]string{" #Claude/MINE ": id, " ": "first", "": "first"} {
		s, err := NewStart(nil, nil, false, name)
		if err != nil {
			t.Fatal(err)
		}
		got, err := s.Candidates(sessions, b)
		if err != nil || len(got) != 1 || got[0].ID != want {
			t.Fatalf("under %q: %v, %v; want %s", name, got, err, want)
		}
		if _, err := s.Take(got[0], b); err != nil {
			t.Errorf("under %q, taking %s: %v", name, want, err)
		}
	}
	s, err := NewAskAIStart([]string{"--session-id", id}, nil, false, " #Claude/MINE ")
	if err != nil {
		t.Fatal(err)
	}
	if got, err := take(s, Session{ID: id}, b); err != nil || got.Saved == nil {
		t.Errorf("Ask AI's own: %v, %v", got.Saved, err)
	}
}

func TestAnAutomaticNameIsTodays(t *testing.T) {
	e := load(t)
	for _, c := range e.Names {
		var bound *Binding
		if c.Base != "" {
			bound = &Binding{"#claude/other", c.Base}
		}
		if got := AutomaticName("claude", c.Where, c.Realm, bound); got != c.Name {
			t.Errorf("%q in %q, bound as %q: %s, want %s", c.Where, c.Realm, c.Base, got, c.Name)
		}
	}
	for _, c := range e.Parts {
		for i, n := range []int{1, 2, 10} {
			if got := NumberedName(c.Base, n); got != c.Numbered[i] {
				t.Errorf("%s number %d: %s, want %s", c.Base, n, got, c.Numbered[i])
			}
		}
		if got := ForkName(c.Base); got != c.Fork {
			t.Errorf("a fork of %s: %s, want %s", c.Base, got, c.Fork)
		}
	}
	// A realm that leaves no room: too long for the bus, which refuses it.
	if long := NumberedName("#claude/ab@"+strings.Repeat("r", 70), 2); len(long) <= maxName {
		t.Errorf("%s fits", long)
	}
	if len(e.Names) == 0 || len(e.Parts) == 0 {
		t.Error("no examples")
	}
}

// For every character there is, by the bun that runs here.
func TestTheASCIILeftOfACharacterIsBuns(t *testing.T) {
	needsBun(t)
	now, err := exec.CommandContext(t.Context(), "bun", "--no-install", "testdata/ascii.ts").Output()
	if err != nil {
		t.Fatal("bun testdata/ascii.ts: ", err)
	}
	about, rows, _ := strings.Cut(string(now), "\n\n")
	was, kept, _ := strings.Cut(asciiText, "\n\n")
	if rows != kept {
		t.Errorf("This bun and ascii.txt know different characters. After an update of bun that is expected, and no fault of your change. In src/: bun internal/launcher/testdata/ascii.ts --write\nascii.txt: %s\nthis bun: %s", strings.Split(was, "\n")[1], strings.Split(about, "\n")[1])
	}
}

func TestEverySettingsArgumentIsMergedAsToday(t *testing.T) {
	e, dir := load(t), t.TempDir()
	for i, text := range e.Texts {
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("settings-%d.json", i)), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range e.Settings {
		args := []string{}
		for _, arg := range c.Args {
			args = append(args, strings.ReplaceAll(arg, "<dir>", dir))
		}
		got, err := LaunchSettings(args)
		if c.Error != "" {
			// The parser's and the system's words are their own.
			want, reason := strings.CutSuffix(c.Error, "<reason>")
			if err == nil || !strings.HasPrefix(err.Error(), want) || !reason && err.Error() != want {
				t.Errorf("%q: %v, want %s", c.Args, err, c.Error)
			}
			continue
		}
		if err != nil || len(got) < 2 {
			t.Errorf("%q: %q, %v", c.Args, got, err)
			continue
		}
		var merged any
		if err := json.Unmarshal([]byte(got[len(got)-1]), &merged); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(got[:len(got)-1], append(slices.Clone(c.Rest), "--settings")) || !reflect.DeepEqual(merged, c.Settings) {
			t.Errorf("%q: %q, want %q and %v", c.Args, got, c.Rest, c.Settings)
		}
	}
}

func TestClaudesEnvironmentAndToolsAreTodays(t *testing.T) {
	e := load(t)
	for _, c := range e.Environments {
		var env []string
		for name, value := range c.Env {
			env = append(env, name+"="+value)
		}
		args := c.Args
		if at := slices.Index(args, "--"); at >= 0 {
			args = args[:at]
		}
		before := slices.Clone(env)
		got := map[string]string{}
		for _, set := range ClaudeEnv(env, args) {
			name, value, _ := strings.Cut(set, "=")
			if _, twice := got[name]; twice {
				t.Errorf("%q: %s is set twice", c.Args, name)
			}
			got[name] = value
		}
		if !reflect.DeepEqual(got, c.Given) || !slices.Equal(env, before) {
			t.Errorf("%q: %v, want %v", c.Args, got, c.Given)
		}
		bus := BusArgs()
		tools, want := strings.Split(bus[1], ","), strings.Split(c.Opening[1], ",")
		slices.Sort(tools)
		slices.Sort(want)
		if !slices.Equal(tools, want) || bus[0] != c.Opening[0] || !slices.Equal(bus[2:], c.Opening[2:]) {
			t.Errorf("%q, want %q", bus, c.Opening)
		}
	}
	if len(e.Environments) == 0 || len(e.Settings) == 0 {
		t.Error("no examples")
	}
}
