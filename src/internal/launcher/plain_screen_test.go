package launcher

import (
	"errors"
	"net"
	"os"
	"os/user"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
)

// Without a bus only the program runs: with no name, no lock and nothing of the bus.
func TestAStartWithoutABus(t *testing.T) {
	t.Parallel()
	const env = `env > "$HOME/env"; `
	for _, c := range []struct {
		what, claude, shell, says string
		code                      int
		args                      string // of the last run
		more                      []string
	}{
		{"the first conversation", env + "exit 4", withPrompt, "starting a plain runtime session", 4, "--settings S --permission-mode auto --model opus first prompt -- second prompt", nil},
		{"the newest one", `mkdir -p "$T"; echo {} > "$T/` + night + `.jsonl"; [ -e "$HOME/crashed" ] && exit 0; echo > "$HOME/crashed"; exit 3`, `exec "$@" --restart --model opus "first prompt"`, "Claude exited (3); restarting in 0.1s", 0, "--continue --model opus --settings S --permission-mode auto", nil},
		{"one of its own", `[ -e "$HOME/crashed" ] && exit 0; echo > "$HOME/crashed"; exit 3`, `exec "$@" --restart --session-id ` + night, "restarting", 0, "--session-id " + night + " --settings S --permission-mode auto", nil},
		{"what no named session can have", "", `exec "$@" --remote-control --fork-session --resume`, "", 0, "--remote-control --fork-session --resume --settings S --permission-mode auto", nil},
		{"development channels", "", `exec "$@" --dangerously-load-development-channels=x`, "development channels are not supported", 1, "", nil},
		{"--fresh", "", `exec "$@" --fresh`, "--fresh starts a named session, and the bus is not configured", 1, "", nil},
		{"--take-over", "", `exec "$@" --take-over`, "--take-over does nothing", 0, "--settings S --permission-mode auto", nil},
		{"a token", "", "", "no agent-bus daemon found", 1, "", []string{"AGENT_BUS_TOKEN=x"}},
		{"an address", "", "", "", 9, "", []string{"AGENT_BUS_ADDR=/nowhere/bus.sock"}},
		{"an option that the launcher does not know", `[ -e "$HOME/crashed" ] && exit 0; echo > "$HOME/crashed"; exit 3`, `exec "$@" --restart --unknown value -- prompt`, "Claude exited (3); restarting in 0.1s", 0, "--unknown value --settings S --permission-mode auto", nil},
	} {
		t.Run(c.what, func(t *testing.T) {
			t.Parallel()
			o := newOffice(t)
			cwd, _ := os.Getwd()
			cwd, _ = filepath.EvalSymlinks(cwd)
			claude := strings.ReplaceAll(c.claude, "$T", "$HOME/.claude/projects/"+filepath.Base(ProjectDir("", cwd)))
			s := o.open("go", claude, c.shell, append([]string{"RUN_PLAIN=1", "AGENT_BUS_TOKEN=", "AGENT_BUS_ADDR="}, c.more...)...)
			if code := s.code(); code != c.code {
				t.Error("exit code", code, s.said())
			}
			s.says(c.says)
			if c.args == "" {
				if s.pid("up") != 0 {
					t.Error("Claude ran")
				}
				return
			}
			args := s.args()
			if i := slices.Index(args, "--settings"); i >= 0 {
				args[i+1] = "S"
			}
			got := strings.Join(args, " ")
			want := strings.Fields(c.args)
			if g := strings.Fields(got); !slices.Equal(slices.Sorted(slices.Values(g)), slices.Sorted(slices.Values(want))) {
				t.Errorf("Claude has %q", args)
			}
			text, _ := os.ReadFile(filepath.Join(s.home, "env"))
			for line := range strings.Lines(string(text)) {
				if strings.HasPrefix(line, "AGENT_BUS_") && !strings.HasPrefix(line, "AGENT_BUS_TITLE_OWNER=") {
					t.Error("Claude has", line)
				}
			}
			if _, err := os.Stat(filepath.Join(o.dir, "runs")); err == nil {
				t.Error("a run directory")
			}
			s.o.noLocks()
		})
	}
	t.Run("a signal", func(t *testing.T) {
		t.Parallel()
		s := newOffice(t).open("go", "exec sleep 50", "", "RUN_PLAIN=1", "AGENT_BUS_TOKEN=", "AGENT_BUS_ADDR=")
		s.up("up")
		s.cmd.Process.Signal(syscall.SIGTERM)
		if code := s.code(); code != 143 || s.alive() {
			t.Error("exit code", code)
		}
	})
}

// A bus that is there and cannot be used is no reason to start without one.
func TestABusThatIsDownIsNotNone(t *testing.T) {
	account, err := user.Current()
	if err != nil {
		t.Fatal(err)
	}
	for what, says := range map[string]string{"nobody serves it": "connection refused", "an open directory": "other-writable", "no socket": "starting a plain"} {
		t.Run(what, func(t *testing.T) {
			run := t.TempDir()
			dir := filepath.Join(run, "agent-bus")
			if err := errors.Join(os.Chmod(run, 0o700), os.Mkdir(dir, 0o700)); err != nil {
				t.Fatal(err)
			}
			if socket := filepath.Join(dir, "user-"+account.Username+".sock"); what == "no socket" {
				err = os.WriteFile(socket, nil, 0o600)
			} else {
				l, err := net.ListenUnix("unix", &net.UnixAddr{Name: socket, Net: "unix"})
				if err != nil {
					t.Fatal(err)
				}
				l.SetUnlinkOnClose(false)
				l.Close()
			}
			if what == "an open directory" {
				err = os.Chmod(dir, 0o777)
			}
			if err != nil {
				t.Fatal(err)
			}
			s := newOffice(t).open("go", "", "", "RUN_PLAIN=1", "AGENT_BUS_TOKEN=", "AGENT_BUS_ADDR=", "XDG_RUNTIME_DIR="+run, "AB_GO_TEST_HOST_XDG_RUNTIME_DIR="+os.Getenv("AB_GO_TEST_HOST_XDG_RUNTIME_DIR"))
			if code := s.code(); (code == 0) != (what == "no socket") {
				t.Error("exit code", code)
			}
			if s.says(says); (s.pid("up") != 0) != (what == "no socket") {
				t.Error("Claude ran, or did not:", s.said())
			}
		})
	}
}

func TestTheFolderOption(t *testing.T) {
	was, _ := os.Getwd()
	defer os.Chdir(was)
	t.Setenv("PWD", was)
	root, _ := filepath.EvalSymlinks(t.TempDir())
	for _, dir := range []string{"real/in", "real/beside", "links/beside"} {
		if err := os.MkdirAll(filepath.Join(root, dir), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	link := filepath.Join(root, "links/in")
	if err := os.Symlink(filepath.Join(root, "real/in"), link); err != nil {
		t.Fatal(err)
	}
	os.Chdir(link)
	os.Setenv("PWD", link)
	c := &Claim{}
	if err := c.In("../beside"); err != nil || c.Cwd != filepath.Join(root, "real/beside") {
		t.Error("from a link:", c.Cwd, err)
	}
	if now, _ := os.Getwd(); now != c.Cwd || os.Getenv("PWD") != now {
		t.Error("it works in", now)
	}
	// The name goes, and not what the link leads to.
	if err := c.In(link + "/.."); err != nil || c.Cwd != filepath.Dir(link) {
		t.Errorf("above a link: %s, %v", c.Cwd, err)
	}
	if err := c.In(link); err != nil || c.Cwd != filepath.Join(root, "real/in") {
		t.Error("a link:", c.Cwd, err)
	}
	if _, err := Enter("nowhere"); err == nil {
		t.Error("a folder that is not there")
	}
}

// A bus that is away ends the start before a server of the runtime runs: that would
// have made a conversation already.
func TestTheBusIsAskedBeforeAServerStarts(t *testing.T) {
	t.Parallel()
	o := newOffice(t).whole(t)
	o.fail("/status", 0, refusedHow)
	s := o.open("go", "exit 0", "", "RUN_SERVER=run")
	if code := s.code(); code != 1 {
		t.Error("exit code", code)
	}
	s.says("not today")
	if text, err := os.ReadFile(filepath.Join(s.home, "server")); err == nil && strings.Contains(string(text), "open ") {
		t.Errorf("the server was asked: %s", text)
	}
	s.left()
}
