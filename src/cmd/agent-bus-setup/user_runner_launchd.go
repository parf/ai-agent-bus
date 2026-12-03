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
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/parf/ai-agent-bus/internal/askai"
	"github.com/parf/ai-agent-bus/internal/protocol"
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
	return userRunner{person: person, uid: int(uid), gid: int(gid), home: home, name: "#runner/" + person + "-user@" + realm}, nil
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
	u.name += realm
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
	job := darwinRunnerJob{u: u, ctl: func(args ...string) error { return runDarwinLaunchctl(u, args...) }}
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
	if err := darwinLoginIsItsUser(ops.bus, u.person); err != nil {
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

// A user-account runner binds a login to the bus User of the same name
// (docs/runner/setup.md#a-persons-user-account-runner). The daemon's account
// map says which principal the login really is; any other answer would hand
// the runner to a User the login cannot act as.
func darwinLoginIsItsUser(bus *ownerClient, login string) error {
	code, out, err := bus.call("GET", "/accounts", nil)
	if err != nil || code != http.StatusOK {
		return fmt.Errorf("read the daemon's account map: %d %v", code, err)
	}
	var view protocol.AccountMappings
	if err := json.Unmarshal(out, &view); err != nil {
		return fmt.Errorf("read the daemon's account map: %w", err)
	}
	// The map read here is the saved one. Until a restart the login's socket
	// still answers as whoever it was mapped to before.
	if view.RestartRequired {
		return fmt.Errorf("the daemon's account map has a change that is not applied yet, so the login %s may still be another bus User; restart the daemon, then run this again", login)
	}
	fix := fmt.Sprintf("create a bus User named %s if there is none, then run: agent-bus-admin account set %s %s, and restart the daemon", login, login, login)
	for _, m := range view.Mappings {
		if m.Account != login {
			continue
		}
		if m.Principal == login {
			return nil
		}
		return fmt.Errorf("the login %s is mapped to the bus User %s; a user-account runner needs it mapped to a User of the same name: %s", login, m.Principal, fix)
	}
	return fmt.Errorf("the login %s is not mapped to a bus User; a user-account runner needs it mapped to a User of the same name: %s", login, fix)
}

type darwinRunnerJob struct {
	u   userRunner
	ctl func(args ...string) error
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

var errLaunchdAbsent = errors.New("launchd target is absent")

func (j darwinRunnerJob) desktop() (bool, error) {
	err := j.ctl("print", j.domain())
	if errors.Is(err, errLaunchdAbsent) {
		return false, nil
	}
	return err == nil, err
}

func (j darwinRunnerJob) bootout() error {
	err := j.ctl("bootout", j.target())
	if errors.Is(err, errLaunchdAbsent) {
		return nil
	}
	return err
}

func (j darwinRunnerJob) replace(write func() error) error {
	if err := write(); err != nil {
		return err
	}
	active, err := j.desktop()
	if err != nil || !active {
		return err
	}
	if err := j.bootout(); err != nil {
		return err
	}
	if err := j.ctl("bootstrap", j.domain(), j.path()); err != nil {
		// Logout during setup leaves the plist ready for the next login.
		if active, probeErr := j.desktop(); probeErr == nil && !active {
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
	active, err := j.desktop()
	if err != nil || !active {
		return err
	}
	return j.bootout()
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

func runDarwinLaunchctl(u userRunner, args ...string) error {
	argv := darwinLaunchctlArgv(u, args...)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Dir = "/"
	cmd.Env = []string{"PATH=/usr/bin:/bin:/usr/sbin:/sbin", "LC_ALL=C"}
	out, err := cmd.CombinedOutput()
	if err == nil {
		return nil
	}
	var exited *exec.ExitError
	if errors.As(err, &exited) && missingLaunchdTarget(args[0], exited.ExitCode(), string(out)) {
		return errLaunchdAbsent
	}
	return fmt.Errorf("launchctl %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
}

func missingLaunchdTarget(verb string, code int, diagnostic string) bool {
	switch verb {
	case "print":
		return code == int(syscall.ESRCH) || (code == 125 && strings.Contains(diagnostic, "Could not find domain for"))
	case "bootout":
		return code == int(syscall.ESRCH) || code == 113
	default:
		return false
	}
}
