package main

import (
	"context"
	"runtime"
	"slices"
	"time"

	"github.com/parf/ai-agent-bus/internal/askai"
	"github.com/parf/ai-agent-bus/internal/protocol"
)

func (r *runner) askAIResult(ctx context.Context, e protocol.Envelope) askai.Result {
	if e.From != r.person || !slices.Contains(e.Roles, "owner") ||
		(e.OriginalTo != "" && e.OriginalTo != r.name) ||
		(e.ReplyTo != nil && e.ReplyTo.Name != e.From) {
		return askai.Failure("Ask AI is available only to this user-account runner's owner.")
	}
	if !askAISupported(runtime.GOOS) || askai.RunnerName(r.person, r.realm) != r.name {
		return askai.Off()
	}
	req, err := askai.Decode(e.Body)
	if err != nil {
		return askai.Failure(err.Error())
	}
	return r.askAI.Dispatch(ctx, req)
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
