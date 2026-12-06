package main

import (
	"context"
	"encoding/xml"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"os"
	"os/user"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/parf/ai-agent-bus/internal/api"
	"github.com/parf/ai-agent-bus/internal/askai"
)

func TestDarwinUserRunnerOwnerSocket(t *testing.T) {
	t.Setenv("AGENT_BUS_ADDR", "")
	previous := ownerSocketPlatform
	t.Cleanup(func() { ownerSocketPlatform = previous })
	for _, tc := range []struct{ platform, account string }{
		{"darwin", "_agentbusd"}, {"linux", "agent-busd"},
	} {
		ownerSocketPlatform = tc.platform
		want := api.UserSocket(api.SystemRuntimeDir, tc.account)
		if got, root := ownerSocket(); got != want || !root {
			t.Errorf("%s default owner socket = %q, root %v; want %q, root true", tc.platform, got, root, want)
		}
	}
	t.Setenv("AGENT_BUS_ADDR", "/fixture/owner.sock")
	if got, root := ownerSocket(); got != "/fixture/owner.sock" || root {
		t.Fatalf("explicit owner socket = %q, root %v", got, root)
	}
}

func TestDarwinUserRunnerRequiresOrdinaryNamedLogin(t *testing.T) {
	previous := darwinLookupUser
	t.Cleanup(func() { darwinLookupUser = previous })
	for _, tc := range []struct {
		name string
		user user.User
		ok   bool
	}{
		{"alice", user.User{Username: "alice", Uid: "501", Gid: "20", HomeDir: "/Users/Alice Smith"}, true},
		{"alice", user.User{Username: "alice", Uid: "0", Gid: "0", HomeDir: "/var/root"}, false},
		{"daemon", user.User{Username: "daemon", Uid: "200", Gid: "20", HomeDir: "/var/empty"}, false},
		{"alice", user.User{Username: "bob", Uid: "502", Gid: "20", HomeDir: "/Users/bob"}, false},
	} {
		darwinLookupUser = func(string) (*user.User, error) { return &tc.user, nil }
		u, err := darwinUserRunnerFor(tc.name, "node.example")
		if !tc.ok {
			if err == nil {
				t.Errorf("admitted %s as %#v", tc.name, u)
			}
			continue
		}
		if err != nil || u.home != tc.user.HomeDir || u.uid != 501 || u.gid != 20 || u.name != "#runner/alice-user@node.example" {
			t.Fatalf("runner = %#v, error %v", u, err)
		}
	}
}

func TestDarwinUserRunnerTakesADottedLogin(t *testing.T) {
	previous := darwinLookupUser
	t.Cleanup(func() { darwinLookupUser = previous })
	longest := "j" + strings.Repeat(".smith", 5)
	for _, person := range []string{"john.smith", longest} {
		darwinLookupUser = func(string) (*user.User, error) {
			return &user.User{Username: person, Uid: "502", Gid: "20", HomeDir: "/Users/" + person}, nil
		}
		u, err := darwinUserRunnerFor(person, "node.example")
		if err != nil || u.name != "#runner/"+person+"-user@node.example" || askai.RunnerNameOn("darwin", person, "node.example") != u.name {
			t.Fatalf("the runner of %s = %#v, %v; Ask AI expects %q", person, u, err, askai.RunnerNameOn("darwin", person, "node.example"))
		}
		// What setup derives from the login stays usable: the account socket
		// under the macOS path limit, the job label free of the login.
		job := darwinRunnerJob{u: u}
		if socket := api.UserSocket(darwinInstall.run, person); len(socket) > 103 {
			t.Errorf("the account socket of %s has %d bytes: %s", person, len(socket), socket)
		}
		if job.target() != "gui/502/org.agent-bus.user-runner" || !strings.HasSuffix(job.path(), "/Library/LaunchAgents/org.agent-bus.user-runner.plist") {
			t.Errorf("the job of %s = %s at %s", person, job.target(), job.path())
		}
		if !strings.Contains(job.plist("/usr/local/bin/agent-bus-setup"), "<string>/Users/"+person+"</string>") {
			t.Errorf("the job of %s does not name its home", person)
		}
	}
	// Each of these exists as a login, so only the name rule can refuse it.
	darwinLookupUser = func(name string) (*user.User, error) {
		return &user.User{Username: name, Uid: "502", Gid: "20", HomeDir: "/Users/dotted"}, nil
	}
	for _, person := range []string{longest + "x", ".john", "John.Smith", "john smith"} {
		if u, err := darwinUserRunnerFor(person, "node.example"); err == nil || !strings.Contains(err.Error(), "at most 31 characters") {
			t.Errorf("%q was admitted as %#v, or refused without the rule: %v", person, u, err)
		}
	}
	// The Linux rule is unchanged: no dots.
	if personName.MatchString("john.smith") || askai.LoginName("linux", "john.smith") {
		t.Error("a dotted login was admitted on Linux")
	}
}

// J170: the Mac's own daemon had the login parf mapped to parf@localhost.
func TestDarwinUserRunnerGoesOnlyToTheLoginsOwnUser(t *testing.T) {
	u := userRunner{person: "parf", uid: 501, gid: 20, home: "/Users/parf", name: "#runner/parf-user@localhost"}
	for _, tc := range []struct {
		name, accounts string
		users          []string // the bus Users that exist
		want           string   // the refusal, or "" when the plan goes ahead
	}{
		{"mapped to its own name", `{"mappings":[{"account":"parf","principal":"parf"}]}`, []string{"parf"}, ""},
		{"mapped to another principal", `{"mappings":[{"account":"parf","principal":"parf@localhost"}]}`, []string{"parf@localhost"},
			"the login parf is mapped to the bus User parf@localhost"},
		// A bare User of the login's name exists, yet the login is somebody else: never that User's runner.
		{"another principal beside a same-named User", `{"mappings":[{"account":"parf","principal":"parf@localhost"}]}`, []string{"parf", "parf@localhost"},
			"the login parf is mapped to the bus User parf@localhost"},
		// The saved row already matches, but the socket is still the old principal's until a restart.
		{"mapped to its own name, restart pending", `{"mappings":[{"account":"parf","principal":"parf"}],"restart_required":true}`, []string{"parf", "parf@localhost"},
			"restart the daemon"},
		{"another principal, restart pending", `{"mappings":[{"account":"parf","principal":"parf@localhost"}],"restart_required":true}`, []string{"parf"},
			"restart the daemon"},
		{"not mapped", `{"mappings":[{"account":"pat","principal":"parf"}]}`, []string{"parf"}, "the login parf is not mapped to a bus User"},
		{"no mappings at all", `{"mappings":[]}`, []string{"parf"}, "the login parf is not mapped to a bus User"},
		{"a map that cannot be read", ``, []string{"parf"}, "read the daemon's account map"},
	} {
		var asked []string
		ops := hostUserOps{self: "/usr/local/bin/agent-bus-setup", bus: &ownerClient{http: http.Client{Transport: setupLookupTransport(func(r *http.Request) (*http.Response, error) {
			asked = append(asked, r.Method+" "+r.URL.Path+" "+r.URL.Query().Get("name"))
			switch {
			case r.URL.Path == "/accounts" && tc.accounts == "":
				return setupReply(403, `{"error":"not the owner"}`)
			case r.URL.Path == "/accounts":
				return setupReply(200, tc.accounts)
			case r.URL.Path == "/lookup" && slices.Contains(tc.users, r.URL.Query().Get("name")):
				return setupReply(200, `{"name":"`+r.URL.Query().Get("name")+`","kind":"user"}`)
			case r.URL.Path == "/lookup":
				return setupReply(404, `{}`)
			}
			t.Errorf("%s: setup made a call a dry run must not make: %s %s", tc.name, r.Method, r.URL)
			return setupReply(500, `{}`)
		})}}}
		for _, verb := range []string{"install", "enable"} {
			asked = nil
			err := darwinApplyUserRunner(verb, u, ops, false, true)
			if verb == "enable" && tc.want == "" {
				// Nothing is provisioned in this fixture; the map was accepted first.
				if err == nil || !strings.Contains(err.Error(), "is not provisioned") {
					t.Errorf("%s: enable after an accepted map: %v", tc.name, err)
				}
				continue
			}
			if (tc.want == "") != (err == nil) || (err != nil && !strings.Contains(err.Error(), tc.want)) {
				t.Errorf("%s: %s = %v, want %q", tc.name, verb, err, tc.want)
			}
			if err != nil && strings.HasPrefix(tc.want, "the login parf is") && !strings.Contains(err.Error(), "agent-bus-admin account set parf parf") {
				t.Errorf("%s: the refusal does not say how to map the login: %v", tc.name, err)
			}
			if tc.want != "" && slices.Contains(asked, "GET /lookup parf") {
				t.Errorf("%s: %s went on to the same-named User after a refused map: %v", tc.name, verb, asked)
			}
		}
		// Taking a runner away never depends on the map.
		for _, verb := range []string{"disable", "uninstall"} {
			asked = nil
			if err := darwinApplyUserRunner(verb, u, ops, false, true); err != nil || slices.Contains(asked, "GET /accounts ") {
				t.Errorf("%s: %s = %v, calls %v", tc.name, verb, err, asked)
			}
		}
	}
}

func TestDarwinSetupDispatchesOnlyUserRunnerFlags(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"--runner", "install"}, "Linux only: --runner"},
		{[]string{"--runner", "install", "--user-runner", "--purge"}, "--purge goes with --runner uninstall"},
		{[]string{"--runner", "install", "--user-runner", "--upgrade"}, "not --upgrade"},
	} {
		fs := flag.NewFlagSet("setup", flag.ContinueOnError)
		fs.String("runner", "", "")
		fs.String("for", "alice", "")
		fs.Bool("user-runner", false, "")
		fs.Bool("purge", false, "")
		fs.Bool("dry-run", false, "")
		fs.Bool("upgrade", false, "")
		if err := fs.Parse(tc.args); err != nil {
			t.Fatal(err)
		}
		err := darwinSetupWithRunner(fs, darwinInstall, "alice", "", "", "", false, true, &tlsChoice{})
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("%q returned %v, want an error containing %q", tc.args, err, tc.want)
		}
	}
}

func TestDarwinRunnerPlistIsAquaOnly(t *testing.T) {
	u := userRunner{person: "alice", uid: 501, home: "/Users/Alice & Bob"}
	job := darwinRunnerJob{u: u}
	if want := "/Users/Alice & Bob/Library/LaunchAgents/org.agent-bus.user-runner.plist"; job.path() != want {
		t.Fatalf("plist path = %q, want %q", job.path(), want)
	}
	text := job.plist("/usr/local/bin/agent-bus-setup")
	if err := xml.Unmarshal([]byte(text), new(struct{})); err != nil {
		t.Fatalf("invalid plist XML: %v", err)
	}
	for _, want := range []string{
		"<key>Label</key>\n\t<string>org.agent-bus.user-runner</string>",
		"<key>LimitLoadToSessionType</key>\n\t<string>Aqua</string>",
		"<key>WorkingDirectory</key>\n\t<string>/Users/Alice &amp; Bob</string>",
		"<key>ProgramArguments</key>\n\t<array>\n\t\t<string>/usr/local/bin/agent-bus-setup</string>\n\t\t<string>--user-runner-helper</string>\n\t\t<string>launchd-run</string>",
		"<key>RunAtLoad</key>\n\t<true/>",
		"<key>Umask</key>\n\t<integer>63</integer>",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("LaunchAgent lacks %q:\n%s", want, text)
		}
	}
	for _, unexpected := range []string{"<key>UserName</key>", "<key>GroupName</key>", "AGENT_BUS_TOKEN"} {
		if strings.Contains(text, unexpected) {
			t.Fatalf("LaunchAgent contains %q", unexpected)
		}
	}
}

func TestDarwinRunnerPlistPutsHomebrewFirst(t *testing.T) {
	job := darwinRunnerJob{u: userRunner{home: "/Users/alice"}}
	const want = "<key>PATH</key>\n\t<string>/opt/homebrew/bin:/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin</string>"
	if text := job.plist("/usr/local/bin/agent-bus-setup"); !strings.Contains(text, want) {
		t.Fatalf("LaunchAgent PATH does not put Homebrew first:\n%s", text)
	}
}

type fakeRunnerLaunchd struct {
	active, loaded, file bool
	bootoutErr           error
	ops                  []string
}

func (f *fakeRunnerLaunchd) command(_ context.Context, args ...string) error {
	f.ops = append(f.ops, strings.Join(args, " "))
	switch args[0] {
	case "print":
		if !f.active || (strings.Count(args[1], "/") == 2 && !f.loaded) {
			return errLaunchdAbsent
		}
	case "bootout":
		if f.bootoutErr != nil {
			return f.bootoutErr
		}
		if !f.loaded {
			return errLaunchdAbsent
		}
		f.loaded = false
	case "bootstrap":
		if !f.active || !f.file || f.loaded {
			return errors.New("bootstrap requires a desktop, one plist and no existing job")
		}
		f.loaded = true
	default:
		return errors.New("unexpected launchctl operation")
	}
	return nil
}

func (f *fakeRunnerLaunchd) write() error {
	f.ops = append(f.ops, "write plist")
	f.file = true
	return nil
}

func (f *fakeRunnerLaunchd) remove() error {
	f.ops = append(f.ops, "remove plist")
	f.file = false
	return nil
}

func (f *fakeRunnerLaunchd) job() darwinRunnerJob {
	return darwinRunnerJob{u: userRunner{uid: 501, home: "/Users/alice"}, ctl: f.command}
}

func TestDarwinRunnerReinstallBootsOutBeforeBootstrap(t *testing.T) {
	f := &fakeRunnerLaunchd{active: true}
	job := f.job()
	for i := 0; i < 2; i++ {
		if err := job.replace(f.write); err != nil {
			t.Fatalf("install %d: %v", i+1, err)
		}
		if !f.loaded {
			t.Fatalf("install %d left no registered job", i+1)
		}
	}
	want := []string{"write plist", "print gui/501", "bootout gui/501/org.agent-bus.user-runner", "print gui/501/org.agent-bus.user-runner", "bootstrap gui/501 /Users/alice/Library/LaunchAgents/org.agent-bus.user-runner.plist"}
	want = append(want, want...)
	if !slices.Equal(f.ops, want) {
		t.Fatalf("install and reinstall calls:\n got %q\nwant %q", f.ops, want)
	}
}

func TestDarwinRunnerUninstallBootsOutIdempotently(t *testing.T) {
	f := &fakeRunnerLaunchd{active: true, loaded: true, file: true}
	job := f.job()
	for i := 0; i < 2; i++ {
		if err := job.remove(f.remove); err != nil || f.loaded || f.file {
			t.Fatalf("uninstall %d left loaded=%v, plist=%v, error=%v", i+1, f.loaded, f.file, err)
		}
	}
	want := []string{"remove plist", "print gui/501", "bootout gui/501/org.agent-bus.user-runner", "print gui/501/org.agent-bus.user-runner"}
	want = append(want, want...)
	if !slices.Equal(f.ops, want) {
		t.Fatalf("uninstall calls:\n got %q\nwant %q", f.ops, want)
	}
}

func TestDarwinRunnerDefersBootstrapUntilDesktopLogin(t *testing.T) {
	f := &fakeRunnerLaunchd{}
	job := f.job()
	if err := job.replace(f.write); err != nil || f.loaded || !f.file {
		t.Fatalf("offline install: loaded=%v, plist=%v, error=%v", f.loaded, f.file, err)
	}
	if err := job.remove(f.remove); err != nil || f.file {
		t.Fatalf("offline uninstall: plist=%v, error=%v", f.file, err)
	}
	want := []string{"write plist", "print gui/501", "remove plist", "print gui/501"}
	if !slices.Equal(f.ops, want) {
		t.Fatalf("desktop domain absent: got %q, want %q", f.ops, want)
	}
}

func TestDarwinRunnerDoesNotBootstrapAfterFailedBootout(t *testing.T) {
	failure := errors.New("permission denied")
	f := &fakeRunnerLaunchd{active: true, loaded: true, bootoutErr: failure}
	if err := f.job().replace(f.write); !errors.Is(err, failure) {
		t.Fatalf("replace error = %v, want %v", err, failure)
	}
	if len(f.ops) != 3 || !f.loaded {
		t.Fatalf("reinstall continued after failed bootout: %q", f.ops)
	}
}

func TestDarwinLaunchctlOnlyTreatsKnownMissingTargetsAsAbsent(t *testing.T) {
	for _, tc := range []struct {
		verb       string
		code       int
		diagnostic string
		absent     bool
	}{
		{"print", 125, "Could not find domain for user gui: 501", false},
		{"print", int(syscall.ESRCH), "No such process", true},
		{"print", 113, `Could not find service "agent-busd" in domain for system`, true},
		{"print", 113, "another launchctl error", false},
		{"bootout", int(syscall.ESRCH), "No such process", true},
		{"bootout", 113, "Could not find specified service", true},
		{"bootout", 5, "Input/output error", false},
		{"bootstrap", int(syscall.ESRCH), "No such process", false},
	} {
		if got := missingLaunchdTarget(tc.verb, tc.code, tc.diagnostic); got != tc.absent {
			t.Errorf("%s exit %d (%s): absent=%v, want %v", tc.verb, tc.code, tc.diagnostic, got, tc.absent)
		}
	}
}

func TestDarwinLaunchctlReadsOnlyAMissingGUIDomainAsNoSession(t *testing.T) {
	const observed = "Could not print domain: 125: Domain does not support specified action"
	for _, tc := range []struct {
		args       []string
		code       int
		diagnostic string
		absent     bool
	}{
		{[]string{"print", "gui/502/" + darwinRunnerLabel}, 125, observed + "\n", true},
		{[]string{"print", "gui/502"}, 125, "Could not find domain for user gui: 502", true},
		{[]string{"print", "gui/502/" + darwinRunnerLabel}, 125, "Domain does not support specified action", false},
		{[]string{"print", "gui/502/" + darwinRunnerLabel}, 125, "Could not print domain: 125: something else", false},
		{[]string{"print", "gui/502/" + darwinRunnerLabel}, 113, observed, false},
		{[]string{"print", "system/agent-busd"}, 125, observed, false},
		{[]string{"print", "system/agent-busd"}, 125, "Could not find domain for system", false},
		{[]string{"bootout", "gui/502/" + darwinRunnerLabel}, 125, observed, false},
	} {
		if got := missingLaunchdDomain(tc.args, tc.code, tc.diagnostic); got != tc.absent {
			t.Errorf("%q exit %d (%s): no session=%v, want %v", tc.args, tc.code, tc.diagnostic, got, tc.absent)
		}
	}
}

// A user whose login ends between the domain print and the job print has no
// session: resume stops there rather than bootstrapping into nothing.
func TestDarwinRunnerResumeStopsWhenTheSessionEndsBetweenPrints(t *testing.T) {
	var ops []string
	job := darwinRunnerJob{u: userRunner{uid: 501, home: "/Users/alice"}, ctl: func(_ context.Context, args ...string) error {
		ops = append(ops, strings.Join(args, " "))
		if args[0] == "print" && args[1] == "gui/501" {
			return nil
		}
		if args[0] == "print" {
			return errLaunchdNoDomain
		}
		return fmt.Errorf("unexpected launchctl %q", args)
	}}
	if err := job.resumeUpgrade(t.Context()); err != nil {
		t.Fatalf("resume returned %v", err)
	}
	want := []string{"print gui/501", "print gui/501/" + darwinRunnerLabel}
	if !slices.Equal(ops, want) {
		t.Fatalf("resume calls = %q, want %q", ops, want)
	}
}

func TestDarwinLaunchctlLoadsPlistAsTheLoginUser(t *testing.T) {
	u := userRunner{person: "alice", home: "/Users/Alice Smith", uid: 501}
	ctl, sudo, env := tool("launchctl"), tool("sudo"), tool("env")
	want := []string{ctl, "asuser", "501", sudo, "-n", "-u", "alice", "--", env, "-i",
		"HOME=/Users/Alice Smith", "PATH=/usr/local/bin:/usr/bin:/bin", "LANG=C.UTF-8", "LC_ALL=C",
		ctl, "bootstrap", "gui/501", "/Users/Alice Smith/Library/LaunchAgents/org.agent-bus.user-runner.plist"}
	if got := darwinLaunchctlArgv(u, "bootstrap", "gui/501", (darwinRunnerJob{u: u}).path()); !slices.Equal(got, want) {
		t.Fatalf("bootstrap argv:\n got %q\nwant %q", got, want)
	}
}

func TestDarwinRunnerPlistWriteIsPrivateAndReplacesTheEntry(t *testing.T) {
	home := t.TempDir()
	file := filepath.Join(home, darwinRunnerPlist)
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(t.TempDir(), "other.plist")
	if err := os.WriteFile(target, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, file); err != nil {
		t.Fatal(err)
	}
	if err := writeDarwinRunnerPlist(home, []byte("launch agent")); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Lstat(file)
	if err != nil || !fi.Mode().IsRegular() || fi.Mode().Perm() != 0o600 {
		t.Fatalf("plist stat = %v, %v", fi, err)
	}
	if data, err := os.ReadFile(target); err != nil || string(data) != "keep" {
		t.Fatalf("write reached the link target: %q, %v", data, err)
	}
	for i := 0; i < 2; i++ {
		if err := removeDarwinRunnerPlist(home); err != nil {
			t.Fatalf("remove %d: %v", i+1, err)
		}
	}
	if _, err := os.Lstat(file); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("plist remains after removal: %v", err)
	}
}

func TestDarwinRunnerCommandReadsOnlyAPrivateToken(t *testing.T) {
	u := userRunner{home: t.TempDir()}
	if err := os.MkdirAll(u.state(), 0o700); err != nil {
		t.Fatal(err)
	}
	// Exactly 0700, as setup leaves it on macOS. Linux gives a directory made
	// under a setgid TMPDIR, such as the repository's tmp/, the setgid bit,
	// and the runner rightly refuses anything but 0700 (J211).
	if err := os.Chmod(u.state(), 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(u.state(), "runner.env")
	const token = "0a1b2c3d"
	if err := os.WriteFile(path, []byte("AGENT_BUS_TOKEN="+token+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	const exe = "/usr/local/bin/agent-bus-runner"
	const sockets = "/usr/local/var/run/agent-bus"
	argv, env, err := darwinRunnerCommand(u.home, exe, sockets)
	wantArgv := []string{exe, "--agents", u.agents(), "--host", u.state()}
	if err != nil || !slices.Equal(argv, wantArgv) {
		t.Fatalf("runner argv = %q, error %v, want %q", argv, err, wantArgv)
	}
	for _, want := range []string{"AGENT_BUS_TOKEN=" + token, "AGENT_BUS_ADDR=" + sockets + "/bus.sock", "PATH=/opt/homebrew/bin:/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin"} {
		if !slices.Contains(env, want) {
			t.Fatalf("runner environment lacks %q", want)
		}
	}
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := darwinRunnerCommand(u.home, exe, sockets); err == nil {
		t.Fatal("runner accepted a token file readable by others")
	}
}
