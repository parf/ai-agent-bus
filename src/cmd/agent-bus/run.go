// `agent-bus run`, the dedicated runner, publishes a shell script as an agent.
//
// The script never reads the inbox: this process is its one reader, it
// spawns the script per message, and the script's stdout is the reply. That
// is the whole contract (docs/06-dedicated-runner.md#script-agents).
//
// Each script gets one work directory it may write to, is confined when it
// asks to be, and leaves a note that `stop` and `logs` read (agent.go).
// Supervision — timeouts, restart with backoff — is the runner's (agent-bus-runner).
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/parf/ai-agent-bus/internal/agentmeta"
	"github.com/parf/ai-agent-bus/internal/api"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/parf/ai-agent-bus/internal/envfile"
	"github.com/parf/ai-agent-bus/internal/jsonshape"
	"github.com/parf/ai-agent-bus/internal/ports"
	"github.com/parf/ai-agent-bus/internal/proctitle"
	"github.com/parf/ai-agent-bus/internal/protocol"
	"github.com/parf/ai-agent-bus/internal/sandbox"
	scriptpkg "github.com/parf/ai-agent-bus/internal/script"
)

// An agent description, from flags or from JSON on stdin. The two forms
// carry the same fields so that one can be pasted from the other.
type agent struct {
	PackageDir string `json:"package_dir,omitempty"`
	NoAsks     bool   `json:"no_asks,omitempty"`
	metadata   *agentmeta.Manifest
	Name       string   `json:"name"`
	Allow      []string `json:"allow,omitempty"`
	Algo       string   `json:"algo"`      // json: envelope on stdin · args: body as argv[1]
	Script     string   `json:"script"`    // the program to run
	Descr      string   `json:"descr"`     // what ls and the MCP catalog show
	Instances  int      `json:"instances"` // how many may run at once
	Sandbox    string   `json:"sandbox"`   // on or off; unset is off — confinement is asked for
	Network    bool     `json:"network"`   // a script that needs one says so; off otherwise
	// Roles is the list of roles this script understands, registered on the
	// Agent for its Owner to know what to assign; informational
	// (Plans/R1.0-Release/roles.md#roles-are-for-agents).
	Roles []string `json:"roles,omitempty"`
	Tags  []string `json:"tags,omitempty"`

	// Worked out at start rather than stated: how the script is confined,
	// the one directory it may write to, what it must still be able to read,
	// and where its output goes.
	box            ports.Sandbox
	work           string
	read           []string
	stayRegistered bool // preserve the registration for an external supervisor
	// passToken is the launcher's --pass-token, never JSON or package
	// metadata; token is the agent's own credential, held only then, and
	// addr the bus this runner reads, the one place it may go.
	passToken bool
	token     string
	addr      string
	say       io.Writer
	stop      context.Context // ends on ctrl-c or `stop`; an answer retried while the daemon is away gives up then
}

const (
	// A form names what reaches the child, and that decides the rest. `json`
	// is the envelope on stdin; `args` is the body as argv[1]. `std` is the
	// raw body on stdin and the stream forms keep the process, neither of
	// which is built yet — docs/06-dedicated-runner.md#script-agents.
	algoJSON = "json"
	algoArgs = "args"
)

func serveScript(args []string) error {
	ag, err := describe(args)
	if err != nil {
		return err
	}
	// Two readers of one inbox is the mistake the rule exists for
	// (docs/04-messaging.md#one-reader-per-inbox), and a second `run` of
	// the same name here is exactly that — said plainly rather than left to
	// surface as a refused consume a second later.
	lock, err := hold(ag.Name)
	if err != nil {
		if r, aerr := alive(ag.Name); aerr == nil {
			return fmt.Errorf("%s is already running here as pid %d; stop it first", r.Name, r.PID)
		}
		return err
	}
	defer lock.Close()
	if r, err := alive(ag.Name); err == nil {
		return fmt.Errorf("%s is already running here as pid %d; stop it first", r.Name, r.PID)
	}
	// Refuse local launch errors before changing the registry or identity.
	if ag.box, err = sandbox.Pick(ag.Sandbox); err != nil {
		return err
	}
	ag.work = workPath(ag.Name)
	if err := os.MkdirAll(ag.work, 0o700); err != nil {
		return fmt.Errorf("no work directory for %s: %w", ag.Name, err)
	}
	ag.read = scriptDir(ag.Script)
	log, err := openLog(ag.Name)
	if err != nil {
		return err
	}
	defer log.Close()
	// Both, because the person who started it is watching the terminal and
	// whoever runs `logs` later is not.
	ag.say = io.MultiWriter(os.Stderr, log)
	// The bus this runner is about to read, resolved as its transport
	// resolves it: the address given, or else the socket found with the
	// launcher's credential. A script handed the agent's token goes there.
	if ag.passToken {
		if ag.addr = explicitAddress(); ag.addr == "" {
			if ag.addr, err = api.DiscoverClientSocket(os.Getenv("AGENT_BUS_TOKEN") != ""); err != nil {
				return err
			}
		}
	}

	if err := postQuiet("/register", protocol.Record{
		Name: ag.Name, Kind: protocol.KindAgent, Script: ag.Script, Descr: ag.Descr,
		Allow: ag.Allow, Roles: ag.Roles, Tags: ag.Tags,
	}); err != nil {
		return err
	}
	// From here on this process *is* the agent: it reads the agent's
	// inbox and answers from it, not from whatever name launched it.
	// The record above keeps the launcher as its owner, which is exactly
	// what lets it collect the agent's own credential — a name is bound
	// to its token, so switching names means switching both.
	// See docs/02-access.md#what-a-call-carries.
	tok, err := tokenFor(ag.Name)
	if err != nil {
		return err
	}
	os.Setenv("AGENT_BUS_NAME", ag.Name)
	useToken(tok)
	if ag.passToken {
		ag.token = tok
		// useToken may have moved this runner to the shared socket.
		if moved := explicitAddress(); moved != "" {
			ag.addr = moved
		}
	}

	fmt.Fprintf(ag.say, "%s is %s (%s, %d at a time, sandbox %s, work %s); ctrl-c to stop\n",
		ag.Name, ag.Script, ag.Algo, ag.Instances, ag.box.Name(), ag.work)

	r := running{
		Name: ag.Name, PID: os.Getpid(), Script: ag.Script,
		Sandbox: ag.box.Name(), Log: logPath(ag.Name), Started: time.Now(),
	}
	if err := r.note(); err != nil {
		return fmt.Errorf("could not leave a note for stop and logs: %w", err)
	}
	defer os.Remove(notePath(ag.Name))
	serveErr := serve(ag)
	// A deliberate exit normally leaves no name behind: when nothing is waiting,
	// the runner unregisters itself, unless --stay-registered preserves the name
	// for an external supervisor. A daemon
	// that refuses — messages still queued — keeps the name. Only the
	// deliberate stop unregisters: an error exit (a refused read, a daemon
	// that went away) keeps the name too, so a transient fault does not
	// take the registration with it, which is also the answer for a crash:
	// no graceful exit, no unregister (docs/06-dedicated-runner.md#script-agents).
	if serveErr == nil && !ag.stayRegistered {
		if err := unregisterStopped(ag.Name); err != nil {
			fmt.Fprintf(ag.say, "%s stays registered: %v\n", ag.Name, err)
		} else {
			fmt.Fprintf(ag.say, "%s unregistered\n", ag.Name)
		}
	}
	return serveErr
}

// A cancelled HTTP consume can finish before its daemon waiter is released.
// Retry only a confirmed busy refusal, after observing this inbox empty and
// idle. A transport failure may have removed the record and is never replayed.
func unregisterStopped(name string) error {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	for {
		out, code, err := callCtx(ctx, "POST", "/unregister", nil, map[string]string{"name": name})
		if err != nil {
			return err
		}
		if code < http.StatusBadRequest {
			return nil
		}
		refusal := fmt.Errorf("%s", strings.TrimSpace(string(out)))
		if code != http.StatusConflict {
			return refusal
		}
		for {
			out, code, err = callCtx(ctx, "GET", "/lookup", url.Values{"name": {name}}, nil)
			if err != nil || code >= http.StatusBadRequest {
				return refusal
			}
			var record protocol.Record
			if json.Unmarshal(out, &record) != nil || record.Name != name || record.Readers == nil || record.Queued != 0 {
				return refusal
			}
			if *record.Readers == 0 {
				break
			}
			select {
			case <-ctx.Done():
				return refusal
			case <-time.After(10 * time.Millisecond):
			}
		}
	}
}

// openLog is where the agent and its scripts write. Append, because a
// an agent restarted by hand should not throw away what the last run said.
func openLog(name string) (*os.File, error) {
	if err := os.MkdirAll(filepath.Dir(logPath(name)), 0o700); err != nil {
		return nil, err
	}
	return os.OpenFile(logPath(name), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
}

// scriptDir is the directory the script itself lives in, which a private
// /tmp would otherwise hide from the child along with everything else there.
// The script is a shell command line, so the program is its first word, and
// something that is not a path (a bare `echo`) has no directory to keep.
func scriptDir(script string) []string {
	fields := strings.Fields(script)
	if len(fields) == 0 {
		return nil
	}
	p, err := filepath.Abs(fields[0])
	if err != nil {
		return nil
	}
	if _, err := os.Stat(p); err != nil {
		return nil
	}
	return []string{filepath.Dir(p)}
}

// The usage a bare `run` answers with, and where to read more.
var runUsage = verbUsage("run")

// describe reads the agent either from the command line or, given `-`, as
// JSON on stdin.
func describe(args []string) (agent, error) {
	var ag agent
	pos, flags, err := split(args)
	if err := only(flags, err, "algo", "descr", "sandbox", "allow", "network", "roles", "tags", "stay-registered", "package-dir", "no-asks", "pass-token"); err != nil {
		return ag, err
	}
	// The token is granted by the bare flag alone: a value, even =false, is
	// refused rather than read as on.
	for _, a := range args {
		if a == "--" {
			break
		}
		if strings.HasPrefix(a, "--pass-token=") {
			return ag, errors.New("--pass-token takes no value")
		}
	}

	// -5 means five at a time. It is not a --flag, so it arrives as a
	// positional; the first one that looks like a count is taken out before
	// the rest is read, and only the first, so a script named `-5` is still
	// reachable as `./-5`.
	count := 0
	for i, a := range pos {
		if n, err := strconv.Atoi(strings.TrimPrefix(a, "-")); err == nil && strings.HasPrefix(a, "-") && n > 0 {
			count = n
			pos = append(pos[:i:i], pos[i+1:]...)
			break
		}
	}

	// Stdin is read only when asked for: `-` is the JSON form, `-5 -`
	// included, the flag then overriding what stdin says
	// (docs/06-dedicated-runner.md#script-agents). With neither a name nor `-`
	// there is nothing to serve, and waiting on a terminal for JSON nobody
	// knows to type is a hang, not a prompt.
	fromStdin := len(pos) == 1 && pos[0] == "-"
	if len(pos) == 0 {
		return ag, errors.New(runUsage)
	}
	if fromStdin {
		if err := jsonshape.Decode(os.Stdin, &ag); err != nil {
			return ag, fmt.Errorf("bad agent JSON on stdin: %w", err)
		}
	} else {
		// The script is one argument, and it is a shell command line, so
		// joining several would silently lose their quoting.
		if len(pos) > 2 {
			return ag, fmt.Errorf("run wants one script; quote it if it is a command line: %q",
				strings.Join(pos[1:], " "))
		}
		ag.Name = pos[0]
		if len(pos) == 2 {
			ag.Script = pos[1]
		}
	}
	if v, present := flags["algo"]; present {
		ag.Algo = v
	}
	if v, present := flags["descr"]; present {
		ag.Descr = v
	}
	if count > 0 {
		ag.Instances = count
	}

	if ag.Name != "" && !strings.HasPrefix(ag.Name, "#") {
		return ag, fmt.Errorf("run requires a complete #agent name")
	}

	if ag.Name == "" || ag.Script == "" {
		return ag, fmt.Errorf("an agent needs a name and a script")
	}
	// A path is absolute or it is refused: the dedicated runner starts scripts in its
	// work directory, so any relative path — ./hi.sh or bin/hi.sh alike —
	// would name something else there. A bare command (echo) is found on
	// PATH and is not a path at all.
	if fields := strings.Fields(ag.Script); len(fields) > 0 && strings.Contains(fields[0], "/") && !filepath.IsAbs(fields[0]) {
		return ag, fmt.Errorf("use an absolute script path: the dedicated runner starts scripts in its work directory, not the launch directory")
	}
	if ag.Algo == "" {
		ag.Algo = algoArgs
	}
	if ag.Algo != algoJSON && ag.Algo != algoArgs {
		return ag, fmt.Errorf("--algo is %s or %s", algoJSON, algoArgs)
	}
	if ag.Instances <= 0 {
		ag.Instances = 1
	}
	// Overridden by the flag the same way -N overrides the JSON form.
	if v := flags["sandbox"]; v != "" {
		ag.Sandbox = v
	}
	// Not under a sandbox: its job's environment goes on systemd-run's command
	// line, and the bus socket is not mounted in.
	ag.passToken = has(flags, "pass-token")
	if ag.passToken && ag.Sandbox == "on" {
		return ag, errors.New("--pass-token works only with --sandbox=off")
	}
	if has(flags, "allow") {
		ag.Allow = allow(flags)
	}
	if has(flags, "network") {
		ag.Network = true
	}
	if has(flags, "tags") {
		ag.Tags = []string{flags["tags"]}
	}
	ag.Tags, err = protocol.NormalizeTags(ag.Tags)
	if err != nil {
		return ag, err
	}
	if has(flags, "roles") {
		ag.Roles = nil
		for _, r := range strings.Split(flags["roles"], ",") {
			if r = strings.TrimSpace(r); r != "" {
				ag.Roles = append(ag.Roles, r)
			}
		}
	}
	ag.stayRegistered = has(flags, "stay-registered")
	ag.NoAsks = ag.NoAsks || has(flags, "no-asks")
	if v, ok := flags["package-dir"]; ok {
		ag.PackageDir = v
	}
	if ag.PackageDir != "" {
		if !filepath.IsAbs(ag.PackageDir) {
			return ag, fmt.Errorf("--package-dir must be absolute")
		}
		m, err := agentmeta.Load(ag.PackageDir)
		if err != nil {
			return ag, err
		}
		ag.metadata = &m
		ag.Descr = m.Description
	}
	return ag, nil
}

// serve is the one reader of the agent's inbox. It consumes in this
// goroutine — one unfiltered read, as the design requires
// (docs/04-messaging.md#one-reader-per-inbox) — and runs the script in
// others, up to Instances at once.
//
// Stopping is graceful and nothing more: the consume is cut short, no further
// message is taken, and the scripts already running are waited for — however
// long they take. There is no supervision here to do anything else.
func serve(ag agent) error {
	var calls atomic.Uint64
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ag.stop = ctx
	bus := &link{say: ag.say, name: ag.Name}
	defer proctitle.StartNoted("agent-bus run", ag.Name, &calls, bus.note)()

	slots := make(chan struct{}, ag.Instances)
	var running sync.WaitGroup
	defer running.Wait()

	const poll = 55 * time.Second
	q := url.Values{"wait": {poll.String()}}
	// Where this agent runs, stated on every read so a listing of the name
	// shows its hosts; one the daemon would refuse is left out, with a note.
	if host, why := api.ReaderHost(); host != "" {
		q.Set("host", host)
	} else if why != "" {
		fmt.Fprintf(ag.say, "%s: %s\n", ag.Name, why)
	}
	for {
		// The slot is taken *before* the consume, so a message is only ever
		// taken off the daemon when there is a worker free to run it. Taking
		// it after would hold one message inside this process, out of reach
		// of anything else if the agent then died.
		select {
		case slots <- struct{}{}:
		case <-ctx.Done():
			fmt.Fprintf(ag.say, "%s: stopping\n", ag.Name)
			return nil
		}

		// A long poll with no answer well past its wait is a link that died
		// without saying so — a dropped network, a half-open forward.
		read, done := context.WithTimeout(ctx, poll+readGrace)
		stopWatch := bus.watchReader(read)
		e, _, got, err := next(read, q)
		done()
		stopWatch()
		if err != nil || !got {
			<-slots
			if err == nil {
				bus.up()
				continue // nothing arrived before the deadline
			}
			if ctx.Err() != nil {
				fmt.Fprintf(ag.say, "%s: stopping\n", ag.Name)
				return nil
			}
			// The daemon being away is not the agent failing: wait for it
			// and read again. A refusal ends the runner, as before.
			// Just after the link dropped, a second reader is most likely our
			// own last long poll, still waiting on a daemon that never saw
			// the link go; it ends within one poll.
			if !isAway(err, 0) && !(isTwoReads(err) && bus.recovering(poll+readGrace)) {
				return err
			}
			if !bus.down(ctx, err) {
				fmt.Fprintf(ag.say, "%s: stopping\n", ag.Name)
				return nil
			}
			continue
		}
		bus.up()

		calls.Add(1)
		running.Add(1)
		go func(e protocol.Envelope) {
			defer running.Done()
			defer func() { <-slots }()
			handle(ag, e)
		}(e)
	}
}

// next is the one consume: long-poll, tell "nothing arrived" apart from a
// refusal, and decode. Every reader here goes through it — the agent loop,
// the `consume` verb and the wait inside `call` — so "no message" cannot come
// to mean three things. The raw body comes back too, because a reader that
// prints is printing what the daemon said, not a re-encoding of it.
func next(ctx context.Context, q url.Values) (protocol.Envelope, []byte, bool, error) {
	var e protocol.Envelope
	body, code, err := callCtx(ctx, "GET", "/consume", q, nil)
	switch {
	case err != nil:
		return e, nil, false, err
	case code == http.StatusNoContent:
		return e, nil, false, nil
	case code >= 400:
		err := fmt.Errorf("%s", strings.TrimSpace(string(body)))
		if isAway(nil, code) {
			err = away{err}
		}
		if code == http.StatusConflict {
			if q.Get("call") != "" {
				var terminal struct {
					Kind  string `json:"kind"`
					Error string `json:"error"`
				}
				if json.Unmarshal(body, &terminal) == nil && terminal.Kind == "no_readers" {
					return e, nil, false, callNoReaders{terminal.Error}
				}
			}
			err = twoReads{err}
		}
		return e, nil, false, err
	}
	if err := json.Unmarshal(body, &e); err != nil {
		return e, body, false, fmt.Errorf("the daemon sent something that is not an envelope: %w", err)
	}
	return e, body, true, nil
}

// handle runs the script once and answers with what it printed. A non-zero
// exit sends no reply — the caller waits and times out. That says the script
// failed, not that it did nothing: it may have got half way first.
//
// A script that succeeds and prints nothing sends `done` instead. Without it
// the caller has an `ack` and then silence forever, which is the one case
// `done` exists for; a script that answers skips it, because a reply has
// plainly finished. See docs/04-messaging.md#receipts.
func handle(ag agent, e protocol.Envelope) {
	// A receipt is news about a message this agent sent, not work: it is
	// taken off the inbox and never runs the script, which would answer it
	// (docs/04-messaging.md#receipts).
	if e.Receipt != "" {
		return
	}
	// Receipts and the answer all go where the request said they should,
	// which is the sender unless it named a third party.
	// See docs/04-messaging.md#reply-routing.
	// Nobody is waiting any more, so the work is not worth doing — that is
	// the whole reason the deadline travels. Checked before the ack, because
	// an ack for a request that will never be run says the opposite of the
	// truth. See docs/04-messaging.md#request-and-reply.
	if e.TooLate(time.Now()) {
		fmt.Fprintf(ag.say, "%s: %s arrived after its caller gave up at %s; not run\n",
			ag.Name, e.ID, e.Deadline.Format(time.RFC3339))
		return
	}
	back, topic, tag := e.From, e.Topic, e.Tag
	if e.ReplyTo != nil {
		back, topic, tag = e.ReplyTo.Name, e.ReplyTo.Topic, e.ReplyTo.Tag
	}
	// While the daemon is away, a receipt or answer is retried until the
	// caller stops waiting — its deadline, or answerFor after output is ready — so a
	// short restart loses nothing that was already worked out.
	until := func() time.Time {
		if !e.Deadline.IsZero() {
			return e.Deadline
		}
		return time.Now().Add(answerFor)
	}
	stop := ag.stop
	if stop == nil {
		stop = context.Background()
	}
	say := func(kind string) {
		r := protocol.Envelope{To: back, Topic: topic, Tag: tag, Receipt: kind, Re: e.ID}
		send := func() error { return deliver(stop, until(), "/send", r) }
		// The ack is tried once, briefly and never past the caller's
		// deadline: waiting on it would hold the work up.
		if kind == protocol.ReceiptAck {
			by := time.Now().Add(ackFor)
			if !e.Deadline.IsZero() && e.Deadline.Before(by) {
				by = e.Deadline
			}
			send = func() error { return sendOnce(context.WithoutCancel(stop), by, "/send", r) }
		}
		if err := send(); err != nil {
			fmt.Fprintf(ag.say, "%s: could not %s %s: %v\n", ag.Name, kind, e.ID, err)
		}
	}
	handlers := map[string]agentmeta.AskHandler{}
	if ag.metadata != nil {
		handlers = ag.metadata.AskHandlers(ag.PackageDir, e.Roles, ag.Name)
	} else {
		handlers[protocol.AskMCP] = func() (string, error) { return `{"tools":[]}`, nil }
	}
	if state := scriptStatus(ag.stop); state != "" && (ag.metadata == nil || ag.metadata.AnswersAsk(protocol.AskStatus)) {
		handlers[protocol.AskStatus] = func() (string, error) { return state, nil }
	}
	if e.Ask != "" && (handlers[e.Ask] != nil || ag.NoAsks || ag.metadata != nil && !ag.metadata.AnswersAsk(e.Ask)) {
		body, _, err := agentmeta.DispatchAsk(e.Ask, handlers)
		if err != nil {
			body = "error: " + err.Error()
		}
		if err := deliver(context.WithoutCancel(stop), until(), "/send", protocol.Envelope{To: back, Topic: topic, Tag: tag, Body: body, Re: e.ID}); err != nil {
			fmt.Fprintf(ag.say, "%s: ask answer: %v\n", ag.Name, err)
		}
		return
	}
	if e.Ask != "" {
		e.Body = ""
	}
	// Fast scripts answer once; only outstanding work needs an ack.
	ackDone := make(chan struct{})
	ackTimer := time.AfterFunc(2*time.Second, func() {
		say(protocol.ReceiptAck)
		close(ackDone)
	})
	finishAck := sync.OnceFunc(func() {
		if !ackTimer.Stop() {
			<-ackDone
		}
	})
	defer finishAck()

	argv := scriptArgv(ag.Script, ag.Algo, e.Body, e.Roles)
	// The envelope is in the environment either way, so a script can route on
	// it without parsing anything — and it is STATED rather than exported,
	// because a sandboxed child starts from the manager's environment and
	// inherits nothing of ours (docs/06-dedicated-runner.md#sandboxing).
	env := []string{
		"AGENT_BUS_MESSAGE_ID=" + e.ID,
		"AGENT_BUS_FROM=" + e.From,
		"AGENT_BUS_TO=" + e.To,
		"AGENT_BUS_TOPIC=" + e.Topic,
		"AGENT_BUS_TAG=" + e.Tag,
		"AGENT_BUS_WORK=" + ag.work,
		"AGENT_BUS_ASK=" + e.Ask,
	}
	configUntil := time.Now().Add(30 * time.Second)
	if !e.Deadline.IsZero() && e.Deadline.Before(configUntil) {
		configUntil = e.Deadline
	}
	configCtx, configCancel := context.WithDeadline(context.Background(), configUntil)
	defer configCancel()
	config, code, err := callCtx(configCtx, "GET", "/config", url.Values{"name": {ag.Name}}, nil)
	if err != nil || code >= 400 {
		if err == nil {
			err = fmt.Errorf("read refused (%d)", code)
		}
		fmt.Fprintf(ag.say, "%s: configuration unavailable: %v; not run\n", ag.Name, err)
		finishAck()
		if err := deliver(stop, until(), "/send", protocol.Envelope{To: back, Topic: topic, Tag: tag, Body: "error: configuration unavailable", Re: e.ID}); err != nil {
			fmt.Fprintf(ag.say, "%s: config failure answer: %v\n", ag.Name, err)
		}
		return
	}
	if e.TooLate(time.Now()) {
		return
	}
	env, err = scriptpkg.ConfigEnv(env, config)
	if err != nil {
		fmt.Fprintf(ag.say, "%s: %v; not run\n", ag.Name, err)
		return
	}
	if ag.metadata != nil {
		for _, warning := range ag.metadata.ConfigWarnings(env) {
			fmt.Fprintf(ag.say, "%s: warning: %s\n", ag.Name, warning)
		}
	}
	secret, err := ag.secretEnv(configCtx)
	if err != nil {
		fmt.Fprintf(ag.say, "%s: its bus secret: %v; not run\n", ag.Name, err)
		finishAck()
		if err := deliver(stop, until(), "/send", protocol.Envelope{To: back, Topic: topic, Tag: tag, Body: "error: bus secret unavailable", Re: e.ID}); err != nil {
			fmt.Fprintf(ag.say, "%s: secret failure answer: %v\n", ag.Name, err)
		}
		return
	}
	// --pass-token: the agent's own token, the one this runner obtained and
	// never an inherited one or the Secret's, kept like a Secret value: off
	// any command line and masked in the log. The Secret cannot name its bus.
	private := secret
	if ag.token != "" {
		kept := []string{}
		for _, kv := range secret {
			if !strings.HasPrefix(kv, "AGENT_BUS_ADDR=") {
				kept = append(kept, kv)
			}
		}
		secret = kept
		private = append(append([]string{}, kept...), "AGENT_BUS_TOKEN="+ag.token)
	}
	line := ag.box.Wrap(ports.Job{
		Argv: argv, Work: ag.work, Read: ag.read, Env: env, Secret: private, Net: ag.Network,
	})
	cmd := exec.Command(line[0], line[1:]...)
	if ag.Algo != algoArgs {
		cmd.Stdin = strings.NewReader(string(mustJSON(scriptpkg.Input(e))) + "\n")
	}
	cmd.Dir = ag.work
	// The runner's environment, less what is the runner's alone: an AB_ROLE_*
	// would be a role nobody holds, and the token is the agent's credential,
	// which a script holds only by --pass-token, set last
	// (docs/06-dedicated-runner.md#script-agents). The secret sits between
	// the two: it wins over the shell's value of a name, and the message's own
	// stamps win over it.
	cmd.Env = append(append(childEnv(os.Environ()), secret...), env...)
	if ag.token != "" {
		// The token goes to this runner's own bus alone, whatever the
		// environment or the Secret named.
		cmd.Env = append(cmd.Env, "AGENT_BUS_TOKEN="+ag.token, "AGENT_BUS_ADDR="+ag.addr)
	}
	errs := redacting(ag.say, private)
	cmd.Stderr = errs

	out, err := cmd.Output()
	if f, ok := errs.(*redactWriter); ok {
		f.flush()
	}
	finishAck()
	if err != nil {
		fmt.Fprintf(ag.say, "%s: %s exited badly for %s: %v\n", ag.Name, ag.Script, e.ID, err)
		return
	}
	// Nothing printed is not an empty answer but a quiet success, and `done`
	// is how the caller hears of it (see above).
	answer := strings.TrimRight(string(out), "\n")
	if answer == "" {
		say(protocol.ReceiptDone)
		return
	}
	if err := deliver(stop, until(), "/send", protocol.Envelope{
		To: back, Topic: topic, Tag: tag, Body: answer, Re: e.ID,
	}); err != nil {
		fmt.Fprintf(ag.say, "%s: could not answer %s: %v\n", ag.Name, e.ID, err)
	}
}

// secretEnv is the agent's own bus secret in env-file form, asked as the agent
// at every message so `agent-bus secret` takes effect without a restart; none
// while it has none. The credential and role names are the runner's alone, so
// a secret cannot set them.
func (ag agent) secretEnv(ctx context.Context) ([]string, error) {
	out, code, err := callCtx(ctx, "GET", "/secret", url.Values{"name": {ag.Name}}, nil)
	switch {
	case err != nil:
		return nil, err
	case code == http.StatusNotFound:
		return nil, nil
	case code >= 400:
		return nil, fmt.Errorf("read refused (%d)", code)
	}
	vars, err := envfile.Parse(out)
	if err != nil {
		return nil, err
	}
	var env []string
	for _, v := range vars {
		env = append(env, v.Key+"="+v.Value)
	}
	return childEnv(env), nil
}

// redacting hides each secret value from what a script writes to the log. A
// write is held to its line end so a value split across two writes is still
// found; what is hidden is scriptpkg.MaskValues.
func redacting(out io.Writer, secret []string) io.Writer {
	values := scriptpkg.MaskValues(secret)
	if len(values) == 0 {
		return out
	}
	return &redactWriter{out: out, values: values}
}

type redactWriter struct {
	out     io.Writer
	values  []string
	pending []byte
}

func (w *redactWriter) flush() {
	if len(w.pending) > 0 {
		w.Write([]byte("\n"))
	}
}

func (w *redactWriter) Write(p []byte) (int, error) {
	w.pending = append(w.pending, p...)
	for {
		i := bytes.IndexByte(w.pending, '\n')
		if i < 0 {
			if len(w.pending) > 64<<10 { // a line that long is flushed rather than held
				i = len(w.pending) - 1
			} else {
				return len(p), nil
			}
		}
		line := string(w.pending[:i+1])
		w.pending = w.pending[i+1:]
		for _, v := range w.values {
			line = strings.ReplaceAll(line, v, "***")
		}
		if _, err := io.WriteString(w.out, line); err != nil {
			return len(p), err
		}
	}
}

func mustJSON(v any) []byte {
	b, _ := json.Marshal(v)
	return b
}

// scriptArgv, roleEnv and childEnv are the shared script plumbing, also the
// runner's (internal/script).
func scriptArgv(script, algo, body string, roles []string) []string {
	return scriptpkg.Argv(script, algo == algoArgs, body, roles)
}
func roleEnv(roles []string) []string { return scriptpkg.RoleEnv(roles) }
func childEnv(env []string) []string  { return scriptpkg.ChildEnv(env) }

// validRole is a role as the daemon writes one: lowercase letters, digits and _.
func validRole(r string) bool { return protocol.ValidRole(r) }

// With a reader attached, a stopped run cannot delegate status to a new child.
func scriptStatus(ctx context.Context) string {
	if ctx != nil && ctx.Err() != nil {
		return "stopping: script runner is shutting down"
	}
	return ""
}
