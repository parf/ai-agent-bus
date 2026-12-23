package connector

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"runtime"
	"time"
	"unicode/utf8"

	"github.com/parf/ai-agent-bus/internal/lightclient/link"
	"golang.org/x/sys/unix"
)

type request struct {
	ID       json.RawMessage `json:"id"`
	Method   string          `json:"method"`
	line     []byte
	code     int
	cancelID string
}

func (s *session) readInput(ctx context.Context, stop context.CancelFunc, in io.Reader) {
	defer stop()
	reader := bufio.NewReader(in)
	for {
		line, more, err := reader.ReadLine()
		if err != nil {
			return
		}
		body := bytes.Clone(line)
		for more {
			line, more, err = reader.ReadLine()
			if err != nil {
				return
			}
			// Discard through the newline without growing past a bounded prefix.
			if len(body) <= link.MaxMessage {
				body = append(body, line...)
			}
		}
		q := parse(body)
		// While the event loop is reading the body of an answer it cannot
		// receive this line. Make a crossing cancellation visible right up
		// to the first write. The loop still forwards it in input order.
		if q.cancelID != "" {
			s.cancelling.Store(&q.cancelID)
		}
		for {
			select {
			case <-ctx.Done():
				return
			case s.requests <- q:
				if q.cancelID != "" {
					s.cancelling.Store(nil)
				}
			case <-time.After(200 * time.Millisecond):
				if inputClosed(in) {
					return
				}
				continue
			}
			break
		}
	}
}

// When stdout or the backend stalls, the next request cannot be handed
// off. A pipe reports hangup even with unread data still ahead of EOF.
func inputClosed(in io.Reader) bool {
	f, ok := in.(*os.File)
	if !ok {
		return false
	}
	conn, err := f.SyscallConn()
	if err != nil {
		return true
	}
	fd := []unix.PollFd{{}}
	if runtime.GOOS == "linux" {
		fd[0].Events = 0x2000 // POLLRDHUP, also catch a socket half-close
	}
	err = conn.Control(func(n uintptr) {
		fd[0].Fd = int32(n)
		_, _ = unix.Poll(fd, 0)
	})
	return err != nil || fd[0].Revents&(unix.POLLHUP|unix.POLLERR|unix.POLLNVAL|fd[0].Events) != 0
}

// Inspect only the shape of a field, without copying its contents.
type shape byte

func (k *shape) UnmarshalJSON(b []byte) error { *k = shape(b[0]); return nil }

// Accept JSON-RPC requests, notifications and responses. Keep the body
// opaque to the connector, including the arguments of a tool call.
func parse(line []byte) request {
	if len(line) > link.MaxMessage {
		return request{ID: prefixID(line), code: -32000}
	}
	var head struct {
		request
		Version               string `json:"jsonrpc"`
		Result, Error, Params shape
	}
	err := json.Unmarshal(line, &head)
	if !utf8.Valid(line) || err != nil && !json.Valid(line) {
		return request{code: -32700}
	}
	q := head.request
	if !validID(q.ID) {
		return request{code: -32600}
	}
	response := head.Result != 0 || head.Error != 0
	if err != nil || head.Version != "2.0" || (q.Method == "") != response ||
		head.Params != 0 && head.Params != '{' && head.Params != '[' ||
		response && (q.ID == nil || head.Result != 0 && head.Error != 0 || head.Error != 0 && head.Error != '{') ||
		!response && string(q.ID) == "null" {
		return request{ID: q.ID, code: -32600}
	}
	if q.Method == "notifications/cancelled" && q.ID == nil {
		var cancel struct {
			Params struct {
				ID json.RawMessage `json:"requestId"`
			}
		}
		if json.Unmarshal(line, &cancel) != nil || len(cancel.Params.ID) == 0 || !validID(cancel.Params.ID) {
			return request{code: -32600}
		}
		q.cancelID = requestID(cancel.Params.ID)
	}
	q.line = line
	return q
}

func validID(id json.RawMessage) bool {
	return len(id) == 0 || id[0] == '"' || id[0] == '-' || id[0] >= '0' && id[0] <= '9' || string(id) == "null"
}

// For a line we had to truncate, trust only a complete top-level id
// with a following delimiter. Never pick an id out of the arguments.
func prefixID(line []byte) json.RawMessage {
	d := json.NewDecoder(bytes.NewReader(line))
	if t, err := d.Token(); err != nil || t != json.Delim('{') {
		return nil
	}
	for d.More() {
		k, err := d.Token()
		if err != nil {
			return nil
		}
		var v json.RawMessage
		if d.Decode(&v) != nil {
			return nil
		}
		if k == "id" {
			rest := bytes.TrimSpace(line[d.InputOffset():])
			if len(rest) > 0 && (rest[0] == ',' || rest[0] == '}') && validID(v) {
				return v
			}
			return nil
		}
	}
	return nil
}

func (s *session) inputError(q request) error {
	switch q.code {
	case -32700:
		return s.rpcError("", q.code, "parse error")
	case -32000:
		return s.rpcError(string(q.ID), q.code, "request exceeds the 16 MiB line limit")
	default:
		return s.rpcError(string(q.ID), q.code, "invalid request")
	}
}

func (s *session) refuseInput(q request, reason string) error {
	if q.code != 0 {
		return s.inputError(q)
	}
	return s.reject(q.id(), q.tool(), reason)
}

func (q request) tool() bool { return q.Method == "tools/call" }

func (q request) id() string {
	if q.Method == "" || len(q.ID) == 0 || string(q.ID) == "null" {
		return ""
	}
	return requestID(q.ID)
}

// The cancellation and the answer can spell one string ID with different
// escapes. Keep the JSON type and the exact digits of numeric IDs.
func requestID(raw json.RawMessage) string {
	if len(raw) > 0 && raw[0] == '"' {
		var text string
		if json.Unmarshal(raw, &text) == nil {
			encoded, _ := json.Marshal(text)
			return string(encoded)
		}
	}
	return string(raw)
}

func (q request) handshake() bool {
	return q.id() != "" && (q.Method == "initialize" || q.Method == "server/discover")
}

func (s *session) duplicate(q request) bool {
	_, ok := s.pending[q.id()]
	return ok
}

func (s *session) track(q request) {
	if id := q.id(); id != "" {
		s.pending[id] = q.tool()
		if !s.greeted && q.handshake() {
			s.startup = &q
		}
		if q.Method == "initialize" {
			s.initID, s.initialize = id, q.line
			s.greeted = false
		}
	}
	switch q.Method {
	case "notifications/initialized":
		s.initialized = q.line
	case "notifications/cancelled":
		delete(s.pending, q.cancelID)
		if s.startup != nil && s.startup.id() == q.cancelID {
			s.startup = nil
		}
	}
}

func (s *session) failPending() error {
	// Discovery and initialize are safe to repeat until Claude receives the
	// first answer. Only that handshake survives an unsuccessful start.
	if s.startup != nil {
		delete(s.pending, s.startup.id())
	}
	for id, tool := range s.pending {
		delete(s.pending, id)
		if s.cancelled(id) {
			continue
		}
		if err := s.reject(id, tool, unknown); err != nil {
			return err
		}
	}
	return nil
}
