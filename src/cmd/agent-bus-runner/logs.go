package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"sync"

	"github.com/parf/ai-agent-bus/internal/protocol"
)

// An agent's recent stderr, as its runner journaled it: secrets already
// masked, at most logLines lines and logBytes bytes, whichever is smaller.
// It is kept in memory by installed key, so it lasts across the agent's
// restarts and is gone with the runner's.
const (
	logLines = 200
	logBytes = 64 << 10
)

type logRing struct {
	mu  sync.Mutex
	buf []byte
}

func (l *logRing) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.buf = append(l.buf, p...)
	if over := len(l.buf) - logBytes; over > 0 {
		l.buf = l.buf[over:]
		// Start at a whole line when one begins in what is kept.
		if i := bytes.IndexByte(l.buf, '\n'); i >= 0 && i+1 < len(l.buf) {
			l.buf = l.buf[i+1:]
		}
	}
	n := bytes.Count(l.buf, []byte{'\n'})
	if len(l.buf) > 0 && l.buf[len(l.buf)-1] != '\n' {
		n++
	}
	for ; n > logLines; n-- {
		l.buf = l.buf[bytes.IndexByte(l.buf, '\n')+1:]
	}
	// Copy now and then so the dropped front does not stay allocated.
	if cap(l.buf) > 4*logBytes {
		l.buf = append([]byte(nil), l.buf...)
	}
	return len(p), nil
}

func (l *logRing) text() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return string(l.buf)
}

// logOf is the ring for an installed key, made on first use.
func (r *runner) logOf(key string) *logRing {
	r.logsMu.Lock()
	defer r.logsMu.Unlock()
	if r.logs == nil {
		r.logs = map[string]*logRing{}
	}
	if r.logs[key] == nil {
		r.logs[key] = &logRing{}
	}
	return r.logs[key]
}

// dropLog forgets key's ring: what an earlier generation wrote is not the next one's.
func (r *runner) dropLog(key string) {
	r.logsMu.Lock()
	defer r.logsMu.Unlock()
	delete(r.logs, key)
}

// logTee writes the masked stream to the journal and to the agent's ring.
type logTee struct {
	out  io.Writer
	ring *logRing
}

func (t logTee) Write(p []byte) (int, error) {
	t.ring.Write(p)
	return t.out.Write(p)
}

// answerLogs answers `logs <agent>`: the agent's recent masked stderr, as
// JSON {"agent": key, "stderr": text}; a refusal is a plain "error: " line,
// so a caller tells the two apart by shape, never by what stderr says.
func (r *runner) answerLogs(e protocol.Envelope, body string) {
	args := strings.Fields(body)
	if len(args) != 2 {
		r.answer(e, "error: logs takes one agent: logs <agent>")
		return
	}
	key, err := r.keyOf(args[1])
	if err != nil {
		r.answer(e, "error: "+err.Error())
		return
	}
	// The runner never reads a self-serving agent's bus Secret, so it cannot
	// mask a value the agent fetched itself: its stderr is never handed out.
	if r.servesItself(key) {
		r.answer(e, fmt.Sprintf("error: unavailable: %s fetches its own Secret, so its stderr can't be masked", args[1]))
		return
	}
	out, _ := json.Marshal(struct {
		Agent  string `json:"agent"`
		Stderr string `json:"stderr"`
	}{key, r.logOf(key).text()})
	r.answer(e, string(out))
}

// servesItself is whether the installed agent key fetches its own Secret.
func (r *runner) servesItself(key string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, in := range r.installed {
		if in.Key == key {
			return in.Agent.Serves == "itself"
		}
	}
	return false
}
