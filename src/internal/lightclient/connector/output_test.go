package connector

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/parf/ai-agent-bus/internal/lightclient/link"
)

type pipe struct {
	io.Reader
	io.Writer
}

func sized(size int) []byte {
	const line = `{"jsonrpc":"2.0","id":2,"result":""}`
	return []byte(strings.Replace(line, `""`, `"`+strings.Repeat("x", size-len(line))+`"`, 1))
}

func TestOnlyAnswersAbove64KiBAreStreamed(t *testing.T) {
	f := start(t, ownID, false)
	c := f.live()
	for _, size := range []int{65535, 65536, 65537} {
		f.send(another)
		c.expect(another)
		body := sized(size)
		check(t, c.Answer(json.RawMessage("2"), body))
		if size <= 65536 {
			f.want(string(body) + "\n")
		} else {
			f.want(string(body[:link.MaxPiece]))
			f.want(string(body[link.MaxPiece : 2*link.MaxPiece]))
			f.want(string(body[2*link.MaxPiece:]))
			f.want("\n")
		}
	}
}

// Send all but the last byte of the final piece, then lose the backend.
func (c *stub) cut(send func(*link.Conn) error) {
	c.t.Helper()
	var b bytes.Buffer
	check(c.t, send(link.New(&b, link.Backend)))
	_, err := c.socket.Write(b.Bytes()[:b.Len()-1])
	check(c.t, err)
	check(c.t, c.socket.Close())
}

func TestCutAnswerEndsBeforeTheErrorForItsID(t *testing.T) {
	f := start(t, ownID, false)
	c := f.live()
	f.send(call)
	c.expect(call)
	f.send(another)
	c.expect(another)
	body := sized(65537)
	c.cut(func(w *link.Conn) error { return w.Answer(json.RawMessage("2"), body) })
	f.want(string(body[:link.MaxPiece]))
	f.want(string(body[link.MaxPiece:65536]))
	f.want("\n")
	f.want(refused(another, "outcome unknown; check before repeating"))
	f.want(refused(call, "outcome unknown; check before repeating"))
	f.contains(unavailable)
	b, _ := f.accept()
	b.restore()
	f.handshake(b, true)
	f.send(another)
	b.expect(another)
	check(t, b.Answer(json.RawMessage("2"), []byte(reply)))
	f.want(reply + "\n")
}

func TestCutSmallAnswerLeavesNoFragment(t *testing.T) {
	f := start(t, ownID, false)
	c := f.live()
	f.send(another)
	c.expect(another)
	c.cut(func(w *link.Conn) error { return w.Answer(json.RawMessage("2"), sized(65536)) })
	f.want(refused(another, "outcome unknown; check before repeating"))
}

var change = link.Change{Key: "route", Value: []byte("return address")}

func channel() []byte {
	return []byte(`{"jsonrpc":"2.0","method":"notifications/claude/channel","params":{"content":"` + strings.Repeat("x", 95000) + `"}}`)
}

func TestDeliveryIsKeptAndConfirmedOnlyAfterTheWholeWrite(t *testing.T) {
	for _, mode := range []string{"complete", "short write", "cut"} {
		t.Run(mode, func(t *testing.T) {
			body := channel()
			var from, to bytes.Buffer
			check(t, link.New(&from, link.Backend).Deliver(7, []link.Change{change}, body))
			if mode == "cut" {
				from.Truncate(from.Len() - 1)
			}
			c := link.New(pipe{&from, &to}, link.Connector)
			p, err := c.Next()
			check(t, err)
			s := &session{}
			writes := 0
			s.out = writer(func(b []byte) (int, error) {
				writes++
				if to.Len() != 0 {
					t.Fatal("confirmation sent before writing to the runtime")
				}
				if _, ok := s.block.Get(change.Key); ok {
					t.Fatal("state committed before runtime write")
				}
				if !bytes.Equal(b, append(body, '\n')) {
					t.Fatal("partial delivery")
				}
				if mode == "short write" {
					return len(b) - 1, nil
				}
				return len(b), nil
			})
			err = s.deliver(t.Context(), c, p, nil, c.Confirm)
			value, ok := s.block.Get(change.Key)
			switch mode {
			case "complete":
				check(t, err)
				if writes != 1 || !bytes.Equal(value, change.Value) {
					t.Fatal("delivery or its state missing")
				}
				confirm, err := link.New(&to, link.Backend).Next()
				check(t, err)
				seq, err := link.Decode[link.Confirm](confirm)
				check(t, err)
				if confirm.Type != link.TypeConfirm || seq.Seq != 7 || to.Len() != 0 {
					t.Fatal("wanted one confirmation for delivery 7")
				}
			case "cut":
				if err == nil || ok || writes != 0 || to.Len() != 0 {
					t.Fatal("cut delivery reached runtime, state or confirmation")
				}
			case "short write":
				if !errors.Is(err, errOutput) || ok || writes != 1 || to.Len() != 0 {
					t.Fatal("incomplete write was accepted")
				}
			}
		})
	}
}
