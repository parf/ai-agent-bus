package connector

import (
	"encoding/json"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Look at live data after collection, independent of the runtime's decision
// about when to return idle pages to the operating system.
func TestCompletedCallsDoNotAccumulate(t *testing.T) {
	f := start(t, ownID, false)
	c := f.live()
	check(t, c.socket.SetDeadline(time.Now().Add(30*time.Second)))
	args := strings.Repeat("x", 256)
	batch := func(lo, hi int) uint64 {
		for n := lo; n < hi; n++ {
			id := strconv.Itoa(n)
			line := `{"jsonrpc":"2.0","method":"tools/call","id":` + id + `,"params":{"name":"test","arguments":{"text":"` + args + `"}}}`
			f.send(line)
			c.expect(line)
			answer := `{"jsonrpc":"2.0","id":` + id + `,"result":{}}`
			check(t, c.Answer(json.RawMessage(id), []byte(answer)))
			f.want(answer + "\n")
		}
		runtime.GC()
		var mem runtime.MemStats
		runtime.ReadMemStats(&mem)
		return mem.HeapAlloc
	}
	warm := batch(1, 1001)
	after := batch(1001, 11001)
	// Leave room for runtime caches. Retaining the request bodies alone
	// would keep more than 2 MiB alive.
	if after > warm+512<<10 {
		t.Fatalf("completed calls retained heap: %d -> %d bytes", warm, after)
	}
}
