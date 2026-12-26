package launcher

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

// The name that is made of a title is the one that the title was made of.
func TestAnOwnTitleMakesTheSameName(t *testing.T) {
	for _, runtime := range []string{"claude", "codex", "opencode", "agy"} {
		for _, where := range []string{"/usr/local/src/x", "/", "~", "/home/Zoë/My Projects (2)", "/a/" + strings.Repeat("long-", 30) + "end", "/a/.b", "x.2", "/w/a--b__c", "Übung #3"} {
			for _, realm := range []string{"", "node.example", "team_"} {
				var bound *Binding
				if realm != "" {
					name, _ := nameIn(runtime, where, realm)
					bound = &Binding{name, name}
				}
				base := AutomaticName(runtime, where, "", bound)
				for _, name := range []string{base, NumberedName(base, 2)} {
					title := ownTitle(runtime, "", Named{Name: name, Base: base})
					if again := AutomaticName(runtime, title, "", &Binding{name, base}); again != base || strings.ContainsAny(title, "#@") {
						t.Errorf("%s in %s: %q makes %s", base, where, title, again)
					}
				}
			}
		}
	}
	for _, name := range []string{"#ab-w1b", "#claude/mine", "#ab-w1b@node"} {
		if title := ownTitle("claude", name, Named{Name: name, Base: name}); title != name {
			t.Errorf("%s: %q", name, title)
		}
	}
}

// listed is a runtime's list of titles.
type listed struct {
	has  map[string]string
	fail []error // of the next questions
	set  []string
	late bool // it takes a title although it fails
}

func (l *listed) next() (err error) {
	if len(l.fail) > 0 {
		err, l.fail = l.fail[0], l.fail[1:]
	}
	return err
}
func (l *listed) Title(_ context.Context, id string) (string, error) {
	if err := l.next(); err != nil {
		return "", err
	}
	return l.has[id], nil
}
func (l *listed) SetTitle(_ context.Context, id, title string) error {
	if err := l.next(); err != nil {
		if l.late {
			l.has[id] = title
		}
		return err
	}
	l.has[id] = title
	l.set = append(l.set, id+"="+title)
	return nil
}

func TestWhoGivesAConversationItsTitle(t *testing.T) {
	broken := errors.New("no such\nserver")
	for _, c := range []struct {
		what, given string // the person's, at the start
		has         string // the runtime's list says so
		fail        []error
		then        string // what the person calls it later
		set, labels string
		says        string
	}{
		{"none", "", "", nil, "", "a=own", "", ""},
		{"none, renamed later", "", "", nil, "Mine", "a=own", "Mine", ""},
		{"the person's", "Mine", "Mine", nil, "", "", "", ""},
		{"the person's, renamed", "Mine", "Mine", nil, "Other", "", "Other", ""},
		{"the person's, not in the list yet", "Mine", "Old", nil, "Mine", "", "", ""},
		{"one that only the list knows", "", "Theirs", nil, "", "", "", ""},
		{"not known yet", "", "", []error{ErrNotNow, nil, ErrNotNow, nil, nil}, "", "a=own", "", ""},
		{"perhaps made up", "", "Made up", []error{ErrMadeUp}, "", "", "", "the conversation keeps its title and is not called own: nobody can tell whether the person chose its title"},
		{"cannot be asked", "", "", []error{broken}, "", "", "", "the conversation keeps its title and is not called own: no such server"},
		{"cannot be set", "", "", []error{nil, broken}, "", "", "", "the conversation keeps its title and is not called own: no such server"},
	} {
		l := &listed{has: map[string]string{"a": c.has}, fail: c.fail}
		var labels, said []string
		n := &titles{of: l, own: "own", warn: func(line string) { said = append(said, line) }, label: func(text *string) (Labels, error) { labels = append(labels, *text); return Labels{}, nil }}
		n.begin(c.given)
		for range 5 {
			n.look(t.Context(), "a")
		}
		if c.then != "" {
			l.has["a"] = c.then
		}
		for range 3 {
			n.look(t.Context(), "a")
		}
		if c.what == "perhaps made up" {
			labels = nil // the tab follows it
		}
		if strings.Join(l.set, ",") != c.set || strings.Join(labels, ",") != c.labels || strings.Join(said, "|") != c.says {
			t.Errorf("%s: set %q, the tab %q, it says %q", c.what, l.set, labels, said)
		}
		// A reset's conversation is called like the one before.
		want := l.has["a"]
		if want == "" {
			want = "own"
		}
		if c.has == "Old" || c.what == "perhaps made up" {
			continue
		}
		n.moved("b")
		n.look(t.Context(), "b")
		n.look(t.Context(), "b")
		if l.has["b"] != want {
			t.Errorf("%s: after a reset %q, not %q", c.what, l.has["b"], want)
		}
	}
}

// Codex gives every conversation a title itself, after a while. The launcher adds none
// of its own, the tab follows, and at a reset the last one goes along: to the
// conversation that the reset began, and to no other.
func TestTitlesThatTheRuntimeMakes(t *testing.T) {
	l := &listed{has: map[string]string{}}
	var labels []string
	n := &titles{of: l, over: true, label: func(text *string) (Labels, error) { labels = append(labels, *text); return Labels{}, nil }}
	n.begin("")
	n.look(t.Context(), "a")
	n.moved("b")
	n.look(t.Context(), "b")
	l.has["b"] = "First words"
	n.look(t.Context(), "b")
	l.has["b"] = "Mine"
	n.look(t.Context(), "b")
	n.moved("c")
	l.has["c"] = "Other words" // sooner than the launcher
	n.look(t.Context(), "c's real ID")
	n.look(t.Context(), "c")
	n.moved("d")
	l.has["old"] = "Its own"
	l.fail = []error{ErrNotNow, ErrElsewhere}
	for range 4 {
		n.look(t.Context(), "old")
	}
	if set := []string{"c=Mine"}; !slices.Equal(l.set, set) || !slices.Equal(labels, []string{"First words", "Mine", "Its own"}) {
		t.Errorf("set %q, not %q; the tab %q", l.set, set, labels)
	}
}

func TestClaudesTitles(t *testing.T) {
	home := t.TempDir()
	c, err := NewClaude(&Claim{Cwd: "/w", Runtime: "claude"}, []string{"claude"}, []string{"--name", "Mine", "--model", "opus"}, nil, nil, home)
	if err != nil {
		t.Fatal(err)
	}
	os.MkdirAll(c.transcripts, 0o700)
	const id = "11111111-1111-4111-8111-111111111111"
	add := func(text string) {
		f, err := os.OpenFile(filepath.Join(c.transcripts, id+".jsonl"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		f.WriteString(text)
	}
	is := func(want string) {
		t.Helper()
		if got, err := c.Title(t.Context(), id); got != want || err != nil {
			t.Errorf("%q, %v, want %q", got, err, want)
		}
	}
	is("")
	add(`{"type":"custom-title","customTitle":"One"}` + "\n" + `{"type":"ai-title","aiTitle":"made up"}` + "\n")
	is("One")
	add(`{"type":"custom-title","custom`)
	is("One")
	add(`Title":"Two"}` + "\n")
	is("Two")
	is("Two")
	if other, _ := c.Title(t.Context(), morning); other != "" {
		t.Error("another conversation is called", other)
	}
	is("Two")
	write(t, filepath.Join(c.transcripts, id+".jsonl"), "{}\n")
	is("")

	args := func(id string) []string {
		cmd, err := c.Command(Session{ID: id}, nil, false)
		if err != nil {
			t.Fatal(err)
		}
		return cmd.Args[1:]
	}
	if got := args(id); !slices.Contains(got, "Mine") {
		t.Error("the person's own title is gone:", got)
	}
	c.SetTitle(t.Context(), morning, "-Later")
	if got := args(morning); got[0] != "--name=-Later" || slices.Contains(got, "Mine") || strings.Count(strings.Join(got, " "), "--name") != 1 || !slices.Contains(got, "opus") {
		t.Error("the new one's:", got)
	}
	if got := args(id); slices.Contains(got, "--name=-Later") {
		t.Error("another conversation gets it:", got)
	}
}

// asked is a runtime whose answer about a title takes a while.
type asked struct {
	listed
	takes time.Duration
	busy  time.Time // until then it says only that it does not answer
}

func (a *asked) Title(ctx context.Context, id string) (string, error) {
	if time.Now().Before(a.busy) {
		return "", ErrSilent
	}
	select {
	case <-time.After(a.takes):
		return "the title", nil
	case <-ctx.Done():
		return "", errors.Join(ErrNotNow, ctx.Err())
	}
}

func TestARenameWaitsForTheTitle(t *testing.T) {
	for _, c := range []struct {
		takes, busy, end, took time.Duration
		want                   string
	}{
		{takes: 25 * time.Second, took: 25 * time.Second},
		{busy: 25 * time.Second, took: 25 * time.Second},
		{takes: time.Hour, took: 30 * time.Second, want: "did not say in 30 seconds"},
		{busy: time.Hour, took: 30 * time.Second, want: "did not say in 30 seconds"},
		{takes: time.Hour, end: 3 * time.Second, took: 3 * time.Second, want: "the launcher is stopping"},
	} {
		synctest.Test(t, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if c.end > 0 {
				time.AfterFunc(c.end, cancel)
			}
			began := time.Now()
			title, err := (&titles{of: &asked{takes: c.takes, busy: began.Add(c.busy)}}).now(ctx, "s")
			if took := time.Since(began); took < c.took || took > c.took+titleRetry || c.want == "" && (err != nil || title != "the title") || c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)) {
				t.Errorf("%+v: %q, %v after %s", c, title, err, took)
			}
		})
	}
}
