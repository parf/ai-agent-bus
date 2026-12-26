package link

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"
	"testing"
)

func pair() (*Conn, *Conn, *bytes.Buffer) {
	var b bytes.Buffer
	return New(&b, Backend), New(&b, Connector), &b
}

func next(t *testing.T, c *Conn) Piece {
	t.Helper()
	p, err := c.Next()
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestALargeMessageTravelsInBoundedPiecesWithAClearLast(t *testing.T) {
	var b bytes.Buffer
	wire := &b
	connector, backend := New(&b, Backend), New(&b, Connector) // the reader is the backend here
	for _, size := range []int{0, 1, MaxPiece, MaxPiece + 1, 1 << 20} {
		want := bytes.Repeat([]byte("x"), size)
		if err := backend.Message(want); err != nil {
			t.Fatal(err)
		}
		var got []byte
		for {
			p := next(t, connector)
			if p.Type != TypeMessage || p.Delivery != 0 || len(p.Data) > MaxPiece {
				t.Fatalf("%d bytes: piece %s of %d", size, p.Type, len(p.Data))
			}
			got = append(got, p.Data...)
			if p.Last {
				break
			}
		}
		if !bytes.Equal(got, want) || wire.Len() != 0 {
			t.Fatalf("%d bytes came as %d, %d left", size, len(got), wire.Len())
		}
	}
	// The same message collected, and one over the limit read past whole.
	_ = backend.Message(bytes.Repeat([]byte("y"), 100_000))
	if m, err := connector.Collect(next(t, connector), 100_000); err != nil || len(m) != 100_000 {
		t.Fatalf("collected %d: %v", len(m), err)
	}
	_ = backend.Message(bytes.Repeat([]byte("y"), 100_001))
	_ = backend.Message([]byte("after"))
	if _, err := connector.Collect(next(t, connector), 100_000); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("over the limit: %v", err)
	}
	if p := next(t, connector); string(p.Data) != "after" {
		t.Fatalf("after a message over the limit came %q", p.Data)
	}
}

func TestAnAnswerSaysWhoseItIsAndHowLongFirst(t *testing.T) {
	backend, connector, _ := pair()
	for _, id := range []string{"7", `"a\"b"`, "1e3"} {
		want := bytes.Repeat([]byte("r"), 1<<20)
		if err := backend.Answer(json.RawMessage(id), want); err != nil {
			t.Fatal(err)
		}
		a, err := Decode[Answer](next(t, connector))
		if err != nil || string(a.ID) != id || a.Size != len(want) {
			t.Fatalf("answer to %s of %d: %v", a.ID, a.Size, err)
		}
		if m, err := connector.Collect(next(t, connector), a.Size); err != nil || !bytes.Equal(m, want) {
			t.Fatalf("%d bytes: %v", len(m), err)
		}
	}
	if err := backend.Message(make([]byte, MaxPiece+1)); !errors.Is(err, ErrTooLarge) {
		t.Errorf("a notification over one piece: %v", err)
	}
	if err := backend.Answer(json.RawMessage("1"), make([]byte, MaxMessage+1)); !errors.Is(err, ErrTooLarge) {
		t.Errorf("an answer over the bound: %v", err)
	}
	if err := backend.Message([]byte("{}")); err != nil || next(t, connector).Type != TypeMessage {
		t.Errorf("what was refused left something on the wire: %v", err)
	}
}

type halfWriter struct{ n int }

func (w *halfWriter) Read([]byte) (int, error) { return 0, io.EOF }
func (w *halfWriter) Write(b []byte) (int, error) {
	if w.n++; w.n == 1 {
		return len(b) / 2, os.ErrDeadlineExceeded
	}
	return len(b), nil
}

func TestNothingFollowsHalfAPiece(t *testing.T) {
	w := &halfWriter{}
	c := New(w, Backend)
	if c.Message([]byte("{}")) == nil || c.Refused(Refused{Code: CodeReplaced}) == nil || w.n != 1 {
		t.Errorf("%d writes after one that failed half way", w.n-1)
	}
}

func TestAStreamedMessageIsOneFrame(t *testing.T) {
	var b bytes.Buffer
	connector, backend := New(&b, Connector), New(&b, Backend)
	s := connector.Stream()
	_, _ = s.Write([]byte(`{"id":`))
	_, _ = s.Write(bytes.Repeat([]byte("1"), MaxPiece+5))
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if err := connector.Signal(TypeQuiet); err != nil { // the writer is free again
		t.Fatal(err)
	}
	m, err := backend.Collect(next(t, backend), MaxMessage)
	if err != nil || len(m) != 6+MaxPiece+5 {
		t.Fatalf("%d bytes: %v", len(m), err)
	}
	if p := next(t, backend); p.Type != TypeQuiet {
		t.Fatalf("then %s", p.Type)
	}
	if _, err := s.Write([]byte("x")); !errors.Is(err, ErrProtocol) {
		t.Fatalf("a write after the end: %v", err)
	}
}

func TestADeliveryCarriesItsStateWithItsMessage(t *testing.T) {
	backend, connector, wire := pair()
	kept := bytes.Repeat([]byte("k"), MaxPiece*2)
	message := bytes.Repeat([]byte("m"), MaxPiece+1)
	if err := backend.Deliver(7, []Change{{Key: "route/1", Value: kept}, {Key: "route/0", Delete: true}}, message); err != nil {
		t.Fatal(err)
	}
	whole := bytes.Clone(wire.Bytes())
	if p := next(t, connector); p.Type != TypeDeliver || p.Delivery != 7 {
		t.Fatalf("opened with %s, delivery %d", p.Type, p.Delivery)
	} else if d, err := Decode[Deliver](p); err != nil || d.Size != len(message) {
		t.Fatalf("announced as %d bytes: %v", d.Size, err)
	}
	p := next(t, connector)
	set, err := connector.Change(p)
	if err != nil || p.Delivery != 7 || set.Key != "route/1" || !bytes.Equal(set.Value, kept) {
		t.Fatalf("change %q of %d bytes, delivery %d: %v", set.Key, len(set.Value), p.Delivery, err)
	}
	if gone, err := connector.Change(next(t, connector)); err != nil || !gone.Delete || gone.Key != "route/0" {
		t.Fatalf("removal %+v: %v", gone, err)
	}
	p = next(t, connector)
	if m, err := connector.Collect(p, MaxMessage); err != nil || p.Delivery != 7 || !bytes.Equal(m, message) {
		t.Fatalf("message of %d, delivery %d: %v", len(m), p.Delivery, err)
	}
	_ = backend.Message([]byte("{}"))
	if p := next(t, connector); p.Delivery != 0 {
		t.Fatal("a message after the delivery still counts as part of it")
	}
	// Cut anywhere before its last byte, a delivery never looks complete.
	for _, at := range []int{headerSize, headerSize + 9, len(whole) - len(message) - 2*headerSize, len(whole) - 1} {
		c := New(bytes.NewBuffer(bytes.Clone(whole[:at])), Connector)
		for {
			p, err := c.Next()
			if err == nil {
				if p.Type == TypeMessage && p.Last {
					t.Fatalf("cut at %d of %d, the message is whole", at, len(whole))
				}
				continue
			}
			if err != io.ErrUnexpectedEOF {
				t.Fatalf("cut at %d: %v", at, err)
			}
			break
		}
	}
}

func raw(t Type, flags byte, data string) []byte {
	b := []byte{byte(t), flags, 0, 0}
	b = binary.BigEndian.AppendUint32(b, uint32(len(data)))
	return append(b, data...)
}

func TestAReaderRefusesWhatTheProtocolDoesNotAllow(t *testing.T) {
	deliver, answer := raw(TypeDeliver, 1, `{"seq":1,"size":3}`), raw(TypeAnswer, 1, `{"id":1,"size":3}`)
	for name, c := range map[string]struct {
		side Side
		wire []byte
	}{
		"a backend's frame at the backend":     {Backend, raw(TypeDeliver, 1, `{"seq":1}`)},
		"a connector's frame at the connector": {Connector, raw(TypeConfirm, 1, `{"seq":1}`)},
		"an unknown type":                      {Backend, raw(99, 1, "")},
		"an unknown flag":                      {Backend, raw(TypeMessage, 3, "x")},
		"a reserved byte":                      {Backend, []byte{byte(TypeMessage), 1, 1, 0, 0, 0, 0, 0}},
		"a piece over the bound":               {Backend, []byte{byte(TypeMessage), 1, 0, 0, 0xff, 0xff, 0xff, 0xff}},
		"an empty piece that is not the last":  {Backend, raw(TypeMessage, 0, "")},
		"a control frame in pieces":            {Backend, raw(TypeAttach, 0, "{")},
		"a frame inside another":               {Backend, append(raw(TypeMessage, 0, "x"), raw(TypeConfirm, 1, `{"seq":1}`)...)},
		"a delivery without a number":          {Connector, raw(TypeDeliver, 1, `{}`)},
		"a delivery inside a delivery":         {Connector, append(bytes.Clone(deliver), deliver...)},
		"a message shorter than announced":     {Connector, append(bytes.Clone(deliver), raw(TypeMessage, 1, "ab")...)},
		"a message longer than announced":      {Connector, append(bytes.Clone(answer), raw(TypeMessage, 0, "abcd")...)},
		"state inside an answer":               {Connector, append(bytes.Clone(answer), raw(TypeState, 1, "\x01\x01k")...)},
		"an answer without an id":              {Connector, raw(TypeAnswer, 1, `{"size":3}`)},
		"a notification in pieces":             {Connector, raw(TypeMessage, 0, "x")},
		"a stop inside a delivery":             {Connector, append(bytes.Clone(deliver), raw(TypeStopping, 1, "")...)},
	} {
		r := New(bytes.NewBuffer(c.wire), c.side)
		var err error
		for err == nil {
			_, err = r.Next()
		}
		if !errors.Is(err, ErrProtocol) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestAnAttachKeepsItsTokenOutOfEveryPrint(t *testing.T) {
	const token, control, proof, route = "tok-3f9a", "ctl-77b1", "prf-15c2", "rte-5d20"
	var b bytes.Buffer
	want := Attach{Level: Level, Name: "#a@h", Token: NewSecret(token), Addr: "/run/bus", Fingerprint: "ab", Route: NewSecret(route), Dir: "/w", BigfileDir: "/b",
		Runtime: "claude", Attachment: "at", SessionID: "s", RuntimeID: "r", Description: "d", TabLabel: "l", ControlAddr: "c", Control: NewSecret(control), ResetProof: NewSecret(proof), TakeOver: true, SwitchesAccount: true}
	if err := New(&b, Connector).Attach(want); err != nil {
		t.Fatal(err)
	}
	got, err := DecodeAttach(next(t, New(&b, Backend)))
	if err != nil || got.Token.Reveal() != token || got.Control.Reveal() != control || got.ResetProof.Reveal() != proof || got.Route.Reveal() != route {
		t.Fatalf("attach came as %+v: %v", got, err)
	}
	got.Token, got.Control, got.ResetProof, got.Route = want.Token, want.Control, want.ResetProof, want.Route
	if got != want {
		t.Fatalf("attach came as %+v", got)
	}
	holder := struct{ a Attach }{want} // unexported: fmt can't call a method there
	var logged bytes.Buffer
	slog.New(slog.NewTextHandler(&logged, nil)).Info("x", "attach", want, "token", want.Token)
	slog.New(slog.NewJSONHandler(&logged, nil)).Info("x", "attach", want, "token", want.Token)
	j, _ := json.Marshal(want)
	_, bad := DecodeAttach(Piece{Type: TypeAttach, Data: []byte(`{"level":1,"token":"` + token + `","name":7}`)})
	for _, out := range []string{fmt.Sprintf("%v %+v %#v %s %x %q", want, want, want, want.Token, want.Token, want.Token),
		fmt.Sprintf("%v %+v %#v", holder, &holder, holder), logged.String(), string(j), bad.Error()} {
		if strings.Contains(out, token) || strings.Contains(out, control) || strings.Contains(out, fmt.Sprintf("%x", token)) {
			t.Errorf("a credential in %q", out)
		}
	}
}

func TestAnotherLevelIsToldWhatToRestart(t *testing.T) {
	// A later level's attach need not have this one's fields.
	a, err := DecodeAttach(Piece{Type: TypeAttach, Data: []byte(`{"level":9,"name":{"new":"form"}}`)})
	if err != nil || a.Level != 9 {
		t.Fatalf("%+v: %v", a, err)
	}
	if r := LevelRefusal(9); r.Code != CodeLevel || r.Code.Retry() || !strings.Contains(r.Text, "backend is older") {
		t.Errorf("a newer connector hears %+v", r)
	}
	if r := LevelRefusal(0); !strings.Contains(r.Text, "restart this session") {
		t.Errorf("an older connector hears %+v", r)
	}
	if _, err := DecodeAttach(Piece{Type: TypeAttach, Data: []byte(`{"name":"#a@h"}`)}); !errors.Is(err, ErrProtocol) {
		t.Errorf("an attach without a level: %v", err)
	}
}

func TestTheStateBlockIsBoundedAndKeepsItsOrder(t *testing.T) {
	var b Block
	set := func(k, v string) Change { return Change{Key: k, Value: []byte(v)} }
	keys := func() (s string) {
		for _, c := range b.Entries() {
			s += c.Key + "=" + string(c.Value) + " "
		}
		return
	}
	if err := b.Apply(set("a", "1"), set("b", "2"), set("c", "3"), set("a", "4"), Change{Key: "b", Delete: true}); err != nil || keys() != "c=3 a=4 " {
		t.Fatalf("%q: %v", keys(), err)
	}
	// One change too many refuses all of them.
	big := strings.Repeat("x", MaxState-4)
	if err := b.Apply(set("d", "5"), set("e", big)); !errors.Is(err, ErrState) || keys() != "c=3 a=4 " {
		t.Fatalf("over the bound: %d entries, %v", len(b.Entries()), err)
	}
	// Room made in the same step counts, and an entry replaces itself.
	if err := b.Apply(Change{Key: "c", Delete: true}, Change{Key: "a", Delete: true}, set("e", big), set("e", big)); err != nil {
		t.Fatal(err)
	}
	if err := b.Apply(Change{Key: "e", Delete: true}, Change{Key: "never", Delete: true}); err != nil || b.size != 0 || len(b.Entries()) != 0 {
		t.Fatalf("emptied to %d bytes: %v", b.size, err)
	}
	for i := range MaxEntries {
		if err := b.Apply(set(fmt.Sprint(i), "")); err != nil {
			t.Fatal(err)
		}
	}
	if err := b.Apply(set("more", "")); !errors.Is(err, ErrState) {
		t.Fatalf("entry %d: %v", MaxEntries+1, err)
	}
	for _, key := range []string{"", strings.Repeat("k", MaxKey+1)} {
		if err := b.Apply(set(key, "")); !errors.Is(err, ErrState) {
			t.Errorf("a key of %d bytes: %v", len(key), err)
		}
		if err := New(&bytes.Buffer{}, Backend).State(set(key, "")); err == nil {
			t.Errorf("sent a key of %d bytes", len(key))
		}
	}
}
