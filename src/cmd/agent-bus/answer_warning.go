package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/parf/ai-agent-bus/internal/protocol"
)

// Use the daemon's accepted names, including an explicit return address.
func answerRoute(sent protocol.SendResult) string {
	if sent.ID == "" || sent.Re != "" || sent.Receipt != "" {
		return ""
	}
	back := sent.From
	if sent.ReplyTo != nil {
		back = sent.ReplyTo.Name
	}
	for _, name := range []string{sent.From, sent.To, back} {
		if !protocol.IsAgentName(name) || name == "#bus" || strings.Contains(name, ":") {
			return ""
		}
	}
	return back
}

// The two reads share one short budget. Only a confirmed refusal for this
// direct agent and reply address adds a notice to stderr.
func warnAnswer(parent context.Context, who, back string) {
	ctx, cancel := context.WithTimeout(parent, 200*time.Millisecond)
	defer cancel()
	data, code, err := callCtx(ctx, "GET", "/lookup", url.Values{"name": {who}}, nil)
	var agent protocol.Record
	if err != nil || code != http.StatusOK || json.Unmarshal(data, &agent) != nil ||
		agent.Name != who || agent.Kind != protocol.KindAgent || len(agent.Subs) != 0 || agent.RouteAllowed != nil {
		return
	}
	data, code, err = callCtx(ctx, "GET", "/may-send", url.Values{"name": {back}, "who": {who}}, nil)
	var answer struct {
		Who     string `json:"who"`
		MaySend *bool  `json:"may_send"`
	}
	if err == nil && code == http.StatusOK && json.Unmarshal(data, &answer) == nil && ctx.Err() == nil &&
		answer.Who == who && answer.MaySend != nil && !*answer.MaySend {
		fmt.Fprintf(os.Stderr, "warning: %s may not answer %s. Check the reply address's Allow. Do not resend.\n", who, back)
	}
}
