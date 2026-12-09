package core

import (
	"testing"

	"github.com/parf/ai-agent-bus/internal/protocol"
)

const selfAskName = "#self@h"

func selfAskRequest() protocol.Envelope {
	return protocol.Envelope{
		From: selfAskName, To: selfAskName, Topic: "probe", Tag: "request",
		Ask: protocol.AskMCP, Wait: "1m",
		ReplyTo: &protocol.ReplyTo{Name: selfAskName, Topic: "answer", Tag: "reply"},
	}
}

func TestSelfAskHoldRefusesOrdinarySend(t *testing.T) {
	b := newBusWith(t, selfAskName)
	e := selfAskRequest()
	e.Ask, e.Body = "", "ordinary work"
	assertSelfAskHasNoHold(t, b, e)
}

func TestSelfAskHoldRefusesAnOverlappingRoute(t *testing.T) {
	for _, tc := range []struct {
		name, topic, tag string
	}{
		{"same route", "probe", "request"},
		{"same topic", "probe", "reply"},
		{"same tag", "answer", "request"},
		{"no topic", "", "reply"},
		{"no tag", "answer", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := newBusWith(t, selfAskName)
			e := selfAskRequest()
			e.ReplyTo.Topic, e.ReplyTo.Tag = tc.topic, tc.tag
			assertSelfAskHasNoHold(t, b, e)
		})
	}
}

func TestSelfAskHoldRefusesAnotherInbox(t *testing.T) {
	b := newBusWith(t, selfAskName, "#other@h")
	e := selfAskRequest()
	e.ReplyTo.Name = "#other@h"
	assertSelfAskHasNoHold(t, b, e)
}

func TestSelfAskHoldRequiresWait(t *testing.T) {
	b := newBusWith(t, selfAskName)
	e := selfAskRequest()
	e.Wait = ""
	assertSelfAskHasNoHold(t, b, e)
}

func assertSelfAskHasNoHold(t *testing.T, b *Bus, e protocol.Envelope) {
	t.Helper()
	if _, err := b.Send(e); err != nil {
		t.Fatalf("send must still be accepted: %v", err)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if in := b.inboxes[selfAskName]; len(in.holds) != 0 {
		t.Fatalf("created %d holds for an ineligible self-ask", len(in.holds))
	}
}

func TestSelfAskHoldKeepsOnlyItsOwnReply(t *testing.T) {
	b := newBusWith(t, selfAskName)
	request, err := b.Send(selfAskRequest())
	if err != nil {
		t.Fatal(err)
	}
	got, ok := taken(b, selfAskName, "", "")
	if !ok || got.ID != request.ID {
		t.Fatalf("ordinary reader could not take the ask: %+v", got)
	}

	onRoute := protocol.Envelope{From: selfAskName, To: selfAskName, Topic: "answer", Tag: "reply"}
	reply := onRoute
	reply.Re, reply.Body = request.ID, "the reply"
	accepted, err := b.Send(reply)
	if err != nil {
		t.Fatal(err)
	}
	onRoute.Body = "ordinary work on the reply route"
	work, err := b.Send(onRoute)
	if err != nil {
		t.Fatal(err)
	}
	got, ok = taken(b, selfAskName, "", "")
	if !ok || got.ID != work.ID {
		t.Fatalf("ordinary reader got %+v, want the unrelated message %s", got, work.ID)
	}
	got, ok = taken(b, selfAskName, "answer", "reply")
	if !ok || got.ID != accepted.ID {
		t.Fatalf("filtered reader got %+v, want the held reply %s", got, accepted.ID)
	}
}
