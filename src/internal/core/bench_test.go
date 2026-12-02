package core

import (
	"context"
	"fmt"
	"runtime"
	"strings"
	"testing"

	"github.com/parf/ai-agent-bus/internal/protocol"
)

func benchBus(tb testing.TB, backlog int) *Bus {
	b := New()
	if err := provisionState(b, []string{"src@h"}, protocol.Record{Name: "#sink@h", Allow: []string{"*"}}); err != nil {
		tb.Fatal(err)
	}
	for i := 0; i < backlog; i++ {
		if _, err := b.Send(protocol.Envelope{From: "src@h", To: "#sink@h", Body: fmt.Sprint(i)}); err != nil {
			tb.Fatal(err)
		}
	}
	return b
}

// A backlogged inbox is where taking from the head is felt: every pop shifts
// everything behind it.
func BenchmarkSendConsume(b *testing.B) {
	for _, backlog := range []int{0, 10, 50, 100, 300, 999} {
		b.Run(fmt.Sprint("backlog", backlog), func(b *testing.B) {
			bus := benchBus(b, backlog)
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if _, err := bus.Send(protocol.Envelope{From: "src@h", To: "#sink@h", Body: "x"}); err != nil {
					b.Fatal(err)
				}
				if _, err := bus.Consume(context.Background(), "#sink@h", "", "", false, false); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

// A full ring drops the oldest on every send, which is the same shift.
func BenchmarkSendIntoAFullRing(b *testing.B) {
	bus := New()
	if err := provisionState(bus, []string{"src@h"}, protocol.Record{Name: "#ringy@h", Allow: []string{"*"}, Full: protocol.OverflowRing}); err != nil {
		b.Fatal(err)
	}
	for i := 0; i < maxQueue; i++ {
		if _, err := bus.Send(protocol.Envelope{From: "src@h", To: "#ringy@h", Body: fmt.Sprint(i)}); err != nil {
			b.Fatal(err)
		}
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := bus.Send(protocol.Envelope{From: "src@h", To: "#ringy@h", Body: "x"}); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkQueuedMessageHeap measures the retained heap added by filling an
// empty inbox through Send. The delta includes the queue's spare capacity
// and the recent-envelope feed. Each body has its own backing storage.
// Use -benchtime=1x to take one batch per size.
func BenchmarkQueuedMessageHeap(b *testing.B) {
	const messages = 256
	for _, kib := range []int{1, 64, 256} {
		b.Run(fmt.Sprintf("%dKiB", kib), func(b *testing.B) {
			body := strings.Repeat("x", kib*1024)
			var retained int64
			for b.Loop() {
				bus := benchBus(b, 0)
				var before, after runtime.MemStats
				runtime.GC()
				runtime.ReadMemStats(&before)
				for range messages {
					_, err := bus.Send(protocol.Envelope{From: "src@h", To: "#sink@h", Body: strings.Clone(body)})
					if err != nil {
						b.Fatal(err)
					}
				}
				if queued := len(bus.inboxes["#sink@h"].queue); queued != messages {
					b.Fatalf("queued %d messages, want %d", queued, messages)
				}
				runtime.GC()
				runtime.ReadMemStats(&after)
				runtime.KeepAlive(bus)
				retained += int64(after.HeapAlloc) - int64(before.HeapAlloc)
			}
			runtime.KeepAlive(body)
			bytesPerMessage := float64(retained) / float64(b.N) / messages
			b.ReportMetric(0, "ns/op")
			b.ReportMetric(messages, "msgs/batch")
			b.ReportMetric(bytesPerMessage, "retained-B/msg")
			b.ReportMetric(bytesPerMessage/float64(len(body)), "heap/body")
		})
	}
}
