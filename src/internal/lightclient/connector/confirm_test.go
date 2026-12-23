package connector

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/parf/ai-agent-bus/internal/lightclient/link"
)

func TestConfirmOnlyAfterWritingTheAnswer(t *testing.T) {
	for _, size := range []int{1024, 65537} {
		for _, how := range []string{"complete", "short", "cut", "unsequenced"} {
			t.Run(strconv.Itoa(size)+"/"+how, func(t *testing.T) {
				var from, to bytes.Buffer
				seq := uint64(31)
				if how == "unsequenced" {
					seq = 0
				}
				body := sized(size)
				check(t, link.New(&from, link.Backend).AnswerConfirmed(json.RawMessage("2"), seq, body))
				if how == "cut" {
					from.Truncate(from.Len() - 1)
				}
				wire := link.New(pipe{&from, &to}, link.Connector)
				p, err := wire.Next()
				check(t, err)
				answer, err := link.Decode[link.Answer](p)
				check(t, err)
				var written bytes.Buffer
				s := session{pending: map[string]bool{"2": true}, out: writer(func(b []byte) (int, error) {
					if to.Len() != 0 {
						t.Fatal("confirmed before completing stdout")
					}
					if how == "short" {
						return len(b) - 1, nil
					}
					return written.Write(b)
				})}
				err = s.answer(wire, answer, wire.Confirm)
				switch how {
				case "short", "cut":
					if err == nil || to.Len() != 0 {
						t.Fatalf("incomplete answer: %v, %d bytes sent", err, to.Len())
					}
				default:
					check(t, err)
					if !bytes.Equal(written.Bytes(), append(body, '\n')) {
						t.Fatal("answer incomplete")
					}
					if seq != 0 {
						p, err := link.New(&to, link.Backend).Next()
						check(t, err)
						got, err := link.Decode[link.Confirm](p)
						check(t, err)
						if p.Type != link.TypeConfirm || got.Seq != seq {
							t.Fatal("wrong confirmation")
						}
					}
					if to.Len() != 0 {
						t.Fatal("extra confirmation")
					}
				}
			})
		}
	}
}

func (c *stub) confirmed(seq uint64) {
	c.t.Helper()
	got, err := link.Decode[link.Confirm](c.next(link.TypeConfirm))
	check(c.t, err)
	if got.Seq != seq {
		c.t.Fatalf("confirmed %d, wanted %d", got.Seq, seq)
	}
}

const cancelSecond = `{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":2}}`

func TestQuietAllowsCancellationsAndDistinctConfirmations(t *testing.T) {
	f := start(t, ownID, false)
	c := f.live()
	f.send(another)
	c.expect(another)
	f.send(call)
	c.expect(call)
	check(t, c.Signal(link.TypeStopping))
	c.next(link.TypeQuiet)
	f.send(cancelSecond)
	c.expect(cancelSecond)
	check(t, c.AnswerConfirmed(json.RawMessage("2"), 9, []byte(reply)))
	check(t, c.Deliver(10, nil, channel()))
	f.want(string(channel()) + "\n")
	c.confirmed(10)
	const result = `{"jsonrpc":"2.0","id":"a","result":true}`
	check(t, c.AnswerConfirmed(json.RawMessage(`"a"`), 11, []byte(result)))
	f.want(result + "\n")
	c.confirmed(11)
	check(t, c.Signal(link.TypeBye))
	b, _ := f.accept()
	b.restore()
	f.handshake(b, true)
}

func TestCancellationDuringAnAnswer(t *testing.T) {
	for _, size := range []int{40000, 65537} {
		t.Run(strconv.Itoa(size), func(t *testing.T) {
			f := start(t, ownID, false)
			c := f.live()
			f.send(another)
			c.expect(another)
			var buf bytes.Buffer
			body := sized(size)
			check(t, link.New(&buf, link.Backend).AnswerConfirmed(json.RawMessage("2"), 8, body))
			// The connector is waiting for the last piece. A short answer has
			// written nothing yet. A streamed one has already started.
			prefix := buf.Next(buf.Len() - 1)
			_, err := c.socket.Write(prefix)
			check(t, err)
			if size > wholeLimit {
				f.want(string(body[:link.MaxPiece]))
				f.want(string(body[link.MaxPiece : 2*link.MaxPiece]))
			}
			f.send(cancelSecond)
			for end := time.Now().Add(time.Second); f.session.cancelling.Load() == nil; {
				if time.Now().After(end) {
					t.Fatal("input did not observe cancellation")
				}
				time.Sleep(time.Millisecond)
			}
			_, err = c.socket.Write(buf.Bytes())
			check(t, err)
			if size > wholeLimit {
				f.want(string(body[2*link.MaxPiece:]))
				f.want("\n")
				c.confirmed(8)
			}
			c.expect(cancelSecond)
			check(t, c.Message([]byte(`{"method":"next"}`)))
			f.want("{\"method\":\"next\"}\n")
		})
	}
}

func TestAddressDiscoveryIsFreshAndAFileAddressWins(t *testing.T) {
	var calls atomic.Int32
	f := startWith(t, ownID, false, func(s *session) {
		check(t, os.WriteFile(s.file, []byte(`{"AGENT_BUS_NAME":"#parent","AGENT_BUS_TOKEN":"fixture-credential"}`), 0600))
		s.searched = "$XDG_RUNTIME_DIR/agent-bus/bus.sock"
		s.discover = func() (string, error) {
			switch calls.Add(1) {
			case 1:
				return "/one", nil
			case 2:
				return "", errors.New(token)
			default:
				return "/two", nil
			}
		}
	})
	c, a := f.accept()
	if a.Addr != "/one" {
		t.Fatal("initial address")
	}
	c.restore()
	f.handshake(c, false)
	check(t, c.socket.Close())
	f.contains(unavailable)
	select {
	case socket := <-f.backend:
		defer socket.Close()
		// net.Pipe can already be closed before this end sets its deadline.
		if err := socket.SetReadDeadline(time.Now().Add(time.Second)); errors.Is(err, io.ErrClosedPipe) {
			break
		} else if err != nil {
			t.Fatal(err)
		}
		if _, err := socket.Read(make([]byte, 1)); !errors.Is(err, io.EOF) {
			t.Fatal("sent an attach without an address")
		}
	case <-time.After(time.Second):
		t.Fatal("missing discovery attempt")
	}
	f.send(call)
	if got := f.read(); !strings.Contains(got, "no agent-bus address found in $XDG_RUNTIME_DIR/agent-bus/bus.sock;") || strings.Contains(got, token) {
		t.Fatal("missing or unsafe discovery advice")
	}
	b, a := f.accept()
	if a.Addr != "/two" {
		t.Fatal("discovery not repeated")
	}
	b.restore()
	f.handshake(b, true)
	snapshot(t, f.file, "#parent", token, false)
	check(t, b.socket.Close())
	_, a = f.accept()
	if a.Addr != "/fixture/bus" || calls.Load() != 3 {
		t.Fatal("did not prefer file address")
	}
}
