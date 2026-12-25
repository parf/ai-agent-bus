package agy

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/parf/ai-agent-bus/internal/loopback"
	"github.com/parf/ai-agent-bus/internal/private"
)

// Bound is what a session's first turn tells the launcher: its conversation, and
// where agy's own server for it takes requests, on this machine.
type Bound struct {
	Conversation string
	server, key  string
}

// Format keeps the key out of every text.
func (b Bound) Format(f fmt.State, _ rune) { fmt.Fprintf(f, "agy(%s)", b.Conversation) }

type boundWire struct {
	Conversation string `json:"conversationId"`
	Server       string `json:"lsAddress"`
	Key          string `json:"csrfToken"`
}

var local = regexp.MustCompile(`^(?:localhost|127\.0\.0\.1):(\d{1,5})$`)

// ReadBound checks the body of a bind request. agy may write its address as
// localhost. That can be two listeners, and one of them another account's, so all
// that follows takes the one address whose listener is checked.
func ReadBound(body []byte) (Bound, error) {
	var w boundWire
	if err := json.Unmarshal(body, &w); err != nil {
		return Bound{}, errors.New("a bind request is one JSON object of texts")
	}
	if !conversation.MatchString(w.Conversation) {
		return Bound{}, errors.New("conversationId must be a UUID")
	}
	port := 0
	if m := local.FindStringSubmatch(w.Server); m != nil {
		port, _ = strconv.Atoi(m[1])
	}
	if port < 1 || port > 65535 {
		return Bound{}, errors.New("lsAddress must be a loopback host:port")
	}
	w.Key = strings.TrimSpace(w.Key)
	if w.Key == "" || strings.ContainsFunc(w.Key, func(r rune) bool { return r < ' ' || r > '~' }) { // it goes into a header
		return Bound{}, errors.New("csrfToken must be a non-empty string")
	}
	return Bound{w.Conversation, net.JoinHostPort("127.0.0.1", strconv.Itoa(port)), w.Key}, nil
}

// Bind is the command that the first turn runs. Only agy's own shell is told the
// server and its key, so it tells the launcher, which it finds in the session's
// file. It gives what the launcher answers.
func Bind(ctx context.Context, getenv func(string) string) (string, error) {
	control, err := launcherOf(getenv("AGENT_BUS_SESSION_FILE"))
	if err != nil {
		return "", err
	}
	body, err := json.Marshal(boundWire{getenv("ANTIGRAVITY_CONVERSATION_ID"), getenv("ANTIGRAVITY_LS_ADDRESS"), getenv("ANTIGRAVITY_CSRF_TOKEN")})
	if err != nil {
		return "", err
	}
	if _, err := ReadBound(body); err != nil {
		return "", fmt.Errorf("agy has not said which session this is: %w", err)
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, control.Addr+"/bind", bytes.NewReader(body))
	if err != nil {
		return "", errors.New("the launcher's address in the session file is wrong")
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+control.Key)
	status, said, err := ask(req, 4<<10)
	if err != nil {
		return "", fmt.Errorf("the launcher did not answer: %w", err)
	}
	if status != http.StatusOK {
		return "", fmt.Errorf("the launcher refused (%d): %s", status, said)
	}
	return said, nil
}

type launcherAt struct {
	Addr string `json:"AGENT_BUS_CONTROL_ADDR"`
	Key  string `json:"AGENT_BUS_CONTROL_TOKEN"`
}

// launcherOf reads how a session's launcher is reached, from a file that only
// this account can have written.
func launcherOf(file string) (at launcherAt, err error) {
	if file == "" {
		return at, errors.New("this is no ab-agy session: AGENT_BUS_SESSION_FILE is not set")
	}
	text, err := private.Read(file, 1<<20)
	if err != nil {
		return at, fmt.Errorf("the session file %s: %w", file, err)
	}
	if json.Unmarshal([]byte(text), &at) != nil || at.Addr == "" || at.Key == "" {
		return at, fmt.Errorf("%s does not say how its launcher is reached", file)
	}
	return at, nil
}

// ask sends a request to a program of this account on this machine and nowhere
// else. It gives at most limit bytes of the answer.
func ask(req *http.Request, limit int64) (status int, said string, err error) {
	resp, err := loopback.Client().Do(req)
	if err != nil {
		return 0, "", err
	}
	defer resp.Body.Close()
	text, err := io.ReadAll(io.LimitReader(resp.Body, limit))
	return resp.StatusCode, strings.TrimSpace(string(text)), err
}
