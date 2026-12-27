package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"os/user"
	"runtime"
	"strings"
	"time"

	"github.com/parf/ai-agent-bus/internal/api"
	"github.com/parf/ai-agent-bus/internal/askai"
	"github.com/parf/ai-agent-bus/internal/busclient"
	"github.com/parf/ai-agent-bus/internal/protocol"
)

func askAICLI(args []string) error {
	pos, flags, err := split(args)
	if err := only(flags, err); err != nil {
		return err
	}
	if len(pos) != 0 {
		return errors.New("cli takes no arguments")
	}
	account, err := askai.LookupLocalLogin(user.Current)
	if err != nil {
		return err
	}
	// A Mac release without its tmux is told so before anything is asked of the runner.
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	terminal, err := askAITerminalFor(runtime.GOOS, os.Getuid(), exe, askai.MacTmux, api.DarwinUserTempDir)
	if err != nil {
		return err
	}
	if err := askAILocalAccount(); err != nil {
		return err
	}

	// Each call waits 45 s; the start as a whole is followed past the runner's
	// own bound (sign-in, connection and first ready), so its reason arrives.
	const wait = 45 * time.Second
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Second)
	defer cancel()
	person, err := whoamiContext(ctx)
	if err != nil {
		return err
	}
	if err := askAIIdentity(person, account.Username, os.Getuid()); err != nil {
		return notYourLogin(person, account.Username, err)
	}
	out, code, err := callCtx(ctx, "GET", "/ls", url.Values{"kind": {protocol.KindAgent}}, nil)
	if err != nil {
		return err
	}
	if code >= 400 {
		return errors.New(strings.TrimSpace(string(out)))
	}
	var records []protocol.Record
	if err := json.Unmarshal(out, &records); err != nil {
		return fmt.Errorf("read the runner records: %w", err)
	}
	name, err := askai.FindRunner(person, records)
	if err != nil {
		return err
	}
	terminal.session = askai.SessionName(account.Username, askai.RealmOf(name))
	// A live session, whatever state the runner has it in, is attached as it
	// is; only none at all is started, through the runner's zero-prompt path.
	if !terminal.live(account.HomeDir) {
		if err := openAskAI(ctx, person, name, wait); err != nil {
			// A start that failed but left its session shows it: attach and see why.
			if !terminal.live(account.HomeDir) {
				return errors.New(cliWords(err.Error()))
			}
			fmt.Fprintln(os.Stderr, cliWords(err.Error()))
		}
	}
	attach, err := terminal.attach()
	if err != nil {
		return err
	}
	cmd := exec.Command(terminal.tmux, attach...)
	cmd.Env = []string{"PATH=/usr/bin:/bin", "HOME=" + account.HomeDir, "TERM=" + os.Getenv("TERM"), "LANG=" + os.Getenv("LANG")}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	return cmd.Run()
}

func askAILocalAccount() error {
	if err := requireLocalAccount(); err != nil {
		if droppedSession {
			return errors.New(cliIsTheUsers)
		}
		return errors.New(askai.RunnerHelp("Ask AI requires your local account socket.",
			"Run agent-bus cli on your runner host as its owner, without a token, session file or address override."))
	}
	return nil
}

func askAIIdentity(person, login string, uid int) error {
	if person != login || uid == 0 {
		return errors.New(askai.RunnerLoginMismatch)
	}
	return nil
}

// cliIsTheUsers is what a session's shell is told: no command for acting as
// the User, and nothing of the session's to drop for it.
const cliIsTheUsers = "agent-bus cli is for your User, in a terminal of their own."

func notYourLogin(person, login string, err error) error {
	if droppedSession {
		return fmt.Errorf("Bus identity %s from %s is not your login %s. %s", person, identitySource(), login, cliIsTheUsers)
	}
	return fmt.Errorf("Bus identity %s from %s is not your login %s; run agent-bus cli in a plain terminal, or: env -u AGENT_BUS_SESSION_FILE -u AGENT_BUS_TOKEN -u AGENT_BUS_ADDR agent-bus cli\n%w", person, identitySource(), login, err)
}

// Where the person's session waits to be attached. The runner derives the
// same socket from the same directory, and on macOS finds the same tmux.
type askAITerminal struct {
	tmux, socket string
	session      string // the session's bus name (askai.SessionName)
}

// attach is tmux's arguments for the server the fixed name records, checked
// as the runner checks it.
func (t askAITerminal) attach() ([]string, error) {
	socket, err := askai.RecordedSocket(t.socket)
	if err != nil {
		return nil, err
	}
	if socket == "" {
		return nil, errors.New("the Ask AI session has no tmux server to attach to")
	}
	return []string{"-f", "/dev/null", "-S", socket, "attach-session", "-t", askai.TmuxTarget(t.session)}, nil
}

// live reports whether the recorded server holds the person's session.
func (t askAITerminal) live(home string) bool {
	socket, err := askai.RecordedSocket(t.socket)
	if err != nil || socket == "" {
		return false
	}
	cmd := exec.Command(t.tmux, "-f", "/dev/null", "-S", socket, "has-session", "-t", askai.TmuxTarget(t.session))
	cmd.Env = []string{"PATH=/usr/bin:/bin", "HOME=" + home}
	return cmd.Run() == nil
}

// cliWords puts the runner's panel wording in terms of this command: the
// panel's Start again is, here, running agent-bus cli again.
func cliWords(message string) string {
	return strings.NewReplacer(
		"then select Start or Start again in the Ask AI panel", "then run agent-bus cli again",
		"select Start or Start again in the Ask AI panel", "run agent-bus cli again",
		"Select Start or Start again in the Ask AI panel", "Run agent-bus cli again",
		"then select Start again", "then run agent-bus cli again",
		"Select Start again", "Run agent-bus cli again",
		"select Start again", "run agent-bus cli again",
		"Start again ends it", "agent-bus cli attaches to it",
	).Replace(message)
}

// askAITerminalFor is the tmux and socket cli attaches through: on macOS the
// tmux beside exe in its release, never one from PATH (J216).
func askAITerminalFor(goos string, uid int, exe string, macTmux func(int, string) (string, error), macTemp func(int) (string, error)) (askAITerminal, error) {
	switch goos {
	case "linux":
		return askAITerminal{tmux: askai.LinuxTmuxPath, socket: askai.TmuxSocket(uid)}, nil
	case "darwin":
		tmux, err := macTmux(uid, exe)
		if err != nil {
			return askAITerminal{}, err
		}
		base, err := macTemp(uid)
		if err != nil {
			return askAITerminal{}, fmt.Errorf("agent-bus cli requires your private macOS temporary directory, and it is not usable: %w", err)
		}
		return askAITerminal{tmux: tmux, socket: askai.TmuxSocketIn(base)}, nil
	}
	return askAITerminal{}, errors.New(askai.RunnerHelp("Ask AI is unavailable on this platform.", askai.UseOwnRunnerAction))
}

func openAskAI(ctx context.Context, person, runner string, wait time.Duration) error {
	action := askai.Open
	for {
		reply, err := askAICall(ctx, person, runner, action, wait)
		if err != nil {
			return err
		}
		switch reply.State {
		case askai.Ready:
			return nil
		case askai.Starting:
			// A session waiting at Claude's sign-in is where the person signs in.
			if reply.Login == askai.SignInRequired {
				fmt.Fprintln(os.Stderr, reply.Message)
				return nil
			}
			action = askai.Status
		case askai.Disabled, askai.Failed:
			if reply.Message != "" {
				return errors.New(reply.Message)
			}
			fallthrough
		default:
			return errors.New(askai.BadRunnerStatus)
		}
		timer := time.NewTimer(250 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return errors.New("the Ask AI session did not become ready before the attach deadline")
		case <-timer.C:
		}
	}
}

func askAICall(ctx context.Context, person, runner, action string, wait time.Duration) (askai.Result, error) {
	req, _ := json.Marshal(askai.Request{Action: action})
	tag := newTag()
	body, err := callTarget(ctx, protocol.Envelope{
		To: runner, Topic: askai.Verb, Tag: tag, Body: askai.Verb + " " + string(req),
		ReplyTo: &protocol.ReplyTo{Name: person, Topic: askai.Verb, Tag: tag},
	}, wait, os.Stderr)
	if err != nil {
		var refused callRefusal
		if errors.As(err, &refused) {
			return askai.Result{}, errors.New(askai.RunnerHelp(err.Error(), askai.RunnerContactAction))
		}
		if ctx.Err() != nil {
			return askai.Result{}, errors.New(askai.RunnerHelp("Your user-account runner did not answer. "+err.Error(),
				"Check that your user-account runner is running on its host, then check Ask AI in the panel."))
		}
		return askai.Result{}, errors.New(askai.RunnerHelp("Your user-account runner could not be reached. "+err.Error(), askai.RunnerContactAction))
	}
	var reply protocol.Envelope
	var result askai.Result
	if json.Unmarshal(body, &reply) != nil || reply.From != runner || json.Unmarshal([]byte(reply.Body), &result) != nil {
		return askai.Result{}, errors.New(askai.BadRunnerStatus)
	}
	return result, nil
}

// sessionIdentityKeys carry a launcher session's identity, never the login's.
var sessionIdentityKeys = []string{"AGENT_BUS_SESSION_FILE", "AGENT_BUS_TOKEN", busclient.TokenBusKey, "AGENT_BUS_NAME"}

// droppedSession says that this process was started in a session's shell,
// after dropSessionIdentity has removed every other trace of it.
var droppedSession bool

// dropSessionIdentity makes agent-bus cli the login's own: run inside an AI
// session, it reaches the bus as the login, on its account socket.
func dropSessionIdentity() {
	droppedSession = os.Getenv("AGENT_BUS_SESSION_FILE") != ""
	for _, key := range sessionIdentityKeys {
		os.Unsetenv(key)
	}
}

// identitySource says where the address the CLI used came from.
func identitySource() string {
	switch {
	case cliAddress != "":
		return "--addr " + cliAddress
	case os.Getenv("AGENT_BUS_ADDR") != "":
		return "AGENT_BUS_ADDR=" + os.Getenv("AGENT_BUS_ADDR")
	}
	if addr, err := api.DiscoverClientSocket(false); err == nil {
		return "the socket " + addr
	}
	return "the local socket"
}

// sessionFor applies a launcher session's identity to a verb, except to
// agent-bus cli: the person's own command, never an AI session's identity.
func sessionFor(verb string) error {
	if verb == "cli" {
		dropSessionIdentity()
	}
	return loadSessionFile()
}
