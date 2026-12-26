package link

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"
)

// Side is which end of the connection this is.
type Side uint8

const (
	Connector Side = iota
	Backend
)

// takes is what each side may be sent. Anything else is a protocol error.
var takes = map[Side]map[Type]bool{
	Backend: {TypeAttach: true, TypeState: true, TypeRestored: true, TypeMessage: true,
		TypeConfirm: true, TypeQuiet: true, TypeDetach: true},
	Connector: {TypeAttached: true, TypeRefused: true, TypeState: true, TypeMessage: true,
		TypeDeliver: true, TypeAnswer: true, TypeStopping: true, TypeBye: true},
}

var (
	ErrProtocol = errors.New("link protocol")
	ErrTooLarge = errors.New("link message too large")
)

// A piece's header: type, flags, two zero bytes, and the length of what follows.
const (
	headerSize = 8
	flagLast   = 1
)

// Piece is one piece of a frame. Data is valid until the next call of Next.
type Piece struct {
	Type Type
	Last bool
	// Delivery is the Seq of the delivery this piece belongs to, or 0. The
	// delivery is whole with the last piece of its Message.
	Delivery uint64
	Data     []byte
}

// Conn reads and writes frames. One goroutine reads; any number write.
type Conn struct {
	side Side
	rw   io.ReadWriter

	head     [headerSize]byte
	buf      []byte
	open     Type // the frame whose last piece has not come, or 0
	delivery uint64
	opened   Type  // the Deliver or Answer whose message is not whole yet, or 0
	broken   error // the first failed write; under write
	left     int   // what is still to come of that message

	write sync.Mutex
	out   []byte
}

func New(rw io.ReadWriter, side Side) *Conn { return &Conn{side: side, rw: rw} }

// Next is the next piece. io.EOF means the peer closed between frames and
// outside a delivery or an answer; a close anywhere else is
// io.ErrUnexpectedEOF.
func (c *Conn) Next() (Piece, error) {
	if _, err := io.ReadFull(c.rw, c.head[:]); err != nil {
		if err == io.EOF && (c.open != 0 || c.opened != 0) {
			err = io.ErrUnexpectedEOF
		}
		return Piece{}, err
	}
	t, flags, n := Type(c.head[0]), c.head[1], binary.BigEndian.Uint32(c.head[4:])
	last := flags == flagLast
	switch {
	case flags&^flagLast != 0 || c.head[2] != 0 || c.head[3] != 0:
		return Piece{}, fmt.Errorf("%w: malformed header", ErrProtocol)
	case !takes[c.side][t]:
		return Piece{}, fmt.Errorf("%w: unexpected %s", ErrProtocol, t)
	case n > MaxPiece:
		return Piece{}, fmt.Errorf("%w: a piece of %d bytes", ErrProtocol, n)
	case !last && (n == 0 || !t.long()):
		return Piece{}, fmt.Errorf("%w: an unfinished %s", ErrProtocol, t)
	case c.open != 0 && t != c.open:
		return Piece{}, fmt.Errorf("%w: %s inside %s", ErrProtocol, t, c.open)
	case c.opened != 0 && t != TypeMessage && !(c.opened == TypeDeliver && t == TypeState):
		return Piece{}, fmt.Errorf("%w: %s inside a %s", ErrProtocol, t, c.opened)
	case c.opened != 0 && t == TypeMessage && (int(n) > c.left || last && int(n) != c.left):
		return Piece{}, fmt.Errorf("%w: a message of another size than its %s says", ErrProtocol, c.opened)
	case c.side == Connector && c.opened == 0 && t == TypeMessage && !last:
		return Piece{}, fmt.Errorf("%w: a notification in pieces", ErrProtocol)
	}
	if cap(c.buf) < int(n) {
		c.buf = make([]byte, n, max(int(n), 4<<10))
	}
	c.buf = c.buf[:n]
	if _, err := io.ReadFull(c.rw, c.buf); err != nil {
		if err == io.EOF {
			err = io.ErrUnexpectedEOF
		}
		return Piece{}, err
	}
	if t == TypeDeliver {
		var d Deliver
		if err := json.Unmarshal(c.buf, &d); err != nil || d.Seq == 0 || d.Size < 0 || d.Size > MaxMessage {
			return Piece{}, fmt.Errorf("%w: malformed deliver", ErrProtocol)
		}
		c.opened, c.delivery, c.left = t, d.Seq, d.Size
	}
	if t == TypeAnswer {
		var a Answer
		if err := json.Unmarshal(c.buf, &a); err != nil || len(a.ID) == 0 || a.Size < 0 || a.Size > MaxMessage {
			return Piece{}, fmt.Errorf("%w: malformed answer", ErrProtocol)
		}
		c.opened, c.left = t, a.Size
	}
	if t == TypeMessage && c.opened != 0 {
		c.left -= int(n)
	}
	p := Piece{Type: t, Last: last, Delivery: c.delivery, Data: c.buf}
	c.open = 0
	if !last {
		c.open = t
	} else if t == TypeMessage {
		c.opened, c.delivery = 0, 0
	}
	return p, nil
}

// Collect reads the rest of a frame whose first piece is p and returns the
// whole of it. Past limit it still reads to the frame's end, keeps nothing and
// answers ErrTooLarge, so the connection stays usable.
func (c *Conn) Collect(p Piece, limit int) ([]byte, error) {
	var whole []byte
	size := 0
	for {
		if size += len(p.Data); size <= limit {
			whole = append(whole, p.Data...)
		} else {
			whole = nil
		}
		if p.Last {
			break
		}
		var err error
		if p, err = c.Next(); err != nil {
			return nil, err
		}
	}
	if size > limit {
		return nil, fmt.Errorf("%w: %d bytes; at most %d", ErrTooLarge, size, limit)
	}
	return whole, nil
}

// Change reads the state change whose first piece is p.
func (c *Conn) Change(p Piece) (Change, error) {
	b, err := c.Collect(p, 2+MaxKey+MaxState)
	if err != nil {
		return Change{}, err
	}
	return decodeChange(b)
}

// Decode reads a control frame's value. A malformed one is reported without
// its bytes, which may hold a credential.
func Decode[T Attached | Refused | Confirm | Deliver | Answer](p Piece) (T, error) {
	var v T
	if json.Unmarshal(p.Data, &v) != nil {
		return v, fmt.Errorf("%w: malformed %s", ErrProtocol, p.Type)
	}
	return v, nil
}

// DecodeAttach reads the level first: a frame of another level need not have
// this one's fields, and only Level is then set.
func DecodeAttach(p Piece) (Attach, error) {
	var l struct {
		Level int `json:"level"`
	}
	if json.Unmarshal(p.Data, &l) != nil || l.Level < 1 {
		return Attach{}, fmt.Errorf("%w: malformed attach", ErrProtocol)
	}
	if l.Level != Level {
		return Attach{Level: l.Level}, nil
	}
	var w attachWire
	if json.Unmarshal(p.Data, &w) != nil {
		return Attach{}, fmt.Errorf("%w: malformed attach", ErrProtocol)
	}
	return Attach{w.Level, w.Name, NewSecret(w.Token), w.Addr, w.Fingerprint, NewSecret(w.Route), w.Dir, w.BigfileDir, w.Runtime,
		w.Attachment, w.SessionID, w.RuntimeID, w.Description, w.TabLabel, w.ControlAddr, NewSecret(w.Control), NewSecret(w.ResetProof), w.TakeOver, w.SwitchesAccount}, nil
}

// frame writes one frame. The caller holds c.write.
func (c *Conn) frame(t Type, data []byte) error {
	for {
		n := min(len(data), MaxPiece)
		if err := c.piece(t, data[:n], n == len(data)); err != nil {
			return err
		}
		if data = data[n:]; len(data) == 0 {
			return nil
		}
	}
}

func (c *Conn) piece(t Type, data []byte, last bool) error {
	var flags byte
	if last {
		flags = flagLast
	}
	c.out = append(c.out[:0], byte(t), flags, 0, 0)
	c.out = binary.BigEndian.AppendUint32(c.out, uint32(len(data)))
	c.out = append(c.out, data...)
	if c.broken != nil { // what follows half a piece would be read as its rest
		return c.broken
	}
	_, c.broken = c.rw.Write(c.out)
	return c.broken
}

func (c *Conn) control(t Type, v any) error {
	var data []byte
	if v != nil {
		var err error
		if data, err = json.Marshal(v); err != nil {
			return err
		}
	}
	if len(data) > MaxPiece {
		return fmt.Errorf("%w: %s of %d bytes", ErrTooLarge, t, len(data))
	}
	c.write.Lock()
	defer c.write.Unlock()
	return c.frame(t, data)
}

func (c *Conn) Attach(a Attach) error {
	return c.control(TypeAttach, attachWire{a.Level, a.Name, a.Token.Reveal(), a.Addr, a.Fingerprint, a.Route.Reveal(), a.Dir, a.BigfileDir,
		a.Runtime, a.Attachment, a.SessionID, a.RuntimeID, a.Description, a.TabLabel, a.ControlAddr, a.Control.Reveal(), a.ResetProof.Reveal(), a.TakeOver, a.SwitchesAccount})
}
func (c *Conn) Attached(a Attached) error { return c.control(TypeAttached, a) }
func (c *Conn) Refused(r Refused) error   { return c.control(TypeRefused, r) }
func (c *Conn) Confirm(seq uint64) error  { return c.control(TypeConfirm, Confirm{seq}) }

// Signal sends a frame that says all it has to by its type.
func (c *Conn) Signal(t Type) error {
	switch t {
	case TypeRestored, TypeStopping, TypeQuiet, TypeBye, TypeDetach:
		return c.control(t, nil)
	}
	return fmt.Errorf("%w: %s is not a signal", ErrProtocol, t)
}

// State sends one change outside a delivery.
func (c *Conn) State(ch Change) error {
	b, err := ch.encode()
	if err != nil {
		return err
	}
	c.write.Lock()
	defer c.write.Unlock()
	return c.frame(TypeState, b)
}

// Message sends one whole JSON-RPC message. A backend's is a notification of at
// most MaxPiece bytes: its answers go through Answer, inbox messages through
// Deliver.
func (c *Conn) Message(m []byte) error {
	if c.side == Backend && len(m) > MaxPiece {
		return fmt.Errorf("%w: a notification of %d bytes; at most %d", ErrTooLarge, len(m), MaxPiece)
	}
	c.write.Lock()
	defer c.write.Unlock()
	return c.frame(TypeMessage, m)
}

// Answer sends the answer to the request with this id.
func (c *Conn) Answer(id json.RawMessage, m []byte) error { return c.AnswerConfirmed(id, 0, m) }

// AnswerConfirmed is Answer with a Seq to confirm, unless that is 0.
func (c *Conn) AnswerConfirmed(id json.RawMessage, seq uint64, m []byte) error {
	open, err := json.Marshal(Answer{id, len(m), seq})
	if err != nil {
		return err
	}
	if len(open) > MaxPiece || len(m) > MaxMessage {
		return fmt.Errorf("%w: an answer of %d bytes to an id of %d", ErrTooLarge, len(m), len(id))
	}
	c.write.Lock()
	defer c.write.Unlock()
	if err := c.frame(TypeAnswer, open); err != nil {
		return err
	}
	return c.frame(TypeMessage, m)
}

// Deliver sends a message to the runtime with the state it changes, as one
// delivery.
func (c *Conn) Deliver(seq uint64, changes []Change, m []byte) error {
	if seq == 0 {
		return fmt.Errorf("%w: a delivery is numbered from 1", ErrProtocol)
	}
	if len(m) > MaxMessage {
		return fmt.Errorf("%w: a delivery of %d bytes", ErrTooLarge, len(m))
	}
	encoded := make([][]byte, len(changes))
	for i, ch := range changes {
		var err error
		if encoded[i], err = ch.encode(); err != nil {
			return err
		}
	}
	open, err := json.Marshal(Deliver{seq, len(m)})
	if err != nil {
		return err
	}
	c.write.Lock()
	defer c.write.Unlock()
	if err := c.frame(TypeDeliver, open); err != nil {
		return err
	}
	for _, b := range encoded {
		if err := c.frame(TypeState, b); err != nil {
			return err
		}
	}
	return c.frame(TypeMessage, m)
}

// Stream sends one message as it is read: Write its bytes, then Close. Every
// other writer waits until then.
func (c *Conn) Stream() *Stream {
	c.write.Lock()
	return &Stream{c: c}
}

type Stream struct {
	c    *Conn
	err  error
	done bool
}

func (s *Stream) Write(b []byte) (int, error) {
	if s.done {
		return 0, fmt.Errorf("%w: write after the message's end", ErrProtocol)
	}
	sent := 0
	for sent < len(b) && s.err == nil {
		n := min(len(b)-sent, MaxPiece)
		if s.err = s.c.piece(TypeMessage, b[sent:sent+n], false); s.err == nil {
			sent += n
		}
	}
	return sent, s.err
}

// Close marks the message's end.
func (s *Stream) Close() error {
	if s.done {
		return s.err
	}
	s.done = true
	defer s.c.write.Unlock()
	if s.err == nil {
		s.err = s.c.piece(TypeMessage, nil, true)
	}
	return s.err
}
