package main

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"

	"github.com/parf/ai-agent-bus/internal/envfile"
)

// The system runners (runner wave M.11,
// Plans/R1.0-Release/TODO.md#runner-waves): `--runner install|uninstall|
// enable|disable [--name <role> [--for <person>]]`. The host runner, with no
// --name, is the node's own: account agent-bus-runner, private directory
// stateRoot/runner, unit agent-bus-runner.service and agent #runner@<realm>,
// owned by the node Owner. Each further runner is named by its role:
// account agent-bus-runner-<role>, stateRoot/runner-<role>, an instance of one
// template unit and #runner/<role>@<realm>, owned by --for. Every account is
// its own, so each runner's secrets stay apart (docs/runner/setup.md#the-host-runner).
// Nothing of it is installed by default.
//
// Every verb looks at the host, plans what is missing, and applies only that,
// so a second run plans nothing and --dry-run prints the plan.

const (
	sharedAgents       = stateRoot + "/agent.d"
	hostRunnerRole     = "host" // the host runner's role, reserved; its bus name is #runner@<realm>
	runnerAccount      = "agent-bus-runner"
	hostRunnerDir      = stateRoot + "/runner"
	hostRunnerUnit     = "agent-bus-runner.service"
	hostUnitPath       = "/etc/systemd/system/" + hostRunnerUnit
	runnerTemplatePath = "/etc/systemd/system/agent-bus-runner@.service"
)

// runnerVerbs are the four, and nothing else is one.
var runnerVerbs = map[string]bool{"install": true, "uninstall": true, "enable": true, "disable": true}

// A role becomes part of a Linux account's name, agent-bus-runner-<role>,
// which allows 32 characters. It begins with a letter, as every
// distribution's useradd accepts, and has no hyphen, so runner-<role> is
// never a person's <login>-runner link.
var roleName = regexp.MustCompile(`^[a-z][a-z0-9_]{0,14}$`)

// reservedRoles are never a --name: host is the host runner's, runner would
// make runner-runner, a login's link name.
var reservedRoles = map[string]bool{hostRunnerRole: true, "runner": true}

// A person's name, for --for and the user-account runner.
var personName = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,21}$`)

// systemRunner is where one system runner lives.
type systemRunner struct {
	role     string // hostRunnerRole or the --name
	person   string // the bus User it belongs to
	account  string // agent-bus-runner[-<role>]
	agents   string // shared public code, root-owned
	private  string // stateRoot/runner[-<role>], the runner account's alone
	name     string // #runner@<realm>, or #runner/<role>@<realm>
	unit     string // agent-bus-runner.service or agent-bus-runner@<role>.service
	unitPath string // the file that unit comes from
	edge     bool   // an edge box's host runner: its record is the bus node's (edge_runner.go)
}

func (p systemRunner) host() bool { return p.role == hostRunnerRole }

// checkRole refuses a --name that cannot be one.
func checkRole(role string) error {
	if reservedRoles[role] {
		return fmt.Errorf("--name %q is reserved; the host runner is the one with no --name", role)
	}
	if !roleName.MatchString(role) {
		return fmt.Errorf("--name %q: a runner's role is a lowercase letter, then letters, digits and _, at most 15 characters", role)
	}
	return nil
}

// runnerFor is the host runner when role is hostRunnerRole, else the role's.
func runnerFor(role, person, realm string) (systemRunner, error) {
	p := systemRunner{role: role, person: person, agents: sharedAgents, name: runnerName(runnerBase(role), realm)}
	if role == hostRunnerRole {
		p.account, p.private, p.unit, p.unitPath = runnerAccount, hostRunnerDir, hostRunnerUnit, hostUnitPath
		return p, nil
	}
	if err := checkRole(role); err != nil {
		return systemRunner{}, err
	}
	p.account = runnerAccount + "-" + role
	p.private = filepath.Join(stateRoot, "runner-"+role)
	p.unit, p.unitPath = "agent-bus-runner@"+role+".service", runnerTemplatePath
	return p, nil
}

// runnerBase is a system runner's bus name without a realm: the host
// runner's is #runner, a named runner's #runner/<role>. The two are separate
// records; neither name gives any power over the other's
// (docs/03-records-agent.md#agent-templates).
func runnerBase(role string) string {
	if role == hostRunnerRole {
		return "#runner"
	}
	return "#runner/" + role
}

// namedRunner is the runner with its automatic name: the realm of the one
// registered, else the bus's.
func namedRunner(bus realmBus, role, person string) (systemRunner, error) {
	realm, err := runnerRealm(bus, runnerBase(role), person)
	if err != nil {
		return systemRunner{}, err
	}
	return runnerFor(role, person, realm)
}

func (p systemRunner) envFile() string { return filepath.Join(p.private, "runner.env") }

// runnerUnitText is a system runner's unit: its own account, only its private
// directory writable, a cgroup subtree delegated to it, no capability, and no
// start while it has no token. Wanted beside a local bus and ordered after it,
// never Required.
func runnerUnitText(exe, what, account, dir string) string {
	return strings.NewReplacer("@EXE@", exe, "@WHAT@", what, "@ACCOUNT@", account, "@DIR@", dir, "@ROOT@", stateRoot).Replace(`[Unit]
Description=agent-bus @WHAT@
Documentation=https://github.com/parf/ai-agent-bus/blob/main/docs/runner/setup.md#the-host-runner
Wants=agent-busd.service
After=agent-busd.service
ConditionPathExists=@DIR@/runner.env

[Service]
User=@ACCOUNT@
EnvironmentFile=@DIR@/runner.env
ExecStart=@EXE@ --agents @ROOT@/agent.d --host @DIR@
WorkingDirectory=@DIR@
Restart=on-failure
RestartSec=2
# Give the runner its normal ten-second keeper drain before the host ceiling.
KillMode=mixed
TimeoutStopSec=30s
# The runner gives each agent a cgroup of its own inside this subtree
# (Plans/R1.0-Release/runner.md#sandboxing); no capability is needed for it.
Delegate=yes
NoNewPrivileges=yes
ProtectSystem=strict
ProtectHome=yes
PrivateTmp=yes
ReadWritePaths=@DIR@

[Install]
WantedBy=multi-user.target
`)
}

// hostUnit is the host runner's own unit.
func hostUnit(exe string) string {
	return runnerUnitText(exe, "host runner", runnerAccount, hostRunnerDir)
}

// runnerTemplate is the one unit every named runner is an instance of, %i
// being its role.
func runnerTemplate(exe string) string {
	return runnerUnitText(exe, "runner %i", runnerAccount+"-%i", stateRoot+"/runner-%i")
}

// unitFor is the unit text p's unit file should hold.
func (p systemRunner) unitFor(exe string) string {
	if p.host() {
		return hostUnit(exe)
	}
	return runnerTemplate(exe)
}

// dirState is one directory as found.
type dirState struct {
	exists bool
	owner  string
	mode   os.FileMode
}

// runnerState is the host as one verb finds it.
type runnerState struct {
	user        bool // the person is an active bus User
	account     bool
	root        dirState
	agents      dirState
	private     dirState
	unit        string // the unit file on disk, "" when absent
	record      bool
	recordKind  string
	recordOwner string
	envValid    bool // runner.env holds a token that is the runner's agent
	enabled     bool
	active      bool
	others      int // other named runners on this host
}

// action is one planned step: said always, done unless it is a dry run.
type action struct {
	say string
	do  func() error
}

// runnerPlan is what verb needs on a host in state st; empty when nothing does.
func runnerPlan(verb string, p systemRunner, st runnerState, want string, purge bool, ops runnerOps) ([]action, error) {
	if (verb == "install" || verb == "enable") && st.record &&
		(st.recordKind != "agent" || st.recordOwner != p.person) {
		return nil, fmt.Errorf("%s is not %s's agent; refusing to use it as a runner of theirs", p.name, p.person)
	}
	var plan []action
	add := func(say string, do func() error) { plan = append(plan, action{say, do}) }
	installed := st.account && st.unit != "" && st.record && st.envValid
	switch verb {
	case "install":
		if !st.user && !p.edge {
			return nil, fmt.Errorf("%s is not an active bus User; a runner belongs to one", p.person)
		}
		if !st.account {
			add("create the system account "+p.account+" with home "+p.private, func() error { return ops.addAccount(p) })
		}
		for _, d := range []struct {
			path, owner string
			mode        os.FileMode
			is          dirState
		}{
			{stateRoot, "root", 0o755, st.root},
			{p.agents, "root", 0o755, st.agents},
			{p.private, p.account, 0o700, st.private},
		} {
			if !d.is.exists || d.is.owner != d.owner || d.is.mode != d.mode {
				d := d
				add(fmt.Sprintf("make %s %s's own, %#o", d.path, d.owner, d.mode), func() error { return ops.makeDir(d.path, d.owner, d.mode) })
			}
		}
		changed := false
		if st.unit != want {
			changed = st.unit != ""
			add("write "+p.unitPath+" and reload systemd", func() error { return ops.writeUnit(p.unitPath, want) })
		}
		if !st.record && !p.edge {
			add("create "+p.name+", "+p.person+"'s agent, allowing @owner", func() error { return ops.createRecord(p) })
		}
		if !st.envValid {
			changed = true
			add("write "+p.envFile()+" with "+p.name+"'s token, "+p.account+"'s alone", func() error { return ops.writeEnv(p) })
		}
		switch {
		case !st.enabled || !st.active:
			add("enable and start "+p.unit, func() error { return ops.systemctl("enable", "--now", p.unit) })
		case changed:
			add("restart "+p.unit, func() error { return ops.systemctl("restart", p.unit) })
		}
	case "uninstall":
		if st.enabled || st.active {
			add("stop and disable "+p.unit, func() error { return ops.systemctl("disable", "--now", p.unit) })
		}
		if st.record && !p.edge {
			add("remove "+p.name+" from the bus; the agents it created stay "+p.person+"'s", func() error { return ops.removeRecord(p) })
		}
		// Shared code is never a person's uninstall target, even with --purge.
		if st.private.exists {
			add("remove "+p.private+" and keep "+p.agents, func() error { return os.RemoveAll(p.private) })
		}
		if st.account {
			add("delete the system account "+p.account, func() error { return ops.run("userdel", p.account) })
		}
		switch {
		case p.host() && st.unit != "":
			add("remove "+p.unitPath, func() error { return ops.removeUnit(p.unitPath) })
		case !p.host() && st.others == 0 && st.unit != "":
			add("remove "+p.unitPath+", the last named runner's", func() error { return ops.removeUnit(p.unitPath) })
		}
	case "enable":
		if !installed {
			return nil, fmt.Errorf("the %s is not installed; %s first", p.what(), p.installLine())
		}
		if !st.enabled || !st.active {
			add("enable and start "+p.unit, func() error { return ops.systemctl("enable", "--now", p.unit) })
		}
	case "disable":
		if st.enabled || st.active {
			add("stop and disable "+p.unit+", keeping its files", func() error { return ops.systemctl("disable", "--now", p.unit) })
		}
	default:
		return nil, fmt.Errorf("--runner %q: the verbs are install, uninstall, enable and disable", verb)
	}
	return plan, nil
}

// runnerLayoutRoot is fixed in production; tests use a disposable legacy tree.
var runnerLayoutRoot = stateRoot

// runnerExecutable is the program the runner's unit starts. os.Executable
// resolves symlinks, so a setup run from a managed release names that one
// release directory, which an upgrade moves past and a prune deletes (the unit
// would then fail with 203/EXEC): a managed release is started through
// installRoot/current, which follows the live one. Any other setup, such as a
// checkout build, starts the runner beside it.
func runnerExecutable(self string) string {
	dir := filepath.Dir(self)
	if strings.HasPrefix(dir+"/", filepath.Join(installRoot, "releases")+"/") {
		return filepath.Join(installRoot, "current", "agent-bus-runner")
	}
	return filepath.Join(dir, "agent-bus-runner")
}

// runnerProgram is runnerExecutable, checked for an install: the runner must be
// beside setup, and for a managed release installRoot/current must reach one, so
// a unit is never written that points at nothing.
func runnerProgram(self, verb string) (string, error) {
	exe := runnerExecutable(self)
	if verb != "install" {
		return exe, nil
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(self), "agent-bus-runner")); err != nil {
		return "", fmt.Errorf("no runner beside agent-bus-setup: %w", err)
	}
	if _, err := os.Stat(exe); err != nil {
		return "", fmt.Errorf("the runner's unit would start %s, which does not exist: %w", exe, err)
	}
	return exe, nil
}

// what names the runner in setup's output, by its role.
func (p systemRunner) what() string {
	if p.host() {
		return "host runner"
	}
	return "runner " + p.role
}

// installLine is the command that installs p.
func (p systemRunner) installLine() string {
	if p.edge {
		return "--runner install --bus <address>, with the runner's token on standard input"
	}
	if p.host() {
		return "--runner install"
	}
	return "--runner install --name " + p.role + " --for " + p.person
}

// runnerVerb runs one verb for the host runner (role "") or a named one.
// The host runner is the node Owner's, so --for goes only with --name.
func runnerVerb(verb, role, person string, forSet, purge, dry bool) error {
	if !runnerVerbs[verb] {
		return fmt.Errorf("--runner %q: the verbs are install, uninstall, enable and disable", verb)
	}
	if purge && verb != "uninstall" {
		return fmt.Errorf("--purge goes with --runner uninstall")
	}
	if role == "" {
		if forSet {
			return fmt.Errorf("--for goes with --name: the host runner is always the node Owner's")
		}
		role = hostRunnerRole
	} else {
		if err := checkRole(role); err != nil { // checked before anything is asked
			return err
		}
		if !personName.MatchString(person) {
			return fmt.Errorf("--for %q: a person is a plain name, a lowercase letter, then letters, digits, _ and -, at most 22 characters", person)
		}
	}
	if err := refuseLegacyRunners(runnerLayoutRoot); err != nil {
		return err
	}
	if !dry && os.Geteuid() != 0 {
		return fmt.Errorf("a system runner is root's to install; run %s", sudoLine())
	}
	bus := newOwnerClient()
	if role == hostRunnerRole {
		owner, err := nodeOwner(bus)
		if err != nil {
			return err
		}
		person = owner
	}
	p, err := namedRunner(bus, role, person)
	if err != nil {
		return err
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	exe, err := runnerProgram(self, verb)
	if err != nil {
		return err
	}
	ops := runnerOps{bus: bus}
	st, err := observeRunner(p, ops)
	if err != nil {
		return err
	}
	plan, err := runnerPlan(verb, p, st, p.unitFor(exe), purge, ops)
	if err != nil {
		return err
	}
	if len(plan) == 0 {
		fmt.Printf("the %s: nothing to change\n", p.what())
		return nil
	}
	for _, a := range plan {
		if dry {
			fmt.Println("would " + a.say)
			continue
		}
		fmt.Println(a.say)
		if err := a.do(); err != nil {
			return fmt.Errorf("%s: %w", a.say, err)
		}
	}
	return nil
}

// runnerOps is what the verbs do to the host and the bus.
type runnerOps struct {
	bus   *ownerClient
	token string // an edge's runner token, read from standard input; never minted here
}

func (o runnerOps) run(name string, args ...string) error { return run(name, args...) }

func (o runnerOps) systemctl(args ...string) error { return run("systemctl", args...) }

func (o runnerOps) addAccount(p systemRunner) error {
	return run("useradd", "--system", "--home-dir", p.private, "--no-create-home", "--shell", "/usr/sbin/nologin", p.account)
}

func (o runnerOps) makeDir(path, owner string, mode os.FileMode) error {
	if err := os.MkdirAll(path, mode); err != nil {
		return err
	}
	if err := run("chown", owner+":"+owner, path); err != nil {
		return err
	}
	return os.Chmod(path, mode)
}

func (o runnerOps) writeUnit(path, unit string) error {
	if err := os.WriteFile(path, []byte(unit), 0o644); err != nil {
		return err
	}
	return run("systemctl", "daemon-reload")
}

func (o runnerOps) removeUnit(path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return run("systemctl", "daemon-reload")
}

// runnerCalls are the calls a runner answers, as its registered description says
// them; the runner's own refusal names the same ones (cmd/agent-bus-runner).
const runnerCalls = "status, reload, start, stop, restart, enable, disable, logs, read, write, create, delete, install, remove, backup"

// createRecord registers the runner's agent as its person, so it is theirs
// from the start and its ACL is theirs to change.
func (o runnerOps) createRecord(p systemRunner) error {
	return o.bus.mustAs(p.person, "create "+p.name, "POST", "/register", map[string]any{
		"name": p.name, "kind": "agent", "allow": []string{"@owner"},
		"descr": runnerDescr(p),
	})
}

func (o runnerOps) removeRecord(p systemRunner) error {
	return o.bus.must("remove "+p.name, "POST", "/unregister", map[string]any{"name": p.name}, 404)
}

// runnerDescr says what the runner is by its role, never by a login.
func runnerDescr(p systemRunner) string {
	if p.host() {
		return "the host runner: " + runnerCalls
	}
	return "runner " + p.role + ": " + runnerCalls
}

// nodeOwner is the node Owner, as whom the owner client answers.
func nodeOwner(bus realmBus) (string, error) {
	code, out, err := bus.call("GET", "/status", nil)
	var s struct{ You string }
	if err != nil || code != 200 || json.Unmarshal(out, &s) != nil || s.You == "" {
		return "", fmt.Errorf("read the node Owner: %d %v", code, err)
	}
	return s.You, nil
}

// writeEnv puts the runner's agent's token where only its account reads it,
// whole or not at all.
func (o runnerOps) writeEnv(p systemRunner) error {
	token := o.token
	if !p.edge {
		code, out, err := o.bus.call("POST", "/token", map[string]any{"name": p.name})
		var t struct{ Token string }
		if err != nil || code != 200 || json.Unmarshal(out, &t) != nil || t.Token == "" {
			return fmt.Errorf("no token for %s: %d %s", p.name, code, strings.TrimSpace(string(out)))
		}
		token = t.Token
	}
	if token == "" {
		return fmt.Errorf("no token for %s", p.name)
	}
	account, err := user.Lookup(p.account)
	if err != nil {
		return err
	}
	uid, err := strconv.Atoi(account.Uid)
	if err != nil {
		return err
	}
	gid, err := strconv.Atoi(account.Gid)
	if err != nil {
		return err
	}
	// The directory belongs to the runner: never follow or chown a pathname
	// it can plant. CreateTemp uses O_EXCL; ownership is applied to its fd.
	f, err := os.CreateTemp(p.private, ".runner-env-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	if err := f.Chown(uid, gid); err != nil {
		return err
	}
	if _, err := f.WriteString("AGENT_BUS_TOKEN=" + token + "\n"); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), p.envFile())
}

// observeRunner looks; it changes nothing.
func observeRunner(p systemRunner, o runnerOps) (runnerState, error) {
	var st runnerState
	// A lookup answers only for what is active, so an inactive User is no
	// User here either; a record of another kind under the name is not one.
	person, ok, err := o.bus.lookup(p.person)
	if err != nil {
		return st, err
	}
	st.user = ok && person["kind"] == "user"
	_, err = user.Lookup(p.account)
	st.account = err == nil
	st.root, st.agents, st.private = dirAt(stateRoot), dirAt(p.agents), dirAt(p.private)
	if b, err := os.ReadFile(p.unitPath); err == nil {
		st.unit = string(b)
	}
	record, exists, err := o.bus.lookup(p.name)
	if err != nil {
		return st, err
	}
	st.record = exists
	if exists {
		st.recordKind, _ = record["kind"].(string)
		st.recordOwner, _ = record["owner"].(string)
	}
	if tok := envToken(p.envFile()); tok != "" {
		code, out, err := o.bus.callAs(tok, "GET", "/status", nil)
		var s struct{ You string }
		st.envValid = err == nil && code == 200 && json.Unmarshal(out, &s) == nil && s.You == p.name
	}
	st.enabled = systemCommand("systemctl", "is-enabled", "--quiet", p.unit).Run() == nil
	st.active = systemCommand("systemctl", "is-active", "--quiet", p.unit).Run() == nil
	for _, dir := range namedRunnerDirs(stateRoot) {
		if dir != p.private {
			st.others++
		}
	}
	return st, nil
}

// namedRunnerDirs are the named runners' private directories under root:
// real directories runner-<role> holding a runner.env. A link, such as a
// login's <login>-runner, is never one and is never followed.
func namedRunnerDirs(root string) []string {
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil
	}
	var dirs []string
	for _, e := range entries {
		if !e.IsDir() || !strings.HasPrefix(e.Name(), "runner-") {
			continue
		}
		dir := filepath.Join(root, e.Name())
		if fi, err := os.Lstat(filepath.Join(dir, "runner.env")); err == nil && fi.Mode().IsRegular() {
			dirs = append(dirs, dir)
		}
	}
	return dirs
}

// dirAt never follows a link: one at a runner's path is no directory.
func dirAt(path string) dirState {
	fi, err := os.Lstat(path)
	if err != nil || !fi.IsDir() {
		return dirState{}
	}
	d := dirState{exists: true, mode: fi.Mode().Perm()}
	if sys, ok := fi.Sys().(*syscall.Stat_t); ok {
		if u, err := user.LookupId(strconv.Itoa(int(sys.Uid))); err == nil {
			d.owner = u.Username
		}
	}
	return d
}

// envToken reads setup's single-token file with the shared ENV parser. Keep
// this machine-written subset identical for the parser and systemd.
func envToken(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return parseEnvToken(b)
}

func parseEnvToken(b []byte) string {
	vars, err := envfile.Parse(b)
	if err != nil || len(vars) != 1 || vars[0].Key != "AGENT_BUS_TOKEN" {
		return ""
	}
	token := vars[0].Value
	if token == "" {
		return ""
	}
	if _, err := hex.DecodeString(token); err != nil {
		return ""
	}
	// Noncanonical files are rewritten by install, not trusted by one reader
	// while interpreted differently by systemd's EnvironmentFile.
	if string(b) != "AGENT_BUS_TOKEN="+token+"\n" && string(b) != "AGENT_BUS_TOKEN="+token {
		return ""
	}
	return token
}

// The only old-layout installation was the unreleased development node.
// Refuse before observing the bus or planning host changes; conversion is unsupported.
func refuseLegacyRunners(root string) error {
	path := filepath.Join(root, "runners")
	if _, err := os.Lstat(path); err == nil {
		return fmt.Errorf("legacy runner tree %s: unsupported layout; clean installation is required", path)
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}
