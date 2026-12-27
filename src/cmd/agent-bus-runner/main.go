// Command agent-bus-runner is the runner: its person's agent on the
// bus, #runner@<realm> for the host runner or #runner/<role>@<realm>, that serves the agents installed under
// agent.d as the host configured them under runner/
// (Plans/R1.0-Release/runner.md#runner). It has no bus identity of its
// own and never holds its person's token: it is started with its own agent's
// token, creates each agent it serves for its person, and keeps the token the
// creating register answered (runner M.10,
// Plans/R1.0-Release/runner-implementation.md#who-it-runs-as).
//
// It registers, reads what is installed, answers the `status` and `reload`
// calls (M.1), and serves each installed agent of a one-message form (M.2,
// serve.go); the rest come in later waves
// (Plans/R1.0-Release/TODO.md#runner-waves).
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/parf/ai-agent-bus/internal/api"
	"github.com/parf/ai-agent-bus/internal/askai"
	"github.com/parf/ai-agent-bus/internal/cgroup"
	"github.com/parf/ai-agent-bus/internal/display"
	"github.com/parf/ai-agent-bus/internal/protocol"
	"github.com/parf/ai-agent-bus/internal/version"
)

var usage = display.ManText(runnerUsage)

const runnerUsage = ` — serve installed agents · ` + display.Homepage + `

USAGE
  agent-bus-runner [--host=<directory>] [--agents=<directory>] [--bundled=<directory>]
  agent-bus-runner restore <archive> --key=<file> --host=<directory>
  agent-bus-runner --help | --version

DESCRIPTION
  Run installed agents on the bus. --host is the runner account's private
  directory, the host runner's /var/lib/agent-bus/runner by default; --agents
  holds shared packages. The runner reads agent.d/*/agent.json and
  runner/agents.json. Its token belongs to its own runner agent, such as
  #runner@<realm>, never to a person.
  Control it over the bus: status reports what is served; reload rereads
  packages and settings. Start, stop and restart last until the next reload;
  enable and disable persist in runner/agents.json. Read and write manage host
  files by relative path; create and delete take an <agent>/<instance> name.
  backup encrypts runner/ to the Owner's enrolled keys into runner/backups/;
  restore puts one back into an empty --host directory with the private key.

OPTIONS
  --host=directory — runner account's private directory (required)
  --agents=directory — shared agent packages (default /var/lib/agent-bus/agent.d)
  --bundled=directory — bundled packages; opt-in through agents.json

GLOBAL OPTIONS
  --help — show program help; use alone
  --version — print version and build; use alone

BUS COMMANDS
  status — show installed agents
  reload — reread packages and host settings
  start|stop|restart <agent> — control until the next reload
  enable|disable <agent> — persist whether an agent runs
  logs <agent> — an agent's recent stderr, secrets masked
  read <path> — read a host settings file
  write <path> — write a host file from the following body lines
  create|delete <agent>/<instance> — manage instances
  install [--replace] <agent> [git <url> <full-commit>] — deploy code
  remove <agent> — remove package and settings, keeping data and names
  backup — encrypt runner/ to the Owner's keys into runner/backups/

NAMES
  The token belongs to the runner's own agent: #runner@<realm> for the
  host runner, #runner/<role>@<realm> for a named one, never to a person.

ENVIRONMENT
  AGENT_BUS_TOKEN — runner agent credential
  AGENT_BUS_ADDR — daemon address (or local socket discovery)
  AGENT_BUS_TLS_FINGERPRINT — HTTPS certificate pin

EXIT STATUS
  0 — success or graceful stop
  1 — missing host, refusal or runtime failure
  2 — invalid command-line option

EXAMPLES
  agent-bus-runner --host=/var/lib/agent-bus/runner
  agent-bus call '#runner@demo' status

SEE ALSO
  ` + display.SourceURL + `/docs/runner/configuration.md`

func parseRunnerFlags(fs *flag.FlagSet, args []string) error {
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--help" && len(args) != 1 {
			return fmt.Errorf("--help must be used alone")
		}
		name, _, hasValue := strings.Cut(strings.TrimPrefix(arg, "--"), "=")
		if strings.HasPrefix(arg, "--") && !hasValue {
			if f := fs.Lookup(name); f != nil {
				if b, ok := f.Value.(interface{ IsBoolFlag() bool }); !ok || !b.IsBoolFlag() {
					i++
				}
			}
		}
	}
	if err := display.ParseFlags(fs, args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("agent-bus-runner takes no positional arguments")
	}
	return nil
}

func main() {
	if len(os.Args) > 1 && os.Args[1] == "restore" {
		os.Exit(restoreMain(os.Args[2:], os.Stdout, os.Stderr))
	}
	if len(os.Args) == 2 && os.Args[1] == "--help" {
		fmt.Fprintln(os.Stdout, "agent-bus-runner "+version.String+usage+"\n\n"+display.Footer())
		return
	}
	if version.Print() {
		return
	}
	bundled := flag.String("bundled", defaultBundledDirectory(), "the bundled agent directory (opt-in)")
	agents := flag.String("agents", "/var/lib/agent-bus/agent.d", "the shared directory of agent code")
	host := flag.String("host", "/var/lib/agent-bus/runner", "the runner account's private directory; the host runner's by default")
	flag.Usage = func() { fmt.Fprintln(os.Stderr, "agent-bus-runner "+version.String+usage+"\n\n"+display.Footer()) }
	if err := parseRunnerFlags(flag.CommandLine, os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	if strings.TrimSpace(*bundled) == "" {
		fmt.Fprintln(os.Stderr, "agent-bus-runner: --bundled wants a directory")
		os.Exit(1)
	}
	if *host == "" {
		fmt.Fprintln(os.Stderr, "agent-bus-runner: --host wants the runner account's private directory")
		os.Exit(1)
	}
	r := &runner{
		startedAt: time.Now().UTC(),
		agents:    *agents,
		bundled:   *bundled,
		host:      *host,
		say:       os.Stderr,
	}
	r.addr = os.Getenv("AGENT_BUS_ADDR")
	if r.addr == "" {
		var err error
		r.addr, err = api.DiscoverClientSocket(os.Getenv("AGENT_BUS_TOKEN") != "")
		if err != nil {
			fmt.Fprintln(os.Stderr, "agent-bus-runner:", err)
			os.Exit(1)
		}
	}
	r.bus = newClient(r.addr)
	// Every read states where this runner is, so a pool's listing shows each
	// host that serves the name; a value the daemon would refuse is not sent.
	var why string
	if r.readHost, why = api.ReaderHost(); why != "" {
		fmt.Fprintln(os.Stderr, "agent-bus-runner:", why)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := r.run(ctx); err != nil {
		fmt.Fprintln(os.Stderr, "agent-bus-runner:", err)
		os.Exit(1)
	}
}

type runner struct {
	startedAt time.Time // immutable process start observation, not a deployment timestamp
	name      string    // the runner's own agent, whoever its token is
	readHost  string    // the hostname its reads state; empty states none
	person    string    // the User that agent is — and so every agent it serves — owned by
	realm     string
	pairs     bool            // the daemon holds a name and its own-realm spelling as one record: asked at start
	settled   map[string]bool // token files the daemon answered for and that stay where they are, until the next start
	agents    string          // shared agent.d
	bundled   string          // bundled agents; opt-in
	identity  daemonProtocol  // the daemon's identity, as read at each load; nil asks the bus
	host      string          // runner/
	say       io.Writer
	bus       *client // as the runner's agent
	addr      string  // where the bus is: a socket path, or an address
	relay     string  // the relay's socket an agent is given when addr is TCP (relay.go); "" otherwise

	reloadWaitMu sync.Mutex               // serialize reload answers without holding other controls
	reloadMu     sync.Mutex               // a reload may drop mu while the same key retires
	retiring     map[string]chan struct{} // guarded by mu; cgroup identity is the installed key
	mu           sync.Mutex
	ctx          context.Context
	installed    []installed
	loadErr      string // a load that failed as a whole: agents.json unreadable
	served       map[string]*served
	mcpProbes    map[string]*mcpProbe     // successive tag updates for a name, under mu
	stopped      map[string]bool          // installed keys a stop call took down; guarded by reloadMu
	closing      atomic.Bool              // the runner is stopping: nothing new is started (J100); set under reloadMu
	askers       map[string]*asker        // names answered asks-only without an ordinary reader; guarded by mu
	installing   map[string]*installWatch // installs under way, by package; guarded by mu
	queue        controlQueue             // the control worker's FIFO (control_queue.go)

	logsMu   sync.Mutex
	logs     map[string]*logRing // each installed key's recent masked stderr (logs.go); guarded by logsMu
	logModes map[string]bool     // each key's last installed serving mode, itself or not (logs.go); guarded by logsMu

	probe     sync.Once // whether this host can sandbox, asked once
	noSandbox error
	cgOnce    sync.Once // the delegated cgroup subtree, taken once
	cg        *cgroup.Tree
	cgErr     error
	filterOne sync.Once // the system-call filter, compiled once
	filter    []byte
	filterErr error

	fetch func(context.Context, installRequest, string) error // the git fetch of an install; nil is fetchDeploy, a test sets its own
	// afterInstallCheck runs after an install's last cancellation check, under reloadMu; nil but in a
	// test that stops the runner exactly there (J100).
	afterInstallCheck func()
	// applyStarted runs in apply once it is past its closing check; nil but in a test (J100).
	applyStarted func()

	// Ask AI is available only on its owner-bound Linux user-account runner.
	askAI          *askai.Controller
	askAIJobsLease *os.File

	events *eventSink // what the runner observed of each agent, written to its own log; nil writes nothing
}

// run learns who the runner is, loads what is installed, and answers calls
// until ctx ends.
func (r *runner) run(ctx context.Context) error {
	r.ctx, r.served = ctx, map[string]*served{}
	if err := r.become(); err != nil {
		return err
	}
	stopRelay, err := r.startRelay()
	if err != nil {
		return err
	}
	// Deferred first, so it runs last: the agents have stopped by then.
	defer stopRelay()
	r.configureAskAI()
	if r.askAIJobsLease != nil {
		defer r.askAIJobsLease.Close()
	}
	if r.askAI != nil {
		defer r.askAI.Close()
	}
	r.events = newEventSink(r)
	r.events.start()
	r.sweepStaging() // an install that was cut off leaves staging; nothing runs yet
	r.reload()
	fmt.Fprintf(r.say, "%s is the runner (%s), %s\n", r.name, version.String, r.summary())
	const poll = 55 * time.Second
	for {
		// The runner's own inbox: each agent's is read as that agent (serve.go).
		e, got, err := r.bus.next(ctx, poll, r.readHost, false)
		if ctx.Err() != nil {
			fmt.Fprintf(r.say, "%s: stopping\n", r.name)
			r.refuseQueued()
			r.stopKept()
			r.events.close()
			return nil
		}
		if err != nil {
			// The daemon being away is not the runner failing: wait, read again.
			fmt.Fprintf(r.say, "%s: %v; reading again\n", r.name, err)
			select {
			case <-time.After(2 * time.Second):
			case <-ctx.Done():
				r.refuseQueued()
				r.stopKept()
				r.events.close()
				return nil
			}
			continue
		}
		if got {
			r.handle(e)
		}
	}
}

// become learns who the runner is from its token, and refuses to be anything
// but an agent: a User's token is its person's own, which the runner never
// holds, and a runner holding it could act as them everywhere (runner M.10).
// The record and its ACL are its person's, set when it was created.
func (r *runner) become() error {
	who, err := r.bus.whoami()
	if err != nil {
		return fmt.Errorf("who am I: %w", err)
	}
	if !protocol.IsAgentName(who) {
		return fmt.Errorf("%s is a person, not a runner: start it with the token of its own runner agent, #runner@<realm> or #runner/<role>@<realm>, never the person's own", who)
	}
	r.name = who
	if n, err := protocol.ParseName(r.name); err == nil {
		r.realm = n.Realm
	}
	if r.realm == "" {
		// A runner registered bare learns the realm from the bus.
		if r.realm, err = r.bus.realm(); err != nil {
			return fmt.Errorf("the bus realm: %w", err)
		}
	}
	if r.pairs, err = r.spellingsPair(); err != nil {
		return fmt.Errorf("whether the bus pairs %s with its other spelling: %w", r.name, err)
	}
	owner, err := r.bus.ownerOf(r.name)
	if err != nil {
		return fmt.Errorf("whose runner %s is: %w", r.name, err)
	}
	r.person = owner
	return nil
}

// reload rereads what is installed, and forgets what stop calls took down. It
// never fails as a call: a bad file is a refused agent, or a load error, said
// in status and in the log by name.
func (r *runner) reload() {
	r.reloadMu.Lock()
	defer r.reloadMu.Unlock()
	r.bareTokenFiles(r.ctx)
	r.stopped = nil
	r.apply()
}

// apply rereads what is installed and serves it, keeping what stop calls took
// down stopped. It holds reloadMu.
func (r *runner) apply() {
	if r.closing.Load() {
		return // stopKept has begun: what an install or reload published is served at the next start
	}
	if r.applyStarted != nil {
		r.applyStarted()
	}
	list, err := loadSources(r.sources(), r.host)
	r.checkPackProtocols(list)
	recoveryErrors := recoverOverlays(r.host)
	for key, recoveryErr := range recoveryErrors {
		fmt.Fprintf(r.say, "%s: %s: recover merged overrides: %v\n", r.name, key, recoveryErr)
	}
	for i := range list {
		list[i].Stopped = r.stopped[list[i].Key]
		if recoveryErr := recoveryErrors.forKey(list[i].Key); recoveryErr != nil {
			list[i].Refused = fmt.Sprintf("recover merged overrides: %v", recoveryErr)
		}
		if list[i].Refused == "" {
			if err := publishOverlays(r.host, list[i].Key, list[i].overlayFiles); err != nil {
				list[i].Refused = fmt.Sprintf("publish merged overrides: %v", err)
			}
		}
	}
	if err == nil {
		r.noteModes(list)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.installed, r.loadErr = list, ""
	if err != nil {
		r.installed, r.loadErr = nil, err.Error()
		fmt.Fprintf(r.say, "%s: nothing loaded: %v\n", r.name, err)
	}
	r.serve(r.ctx)
	for _, in := range r.installed {
		if in.Unconfigured {
			fmt.Fprintf(r.say, "%s: %s is not configured: %s\n", r.name, in.Key, in.Refused)
		} else if in.Refused != "" {
			fmt.Fprintf(r.say, "%s: %s is refused: %s\n", r.name, in.Key, in.Refused)
		}
	}
}

func (r *runner) summary() string {
	st := r.status()
	refused, unconfigured := 0, 0
	for _, a := range st.Agents {
		switch a.State {
		case "refused":
			refused++
		case "unconfigured":
			unconfigured++
		}
	}
	line := fmt.Sprintf("%d installed, %d refused", len(st.Agents), refused)
	if unconfigured > 0 {
		line += fmt.Sprintf(", %d unconfigured", unconfigured)
	}
	return line
}

// The answer to `status`, as approved
// (Plans/R1.0-Release/runner-config.md#file-formats).
type statusAnswer struct {
	StartedAt *time.Time    `json:"started_at,omitempty"`
	AgentDir  string        `json:"agent_dir,omitempty"`
	RunnerDir string        `json:"runner_dir,omitempty"`
	Runner    string        `json:"runner"`
	Version   string        `json:"version"`
	Error     string        `json:"error,omitempty"`
	Agents    []agentStatus `json:"agents"`
}

type agentStatus struct {
	AgentDir  string        `json:"agent_dir,omitempty"`
	Serves    string        `json:"serves,omitempty"`
	Sandbox   string        `json:"sandbox,omitempty"`
	Limits    *statusLimits `json:"limits,omitempty"`
	StartedAt *time.Time    `json:"started_at,omitempty"`
	LastExit  *exitStatus   `json:"last_exit,omitempty"`
	Name      string        `json:"name"`
	Enabled   bool          `json:"enabled"`
	State     string        `json:"state"`
	Processes *processes    `json:"processes,omitempty"`
	Reason    string        `json:"reason,omitempty"`
	Key       string        `json:"key,omitempty"` // its agents.json key, which names its files
}

type processes struct {
	Running int `json:"running"`
	Min     int `json:"min"`
	Max     int `json:"max"`
}

func (r *runner) status() statusAnswer {
	r.mu.Lock()
	defer r.mu.Unlock()
	st := statusAnswer{AgentDir: r.agents, RunnerDir: r.host, Runner: r.name, Version: version.String, Error: r.loadErr, Agents: []agentStatus{}}
	if !r.startedAt.IsZero() {
		st.StartedAt = &r.startedAt
	}
	for _, in := range r.installed {
		a := agentStatus{Name: r.agentName(in), Key: in.Key, Enabled: in.enabled(), LastExit: in.LastExit}
		if in.Dir != "" {
			a.AgentDir = r.codeDir(in)
		}
		switch in.Agent.Serves {
		case "", "runner":
			if in.Agent.Command != "" {
				a.Serves = "runner"
			}
		case "itself":
			a.Serves = "itself"
		}
		// macOS has no sandbox to report: status names none there.
		if s := r.served[a.Name]; s != nil && runnerGOOS != "darwin" {
			a.Sandbox = "off"
			if s.box.Name() != "off" {
				a.Sandbox = "on"
				a.Limits = &statusLimits{MemoryBytes: s.jail.tmp, Processes: s.jail.processes, Files: s.jail.files, DiskBytes: s.jail.disk}
			}
		}
		switch {
		case in.Unconfigured:
			a.State, a.Reason = "unconfigured", in.Refused
		case in.Refused != "":
			a.State, a.Reason = "refused", in.Refused
		case !a.Enabled:
			a.State = "disabled"
			if in.Bundled && in.Host.Enabled == nil {
				a.State = "available"
			}
		case in.Stopped:
			a.State, a.Reason = "stopped", "stopped by a call; start or reload serves it again"
		default:
			a.State = "stopped"
			running := 0
			if r.retiring[in.Key] != nil {
				a.State = "starting"
			} else if s, ok := r.served[a.Name]; ok && s.kept != nil {
				running, a.StartedAt = s.kept.snapshot()
				a.State = "running"
				if running == 0 {
					a.State = "starting"
					if s.kept.idling() {
						a.State = "on demand"
					}
				}
			} else if ok {
				running = int(s.busy.Load())
				a.State = "idle"
				if running > 0 {
					a.State = "running"
				}
			}
			a.Processes = &processes{Running: running, Min: in.Span.Min, Max: in.Span.Max}
			if in.Agent.Start != "" {
				a.Processes.Min = 0
			}
		}
		st.Agents = append(st.Agents, a)
	}
	// An install under way is said as such until its publish, never as the
	// settled state of the package it replaces.
	pkgs := make([]string, 0, len(r.installing))
	for pkg := range r.installing {
		pkgs = append(pkgs, pkg)
	}
	sort.Strings(pkgs)
	for _, pkg := range pkgs {
		seen := false
		for i := range st.Agents {
			if a := &st.Agents[i]; a.Key == pkg || strings.HasPrefix(a.Key, pkg+"/") {
				a.State, a.Reason, seen = "installing", "an install of "+pkg+" is under way", true
			}
		}
		if !seen {
			n := r.local("#" + pkg)
			st.Agents = append(st.Agents, agentStatus{Name: n, Key: pkg, State: "installing", Reason: "an install of " + pkg + " is under way"})
		}
	}
	return st
}

// agentName is the host's complete name, or the directory and instance in
// the runner's own realm.
func (r *runner) agentName(in installed) string {
	if in.Host.Name != "" {
		return in.Host.Name
	}
	return r.local("#" + in.Key)
}

// local is a name the runner makes for its own agents: bare wherever the
// daemon pairs it with its own-realm spelling, and on a bare runner; in the
// realm otherwise, where the two would be different records. An agent whose
// only kept token is the old @realm file keeps that spelling, its record's,
// until it is migrated: the listing, the web face and a re-registration all
// name the record as registered.
func (r *runner) local(name string) string {
	if r.realm == "" {
		return name
	}
	full := name + "@" + strings.ToLower(r.realm)
	if r.pairs {
		dir := filepath.Join(r.host, "tokens")
		if !fileExists(filepath.Join(dir, url.PathEscape(name))) && fileExists(filepath.Join(dir, url.PathEscape(full))) {
			return full
		}
		return name
	}
	if r.name != "" && r.bare(r.name) == r.name {
		return name
	}
	return name + "@" + r.realm
}

// help is the runner's self-description, its answer to an ask for help
// (docs/constitution.md#agent-self-description).
func (r *runner) help(manage bool) string {
	help := "# " + r.name + `: a person's agent runner

Serves the agents installed in the shared agent.d, each under its own name
and sandbox, and answers calls about them. Its ACL admits status; other
operations require its Owner or Maintainers.

- status
  Answers JSON: the runner's name and version, and each installed agent with
  whether it is enabled, its state (idle, running, refused with a reason) and
  its processes running against their minimum and maximum.
  Ask with --status for a health line that counts unconfigured agents separately.
  Example: agent-bus call '` + r.name + `' status
- reload
  Waits up to 15 seconds for replacement kept readers; unfinished replacements
  are reported as starting.
  Rereads what is installed, starting what was added or enabled, stopping
  what was removed, and restarting an agent that serves itself when its
  command, package content or environment changed; then answers as status does. It also serves
  again what a stop call took down.
The calls below are for the runner's Owner and Maintainers only.
- install [--replace] <agent> [git <url> <full-commit>]
  Deploys a bundled package or a self-contained repository pinned to a full
  commit. Writes only a host-provisioned writable --agents directory; an
  existing package needs --replace. Private git access uses the host's key.
- remove <agent>
  Removes its package, inventory and host settings; keeps work data, tokens
  and bus records. A bundled name is refused: disable it instead.
- start <agent>, stop <agent>, restart <agent>
  Serves the agent, stops serving it, or both in turn, until the next reload
  or the runner's restart. The agent is its name or its agents.json key. A
  message already being run finishes; what waits stays in its inbox. Answers
  as status does.
  Example: agent-bus call '` + r.name + `' 'restart #hello@host'
- enable <agent>, disable <agent>
  Writes enabled true or false on its runner/agents.json entry, which lasts,
  then applies it. Answers as status does.
- logs <agent>
  Answers the agent's recent stderr as the runner journaled it, secrets
  masked: the last 200 lines or 64 KiB, whichever is smaller, kept in memory
  since the runner started.
- read <file>
  Answers JSON: the file and whether it exists. Host env files give only
  sha256, size and variable names, never values; other files give content. A file is
  agent.d/<agent>/agent.json or env.dist (the author's, read only),
  runner/agents.json, or runner/<agent>[/<instance>]/env or agent.json (an
  override of processes, idle, deadline, depends and start).
  Example: agent-bus call '` + r.name + `' 'read runner/mail/work/env'
- write <file>
  The rest of the message, after its first line, replaces one of the host's
  files whole, checked first as the runner reads it; then applied. Answers as
  status does.
- create <agent>/<instance>, delete <agent>/<instance>
  Adds an instance, its agents.json entry and an empty env, or removes them
  with its overrides; its work, kept token and bus record stay. Answers as
  status does.
- backup
  Encrypts runner/ with age to the Owner's enrolled ssh-ed25519 keys and
  writes it to runner/backups/; work/, .deploy/, .merged/ and the backups
  stay out. Answers the archive's public sidecar, never a value. Restore it
  on the host: agent-bus-runner restore <archive> --key=<file> --host=<dir>.`
	if !manage {
		before, _, _ := strings.Cut(help, "\n- reload\n")
		return before
	}
	return help
}

// queueCall hands a call to the control worker, or refuses it at once.
func (r *runner) queueCall(e protocol.Envelope, j controlJob) {
	if err := r.enqueue(j); err != nil {
		r.answer(e, "error: "+err.Error())
	}
}

// install stages a package off every lock, then queues its publish on the
// control worker. The package shows as installing from here to the publish.
func (r *runner) install(e protocol.Envelope, body string) {
	in, err := parseInstall(body)
	var w *installWatch
	if err == nil {
		w, err = r.beginInstall(in.agent)
	}
	if err != nil {
		r.answer(e, "error: "+err.Error())
		return
	}
	go func() {
		defer r.endInstall(in.agent, w)
		ctx := r.ctx
		if ctx == nil {
			ctx = context.Background()
		}
		if !e.Deadline.IsZero() {
			var cancel context.CancelFunc
			ctx, cancel = context.WithDeadline(ctx, e.Deadline)
			defer cancel()
		}
		err := r.installThrough(ctx, body, func(publish func() error) error {
			done := make(chan error, 1)
			if err := r.enqueue(controlJob{
				run: func() {
					err := publish()
					r.endInstall(in.agent, w)
					done <- err
				},
				refuse: func(reason string) { done <- errors.New(reason) },
			}); err != nil {
				return err
			}
			return <-done
		})
		if err != nil {
			r.answer(e, "error: "+err.Error())
			return
		}
		r.answer(e, string(mustJSON(r.status())))
	}()
}

func (r *runner) answer(e protocol.Envelope, answer string) {
	back, topic, tag := e.From, e.Topic, e.Tag
	if e.ReplyTo != nil {
		back, topic, tag = e.ReplyTo.Name, e.ReplyTo.Topic, e.ReplyTo.Tag
	}
	if err := r.bus.post("/send", protocol.Envelope{To: back, Topic: topic, Tag: tag, Body: answer, Re: e.ID}, nil); err != nil {
		fmt.Fprintf(r.say, "%s: could not answer %s: %v\n", r.name, e.ID, err)
	}
}

// mayManage is whether the sender is the runner's Owner or one of its
// Maintainers, as the daemon worked out at the send (docs/03-records-agent.md):
// only toward the runner itself, never a role carried in from a record that
// forwarded here.
func (r *runner) mayManage(e protocol.Envelope) bool {
	if e.OriginalTo != "" && e.OriginalTo != r.name {
		return false
	}
	for _, role := range e.Roles {
		if role == "owner" || role == "maintainer" {
			return true
		}
	}
	return false
}

func verbOf(body string) string {
	if f := strings.Fields(body); len(f) > 0 {
		return f[0]
	}
	return ""
}

func mustJSON(v any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return b
}

// client is the runner's half of the HTTP API, over its account socket.
type client struct {
	http  *http.Client
	base  string
	token string
}

func newClient(addr string) *client {
	c, base := api.DialClient(addr)
	// The runner is its person's agent wherever it connects, so its token is
	// always stated: an account socket alone would make it the account's User.
	return &client{http: c, base: base, token: os.Getenv("AGENT_BUS_TOKEN")}
}

func (c *client) do(ctx context.Context, method, path string, q url.Values, body any) ([]byte, int, error) {
	return c.doWith(ctx, method, path, q, body, nil)
}

func (c *client) doWith(ctx context.Context, method, path string, q url.Values, body any, header map[string]string) ([]byte, int, error) {
	var buf io.Reader
	if body != nil {
		buf = bytes.NewReader(mustJSON(body))
	}
	u := c.base + path
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, method, u, buf)
	if err != nil {
		return nil, 0, err
	}
	if c.token != "" {
		req.Header.Set(api.HeaderToken, c.token)
	}
	req.Header.Set("Content-Type", "application/json")
	for k, v := range header {
		req.Header.Set(k, v)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	out, err := io.ReadAll(resp.Body)
	return out, resp.StatusCode, err
}

// as is the same client speaking with another token: an agent's, to answer
// as that agent on the same socket.
func (c *client) as(token string) *client {
	cc := *c
	cc.token = token
	return &cc
}

func (c *client) post(path string, body, into any) error {
	return c.postContext(context.Background(), path, body, into)
}

func (c *client) postContext(parent context.Context, path string, body, into any) error {
	ctx, cancel := context.WithTimeout(parent, 30*time.Second)
	defer cancel()
	out, code, err := c.do(ctx, "POST", path, nil, body)
	if err != nil {
		return err
	}
	if code >= 400 {
		return errors.New(strings.TrimSpace(string(out)))
	}
	if into != nil {
		return json.Unmarshal(out, into)
	}
	return nil
}

// spellingsPair is whether the daemon holds a name and its own-realm spelling
// as one record (internal/core/spelling.go), asked of the daemon itself: the
// runner's own name, looked up in its other spelling, answers as itself. No
// such name means they do not; any other failure is the daemon's, and is
// returned, so the runner starts again rather than guess wrong until its next
// restart.
func (r *runner) spellingsPair() (bool, error) {
	if r.realm == "" {
		return false, nil
	}
	other := r.bare(r.name)
	if other == r.name {
		other = r.name + "@" + r.realm
	}
	rec, err := r.bus.lookupRecord(context.Background(), other)
	if errors.Is(err, errNoSuchName) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	// A found record that names nothing valid answers nothing either way.
	if n, err := protocol.ParseName(rec.Name); err != nil || n.String() != rec.Name {
		return false, fmt.Errorf("the daemon found %s but named no valid record: %q", other, rec.Name)
	}
	return rec.Name == r.name, nil
}

// errNoSuchName is a lookup the daemon answered with no such name.
var errNoSuchName = errors.New("no such name")

// realm is the bus's own realm, as its status says it, or "".
func (c *client) realm() (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	out, code, err := c.do(ctx, "GET", "/status", nil, nil)
	if err != nil {
		return "", err
	}
	if code >= 400 {
		return "", errors.New(strings.TrimSpace(string(out)))
	}
	var st struct {
		Realm string `json:"realm"`
	}
	if err := json.Unmarshal(out, &st); err != nil {
		return "", fmt.Errorf("the daemon did not say: %s", strings.TrimSpace(string(out)))
	}
	return st.Realm, nil
}

// lookupRecord is the record name finds, its name as the daemon holds it and
// its Owner, from one answer, ended early when parent is.
func (c *client) lookupRecord(parent context.Context, name string) (protocol.Record, error) {
	ctx, cancel := context.WithTimeout(parent, 30*time.Second)
	defer cancel()
	out, code, err := c.do(ctx, "GET", "/lookup", url.Values{"name": {name}}, nil)
	if err != nil {
		return protocol.Record{}, err
	}
	if code == http.StatusNotFound {
		return protocol.Record{}, fmt.Errorf("%w: %s", errNoSuchName, strings.TrimSpace(string(out)))
	}
	if code >= 400 {
		return protocol.Record{}, errors.New(strings.TrimSpace(string(out)))
	}
	var rec protocol.Record
	if err := json.Unmarshal(out, &rec); err != nil || rec.Owner == "" {
		return protocol.Record{}, fmt.Errorf("the daemon did not say whose %s is", name)
	}
	return rec, nil
}

// whoami is the name the client's token is.
func (c *client) whoami() (string, error) { return c.whoamiIn(context.Background()) }

// whoamiIn is whoami, ended early when parent is.
func (c *client) whoamiIn(parent context.Context) (string, error) {
	ctx, cancel := context.WithTimeout(parent, 30*time.Second)
	defer cancel()
	out, code, err := c.do(ctx, "GET", "/status", nil, nil)
	if err != nil {
		return "", err
	}
	if code >= 400 {
		return "", errors.New(strings.TrimSpace(string(out)))
	}
	var st struct {
		You string `json:"you"`
	}
	if err := json.Unmarshal(out, &st); err != nil || st.You == "" {
		return "", fmt.Errorf("the daemon did not say: %s", strings.TrimSpace(string(out)))
	}
	return st.You, nil
}

// ownerOf is who owns a record the client may see.
func (c *client) ownerOf(name string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	out, code, err := c.do(ctx, "GET", "/lookup", url.Values{"name": {name}}, nil)
	if err != nil {
		return "", err
	}
	if code >= 400 {
		return "", errors.New(strings.TrimSpace(string(out)))
	}
	var rec struct {
		Owner string `json:"owner"`
	}
	if err := json.Unmarshal(out, &rec); err != nil || rec.Owner == "" {
		return "", fmt.Errorf("the daemon did not say whose %s is", name)
	}
	return rec.Owner, nil
}

// next waits up to poll for one message on the client's own inbox. host states
// where the reader is, and share says it is one of a pool (a second unfiltered
// reader of the same name is then meant, not a mistake).
func (c *client) next(ctx context.Context, poll time.Duration, host string, share bool) (protocol.Envelope, bool, error) {
	q := url.Values{"wait": {poll.String()}}
	if host != "" {
		q.Set("host", host)
	}
	if share {
		q.Set("share", "1")
	}
	return c.consume(ctx, poll, q)
}

// nextAsks is next for the asks-only read: only a message that carries an ask
// is taken, ordinary ones stay queued, and it may wait beside the agent's own
// unfiltered reader (RT25).
func (c *client) nextAsks(ctx context.Context, poll time.Duration) (protocol.Envelope, bool, error) {
	read, cancel := leaving(ctx)
	defer cancel()
	return c.consume(read, poll, url.Values{"wait": {poll.String()}, "asks": {"only"}})
}

// leaving is a context for one read that ends with ctx, but loses no message
// the daemon has already handed over: at ctx's end it closes only the sending
// half of the read's connection. The daemon sees the reader leave and hands it
// nothing more; an answer on its way still arrives.
func leaving(ctx context.Context) (context.Context, context.CancelFunc) {
	read, cancel := context.WithCancel(context.WithoutCancel(ctx))
	var mu sync.Mutex
	var conn net.Conn
	leave := func() { // holds mu
		if half, ok := conn.(interface{ CloseWrite() error }); ok {
			half.CloseWrite()
		} else if conn != nil {
			cancel()
		}
	}
	stop := context.AfterFunc(ctx, func() {
		mu.Lock()
		defer mu.Unlock()
		leave()
		time.AfterFunc(5*time.Second, cancel) // a daemon that does not answer
	})
	read = httptrace.WithClientTrace(read, &httptrace.ClientTrace{GotConn: func(got httptrace.GotConnInfo) {
		mu.Lock()
		defer mu.Unlock()
		if conn = got.Conn; ctx.Err() != nil {
			leave()
		}
	}})
	return read, func() { stop(); cancel() }
}

// waiting waits up to poll until a message is queued that no reader was free
// to take, and leaves it there.
func (c *client) waiting(ctx context.Context, poll time.Duration) (bool, error) {
	read, cancel := context.WithTimeout(ctx, poll+15*time.Second)
	defer cancel()
	out, code, err := c.do(read, "GET", "/consume", url.Values{"wait": {poll.String()}, "take": {"none"}}, nil)
	switch {
	case err != nil:
		return false, err
	case code >= 500:
		return false, errors.New(strings.TrimSpace(string(out)))
	}
	// A refusal counts as a message: started for nothing, the agent goes idle
	// again; left stopped, it would answer nobody.
	return code != http.StatusNoContent, nil
}

func (c *client) consume(ctx context.Context, poll time.Duration, q url.Values) (protocol.Envelope, bool, error) {
	var e protocol.Envelope
	read, cancel := context.WithTimeout(ctx, poll+15*time.Second)
	defer cancel()
	out, code, err := c.do(read, "GET", "/consume", q, nil)
	switch {
	case err != nil:
		return e, false, err
	case code == http.StatusNoContent:
		return e, false, nil
	case code >= 400:
		return e, false, errors.New(strings.TrimSpace(string(out)))
	}
	if err := json.Unmarshal(out, &e); err != nil {
		return e, false, fmt.Errorf("not an envelope: %w", err)
	}
	return e, true, nil
}
