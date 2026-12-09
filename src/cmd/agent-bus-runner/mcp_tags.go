package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"time"

	"github.com/parf/ai-agent-bus/internal/agentmeta"
	"github.com/parf/ai-agent-bus/internal/core"
	"github.com/parf/ai-agent-bus/internal/protocol"
)

const mcpProbeWait = 10 * time.Second

type mcpProbe struct{ cancel context.CancelFunc }

// refreshMCP schedules a probe with the retained agent credential. A probe
// never holds the configuration lock while waiting for an agent to answer.
// It holds r.mu when called.
func (r *runner) refreshMCP(parent context.Context, s *served) {
	if s.mcpProbe != nil {
		s.mcpProbe.cancel()
	}
	ctx, cancel := context.WithCancel(parent)
	probe := &mcpProbe{cancel: cancel}
	s.mcpProbe = probe
	native := s.in.Agent.Help == "native" && s.in.Agent.Asks != "none"
	kept := s.in.Agent.Serves == "itself"
	go func() {
		defer cancel()
		hasTools := false
		if native {
			check, done := context.WithTimeout(ctx, mcpProbeWait)
			defer done()
			if kept {
				r.waitForReaders(check, map[string]bool{s.name: true})
			}
			hasTools = probeMCP(check, s.bus, s.name)
		}
		r.mu.Lock()
		defer r.mu.Unlock()
		if ctx.Err() != nil || r.closing.Load() || r.served[s.name] != s || s.mcpProbe != probe {
			return
		}
		s.mcpProbe = nil
		// Publish under the same lock as a replacement. Bound both lookups
		// and writes so expiry of the probe does not delay a reload.
		update, finish := context.WithTimeout(ctx, 2*time.Second)
		defer finish()
		if err := updateMCPTag(update, s.bus, s.name, hasTools); err != nil {
			fmt.Fprintf(r.say, "%s: could not refresh the mcp tag on %s: %v\n", r.name, s.name, err)
		}
	}()
}

func probeMCP(ctx context.Context, as *client, name string) bool {
	deadline, ok := ctx.Deadline()
	if !ok || ctx.Err() != nil {
		return false
	}
	wait := time.Until(deadline)
	tag := rand.Text()
	back := &protocol.ReplyTo{Name: name, Topic: "mcp-probe-reply", Tag: tag + "-reply"}
	var sent protocol.SendResult
	if err := as.postContext(ctx, "/send", protocol.Envelope{
		To: name, Ask: protocol.AskMCP, Topic: "mcp-probe", Tag: tag,
		Wait: wait.String(), TTL: wait.String(), ReplyTo: back,
	}, &sent); err != nil || sent.ID == "" {
		return false
	}
	for ctx.Err() == nil {
		left := time.Until(deadline)
		e, got, err := as.consume(ctx, left, url.Values{
			"topic": {back.Topic}, "tag": {back.Tag}, "wait": {left.String()},
		})
		if err != nil || !got {
			return false
		}
		if e.From != name || e.To != name || e.Re != sent.ID || e.Receipt == protocol.ReceiptAck {
			continue
		}
		return e.Receipt == "" && agentmeta.HasMCPTools(e.Body)
	}
	return false
}

func updateMCPTag(ctx context.Context, as *client, name string, hasTools bool) error {
	raw, code, err := as.do(ctx, "GET", "/lookup", url.Values{"name": {name}}, nil)
	if err != nil {
		return err
	}
	if code != http.StatusOK {
		return fmt.Errorf("lookup returned HTTP %d", code)
	}
	var rec protocol.Record
	if err := json.Unmarshal(raw, &rec); err != nil {
		return err
	}
	if hasTools == slices.Contains(rec.Tags, mcpTag) {
		return nil
	}
	tag := &core.ListDelta{Tags: []string{mcpTag}}
	change := core.Management{Name: name}
	if hasTools {
		change.AddToSet = tag
	} else {
		change.Remove = tag
	}
	return as.postContext(ctx, "/manage", change, nil)
}
