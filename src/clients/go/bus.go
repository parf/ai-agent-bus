// Package bus connects one credentialed caller to agent-bus. It does not retry uncertain operations.
package bus

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"os"
	"os/user"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

var ErrClosed = errors.New("bus closed")
var ErrReaderInUse = errors.New("inbox reader already in use")
var ErrUnreachable = errors.New("transport failed")
var ErrKVNotFound = errors.New("KV value or record not found")

type BusError struct {
	Status  int
	Message string
	Kind    string
}

func (e *BusError) Error() string { return fmt.Sprintf("daemon refused (%d): %s", e.Status, e.Message) }
func (e *BusError) Is(target error) bool {
	return target == ErrKVNotFound && e.Status == 404 && (e.Kind == "" || e.Kind == "not_found")
}

type UncertainOutcome struct {
	Operation string
	Cause     error
}

func (e *UncertainOutcome) Error() string {
	return e.Operation + ": outcome uncertain: " + e.Cause.Error()
}
func (e *UncertainOutcome) Unwrap() error { return e.Cause }

type IdentityMismatch struct{ Expected, Actual string }

func (e *IdentityMismatch) Error() string {
	return fmt.Sprintf("expected caller %q, authenticated as %q", e.Expected, e.Actual)
}

type CallOutcome struct {
	Answered, Done, Acked bool
	Message               *Envelope
}
type ErrCallTimeout struct {
	Outcome CallOutcome
	Cause   error
}

func (e *ErrCallTimeout) Error() string { return "call ended before an answer: " + e.Cause.Error() }
func (e *ErrCallTimeout) Unwrap() error { return e.Cause }

type Options struct {
	Addr, Token, ExpectedName, TLSFingerprint string
	Timeout                                   time.Duration
}

// String keeps the bearer token out of any log that prints the options.
func (o Options) String() string {
	return fmt.Sprintf("{Addr:%s Token:[redacted] ExpectedName:%s TLSFingerprint:%s Timeout:%s}", o.Addr, o.ExpectedName, o.TLSFingerprint, o.Timeout)
}
func (o Options) GoString() string { return "bus.Options" + o.String() }

type Status struct {
	You    string                     `json:"you"`
	Fields map[string]json.RawMessage `json:"-"`
}

func (s *Status) UnmarshalJSON(data []byte) error {
	type plain Status
	var v plain
	if e := json.Unmarshal(data, &v); e != nil {
		return e
	}
	*s = Status(v)
	return json.Unmarshal(data, &s.Fields)
}

type ReplyTo struct {
	Name  string `json:"name"`
	Topic string `json:"topic"`
	Tag   string `json:"tag"`
}
type Envelope struct {
	ID         string   `json:"message_id"`
	From       string   `json:"from"`
	To         string   `json:"to"`
	Body       string   `json:"body"`
	Topic      string   `json:"topic"`
	Tag        string   `json:"tag"`
	Receipt    string   `json:"receipt"`
	Re         string   `json:"re"`
	Ask        string   `json:"ask,omitempty"`
	ReplyTo    *ReplyTo `json:"reply_to,omitempty"`
	Deadline   string   `json:"deadline,omitempty"`
	OriginalTo string   `json:"original_to,omitempty"`
	Forwards   int      `json:"forwards,omitempty"`
	TTL        string   `json:"ttl,omitempty"`
	Wait       string   `json:"wait,omitempty"`
	At         string   `json:"at,omitempty"`
	Expires    string   `json:"expires,omitempty"`
	// Readers is set only on send acceptance for a single local inbox.
	Readers *int `json:"readers,omitempty"`
	roles   []string
	Fields  map[string]json.RawMessage `json:"-"`
}

func (e *Envelope) UnmarshalJSON(data []byte) error {
	type raw Envelope
	var v raw
	if err := json.Unmarshal(data, &v); err != nil {
		return err
	}
	*e = Envelope(v)
	if err := json.Unmarshal(data, &e.Fields); err != nil {
		return err
	}
	if len(e.Fields["roles"]) > 0 {
		return json.Unmarshal(e.Fields["roles"], &e.roles)
	}
	return nil
}
func (e Envelope) Roles() []string { return append([]string(nil), e.roles...) }

// Roles are received authority metadata; they are never outgoing options.
type settings struct {
	topic, tag, inbox, ask    string
	ttl, wait, timeout, drain time.Duration
	reply                     *ReplyTo
	workers                   int
	share                     bool
	waitSet                   bool
	onAck                     func(Envelope)
	onReply                   func(context.Context, Envelope) error
}
type Option func(*settings)

func WithTopic(v string) Option               { return func(s *settings) { s.topic = v } }
func WithTag(v string) Option                 { return func(s *settings) { s.tag = v } }
func WithInbox(v string) Option               { return func(s *settings) { s.inbox = v } }
func WithTTL(v time.Duration) Option          { return func(s *settings) { s.ttl = v } }
func WithWait(v time.Duration) Option         { return func(s *settings) { s.wait = v; s.waitSet = true } }
func WithTimeout(v time.Duration) Option      { return func(s *settings) { s.timeout = v } }
func WithWorkers(v int) Option                { return func(s *settings) { s.workers = v } }
func WithDrainTimeout(v time.Duration) Option { return func(s *settings) { s.drain = v } }
func WithReplyTo(v ReplyTo) Option            { return func(s *settings) { s.reply = &v } }
func WithAckObserver(v func(Envelope)) Option { return func(s *settings) { s.onAck = v } }
func WithShare(v bool) Option                 { return func(s *settings) { s.share = v } }

// WithOnReply gives Serve a handler for answers to this Bus's own sends: a message carrying Re that no pending
// call claims. It runs within the workers and drain, never gets the request handler's ack or answer, and never sees
// a late answer to this Bus's own call. Without it such an answer is taken and dropped.
func WithOnReply(v func(context.Context, Envelope) error) Option {
	return func(s *settings) { s.onReply = v }
}

// WithAsk asks the receiver about itself, "help", "help-config", "help-secret", "help-json", "image", "mcp" or "status", instead of giving it work; the body must be empty.
func WithAsk(v string) Option { return func(s *settings) { s.ask = v } }
func config(opts []Option) settings {
	s := settings{workers: 1, drain: 30 * time.Second}
	for _, o := range opts {
		o(&s)
	}
	return s
}

type pending struct {
	inbox, topic, tag string
	ctx               context.Context
	ch                chan delivery
	selfAck           atomic.Pointer[Envelope]
}
type delivery struct {
	msg *Envelope
	err error
}
type work struct {
	delivery
	release  func()
	selfCall *pending // selected by the accepted request ID
}
type serving struct {
	ctx         context.Context // intake: ending it cancels the waiting read
	ended       context.Context // ends when Serve gives up on its taken work
	inbox       string
	topic, tag  string
	polls       sync.WaitGroup
	selfCalls   sync.WaitGroup
	selfWaiting atomic.Int32
	inflight    atomic.Int32
	share       bool
	slots       chan struct{}
	ch          chan work
}
type Bus struct {
	client                        *http.Client
	transport                     *http.Transport
	base, token, expected, prefix string
	nameFromEnv                   bool
	timeout                       time.Duration
	ctx                           context.Context
	cancel                        context.CancelFunc
	mu                            sync.Mutex
	you                           string
	verified                      bool
	verifying                     chan struct{}
	pending                       map[string]*pending
	raw                           bool
	serving                       *serving
}

func random() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b[:])
}

// Dial makes a client without network I/O. What Options leaves empty comes from
// AGENT_BUS_ADDR, AGENT_BUS_TOKEN, AGENT_BUS_NAME and AGENT_BUS_TLS_FINGERPRINT,
// read here once. The first operation refuses with IdentityMismatch when the
// bus takes the credential for another caller than the expected one.
func Dial(o Options) (*Bus, error) {
	if o.Addr == "" {
		o.Addr = os.Getenv("AGENT_BUS_ADDR")
	}
	if o.Token == "" {
		o.Token = os.Getenv("AGENT_BUS_TOKEN")
	}
	nameFromEnv := o.ExpectedName == ""
	if nameFromEnv {
		o.ExpectedName = strings.ToLower(strings.TrimSpace(os.Getenv("AGENT_BUS_NAME")))
	}
	if o.TLSFingerprint == "" {
		o.TLSFingerprint = os.Getenv("AGENT_BUS_TLS_FINGERPRINT")
	}
	if o.Timeout == 0 {
		o.Timeout = 30 * time.Second
	}
	if o.Timeout < 0 {
		return nil, errors.New("positive timeout required")
	}
	if o.Addr == "" {
		o.Addr = defaultSocket(o.Token != "")
	}
	if err := checkTokenBus(o.Token, o.Addr); err != nil {
		return nil, err
	}
	t := &http.Transport{ExpectContinueTimeout: 2 * time.Second, DisableKeepAlives: true, ForceAttemptHTTP2: false, TLSNextProto: map[string]func(string, *tls.Conn) http.RoundTripper{}, DialContext: (&net.Dialer{Timeout: o.Timeout}).DialContext}
	base := strings.TrimRight(o.Addr, "/")
	if strings.HasPrefix(base, "unix:") || strings.HasPrefix(base, "/") {
		path := strings.TrimPrefix(base, "unix:")
		t.DialContext = func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", path)
		}
		base = "http://localhost"
	}
	u, err := url.Parse(base)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return nil, errors.New("address must be a Unix path or HTTP(S) origin")
	}
	if o.TLSFingerprint != "" {
		if u.Scheme != "https" {
			return nil, errors.New("TLS pin requires HTTPS")
		}
		pin := strings.ToLower(strings.TrimSpace(o.TLSFingerprint))
		pin = strings.TrimPrefix(pin, "sha256:")
		pin = strings.ReplaceAll(pin, ":", "")
		want, e := hex.DecodeString(pin)
		if e != nil || len(want) != 32 {
			return nil, errors.New("expected SHA256 DER fingerprint")
		}
		t.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12, InsecureSkipVerify: true, VerifyConnection: func(cs tls.ConnectionState) error {
			if len(cs.PeerCertificates) == 0 {
				return errors.New("no certificate")
			}
			got := sha256.Sum256(cs.PeerCertificates[0].Raw)
			if subtle.ConstantTimeCompare(got[:], want) != 1 {
				return errors.New("TLS certificate fingerprint mismatch")
			}
			return nil
		}}
	}
	ctx, cancel := context.WithCancel(context.Background())
	b := &Bus{client: &http.Client{Transport: t, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}, transport: t, base: base, token: o.Token, expected: o.ExpectedName, nameFromEnv: nameFromEnv, prefix: "call-" + random() + "-", timeout: o.Timeout, ctx: ctx, cancel: cancel, pending: map[string]*pending{}}
	return b, nil
}

// checkTokenBus refuses a session's token at another address than its bus's
// (docs/06-launchers.md#a-program-with-a-client-library).
func checkTokenBus(token, addr string) error {
	digest, bus, _ := strings.Cut(os.Getenv("AGENT_BUS_TOKEN_BUS"), " ")
	if sum := sha256.Sum256([]byte(token)); bus == "" || bus == addr || digest != hex.EncodeToString(sum[:]) {
		return nil
	}
	return fmt.Errorf("this token is for the session's bus %q, not for %q; nothing was sent. Use the session's address exactly as shown, or give the other bus's own token", bus, addr)
}
func defaultSocket(token bool) string {
	u, _ := user.Current()
	account := ""
	if u != nil {
		account = u.Username
	}
	dirs := []string{}
	if d := os.Getenv("XDG_RUNTIME_DIR"); d != "" {
		dirs = append(dirs, filepath.Join(d, "agent-bus"))
	}
	dirs = append(dirs, "/run/agent-bus")
	for _, d := range dirs {
		name := "bus.sock"
		if !token {
			name = "user-" + account + ".sock"
		}
		p := filepath.Join(d, name)
		if info, e := os.Stat(p); e == nil && info.Mode()&os.ModeSocket != 0 {
			return p
		}
	}
	name := "bus.sock"
	if !token && account != "" {
		name = "user-" + account + ".sock"
	}
	return filepath.Join("/run/agent-bus", name)
}
func (b *Bus) Close() error { b.cancel(); b.transport.CloseIdleConnections(); return nil }
func (b *Bus) ensure(ctx context.Context) error {
	for {
		if b.ctx.Err() != nil {
			return ErrClosed
		}
		b.mu.Lock()
		if b.verified {
			b.mu.Unlock()
			return nil
		}
		if ch := b.verifying; ch != nil {
			b.mu.Unlock()
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-b.ctx.Done():
				return ErrClosed
			case <-ch:
			}
			continue
		}
		ch := make(chan struct{})
		b.verifying = ch
		b.mu.Unlock()
		var s Status
		data, e := b.request(ctx, "GET", "/identity", nil, nil)
		if e == nil {
			e = b.checkProtocol(data)
		}
		if e == nil {
			data, e = b.request(ctx, "GET", "/status", nil, nil)
		}
		if e == nil {
			e = json.Unmarshal(data, &s)
		}
		if e == nil && s.You == "" {
			e = errors.New("status omitted caller")
		}
		if e == nil && b.expected != "" && b.expected != s.You {
			var same bool
			if same, e = b.sameRecord(ctx, b.expected, s.You); e == nil && !same {
				e = &IdentityMismatch{b.expected, s.You}
				if b.nameFromEnv {
					e = fmt.Errorf("%w: the expected name is from AGENT_BUS_NAME; to act as %q, give it as ExpectedName", e, s.You)
				}
			}
		}
		b.mu.Lock()
		if e == nil {
			b.verified = true
			b.you = s.You
		}
		b.verifying = nil
		close(ch)
		b.mu.Unlock()
		return e
	}
}

// sameRecord says whether expected names the caller's own record you, as the
// daemon resolves it with this credential: a name and its other spelling in
// the bus's own realm are one record only where the daemon pairs them
// (src/internal/core/spelling.go). A not-found, forbidden or malformed answer, or
// another record, is no; any other failure is an error.
func (b *Bus) sameRecord(ctx context.Context, expected, you string) (bool, error) {
	data, e := b.request(ctx, "GET", "/lookup", url.Values{"name": {expected}}, nil)
	// Malformed, forbidden, or absent or invisible: not this caller's record.
	// Any other refusal is the daemon's failure, returned as itself.
	var refused *BusError
	if errors.As(e, &refused) && (refused.Status == 400 || refused.Status == 403 || refused.Status == 404) {
		return false, nil
	}
	if e != nil {
		return false, e
	}
	var rec struct {
		Name string `json:"name"`
	}
	return json.Unmarshal(data, &rec) == nil && rec.Name == you, nil
}

func (b *Bus) request(ctx context.Context, method, path string, q url.Values, body any) ([]byte, error) {
	if b.ctx.Err() != nil {
		return nil, ErrClosed
	}
	budget := b.timeout
	if path == "/consume" || path == "/lock" || path == "/try-lock" {
		if wait, e := time.ParseDuration(q.Get("wait")); e == nil && wait > 0 && wait <= 60*time.Second {
			budget += wait
		}
	}
	ctx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	stop := context.AfterFunc(b.ctx, cancel)
	defer stop()
	var data []byte
	var err error
	if body != nil {
		data, err = json.Marshal(body)
		if err != nil {
			return nil, err
		}
	}
	u := b.base + path
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	r, err := http.NewRequestWithContext(ctx, method, u, bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	r.GetBody = nil // no replayable request body
	var sent atomic.Bool
	r = r.WithContext(httptrace.WithClientTrace(r.Context(), &httptrace.ClientTrace{WroteHeaders: func() { sent.Store(true) }}))
	if b.token != "" {
		r.Header.Set("X-Agent-Bus-Token", b.token)
	}
	if body != nil {
		r.Header.Set("Content-Type", "application/json")
	}
	uncertain := method != "GET" || path == "/consume"
	failure := func(e error) error {
		if uncertain && sent.Load() {
			return &UncertainOutcome{method + " " + path, e}
		}
		if b.ctx.Err() != nil {
			return ErrClosed
		}
		return fmt.Errorf("%w: %w", ErrUnreachable, e)
	}
	resp, err := b.client.Do(r)
	if err != nil {
		return nil, failure(err)
	}
	defer resp.Body.Close()
	data, err = io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if resp.StatusCode >= 300 {
		return nil, b.refusal(resp.StatusCode, data, method+" "+path)
	}
	if err != nil {
		return nil, failure(err)
	}
	return data, nil
}
func (b *Bus) json(ctx context.Context, method, path string, q url.Values, body, result any) error {
	if e := b.ensure(ctx); e != nil {
		return e
	}
	data, e := b.request(ctx, method, path, q, body)
	if e != nil {
		return e
	}
	if result == nil || len(data) == 0 {
		return nil
	}
	if e = json.Unmarshal(data, result); e != nil && (method != "GET" || path == "/consume") {
		return &UncertainOutcome{method + " " + path, e}
	}
	return e
}
func (b *Bus) Status(ctx context.Context) (Status, error) {
	var s Status
	e := b.json(ctx, "GET", "/status", nil, nil, &s)
	return s, e
}
func (b *Bus) Identity(ctx context.Context) (json.RawMessage, error) {
	var v json.RawMessage
	data, e := b.request(ctx, "GET", "/identity", nil, nil)
	if e == nil {
		e = b.checkProtocol(data)
	}
	if e == nil {
		e = json.Unmarshal(data, &v)
	}
	return v, e
}
func (b *Bus) Records(ctx context.Context, filters ...map[string]string) (json.RawMessage, error) {
	q := url.Values{}
	if len(filters) > 0 {
		for k, v := range filters[0] {
			q.Set(k, v)
		}
	}
	var v json.RawMessage
	e := b.json(ctx, "GET", "/ls", q, nil, &v)
	return v, e
}
func (b *Bus) Record(name string) Record {
	return Record{Name: name, bus: b, KV: KV{b, name}, Bigfile: Bigfile{b, name}, Locks: Locks{b, name}, Schedules: Schedules{b, name}}
}
func (b *Bus) Register(ctx context.Context, metadata map[string]any) (json.RawMessage, error) {
	var v json.RawMessage
	e := b.json(ctx, "POST", "/register", nil, metadata, &v)
	return v, e
}
func (b *Bus) Send(ctx context.Context, to, body string, options ...Option) (*Envelope, error) {
	s := config(options)
	v := map[string]any{"to": to, "body": body}
	if s.topic != "" {
		v["topic"] = s.topic
	}
	if s.tag != "" {
		v["tag"] = s.tag
	}
	// Zero is none. A negative value is sent as given: the daemon refuses a
	// ttl or wait that is not positive, where leaving it out would run the
	// send with no limit the caller asked to be negative.
	if s.ttl != 0 {
		v["ttl"] = s.ttl.String()
	}
	if s.wait != 0 {
		v["wait"] = s.wait.String()
	}
	if s.reply != nil {
		v["reply_to"] = s.reply
	}
	if s.ask != "" {
		v["ask"] = s.ask
	}
	return b.send(ctx, v)
}
func (b *Bus) send(ctx context.Context, v map[string]any) (*Envelope, error) {
	var m Envelope
	if e := b.json(ctx, "POST", "/send", nil, v, &m); e != nil {
		return nil, e
	}
	if m.ID == "" {
		return nil, &UncertainOutcome{"POST /send", errors.New("missing acceptance id")}
	}
	return &m, nil
}
func (b *Bus) Publish(ctx context.Context, channel, body string, opts ...Option) (*Envelope, error) {
	return b.Send(ctx, channel, body, opts...)
}
func (b *Bus) Unsubscribe(ctx context.Context, channel string) error {
	return b.json(ctx, "POST", "/subscribe", nil, map[string]any{"channel": channel, "off": true}, nil)
}
func (b *Bus) response(ctx context.Context, m *Envelope, body, receipt string) (*Envelope, error) {
	if m == nil || m.ID == "" || m.Receipt != "" {
		return nil, errors.New("response needs a request")
	}
	to, topic, tag := m.From, m.Topic, m.Tag
	if r := m.ReplyTo; r != nil {
		to, topic, tag = r.Name, r.Topic, r.Tag
	}
	v := map[string]any{"to": to, "body": body, "topic": topic, "tag": tag, "re": m.ID}
	if receipt != "" {
		v["receipt"] = receipt
	}
	return b.send(ctx, v)
}
func (b *Bus) Reply(ctx context.Context, m *Envelope, body string) (*Envelope, error) {
	return b.response(ctx, m, body, "")
}
func (b *Bus) Ack(ctx context.Context, m *Envelope) (*Envelope, error) {
	return b.response(ctx, m, "", "ack")
}
func (b *Bus) Done(ctx context.Context, m *Envelope) (*Envelope, error) {
	return b.response(ctx, m, "", "done")
}

// longWait is how long one read of a pending call or of Serve waits at the daemon: each holds one long read, never a poll.
const longWait = 25 * time.Second

func (b *Bus) consumeWire(ctx context.Context, s settings) (*Envelope, error) {
	if s.wait < 0 || s.wait > 60*time.Second {
		return nil, errors.New("consume wait must be between zero and 60s")
	}
	q := url.Values{"wait": {s.wait.String()}}
	if s.inbox != "" {
		q.Set("inbox", s.inbox)
	}
	if s.topic != "" {
		q.Set("topic", s.topic)
	}
	if s.tag != "" {
		q.Set("tag", s.tag)
	}
	if s.share {
		q.Set("share", "1")
	}
	var m *Envelope
	e := b.json(ctx, "GET", "/consume", q, nil, &m)
	return m, e
}
func (b *Bus) Consume(ctx context.Context, opts ...Option) (*Envelope, error) {
	b.mu.Lock()
	if b.raw || b.serving != nil || len(b.pending) > 0 {
		b.mu.Unlock()
		return nil, ErrReaderInUse
	}
	b.raw = true
	b.mu.Unlock()
	defer func() { b.mu.Lock(); b.raw = false; b.mu.Unlock() }()
	s := config(opts)
	if !s.waitSet {
		s.wait = 100 * time.Millisecond
	}
	return b.consumeWire(ctx, s)
}
func (b *Bus) Call(ctx context.Context, to, body string, opts ...Option) (CallOutcome, error) {
	s := config(opts)
	if s.waitSet {
		return CallOutcome{}, errors.New("call takes no wait option: its timeout is the wait, sent as the envelope wait")
	}
	if s.timeout < 0 {
		return CallOutcome{}, errors.New("positive call timeout required")
	}
	if s.timeout == 0 {
		s.timeout = b.timeout
	}
	if s.timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, s.timeout)
		defer cancel()
	}
	if e := b.ensure(ctx); e != nil {
		if ctx.Err() != nil {
			return CallOutcome{}, &ErrCallTimeout{CallOutcome{}, ctx.Err()}
		}
		return CallOutcome{}, e
	}
	// A deadline already passed is the caller's timeout, said before anything
	// is sent: the request's wait would be negative.
	if deadline, ok := ctx.Deadline(); ok && time.Until(deadline) <= 0 {
		cause := ctx.Err()
		if cause == nil {
			cause = context.DeadlineExceeded
		}
		return CallOutcome{}, &ErrCallTimeout{CallOutcome{}, cause}
	}
	b.mu.Lock()
	if b.raw {
		b.mu.Unlock()
		return CallOutcome{}, ErrReaderInUse
	}
	inbox := s.inbox
	if s.reply != nil {
		inbox = s.reply.Name
	}
	if inbox == "" {
		inbox = b.you
	}
	tag := b.prefix + random()
	topic := s.topic
	if topic == "" {
		topic = "call"
	}
	// Register with this serving generation before it can begin draining.
	// A self request may be taken by the call's own read while all workers are busy.
	var self *serving
	if to == b.you && b.serving != nil && b.serving.ctx.Err() == nil && b.serving.inbox == b.you {
		self = b.serving
		self.selfCalls.Add(1)
	}
	p := &pending{inbox: inbox, topic: topic, tag: tag, ctx: ctx, ch: make(chan delivery, 32)}
	b.pending[tag] = p
	b.mu.Unlock()
	waitingSelf := false
	defer func() {
		b.mu.Lock()
		delete(b.pending, tag)
		b.mu.Unlock()
		if self != nil {
			if waitingSelf {
				self.selfWaiting.Add(-1)
			}
			self.selfCalls.Done()
		}
	}()
	// The call's own filtered read waits at the daemon from before the send, so
	// no unfiltered reader can take its answer; returning cancels it.
	following, stopFollowing := context.WithCancel(ctx)
	defer stopFollowing()
	go b.follow(following, p)
	options := []Option{WithTopic(topic), WithTag(tag), WithTTL(s.ttl), WithAsk(s.ask)}
	if deadline, ok := ctx.Deadline(); ok {
		// Positive even if the deadline slipped by since the check above.
		options = append(options, WithWait(max(time.Until(deadline), time.Nanosecond)))
	}
	if inbox != b.you {
		options = append(options, WithReplyTo(ReplyTo{inbox, topic, tag}))
	}
	sent, e := b.Send(ctx, to, body, options...)
	if e != nil {
		// The caller's context ended before the request left: that is the call's
		// timeout, as it is once the send is out, not a transport fault. A send
		// that may have been accepted keeps its own, uncertain, answer.
		var uncertain *UncertainOutcome
		if ctx.Err() != nil && !errors.As(e, &uncertain) {
			return CallOutcome{}, &ErrCallTimeout{CallOutcome{}, ctx.Err()}
		}
		return CallOutcome{}, e
	}
	out := CallOutcome{}
	noteAck := func(ack *Envelope) {
		out.Acked = true
		if s.onAck != nil {
			s.onAck(*ack)
		}
	}
	for {
		select {
		case <-b.ctx.Done():
			return out, ErrClosed
		case <-ctx.Done():
			return out, &ErrCallTimeout{out, ctx.Err()}
		case d := <-p.ch:
			if b.ctx.Err() != nil {
				return out, ErrClosed
			}
			if ctx.Err() != nil {
				return out, &ErrCallTimeout{out, ctx.Err()}
			}
			if d.err != nil {
				return out, d.err
			}
			m := d.msg
			if m.Receipt == "" && m.Re == "" && m.ID == sent.ID {
				// Send has returned before this loop, including messages queued
				// during POST. Retain the request until a worker slot is free.
				for self == nil {
					b.mu.Lock()
					if b.serving != nil && b.serving.ctx.Err() == nil && b.serving.inbox == m.To {
						self = b.serving
						self.selfCalls.Add(1)
					}
					b.mu.Unlock()
					if self != nil {
						break
					}
					select {
					case <-ctx.Done():
						return out, &ErrCallTimeout{out, ctx.Err()}
					case <-b.ctx.Done():
						return out, ErrClosed
					case <-time.After(20 * time.Millisecond):
					}
				}
				self.selfWaiting.Add(1)
				waitingSelf = true
				select {
				case self.slots <- struct{}{}:
					self.ch <- work{delivery: delivery{m, nil}, release: func() { <-self.slots }, selfCall: p}
					self.selfWaiting.Add(-1)
					waitingSelf = false
				case <-ctx.Done():
					return out, &ErrCallTimeout{out, ctx.Err()}
				case <-b.ctx.Done():
					return out, ErrClosed
				case <-self.ended.Done():
					return out, &ErrCallTimeout{out, self.ended.Err()}
				}
				continue
			}
			if m.Receipt != "" && m.Re != sent.ID {
				continue
			}
			switch m.Receipt {
			case "ack":
				noteAck(m)
			case "done", "":
				// A local handler's ACK can be in the other read's HTTP
				// response. Use the accepted receipt once before returning.
				if !out.Acked && m.Re == sent.ID {
					if ack := p.selfAck.Load(); ack != nil && ack.Receipt == "ack" && ack.Re == sent.ID {
						noteAck(ack)
					}
				}
				out.Done = m.Receipt == "done"
				out.Answered = m.Receipt == ""
				out.Message = m
				return out, nil
			default:
				continue
			}
		}
	}
}
