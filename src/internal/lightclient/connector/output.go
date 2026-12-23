package connector

import (
	"encoding/json"
	"errors"
	"runtime/debug"
	"strconv"

	"github.com/parf/ai-agent-bus/internal/lightclient/link"
)

const (
	wholeLimit  = 64 << 10
	unknown     = "outcome unknown; check before repeating"
	unavailable = "the agent-bus backend is unavailable; reconnecting. A call made meanwhile is not sent: try it again in a few seconds"
)

var errOutput = errors.New("cannot write to the runtime")

func (s *session) write(b []byte) error {
	if n, err := s.out.Write(b); err != nil || n != len(b) {
		return errOutput
	}
	return nil
}

// reject answers a request that has not been served. The model reads a tool's
// answer, so a tool call gets one, as every refused tool gives it; any other
// request gets a protocol error. Only local, fixed messages and this session's
// own name go to the runtime. Transport errors and a backend's refusal text can
// contain information from the attach.
func (s *session) reject(id string, tool bool, message string) error {
	if id == "" {
		return nil
	}
	if !tool {
		return s.rpcError(id, -32603, message)
	}
	text, _ := json.Marshal("Error: " + message)
	return s.write([]byte(`{"jsonrpc":"2.0","id":` + id + `,"result":{"content":[{"type":"text","text":` + string(text) + `}],"isError":true}}` + "\n"))
}

// taken and held are what today's face says of a name that another session
// took over, and of one that another session has.
func taken(name string) string {
	return name + " was taken over by another session (--take-over); this one no longer receives under that name"
}

func held(name string) string {
	return name + " is already read by another session; this one receives nothing under that name. " +
		"Restart this session with --take-over to take the name, or start a separate session."
}

func (s *session) rpcError(id string, code int, message string) error {
	if id == "" {
		id = "null"
	}
	text, _ := json.Marshal(message)
	return s.write([]byte(`{"jsonrpc":"2.0","id":` + id + `,"error":{"code":` + strconv.Itoa(code) + `,"message":` + string(text) + "}}\n"))
}

func (s *session) notice(message string) error {
	if s.notified || s.initialized == nil {
		return nil
	}
	s.notified = true
	text, _ := json.Marshal("agent-bus: " + message)
	return s.write([]byte(`{"jsonrpc":"2.0","method":"notifications/claude/channel","params":{"content":` + string(text) + `,"meta":{"from":"agent-bus"}}}` + "\n"))
}

// link checks the exact byte count. One allocation, including the newline,
// even for a delivery spanning hundreds of pieces.
func whole(c *link.Conn, p link.Piece, size int) ([]byte, error) {
	line := make([]byte, size+1)
	n := 0
	for {
		n += copy(line[n:], p.Data)
		if p.Last {
			break
		}
		var err error
		if p, err = c.Next(); err != nil {
			return nil, err
		}
	}
	line[size] = '\n'
	return line, nil
}

func (s *session) writeDelivery(c *link.Conn, p link.Piece, size int) error {
	line, err := whole(c, p, size)
	if err != nil {
		return err
	}
	return s.write(line)
}

func (s *session) deliver(c *link.Conn, open link.Piece, confirm func(uint64) error) error {
	d, err := link.Decode[link.Deliver](open)
	if err != nil {
		return err
	}
	var changes []link.Change
	total := 0
	for {
		p, err := c.Next()
		if err != nil {
			return err
		}
		if p.Type == link.TypeMessage {
			err := s.writeDelivery(c, p, d.Size)
			// The runtime may go idle here. Give a large channel buffer back
			// without waiting for another call to trigger collection.
			if d.Size > wholeLimit {
				debug.FreeOSMemory()
			}
			if err != nil {
				return err
			}
			break
		}
		change, err := c.Change(p)
		if err != nil {
			return err
		}
		total += len(change.Key) + len(change.Value)
		if total > link.MaxMessage {
			return link.ErrTooLarge
		}
		changes = append(changes, change)
	}
	if err := s.block.Apply(changes...); err != nil {
		return err
	}
	return confirm(d.Seq)
}

func (s *session) cancelled(id string) bool {
	crossing := s.cancelling.Load()
	return crossing != nil && *crossing == id
}

func (s *session) answer(c *link.Conn, a link.Answer, confirm func(uint64) error) error {
	id := requestID(a.ID)
	tool, ok := s.pending[id]
	if !ok {
		return discard(c) // An answer may have crossed a cancellation.
	}
	p, err := c.Next()
	if err != nil {
		return err
	}
	if a.Size <= wholeLimit {
		line, err := whole(c, p, a.Size)
		if err != nil {
			return err
		}
		if s.cancelled(id) {
			return nil
		}
		if err := s.write(line); err != nil {
			return err
		}
	} else {
		if s.cancelled(id) {
			if p.Last {
				return nil
			}
			return discard(c)
		}
		for {
			if err := s.write(p.Data); err != nil {
				return err
			}
			if p.Last {
				break
			}
			if p, err = c.Next(); err != nil {
				// Separate the broken JSON from the error and answer this id first.
				if e := s.write([]byte{'\n'}); e != nil {
					return e
				}
				if s.startup != nil && s.startup.id() == id {
					return err
				}
				delete(s.pending, id)
				if e := s.reject(id, tool, unknown); e != nil {
					return e
				}
				return err
			}
		}
		if err := s.write([]byte{'\n'}); err != nil {
			return err
		}
	}
	delete(s.pending, id)
	if s.startup != nil && s.startup.id() == id {
		s.startup = nil
	}
	if id == s.initID {
		s.greeted = true
	}
	if a.Seq != 0 {
		return confirm(a.Seq)
	}
	return nil
}

// Drain the private initialize answer without allocating its body.
func discard(c *link.Conn) error {
	for {
		p, err := c.Next()
		if err != nil {
			return err
		}
		if p.Type != link.TypeMessage {
			return link.ErrProtocol
		}
		if p.Last {
			return nil
		}
	}
}
