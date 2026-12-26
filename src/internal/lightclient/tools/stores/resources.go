package stores

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/parf/ai-agent-bus/internal/busclient"
	"github.com/parf/ai-agent-bus/internal/egress"
	"github.com/parf/ai-agent-bus/internal/lightclient/mcp"
	"github.com/parf/ai-agent-bus/internal/protocol"
)

// A card is information, not a service: a read is answered by its source, which
// is an Agent asked over the bus, an MCP server the read is forwarded to, or,
// for a plain https:// card, the URL itself. The daemon serves no content
// (docs/03-records-resource.md#what-a-resource-is).

const (
	readTopic = "resources/read"
	readWait  = 30 * time.Second
	fetchMost = 10 << 20
)

// Resources is one session's: the cards its own client may see.
type Resources struct {
	bus   *busclient.Client
	route egress.Route
}

// NewResources reads cards over bus. A plain card and a Service are reached by route.
func NewResources(bus *busclient.Client, route egress.Route) Resources { return Resources{bus, route} }

var _ mcp.Resources = Resources{}

func (r Resources) cards(ctx context.Context) ([]protocol.Record, error) {
	all, err := r.bus.Records(ctx, protocol.KindResource, "")
	return slices.DeleteFunc(all, func(c protocol.Record) bool { return c.Resource == nil }), err
}

func (r Resources) List(ctx context.Context) ([]any, error)      { return r.listed(ctx, false) }
func (r Resources) Templates(ctx context.Context) ([]any, error) { return r.listed(ctx, true) }

func (r Resources) listed(ctx context.Context, template bool) ([]any, error) {
	cards, err := r.cards(ctx)
	var out []any
	for _, c := range cards {
		if c.Resource.Template == template {
			out = append(out, Descriptor(c))
		}
	}
	return out, err
}

// Descriptor is a card as MCP lists it. The record must have a Resource.
func Descriptor(r protocol.Record) map[string]any {
	c, out := r.Resource, map[string]any{}
	where := "uri"
	if c.Template {
		where = "uriTemplate"
	} else if c.Size != 0 {
		out["size"] = c.Size
	}
	name := c.Name
	if name == "" {
		name = r.Name
	}
	for k, v := range map[string]string{where: c.URI, "name": name, "title": c.Title, "description": r.Descr, "mimeType": c.MimeType} {
		if v != "" {
			out[k] = v
		}
	}
	for k, v := range map[string]json.RawMessage{"icons": c.Icons, "annotations": c.Annotations} {
		if len(v) > 0 {
			out[k] = v
		}
	}
	return out
}

var parts = regexp.MustCompile(`\{[^}]*\}`)

// matches says whether uri is one the RFC 6570 template expands to: {+x} and
// {#x} take any characters, every other form one segment.
func matches(template, uri string) bool {
	var re strings.Builder
	at := 0
	for _, p := range parts.FindAllStringIndex(template, -1) {
		re.WriteString(regexp.QuoteMeta(template[at:p[0]]))
		if at = p[1]; template[p[0]+1] == '+' || template[p[0]+1] == '#' {
			re.WriteString(".+")
		} else {
			re.WriteString("[^/?#]+")
		}
	}
	re.WriteString(regexp.QuoteMeta(template[at:]))
	x, err := regexp.Compile("^(?:" + re.String() + ")$")
	return err == nil && x.MatchString(uri)
}

// find is the exact card for uri, or the first template listed that matches.
func find(cards []protocol.Record, uri string) *protocol.Record {
	for _, template := range []bool{false, true} {
		for i, c := range cards {
			if c.Resource.Template == template && (c.Resource.URI == uri || template && matches(c.Resource.URI, uri)) {
				return &cards[i]
			}
		}
	}
	return nil
}

func refusal(code int, text string, data any) *mcp.Error {
	return &mcp.Error{Code: code, Message: fmt.Sprintf("MCP error %d: %s", code, text), Data: data}
}

func refused(uri, format string, args ...any) *mcp.Error {
	return refusal(mcp.InvalidParams, fmt.Sprintf(format, args...), map[string]string{"uri": uri})
}

// answer is a resources/read result; what a source adds to it is passed on.
type answer map[string]json.RawMessage

func contents(uri, mime, kind, value string) answer {
	c := map[string]string{"uri": uri, kind: value}
	if mime != "" {
		c["mimeType"] = mime
	}
	raw, _ := json.Marshal([]any{c})
	return answer{"contents": raw}
}

func (r Resources) Read(ctx context.Context, uri string) (any, error) {
	cards, err := r.cards(ctx)
	if err != nil {
		return nil, err
	}
	card := find(cards, uri)
	if card == nil {
		return nil, refused(uri, "Resource not found")
	}
	from := card.Resource.Source
	var got answer
	switch {
	case from == "":
		got, err = r.fetch(ctx, uri, card.Resource.MimeType)
	case strings.HasPrefix(from, "#"):
		got, err = r.fromAgent(ctx, from, uri, card.Resource.MimeType)
	default:
		got, err = r.fromService(ctx, from, uri)
	}
	if from == "" {
		from = uri
	}
	var said *mcp.Error
	switch {
	case errors.As(err, &said):
		return nil, said
	case err != nil:
		return nil, refused(uri, "%s did not answer: %v", from, err)
	}
	var list []json.RawMessage
	if json.Unmarshal(got["contents"], &list) != nil || len(list) == 0 {
		return nil, refused(uri, "%s had nothing for this uri", from)
	}
	// At most what the ACL allows: public only when the card admits everyone.
	if string(got["cacheScope"]) != `"private"` {
		got["cacheScope"] = json.RawMessage(`"private"`)
		if slices.Contains(card.Allow, "*") {
			got["cacheScope"] = json.RawMessage(`"public"`)
		}
	}
	return got, nil
}

// fromAgent asks an Agent: the body is the uri, and the answer is the contents,
// as plain text or as {contents, ttlMs, cacheScope} in JSON.
func (r Resources) fromAgent(ctx context.Context, agent, uri, mime string) (answer, error) {
	tag := rand.Text()
	if _, err := r.bus.Send(ctx, protocol.Envelope{To: agent, Body: uri, Topic: readTopic, Tag: tag}); err != nil {
		return nil, err
	}
	deadline := time.Now().Add(readWait)
	for left := readWait; left > 0; left = time.Until(deadline) {
		m, err := r.bus.Consume(ctx, busclient.Read{Topic: readTopic, Tag: tag, Wait: left})
		if err != nil {
			return nil, err
		}
		if m == nil || m.Receipt == protocol.ReceiptDone {
			break
		}
		if m.Receipt != "" {
			continue
		}
		var said struct {
			Contents   json.RawMessage `json:"contents"`
			TTL        json.RawMessage `json:"ttlMs"`
			CacheScope json.RawMessage `json:"cacheScope"`
		}
		var list []json.RawMessage
		if json.Unmarshal([]byte(m.Body), &said) != nil || said.Contents == nil || json.Unmarshal(said.Contents, &list) != nil || list == nil {
			return contents(uri, mime, "text", m.Body), nil
		}
		out := answer{"contents": said.Contents}
		var ttl float64
		if said.TTL != nil && string(said.TTL) != "null" && json.Unmarshal(said.TTL, &ttl) == nil {
			out["ttlMs"] = said.TTL
		}
		if said.CacheScope != nil {
			out["cacheScope"] = said.CacheScope
		}
		return out, nil
	}
	return nil, refused(uri, "%s did not answer within %.0fs", agent, readWait.Seconds())
}

// web is a client for one read. Nothing of it outlives the read, and the way it goes is
// the session's alone, never this process's environment. It follows any redirect: whoever sends a secret
// with it sets withinOrigin first.
var web = func(route egress.Route) (*http.Client, func()) {
	roots, unread := route.Roots()
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.TLSClientConfig = &tls.Config{RootCAs: roots}
	t.Proxy = func(q *http.Request) (*url.URL, error) { // asked before each connection, a redirect's too
		if unread != nil && q.URL.Scheme == "https" {
			return nil, unread
		}
		return route.Proxy(q)
	}
	return &http.Client{Transport: t}, t.CloseIdleConnections
}

var errTooLarge = fmt.Errorf("larger than %d MiB", fetchMost>>20)

// body reads an answer, counting: one that never ends stops at the limit.
func body(r io.Reader, most int) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, int64(most)+1))
	if err == nil && len(data) > most {
		err = errTooLarge
	}
	return data, err
}

var textual = regexp.MustCompile(`^text/|json|xml|javascript|yaml`)

// fetch reads a plain https:// card, the only kind the daemon lets name no source.
func (r Resources) fetch(ctx context.Context, uri, mime string) (answer, error) {
	if u, err := url.Parse(uri); err != nil || u.Scheme != "https" && u.Scheme != "http" {
		return nil, refused(uri, "Resource not found")
	}
	client, done := web(r.route)
	defer done()
	req, err := http.NewRequestWithContext(ctx, "GET", uri, nil)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return nil, refused(uri, "%s answered %d", uri, resp.StatusCode)
	}
	if resp.ContentLength > fetchMost {
		return nil, refused(uri, "%s is %v", uri, errTooLarge)
	}
	data, err := body(resp.Body, fetchMost)
	if errors.Is(err, errTooLarge) {
		return nil, refused(uri, "%s is %v", uri, err)
	}
	if err != nil {
		return nil, err
	}
	kind, _, _ := strings.Cut(resp.Header.Get("Content-Type"), ";")
	if kind == "" {
		kind = mime
	}
	if kind == "" {
		kind = "application/octet-stream"
	}
	if !textual.MatchString(kind) {
		return contents(uri, kind, "blob", base64.StdEncoding.EncodeToString(data)), nil
	}
	text := strings.TrimPrefix(string(data), "\ufeff")
	if !utf8.ValidString(text) {
		text = strings.ToValidUTF8(text, "\ufffd")
	}
	return contents(uri, kind, "text", text), nil
}
