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
	if runtime.GOOS != "linux" {
		return errors.New(askai.DisabledMessage)
	}
	account, err := user.Current()
	if err != nil {
		return fmt.Errorf("look up the local login: %w", err)
	}
	if err := requireLocalAccount(); err != nil {
		return errors.New("run agent-bus cli on your user-account runner's Linux host, using your local account socket")
	}

	const wait = 10 * time.Second
	ctx, cancel := context.WithTimeout(context.Background(), wait)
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
	if err := openAskAI(ctx, person, name, wait); err != nil {
		return err
	}
	cmd := exec.Command("tmux", "-S", askai.TmuxSocket(os.Getuid()), "attach-session", "-t", "="+askai.TmuxSession)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	return cmd.Run()
}

func openAskAI(ctx context.Context, person, runner string, wait time.Duration) error {
	req, _ := json.Marshal(askai.Request{Action: askai.Open})
	tag := newTag()
	body, err := callTarget(ctx, protocol.Envelope{
		To: runner, Topic: askai.Verb, Tag: tag, Body: askai.Verb + " " + string(req),
		ReplyTo: &protocol.ReplyTo{Name: person, Topic: askai.Verb, Tag: tag},
	}, wait, os.Stderr)
	if err != nil {
		return err
	}
	var reply protocol.Envelope
	var result askai.Result
	if json.Unmarshal(body, &reply) != nil || reply.From != runner || json.Unmarshal([]byte(reply.Body), &result) != nil {
		return errors.New("the user-account runner did not return an Ask AI session state")
	}
	switch result.State {
	case askai.Ready, askai.Starting:
		// The terminal can attach while Claude registers its channel. The
		// runner's start operation has already selected the single session.
		return nil
	case askai.Disabled, askai.Failed:
		if result.Message != "" {
			return errors.New(result.Message)
		}
	}
	return errors.New("the user-account runner did not return an Ask AI session state")
}
