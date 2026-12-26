package stores

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/parf/ai-agent-bus/internal/busclient"
	"github.com/parf/ai-agent-bus/internal/lightclient/mcp"
	"github.com/parf/ai-agent-bus/internal/protocol"
	"github.com/parf/ai-agent-bus/internal/version"
)

const (
	serviceWait = 60 * time.Second // for one read, its handshake included
	serviceMost = 16 << 20
)

var authorization = regexp.MustCompile(`(?m)^MCP_AUTHORIZATION=(.*)$`)

// fromService forwards a read to an MCP server, with the Service's own secret
// as its Authorization header. The secret is its Owner's and Maintainers' to
// read, so a reader who may not read it is refused rather than sent on without
// it. A Service with no secret is reached as it is
// (docs/constitution.md#-private-values).
func (r Resources) fromService(ctx context.Context, name, uri string) (answer, error) {
	services, err := r.bus.Records(ctx, protocol.KindService, "")
	if err != nil {
		return nil, err
	}
	i := slices.IndexFunc(services, func(s protocol.Record) bool { return s.Name == name })
	if i < 0 || !strings.EqualFold(services[i].Proto, "mcp") || services[i].Addr == "" {
		return nil, refused(uri, "%s is not an mcp service this caller may reach", name)
	}
	secret, err := r.bus.Secret(ctx, name)
	var no *busclient.Refusal
	switch {
	case errors.As(err, &no) && no.Status == http.StatusForbidden:
		return nil, refused(uri, "reading through %s needs its credential, which only its Owner and Maintainers read", name)
	case errors.As(err, &no) && no.Status == http.StatusNotFound:
	case err != nil: // whether it has one is unknown: it is not reached without it
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, serviceWait)
	defer cancel()
	client, done, err := web(r.route)
	if err != nil {
		return nil, err
	}
	defer done()
	client.CheckRedirect = withinOrigin
	up := &upstream{http: client, addr: services[i].Addr}
	if m := authorization.FindStringSubmatch(secret); m != nil {
		up.auth = strings.TrimRight(m[1], "\r")
	}
	return up.read(ctx, uri)
}

const hopsMost = 5

// withinOrigin follows a redirect that sends the same message to another path
// of the same server. The secret is for that server alone: Go by itself would
// send it on to another port or scheme of the host, and to a name under it.
func withinOrigin(next *http.Request, before []*http.Request) error {
	first := before[0]
	if len(before) > hopsMost || next.Method != first.Method || origin(next.URL) != origin(first.URL) {
		return http.ErrUseLastResponse
	}
	return nil
}

func origin(u *url.URL) string {
	port := u.Port()
	if port == "" {
		port = map[string]string{"http": "80", "https": "443"}[u.Scheme]
	}
	return u.Scheme + "://" + net.JoinHostPort(strings.ToLower(u.Hostname()), port)
}

// upstream is an MCP server reached over streamable HTTP, for one read.
type upstream struct {
	http                         *http.Client
	addr, auth, session, version string
}

func (u *upstream) read(ctx context.Context, uri string) (answer, error) {
	var hello struct {
		Version string `json:"protocolVersion"`
	}
	raw, err := u.ask(ctx, 0, "initialize", map[string]any{"protocolVersion": mcp.Latest, "capabilities": struct{}{},
		"clientInfo": map[string]string{"name": "agent-bus", "version": version.String}})
	if err != nil {
		return nil, err
	}
	if json.Unmarshal(raw, &hello) != nil || !mcp.Speaks(hello.Version) {
		return nil, fmt.Errorf("its protocol version %.40q is not supported", hello.Version)
	}
	u.version = hello.Version
	if _, err := u.post(ctx, nil, "notifications/initialized", nil); err != nil {
		return nil, err
	}
	if raw, err = u.ask(ctx, 1, "resources/read", map[string]string{"uri": uri}); err != nil {
		return nil, err
	}
	var got answer
	if err := json.Unmarshal(raw, &got); err != nil || got == nil {
		return nil, errors.New("its answer is no resource")
	}
	return got, nil
}

type reply struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Result json.RawMessage `json:"result"`
	Error  *struct {
		Code    int             `json:"code"`
		Message string          `json:"message"`
		Data    json.RawMessage `json:"data"`
	} `json:"error"`
}

func (u *upstream) ask(ctx context.Context, id int, method string, params any) (json.RawMessage, error) {
	r, err := u.post(ctx, &id, method, params)
	switch {
	case err != nil:
		return nil, err
	case r.Error != nil:
		var data any
		if r.Error.Data != nil {
			data = r.Error.Data
		}
		return nil, refusal(r.Error.Code, r.Error.Message, data)
	}
	return r.Result, nil
}

// post sends one message, and with an id waits for its answer, which comes as
// JSON or as an event stream.
func (u *upstream) post(ctx context.Context, id *int, method string, params any) (*reply, error) {
	message := map[string]any{"jsonrpc": "2.0", "method": method}
	if id != nil {
		message["id"] = *id
	}
	if params != nil {
		message["params"] = params
	}
	data, err := json.Marshal(message)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, "POST", u.addr, bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	for k, v := range map[string]string{"Content-Type": "application/json", "Accept": "application/json, text/event-stream",
		"Authorization": u.auth, "Mcp-Session-Id": u.session, "Mcp-Protocol-Version": u.version} {
		if v != "" {
			req.Header.Set(k, v)
		}
	}
	resp, err := u.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode >= 300 && resp.StatusCode < 400:
		return nil, fmt.Errorf("it answered %s with a redirect that is not followed (status %d): its record must name the address itself", method, resp.StatusCode)
	case resp.StatusCode < 200 || resp.StatusCode > 299:
		return nil, fmt.Errorf("it answered %s with status %d", method, resp.StatusCode)
	}
	if v := resp.Header.Get("Mcp-Session-Id"); v != "" {
		u.session = v
	}
	if id == nil {
		return nil, nil
	}
	kind, _, _ := strings.Cut(resp.Header.Get("Content-Type"), ";")
	if strings.EqualFold(strings.TrimSpace(kind), "text/event-stream") {
		return events(resp.Body, *id)
	}
	if data, err = body(resp.Body, serviceMost); err != nil {
		return nil, err
	}
	if r := answers(data, *id); r != nil {
		return r, nil
	}
	return nil, fmt.Errorf("its answer to %s could not be read", method)
}

// answers is data as the answer to id, or nil.
func answers(data []byte, id int) *reply {
	var r reply
	if json.Unmarshal(data, &r) != nil || r.Method != "" || string(r.ID) != fmt.Sprint(id) || r.Result == nil && r.Error == nil {
		return nil
	}
	return &r
}

// events reads an event stream up to the answer to id. Other messages in it,
// such as progress, are passed over.
func events(stream io.Reader, id int) (*reply, error) {
	// The limit is on the whole stream, so on each event too.
	limited := &io.LimitedReader{R: stream, N: serviceMost}
	lines := bufio.NewReader(limited)
	var data []byte
	for {
		line, err := lines.ReadBytes('\n')
		line = bytes.TrimRight(line, "\r\n")
		if v, ok := bytes.CutPrefix(line, []byte("data:")); ok {
			data = append(append(data, bytes.TrimPrefix(v, []byte(" "))...), '\n')
		}
		if len(line) == 0 || err != nil {
			if r := answers(data, id); r != nil {
				return r, nil
			}
			data = nil
		}
		switch {
		case err == io.EOF && limited.N <= 0:
			return nil, errors.New("its answer is too large")
		case err == io.EOF:
			return nil, errors.New("it ended the answer early")
		case err != nil:
			return nil, err
		}
	}
}
