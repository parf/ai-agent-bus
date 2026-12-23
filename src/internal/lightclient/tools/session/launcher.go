package session

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"time"

	"github.com/parf/ai-agent-bus/internal/lightclient/link"
)

// launcher is the control endpoint of the launcher that started this session,
// with the credential that launcher gave this session and no other.
type launcher struct {
	addr  string
	token link.Secret
}

func (t *tools) launcher() (launcher, bool) {
	a := t.s.Attach()
	return launcher{a.ControlAddr, a.Control}, a.ControlAddr != "" && a.Control.Reveal() != ""
}

func optional(key, value string) map[string]any {
	if value == "" {
		return map[string]any{}
	}
	return map[string]any{key: value}
}

const saidMost = 64 << 10

// post asks one thing of the launcher. It goes to this machine alone, by no
// proxy and through no redirect: it carries a credential.
func (l launcher) post(ctx context.Context, wait time.Duration, what string, body map[string]any) (said string, status int, err error) {
	u, err := url.Parse(l.addr)
	if err != nil || u.Scheme != "http" {
		return "", 0, errors.New("the launcher's control address is not an http one")
	}
	if ip := net.ParseIP(u.Hostname()); ip == nil || !ip.IsLoopback() {
		return "", 0, errors.New("the launcher's control address is not on this machine")
	}
	data, err := json.Marshal(body)
	if err != nil {
		return "", 0, err
	}
	ctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, u.JoinPath(what).String(), bytes.NewReader(data))
	if err != nil {
		return "", 0, err
	}
	r.Header.Set("Authorization", "Bearer "+l.token.Reveal())
	r.Header.Set("Content-Type", "application/json")
	client := http.Client{Transport: &http.Transport{DisableKeepAlives: true},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(r)
	if err != nil {
		return "", 0, err
	}
	defer resp.Body.Close()
	text, err := io.ReadAll(io.LimitReader(resp.Body, saidMost))
	return string(text), resp.StatusCode, err
}
