package launcher

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestTheHomeOfEachAccount(t *testing.T) {
	for _, c := range []struct {
		configured, flag string
		to               int
		want             string
	}{
		{"", "", 2, "/h/.claude2"},
		{"", "", 1, ""},
		{"", "-4", 2, "/h/.claude2"},
		{"", "-4", 1, ""},
		{"/h/.claude4/", "", 2, "/h/.claude2"},
		{"/h/.claude4", "", 1, ""},
		{"/x/.claude4", "", 1, "/x/.claude"},
		{"/x/.claude4", "", 3, "/x/.claude3"},
		{"/x/mine", "", 3, "/x/mine3"},
		{"/x/mine", "", 1, "/x/mine"},
	} {
		c1 := &Claude{person: "/h", base: configBase(c.configured, "/h", c.flag != "")}
		if got := c1.accountDir(c.to); got != c.want {
			t.Errorf("%+v: %s", c, got)
		}
	}
	env := accountEnv([]string{"A=1", "CLAUDE_CONFIG_DIR=/x", "REALTY_ACCOUNT=claude-4", "RG_ACCOUNT=mine"}, Account{Number: 1})
	if !slices.Equal(env, []string{"A=1", "REALTY_ACCOUNT=claude-1", "RG_ACCOUNT=mine"}) {
		t.Errorf("%q", env)
	}
	for descr, want := range map[string]string{"x, account claude-4": "x, account claude-2", "account claude-4, x": "account claude-4, x", "": ""} {
		if got := accountDescr(descr, 2); got != want {
			t.Errorf("%q: %q", descr, got)
		}
	}
}

// A reset brings the session to another account, and one that fails brings nothing.
func TestAResetOntoAnotherAccount(t *testing.T) {
	t.Parallel()
	o := newOffice(t).whole(t)
	home := t.TempDir()
	manifest := filepath.Join(home, "ours")
	write(t, filepath.Join(manifest, "plugin/.claude-plugin/plugin.json"), "exec agent-bus connector")
	for _, n := range []string{"2", "4", "5"} { // 5 has no plugin, and none can be had here
		write(t, filepath.Join(home, ".claude"+n, ".claude.json"), "{}")
		if n != "5" {
			write(t, filepath.Join(home, ".claude"+n, "plugins/known_marketplaces.json"), `{"agent-bus-local":{"source":{"path":"`+manifest+`"}}}`)
			write(t, filepath.Join(home, ".claude"+n, "plugins/installed_plugins.json"), `{"plugins":{"agent-bus@agent-bus-local":[{}]}}`)
		}
	}
	s := o.open("go", `echo "$CLAUDE_CONFIG_DIR $REALTY_ACCOUNT $RG_ACCOUNT" >"$HOME/account"; exec sleep 50`, `exec "$@" -4 --descr "work, account claude-4"`,
		"CLAUDE_CONFIG_DIR="+filepath.Join(home, ".claude"), "REALTY_ACCOUNT=claude-4", "RG_ACCOUNT=claude-4", "TERM=xterm")
	pid := s.up("up")
	is := func(what, n, glyph string) {
		t.Helper()
		// The stand-in says that it is up before it writes this.
		want, got := filepath.Join(home, ".claude"+n)+" claude-"+n+" claude-"+n+"\n", ""
		for end := time.Now().Add(5 * time.Second); got != want && time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
			said, _ := os.ReadFile(filepath.Join(s.home, "account"))
			got = string(said)
		}
		if got != want {
			t.Errorf("%s: Claude has %s", what, got)
		}
		if record, file := o.records()[mine].Descr, s.session()["AGENT_BUS_DESCR"]; record != "work, account claude-"+n || file != record {
			t.Errorf("%s: the record says %q, the file %q", what, record, file)
		}
		s.says("\x1b]0;" + glyph + " mine\a")
	}
	is("at the start", "4", "🔷")
	if s.session()["AGENT_BUS_RESET_ACCOUNT"] != "1" {
		t.Error("ab_reset does not know that it may ask for an account")
	}
	env := s.session()
	ask := func(account any) (int, string) {
		return s.ask(map[string]any{"name": env["AGENT_BUS_NAME"], "proof": env["AGENT_BUS_RESET_PROOF"], "account": account})
	}
	for _, c := range []struct {
		account any
		status  int
		want    string
	}{
		{3, 409, "account 3 has no home at " + home + "/.claude3; start ab-claude -3 there and log in first; nothing was reset"},
		{6, 400, "account must be an integer from 1 to 5; nothing was reset"},
		{1.5, 400, "account must be an integer from 1 to 5; nothing was reset"},
		{"2", 400, "account must be an integer from 1 to 5; nothing was reset"},
		{nil, 400, "account must be an integer from 1 to 5; nothing was reset"},
	} {
		if status, said := ask(c.account); status != c.status || strings.TrimSpace(said) != c.want {
			t.Errorf("account %v: %d %s", c.account, status, said)
		}
	}
	reset := func(account int) {
		t.Helper()
		status, id := ask(account)
		if status == 200 {
			status, id = s.ask(map[string]any{"commit": id})
		}
		if status != 204 {
			t.Fatal("not reset:", status, id)
		}
		pid = s.again(pid)
	}

	old := s.session()["AGENT_BUS_SESSION_ID"]
	reset(2)
	id := s.session()["AGENT_BUS_SESSION_ID"]
	is("on account 2", "2", "🔶")
	s.says(": new session " + id + ", was " + old + ", account 4 → 2: " + home + "/.claude2")
	if id == old || !strings.Contains(text(t, filepath.Join(home, ".claude2/.claude.json")), "hasTrustDialogAccepted") {
		t.Error("the new account asks, or the conversation is the old one")
	}

	cwd, _ := os.Getwd()
	write(t, filepath.Join(ProjectDir(filepath.Join(home, ".claude2"), cwd), id+".jsonl"), "{}\n")
	back := func(what string) {
		t.Helper()
		is(what, "2", "🔶")
		s.says("resuming the previous session " + id + " on account 2, not a new one")
		if args := s.args(); !slices.Contains(args, "--resume") || !slices.Contains(args, id) || s.session()["AGENT_BUS_SESSION_ID"] != id {
			t.Errorf("%s: Claude has %q", what, args)
		}
	}
	reset(5)
	back("no plugin there")
	os.Chmod(o.dir, 0o500) // no lock for the new conversation, after all else is done
	reset(4)
	os.Chmod(o.dir, 0o700)
	back("no new conversation")

	s.cmd.Process.Signal(syscall.SIGTERM)
	s.code()
	s.left()
}
