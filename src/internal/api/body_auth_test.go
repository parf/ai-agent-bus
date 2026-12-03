package api

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/parf/ai-agent-bus/internal/protocol"
)

type countedBody struct {
	io.Reader
	read int
}

func (b *countedBody) Read(p []byte) (int, error) {
	n, err := b.Reader.Read(p)
	b.read += n
	return n, err
}
func (b *countedBody) Close() error { return nil }

func TestUnauthenticatedBodyIsNotBuffered(t *testing.T) {
	s, _, _ := journalFixture(t)
	body := &countedBody{Reader: strings.NewReader(strings.Repeat("x", 4<<20))}
	req := httptest.NewRequest("POST", "/send", nil)
	req.Body = body
	req.ContentLength = 4 << 20
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated POST: %d", w.Code)
	}
	if body.read > 4096 {
		t.Fatalf("unauthenticated POST consumed %d body bytes", body.read)
	}
}

func TestAuthenticatedBodyUsesTheHandlerLimit(t *testing.T) {
	s, tok, _ := journalFixture(t)
	body := &countedBody{Reader: strings.NewReader(strings.Repeat(" ", 4<<20))}
	req := httptest.NewRequest("POST", "/send", nil)
	req.Body = body
	req.ContentLength = -1
	req.Header.Set(HeaderToken, tok("alice@h"))
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest || body.read > 1<<20+1 || body.read < 1<<20 {
		t.Fatalf("handler limit: status %d, read %d", w.Code, body.read)
	}
	checkBodySizeRefusal(t, w.Body.String(), "JSON request body is at least 1048577 bytes; limit is 1048576 bytes")
}

func TestJSONRequestBodySizeBoundary(t *testing.T) {
	s, tok, _ := journalFixture(t)
	if _, err := s.bus.Register(protocol.Record{Name: "#size@h", Kind: protocol.KindAgent,
		Owner: "alice@h"}); err != nil {
		t.Fatal(err)
	}
	const max = 1 << 20
	const prefix, suffix = `{"to":"#size@h","body":"`, `"}`
	room := max - len(prefix) - len(suffix)
	escaped := strings.Repeat(`\u003c`, room/6) + strings.Repeat("x", room%6)
	for _, tc := range []struct {
		name, payload string
		status        int
	}{
		{"at limit", prefix + escaped + suffix, http.StatusOK},
		{"over limit", prefix + escaped + "x" + suffix, http.StatusBadRequest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			code, out := send(s, tok("alice@h"), "POST", "/send", tc.payload, "")
			if code != tc.status {
				t.Fatalf("JSON request of %d bytes got status %d, want %d: %s", len(tc.payload), code, tc.status, out[:min(len(out), 160)])
			}
			if tc.status == http.StatusBadRequest {
				checkBodySizeRefusal(t, out, "JSON request body is 1048577 bytes; limit is 1048576 bytes")
			}
		})
	}
}

func checkBodySizeRefusal(t *testing.T, out, want string) {
	t.Helper()
	var refusal struct{ Error, Kind string }
	if err := json.Unmarshal([]byte(out), &refusal); err != nil || refusal.Kind != "malformed" || refusal.Error != want {
		t.Fatalf("body size refusal: %s, want malformed with %q, decode error %v", out, want, err)
	}
}

type timedOutBody struct{}

func (timedOutBody) Read([]byte) (int, error) { return 0, os.ErrDeadlineExceeded }
func (timedOutBody) Close() error             { return nil }
func TestJSONBodyTimeoutIs408(t *testing.T) {
	s, _, _ := journalFixture(t)
	for _, read := range []func(http.ResponseWriter, *http.Request, any) bool{s.read, s.readStrict} {
		req := httptest.NewRequest("POST", "/x", nil)
		req.Body = timedOutBody{}
		w := httptest.NewRecorder()
		var body any
		if read(w, req, &body) || w.Code != http.StatusRequestTimeout {
			t.Fatalf("timeout: %d %s", w.Code, w.Body.String())
		}
	}
}
