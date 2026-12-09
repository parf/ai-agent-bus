package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"html"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/parf/ai-agent-bus/internal/askai"
)

const (
	darwinRunnerLabel = "org.agent-bus.user-runner"
	darwinRunnerPlist = "Library/LaunchAgents/" + darwinRunnerLabel + ".plist"
	darwinRunnerPATH  = "/opt/homebrew/bin:/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin"
)

var ownerSocketPlatform = runtime.GOOS

func setupDaemonAccount() string {
	if ownerSocketPlatform == "darwin" {
		return darwinInstall.account
	}
	return svcAccount
}

// The system runner and other Linux-only setup flags still go through the
// reduced install's refusal. Only the person's runner uses this dispatch.
func darwinSetupWithRunner(fs *flag.FlagSet, l darwinLayout, owner, addr, exe, key string, printJob, dry bool, tlsC *tlsChoice) error {
	value := func(name string) string {
		if f := fs.Lookup(name); f != nil {
			return f.Value.String()
		}
		return ""
	}
	verb := value("runner")
	if verb == "" || value("user-runner") != "true" {
		return darwinSetup(fs, l, owner, addr, exe, key, printJob, dry, tlsC)
	}
	var contrary []string
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "runner", "for", "purge", "dry-run", "user-runner":
		default:
			contrary = append(contrary, "--"+f.Name)
		}
	})
	if len(contrary) != 0 {
		return fmt.Errorf("--runner takes --for, --purge, --user-runner and --dry-run, not %s", strings.Join(contrary, ", "))
	}
	return darwinUserRunnerVerb(verb, value("for"), value("purge") == "true", dry)
}

func darwinUserRunnerFor(person, realm string) (userRunner, error) {
	// The rule Ask AI applies to the same login: a macOS short name may hold dots.
	if !askai.LoginName("darwin", person) {
		return userRunner{}, fmt.Errorf("--for %q: a user-account runner needs %s", person, askai.LoginRule("darwin"))
	}
	u, err := darwinLookupUser(person)
	if err != nil {
		return userRunner{}, fmt.Errorf("--for %s: look up the macOS login: %w", person, err)
	}
	uid, uidErr := strconv.ParseUint(u.Uid, 10, 32)
	gid, gidErr := strconv.ParseUint(u.Gid, 10, 32)
	if uidErr != nil || gidErr != nil || uid < 501 || u.Username != person {
		return userRunner{}, fmt.Errorf("--for %s: expected an ordinary macOS login account", person)
	}
	home := filepath.Clean(u.HomeDir)
	if !filepath.IsAbs(home) || home == "/" || home == "/var/empty" || home == "/private/var/empty" {
		return userRunner{}, fmt.Errorf("--for %s: %q is not a home directory", person, u.HomeDir)
	}
	return userRunner{person: person, uid: int(uid), gid: int(gid), home: home, name: runnerName("#runner/"+person+"-user", realm)}, nil
}

// darwinUserRunnerVerb holds the setup lock through credential changes and
// launchd replacement. Home operations go through the helper as the person.
func darwinUserRunnerVerb(verb, person string, purge, dry bool) error {
	if !runnerVerbs[verb] {
		return fmt.Errorf("--runner %q: macOS supports install, uninstall, enable and disable", verb)
	}
	if purge && verb != "uninstall" {
		return fmt.Errorf("--purge goes with --runner uninstall")
	}
	if !dry && os.Geteuid() != 0 {
		return fmt.Errorf("a user-account runner needs root for setup; run %s", sudoLine())
	}
	u, err := darwinUserRunnerFor(person, "")
	if err != nil {
		return err
	}
	self := filepath.Join(installBin, "agent-bus-setup")
	if err := reachableByAll(self); err != nil {
		return fmt.Errorf("the person must be able to run %s: %w; install the node first", self, err)
	}
	if verb == "install" || verb == "enable" {
		if err := reachableByAll(filepath.Join(installBin, "agent-bus-runner")); err != nil {
			return fmt.Errorf("install the node first: %w", err)
		}
	}
	if !dry {
		path := filepath.Join("/var/run", "agent-bus-setup-user-"+person+".lock")
		f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0o600)
		if err != nil {
			return err
		}
		defer f.Close()
		if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
			return fmt.Errorf("another agent-bus-setup is changing %s's user-account runner: %w", person, err)
		}
	}
	ops := hostUserOps{bus: newOwnerClient(), self: self}
	realm, err := automaticRealm(ops.bus, person, "-user")
	if err != nil {
		return err
	}
	u.name = runnerName(u.name, realm)
	return darwinApplyUserRunner(verb, u, ops, purge, dry)
}

func darwinApplyUserRunner(verb string, u userRunner, ops hostUserOps, purge, dry bool) error {
	record, exists, err := ops.bus.lookup(u.name)
	if err != nil {
		return err
	}
	if exists && (record["kind"] != "agent" || record["owner"] != u.person) {
		return fmt.Errorf("%s is not %s's agent; refusing to manage it as their user-account runner", u.name, u.person)
	}
	job := darwinRunnerJob{u: u, ctl: func(ctx context.Context, args ...string) error {
		return runLaunchctl(ctx, darwinLaunchctlArgv(u, args...), args)
	}}
	helper := func(op string, stdin []byte, args ...string) error {
		_, err := darwinCallUser(u, ops.self, op, stdin, args...)
		return err
	}
	var plan []action
	if verb == "disable" || verb == "uninstall" {
		plan = append(plan, action{"remove " + job.path() + " and stop its desktop runner", func() error {
			return job.remove(func() error { return helper("launchd-remove", nil) })
		}})
		if verb == "uninstall" {
			if exists {
				plan = append(plan, action{"remove " + u.name + " from the bus", func() error { return ops.removeRecord(u) }})
			}
			plan = append(plan, action{"remove " + u.state(), func() error { return helper("remove", nil, "state") }})
			if purge {
				plan = append(plan, action{"remove " + u.agents(), func() error { return helper("remove", nil, "agents") }})
			}
		}
		return apply(u.person+"'s user-account runner", plan, dry)
	}
	if err := checkUserRunnerAccountMap(ops.bus, u.person, false); err != nil {
		return err
	}
	person, active, err := ops.bus.lookup(u.person)
	if err != nil {
		return err
	}
	if !active || person["kind"] != "user" {
		return fmt.Errorf("%s is not an active bus User; a runner is a person's", u.person)
	}
	var seen userSeen
	if !dry {
		b, err := darwinCallUser(u, ops.self, "launchd-observe", nil)
		if err != nil {
			return err
		}
		if err := json.Unmarshal(b, &seen); err != nil {
			return fmt.Errorf("observe as %s: %w", u.person, err)
		}
		if seen.State == "other" || seen.Agents == "other" {
			return fmt.Errorf("%s and %s must be directories", u.state(), u.agents())
		}
	}
	valid := false
	if exists && seen.Token != "" {
		code, out, err := ops.bus.callAs(seen.Token, "GET", "/status", nil)
		if err != nil {
			return fmt.Errorf("check %s's runner token: %w", u.person, err)
		}
		var status struct{ You string }
		valid = code == http.StatusOK && json.Unmarshal(out, &status) == nil && status.You == u.name
	}
	if verb == "enable" && (!exists || (!dry && !valid)) {
		return fmt.Errorf("%s's runner is not provisioned; run --runner install --user-runner --for %s first", u.person, u.person)
	}
	if verb == "install" {
		plan = append(plan, action{"ensure " + u.state() + " and " + u.agents() + " are private (0700)", func() error { return helper("mkdirs", nil) }})
		if !exists {
			plan = append(plan, action{"create " + u.name + ", " + u.person + "'s agent", func() error { return ops.createRecord(u) }})
		}
		if !valid {
			plan = append(plan, action{"write the runner's token to " + filepath.Join(u.state(), "runner.env") + " (0600)", func() error {
				token, err := ops.token(u)
				if err != nil {
					return err
				}
				return helper("write-env", []byte(token))
			}})
		}
	}
	plan = append(plan, action{"install " + job.path() + " and load it in " + job.domain() + " when signed in at the desktop", func() error {
		return job.replace(func() error { return helper("launchd-write", []byte(job.plist(ops.self))) })
	}})
	return apply(u.person+"'s user-account runner", plan, dry)
}

type darwinRunnerJob struct {
	u   userRunner
	ctl launchdControl
}

func (j darwinRunnerJob) path() string   { return filepath.Join(j.u.home, darwinRunnerPlist) }
func (j darwinRunnerJob) domain() string { return "gui/" + strconv.Itoa(j.u.uid) }
func (j darwinRunnerJob) target() string { return j.domain() + "/" + darwinRunnerLabel }

func (j darwinRunnerJob) plist(self string) string {
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
`)
	str := func(k, v string) {
		fmt.Fprintf(&b, "\t<key>%s</key>\n\t<string>%s</string>\n", k, html.EscapeString(v))
	}
	str("Label", darwinRunnerLabel)
	str("LimitLoadToSessionType", "Aqua")
	str("WorkingDirectory", j.u.home)
	str("StandardErrorPath", filepath.Join(j.u.state(), "stderr.log"))
	b.WriteString("\t<key>ProgramArguments</key>\n\t<array>\n")
	for _, arg := range []string{self, helperFlag, "launchd-run"} {
		fmt.Fprintf(&b, "\t\t<string>%s</string>\n", html.EscapeString(arg))
	}
	b.WriteString("\t</array>\n\t<key>EnvironmentVariables</key>\n\t<dict>\n")
	str("HOME", j.u.home)
	str("PATH", darwinRunnerPATH)
	b.WriteString("\t</dict>\n\t<key>Umask</key>\n\t<integer>63</integer>\n\t<key>RunAtLoad</key>\n\t<true/>\n\t<key>KeepAlive</key>\n\t<true/>\n\t<key>ThrottleInterval</key>\n\t<integer>30</integer>\n</dict>\n</plist>\n")
	return b.String()
}

func (j darwinRunnerJob) desktop(ctx context.Context) (bool, error) {
	err := j.ctl(ctx, "print", j.domain())
	if errors.Is(err, errLaunchdAbsent) {
		return false, nil
	}
	return err == nil, err
}

func (j darwinRunnerJob) replace(write func() error) error {
	if err := write(); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), launchdTimeout)
	defer cancel()
	active, err := j.desktop(ctx)
	if err != nil || !active {
		return err
	}
	if err := unloadLaunchdJob(ctx, j.ctl, j.target()); err != nil {
		return err
	}
	if err := bootstrapLaunchdJob(ctx, j.ctl, j.domain(), j.path()); err != nil {
		// Logout during setup leaves the plist ready for the next login.
		if active, probeErr := j.desktop(ctx); probeErr == nil && !active {
			return nil
		}
		return err
	}
	return nil
}

func (j darwinRunnerJob) remove(removeFile func() error) error {
	// Remove the autoload entry before bootout so the next desktop login
	// cannot load it. State stays in place if stopping the job fails.
	if err := removeFile(); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), launchdTimeout)
	defer cancel()
	active, err := j.desktop(ctx)
	if err != nil || !active {
		return err
	}
	return unloadLaunchdJob(ctx, j.ctl, j.target())
}

func darwinLaunchctlArgv(u userRunner, args ...string) []string {
	ctl := tool("launchctl")
	if args[0] == "print" {
		return append([]string{ctl}, args...)
	}
	// asuser selects the bootstrap context. sudo also drops credentials,
	// so launchctl reads the plist with only the person's access.
	return append([]string{ctl, "asuser", strconv.Itoa(u.uid)}, darwinAsUserArgv(u, ctl, args...)...)
}

// The upgrade journal records identities rather than paths to user-owned
// plists. On recovery, resolve the current account and verify the same UID.
type darwinUpgradeUser struct {
	Login string `json:"login"`
	UID   int    `json:"uid"`
}

func darwinUpgradeRunnerJob(who darwinUpgradeUser) (darwinRunnerJob, error) {
	u, err := darwinUserRunnerFor(who.Login, "")
	if err != nil {
		return darwinRunnerJob{}, err
	}
	if u.uid != who.UID {
		return darwinRunnerJob{}, fmt.Errorf("%s's macOS UID changed since the upgrade", who.Login)
	}
	return darwinRunnerJob{u: u, ctl: func(ctx context.Context, args ...string) error {
		return runLaunchctl(ctx, darwinLaunchctlArgv(u, args...), args)
	}}, nil
}

func loadedDarwinUpgradeRunners() ([]darwinRunnerJob, []darwinUpgradeUser, error) {
	users, err := darwinUpgradeAccounts()
	if err != nil {
		return nil, nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), launchdTimeout)
	defer cancel()
	// Probe exact GUI targets, including sessions behind fast user switching.
	return loadedDarwinRunners(ctx, users, daemonLaunchctl, darwinUpgradeRunnerJob)
}

func darwinUpgradeAccounts() ([]darwinUpgradeUser, error) {
	ctx, cancel := context.WithTimeout(context.Background(), launchdTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/usr/bin/dscl", "/Search", "-list", "/Users", "UniqueID")
	cmd.Env = []string{"PATH=/usr/bin:/bin:/usr/sbin:/sbin", "LC_ALL=C"}
	cmd.WaitDelay = time.Second
	data, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("enumerate macOS accounts for runner jobs: %w", err)
	}
	return darwinUpgradeUsers(string(data))
}

func darwinUpgradeUsers(data string) ([]darwinUpgradeUser, error) {
	var users []darwinUpgradeUser
	for line := range strings.SplitSeq(strings.TrimSpace(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		if len(fields) != 2 {
			return nil, fmt.Errorf("cannot read macOS account listing row %q", line)
		}
		uid, err := strconv.ParseInt(fields[1], 10, 32)
		if err != nil {
			return nil, fmt.Errorf("invalid macOS UID in account listing row %q", line)
		}
		if uid >= 501 && askai.LoginName("darwin", fields[0]) {
			users = append(users, darwinUpgradeUser{Login: fields[0], UID: int(uid)})
		}
	}
	slices.SortFunc(users, func(a, b darwinUpgradeUser) int { return strings.Compare(a.Login, b.Login) })
	return users, nil
}

// loadedDarwinRunners is every user's loaded runner job, and the users with
// no login session: their gui domain does not exist, so their runner is not
// loaded and starts the installed release at their next login. A runner
// that is not in its domain is not loaded either; any other answer refuses.
func loadedDarwinRunners(ctx context.Context, users []darwinUpgradeUser, control launchdControl, resolve func(darwinUpgradeUser) (darwinRunnerJob, error)) ([]darwinRunnerJob, []darwinUpgradeUser, error) {
	var jobs []darwinRunnerJob
	var loggedOut []darwinUpgradeUser
	seen := make(map[int]bool)
	for _, who := range users {
		if seen[who.UID] {
			continue
		}
		seen[who.UID] = true
		target := "gui/" + strconv.Itoa(who.UID) + "/" + darwinRunnerLabel
		if err := control(ctx, "print", target); errors.Is(err, errLaunchdNoDomain) {
			loggedOut = append(loggedOut, who)
			continue
		} else if errors.Is(err, errLaunchdAbsent) {
			continue
		} else if err != nil {
			return nil, nil, fmt.Errorf("inspect %s's runner job: %w", who.Login, err)
		}
		job, err := resolve(who)
		if err != nil {
			return nil, nil, err
		}
		jobs = append(jobs, job)
	}
	return jobs, loggedOut, nil
}

// restoreRunnerList adds the runners the upgrade stopped to those loaded now.
// A user the journal records as logged out is never started by setup.
func (ops darwinUpgradeOps) restoreRunnerList(jobs []darwinRunnerJob, saved, loggedOut []darwinUpgradeUser) []darwinRunnerJob {
	seen := make(map[int]bool)
	for _, job := range jobs {
		seen[job.u.uid] = true
	}
	for _, who := range loggedOut {
		seen[who.UID] = true
	}
	for _, who := range saved {
		if seen[who.UID] {
			continue
		}
		job, err := ops.runnerJob(who)
		if err != nil {
			fmt.Fprintf(ops.warnings, "warning: cannot find %s's previous runner: %v\n", who.Login, err)
			continue
		}
		jobs = append(jobs, job)
		seen[who.UID] = true
	}
	return jobs
}

func (ops darwinUpgradeOps) startRunners(jobs []darwinRunnerJob) {
	for _, job := range jobs {
		ctx, cancel := context.WithTimeout(context.Background(), launchdTimeout)
		err := job.resumeUpgrade(ctx)
		cancel()
		if err != nil {
			fmt.Fprintf(ops.warnings, "warning: cannot restart %s's runner: %v\n", job.u.person, err)
		}
	}
}

func (j darwinRunnerJob) resumeUpgrade(ctx context.Context) error {
	active, err := j.desktop(ctx)
	if err != nil || !active {
		return err
	}
	// The login can end between the two prints: no domain is no session.
	if err := j.ctl(ctx, "print", j.target()); errors.Is(err, errLaunchdNoDomain) {
		return nil
	} else if err == nil || !errors.Is(err, errLaunchdAbsent) {
		return err
	}
	if err := bootstrapLaunchdJob(ctx, j.ctl, j.domain(), j.path()); err != nil {
		if active, probeErr := j.desktop(ctx); probeErr == nil && !active {
			return nil
		}
		return err
	}
	return nil
}
