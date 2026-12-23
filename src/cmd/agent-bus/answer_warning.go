package main

import (
	"context"
	"fmt"
	"os"

	"github.com/parf/ai-agent-bus/internal/busclient"
	"github.com/parf/ai-agent-bus/internal/protocol"
)

func answerRoute(sent protocol.SendResult) string { return busclient.AnswerRoute(sent) }

// Only a confirmed refusal for this direct agent and reply address adds a
// notice to stderr.
func warnAnswer(ctx context.Context, sent protocol.SendResult) {
	c, err := daemon(false)
	if err != nil {
		return
	}
	if text := c.AnswerWarning(ctx, sent); text != "" {
		fmt.Fprintln(os.Stderr, text)
	}
}
