package main

import (
	"context"
	"encoding/json"
	"net/url"
	"time"

	"github.com/parf/ai-agent-bus/internal/protocol"
)

// A control reload acknowledges replacement readers, not merely scheduled
// retirement. Serialize reload answers, but release the configuration lock
// before waiting so status and start/stop controls remain available.
func (r *runner) reloadStatus(parent context.Context, wait time.Duration) statusAnswer {
	return r.reloadStatusThen(parent, wait, nil)
}

// reloadStatusThen is reloadStatus that calls applied, when not nil, once the
// reload is applied and reloadMu released, before the wait for readers.
func (r *runner) reloadStatusThen(parent context.Context, wait time.Duration, applied func()) statusAnswer {
	r.reloadWaitMu.Lock()
	defer r.reloadWaitMu.Unlock()
	r.reloadMu.Lock()
	ctx, cancel := context.WithTimeout(parent, wait)
	defer cancel()
	r.mu.Lock()
	before := make(map[string]*keeper)
	for name, s := range r.served {
		before[name] = s.kept
	}
	r.mu.Unlock()
	r.bareTokenFiles(ctx)
	r.stopped = nil
	r.apply()
	r.mu.Lock()
	pending := make(map[string]bool)
	for name, s := range r.served {
		if s.in.Agent.Serves == "itself" && (before[name] != s.kept || r.retiring[s.in.Key] != nil) {
			pending[name] = true
		}
	}
	r.mu.Unlock()
	r.reloadMu.Unlock()
	if applied != nil {
		applied()
	}
	r.waitForReaders(ctx, pending)
	st := r.status()
	for i := range st.Agents {
		a := &st.Agents[i]
		if pending[a.Name] && (a.State == "running" || a.State == "idle" || a.State == "starting") {
			a.State, a.Reason = "starting", "replacement reader has not attached yet"
		}
	}
	return st
}

// waitForReaders clears each pending name once its replacement has attached
// or the runner no longer serves it. Probe immediately, then back off.
func (r *runner) waitForReaders(ctx context.Context, pending map[string]bool) {
	delay := 20 * time.Millisecond
	for len(pending) > 0 && ctx.Err() == nil {
		for name := range pending {
			r.mu.Lock()
			s := r.served[name]
			if s == nil || s.in.Agent.Serves != "itself" {
				delete(pending, name)
				r.mu.Unlock()
				continue
			}
			var as *client
			// Neither the retiring process nor the runner’s fallback
			// asks-only reader proves that the kept agent has attached.
			if s != nil && r.retiring[s.in.Key] == nil && s.kept != nil && r.askers[name] == nil {
				if count, _ := s.kept.snapshot(); count > 0 {
					as = s.bus
				}
			}
			r.mu.Unlock()
			if as != nil {
				raw, code, err := as.do(ctx, "GET", "/lookup", url.Values{"name": {name}}, nil)
				var record protocol.Record
				if err == nil && code == 200 && json.Unmarshal(raw, &record) == nil && (record.Readers != nil && *record.Readers > 0) {
					delete(pending, name)
				}
			}
		}
		if len(pending) == 0 {
			return
		}
		select {
		case <-time.After(delay):
			delay = min(delay*2, 250*time.Millisecond)
		case <-ctx.Done():
			return
		}
	}
}
