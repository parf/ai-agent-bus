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
	account, err := user.Current()
	if err != nil {
		return fmt.Errorf("look up the local login: %w", err)
	}
	// A Mac without tmux is told so before anything is asked of the runner.
	terminal, err := askAITerminalFor(runtime.GOOS, os.Getuid(), os.Getenv("PATH"), askai.MacTmux, api.DarwinUserTempDir)
	if err != nil {
		return err
	}
	if err := requireLocalAccount(); err != nil {
		return errors.New("run agent-bus cli on your user-account runner's " + terminal.host + ", using your local account socket")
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
	if person != account.Username || os.Getuid() == 0 {
		return errors.New("the bus identity must match your local runner login")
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
	if err := openAskAI(ctx, person, name, wait); err != nil {
		return err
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

// Where the person's session waits to be attached. The runner derives the
// same socket from the same directory, and on macOS finds the same tmux.
type askAITerminal struct {
	tmux, socket, host string
	session            string // the session's bus name (askai.SessionName)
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

func askAITerminalFor(goos string, uid int, path string, macTmux func(int, string) (string, error), macTemp func(int) (string, error)) (askAITerminal, error) {
	switch goos {
	case "linux":
		return askAITerminal{tmux: askai.LinuxTmuxPath, socket: askai.TmuxSocket(uid), host: "Linux host"}, nil
	case "darwin":
		tmux, err := macTmux(uid, path)
		if err != nil {
			return askAITerminal{}, err
		}
		base, err := macTemp(uid)
		if err != nil {
			return askAITerminal{}, fmt.Errorf("agent-bus cli requires your private macOS temporary directory, and it is not usable: %w", err)
		}
		return askAITerminal{tmux: tmux, socket: askai.TmuxSocketIn(base), host: "Mac"}, nil
	}
	return askAITerminal{}, errors.New(askai.DisabledMessage)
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
			return errors.New("the user-account runner did not return an Ask AI session state")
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
		return askai.Result{}, err
	}
	var reply protocol.Envelope
	var result askai.Result
	if json.Unmarshal(body, &reply) != nil || reply.From != runner || json.Unmarshal([]byte(reply.Body), &result) != nil {
		return askai.Result{}, errors.New("the user-account runner did not return an Ask AI session state")
	}
	return result, nil
}
