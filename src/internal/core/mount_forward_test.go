package core

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/parf/ai-agent-bus/internal/ports"
	"github.com/parf/ai-agent-bus/internal/protocol"
)

// S5: a message to a mounted name goes to the remote through its mount, and
// only an answer to it comes back, to its caller alone
// (Plans/R1.0-Release/federation.md#one-way-first, A5 and A7).

// forwardBus is listedBus with the remote listing shown and ann granted
// #g:mail@a.
func forwardBus(t *testing.T) (*Bus, *fakeUpstream, ports.Mount, *reports) {
	t.Helper()
	b, up, m, j := listedBus(t)
	grantedListing(t, b, m)
	return b, up, m, j
}

// callerTag is ann's own tag, which the remote never hears.
const callerTag = "caller-tag-sentinel"

// call is ann's call to #g:mail@a as `agent-bus call` sends one: a wait, and
// ann's own inbox as the reply route on its topic and tag.
func call(wait string) protocol.Envelope {
	return protocol.Envelope{
		From: "ann", To: "#g:mail@a", Body: "ping", Topic: "t", Tag: callerTag, Wait: wait,
		ReplyTo: &protocol.ReplyTo{Name: "ann", Topic: "t", Tag: callerTag},
	}
}

// taken is what name's inbox hands a reader within a moment, if anything.
func taken(b *Bus, name, topic, tag string) (protocol.Envelope, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	e, err := b.Consume(ctx, name, topic, tag, topic != "" || tag != "", false)
	return e, err == nil
}

// queued is how many messages name's inbox holds here.
func queued(b *Bus, name string) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	if in := b.inboxes[name]; in != nil {
		return len(in.queue)
	}
	return 0
}

// handedNothing fails when ann's inbox holds anything: an answer to her
// call is held for her filtered reader alone, so an unfiltered read would
// not see it.
func handedNothing(t *testing.T, b *Bus) {
	t.Helper()
	if got, ok := taken(b, "ann", "t", callerTag); ok {
		t.Errorf("ann was handed %+v", got)
	}
	if n := queued(b, "ann"); n != 0 {
		t.Errorf("ann's inbox holds %d messages", n)
	}
}

// The remote hears the remote name, the body and the topic, and nothing
// of the local caller: no name, message id or tag. Nothing is queued here.
func TestASendToAMountedNameGoesToItsRemoteAlone(t *testing.T) {
	b, up, _, _ := forwardBus(t)
	e, err := b.SendResult(call("30s"))
	if err != nil {
		t.Fatal(err)
	}
	got := up.forwarded()
	if len(got) != 1 || got[0].To != "#mail@a" || got[0].Body != "ping" || got[0].Topic != "t" {
		t.Fatalf("forwarded %+v, want one message to #mail@a", got)
	}
	raw, _ := json.Marshal(got[0])
	for _, local := range []string{"ann", e.ID, callerTag, "#g:"} {
		if strings.Contains(string(raw), local) {
			t.Errorf("the remote hears %q: %s", local, raw)
		}
	}
	if n := queued(b, "#g:mail@a"); n != 0 {
		t.Errorf("#g:mail@a queued %d messages here", n)
	}
	if e.Readers != nil || e.ID == "" || e.To != "#g:mail@a" || e.From != "ann" {
		t.Errorf("the caller was answered %+v", e)
	}
}

// The remote's deadline is the caller's less the margin, so its last answer
// still reaches the caller in time; a message that waits for nothing carries
// no wait.
func TestTheRemoteHasTheWaitLessTheMargin(t *testing.T) {
	b, up, _, _ := forwardBus(t)
	if _, err := b.Send(call("30s")); err != nil {
		t.Fatal(err)
	}
	if w := up.forwarded()[0].Wait; w > 29*time.Second || w < 29*time.Second-500*time.Millisecond {
		t.Errorf("the remote has %s of a 30s wait, want 30s less the %s margin", w, forwardMargin)
	}
	oneWay := call("")
	oneWay.ReplyTo = nil
	if _, err := b.Send(oneWay); err != nil {
		t.Fatal(err)
	}
	if w := up.forwarded()[1].Wait; w != 0 {
		t.Errorf("a message that waits for nothing gives the remote %s", w)
	}
}

// With no more than the margin left, the call fails at once, as upstream,
// and nothing is sent.
func TestTooLittleTimeLeftSendsNothing(t *testing.T) {
	b, up, _, _ := forwardBus(t)
	for _, wait := range []string{"900ms", "1s"} {
		_, err := b.Send(call(wait))
		if !errors.Is(err, ErrUpstream) || !errors.Is(err, ports.ErrNotSent) || !strings.Contains(err.Error(), "mount g: too little time left") {
			t.Errorf("a %s wait: %v", wait, err)
		}
	}
	if n := len(up.forwarded()); n != 0 {
		t.Errorf("%d messages went with too little time left", n)
	}
}

// A mount that is not held fails at once, and so does one whose upstream
// refuses; the text names the mount, in this daemon's words.
func TestAMountThatCannotCarryFailsAsUpstream(t *testing.T) {
	b, up, _, _ := forwardBus(t)
	up.forward = func(context.Context, ports.Mount, ports.Outbound, func(string) error) error {
		return errors.New("offline")
	}
	if _, err := b.Send(call("30s")); !errors.Is(err, ErrUpstream) || !strings.Contains(err.Error(), "mount g: offline") {
		t.Errorf("a refused forward: %v", err)
	}
	b.mu.Lock()
	delete(b.held, "g")
	b.mu.Unlock()
	before := len(up.forwarded())
	if _, err := b.Send(call("30s")); !errors.Is(err, ErrUpstream) || !errors.Is(err, ports.ErrNotSent) || !strings.Contains(err.Error(), "mount g: it is not connected; nothing was sent") {
		t.Errorf("a mount not held: %v", err)
	}
	if n := len(up.forwarded()); n != before {
		t.Error("a mount not held was asked to forward")
	}
}

// A5: a caller with no grant on the mounted record forwards nothing.
func TestAnUngrantedCallerForwardsNothing(t *testing.T) {
	b, up, _, _ := forwardBus(t)
	e := call("30s")
	e.From, e.ReplyTo = "mia", nil
	if _, err := b.Send(e); !errors.Is(err, ErrNotAllow) {
		t.Errorf("mia, with no grant: %v", err)
	}
	if n := len(up.forwarded()); n != 0 {
		t.Errorf("%d messages forwarded for a caller with no grant", n)
	}
}

// An answer goes to its caller alone, on the caller's own route, from the
// mounted name, as the answer to the caller's own message.
func TestAnAnswerGoesToItsCallerAlone(t *testing.T) {
	b, up, m, _ := forwardBus(t)
	e, err := b.Send(call("30s"))
	if err != nil {
		t.Fatal(err)
	}
	b.MountAnswered(m, up.said("1", "pong"))
	a, ok := taken(b, "ann", "t", callerTag)
	if !ok || a.From != "#g:mail@a" || a.To != "ann" || a.Re != e.ID || a.Body != "pong" {
		t.Fatalf("ann got %+v (%v), want pong from #g:mail@a answering %s", a, ok, e.ID)
	}
	if n := queued(b, "#helper") + queued(b, "mia") + queued(b, "#g:mail@a"); n != 0 {
		t.Errorf("the answer reached %d other inboxes", n)
	}
	// A reply route naming the caller itself keeps its own topic and tag.
	own := call("30s")
	own.ReplyTo = &protocol.ReplyTo{Name: "ann", Topic: "back", Tag: "here"}
	e, err = b.Send(own)
	if err != nil {
		t.Fatal(err)
	}
	b.MountAnswered(m, up.said("2", "again"))
	if a, ok := taken(b, "ann", "back", "here"); !ok || a.Re != e.ID || a.Body != "again" {
		t.Errorf("an answer on ann's own route: %+v (%v)", a, ok)
	}
}

// The answer is held for the caller's own filtered reader, as a local one
// is (reply_hold.go).
func TestAForwardedCallsAnswerIsHeldForItsCaller(t *testing.T) {
	b, _, _, _ := forwardBus(t)
	if _, err := b.Send(call("30s")); err != nil {
		t.Fatal(err)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if in := b.inboxes["ann"]; in == nil || len(in.holds) != 1 || !in.holds[0].sender("#g:mail@a") {
		t.Error("ann's answer is not held for its own reader")
	}
}

// A7: a message that answers nothing this mount generation forwarded, an
// ask, or a receipt outside the set, is dropped; the journal says so and
// never repeats the remote's words; the call's own answer still comes.
func TestAMessageThatAnswersNothingIsDropped(t *testing.T) {
	for name, a := range map[string]func(m ports.Mount, up *fakeUpstream) (ports.Mount, ports.Answer){
		"uncorrelated": func(m ports.Mount, up *fakeUpstream) (ports.Mount, ports.Answer) {
			return m, up.said("9", "remote-words")
		},
		"tag alone": func(m ports.Mount, up *fakeUpstream) (ports.Mount, ports.Answer) {
			return m, ports.Answer{Body: "remote-words"}
		},
		// A body answer is the call's by its reply topic alone: the
		// remote's id as its re, or the caller's own topic, answers nothing.
		"re, no topic": func(m ports.Mount, up *fakeUpstream) (ports.Mount, ports.Answer) {
			return m, ports.Answer{Re: "1", Body: "remote-words"}
		},
		"the caller's topic": func(m ports.Mount, up *fakeUpstream) (ports.Mount, ports.Answer) {
			return m, ports.Answer{Topic: "t", Re: "1", Body: "remote-words"}
		},
		// A receipt is the call's by the remote's id it names, whatever
		// topic it comes under.
		"a receipt naming another id": func(m ports.Mount, up *fakeUpstream) (ports.Mount, ports.Answer) {
			return m, ports.Answer{Topic: up.reply("1"), Re: "9", Receipt: protocol.ReceiptDone}
		},
		"an ask": func(m ports.Mount, up *fakeUpstream) (ports.Mount, ports.Answer) {
			return m, ports.Answer{Re: "1", Ask: true}
		},
		"a receipt kind": func(m ports.Mount, up *fakeUpstream) (ports.Mount, ports.Answer) {
			return m, ports.Answer{Re: "1", Receipt: "remote-words"}
		},
		"another generation": func(m ports.Mount, up *fakeUpstream) (ports.Mount, ports.Answer) {
			m.Gen++
			return m, up.said("1", "remote-words")
		},
		"another incarnation": func(m ports.Mount, up *fakeUpstream) (ports.Mount, ports.Answer) {
			m.Inc++
			return m, up.said("1", "remote-words")
		},
	} {
		t.Run(name, func(t *testing.T) {
			b, up, m, j := forwardBus(t)
			e, err := b.Send(call("30s"))
			if err != nil {
				t.Fatal(err)
			}
			b.MountAnswered(a(m, up))
			handedNothing(t, b)
			if !j.has("mount g dropped a message in its user's remote inbox: it answers nothing this bus forwarded") {
				t.Errorf("the journal does not say so: %v", j.lines)
			}
			if j.has("remote-words") {
				t.Error("the journal repeats the remote's words")
			}
			b.MountAnswered(m, up.said("1", "pong"))
			if got, ok := taken(b, "ann", "t", callerTag); !ok || got.Re != e.ID {
				t.Errorf("the call's own answer: %+v (%v)", got, ok)
			}
		})
	}
}

// An answer after the caller's deadline answers nothing.
func TestALateAnswerIsDropped(t *testing.T) {
	b, up, m, j := forwardBus(t)
	if _, err := b.Send(call("30s")); err != nil {
		t.Fatal(err)
	}
	b.mu.Lock()
	b.forwards["g"][up.reply("1")].until = time.Now().Add(-time.Millisecond)
	b.mu.Unlock()
	b.MountAnswered(m, up.said("1", "late"))
	handedNothing(t, b)
	if !j.has("dropped a message") {
		t.Error("the journal does not say so")
	}
}

// The forwards live in memory only: after a restart a late answer is
// dropped as one that answers nothing.
func TestAfterARestartAnAnswerAnswersNothing(t *testing.T) {
	b, up, m, _ := forwardBus(t)
	if _, err := b.Send(call("30s")); err != nil {
		t.Fatal(err)
	}
	saved, err := b.store.Load()
	if err != nil {
		t.Fatal(err)
	}
	back, j := New(), &reports{}
	back.Journal(j)
	if err := back.Restore(saved); err != nil {
		t.Fatal(err)
	}
	back.Upstream(up)
	back.MountAnswered(m, up.said("1", "after"))
	if got, ok := taken(back, "ann", "", ""); ok {
		t.Errorf("after a restart ann was handed %+v", got)
	}
	if !j.has("dropped a message") {
		t.Errorf("the journal does not say so: %v", j.lines)
	}
}

// Only a caller's own send goes through the mount: a message #bus sends on
// someone's behalf (a schedule, a subscription copy) is refused at the inbox
// door, and nothing is queued here or forwarded.
func TestOnlyTheCallersOwnSendIsForwarded(t *testing.T) {
	b, up, _, _ := forwardBus(t)
	_, err := b.SendFor("ann", protocol.Envelope{From: DaemonAgent, To: "#g:mail@a", Body: "copy"})
	if !errors.Is(err, ErrKind) || !strings.Contains(err.Error(), "only a message its caller sends goes through the mount") {
		t.Errorf("a message on ann's behalf: %v", err)
	}
	if n := len(up.forwarded()) + queued(b, "#g:mail@a"); n != 0 {
		t.Errorf("a message on ann's behalf went somewhere: %d", n)
	}
}

// An answer comes back only to the caller: a reply route naming anyone
// else is refused, and so are a receipt and a re, which name this bus's
// messages. Nothing is forwarded.
func TestAMountedCallHasNoOtherAnswerRoute(t *testing.T) {
	b, up, _, _ := forwardBus(t)
	elsewhere := call("30s")
	elsewhere.ReplyTo = &protocol.ReplyTo{Name: "#helper"}
	receipt := call("")
	receipt.ReplyTo, receipt.Body, receipt.Receipt, receipt.Re = nil, "", protocol.ReceiptAck, "local-id"
	re := call("")
	re.ReplyTo, re.Re = nil, "local-id"
	for what, e := range map[string]protocol.Envelope{"reply_to #helper": elsewhere, "a receipt": receipt, "a re": re} {
		if _, err := b.Send(e); !errors.Is(err, ErrKind) {
			t.Errorf("%s: %v", what, err)
		}
	}
	if n := len(up.forwarded()); n != 0 {
		t.Errorf("%d refused messages were forwarded", n)
	}
}

// A mount holds at most defaultMaxCalls calls open; past it a call is refused
// as full and nothing is sent. A message that waits for nothing holds none.
func TestAMountHoldsABoundedNumberOfCalls(t *testing.T) {
	b, up, m, _ := forwardBus(t)
	b.mu.Lock()
	b.forwards = map[string]map[string]*forwarded{"g": {}}
	for i := 0; i < defaultMaxCalls; i++ {
		b.forwards["g"][fmt.Sprintf("%x", 1<<20+i)] = &forwarded{m: m, until: time.Now().Add(time.Hour)}
	}
	b.mu.Unlock()
	if _, err := b.Send(call("30s")); !errors.Is(err, ErrFull) || !strings.Contains(err.Error(), "mount g holds 1000 calls and locks, waiting for an answer, ended within their wait or on their way; nothing was sent") {
		t.Errorf("a call past the bound: %v", err)
	}
	if n := len(up.forwarded()); n != 0 {
		t.Errorf("a call past the bound was forwarded")
	}
	oneWay := call("")
	oneWay.ReplyTo = nil
	if _, err := b.Send(oneWay); err != nil {
		t.Errorf("a message that waits for nothing: %v", err)
	}
}

// A slow remote holds up its own caller and nobody else: the remote send
// runs with the bus lock let go.
func TestARemoteSendNeverHoldsTheBusLock(t *testing.T) {
	b, up, _, _ := forwardBus(t)
	entered, release := make(chan struct{}), make(chan struct{})
	up.forward = func(ctx context.Context, _ ports.Mount, _ ports.Outbound, accepted func(string) error) error {
		close(entered)
		<-release
		return accepted("1")
	}
	done := make(chan error, 1)
	go func() {
		_, err := b.Send(call("30s"))
		done <- err
	}()
	<-entered
	local := make(chan error, 1)
	go func() {
		_, err := b.Send(protocol.Envelope{From: "boss", To: "#helper", Body: "local"})
		local <- err
	}()
	select {
	case err := <-local:
		if err != nil {
			t.Errorf("the local send: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Error("a local send waited on a remote one")
	}
	close(release)
	if err := <-done; err != nil {
		t.Errorf("the remote send: %v", err)
	}
}

// agentCaller registers #me, granted #g:mail@a, whose own deliver_to routes
// on to #helper, which admits it: a route an answer must never take.
func agentCaller(t *testing.T, b *Bus) {
	t.Helper()
	if _, err := b.Register(protocol.Record{Name: "#me", Owner: "boss"}); err != nil {
		t.Fatal(err)
	}
	me, both := []string{"#me"}, []string{"ann", "#me"}
	if _, err := b.Manage("boss", Management{Name: "#helper", Allow: &me}); err != nil {
		t.Fatal(err)
	}
	helper := []string{"#helper"}
	if _, err := b.Manage("boss", Management{Name: "#me", Subs: &helper}); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Manage("boss", Management{Name: "#g:mail@a", Allow: &both}); err != nil {
		t.Fatal(err)
	}
}

func meCalls() protocol.Envelope {
	return protocol.Envelope{From: "#me", To: "#g:mail@a", Body: "ping", Topic: "t", Tag: "x", Wait: "30s",
		ReplyTo: &protocol.ReplyTo{Name: "#me", Topic: "t", Tag: "x"}}
}

// An answer goes straight into its caller's own inbox, never on through
// the caller's deliver_to.
func TestAnAnswerIsNeverRoutedOnFromItsCaller(t *testing.T) {
	b, up, m, _ := forwardBus(t)
	agentCaller(t, b)
	if _, err := b.Send(meCalls()); err != nil {
		t.Fatal(err)
	}
	b.MountAnswered(m, up.said("1", "pong"))
	if n, h := queued(b, "#me"), queued(b, "#helper"); n != 1 || h != 0 {
		t.Errorf("#me holds %d, #helper %d: want the answer in #me alone", n, h)
	}
}

// The answer is bound to the caller's record, not its name: a name
// registered anew while the call waited is another caller.
func TestAnAnswerToANameRegisteredAnewIsDropped(t *testing.T) {
	b, up, m, j := forwardBus(t)
	agentCaller(t, b)
	if _, err := b.Send(meCalls()); err != nil {
		t.Fatal(err)
	}
	if err := b.Unregister("#me", "boss"); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Register(protocol.Record{Name: "#me", Owner: "boss"}); err != nil {
		t.Fatal(err)
	}
	b.MountAnswered(m, up.said("1", "pong"))
	if n := queued(b, "#me"); n != 0 {
		t.Errorf("the new #me was handed %d answers to the old one's call", n)
	}
	if !j.has("mount g dropped an answer: the record it answers is gone, or another now holds its name") {
		t.Errorf("the journal does not say so: %v", j.lines)
	}
}

// The mounted record the call went to must be the one that answers: a
// record under that name with another ID answers nothing. White box: the
// mount's own write retires such calls first (retireForwarded).
func TestAnAnswerFromAMountedRecordMadeAnewIsDropped(t *testing.T) {
	b, up, m, _ := forwardBus(t)
	if _, err := b.Send(call("30s")); err != nil {
		t.Fatal(err)
	}
	b.mu.Lock()
	r := b.records["#g:mail@a"]
	r.ID++
	b.records["#g:mail@a"] = r
	b.mu.Unlock()
	b.MountAnswered(m, up.said("1", "pong"))
	handedNothing(t, b)
}

// A mount deleted and created anew, or a mounted record removed, ends
// every call waiting through it: the journal counts them, and an answer in
// flight, through the old link or the new, reaches nobody.
func TestAnAnswerInFlightAcrossADeleteAndRecreateIsDropped(t *testing.T) {
	b, up, m, j := forwardBus(t)
	if _, err := b.Send(call("30s")); err != nil {
		t.Fatal(err)
	}
	if err := b.Unregister("mount/g", "boss"); err != nil {
		t.Fatal(err)
	}
	if !j.has("mount g dropped 1 calls waiting for an answer: the mount changed, and their callers will time out") {
		t.Errorf("the journal does not count the calls: %v", j.lines)
	}
	if _, err := b.Register(protocol.Record{Name: "mount/g", Owner: "boss", Kind: protocol.KindService, Addr: mountAddr, Proto: "agent-bus"}); err != nil {
		t.Fatal(err)
	}
	if _, err := b.SetSecret("mount/g", "boss", "MOUNT_TOKEN=sentinel-one"); err != nil {
		t.Fatal(err)
	}
	again := up.held(t)[0]
	grantedListing(t, b, again)
	for _, through := range []ports.Mount{m, again} {
		b.MountAnswered(through, up.said("1", "pong"))
	}
	handedNothing(t, b)
}

// Every other change of the link a call took retires the call too: a new
// token or pin, another address, or an alias that now shows another remote
// record at the mounted name. The journal counts it, and no answer through
// the old link or the new reaches its caller.
func TestEveryChangeOfTheLinkEndsItsWaitingCalls(t *testing.T) {
	for name, change := range map[string]func(*Bus) error{
		"a new token": func(b *Bus) error {
			_, err := b.SetSecret("mount/g", "boss", "MOUNT_TOKEN=sentinel-two")
			return err
		},
		"a new pin": func(b *Bus) error {
			_, err := b.Configure("mount/g", "boss", json.RawMessage(`{"pin":"sha256:`+strings.Repeat("ab", 32)+`"}`))
			return err
		},
		"another address": func(b *Bus) error {
			addr := "https://other.example:7777"
			_, err := b.Manage("boss", Management{Name: "mount/g", Addr: &addr})
			return err
		},
		"an alias remap": func(b *Bus) error {
			_, err := b.Configure("mount/g", "boss", json.RawMessage(`{"aliases":{"#other@a":"#g:mail@a"}}`))
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			b, up, m, j := forwardBus(t)
			if _, err := b.Send(call("30s")); err != nil {
				t.Fatal(err)
			}
			if err := change(b); err != nil {
				t.Fatal(err)
			}
			if !j.has("mount g dropped 1 calls waiting for an answer: the mount changed, and their callers will time out") {
				t.Errorf("the journal does not count the call: %v", j.lines)
			}
			for _, through := range append([]ports.Mount{m}, up.held(t)...) {
				b.MountAnswered(through, up.said("1", "pong"))
			}
			handedNothing(t, b)
		})
	}
}

// An alias remap is a new incarnation of the mount, with a link and a tag
// of its own, and the calls waiting through the old one keep their ids
// spent: when the remote takes a new call under the same id before the old
// call's deadline, the old call's reply, through either link, reaches no
// caller.
func TestAnIDAfterAnAliasRemapAnswersNoNewCaller(t *testing.T) {
	b, up, m, _ := forwardBus(t)
	up.forward = func(_ context.Context, _ ports.Mount, _ ports.Outbound, accepted func(string) error) error {
		return accepted("c1")
	}
	if _, err := b.Send(call("30s")); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Configure("mount/g", "boss", json.RawMessage(`{"aliases":{"#mail@a":"#g:m1"}}`)); err != nil {
		t.Fatal(err)
	}
	again := up.held(t)[0]
	if again.Inc == m.Inc {
		t.Fatalf("an alias remap kept the incarnation %d", m.Inc)
	}
	b.MountListed(again, remoteListing)
	ann := []string{"ann"}
	if _, err := b.Manage("boss", Management{Name: "#g:m1", Allow: &ann}); err != nil {
		t.Fatal(err)
	}
	e := call("30s")
	e.To = "#g:m1"
	if _, err := b.Send(e); !errors.Is(err, ports.ErrOutcomeUnknown) || !strings.Contains(err.Error(), "already in use") {
		t.Errorf("a call under the old call's id: %v", err)
	}
	for _, through := range []ports.Mount{m, again} {
		b.MountAnswered(through, up.said("c1", "pong"))
	}
	handedNothing(t, b)
}

// A call the remote takes while its mount is being deleted and created
// anew, or let go and held again exactly as it was, is not recorded, and its
// caller hears the remote may have taken it: the link it went through is
// gone, even when the one held now has the same settings. Its id stays
// spent: a call through the new link under it is a duplicate.
func TestAnAcceptanceAcrossADeleteAndRecreateIsRefused(t *testing.T) {
	for name, change := range map[string]func(*Bus) error{
		"a delete and re-create": func(b *Bus) error {
			if err := b.Unregister("mount/g", "boss"); err != nil {
				return err
			}
			if _, err := b.Register(protocol.Record{Name: "mount/g", Owner: "boss", Kind: protocol.KindService, Addr: mountAddr, Proto: "agent-bus"}); err != nil {
				return err
			}
			_, err := b.SetSecret("mount/g", "boss", "MOUNT_TOKEN=sentinel-one")
			return err
		},
		"the same mount held again": func(b *Bus) error {
			if _, err := b.SetSecret("mount/g", "boss", "MOUNT_TOKEN=sentinel-two"); err != nil {
				return err
			}
			_, err := b.SetSecret("mount/g", "boss", "MOUNT_TOKEN=sentinel-one")
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			b, up, m, _ := forwardBus(t)
			entered, release := make(chan struct{}), make(chan struct{})
			var first atomic.Bool
			up.forward = func(_ context.Context, _ ports.Mount, _ ports.Outbound, accepted func(string) error) error {
				if first.CompareAndSwap(false, true) {
					close(entered)
					<-release
				}
				return accepted("1")
			}
			done := make(chan error, 1)
			go func() {
				_, err := b.Send(call("30s"))
				done <- err
			}()
			<-entered
			if err := change(b); err != nil {
				t.Fatal(err)
			}
			if again, was := up.held(t)[0], m; name == "the same mount held again" {
				again.Inc, was.Inc = 0, 0
				if again != was {
					t.Fatalf("held %+v after the change, want the settings of %+v", again, was)
				}
			}
			close(release)
			err := <-done
			if !errors.Is(err, ErrUpstream) || !errors.Is(err, ports.ErrOutcomeUnknown) || !strings.Contains(err.Error(), "changed while the message was on its way") {
				t.Errorf("a call taken across the change: %v", err)
			}
			b.mu.Lock()
			n := len(b.forwards["g"])
			b.mu.Unlock()
			if n != 0 {
				t.Errorf("%d calls recorded through a retired link", n)
			}
			grantedListing(t, b, up.held(t)[0])
			if _, err := b.Send(call("30s")); !errors.Is(err, ports.ErrOutcomeUnknown) || !strings.Contains(err.Error(), "already in use") {
				t.Errorf("a call under the refused id: %v", err)
			}
		})
	}
}

// Both sides at the answer, white box (the sweep would come first): the
// link an answer comes through must be the one held now, and the one the
// call went through.
func TestAnAnswerMustComeThroughTheLinkTheCallTook(t *testing.T) {
	for name, set := range map[string]func(m ports.Mount) (held, through ports.Mount){
		"a retired link":       func(m ports.Mount) (ports.Mount, ports.Mount) { n := m; n.Inc++; return n, m },
		"a link the call left": func(m ports.Mount) (ports.Mount, ports.Mount) { n := m; n.Inc++; return n, n },
	} {
		t.Run(name, func(t *testing.T) {
			b, up, m, _ := forwardBus(t)
			if _, err := b.Send(call("30s")); err != nil {
				t.Fatal(err)
			}
			held, through := set(m)
			b.mu.Lock()
			b.held["g"] = held
			b.mu.Unlock()
			b.MountAnswered(through, up.said("1", "pong"))
			handedNothing(t, b)
		})
	}
}

// A body answer or a done ends the call; an ack keeps it open; anything
// after the end answers nothing and is counted.
func TestATerminalReplyEndsTheCall(t *testing.T) {
	for name, steps := range map[string][]ports.Answer{
		// A receipt names the call by the remote's id, a body answer by the
		// call's reply topic: Topic "1" stands for that of the call taken as 1.
		"ack, answer, duplicate": {{Re: "1", Receipt: protocol.ReceiptAck}, {Topic: "1", Body: "pong"}, {Topic: "1", Body: "again"}},
		"done, duplicate":        {{Re: "1", Receipt: protocol.ReceiptDone}, {Re: "1", Receipt: protocol.ReceiptDone}},
	} {
		t.Run(name, func(t *testing.T) {
			b, up, m, j := forwardBus(t)
			if _, err := b.Send(call("30s")); err != nil {
				t.Fatal(err)
			}
			for i, a := range steps {
				if a.Topic != "" {
					a.Topic = up.reply(a.Topic)
				}
				b.MountAnswered(m, a)
				got, ok := taken(b, "ann", "t", callerTag)
				if last := i == len(steps)-1; ok == last {
					t.Errorf("step %d (%+v): handed %v %+v", i, a, ok, got)
				}
			}
			if !j.has("dropped a message in its user's remote inbox") {
				t.Errorf("the duplicate is not counted: %v", j.lines)
			}
		})
	}
}

// A mount's max_calls bounds its calls waiting for an answer and those
// ended within their wait together, since an ended call's id stays spent:
// calls answered at once, each with a long wait, reach the bound and are
// refused there, and nothing past it is ever held. Once their deadlines
// pass, calls are admitted again.
func TestEndedCallsCountAgainstTheBoundUntilTheirDeadlines(t *testing.T) {
	b, up, _, _ := forwardBus(t)
	if _, err := b.Configure("mount/g", "boss", json.RawMessage(`{"max_calls":3}`)); err != nil {
		t.Fatal(err)
	}
	m := up.held(t)[0]
	var n atomic.Int32
	up.forward = func(_ context.Context, _ ports.Mount, _ ports.Outbound, accepted func(string) error) error {
		return accepted(fmt.Sprintf("%x", n.Add(1)))
	}
	for i := 1; i <= 3; i++ {
		if _, err := b.Send(call("1200ms")); err != nil {
			t.Fatalf("call %d: %v", i, err)
		}
		b.MountAnswered(m, up.said(fmt.Sprintf("%x", i), "pong"))
	}
	if _, err := b.Send(call("1200ms")); !errors.Is(err, ErrFull) || !strings.Contains(err.Error(), "mount g holds 3 calls") {
		t.Errorf("a call past max_calls: %v", err)
	}
	b.mu.Lock()
	held := len(b.forwards["g"]) + len(b.spent["g"])
	b.mu.Unlock()
	if held != 3 {
		t.Errorf("the mount holds %d calls and spent ids, want its max_calls 3", held)
	}
	time.Sleep(1300 * time.Millisecond)
	// Calls never answered hold the bound the same way, until theirs.
	for i := 1; i <= 3; i++ {
		if _, err := b.Send(call("1200ms")); err != nil {
			t.Fatalf("unanswered call %d once the deadlines passed: %v", i, err)
		}
	}
	if _, err := b.Send(call("1200ms")); !errors.Is(err, ErrFull) {
		t.Errorf("a call past max_calls of unanswered calls: %v", err)
	}
	time.Sleep(1300 * time.Millisecond)
	if _, err := b.Send(call("1200ms")); err != nil {
		t.Errorf("a call once the unanswered calls' deadlines passed: %v", err)
	}
}

// A call counts once against the bound: on its way until the remote takes
// it, then waiting. With one slot free and a call between its acceptance
// and its return, one more call is admitted and the next refused. A count
// that reaches zero is forgotten, and a gone mount's counts with it; its
// ids stay spent until their deadlines.
func TestAMountCountsEachCallOnce(t *testing.T) {
	b, up, m, _ := forwardBus(t)
	b.mu.Lock()
	b.forwards = map[string]map[string]*forwarded{"g": {}}
	for i := 0; i < defaultMaxCalls-2; i++ {
		b.forwards["g"][fmt.Sprintf("%x", 1<<20+i)] = &forwarded{m: m, until: time.Now().Add(time.Hour)}
	}
	b.mu.Unlock()
	taken1, release := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	up.forward = func(_ context.Context, _ ports.Mount, _ ports.Outbound, accepted func(string) error) error {
		n := calls.Add(1)
		if err := accepted(fmt.Sprintf("%x", n)); err != nil || n != 1 {
			return err
		}
		close(taken1)
		<-release
		return nil
	}
	done := make(chan error, 1)
	go func() {
		_, err := b.Send(call("30s"))
		done <- err
	}()
	select {
	case <-taken1:
	case err := <-done:
		t.Fatalf("the first call: %v", err)
	}
	if _, err := b.Send(call("30s")); err != nil {
		t.Errorf("the call for the last slot, while another is taken but not back: %v", err)
	}
	if _, err := b.Send(call("30s")); !errors.Is(err, ErrFull) {
		t.Errorf("a call past the bound: %v", err)
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	b.mu.Lock()
	n, counted := b.forwarding["g"]
	b.mu.Unlock()
	if counted {
		t.Errorf("a count of %d calls on their way is kept", n)
	}
	b.MountAnswered(m, up.said("1", "pong"))
	b.mu.Lock()
	spent := len(b.spent["g"])
	b.mu.Unlock()
	if spent != 1 {
		t.Fatalf("%d ids spent after an answer, want 1", spent)
	}
	if err := b.Unregister("mount/g", "boss"); err != nil {
		t.Fatal(err)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.forwards) != 0 || len(b.forwarding) != 0 {
		t.Errorf("a gone mount's counts are kept: %d waiting, %v on their way", len(b.forwards), b.forwarding)
	}
	if n := len(b.spent["g"]); n != defaultMaxCalls {
		t.Errorf("a gone mount keeps %d spent ids, want all %d of its calls'", n, defaultMaxCalls)
	}
}

// The remote's id must be one, at most 64 bytes of lower-case hex. An id
// already in use fails closed: the call waiting under it is ended, the new
// one hears the remote may have taken it, and an answer under the id
// reaches neither.
func TestARemoteIDMustBeOneAndUnique(t *testing.T) {
	b, up, m, j := forwardBus(t)
	id := "NOT-HEX"
	up.forward = func(_ context.Context, _ ports.Mount, _ ports.Outbound, accepted func(string) error) error {
		return accepted(id)
	}
	for _, bad := range []string{"NOT-HEX", strings.Repeat("a", 65), ""} {
		id = bad
		if _, err := b.Send(call("30s")); !errors.Is(err, ports.ErrOutcomeUnknown) || !strings.Contains(err.Error(), "the remote's id for it is not one") {
			t.Errorf("id %q: %v", bad, err)
		}
	}
	id = strings.Repeat("a", 64)
	if _, err := b.Send(call("30s")); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Send(call("30s")); !errors.Is(err, ports.ErrOutcomeUnknown) || !strings.Contains(err.Error(), "already in use") {
		t.Errorf("a second call under one id: %v", err)
	}
	b.MountAnswered(m, up.said(id, "pong"))
	handedNothing(t, b)
	if !j.has("mount g's remote took two messages under one id: neither is answered") {
		t.Errorf("the journal: %v", j.lines)
	}
}

// An id stays spent after its call is over, until the call's deadline: the
// remote using it again is a duplicate, and an answer under it answers
// nothing.
func TestAnIDUsedAgainAfterItsAnswerIsADuplicate(t *testing.T) {
	b, up, m, _ := forwardBus(t)
	up.forward = func(_ context.Context, _ ports.Mount, _ ports.Outbound, accepted func(string) error) error {
		return accepted("b1")
	}
	first, err := b.Send(call("30s"))
	if err != nil {
		t.Fatal(err)
	}
	b.MountAnswered(m, up.said("b1", "pong"))
	if got, ok := taken(b, "ann", "t", callerTag); !ok || got.Re != first.ID {
		t.Fatalf("the first answer: %+v (%v)", got, ok)
	}
	if _, err := b.Send(call("30s")); !errors.Is(err, ports.ErrOutcomeUnknown) || !strings.Contains(err.Error(), "already in use") {
		t.Errorf("a call under a spent id: %v", err)
	}
	b.MountAnswered(m, up.said("b1", "pong again"))
	handedNothing(t, b)
}

// A7: each call waiting for an answer has a reply topic of its own, 128
// random bits as 32 hex digits, which the remote is told to answer under;
// the remote still hears the caller's topic as the message's own. A message
// that waits for nothing has none. Each answer reaches its own call alone,
// whichever comes first.
func TestEachCallHasItsOwnReplyTopic(t *testing.T) {
	b, up, m, _ := forwardBus(t)
	first, err := b.Send(call("30s"))
	if err != nil {
		t.Fatal(err)
	}
	other := call("30s")
	other.Topic, other.ReplyTo.Topic = "u", "u"
	second, err := b.Send(other)
	if err != nil {
		t.Fatal(err)
	}
	none := call("")
	none.ReplyTo = nil
	if _, err := b.Send(none); err != nil {
		t.Fatal(err)
	}
	sent := up.forwarded()
	if len(sent) != 3 {
		t.Fatalf("forwarded %d messages", len(sent))
	}
	for i, topic := range []string{"t", "u"} {
		out := sent[i]
		if _, err := hex.DecodeString(out.Reply); err != nil || len(out.Reply) != 32 || out.Topic != topic {
			t.Errorf("call %d went as topic %q with reply topic %q: want %q and 32 hex digits", i, out.Topic, out.Reply, topic)
		}
	}
	if sent[0].Reply == sent[1].Reply {
		t.Error("two calls share one reply topic")
	}
	if sent[2].Reply != "" {
		t.Errorf("a message that waits for nothing has reply topic %q", sent[2].Reply)
	}
	b.MountAnswered(m, ports.Answer{Topic: sent[1].Reply, Body: "second"})
	b.MountAnswered(m, ports.Answer{Topic: sent[0].Reply, Body: "first"})
	if a, ok := taken(b, "ann", "u", callerTag); !ok || a.Re != second.ID || a.Body != "second" {
		t.Errorf("the second call got %+v (%v)", a, ok)
	}
	if a, ok := taken(b, "ann", "t", callerTag); !ok || a.Re != first.ID || a.Body != "first" {
		t.Errorf("the first call got %+v (%v)", a, ok)
	}
}

// Two calls given one reply topic fail closed, as two under one id do: the
// waiting one is ended, the new one hears the remote may have taken it, and
// neither is answered, by topic or by receipt. The topic is 128 random bits,
// so the clash is planted: the first call is moved to the second's topic
// before the remote takes the second.
func TestTwoCallsUnderOneReplyTopicAreNeitherAnswered(t *testing.T) {
	b, up, m, j := forwardBus(t)
	if _, err := b.Send(call("30s")); err != nil {
		t.Fatal(err)
	}
	up.forward = func(_ context.Context, _ ports.Mount, out ports.Outbound, accepted func(string) error) error {
		b.mu.Lock()
		was := up.reply("1")
		f := b.forwards["g"][was]
		delete(b.forwards["g"], was)
		b.forwards["g"][out.Reply] = f
		b.remotes["g"]["1"] = remoteCall{reply: out.Reply, until: f.until}
		b.mu.Unlock()
		return accepted("2")
	}
	if _, err := b.Send(call("30s")); !errors.Is(err, ports.ErrOutcomeUnknown) || !strings.Contains(err.Error(), "its reply topic is already in use") {
		t.Fatalf("a second call under one reply topic: %v", err)
	}
	for _, a := range []ports.Answer{up.said("2", "pong"), {Re: "1", Receipt: protocol.ReceiptDone}, {Re: "2", Receipt: protocol.ReceiptDone}} {
		b.MountAnswered(m, a)
	}
	handedNothing(t, b)
	if !j.has("mount g gave two calls one reply topic: neither is answered") {
		t.Errorf("the journal: %v", j.lines)
	}
}

// A call's reply topic is never journalled: not when its answer comes, nor
// when a duplicate of it is dropped, nor when the remote reuses its id, nor
// when the mount changes under it.
func TestAReplyTopicIsNeverJournalled(t *testing.T) {
	b, up, m, j := forwardBus(t)
	if _, err := b.Send(call("30s")); err != nil {
		t.Fatal(err)
	}
	b.MountAnswered(m, up.said("1", "pong"))
	b.MountAnswered(m, up.said("1", "again"))
	up.forward = func(_ context.Context, _ ports.Mount, _ ports.Outbound, accepted func(string) error) error {
		return accepted("1")
	}
	if _, err := b.Send(call("30s")); err == nil {
		t.Fatal("a call under a spent id was taken")
	}
	up.forward = nil
	if _, err := b.Send(call("30s")); err != nil {
		t.Fatal(err)
	}
	if _, err := b.SetSecret("mount/g", "boss", "MOUNT_TOKEN=sentinel-two"); err != nil {
		t.Fatal(err)
	}
	if !j.has("dropped a message") || !j.has("took two messages under one id") || !j.has("dropped 1 calls waiting") {
		t.Fatalf("not every path was journalled: %v", j.lines)
	}
	for _, out := range up.forwarded() {
		if out.Reply != "" && j.has(out.Reply) {
			t.Errorf("the journal names reply topic %s: %v", out.Reply, j.lines)
		}
	}
}

// Each call waiting for an answer takes its slot before anything is
// sent, so two at the bound do not both pass; a failed one gives it back.
func TestCallsAtTheBoundTakeOneSlotEach(t *testing.T) {
	b, up, m, _ := forwardBus(t)
	b.mu.Lock()
	b.forwards = map[string]map[string]*forwarded{"g": {}}
	for i := 0; i < defaultMaxCalls-1; i++ {
		b.forwards["g"][fmt.Sprintf("%x", 1<<20+i)] = &forwarded{m: m, until: time.Now().Add(time.Hour)}
	}
	b.mu.Unlock()
	entered, release := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	up.forward = func(_ context.Context, _ ports.Mount, _ ports.Outbound, accepted func(string) error) error {
		switch n := calls.Add(1); n {
		case 1:
			return errors.New("offline")
		case 2:
			close(entered)
			<-release
			return accepted("1")
		default:
			return accepted(fmt.Sprintf("%x", 100+n))
		}
	}
	if _, err := b.Send(call("30s")); !errors.Is(err, ErrUpstream) {
		t.Fatalf("the failing call: %v", err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := b.Send(call("30s"))
		done <- err
	}()
	select {
	case <-entered:
	case err := <-done:
		t.Fatalf("the call that should take the last slot, after a failed one gave its slot back: %v", err)
	}
	if _, err := b.Send(call("30s")); !errors.Is(err, ErrFull) {
		t.Errorf("a second call at the bound while the first is on its way: %v", err)
	}
	close(release)
	if err := <-done; err != nil {
		t.Errorf("the call that took the last slot: %v", err)
	}
}

// A granted User calling a mounted queue gets its answer: the answer to
// its own call is its own, whatever the record kind it came from.
func TestAUserCallingAMountedQueueGetsItsAnswer(t *testing.T) {
	b, up, m, _ := forwardBus(t)
	ann := []string{"ann"}
	if _, err := b.Manage("boss", Management{Name: "g:jobs@a", Allow: &ann}); err != nil {
		t.Fatal(err)
	}
	e := call("30s")
	e.To = "g:jobs@a"
	sent, err := b.Send(e)
	if err != nil {
		t.Fatal(err)
	}
	b.MountAnswered(m, up.said("1", "done-job"))
	if got, ok := taken(b, "ann", "t", callerTag); !ok || got.From != "g:jobs@a" || got.Re != sent.ID {
		t.Errorf("ann got %+v (%v), want the queue's answer", got, ok)
	}
}

// A mounted name is refused where a configuration would send to it on
// someone's behalf: a schedule's target, and a new deliver_to.
func TestAMountedNameIsNoScheduleOrDeliverToTarget(t *testing.T) {
	b, _, _, _ := forwardBus(t)
	if _, _, err := b.ScheduleAdd("boss", "#helper", ScheduleRequest{Expr: "0 9 * * *", Target: "#g:mail@a", Body: "x"}); !errors.Is(err, ErrSchedule) || !strings.Contains(err.Error(), "#g:mail@a is a mounted name") {
		t.Errorf("a schedule to a mounted name: %v", err)
	}
	// #helper may reach it, so only its being mounted refuses the route.
	allow := []string{"ann", "#helper"}
	if _, err := b.Manage("boss", Management{Name: "#g:mail@a", Allow: &allow}); err != nil {
		t.Fatal(err)
	}
	to := []string{"#g:mail@a"}
	if _, err := b.Manage("boss", Management{Name: "#helper", Subs: &to}); !errors.Is(err, ErrBadName) || !strings.Contains(err.Error(), "deliver-to #g:mail@a is a mounted name") {
		t.Errorf("a deliver_to to a mounted name: %v", err)
	}
}
