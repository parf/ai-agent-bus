package connector

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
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
	if s.handed { // its runtime shows no notification
		if s.diagnostics != nil {
			fmt.Fprintln(s.diagnostics, "agent-bus: "+message)
		}
		return nil
	}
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

// delivery is one message with the state it changes once it is done.
type delivery struct {
	seq     uint64
	changes []link.Change
	line    []byte
}

func (s *session) readDelivery(c *link.Conn, open link.Piece) (delivery, error) {
	d, err := link.Decode[link.Deliver](open)
	if err != nil {
		return delivery{}, err
	}
	got, total := delivery{seq: d.Seq}, 0
	for {
		p, err := c.Next()
		if err != nil {
			return delivery{}, err
		}
		if p.Type == link.TypeMessage {
			got.line, err = whole(c, p, d.Size)
			return got, err
		}
		change, err := c.Change(p)
		if err != nil {
			return delivery{}, err
		}
		total += len(change.Key) + len(change.Value)
		if total > link.MaxMessage {
			return delivery{}, link.ErrTooLarge
		}
		got.changes = append(got.changes, change)
	}
}

// deliver writes a message to the runtime. With a launcher that hands it on, that
// happens beside the event loop, which gets d on handed when it is done: the
// conversation may take the message only after an answer that this loop has to write.
func (s *session) deliver(ctx context.Context, c *link.Conn, open link.Piece, handed chan<- delivery, confirm func(uint64) error) error {
	d, err := s.readDelivery(c, open)
	if err != nil {
		return err
	}
	if s.handed {
		go func() {
			if s.hand(ctx, d.line[:len(d.line)-1]) { // without the end of a line
				d.free()
				handed <- d // has room: the backend sends no other one before
			}
		}()
		return nil
	}
	if err := s.write(d.line); err != nil {
		return err
	}
	d.free()
	return s.delivered(d, confirm)
}

// free gives a large message back. The runtime may go idle here, and nothing else
// would trigger a collection.
func (d *delivery) free() {
	large := len(d.line) > wholeLimit
	d.line = nil
	if large {
		debug.FreeOSMemory()
	}
}

func (s *session) delivered(d delivery, confirm func(uint64) error) error {
	if err := s.block.Apply(d.changes...); err != nil {
		return err
	}
	return confirm(d.seq)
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
