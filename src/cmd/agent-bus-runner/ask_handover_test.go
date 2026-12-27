package main

import (
	"context"
	"os/exec"
	"strconv"
	"testing"
	"time"

	"github.com/parf/ai-agent-bus/internal/protocol"
)

// An ask that comes at the instant an agent's process starts is answered by the
// runner, whose asks-only read ends then, or left for the process.
func TestAnAskAtTheStartOfTheProcessIsNotLost(t *testing.T) {
	r, b, _ := configurationFixture(t, "itself", "exec sleep 60\n")
	r.mu.Lock()
	s := r.served["#fixture@h"]
	r.mu.Unlock()
	s.kept.stop() // the test says when a process runs, and reads as that process
	runs := func(yes bool) {
		s.kept.mu.Lock()
		clear(s.kept.running)
		if yes {
			s.kept.running[&exec.Cmd{}] = keptProcess{}
		}
		s.kept.mu.Unlock()
		r.askersAgain()
	}
	defer runs(false)
	take := func(name, topic, tag string, wait time.Duration) bool {
		ctx, cancel := context.WithTimeout(context.Background(), wait)
		defer cancel()
		_, err := b.Consume(ctx, name, topic, tag, topic != "", false)
		return err == nil
	}
	byRunner, byProcess, lost := 0, 0, 0
	for i := range 500 {
		runs(false)
		for end := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Microsecond) {
			if rec, _ := b.Lookup("owner@h", "#fixture@h"); rec.Readers != nil && *rec.Readers > 0 {
				break
			}
			if time.Now().After(end) {
				t.Fatalf("round %d: the runner does not read asks", i)
			}
		}
		started := make(chan struct{})
		go func() {
			defer close(started)
			time.Sleep(time.Duration(i%60) * 5 * time.Microsecond)
			runs(true)
		}()
		tag := strconv.Itoa(i)
		if _, err := b.Send(protocol.Envelope{From: "owner@h", To: "#fixture@h", Topic: "t", Tag: tag, Ask: "status"}); err != nil {
			t.Fatal(err)
		}
		<-started
		for end := time.Now().Add(200 * time.Millisecond); ; {
			if take("owner@h", "t", tag, 5*time.Millisecond) {
				byRunner++
				break
			}
			if take("#fixture@h", "", "", time.Millisecond) {
				byProcess++
				break
			}
			if time.Now().After(end) {
				lost++
				break
			}
		}
	}
	t.Logf("answered by the runner %d, left for the process %d, lost %d of 500", byRunner, byProcess, lost)
	if lost > 0 {
		t.Errorf("%d asks lost", lost)
	}
}
