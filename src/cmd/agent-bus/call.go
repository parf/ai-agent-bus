package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/parf/ai-agent-bus/internal/protocol"
)

type callArgs struct {
	pos   []string
	flags map[string]string
	wait  time.Duration
	ask   string
}

// parseCall validates both call forms before they read stdin or contact the bus.
func parseCall(args []string) (callArgs, error) {
	pos, flags, err := splitJoined(args, true, "tagged")
	if err := only(flags, err, "topic", "tag", "tagged", "wait", "help", "mcp", "help-config", "help-secret", "help-json", "status", "body"); err != nil {
		return callArgs{}, err
	}
	wait, err := callWait(flags["wait"])
	if err != nil {
		return callArgs{}, err
	}
	parsed := callArgs{pos: pos, flags: flags, wait: wait}
	if has(flags, "tagged") {
		if err := only(flags, nil, "tagged", "wait"); err != nil {
			return callArgs{}, fmt.Errorf("--tagged cannot be combined with other call options: %w", err)
		}
		if len(pos) != 1 {
			return callArgs{}, fmt.Errorf("--tagged wants exactly one body and no explicit target; quote a multi-word body")
		}
		return parsed, nil
	}
	parsed.ask, err = askOf(pos, flags)
	if err != nil {
		return callArgs{}, err
	}
	if parsed.ask == "" && len(pos) < 2 {
		return callArgs{}, fmt.Errorf("call wants <to> and text")
	}
	return parsed, nil
}

func callWait(value string) (time.Duration, error) {
	if value == "" {
		return 30 * time.Second, nil
	}
	wait, err := time.ParseDuration(value)
	if err != nil {
		return 0, fmt.Errorf("bad --wait: %v", err)
	}
	if wait <= 0 {
		return 0, fmt.Errorf("--wait must be positive, not %s", wait)
	}
	return wait, nil
}

// Only a missing caller record is registered; refreshing it would overwrite
// metadata its owner chose. Do this once, before starting concurrent calls.
func callAddress(ctx context.Context) error {
	me, err := whoamiContext(ctx)
	if err != nil {
		return err
	}
	if known, err := registeredContext(ctx, me); err != nil {
		return err
	} else if !known {
		out, code, err := callCtx(ctx, "POST", "/register", nil, protocol.Record{Name: me, Kind: protocol.KindAgent})
		if err != nil {
			return fmt.Errorf("could not register as %s: %w", me, err)
		}
		if code >= 400 {
			return fmt.Errorf("could not register as %s: %s", me, strings.TrimSpace(string(out)))
		}
	}
	return nil
}

type callRefusal struct{ reason string }

func (e callRefusal) Error() string { return e.reason }

type callNoReaders struct{ reason string }

func (e callNoReaders) Error() string { return e.reason }

// The single-call exchange is shared by both CLI forms. The caller owns the
// deadline, including the send; no retry can repeat an accepted operation.
func callTarget(ctx context.Context, e protocol.Envelope, wait time.Duration, receipts io.Writer) ([]byte, error) {
	until, _ := ctx.Deadline()
	tooLate := fmt.Errorf("no answer within %s (the message may have been accepted; do not resend it)", wait)
	if ctx.Err() != nil {
		return nil, tooLate
	}
	e.Wait = time.Until(until).String()
	// The caller names its own inbox as the route, which is where the answer
	// goes anyway: it tells the daemon this sender reads that answer itself, so
	// the daemon keeps it from the unfiltered reader a session's face runs on
	// the same inbox (docs/04-messaging.md#request-and-reply).
	if e.ReplyTo == nil {
		if me := whoami(); me != "" {
			e.ReplyTo = &protocol.ReplyTo{Name: me, Topic: e.Topic, Tag: e.Tag}
		} else {
			fmt.Fprintln(os.Stderr, "could not tell who we are: the answer is not protected from a face reading this inbox")
		}
	}
	sent, code, err := callCtx(ctx, "POST", "/send", nil, e)
	if err != nil {
		if ctx.Err() != nil {
			return nil, tooLate
		}
		return nil, err
	}
	if code >= 400 {
		return nil, callRefusal{strings.TrimSpace(string(sent))}
	}
	var accepted protocol.SendResult
	if err := json.Unmarshal(sent, &accepted); err != nil || accepted.ID == "" {
		return nil, fmt.Errorf("could not read the send acceptance (the message may have been accepted; do not resend it)")
	}
	if back := answerRoute(accepted); back != "" {
		check, cancel := context.WithCancel(ctx)
		defer cancel()
		go warnAnswer(check, accepted.To, back)
	}
	q := url.Values{"topic": {e.Topic}, "tag": {e.Tag}}
	if accepted.Readers != nil {
		q.Set("call", accepted.ID)
	}
	for {
		left := time.Until(until)
		if left <= 0 {
			return nil, tooLate
		}
		q.Set("wait", left.String())
		reply, body, got, err := next(ctx, q)
		if err != nil {
			var quiet callNoReaders
			if errors.As(err, &quiet) {
				return nil, fmt.Errorf("%w. The bus accepted %s and the message is still queued. Do not resend it", quiet, accepted.ID)
			}
			if ctx.Err() != nil {
				return nil, tooLate
			}
			return nil, err
		}
		if !got {
			continue
		}
		if reply.Receipt != "" {
			fmt.Fprintf(receipts, "%s from %s\n", reply.Receipt, reply.From)
			if reply.Receipt == protocol.ReceiptDone {
				return nil, fmt.Errorf("the agent finished and sent no answer (not a timeout; do not resend it)")
			}
			continue
		}
		return body, nil
	}
}

func callTagged(pos []string, flags map[string]string, wait time.Duration) error {
	ctx, cancel := context.WithTimeout(context.Background(), wait)
	defer cancel()
	if err := callAddress(ctx); err != nil {
		return err
	}
	raw, code, err := callCtx(ctx, "GET", "/ls", url.Values{"kind": {protocol.KindAgent}, "tag": {flags["tagged"]}}, nil)
	if err != nil {
		return err
	}
	if code >= 400 {
		return fmt.Errorf("%s", strings.TrimSpace(string(raw)))
	}
	var targets []protocol.Record
	if err := json.Unmarshal(raw, &targets); err != nil {
		return err
	}
	if len(targets) == 0 {
		return fmt.Errorf("no visible agents tagged %q", flags["tagged"])
	}
	sort.Slice(targets, func(i, j int) bool { return targets[i].Name < targets[j].Name })
	type result struct {
		body string
		err  error
	}
	results := make([]result, len(targets))
	var calls sync.WaitGroup
	for i := range targets {
		calls.Add(1)
		go func(i int) {
			defer calls.Done()
			raw, err := callTarget(ctx, protocol.Envelope{To: targets[i].Name, Topic: "call-" + newTag(), Tag: newTag(), Body: pos[0]}, wait, io.Discard)
			results[i].err = err
			if err == nil {
				var answer protocol.Envelope
				results[i].err = json.Unmarshal(raw, &answer)
				results[i].body = answer.Body
			}
		}(i)
	}
	calls.Wait()
	for i, r := range results {
		if r.err == nil {
			fmt.Fprintf(os.Stdout, "## %s\n%s\n\n", targets[i].Name, "    "+strings.ReplaceAll(humanText(r.body), "\n", "\n    "))
		}
	}
	failed := 0
	for _, group := range []struct {
		name    string
		refused bool
	}{{"No answer", false}, {"Refused", true}} {
		heading := false
		for i, r := range results {
			if r.err == nil {
				continue
			}
			var refusal callRefusal
			if errors.As(r.err, &refusal) != group.refused {
				continue
			}
			if !heading {
				fmt.Fprintln(os.Stdout, group.name+":")
				heading = true
			}
			fmt.Fprintf(os.Stdout, "- %s: %v\n", targets[i].Name, r.err)
			failed++
		}
	}
	if failed > 0 {
		return fmt.Errorf("%d agent(s) did not answer or were refused", failed)
	}
	return nil
}
