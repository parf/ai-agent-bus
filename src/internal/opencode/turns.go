package opencode

import (
	"slices"
	"strconv"

	"github.com/parf/ai-agent-bus/internal/asktext"
)

type metadata struct {
	Source string
	ID     string `json:"message_id"`
}

// A question can wait behind the person's own turn. Its text starts
// only when OpenCode delivers the inbox entry bearing the panel's ID.
type question struct {
	id, inbox          string
	started, finalStep bool
	text               asktext.Answer
	finish             func(string, error)
}

type outcome int

const (
	pending outcome = iota
	answered
	failed
)

func (q *question) matches(m metadata) bool {
	return m.Source == "agent-bus" && m.ID == q.id
}

func end(success bool) outcome {
	if success {
		return answered
	}
	return failed
}

func (q *question) observe(e event) outcome {
	d := e.Data
	switch e.Type {
	case "session.inbox.enqueued":
		if q.matches(d.Item.Payload.Metadata) {
			q.inbox = d.InboxID
		}
	case "session.inbox.delivered":
		if q.inbox != "" && d.InboxID == q.inbox {
			q.started = true
		} else if q.started {
			// A queued input can start in the same execution.
			return end(q.finalStep)
		}
	}
	if !q.started {
		return pending
	}
	switch e.Type {
	case "session.execution.failed", "session.execution.interrupted":
		return failed
	case "session.execution.succeeded":
		return answered
	case "session.step.ended":
		q.finalStep = d.Finish == "stop"
	case "session.text.started", "session.text.ended":
		if d.AssistantMessageID != "" && d.Ordinal != nil {
			q.text.Update(d.AssistantMessageID+":"+strconv.Itoa(*d.Ordinal), d.Text, e.Type == "session.text.ended")
		}
	}
	return pending
}

type message struct {
	Type, ID, Finish, Outcome string
	Metadata                  metadata
	Time                      struct{ Completed *int64 }
	Content                   []struct{ Type, Text string }
}

// History is newest first. Replay only the completed parts between our
// input and idle or the next input, in the order the person saw them.
func (q *question) recover(rows []message) outcome {
	i := slices.IndexFunc(rows, func(m message) bool { return m.Type == "user" && q.matches(m.Metadata) })
	if i < 0 {
		if q.started || rows == nil {
			return failed
		}
		return pending // still queued
	}
	q.started, q.finalStep, q.text = true, false, asktext.Answer{}
	for i--; i >= 0; i-- {
		m := rows[i]
		switch m.Type {
		case "idle":
			return end(m.Outcome == "succeeded")
		case "user":
			return end(q.finalStep)
		case "assistant":
			if m.Time.Completed == nil || m.ID == "" || m.Content == nil {
				continue
			}
			for n, part := range m.Content {
				if part.Type == "text" {
					q.text.Update(m.ID+":"+strconv.Itoa(n), part.Text, true)
				}
			}
			q.finalStep = m.Finish == "stop"
		}
	}
	return pending
}
