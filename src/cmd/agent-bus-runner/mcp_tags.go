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

type mcpProbe struct {
	cancel context.CancelFunc
	done   chan struct{}
}

// refreshMCP schedules a probe with the retained agent credential. It holds
// r.mu when called. Reading the answer and publishing the tag run off the lock.
func (r *runner) refreshMCP(parent context.Context, s *served, wait time.Duration) {
	previous := r.mcpProbes[s.name]
	native := s.in.Agent.Help == "native" && agentmeta.Manifest(s.in.Agent).AnswersAsk(protocol.AskMCP)
	if previous != nil {
		previous.cancel()
	}
	ctx, cancel := context.WithCancel(parent)
	probe := &mcpProbe{cancel: cancel, done: make(chan struct{})}
	if r.mcpProbes == nil {
		r.mcpProbes = make(map[string]*mcpProbe)
	}
	r.mcpProbes[s.name] = probe
	kept := s.in.Agent.Serves == "itself"
	go func() {
		defer cancel()
		// Only native packages declaring the MCP ask can offer tools.
		hasTools, answered := false, !native
		if native {
			check, finish := context.WithTimeout(ctx, wait)
			if kept {
				r.waitForReaders(check, map[string]bool{s.name: true})
			}
			hasTools, answered = probeMCP(check, s.bus, s.name)
			finish()
		}
		// A newer probe can read its answer immediately, but it must wait
		// for an earlier write to finish before it looks up or edits tags.
		if previous != nil {
			<-previous.done
		}
		defer func() {
			r.mu.Lock()
			defer r.mu.Unlock()
			if r.mcpProbes[s.name] == probe {
				delete(r.mcpProbes, s.name)
			}
			close(probe.done)
		}()
		if !answered || !r.currentMCPProbe(ctx, s, probe) {
			return
		}
		update, finish := context.WithTimeout(ctx, 2*time.Second)
		defer finish()
		change, err := mcpTagChange(update, s.bus, s.name, hasTools)
		if change != nil && r.currentMCPProbe(update, s, probe) {
			// Once a write is admitted, let it finish before the next
			// probe publishes. Only its deadline can cut it short.
			deadline, _ := update.Deadline()
			write, finish := context.WithDeadline(context.WithoutCancel(update), deadline)
			err = s.bus.postContext(write, "/manage", change, nil)
			finish()
		}
		if err != nil && ctx.Err() == nil {
			fmt.Fprintf(r.say, "%s: could not refresh the mcp tag on %s: %v\n", r.name, s.name, err)
		}
	}()
}

func (r *runner) currentMCPProbe(ctx context.Context, s *served, probe *mcpProbe) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return ctx.Err() == nil && !r.closing.Load() && r.served[s.name] == s && r.mcpProbes[s.name] == probe
}

// probeMCP distinguishes an agent's answer from a failed or unanswered
// request. Only an answer can change the published tag.
func probeMCP(ctx context.Context, as *client, name string) (hasTools, answered bool) {
	deadline, ok := ctx.Deadline()
	if !ok || ctx.Err() != nil {
		return false, false
	}
	wait := time.Until(deadline)
	tag := rand.Text()
	back := &protocol.ReplyTo{Name: name, Topic: "mcp-probe-reply", Tag: tag + "-reply"}
	var sent protocol.SendResult
	if err := as.postContext(ctx, "/send", protocol.Envelope{
		To: name, Ask: protocol.AskMCP, Topic: "mcp-probe", Tag: tag,
		Wait: wait.String(), TTL: wait.String(), ReplyTo: back,
	}, &sent); err != nil || sent.ID == "" {
		return false, false
	}
	for ctx.Err() == nil {
		left := time.Until(deadline)
		e, got, err := as.consume(ctx, left, url.Values{
			"topic": {back.Topic}, "tag": {back.Tag}, "wait": {left.String()},
		})
		if err != nil || !got {
			return false, false
		}
		if e.From != name || e.To != name || e.Re != sent.ID || e.Receipt == protocol.ReceiptAck {
			continue
		}
		return e.Receipt == "" && agentmeta.HasMCPTools(e.Body), true
	}
	return false, false
}

func mcpTagChange(ctx context.Context, as *client, name string, hasTools bool) (*core.Management, error) {
	raw, code, err := as.do(ctx, "GET", "/lookup", url.Values{"name": {name}}, nil)
	if err != nil {
		return nil, err
	}
	if code != http.StatusOK {
		return nil, fmt.Errorf("lookup returned HTTP %d", code)
	}
	var rec protocol.Record
	if err := json.Unmarshal(raw, &rec); err != nil {
		return nil, err
	}
	if hasTools == slices.Contains(rec.Tags, mcpTag) {
		return nil, nil
	}
	tag := &core.ListDelta{Tags: []string{mcpTag}}
	change := core.Management{Name: name}
	if hasTools {
		change.AddToSet = tag
	} else {
		change.Remove = tag
	}
	return &change, nil
}
