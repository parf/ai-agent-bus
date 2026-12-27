package launcher

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/parf/ai-agent-bus/internal/busclient"
)

const night, morning = "11111111-1111-4111-8111-111111111111", "22222222-2222-4222-8222-222222222222"

func TestBegin(t *testing.T) {
	home, state := t.TempDir(), t.TempDir()
	b, err := OpenBindings(state, "claude")
	if err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(home, "link")
	real := t.TempDir()
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	begin := func(env []string, args ...string) (*Claim, []string, []string, error) {
		l, err := OpenLocks(b)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { l.Close() })
		c := &Claim{Runtime: "claude", Cwd: link, Locks: l, Bindings: b}
		rest, err := c.Begin(args, env)
		if err != nil {
			return c, args, nil, err
		}
		claude, err := NewClaude(c, []string{"claude"}, rest, env, nil, home)
		if err != nil {
			return c, args, nil, err
		}
		return c, args, claude.env, c.pick(t.Context(), claude)
	}
	c, _, env, err := begin([]string{"AGENT_BUS_NAME= #Claude/Mine ", "AGENT_BUS_TOKEN=secret", "CLAUDE_CONFIG_DIR=" + home + "/c"}, "-3", "-n", "title")
	if err != nil {
		t.Fatal(err)
	}
	if want, err := filepath.EvalSymlinks(real); c.Cwd != want || err != nil || c.Explicit != "#claude/mine" || c.Session.Title != "title" || !c.Locks.Holds("claude:"+c.Session.ID) {
		t.Errorf("%q %q %+v", c.Cwd, c.Explicit, c.Session)
	}
	if last := env[len(env)-1]; last != "CLAUDE_CONFIG_DIR="+home+"/c3" || strings.Contains(strings.Join(env, " "), "AGENT_BUS_") {
		t.Error("Claude's environment:", env)
	}
	if info, err := os.Stat(home + "/c3"); err != nil || info.Mode().Perm() != 0o700 {
		t.Error("the account's home:", info, err)
	}
	for _, args := range [][]string{{"--tag"}, {"-2", "-3"}, {"--settings"}, {"--resume"}, {"--resume", "none"}, {"--fresh", "-c"}} {
		if c, _, _, err := begin(nil, args...); err == nil || c.Session.ID != "" {
			t.Error(args, "starts", c.Session.ID)
		}
	}
	// A session of another name is refused, and what was locked is the caller's to close.
	if err := b.Save(night, Binding{"#claude/other", "#claude/other"}); err != nil {
		t.Fatal(err)
	}
	c, _, _, err = begin([]string{"AGENT_BUS_NAME=#claude/mine"}, "--session-id", night)
	if err == nil || !strings.Contains(err.Error(), "different bus name") {
		t.Error(err)
	}
	c.Locks.Close()
	if c, _, _, err := begin(nil, "--session-id", morning); err != nil || c.Saved != nil {
		t.Error(err, c.Saved)
	}
	if c, _, _, err := begin([]string{"AGENT_BUS_NAME=#claude/other"}, "--session-id", night); err != nil || c.Saved == nil || c.Saved.Name != "#claude/other" {
		t.Error("the name from before is lost:", err, c.Saved)
	}
}

func TestANewSessionsID(t *testing.T) {
	seen := map[string]bool{}
	for range 100 {
		id := newSessionID()
		if !regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`).MatchString(id) || seen[id] {
			t.Fatal(id)
		}
		seen[id] = true
	}
}

// A session's token goes to its own bus alone, and another bus's token to that bus.
func TestAStartWithASessionsTokenOnAnotherBus(t *testing.T) {
	asked := 0
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { asked++ }))
	defer other.Close()
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("AGENT_BUS_TLS_FINGERPRINT", "")
	t.Setenv("AGENT_BUS_TOKEN_BUS", busclient.TokenBus("session-token", "/run/session.sock"))
	t.Setenv("AGENT_BUS_TOKEN", "session-token")
	if _, err := NewClaim("claude", other.URL, t.TempDir()); err == nil || !strings.Contains(err.Error(), `"/run/session.sock", not for "`+other.URL) || strings.Contains(err.Error(), "session-token") || asked != 0 {
		t.Error(err, asked)
	}
	t.Setenv("AGENT_BUS_TOKEN", "other-token")
	c, err := NewClaim("claude", other.URL, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	c.Owner.Close()
	c.Locks.Close()
}
