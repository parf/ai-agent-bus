package main

import (
	"context"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/parf/ai-agent-bus/internal/askai"
	"github.com/parf/ai-agent-bus/internal/protocol"
)

func (r *runner) askAIResult(ctx context.Context, e protocol.Envelope) askai.Result {
	if e.From != r.person || !slices.Contains(e.Roles, "owner") ||
		(e.OriginalTo != "" && e.OriginalTo != r.name) ||
		(e.ReplyTo != nil && e.ReplyTo.Name != e.From) {
		return askai.Failure(askai.WrongRunnerOwner)
	}
	if why := askAILoginRefusal(runtime.GOOS, r.person, nameRealm(r.name), r.name); why != "" {
		return askai.Failure(why)
	}
	if !askAISupported(runtime.GOOS) || askai.RunnerName(r.person, nameRealm(r.name)) != r.name {
		return askai.Off()
	}
	req, err := askai.Decode(e.Body)
	if err != nil {
		return askai.Failure(err.Error())
	}
	result := r.askAI.Dispatch(ctx, req)
	if r.askAI != nil {
		switch req.Action {
		case askai.Open, askai.Status, askai.Renew, askai.Reset:
			enabled := askai.EnabledRuntimes()
			result.EnabledRuntimes = &enabled
		}
	}
	return result
}

func (r *runner) answerAskAI(e protocol.Envelope) {
	ctx := r.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	deadline := time.Now().Add(95 * time.Second)
	if !e.Deadline.IsZero() && e.Deadline.Before(deadline) {
		deadline = e.Deadline
	}
	ctx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	result := r.askAIResult(ctx, e)
	if e.ReplyTo != nil && e.ReplyTo.Name != e.From {
		e.ReplyTo = nil
	}
	r.answer(e, string(mustJSON(result)))
}

// A person's own runner whose login the name rule leaves out says so, where
// any other runner only reports Ask AI as off.
func askAILoginRefusal(goos, person, realm, name string) string {
	if !askAISupported(goos) || askai.LoginName(goos, person) || strings.TrimSuffix(name, "@"+realm) != "#runner/"+person+"-user" || realm != nameRealm(name) {
		return ""
	}
	return askai.IneligibleLogin(goos, person)
}

// nameRealm is the realm a name is written in, "" for a bare one: a user
// runner's Ask AI name is its own name, as registered.
func nameRealm(name string) string {
	n, err := protocol.ParseName(name)
	if err != nil {
		return ""
	}
	return n.Realm
}
