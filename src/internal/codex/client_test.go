package codex

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/net/websocket"

	"github.com/parf/ai-agent-bus/internal/launcher"
)

func sessionOf(id string) launcher.Session { return launcher.Session{ID: id} }

// answering is a server whose words are the test's own.
func answering(t *testing.T, says func(ws *websocket.Conn, id int, method string)) string {
	t.Helper()
	socket := filepath.Join(t.TempDir(), "s")
	l, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	go http.Serve(l, websocket.Server{Handler: func(ws *websocket.Conn) {
		for d := json.NewDecoder(ws); ; {
			var m struct {
				ID     int
				Method string
			}
			if d.Decode(&m) != nil {
				return
			}
			says(ws, m.ID, m.Method)
		}
	}})
	return socket
}

func yes(id int) []byte {
	text, _ := json.Marshal(map[string]any{"id": id, "result": map[string]any{}})
	return text
}

// The limit is for one message: a connection may bring any number of them.
func TestLongMessages(t *testing.T) {
	defer func(was int) { messageMost = was }(messageMost)
	messageMost = 4096
	word := func(n int) []byte { return []byte(`{"method":"m","params":"` + strings.Repeat("x", n) + `"}`) }
	heard := make(chan int, 1000)
	socket := answering(t, func(ws *websocket.Conn, id int, method string) {
		switch method {
		case "many":
			for range 100 {
				ws.Write(word(1000))
			}
		case "long":
			ws.Write(word(20_000))
		}
		if id > 0 {
			ws.Write(yes(id))
		}
	})
	c, err := Dial(t.Context(), socket, func(_ string, params json.RawMessage) { heard <- len(params) })
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if err := c.ask(t.Context(), askWait, "many", nil, nil); err != nil || len(heard) != 100 {
		t.Fatalf("%v after %d of 100", err, len(heard))
	}
	if err := c.ask(t.Context(), askWait, "long", nil, nil); !errors.Is(err, errNoAnswer) {
		t.Fatalf("got %v", err)
	}
	select {
	case <-c.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("it goes on after a message that is too long")
	}
}

// A question of the server's is the person's: the first answer counts, so there is none from here.
func TestQuestionsAreLeftToThePerson(t *testing.T) {
	answers := make(chan string, 10)
	socket := answering(t, func(ws *websocket.Conn, id int, method string) {
		if method == "" {
			answers <- "an answer"
			return
		}
		if method == "go" {
			ws.Write([]byte(`{"id":7,"method":"item/tool/requestUserInput","params":{}}`))
			ws.Write([]byte(`{"id":"8","method":"mcpServer/elicitation/request","params":{"serverName":"agent-bus"}}`))
		}
		if id > 0 {
			ws.Write(yes(id))
		}
	})
	c, err := Dial(t.Context(), socket, func(method string, _ json.RawMessage) { answers <- method })
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	for range 2 { // the second one is behind whatever the first has led to
		err := c.ask(t.Context(), askWait, "go", nil, nil)
		if len(answers) != 0 {
			t.Fatalf("a question of the server's led to %q", <-answers)
		} else if err != nil {
			t.Fatal(err)
		}
	}
}

// late looks for an answer only when the connection has ended.
type late struct {
	context.Context
	end <-chan struct{}
}

func (l late) Done() <-chan struct{} { <-l.end; return nil }

func TestTheLastAnswerCounts(t *testing.T) {
	socket := answering(t, func(ws *websocket.Conn, id int, method string) {
		ws.Write(yes(id))
		if method == "x" {
			ws.Close()
		}
	})
	for range 20 { // it is a matter of chance
		c, err := Dial(t.Context(), socket, func(string, json.RawMessage) {})
		if err != nil {
			t.Fatal(err)
		}
		if err := c.ask(late{t.Context(), c.Done()}, askWait, "x", nil, nil); err != nil {
			t.Fatal(err)
		}
	}
}

func TestNoAnswer(t *testing.T) {
	socket := answering(t, func(ws *websocket.Conn, id int, method string) {
		if method == "initialize" {
			ws.Write(yes(id))
		}
	})
	c, err := Dial(t.Context(), socket, func(string, json.RawMessage) {})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if err := c.ask(t.Context(), 50*time.Millisecond, "x", nil, nil); !errors.Is(err, errNoAnswer) {
		t.Errorf("got %v", err)
	}
	c.Close()
	<-c.Done()
	if err := c.ask(t.Context(), askWait, "x", nil, nil); err == nil || errors.Is(err, errNoAnswer) {
		t.Errorf("not sent: %v", err)
	}
}
