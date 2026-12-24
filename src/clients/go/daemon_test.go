package bus

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func realFixture(t *testing.T) (string, map[string]string) {
	t.Helper()
	binary := os.Getenv("AB_CLIENT_FIXTURE")
	if binary == "" {
		binary = filepath.Join("..", "client-fixture")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	cmd := exec.CommandContext(ctx, binary)
	cmd.WaitDelay = time.Second
	t.Cleanup(cancel)
	input, e := cmd.StdinPipe()
	if e != nil {
		t.Fatal(e)
	}
	out, e := cmd.StdoutPipe()
	if e != nil {
		t.Fatal(e)
	}
	cmd.Stderr = os.Stderr
	if e = cmd.Start(); e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { input.Close(); cmd.Wait(); cancel() })
	var info struct {
		Addr   string            `json:"addr"`
		Tokens map[string]string `json:"tokens"`
	}
	if e = json.NewDecoder(out).Decode(&info); e != nil {
		t.Fatal(e)
	}
	return info.Addr, info.Tokens
}
func fixtureBus(t *testing.T, addr, token, name string) *Bus {
	t.Helper()
	b, e := Dial(Options{Addr: addr, Token: token, ExpectedName: name, Timeout: 2 * time.Second})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { b.Close() })
	return b
}
func TestRealDaemonRegistryPrivateTypedKVAndLocks(t *testing.T) {
	addr, tokens := realFixture(t)
	owner := fixtureBus(t, addr, tokens["owner@fixture"], "owner@fixture")
	worker := fixtureBus(t, addr, tokens["#worker@fixture"], "#worker@fixture")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	r := owner.Record("#worker@fixture")
	if data, e := r.Lookup(ctx); e != nil || !bytes.Contains(data, []byte(`"#worker@fixture"`)) {
		t.Fatalf("lookup escaped name: %s %v", data, e)
	}
	if cfg, e := r.Config(ctx); e != nil || !bytes.Contains(cfg, []byte("fixture")) {
		t.Fatalf("config %s %v", cfg, e)
	}
	sec, e := r.Secret(ctx)
	if e != nil || !bytes.Contains(sec.Bytes(), []byte("dummy-fixture")) {
		t.Fatal(sec, e)
	}
	for _, format := range []string{"%s", "%v", "%#v", "%+v"} {
		if strings.Contains(fmt.Sprintf(format, sec), "dummy") {
			t.Fatalf("secret leaked via %s", format)
		}
	}
	j := owner.Record("jobs@fixture")
	if v, e := j.Config(ctx); e == nil || v != nil {
		t.Fatalf("queue private kind must refuse %s %v", v, e)
	}
	if _, e = j.Manage(ctx, map[string]any{"maintainers": []string{"#worker@fixture"}}); e != nil {
		t.Fatal(e)
	}
	for _, n := range []int64{-9223372036854775808, 9223372036854775807} {
		if e = j.KV.Set(ctx, KVInt, "large", n, KVSet); e != nil {
			t.Fatal(e)
		}
		v, e := j.KV.Get(ctx, KVInt, "large")
		if e != nil || v.Int != n {
			t.Fatal(v, e)
		}
	}
	if e = j.KV.Set(ctx, KVInt, "runs", int64(1), KVAdd); e != nil {
		t.Fatal(e)
	}
	if n, e := j.KV.Increment(ctx, "runs", 4); e != nil || n != 5 {
		t.Fatal(n, e)
	}
	data := []byte{0, 255, 10}
	if e = j.KV.Set(ctx, KVString, "bytes", data, KVSet); e != nil {
		t.Fatal(e)
	}
	v, e := j.KV.Get(ctx, KVString, "bytes")
	if e != nil || !bytes.Equal(v.Bytes, data) {
		t.Fatal(v, e)
	}
	if _, e = j.KV.Get(ctx, KVString, "absent"); !errors.Is(e, ErrKVNotFound) {
		t.Fatal(e)
	}
	if e = j.KV.Set(ctx, KVJSON, "state", json.RawMessage(`{"done":1}`), KVSet); e != nil {
		t.Fatal(e)
	}
	result, e := j.KV.JSON(ctx, "state", []KVOp{{Op: "inc", Key: "done", Value: json.RawMessage(`2`)}})
	if e != nil || len(result) != 1 || string(result[0].Value) != "3" {
		t.Fatal(result, e)
	}
	if listing, e := j.KV.List(ctx); e != nil || !bytes.Contains(listing, []byte("bytes")) {
		t.Fatal(string(listing), e)
	}
	if gone, e := j.KV.Delete(ctx, KVString, "bytes"); e != nil || !gone {
		t.Fatal(gone, e)
	}
	lease, e := j.Locks.TryAcquire(ctx, "build", time.Second)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = j.Locks.Acquire(ctx, "build", WithTTL(time.Second)); e == nil {
		t.Fatal("same-name retake accepted")
	}
	if e = lease.Extend(ctx, time.Second); e != nil {
		t.Fatal(e)
	}
	if holders, e := j.Locks.Holders(ctx); e != nil || !bytes.Contains(holders, []byte("build")) {
		t.Fatal(string(holders), e)
	}
	if holder, e := worker.Record("jobs@fixture").Locks.ForceRelease(ctx, "build"); e != nil || holder != "owner@fixture" {
		t.Fatal(holder, e)
	}
	name := "#created@fixture"
	if _, e = owner.Register(ctx, map[string]any{"name": name, "kind": "agent", "allow": []string{"*"}}); e != nil {
		t.Fatal(e)
	}
	created := owner.Record(name)
	if _, e = created.Manage(ctx, map[string]any{"descr": "changed"}); e != nil {
		t.Fatal(e)
	}
	if e = created.Unregister(ctx); e != nil {
		t.Fatal(e)
	}
}
func TestRealDaemonNestedServingAtCapacityAndQueueAuthority(t *testing.T) {
	addr, tokens := realFixture(t)
	worker := fixtureBus(t, addr, tokens["#worker@fixture"], "#worker@fixture")
	helper := fixtureBus(t, addr, tokens["#helper@fixture"], "#helper@fixture")
	caller := fixtureBus(t, addr, tokens["#caller@fixture"], "#caller@fixture")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	hctx, hstop := context.WithCancel(ctx)
	wctx, wstop := context.WithCancel(ctx)
	hresult := make(chan error, 1)
	wresult := make(chan error, 1)
	go func() {
		hresult <- helper.Serve(hctx, func(_ context.Context, m Envelope) (*string, error) { s := "nested:" + m.Body; return &s, nil }, WithWorkers(2))
	}()
	go func() {
		wresult <- worker.Serve(wctx, func(ctx context.Context, m Envelope) (*string, error) {
			if m.Body == "done" {
				return Done, nil
			}
			out, e := worker.Call(ctx, "#helper@fixture", m.Body, WithTimeout(time.Second))
			if e != nil {
				return nil, e
			}
			s := out.Message.Body
			return &s, nil
		}, WithWorkers(2))
	}()
	outcomes := make(chan error, 2)
	for _, body := range []string{"one", "two"} {
		go func(body string) {
			out, e := caller.Call(ctx, "#worker@fixture", body, WithTimeout(2*time.Second))
			if e == nil && (!out.Answered || out.Message.Body != "nested:"+body || !out.Acked) {
				e = fmt.Errorf("bad outcome: %+v", out)
			}
			outcomes <- e
		}(body)
	}
	for range 2 {
		if e := <-outcomes; e != nil {
			t.Fatal(e)
		}
	}
	out, e := caller.Call(ctx, "#worker@fixture", "done", WithTimeout(time.Second))
	if e != nil || !out.Done {
		t.Fatal(out, e)
	}
	if _, e = caller.Publish(ctx, "jobs@fixture", "queued"); e != nil {
		t.Fatal(e)
	}
	m, e := caller.Consume(ctx, WithInbox("jobs@fixture"), WithWait(time.Second))
	if e != nil || m == nil || m.Body != "queued" {
		t.Fatal(m, e)
	}
	hstop()
	wstop()
	if e = <-hresult; e != nil {
		t.Fatal(e)
	}
	if e = <-wresult; e != nil {
		t.Fatal(e)
	}
}
func TestRealDaemonAskTravelsAsTheFieldWithNoBody(t *testing.T) {
	addr, tokens := realFixture(t)
	worker := fixtureBus(t, addr, tokens["#worker@fixture"], "#worker@fixture")
	caller := fixtureBus(t, addr, tokens["#caller@fixture"], "#caller@fixture")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	wctx, wstop := context.WithCancel(ctx)
	wresult := make(chan error, 1)
	go func() {
		wresult <- worker.Serve(wctx, func(_ context.Context, m Envelope) (*string, error) {
			s := "ask=" + m.Ask + " body=" + m.Body
			return &s, nil
		})
	}()
	if out, e := caller.Call(ctx, "#worker@fixture", "", WithTimeout(time.Second), WithAsk("help")); e != nil || !out.Answered || out.Message.Body != "ask=help body=" {
		t.Fatal(out, e)
	}
	if out, e := caller.Call(ctx, "#worker@fixture", "work", WithTimeout(time.Second)); e != nil || !out.Answered || out.Message.Body != "ask= body=work" {
		t.Fatal(out, e)
	}
	var refused *BusError
	if _, e := caller.Send(ctx, "#worker@fixture", "text", WithAsk("help")); !errors.As(e, &refused) || refused.Status != 400 {
		t.Fatal(e)
	}
	wstop()
	if e := <-wresult; e != nil {
		t.Fatal(e)
	}
}

func TestRealDaemonBigKeysRoundTripAndRefuseWhoMayNot(t *testing.T) {
	addr, tokens := realFixture(t)
	owner := fixtureBus(t, addr, tokens["owner@fixture"], "owner@fixture")
	outsider := fixtureBus(t, addr, tokens["#outsider@fixture"], "#outsider@fixture")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	// A queue only its Owner maintains; the outsider is not on its allow list.
	if _, e := owner.Record("jobs@fixture").Manage(ctx, map[string]any{"allow": []string{"owner@fixture"}}); e != nil {
		t.Fatal(e)
	}
	big := owner.Record("jobs@fixture").Bigfile
	value := bytes.Repeat([]byte("0123456789abcdef"), 1<<20/16*3) // 3 MiB
	info, e := big.Put(ctx, "report", bytes.NewReader(value), int64(len(value)), BigfileTTL(time.Hour), BigfileMemory())
	if e != nil || info.Size != int64(len(value)) || info.Held != "memory" || info.Replaced || info.SHA256 != hexOf(value) {
		t.Fatalf("%+v %v", info, e)
	}
	var out bytes.Buffer
	if got, e := big.Get(ctx, "report", &out); e != nil || !bytes.Equal(out.Bytes(), value) || got.SHA256 != info.SHA256 {
		t.Fatalf("%+v %v", got, e)
	}
	again, e := big.Put(ctx, "report", bytes.NewReader(value), int64(len(value)))
	if e != nil || !again.Replaced {
		t.Fatalf("%+v %v", again, e)
	}
	keys, e := big.List(ctx)
	if e != nil || len(keys) != 1 || keys[0].Name != "report" || keys[0].Size != int64(len(value)) {
		t.Fatalf("%+v %v", keys, e)
	}
	var be *BusError
	if _, e := outsider.Record("jobs@fixture").Bigfile.Get(ctx, "report", io.Discard); !errors.As(e, &be) || be.Status != 403 {
		t.Fatalf("a stranger downloaded: %v", e)
	}
	if _, e := outsider.Record("jobs@fixture").Bigfile.Put(ctx, "mine", strings.NewReader("x"), 1); !errors.As(e, &be) || be.Status != 403 {
		t.Fatalf("a stranger uploaded: %v", e)
	}
	if _, e := big.Get(ctx, "absent", io.Discard); !errors.As(e, &be) || be.Status != 404 {
		t.Fatalf("absent key: %v", e)
	}
	if deleted, e := big.Delete(ctx, "report"); e != nil || !deleted {
		t.Fatal(deleted, e)
	}
	if deleted, e := big.Delete(ctx, "report"); e != nil || deleted {
		t.Fatal(deleted, e)
	}
}

func TestRealDaemonBigKeyOf32MiBRoundTripsByteIdentical(t *testing.T) {
	addr, tokens := realFixture(t)
	owner := fixtureBus(t, addr, tokens["owner@fixture"], "owner@fixture")
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	big := owner.Record("jobs@fixture").Bigfile
	value := make([]byte, BigfileMaxBytes)
	for i := range value {
		value[i] = byte(i * 7)
	}
	info, e := big.Put(ctx, "max", bytes.NewReader(value), int64(len(value)), BigfileMemory())
	if e != nil || info.Size != BigfileMaxBytes || info.SHA256 != hexOf(value) {
		t.Fatalf("%+v %v", info, e)
	}
	var out bytes.Buffer
	if got, e := big.Get(ctx, "max", &out); e != nil || got.SHA256 != info.SHA256 || !bytes.Equal(out.Bytes(), value) {
		t.Fatalf("%+v %v", got, e)
	}
}

func TestRealDaemonRefusesAStrangersLargePutWithItsCauseNotAReset(t *testing.T) {
	addr, tokens := realFixture(t)
	owner := fixtureBus(t, addr, tokens["owner@fixture"], "owner@fixture")
	outsider := fixtureBus(t, addr, tokens["#outsider@fixture"], "#outsider@fixture")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if _, e := owner.Record("jobs@fixture").Manage(ctx, map[string]any{"allow": []string{"owner@fixture"}}); e != nil {
		t.Fatal(e)
	}
	size := int64(24 << 20)
	_, e := outsider.Record("jobs@fixture").Bigfile.Put(ctx, "mine", io.LimitReader(zeros{}, size), size)
	var be *BusError
	if !errors.As(e, &be) || be.Status != 403 {
		t.Fatalf("a stranger's 24 MiB put: %v", e)
	}
}

// countingTransport counts the daemon reads a Bus sends and keeps their waits.
type countingTransport struct {
	next  http.RoundTripper
	mu    sync.Mutex
	waits []string
}

func (c *countingTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Path == "/consume" {
		c.mu.Lock()
		c.waits = append(c.waits, r.URL.Query().Get("wait"))
		c.mu.Unlock()
	}
	return c.next.RoundTrip(r)
}
func (c *countingTransport) reads() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.waits...)
}
func counting(b *Bus) *countingTransport {
	c := &countingTransport{next: b.client.Transport}
	b.client.Transport = c
	return c
}

// A pending call holds one long read at the daemon instead of polling, and an idle Serve holds one too; a stopped
// Serve's cancelled read takes nothing, so the next message waits for the next reader.
func TestRealDaemonCallAndServeHoldOneLongReadInsteadOfPolling(t *testing.T) {
	addr, tokens := realFixture(t)
	caller := fixtureBus(t, addr, tokens["#caller@fixture"], "#caller@fixture")
	worker := fixtureBus(t, addr, tokens["#worker@fixture"], "#worker@fixture")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	t.Run("call", func(t *testing.T) {
		reads := counting(caller)
		// Let the real daemon's first read expire slightly ahead of the
		// advertised wait. A read that ends just before the caller's own
		// deadline must not provoke a short retry at the deadline boundary.
		next := reads.next
		var first sync.Once
		reads.next = reviewRoundTripper(func(r *http.Request) (*http.Response, error) {
			if r.URL.Path == "/consume" {
				first.Do(func() {
					q := r.URL.Query()
					if wait, err := time.ParseDuration(q.Get("wait")); err == nil {
						r = r.Clone(r.Context())
						q.Set("wait", max(wait-250*time.Millisecond, 0).String())
						r.URL.RawQuery = q.Encode()
					}
				})
			}
			return next.RoundTrip(r)
		})
		_, e := caller.Call(ctx, "#worker@fixture", "nobody serves", WithTimeout(1500*time.Millisecond))
		var timeout *ErrCallTimeout
		if !errors.As(e, &timeout) {
			t.Fatalf("unanswered call: %v", e)
		}
		// Drain the request before checking the count even on failure, so
		// the idle Serve below does not pick up a request from this subtest.
		if m, e := worker.Consume(ctx, WithWait(time.Second)); e != nil || m == nil || m.Body != "nobody serves" {
			t.Fatal(m, e)
		}
		waits := reads.reads()
		if len(waits) != 1 {
			t.Fatalf("pending call read %d times in 1.5 s, want one long read: %v", len(waits), waits)
		}
		if waits[0] != longWait.String() {
			t.Fatalf("pending call read waits %q, want %v", waits[0], longWait)
		}
	})
	t.Run("serve", func(t *testing.T) {
		reads := counting(worker)
		sctx, stop := context.WithCancel(ctx)
		result := make(chan error, 1)
		go func() {
			result <- worker.Serve(sctx, func(context.Context, Envelope) (*string, error) { return Done, nil })
		}()
		time.Sleep(1500 * time.Millisecond)
		stop()
		if e := <-result; e != nil {
			t.Fatal(e)
		}
		if waits := reads.reads(); len(waits) != 1 || waits[0] != longWait.String() {
			t.Fatalf("idle Serve read %d times in 1.5 s, want one long read: %v", len(waits), waits)
		}
		if _, e := caller.Send(ctx, "#worker@fixture", "after stop"); e != nil {
			t.Fatal(e)
		}
		if m, e := worker.Consume(ctx, WithWait(time.Second)); e != nil || m == nil || m.Body != "after stop" {
			t.Fatalf("the stopped Serve's read took the next message: %v %v", m, e)
		}
	})
}

func TestRealDaemonCancelledCallReadLeavesTheReply(t *testing.T) {
	addr, tokens := realFixture(t)
	caller := fixtureBus(t, addr, tokens["#caller@fixture"], "#caller@fixture")
	worker := fixtureBus(t, addr, tokens["#worker@fixture"], "#worker@fixture")
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	callCtx, stopCall := context.WithCancel(ctx)
	defer stopCall()

	closed := make(chan struct{}, 1)
	next := caller.client.Transport
	caller.client.Transport = reviewRoundTripper(func(r *http.Request) (*http.Response, error) {
		resp, err := next.RoundTrip(r)
		if r.URL.Path == "/consume" && errors.Is(err, context.Canceled) {
			select {
			case closed <- struct{}{}:
			default:
			}
		}
		return resp, err
	})
	result := make(chan error, 1)
	go func() {
		_, err := caller.Call(callCtx, "#worker@fixture", "cancel while reading", WithTimeout(5*time.Second))
		result <- err
	}()
	request, err := worker.Consume(ctx, WithWait(time.Second))
	if err != nil || request == nil || request.Body != "cancel while reading" {
		t.Fatalf("worker did not get the request: %+v, %v", request, err)
	}
	// Wait for the daemon to admit the read, rather than guessing from sleep.
	for {
		var record struct{ Readers int }
		raw, err := caller.Record("#caller@fixture").Lookup(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(raw, &record); err != nil {
			t.Fatal(err)
		}
		if record.Readers == 1 {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal("daemon never admitted the call read")
		case <-time.After(5 * time.Millisecond):
		}
	}
	stopCall()
	select {
	case <-closed:
	case <-ctx.Done():
		t.Fatal("the HTTP read did not close after cancellation")
	}
	reply, err := worker.Reply(ctx, request, "deliver to the next reader")
	if err != nil {
		t.Fatal(err)
	}
	if err := <-result; !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled call: %v", err)
	}
	read := func(wait time.Duration) (*Envelope, error) {
		return caller.Consume(ctx, WithTopic(request.Topic), WithTag(request.Tag), WithWait(wait))
	}
	if got, err := read(time.Second); err != nil || got == nil || got.ID != reply.ID || got.Re != request.ID {
		t.Fatalf("replacement reader lost the correlated reply: %+v, %v", got, err)
	}
	if got, err := read(0); err != nil || got != nil {
		t.Fatalf("replacement reader got the reply twice: %+v, %v", got, err)
	}
}

// SN1, the clients' shared case: the daemon decides whether the expected name
// is the caller's own record. #worker and #worker@fixture are one record;
// #twin and #twin@fixture are two, registered before the realm paired them;
// another realm, another agent and a user's realm spelling never match.
func TestSN1ExpectedNameMatchesOnlyTheRecordTheDaemonResolves(t *testing.T) {
	addr, tokens := realFixture(t)
	dial := func(name, expected string) error {
		b, e := Dial(Options{Addr: addr, Token: tokens[name], ExpectedName: expected, Timeout: 2 * time.Second})
		if e != nil {
			t.Fatal(e)
		}
		defer b.Close()
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_, e = b.Status(ctx)
		return e
	}
	// The name from the environment is checked in the same way.
	as := func(name, expected string) error {
		t.Setenv("AGENT_BUS_NAME", "")
		e := dial(name, expected)
		t.Setenv("AGENT_BUS_NAME", expected)
		t.Setenv("AGENT_BUS_TOKEN", tokens[name])
		if env := dial("", ""); (env == nil) != (e == nil) {
			t.Errorf("%s as %s: %v by ExpectedName, %v by AGENT_BUS_NAME", name, expected, e, env)
		}
		return e
	}
	for _, expected := range []string{"#worker", "#WORKER@Fixture"} {
		if e := as("#worker@fixture", expected); e != nil {
			t.Errorf("#worker@fixture expected as %s: %v", expected, e)
		}
	}
	for _, c := range [][2]string{{"#twin@fixture", "#twin"}, {"#twin", "#twin@fixture"}, {"#worker@fixture", "#worker@other"}, {"#worker@fixture", "#caller"}, {"owner@fixture", "owner"}} {
		var mismatch *IdentityMismatch
		if e := as(c[0], c[1]); !errors.As(e, &mismatch) {
			t.Errorf("%s expected as %s: %v, want IdentityMismatch", c[0], c[1], e)
		}
	}
}
