package session

import (
	"context"
	"fmt"
	"maps"
	"strings"
	"time"
	"unicode"

	"github.com/parf/ai-agent-bus/internal/lightclient/mcp"
	"github.com/parf/ai-agent-bus/internal/lightclient/tools/stores"
	"github.com/parf/ai-agent-bus/internal/protocol"
)

// list answers the everyday question unless told otherwise: which agents can
// take a message now (docs/05-discovery.md#cli-listing).
func (t *tools) list(ctx context.Context, a mcp.Args) (mcp.Result, error) {
	kind, err := a.Maybe("kind")
	if err != nil {
		return mcp.Result{}, err
	}
	live := kind == "" && !a.True("all")
	if live {
		kind = protocol.KindAgent
	}
	records, err := t.d.Bus().Records(ctx, kind, "")
	if err != nil {
		return mcp.Result{}, err
	}
	var lines []string
	var links []any
	for _, r := range records {
		away := r.Status == "down" || r.Status == "retired"
		if live && (away || r.Readers == nil || *r.Readers <= 0) {
			continue
		}
		lines = append(lines, line(r, away, time.Now()))
		if r.Resource != nil && !r.Resource.Template { // a card the runtime can read itself
			card := map[string]any{"type": "resource_link"}
			maps.Copy(card, stores.Descriptor(r))
			links = append(links, card)
		}
	}
	switch {
	case len(lines) == 0 && live:
		lines = []string{`no agent is being read right now; pass kind: "agent" for every agent, or all: true for everything`}
	case len(lines) == 0:
		lines = []string{"nothing is registered"}
	}
	r := mcp.Say(strings.Join(lines, "\n"))
	r.Content = append(r.Content, links...)
	return r, nil
}

// line is what a caller needs to decide whether to call a record. Something
// external has no queue here, so nothing is said of readers. For the rest a
// count that is missing is unknown, not zero.
func line(r protocol.Record, away bool, now time.Time) string {
	var notes []string
	note := func(format string, args ...any) { notes = append(notes, fmt.Sprintf(format, args...)) }
	external := r.Kind == protocol.KindService || r.Kind == protocol.KindResource
	if c := r.Resource; c != nil {
		text := c.URI
		if c.Template {
			text = "template " + text
		}
		if c.MimeType != "" {
			text += " (" + c.MimeType + ")"
		}
		text += " — read with resources/read"
		if c.Source != "" {
			text += ", answered by " + c.Source
		}
		note("%s", text)
	}
	if r.Script != "" {
		note("runs %s", r.Script)
	}
	if r.Kind == protocol.KindService {
		at := ""
		if r.Addr != "" {
			at = " at " + r.Addr
		}
		note("speaks %s%s — call it yourself, not through the bus", r.Proto, at)
	}
	if !external {
		if r.Readers == nil {
			note("readers: unavailable")
		} else {
			note("readers: %d outstanding", *r.Readers)
		}
		if r.Queued != 0 {
			note("%d queued", r.Queued)
		}
	}
	if r.LastUsed != nil {
		note("last used %s", ago(*r.LastUsed, now))
	}
	if r.ConfigSHA != "" {
		note("configured (%.12s)", r.ConfigSHA)
	}
	state := ""
	if away {
		state = " (" + r.Status + ")"
	}
	head := fmt.Sprintf("%s%s  [%s]  %s", r.Name, state, r.Kind, r.Descr)
	return strings.TrimRightFunc(head, unicode.IsSpace) + "\n    " + strings.Join(notes, " · ")
}

// ago is coarse on purpose: it tells a session in use from one left behind.
func ago(at, now time.Time) string {
	round := func(n, by int64) int64 { return (2*n + by) / (2 * by) }
	s := round(max(0, now.UnixMilli()-at.UnixMilli()), 1000)
	m := round(s, 60)
	h := round(m, 60)
	switch {
	case s < 60:
		return "just now"
	case m < 60:
		return fmt.Sprintf("%dm ago", m)
	case h < 48:
		return fmt.Sprintf("%dh ago", h)
	}
	return fmt.Sprintf("%dd ago", round(h, 24))
}
