package connector

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"fmt"
	"github.com/parf/ai-agent-bus/internal/lightclient/link"
)

// handsOn is a session whose launcher answers a message with status, as often as
// it is brought. got gets each one.
func handsOn(t *testing.T, status func(n int) int) (f *fixture, got chan string, log func() string) {
	t.Helper()
	got = make(chan string, 100)
	var n atomic.Int32
	launcher := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if r.Method != http.MethodPost || r.URL.Path != "/deliver" || r.URL.RawQuery != "" || r.Header.Get("Authorization") != "Bearer control-secret" {
			t.Error("asked for", r.Method, r.URL.Path)
		}
		got <- string(body)
		w.WriteHeader(status(int(n.Add(1))))
	}))
	t.Cleanup(launcher.Close)
	var mu sync.Mutex
	var said bytes.Buffer
	f = startWith(t, ownID, false, func(s *session) {
		env, err := json.Marshal(map[string]string{"AGENT_BUS_NAME": "#parent", "AGENT_BUS_TOKEN": token, "AGENT_BUS_RUNTIME": "codex", "AGENT_BUS_ADDR": "/fixture/bus",
			"AGENT_BUS_SESSION_ID": "bound", "AGENT_BUS_CONTROL_TOKEN": "control-secret", "AGENT_BUS_CONTROL_ADDR": launcher.URL})
		check(t, err)
		check(t, os.WriteFile(s.file, env, 0600))
		s.diagnostics = writer(func(p []byte) (int, error) { mu.Lock(); defer mu.Unlock(); return said.Write(p) })
	})
	return f, got, func() string { mu.Lock(); defer mu.Unlock(); return said.String() }
}

func gets(t *testing.T, got chan string, want string) {
	t.Helper()
	select {
	case m := <-got:
		if m != want {
			t.Fatalf("the launcher got %.100q", m)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the launcher got nothing")
	}
}

const mail = `{"message_id":"m1","from":"a","text":"from a"}`

// gate is something to wait for until open. A test opens it at its end at the
// latest: one that fails first must not leave the stand-in launcher waiting.
func gate() (wait <-chan struct{}, open func()) {
	c := make(chan struct{})
	return c, sync.OnceFunc(func() { close(c) })
}

// While the launcher has a message in hand, the session's tools go on: the
// conversation may wait for an answer of theirs before it takes the message.
func TestToolsAnswerWhileAMessageIsHandedOver(t *testing.T) {
	free, open := gate()
	f, got, _ := handsOn(t, func(int) int { <-free; return http.StatusNoContent })
	t.Cleanup(open)
	c := f.live()
	check(t, c.Deliver(1, []link.Change{change}, []byte(mail)))
	gets(t, got, mail)
	f.send(another)
	c.expect(another)
	check(t, c.Answer(json.RawMessage("2"), []byte(reply)))
	f.want(reply + "\n") // and nothing of the message
	open()
	seq, err := link.Decode[link.Confirm](c.next(link.TypeConfirm))
	check(t, err)
	if seq.Seq != 1 {
		t.Error("confirmed", seq.Seq)
	}
	check(t, c.socket.Close())
	b, _ := f.accept()
	b.restore(change)
}

// Without a yes the message is brought again, and is confirmed only once.
func TestAMessageIsBroughtUntilTheLauncherTakesIt(t *testing.T) {
	f, got, log := handsOn(t, func(n int) int {
		return map[int]int{1: http.StatusServiceUnavailable, 2: http.StatusInternalServerError}[n] + map[bool]int{true: http.StatusNoContent}[n > 2]
	})
	c := f.live()
	check(t, c.Deliver(1, nil, []byte(mail)))
	for range 3 {
		gets(t, got, mail)
	}
	c.next(link.TypeConfirm)
	if said := log(); strings.Count(said, "\n") != 2 || !strings.Contains(said, "status 503") || !strings.Contains(said, "status 500") || strings.Contains(said, "from a") || strings.Contains(said, "control-secret") {
		t.Errorf("the log says %q", said)
	}
}

// One that the launcher refuses for good does not stop the next.
func TestAMessageThatTheLauncherRefuses(t *testing.T) {
	for _, status := range []int{http.StatusBadRequest, http.StatusNotFound, http.StatusRequestEntityTooLarge} {
		f, got, log := handsOn(t, func(int) int { return status })
		c := f.live()
		for seq := range uint64(2) {
			check(t, c.Deliver(seq+1, nil, []byte(mail)))
			gets(t, got, mail)
			c.next(link.TypeConfirm)
		}
		if said := log(); strings.Count(said, fmt.Sprintf("the launcher refuses a message (status %d); it is dropped\n", status)) != 2 || strings.Contains(said, "from a") {
			t.Errorf("the log says %q", said)
		}
	}
}

// A backend that goes meanwhile still has the message, and the next one brings it.
func TestAMessageInHandWhenTheBackendGoes(t *testing.T) {
	free, open := gate()
	f, got, _ := handsOn(t, func(n int) int {
		if n == 1 {
			<-free
		}
		return http.StatusNoContent
	})
	t.Cleanup(open)
	c := f.live()
	check(t, c.Deliver(1, []link.Change{change}, []byte(mail)))
	gets(t, got, mail)
	check(t, c.socket.Close())
	b, _ := f.accept()
	open()      // only now: an answer before the connector sees the end counts, and is in its state
	b.restore() // nothing of it: nobody has said that it arrived
	f.handshake(b, true)
	check(t, b.Deliver(1, []link.Change{change}, []byte(mail)))
	gets(t, got, mail)
	b.next(link.TypeConfirm)
}

// The other order: the launcher has the message, and the backend goes in the middle of
// hearing so. The next one learns it from the state, or it would bring the message again.
func TestAMessageTakenAsTheBackendGoes(t *testing.T) {
	f, got, _ := handsOn(t, func(int) int { return http.StatusNoContent })
	c := f.live()
	check(t, c.Deliver(1, []link.Change{change}, []byte(mail)))
	gets(t, got, mail)
	_, err := io.ReadFull(c.socket, make([]byte, 1)) // of the confirm, never the whole
	check(t, err)
	check(t, c.socket.Close())
	b, _ := f.accept()
	b.restore(change)
	f.handshake(b, true)
}

// The launcher's credential goes to this machine alone.
func TestAMessageStaysOnThisMachine(t *testing.T) {
	for _, addr := range []string{"", "http://192.0.2.1:1", "https://127.0.0.1:1", "http://localhost:1", "::"} {
		file := t.TempDir() + "/s"
		env, _ := json.Marshal(map[string]string{"AGENT_BUS_NAME": "#parent", "AGENT_BUS_TOKEN": token, "AGENT_BUS_CONTROL_TOKEN": "control-secret", "AGENT_BUS_CONTROL_ADDR": addr})
		check(t, os.WriteFile(file, env, 0600))
		if status, err := (&session{file: file}).post(t.Context(), "/deliver", []byte(mail)); err == nil || status != 0 || !strings.Contains(err.Error(), "control address is not") {
			t.Errorf("%q: %d, %v", addr, status, err)
		}
	}
}
