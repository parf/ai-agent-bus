package main

import (
	"context"
	"encoding/xml"
	"flag"
	"io"
	"net"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"github.com/parf/ai-agent-bus/internal/api"
	"github.com/parf/ai-agent-bus/internal/authkeys"
	"github.com/parf/ai-agent-bus/internal/protocol"
)

func TestDarwinAcceptanceCleanupStubs(t *testing.T) {
	cmd := exec.Command("python3", "-B", "../../acceptance/test_mac2_cleanup.py")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("macOS acceptance cleanup: %v\n%s", err, out)
	}
}

// fakeDarwin records the system commands the macOS setup would run, in a
// layout under a test directory.
func fakeDarwin(t *testing.T) (darwinLayout, *[]string) {
	t.Helper()
	root := t.TempDir()
	if err := os.Chmod(root, 0o700); err != nil {
		t.Fatal(err)
	}
	parentChain, roleIDs := darwinInstallParentChain, darwinRoleIDs
	darwinInstallParentChain = func(path string) error {
		return darwinProtectedParents(path, root, uint32(os.Geteuid()), true)
	}
	darwinRoleIDs = func(string) (int, int, error) { return os.Geteuid(), os.Getegid(), nil }
	t.Cleanup(func() { darwinInstallParentChain, darwinRoleIDs = parentChain, roleIDs })
	l := darwinLayout{
		account: "_agentbusd-test",
		home:    filepath.Join(root, "var/agent-bus/daemon"),
		run:     filepath.Join(root, "var/run/agent-bus"),
		plist:   filepath.Join(root, "agent-busd.plist"),
		label:   "agent-busd",
	}
	var ran []string
	saved := darwinCommand
	darwinCommand = func(stdin []byte, name string, args ...string) error {
		ran = append(ran, name+" "+strings.Join(args, " "))
		return nil
	}
	savedLaunchctl := daemonLaunchctl
	daemonLaunchctl = func(_ context.Context, args ...string) error {
		ran = append(ran, "launchctl "+strings.Join(args, " "))
		if args[0] == "print" {
			return errLaunchdAbsent
		}
		return nil
	}
	t.Cleanup(func() {
		darwinCommand = saved
		daemonLaunchctl = savedLaunchctl
	})
	return l, &ran
}

// The launchd job runs the daemon as its own account, never root, on the
// layout's database and socket; it is a well-formed property list.
func TestDarwinJobRunsTheDaemonAsItsAccount(t *testing.T) {
	l, _ := fakeDarwin(t)
	job := l.launchdJob("/usr/local/lib/agent-bus/current/agent-busd", "127.0.0.1:6767", "alice", "/etc/agent-bus/tls")
	if err := xml.Unmarshal([]byte(job), new(struct{})); err != nil {
		t.Fatalf("the job is not well-formed XML: %v\n%s", err, job)
	}
	for _, want := range []string{
		"<key>UserName</key>\n\t<string>" + l.account + "</string>",
		"<key>GroupName</key>\n\t<string>" + l.account + "</string>",
		"<string>" + filepath.Join(l.home, "agent-bus.db") + "</string>",
		"<string>" + filepath.Join(l.run, "bus.sock") + "</string>",
		"<string>--tls-dir</string>\n\t\t<string>/etc/agent-bus/tls</string>",
		"<key>Umask</key>\n\t<integer>63</integer>",
		"<key>KeepAlive</key>\n\t<true/>",
	} {
		if !strings.Contains(job, want) {
			t.Fatalf("the job lacks %q:\n%s", want, job)
		}
	}
	if strings.Contains(job, "<string>root</string>") {
		t.Fatalf("the job names root:\n%s", job)
	}
}

func TestDarwinSystemJobNamesSSHKeyFileAndTokenHelper(t *testing.T) {
	const daemon = "/usr/local/lib/agent-bus/current/agent-busd"
	job := darwinInstall.launchdJob(daemon, "127.0.0.1:6767", "parf", "")
	args, err := plistDaemonArgs([]byte(job))
	if err != nil {
		t.Fatal(err)
	}
	for flag, path := range map[string]string{
		"--ssh-keys":  "/usr/local/var/agent-bus/daemon/.ssh/authorized_keys",
		"--ssh-token": "/usr/local/lib/agent-bus/current/agent-bus-token",
	} {
		i := slices.Index(args, flag)
		if i < 0 || i+1 == len(args) || args[i+1] != path || slices.Contains(args[i+1:], flag) {
			t.Errorf("ProgramArguments = %q, want exactly one %s with path %s", args, flag, path)
		}
	}
}

func TestDarwinFirstUserAdminKeyIdentifiesItsOwner(t *testing.T) {
	// firstUser calls agent-bus-admin user add with --admin. That command
	// uses its own executable as the forced command passed to authkeys.Line.
	const admin = "/usr/local/lib/agent-bus/current/agent-bus-admin"
	line, err := authkeys.Line(admin, "parf", darwinFixturePublicKey)
	if err != nil {
		t.Fatal(err)
	}
	if want := `restrict,command="/usr/local/lib/agent-bus/current/agent-bus-admin parf" ` + darwinFixturePublicKey; line != want {
		t.Fatalf("enrolled key line = %q, want %q", line, want)
	}
	if name, program := authkeys.Whose(line); name != "parf" || program != "agent-bus-admin" {
		t.Fatalf("backup reads owner %q and program %q, want parf and agent-bus-admin", name, program)
	}
}

// install makes the home private and the socket directory walkable, both the
// account's; initializes the database as that account; writes the job before
// loading it into launchd.
func TestDarwinInstallKeepsStoragePrivateToTheAccount(t *testing.T) {
	l, ran := fakeDarwin(t)
	// An existing account, so no dscl is run: that is ensureAccount's test.
	u, err := user.Current()
	if err != nil {
		t.Skip(err)
	}
	cur := u.Username
	l.account = cur
	oldLookup := darwinLookupGroup
	darwinLookupGroup = func(name string) (*user.Group, error) { return &user.Group{Name: name, Gid: u.Gid}, nil }
	t.Cleanup(func() { darwinLookupGroup = oldLookup })
	job := l.launchdJob("/x/agent-busd", "127.0.0.1:6767", "alice", "")
	// As strict a umask as a root shell may have: the modes are set, not asked.
	defer syscall.Umask(syscall.Umask(0o077))
	if err := l.install("/x/agent-busd", mustName(t, "alice"), &tlsChoice{mode: "off", dir: filepath.Join(t.TempDir(), "tls")}, job); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]os.FileMode{l.home: 0o700, filepath.Join(l.home, "logs"): 0o700, l.run: 0o711} {
		st, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		owner := st.Sys().(*syscall.Stat_t)
		if st.Mode().Perm() != want || int(owner.Uid) != os.Geteuid() || int(owner.Gid) != os.Getegid() {
			t.Fatalf("%s: mode %#o, owner %d:%d, want %#o and the role account", path, st.Mode().Perm(), owner.Uid, owner.Gid, want)
		}
	}
	// The account is not their owner, so it reaches its home and its sockets
	// only if every directory setup made on the way lets others pass.
	top := filepath.Dir(filepath.Dir(filepath.Dir(l.home)))
	for _, p := range []string{filepath.Join(top, "var"), filepath.Dir(l.home), filepath.Dir(l.run)} {
		st, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		if st.Mode().Perm() != 0o755 {
			t.Fatalf("%s, made on the way to the account's directories, is %#o: the account cannot pass through it", p, st.Mode().Perm())
		}
	}
	got, _ := os.ReadFile(l.plist)
	if string(got) != job {
		t.Fatalf("the job written is not the job given")
	}
	want := []string{
		"sudo -n -u " + cur + " /x/agent-busd --owner alice --db " + filepath.Join(l.home, "agent-bus.db") + " --init",
		"launchctl bootout system/agent-busd",
		"launchctl print system/agent-busd",
		"launchctl bootstrap system " + l.plist,
	}
	if strings.Join(*ran, "\n") != strings.Join(want, "\n") {
		t.Fatalf("ran:\n%s\nwant:\n%s", strings.Join(*ran, "\n"), strings.Join(want, "\n"))
	}
}

// A missing account is made a hidden role account with no shell or password,
// under one id free as both user and group.
func TestDarwinAccountIsAHiddenRoleAccount(t *testing.T) {
	l, ran := fakeDarwin(t)
	if err := l.ensureAccount(); err != nil {
		t.Fatal(err)
	}
	all := strings.Join(*ran, "\n")
	id := ""
	for _, c := range *ran {
		if f := strings.Fields(c); len(f) == 6 && f[4] == "UniqueID" {
			id = f[5]
		}
	}
	n, err := strconv.Atoi(id)
	if err != nil || n < 200 || n >= 400 {
		t.Fatalf("UniqueID %q is not a role-account id:\n%s", id, all)
	}
	u := "dscl . -create /Users/" + l.account
	for _, want := range []string{
		"dscl . -create /Groups/" + l.account + " PrimaryGroupID " + id,
		u + " PrimaryGroupID " + id,
		u + " UserShell /usr/bin/false",
		u + " Password *",
		u + " IsHidden 1",
		u + " NFSHomeDirectory " + l.home,
	} {
		if !strings.Contains(all, want+"\n") && !strings.HasSuffix(all, want) {
			t.Fatalf("no %q in:\n%s", want, all)
		}
	}
}

// Linux-only options are refused on macOS rather than ignored.
func TestDarwinRefusesLinuxOnlyOptions(t *testing.T) {
	fs := flag.NewFlagSet("setup", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.String("owner", "", "")
	fs.String("runner", "", "")
	fs.Bool("upgrade", false, "")
	if err := fs.Parse([]string{"--owner", "alice"}); err != nil {
		t.Fatal(err)
	}
	if err := darwinRefusesFlags(fs); err != nil {
		t.Fatalf("--owner refused: %v", err)
	}
	if err := fs.Parse([]string{"--runner", "install", "--upgrade"}); err != nil {
		t.Fatal(err)
	}
	if err := darwinRefusesFlags(fs); err == nil || !strings.Contains(err.Error(), "Linux only: --runner, --upgrade") {
		t.Fatalf("Linux-only options: %v", err)
	}
}

func mustName(t *testing.T, s string) protocol.Name {
	t.Helper()
	n, err := protocol.ParseName(s)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// The admin helper's Linux account default must not redirect the reduced
// install: its explicit home and socket belong to the new macOS role account.
func TestDarwinFirstUserUsesTheRoleAccountsHomeAndSocket(t *testing.T) {
	l, ran := fakeDarwin(t)
	parent := "../../../tmp"
	if _, err := os.Stat(parent); os.IsNotExist(err) {
		if err := os.MkdirAll(parent, 0700); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Remove(parent) })
	} else if err != nil {
		t.Fatal(err)
	}
	short, err := os.MkdirTemp(parent, "m2-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(short)
	l.run, err = filepath.Abs(short)
	if err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("unix", api.UserSocket(l.run, l.account))
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	key := []byte(darwinFixturePublicKey + "\n")
	if err := l.firstUser("/package/agent-busd", mustName(t, "alice"), key); err != nil {
		t.Fatal(err)
	}
	want := "sudo -n -u " + l.account + " " + tool("env") + " AGENT_BUS_HOME=" + l.home + " AGENT_BUS_ADDR=" + api.UserSocket(l.run, l.account) + " /package/agent-bus-admin user add alice - --admin"
	if len(*ran) != 1 || (*ran)[0] != want {
		t.Fatalf("first-user admin must stay in the macOS role account: got %v, want %s", *ran, want)
	}
}
