package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"sync"
	"unicode/utf8"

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

// noteModes drops the ring of every key whose installed serving mode differs
// from the last one seen for it, whether or not that agent is running, stopped,
// disabled or refused: stderr kept under one mode is never answered under the
// other. It remembers a key's mode even after the key leaves the inventory.
func (r *runner) noteModes(list []installed) {
	r.logsMu.Lock()
	defer r.logsMu.Unlock()
	if r.logModes == nil {
		r.logModes = map[string]bool{}
	}
	for _, in := range list {
		itself := in.Agent.Serves == "itself"
		if was, seen := r.logModes[in.Key]; seen && was != itself {
			delete(r.logs, in.Key)
		}
		r.logModes[in.Key] = itself
	}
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
	}{key, validTail(r.logOf(key).text())})
	r.answer(e, string(out))
}

// validTail is text as valid UTF-8, each invalid run one U+FFFD, cut from the
// front to at most logBytes and to a whole line when one starts in what is
// kept: the cap holds for the text answered, not only for the raw bytes.
func validTail(text string) string {
	t := strings.ToValidUTF8(text, "\uFFFD")
	if over := len(t) - logBytes; over > 0 {
		t = t[over:]
		for len(t) > 0 && !utf8.RuneStart(t[0]) {
			t = t[1:]
		}
		if i := strings.IndexByte(t, '\n'); i >= 0 && i+1 < len(t) {
			t = t[i+1:]
		}
	}
	return t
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
