package opencode

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/parf/ai-agent-bus/internal/launcher"
)

const (
	eventMost  = 1 << 20 // of one line; a longer one ends the connection
	eventAgain = time.Second
)

// Watch gives heard the kind of each event and the session it is about, until ctx
// ends. OpenCode keeps no event for a connection that broke: lost says that some may
// be missing, and Watch connects again.
func (c *Client) Watch(ctx context.Context, heard func(kind, session string), lost func()) {
	for ctx.Err() == nil {
		c.events(ctx, heard) // whatever the error, the next try tells
		lost()
		select {
		case <-ctx.Done():
		case <-time.After(eventAgain):
		}
	}
}

func (c *Client) events(ctx context.Context, heard func(kind, session string)) error {
	if err := c.check(); err != nil {
		return err
	}
	r, err := http.NewRequestWithContext(ctx, http.MethodGet, c.url+"/api/event", nil)
	if err != nil {
		return err
	}
	r.SetBasicAuth("opencode", c.password)
	resp, err := c.http.Do(r)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("OpenCode answered %d", resp.StatusCode)
	}
	lines := bufio.NewScanner(resp.Body)
	lines.Buffer(nil, eventMost)
	for lines.Scan() {
		data, ok := strings.CutPrefix(lines.Text(), "data: ")
		if !ok {
			continue
		}
		var e struct {
			Type string `json:"type"`
			Data struct {
				Session string `json:"sessionID"`
				Form    struct {
					Session string `json:"sessionID"`
				} `json:"form"`
			} `json:"data"`
		}
		if json.Unmarshal([]byte(data), &e) != nil {
			continue
		}
		if e.Data.Session == "" {
			e.Data.Session = e.Data.Form.Session
		}
		heard(e.Type, e.Data.Session)
	}
	return lines.Err()
}

// marker is the one after an event of the session, or false when that changes
// nothing. No event tells how an answer ends, so there is no MarkStop.
func marker(kind string) (mark string, changes bool) {
	switch kind {
	case "permission.asked", "form.created":
		return launcher.MarkAsk, true
	case "permission.replied", "form.replied", "form.cancelled", "session.execution.started":
		return launcher.MarkNone, true
	}
	return "", false
}
