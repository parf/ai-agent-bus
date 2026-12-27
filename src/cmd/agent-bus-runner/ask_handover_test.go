package main

import (
	"context"
	"io"
	"strconv"
	"testing"
	"time"

	"github.com/parf/ai-agent-bus/internal/protocol"
)

// The runner ends its asks-only read when the agent's process starts. An ask
// that comes at that instant is answered by the runner or left for the process.
func TestAnAskAtTheEndOfTheRunnersReadIsNotLost(t *testing.T) {
	r, b, _, tokens := configurationFixtureTokens(t, "itself", "exit 0\n", io.Discard)
	if _, err := b.Register(protocol.Record{Name: "#asked@h", Kind: protocol.KindAgent, Owner: "owner@h"}); err != nil {
		t.Fatal(err)
	}
	token, err := tokens.Issue("#asked@h")
	if err != nil {
		t.Fatal(err)
	}
	as := r.bus.as(token)
	lost, taken := 0, 0
	for i := range 1000 {
		ctx, cancel := context.WithCancel(context.Background())
		got := make(chan bool, 1)
		go func() {
			_, ok, _ := as.nextAsks(ctx, 5*time.Second)
			got <- ok
		}()
		for {
			if rec, _ := b.Lookup("owner@h", "#asked@h"); rec.Readers != nil && *rec.Readers > 0 {
				break
			}
			time.Sleep(20 * time.Microsecond)
		}
		go func() {
			time.Sleep(time.Duration(i%60) * 5 * time.Microsecond)
			cancel()
		}()
		if _, err := b.Send(protocol.Envelope{From: "owner@h", To: "#asked@h", Topic: "t", Tag: strconv.Itoa(i), Ask: "status"}); err != nil {
			t.Fatal(err)
		}
		if <-got {
			taken++
			continue
		}
		again, stop := context.WithTimeout(context.Background(), 100*time.Millisecond)
		if _, err := b.Consume(again, "#asked@h", "", "", false, false); err != nil {
			lost++
		}
		stop()
	}
	t.Logf("taken by the runner %d, lost %d of 1000", taken, lost)
	if lost > 0 {
		t.Errorf("%d asks lost", lost)
	}
}
