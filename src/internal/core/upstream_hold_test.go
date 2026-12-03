package core

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/parf/ai-agent-bus/internal/ports"
	"github.com/parf/ai-agent-bus/internal/protocol"
)

// S3: core tells the upstream exactly which mounts to hold, after checking
// every mount rule again; the upstream connects to those and nothing else
// (Plans/R1.0-Release/federation.md, A1 and A3).

type fakeUpstream struct {
	mu     sync.Mutex
	holds  [][]ports.Mount
	online map[string]bool
	// sent is every message forwarded, and forward, when set, answers a
	// forward in place of accepting it as r<n>.
	sent    []ports.Outbound
	forward func(context.Context, ports.Mount, ports.Outbound, func(string) error) error
	// kv and lock answer a key-value or lock operation in place of the
	// remote, and ops is every one carried.
	kv   func(ports.KVOp) (ports.KVReply, error)
	lock func(context.Context, ports.LockOp) error
	ops  []any
	// replies is each call's reply topic, by the id the remote took it as.
	replies map[string]string
}

func (f *fakeUpstream) KV(ctx context.Context, m ports.Mount, op ports.KVOp) (ports.KVReply, error) {
	f.mu.Lock()
	f.ops = append(f.ops, op)
	hook := f.kv
	f.mu.Unlock()
	if hook == nil {
		return ports.KVReply{}, nil
	}
	return hook(op)
}

func (f *fakeUpstream) Lock(ctx context.Context, m ports.Mount, op ports.LockOp) error {
	f.mu.Lock()
	f.ops = append(f.ops, op)
	hook := f.lock
	f.mu.Unlock()
	if hook == nil {
		return nil
	}
	return hook(ctx, op)
}

// carried is every key-value and lock operation the mount carried.
func (f *fakeUpstream) carried() []any {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]any{}, f.ops...)
}

func (f *fakeUpstream) Forward(ctx context.Context, m ports.Mount, out ports.Outbound, accepted func(string) error) error {
	f.mu.Lock()
	f.sent = append(f.sent, out)
	n, hook := len(f.sent), f.forward
	f.mu.Unlock()
	took := func(id string) error {
		f.mu.Lock()
		if f.replies == nil {
			f.replies = map[string]string{}
		}
		f.replies[id] = out.Reply
		f.mu.Unlock()
		return accepted(id)
	}
	if hook != nil {
		return hook(ctx, m, out, took)
	}
	return took(fmt.Sprintf("%x", n))
}

// reply is the reply topic of the call the remote took as id.
func (f *fakeUpstream) reply(id string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.replies[id]
}

// said is an answer to the call the remote took as id, as an agent answers
// (docs/04-messaging.md#reply-routing): body under the call's reply topic,
// with no re.
func (f *fakeUpstream) said(id, body string) ports.Answer {
	return ports.Answer{Topic: f.reply(id), Body: body}
}

func (f *fakeUpstream) forwarded() []ports.Outbound {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]ports.Outbound{}, f.sent...)
}

func (f *fakeUpstream) Hold(ms []ports.Mount) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.holds = append(f.holds, append([]ports.Mount{}, ms...))
}

func (f *fakeUpstream) State(prefix string) ports.MountState {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.online[prefix] {
		return ports.MountOnline
	}
	return ports.MountOffline
}

func (f *fakeUpstream) set(prefix string, up bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.online == nil {
		f.online = map[string]bool{}
	}
	f.online[prefix] = up
}

func (f *fakeUpstream) held(t *testing.T) []ports.Mount {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.holds) == 0 {
		t.Fatal("the upstream was never told what to hold")
	}
	return f.holds[len(f.holds)-1]
}

func (f *fakeUpstream) every() []ports.Mount {
	f.mu.Lock()
	defer f.mu.Unlock()
	var all []ports.Mount
	for _, h := range f.holds {
		all = append(all, h...)
	}
	return all
}

func TestNoMountHoldsNothing(t *testing.T) {
	b, _, _ := transferBus(t, "boss")
	up := &fakeUpstream{}
	b.Upstream(up)
	if got := up.held(t); len(got) != 0 {
		t.Fatalf("a bus with no mount holds %+v", got)
	}
}

func TestTheUpstreamHoldsEachUsableMountAndDropsAGoneOne(t *testing.T) {
	b := mountBus(t)
	up := &fakeUpstream{}
	b.Upstream(up)
	// Each change of what is held for a prefix is a new incarnation; a mount
	// held as before keeps its own.
	g := ports.Mount{Prefix: "g", Addr: mountAddr, Token: "sentinel-one", Gen: recordID(t, b, "mount/g"), Inc: 1}
	if got := up.held(t); !reflect.DeepEqual(got, []ports.Mount{g}) {
		t.Fatalf("held %+v, want %+v", got, []ports.Mount{g})
	}
	const pin = "sha256:" + "ab"
	if _, err := b.Configure("mount/g", "boss", json.RawMessage(`{"pin":"`+pin+`","aliases":{}}`)); err != nil {
		t.Fatal(err)
	}
	g.Pin, g.Inc = pin, 2
	if got := up.held(t); !reflect.DeepEqual(got, []ports.Mount{g}) {
		t.Fatalf("after the pin, held %+v, want %+v", got, []ports.Mount{g})
	}
	// A mount with no token yet is not held, and is no error.
	if _, err := b.Register(protocol.Record{Name: "mount/h", Owner: "boss", Kind: protocol.KindService, Addr: "https://other.example:7777/", Proto: MountProtocol}); err != nil {
		t.Fatal(err)
	}
	if got := up.held(t); !reflect.DeepEqual(got, []ports.Mount{g}) {
		t.Fatalf("a mount with no token is held: %+v", got)
	}
	if _, err := b.SetSecret("mount/h", "boss", "MOUNT_TOKEN=sentinel-h"); err != nil {
		t.Fatal(err)
	}
	h := ports.Mount{Prefix: "h", Addr: "https://other.example:7777", Token: "sentinel-h", Gen: recordID(t, b, "mount/h"), Inc: 3}
	if got := up.held(t); !reflect.DeepEqual(got, []ports.Mount{g, h}) {
		t.Fatalf("held %+v, want %+v", got, []ports.Mount{g, h})
	}
	inactive := protocol.StatusInactive
	if _, err := b.Manage("boss", Management{Name: "mount/h", Status: &inactive}); err != nil {
		t.Fatal(err)
	}
	if got := up.held(t); !reflect.DeepEqual(got, []ports.Mount{g}) {
		t.Fatalf("an inactive mount is held: %+v", got)
	}
	if err := b.Unregister("mount/g", "boss"); err != nil {
		t.Fatal(err)
	}
	if got := up.held(t); len(got) != 0 {
		t.Fatalf("after its unregister, held %+v", got)
	}
}

// A mount is held while it is live, as every record is served: a suspended
// Owner closes it, and the Owner's return opens it again.
func TestAMountIsHeldOnlyWhileItsOwnerIsActive(t *testing.T) {
	b := mountBus(t)
	up := &fakeUpstream{}
	b.Upstream(up)
	if got := up.held(t); len(got) != 1 || got[0].Prefix != "g" {
		t.Fatalf("mount/g is not held: %+v", got)
	}
	// The daemon Owner stays active, so the mount's Owner, boss, hands the
	// daemon to nxt, who suspends boss.
	if _, err := b.TransferDaemonOwner("boss", "nxt"); err != nil {
		t.Fatal(err)
	}
	if _, err := b.SetUserState("nxt", "boss", protocol.StatusInactive); err != nil {
		t.Fatal(err)
	}
	if got := up.held(t); len(got) != 0 {
		t.Fatalf("a mount whose Owner is suspended is held: %+v", got)
	}
	if _, err := b.SetUserState("nxt", "boss", protocol.StatusActive); err != nil {
		t.Fatal(err)
	}
	if got := up.held(t); len(got) != 1 || got[0].Prefix != "g" {
		t.Fatalf("mount/g is not held again once its Owner is back: %+v", got)
	}
}

// A mount the rules do not allow is never held, whatever its record says, and
// the journal names it and the rule once; no line repeats its token.
func TestAMountThatBreaksARuleIsNeverHeld(t *testing.T) {
	b := mountBus(t)
	j := &reports{}
	b.Journal(j)
	up := &fakeUpstream{}
	b.Upstream(up)
	const value = "sentinel-unusable"
	for _, c := range []struct{ name, addr, rule string }{
		{"mount/w", "http://remote.example:7777", "not https://"},
		{"mount/r@elsewhere", mountAddr, "names no mount prefix"},
		{"mount/n", "https:///status", "names no host"},
		// The user part is the token itself: the line that refuses it does
		// not repeat the address.
		{"mount/u", "https://boss:" + value + "@remote.example:7777", "carries a user"},
		{"mount/q", "https://remote.example:7777/?to=elsewhere", "carries a query or fragment"},
		{"mount/e", "https://remote.example:7777/?", "carries a query or fragment"},
		{"mount/f", "https://remote.example:7777/#elsewhere", "carries a query or fragment"},
		// net/http dials an internationalized host as xn--…, never the host
		// the upstream would allow: it is refused here, and says how to write it.
		{"mount/i", "https://bücher.example:7777", "write the host in ASCII (xn--"},
		// A zone names an interface of this host, not a remote one.
		{"mount/z", "https://[fe80::1%25eth0]:7777", "names a scoped IPv6 address: write it without its %zone"},
	} {
		if _, err := b.Register(protocol.Record{Name: c.name, Owner: "boss", Kind: protocol.KindService, Addr: c.addr, Proto: MountProtocol}); err != nil {
			t.Fatal(err)
		}
		if _, err := b.SetSecret(c.name, "boss", "MOUNT_TOKEN="+value); err != nil {
			t.Fatal(err)
		}
		// Another change to a mount syncs again, and says nothing new.
		if _, err := b.Configure(c.name, "boss", json.RawMessage(`{}`)); err != nil {
			t.Fatal(err)
		}
		n := 0
		j.mu.Lock()
		for _, line := range j.lines {
			if strings.Contains(line, c.name+" is not used as a mount") && strings.Contains(line, c.rule) {
				n++
			}
		}
		j.mu.Unlock()
		if n != 1 {
			t.Errorf("%s journalled %d times for %q, want once: %q", c.name, n, c.rule, j.lines)
		}
	}
	for _, m := range up.every() {
		if m.Token == value {
			t.Errorf("an unusable mount was held: %+v", m)
		}
	}
	// A held mount, its token set, that a settings edit makes unusable is
	// dropped, and the line that says why is written with the Secret there
	// to repeat: it does not.
	if _, err := b.Register(protocol.Record{Name: "mount/v", Owner: "boss", Kind: protocol.KindService, Addr: mountAddr, Proto: MountProtocol}); err != nil {
		t.Fatal(err)
	}
	if _, err := b.SetSecret("mount/v", "boss", "MOUNT_TOKEN="+value+"-v"); err != nil {
		t.Fatal(err)
	}
	if got := up.held(t); len(got) != 2 || got[1].Prefix != "v" {
		t.Fatalf("mount/v is not held beside mount/g: %+v", got)
	}
	plain := "http://remote.example:7777"
	if _, err := b.Manage("boss", Management{Name: "mount/v", Addr: &plain}); err != nil {
		t.Fatal(err)
	}
	if got := up.held(t); len(got) != 1 || got[0].Prefix != "g" {
		t.Fatalf("mount/v is still held over http://: %+v", got)
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	said := false
	for _, line := range j.lines {
		if strings.Contains(line, value) {
			t.Errorf("the journal repeats a mount's token: %q", line)
		}
		said = said || strings.Contains(line, "mount/v is not used as a mount")
	}
	if !said {
		t.Errorf("the journal does not say mount/v is not used: %q", j.lines)
	}
}

// A stored mount that breaks a rule loads (TestAStoredMountThatBreaksTheRulesStillLoads)
// and is never held: a token in its Configuration goes nowhere, and the
// startup warning is not said twice.
func TestAStoredMountThatBreaksARuleIsNeverHeld(t *testing.T) {
	b := mountBus(t)
	for _, name := range []string{"mount/k", "mount/m"} {
		if _, err := b.Register(protocol.Record{Name: name, Owner: "boss", Kind: protocol.KindService, Addr: mountAddr, Proto: MountProtocol}); err != nil {
			t.Fatal(err)
		}
	}
	saved := b.Snapshot()
	const value = "sentinel-in-store"
	for i, r := range saved.Records {
		switch r.Name {
		case "mount/g":
			saved.Records[i].Secret = "MOUNT_TOKEN=" + value + "\nOTHER=x"
		case "mount/k":
			saved.Records[i].Config = json.RawMessage(`{"MOUNT_TOKEN":"` + value + `"}`)
		case "mount/m":
			saved.Records[i].Secret = "MOUNT_TOKEN=" + value
			saved.Records[i].Proto = "https"
		}
	}
	fresh, j, up := New(), &reports{}, &fakeUpstream{}
	fresh.Journal(j)
	if err := fresh.Restore(saved); err != nil {
		t.Fatal(err)
	}
	fresh.Upstream(up)
	if got := up.held(t); len(got) != 0 {
		t.Fatalf("stored mounts that break a rule are held: %+v", got)
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	for _, line := range j.lines {
		if strings.Contains(line, value) {
			t.Errorf("the journal repeats a stored token: %q", line)
		}
		if strings.Contains(line, "is not used as a mount") {
			t.Errorf("the startup warning is said again: %q", line)
		}
	}
}
