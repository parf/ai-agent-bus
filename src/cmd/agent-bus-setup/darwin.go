package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"html"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/parf/ai-agent-bus/internal/api"
	"github.com/parf/ai-agent-bus/internal/protocol"
	"github.com/parf/ai-agent-bus/internal/tlsdir"
	"golang.org/x/sys/unix"
)

// The reduced setup on macOS (docs/07-setup.md#macos): one dedicated account,
// a launchd job for the daemon, its storage private to that account, TLS as
// on Linux. The daemon grants mapped logins access to their account sockets
// with an ACL. Setup keeps its reduced scope without per-role accounts or
// cgroup limits; the Web Face and the admin MCP share one role account of
// their own (darwin_faces.go).
type darwinLayout struct {
	account string // the daemon's account, a hidden role account
	login   string // the installer account to map on a fresh database
	home    string // its home: the database and the logs, 0700
	run     string // the sockets, 0711
	plist   string // the launchd job
	label   string
	root    string // release trees and current; empty: installRoot
	bin     string // command links; empty: installBin
	domain  string // launchd domain of the daemon job; empty: system
	lock    string // the upgrade and recovery lock; empty: darwinUpgradeLock
	// parentCheck admits a path setup writes; nil: the root-owned chain.
	parentCheck func(string) error
	self        bool // the daemon runs as the installing login: no role account
}

const darwinUpgradeLock = "/var/run/agent-bus-setup-upgrade.lock"

var darwinInstall = darwinLayout{
	account: "_agentbusd",
	home:    "/usr/local/var/agent-bus/daemon",
	run:     api.SystemRuntimeDir,
	plist:   "/Library/LaunchDaemons/agent-busd.plist",
	label:   "agent-busd",
	domain:  "system",
	lock:    darwinUpgradeLock,
}

// releasePaths is the layout's release root and command links, guarded by
// its parentCheck when the layout has its own. The root install's checks run
// through checkSetupParents and the protected executable instead.
func (l darwinLayout) releasePaths() releasePaths {
	p := systemReleasePaths()
	if l.root != "" {
		p.root = l.root
	}
	if l.bin != "" {
		p.bin = l.bin
	}
	p.guard = l.parentCheck
	return p
}

func (l darwinLayout) launchdDomain() string {
	if l.domain == "" {
		return "system"
	}
	return l.domain
}

func (l darwinLayout) upgradeLock() string {
	if l.lock == "" {
		return darwinUpgradeLock
	}
	return l.lock
}

// checkParents is the layout's write check, read when called so a test's
// replacement of the root chain applies.
func (l darwinLayout) checkParents(path string) error {
	if l.parentCheck != nil {
		return l.parentCheck(path)
	}
	return darwinInstallParentChain(path)
}

// darwinCommand runs one system command for the macOS setup; a test records
// them instead.
var darwinCommand = runIn

var daemonLaunchctl launchdControl = func(ctx context.Context, args ...string) error {
	return runLaunchctl(ctx, append([]string{tool("launchctl")}, args...), args)
}

// Directory lookups are injectable alongside the command runner: tests never
// read or modify a real role account.
var darwinLookupUser = user.Lookup
var darwinLookupGroup = user.LookupGroup

// The flags the reduced setup takes; anything else is Linux-only.
var darwinFlags = map[string]bool{"owner": true, "addr": true, "exec": true, "key": true, "print-unit": true, "dry-run": true,
	"tls": true, "tls-cert": true, "tls-key": true, "tls-chain": true, "tls-name": true}

func darwinRefusesFlags(fs *flag.FlagSet) error {
	var linux []string
	fs.Visit(func(f *flag.Flag) {
		if !darwinFlags[f.Name] {
			linux = append(linux, "--"+f.Name)
		}
	})
	if len(linux) != 0 {
		return fmt.Errorf("on macOS setup does the reduced install only (docs/07-setup.md#macos); Linux only: %s", strings.Join(linux, ", "))
	}
	return nil
}

func (l darwinLayout) daemonArgs(exe, addr, owner, tlsDir string) []string {
	args := []string{exe, "--addr", addr, "--socket", filepath.Join(l.run, "bus.sock"),
		"--db", filepath.Join(l.home, "agent-bus.db"), "--log-dir", filepath.Join(l.home, "logs"), "--owner", owner}
	if tlsDir != "" {
		args = append(args, "--tls-dir", tlsDir)
	}
	// The daemon already gives its own OS account the Owner socket.
	if l.login != "" && l.login != l.account {
		args = append(args, "--user", l.login+"="+owner)
	}
	return args
}

// daemonSSHArgs points both system jobs at their daemon account's enrolled
// keys and the credential wrapper beside the daemon executable.
func daemonSSHArgs(exe, home string) []string {
	return []string{
		"--ssh-keys", filepath.Join(home, ".ssh", "authorized_keys"),
		"--ssh-token", filepath.Join(filepath.Dir(exe), "agent-bus-token"),
	}
}

const darwinUserLaunchdThrottle = "\t<key>ThrottleInterval</key>\n\t<integer>60</integer>\n"

// launchdJob keeps the daemon alive with a umask that keeps its files private.
func (l darwinLayout) launchdJob(exe, addr, owner, tlsDir string) string {
	return l.renderDaemonJob(l.daemonArgs(exe, addr, owner, tlsDir))
}

func (l darwinLayout) renderDaemonJob(args []string) string {
	if !l.self {
		args = append(args, daemonSSHArgs(args[0], l.home)...)
	}
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
`)
	str := func(k, v string) {
		fmt.Fprintf(&b, "\t<key>%s</key>\n\t<string>%s</string>\n", k, html.EscapeString(v))
	}
	str("Label", l.label)
	b.WriteString("\t<key>ProgramArguments</key>\n\t<array>\n")
	for _, a := range args {
		fmt.Fprintf(&b, "\t\t<string>%s</string>\n", html.EscapeString(a))
	}
	b.WriteString("\t</array>\n")
	if !l.self {
		str("UserName", l.account)
		str("GroupName", l.account)
	}
	str("WorkingDirectory", l.home)
	str("StandardErrorPath", filepath.Join(l.home, "logs", "stderr.log"))
	fmt.Fprintf(&b, "\t<key>EnvironmentVariables</key>\n\t<dict>\n\t\t<key>HOME</key>\n\t\t<string>%s</string>\n\t</dict>\n", html.EscapeString(l.home))
	// 077: the database, its logs and its dumps are the account's alone.
	b.WriteString("\t<key>Umask</key>\n\t<integer>63</integer>\n")
	b.WriteString("\t<key>RunAtLoad</key>\n\t<true/>\n\t<key>KeepAlive</key>\n\t<true/>\n")
	if l.self {
		b.WriteString(darwinUserLaunchdThrottle)
	}
	b.WriteString("</dict>\n</plist>\n")
	return b.String()
}

func darwinRoleAccountStep(account string) string {
	_, err := darwinLookupUser(account)
	if err == nil {
		return "keep existing hidden role account " + account
	}
	var unknown user.UnknownUserError
	if !errors.As(err, &unknown) {
		return fmt.Sprintf("inspect the hidden role account %s (lookup failed: %v)", account, err)
	}
	return "create the hidden role account " + account + ", with no login shell and no password"
}

func (l darwinLayout) steps(tlsC *tlsChoice, me protocol.Name, key string, installs bool) []string {
	var steps []string
	if installs {
		steps = append(steps, "install the complete release under "+l.releasePaths().root)
	}
	steps = append(steps,
		darwinRoleAccountStep(l.account),
		fmt.Sprintf("make %s %s's own, 0700: the database and its logs", l.home, l.account),
		fmt.Sprintf("make %s %s's own, 0711: logins can walk through to their socket", l.run, l.account),
		fmt.Sprintf("initialize the database %s as %s", filepath.Join(l.home, "agent-bus.db"), l.account))
	if s := tlsC.step(); s != "" {
		steps = append(steps, s)
	}
	steps = append(steps,
		fmt.Sprintf("write %s and (re)load it into launchd's system domain, then wait until the daemon reports the installed release", l.plist))
	if key != "" {
		steps = append(steps, fmt.Sprintf("make %s the first user, from %s", me, key))
	}
	if l.login != "" && l.login != l.account {
		steps = append(steps, fmt.Sprintf("on a fresh database, map %s to %s for its local socket", l.login, me))
	}
	if !installs {
		steps = append(steps, "install no Web Face or admin MCP: "+darwinExecFaces)
	} else {
		steps = append(steps, darwinFaceSet.steps()...)
	}
	return append(steps, desktopRunnerStep())
}

// The faces take every visitor's sign-in and bearer, so they come only from
// the root-controlled release setup installs, never from an --exec path.
const darwinExecFaces = "they run only from the installed release, not from --exec"

// Both install and upgrade use these protected parent paths. An --exec
// install leaves release directories and command links alone.
func (l darwinLayout) checkSetupParents(archive bool, check func(string) error) error {
	paths := []string{l.plist, l.home, l.run}
	if archive {
		rp := l.releasePaths()
		paths = append(paths, filepath.Join(rp.root, "releases", ".guard"), filepath.Join(rp.bin, "agent-bus"))
	}
	for _, path := range paths {
		if err := check(path); err != nil {
			return fmt.Errorf("unsafe macOS setup path: %w", err)
		}
	}
	return nil
}

func (l darwinLayout) checkInstallParents(archive bool) error {
	return l.checkSetupParents(archive, l.checkParents)
}

// darwinSetup is setup on macOS, from the parsed flags.
func darwinSetup(fs *flag.FlagSet, l darwinLayout, owner, addr, exe, key string, printJob, dry bool, tlsC *tlsChoice) error {
	if err := darwinRefusesFlags(fs); err != nil {
		return err
	}
	explicitExe := exe != ""
	if !printJob {
		if err := l.checkInstallParents(!explicitExe); err != nil {
			return err
		}
	}
	priorJob, err := readDarwinUpgradeJob(l.plist)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := tlsC.keepFromJob(l.plist, priorJob, plistDaemonArgs); err != nil {
		return err
	}
	if err := tlsC.check(); err != nil {
		return err
	}
	me, err := protocol.ParseName(owner)
	if err != nil {
		return fmt.Errorf("--owner: %w", err)
	}
	l.login = invoker()
	if !explicitExe {
		self, err := os.Executable()
		if err != nil {
			return err
		}
		exe = filepath.Join(filepath.Dir(self), "agent-busd")
	} else if exe, err = filepath.Abs(exe); err != nil {
		return err
	}
	if !printJob && !dry {
		if err := tlsC.ask(os.Stdin, os.Stdout, terminal(os.Stdin)); err != nil {
			return err
		}
	}
	if tlsC.enabled() && tlsC.mode == "" && !tlsC.carried {
		if _, err := tlsdir.Load(tlsC.dir); err != nil {
			return fmt.Errorf("the node's TLS directory %s does not load, and the daemon would refuse to start: %w; fix it, or pass --tls off", tlsC.dir, err)
		}
	}
	tlsDirArg := ""
	if tlsC.enabled() {
		tlsDirArg = tlsC.dir
	}
	if key == "" {
		key = installerKey()
	}
	if os.Geteuid() != 0 && !printJob && !dry {
		steps := l.steps(tlsC, me, key, !explicitExe)
		return darwinNeedsRoot(steps[0], l, os.Args)
	}
	var keyBytes []byte
	if !printJob && key != "" {
		uid, err := darwinInstallerKeyUID()
		if err != nil {
			return err
		}
		keyBytes, err = readDarwinInstallerKey(key, uid)
		if err != nil {
			return err
		}
	}
	if dry {
		for _, s := range l.steps(tlsC, me, key, !explicitExe) {
			fmt.Println("would " + s)
		}
		return nil
	}
	if !printJob && tlsC.dir != tlsdir.Dir {
		if err := tlsC.checkDaemonAccess(l.account); err != nil {
			return err
		}
	}
	var archiveID string
	if !explicitExe && !printJob {
		self, _ := os.Executable()
		bundle, err := checkBundle(filepath.Dir(self))
		if err != nil {
			return err
		}
		if err := setupMacPrerequisites(); err != nil {
			return err
		}
		if err := l.checkInstallParents(true); err != nil {
			return err
		}
		installed, err := l.installBundle(bundle)
		if err != nil {
			return fmt.Errorf("install package: %w", err)
		}
		archiveID = bundle.releaseID
		exe = filepath.Join(installed, "agent-busd")
	}
	job := l.launchdJob(exe, addr, me.String(), tlsDirArg)
	if printJob {
		fmt.Print(job)
		return nil
	}
	if err := l.install(exe, me, tlsC, job); err != nil {
		return err
	}
	wantVersion, wantBuild, err := darwinInstallProgramVersion(l.account, exe, archiveID, darwinProgramVersion)
	if err != nil {
		return err
	}
	node, err := waitNodeIdentity(addr, wantVersion, wantBuild, 20*time.Second)
	if err != nil {
		return err
	}
	if len(keyBytes) != 0 {
		if err := l.firstUser(exe, me, keyBytes); err != nil {
			return err
		}
	}
	fmt.Printf("agent-busd %s (%s) runs under launchd as %s, owned by %s, state in %s\n",
		node.Version, node.Build, l.account, node.Owner, l.home)
	fmt.Println(l.socketHint())
	if tlsC.enabled() {
		if cert, err := tlsdir.LoadCert(tlsC.dir); err == nil {
			fmt.Printf("TLS is on for %s beside plain HTTP, certificate %s. A client elsewhere sets:\n    AGENT_BUS_ADDR=https://<this host>:%s AGENT_BUS_TLS_FINGERPRINT=%s\n",
				addr, tlsdir.Fingerprint(cert), portOf(addr), tlsdir.Fingerprint(cert))
		}
	}
	return l.darwinAfterDaemon(exe, explicitExe)
}

// installFaces puts the Web Face and the admin MCP beside the daemon, from
// the release the daemon runs. A face that fails is named; the daemon and the
// CLI are already up and stay so.
// An --exec daemon, such as a checkout's, gets no faces, whatever lies
// beside it; the installed release always carries them.
func (l darwinLayout) installFaces(exe string, explicitExe bool, fl darwinFacesLayout) error {
	if explicitExe {
		fmt.Printf("The Web Face and the admin MCP were not installed: %s.\n", darwinExecFaces)
		return nil
	}
	ts := filepath.Join(filepath.Dir(exe), "agent-bus-ts")
	if err := fl.installFaces(ts, filepath.Join(l.run, "bus.sock")); err != nil {
		return fmt.Errorf("the daemon runs and the CLI works, but %w", err)
	}
	for _, f := range fl.faces {
		fmt.Printf("%s runs under launchd as %s on http://%s\n", f.name, fl.account, f.addr())
	}
	return nil
}

func (l darwinLayout) socketHint() string {
	if l.login != "" {
		path := api.UserSocket(l.run, l.login)
		if info, err := os.Lstat(path); err == nil && info.Mode()&os.ModeSocket != 0 {
			return fmt.Sprintf("Your account socket is %s. Run agent-bus status as %s.", path, l.login)
		}
	}
	return "Mapped logins can run agent-bus status on their account socket. See docs/02-access.md#local-socket for the account map."
}

// install makes the account, its directories, the database, TLS and the job,
// and (re)loads the job. Each step is safe to repeat.
func (l darwinLayout) install(exe string, me protocol.Name, tlsC *tlsChoice, job string) error {
	if err := l.ensureAccount(); err != nil {
		return err
	}
	uid, gid, err := darwinRoleIDs(l.account)
	if err != nil {
		return err
	}
	if err := l.checkParents(l.home); err != nil {
		return err
	}
	if err := walkableParents(l.home); err != nil {
		return err
	}
	home, err := prepareDarwinRoleDir(l.home, uid, gid, 0o700, l.checkParents)
	if err != nil {
		return err
	}
	defer home.Close()
	logs, err := openDarwinInstallDir(home, "logs", uid, gid, 0o700)
	if err != nil {
		return err
	}
	logs.Close()

	if err := l.checkParents(l.run); err != nil {
		return err
	}
	if err := walkableParents(l.run); err != nil {
		return err
	}
	run, err := prepareDarwinRoleDir(l.run, uid, gid, 0o711, l.checkParents)
	if err != nil {
		return err
	}
	run.Close()

	db := filepath.Join(l.home, "agent-bus.db")
	if info, err := darwinEntryInfo(home, "agent-bus.db"); errors.Is(err, os.ErrNotExist) {
		if err := darwinCommand(nil, "sudo", "-n", "-u", l.account, exe, "--owner", me.String(), "--db", db, "--init"); err != nil {
			return err
		}
	} else if err != nil {
		return err
	} else if info.Mode&unix.S_IFMT != unix.S_IFREG {
		return fmt.Errorf("%s is not a regular database file", db)
	}
	if _, err := tlsC.installTLS(l.account, os.Stderr, true); err != nil {
		return fmt.Errorf("TLS: %w", err)
	}
	if err := l.checkParents(l.plist); err != nil {
		return err
	}
	staged, err := stageDarwinSetupJob(l.plist, job, l.checkParents)
	if err != nil {
		return err
	}
	defer removeDarwinSetupJob(staged, l.checkParents)
	if err := publishDarwinSetupJob(staged, l.plist, l.checkParents); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), launchdTimeout)
	defer cancel()
	if err := unloadLaunchdJob(ctx, daemonLaunchctl, l.launchdDomain()+"/"+l.label); err != nil {
		return err
	}
	return bootstrapLaunchdJob(ctx, daemonLaunchctl, l.launchdDomain(), l.plist)
}

// darwinNeedsRoot is why setup without root stops, and the two ways on:
// sudo for the system install, or --user-install for one inside the home folder.
func darwinNeedsRoot(first string, l darwinLayout, args []string) error {
	return fmt.Errorf("this needs root once, to %s and %s. Run:\n\n    %s\n\n"+
		"Nothing after this step does: the daemon runs as %s.\n"+
		"Use --dry-run to see the steps, or --print-unit for the launchd job alone.\n"+
		"Without root, %s --user-install installs everything inside your home folder",
		first, l.plist, "sudo "+strings.Join(args, " "), l.account, filepath.Base(args[0]))
}

// ensureAccount creates the daemon's hidden role account and its group.
func (l darwinLayout) ensureAccount() error {
	return ensureRoleAccount(l.account, l.home, "agent-bus daemon")
}

// ensureRoleAccount creates a hidden role account and its group, under the
// first id from 200 that neither a user nor a group holds; an existing one is
// kept only with its matching group.
func ensureRoleAccount(account, home, realName string) error {
	existing, lookupErr := darwinLookupUser(account)
	if lookupErr == nil {
		return checkExistingRoleGroup(account, existing)
	}
	var unknownUser user.UnknownUserError
	if !errors.As(lookupErr, &unknownUser) {
		return fmt.Errorf("cannot inspect user %s: %w", account, lookupErr)
	}
	id, err := freeRoleID(account)
	if err != nil {
		return err
	}
	ids := strconv.Itoa(id)
	group := "/Groups/" + account
	u := "/Users/" + account
	for _, c := range [][]string{
		{"-create", group},
		{"-create", group, "PrimaryGroupID", ids},
		{"-create", group, "Password", "*"},
		{"-create", u},
		{"-create", u, "UniqueID", ids},
		{"-create", u, "PrimaryGroupID", ids},
		{"-create", u, "UserShell", "/usr/bin/false"},
		{"-create", u, "NFSHomeDirectory", home},
		{"-create", u, "RealName", realName},
		{"-create", u, "Password", "*"},
		{"-create", u, "IsHidden", "1"},
	} {
		if err := darwinCommand(nil, "dscl", append([]string{"."}, c...)...); err != nil {
			return err
		}
	}
	return nil
}

// Existing role accounts are reusable only with their matching existing group.
func checkExistingRoleGroup(account string, existing *user.User) error {
	gid := existing.Gid
	if _, err := strconv.ParseUint(gid, 10, 32); err != nil {
		return fmt.Errorf("user %s has invalid PrimaryGroupID %q", account, gid)
	}
	group, err := darwinLookupGroup(account)
	if err == nil {
		if group.Gid != gid {
			return fmt.Errorf("group %s has gid %s, but user %s has PrimaryGroupID %s", group.Name, group.Gid, account, gid)
		}
		return nil
	}
	return fmt.Errorf("existing role account %s requires its existing group with gid %s: %w", account, gid, err)
}

// freeRoleID is the first id in macOS's role-account range that no user or
// group holds.
func freeRoleID(account string) (int, error) {
	for id := 200; id < 400; id++ {
		s := strconv.Itoa(id)
		_, uErr := user.LookupId(s)
		_, gErr := user.LookupGroupId(s)
		if uErr != nil && gErr != nil {
			return id, nil
		}
	}
	return 0, fmt.Errorf("no free id from 200 to 399 for the account %s", account)
}

// firstUser makes the installer the first user, as on Linux: the admin
// program, as the daemon's account, on its own socket.
func (l darwinLayout) firstUser(exe string, me protocol.Name, key []byte) error {
	sock := api.UserSocket(l.run, l.account)
	if err := waitForSocket(sock, 10*time.Second); err != nil {
		return err
	}
	admin := filepath.Join(filepath.Dir(exe), "agent-bus-admin")
	// As that account with no token, the admin program finds this socket.
	// The admin program's installed-account default is Linux's agent-busd.
	// Here sudo already chose the reduced install's account; the explicit
	// home avoids switching again, and the socket is that account's own.
	return darwinCommand(key, "sudo", "-n", "-u", l.account, tool("env"), "AGENT_BUS_HOME="+l.home,
		"AGENT_BUS_ADDR="+sock, admin, "user", "add", me.String(), "-", "--admin")
}
