package upstream

import (
	"context"
	"crypto/tls"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"sync/atomic"
	"testing"
	"time"

	"github.com/parf/ai-agent-bus/internal/ports"
	"github.com/parf/ai-agent-bus/internal/tlsdir"
)

// h2 frame types and flags the replay fixture speaks (RFC 9113 §6).
const (
	frameData, frameHeaders, frameRST, frameSettings, framePing = 0, 1, 3, 4, 6
	flagEndStream, flagAck, flagEndHeaders                      = 0x1, 0x1, 0x4
	codeProtocol                                                = 0x1
	statusOK                                                    = 0x88 // HPACK static entry 8, ":status: 200"
)

// replayRemote is a bare h2 server on loopback TLS. Every GET, the probe
// and the answers' read alike, is answered 200 with an empty listing. The
// first POST is read whole and then its stream is failed with
// PROTOCOL_ERROR, which a transport holding the body would answer by
// sending it again; any later POST is taken. posts counts the POSTs read.
type replayRemote struct {
	addr, pin string
	posts     atomic.Int32
}

func newReplayRemote(t *testing.T) *replayRemote {
	t.Helper()
	pair, leaf := certificate(t)
	ln, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{Certificates: []tls.Certificate{pair}, NextProtos: []string{"h2"}})
	if err != nil {
		t.Fatal(err)
	}
	r := &replayRemote{addr: "https://" + ln.Addr().String(), pin: tlsdir.FingerprintDER(leaf.Raw)}
	done := make(chan struct{})
	t.Cleanup(func() {
		ln.Close()
		<-done
	})
	go func() {
		defer close(done)
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				go func() { <-done; c.Close() }()
				r.serve(c)
			}()
		}
	}()
	return r
}

func (r *replayRemote) serve(c net.Conn) {
	preface := make([]byte, 24)
	if _, err := io.ReadFull(c, preface); err != nil {
		return
	}
	write := func(kind, flags byte, stream uint32, payload []byte) {
		h := make([]byte, 9, 9+len(payload))
		h[0], h[1], h[2] = byte(len(payload)>>16), byte(len(payload)>>8), byte(len(payload))
		h[3], h[4] = kind, flags
		binary.BigEndian.PutUint32(h[5:], stream)
		_, _ = c.Write(append(h, payload...))
	}
	answer := func(stream uint32, body string) {
		write(frameHeaders, flagEndHeaders, stream, []byte{statusOK})
		write(frameData, flagEndStream, stream, []byte(body))
	}
	write(frameSettings, 0, 0, nil)
	posting := map[uint32]bool{}
	head := make([]byte, 9)
	for {
		if _, err := io.ReadFull(c, head); err != nil {
			return
		}
		size := int(head[0])<<16 | int(head[1])<<8 | int(head[2])
		kind, flags, stream := head[3], head[4], binary.BigEndian.Uint32(head[5:])&0x7fffffff
		payload := make([]byte, size)
		if _, err := io.ReadFull(c, payload); err != nil {
			return
		}
		switch {
		case kind == frameSettings && flags&flagAck == 0:
			write(frameSettings, flagAck, 0, nil)
		case kind == framePing && flags&flagAck == 0:
			write(framePing, flagAck, 0, payload)
		case kind == frameHeaders && flags&flagEndStream != 0:
			answer(stream, "[]")
		case kind == frameHeaders:
			posting[stream] = true
		case kind == frameData && flags&flagEndStream != 0 && posting[stream]:
			delete(posting, stream)
			if r.posts.Add(1) == 1 {
				code := make([]byte, 4)
				binary.BigEndian.PutUint32(code, codeProtocol)
				write(frameRST, 0, stream, code)
				continue
			}
			answer(stream, `{"message_id":"abc"}`)
		}
	}
}

// A message the remote may have read is never sent again: when its stream
// fails after the remote read it, the transport does not replay the body,
// and the caller hears the outcome is unknown, never that nothing was sent.
func TestAFailedStreamIsNeverSentAgain(t *testing.T) {
	r := newReplayRemote(t)
	u := New(fast(&journal{}, nil))
	defer u.Close()
	m := ports.Mount{Prefix: "g", Addr: r.addr, Pin: r.pin, Token: "tok", Gen: 1}
	u.Hold([]ports.Mount{m})
	eventually(t, "online", func() bool { return u.State("g") == ports.MountOnline })
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err := u.Forward(ctx, m, ports.Outbound{To: "#mail@r", Body: "x"}, func(id string) error {
		t.Errorf("accepted as %s after the stream failed", id)
		return nil
	})
	if !errors.Is(err, ports.ErrOutcomeUnknown) {
		t.Errorf("a forward whose stream failed after it was read: %v", err)
	}
	if n := r.posts.Load(); n != 1 {
		t.Errorf("the remote read %d POSTs, want the one", n)
	}
}
