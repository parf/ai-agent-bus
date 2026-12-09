package core

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/parf/ai-agent-bus/internal/protocol"
)

type observedReply struct {
	envelope protocol.Envelope
	err      error
}

func startObservedCall(t *testing.T, b *Bus) (protocol.SendResult, <-chan observedReply) {
	t.Helper()
	sent, err := b.SendResult(protocol.Envelope{
		From: "#caller@h", To: "#agent@h", Topic: "call", Tag: "one", Wait: "90s", Body: "question",
		ReplyTo: &protocol.ReplyTo{Name: "#caller@h", Topic: "call", Tag: "one"},
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	done := make(chan observedReply, 1)
	go func() {
		defer cancel()
		e, err := b.Consume(WithCallID(ctx, sent.ID), "#caller@h", "call", "one", true, false)
		done <- observedReply{e, err}
	}()
	synctest.Wait()
	return sent, done
}

func stillWaiting(t *testing.T, done <-chan observedReply) {
	t.Helper()
	synctest.Wait()
	select {
	case got := <-done:
		t.Fatalf("call ended before its grace elapsed: %v / %+v", got.err, got.envelope)
	default:
	}
}

func TestCallReaderGraceKeepsTheRequestQueued(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := newBusWith(t, "#caller@h", "#agent@h")
		sent, done := startObservedCall(t, b)
		time.Sleep(30 * time.Second)
		stillWaiting(t, done)
		time.Sleep(time.Nanosecond)
		if got := <-done; !errors.Is(got.err, ErrNoReaders) || got.err.Error() != "no read is waiting on #agent@h now" {
			t.Fatalf("call cutoff: %+v", got)
		}
		if got, ok := taken(b, "#agent@h", "", ""); !ok || got.ID != sent.ID {
			t.Fatalf("cutoff removed the accepted request: %+v / %v", got, ok)
		}
		heldFixture{b}.reply(t, "#agent@h", "one", "")
		if reply, ok := taken(b, "#caller@h", "call", "one"); !ok || reply.Body != "answer" {
			t.Fatalf("manual consume after cutoff: %+v / %v", reply, ok)
		}
	})
}

func TestCallReaderGraceResetsAfterAReaderAttaches(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := newBusWith(t, "#caller@h", "#agent@h")
		_, done := startObservedCall(t, b)
		time.Sleep(20 * time.Second)
		ctx, cancel := context.WithCancel(context.Background())
		gone := make(chan error, 1)
		go func() {
			_, err := b.Consume(ctx, "#agent@h", "other-topic", "", true, false)
			gone <- err
		}()
		synctest.Wait()
		time.Sleep(15 * time.Second)
		stillWaiting(t, done)
		cancel()
		if err := <-gone; !errors.Is(err, context.Canceled) {
			t.Fatalf("reader cancellation: %v", err)
		}
		time.Sleep(30 * time.Second)
		stillWaiting(t, done)
		time.Sleep(time.Nanosecond)
		if got := <-done; !errors.Is(got.err, ErrNoReaders) {
			t.Fatalf("call did not stop after the new grace: %+v", got)
		}
	})
}

func TestCallReaderGraceDoesNotAbandonPickedUpWork(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := newBusWith(t, "#caller@h", "#agent@h")
		sent, done := startObservedCall(t, b)
		time.Sleep(20 * time.Second)
		if got, ok := taken(b, "#agent@h", "", ""); !ok || got.ID != sent.ID {
			t.Fatalf("worker did not take the request: %+v / %v", got, ok)
		}
		time.Sleep(40 * time.Second)
		stillWaiting(t, done)
		heldFixture{b}.reply(t, "#agent@h", "one", "")
		if got := <-done; got.err != nil || got.envelope.Body != "answer" {
			t.Fatalf("live call lost its answer: %+v", got)
		}
	})
}
