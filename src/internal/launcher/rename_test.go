package launcher

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/parf/ai-agent-bus/internal/busclient"
	"github.com/parf/ai-agent-bus/internal/protocol"
)

// renamable is a session whose program runs and whose name the launcher chose.
func (o *office) renamable() (*holding, *listed) {
	o.t.Helper()
	h, titles := o.hold("s", nil), &listed{has: map[string]string{}}
	h.Start = &Claim{Runtime: "claude", Cwd: "/home/work", Dial: func(_, token string) (*busclient.Client, error) {
		return busclient.New(busclient.Options{Addr: o.URL, Token: token})
	}}
	h.Self, h.Label = h.named.Bus, h.named.Label
	h.Titles = &titling{of: titles}
	h.running()
	o.t.Cleanup(func() { h.Self.Close() })
	return h, titles
}

type titling = titles

// is checks all that says which name the session has.
func (h *holding) is(o *office, name, label string) {
	o.t.Helper()
	env, records := fileEnv(o.t, h.File()), o.records()
	if env["AGENT_BUS_NAME"] != name || h.known() != name || o.bound("s") != name {
		o.t.Errorf("the file says %s, the launcher %s, the binding %s; want %s", env["AGENT_BUS_NAME"], h.known(), o.bound("s"), name)
	}
	if you, err := o.client(env["AGENT_BUS_TOKEN"]).Who(o.t.Context()); you != name || err != nil {
		o.t.Errorf("the token in the file is %q's: %v", you, err)
	}
	if _, there := records[name]; !there || !h.Locks.Holds(nameLock(name)) || !h.Locks.Holds("label:"+label) || h.Label != label {
		o.t.Errorf("%s: record %v, its lock %v, label %q", name, there, h.Locks.Holds(nameLock(name)), h.Label)
	}
	locks, err := filepath.Glob(filepath.Join(o.dir, "*.lock"))
	if err != nil || len(locks) != 2 {
		o.t.Errorf("%d locks: %v", len(locks), err)
	}
}

func TestARename(t *testing.T) {
	o := newOffice(t)
	h, titles := o.renamable()
	if _, err := h.Owner.Post(t.Context(), "/manage", nil, map[string]any{"name": mine, "descr": "pays the bills"}); err != nil {
		t.Fatal(err)
	}
	tags := o.records()[mine].Tags
	rename := func(body, want string) {
		t.Helper()
		if status, said := h.post("/rename", "Bearer "+h.control.key, body); status != 200 || said != want {
			t.Fatalf("%d %s; want %s", status, said, want)
		}
	}
	const desk = "#claude/billing-desk"
	rename(`{"name":" Billing\nDesk "}`, "registered as "+desk+" (Billing Desk); released "+mine)
	h.is(o, desk, "Billing Desk")
	records := o.records()
	if _, there := records[mine]; there || records[desk].Descr != "pays the bills" || fileEnv(t, h.File())["AGENT_BUS_DESCR"] != "pays the bills" || !slices.Equal(records[desk].Tags, tags) {
		t.Errorf("records: %+v", records)
	}
	if titles.has["s"] != "Billing Desk" {
		t.Error("the conversation is called", titles.has["s"])
	}
	rename(`{"name":"Billing Desk"}`, "registered as "+desk+" (Billing Desk); address unchanged")
	h.is(o, desk, "Billing Desk")

	// Without a name it is what the person calls the conversation. A name that
	// another session has gets a number, until that one is gone.
	if _, err := h.Owner.Post(t.Context(), "/register", nil, map[string]any{"name": "#claude/ledger", "kind": "agent", "descr": "Ledger"}); err != nil {
		t.Fatal(err)
	}
	titles.has["s"] = "Ledger"
	rename(`{}`, "registered as #claude/ledger.2 (Ledger #2); released "+desk)
	h.is(o, "#claude/ledger.2", "Ledger #2")
	rename(`{}`, "registered as #claude/ledger.2 (Ledger #2); address unchanged")
	if err := h.Owner.Unregister(t.Context(), "#claude/ledger"); err != nil {
		t.Fatal(err)
	}
	rename(`{}`, "registered as #claude/ledger (Ledger); released #claude/ledger.2")
	h.is(o, "#claude/ledger", "Ledger")

	// A message that waits keeps the old address.
	if _, err := h.Owner.Send(t.Context(), protocol.Envelope{To: "#claude/ledger", Body: "wait"}); err != nil {
		t.Fatal(err)
	}
	if status, said := h.post("/rename", "Bearer "+h.control.key, `{"name":"next"}`); status != 200 || !strings.Contains(said, "; kept #claude/ledger: ") || o.records()["#claude/ledger"].Queued != 1 {
		t.Error(status, said)
	}
	h.is(o, "#claude/next", "next")

	// The name can be taken over like the first one, and the old one not from here.
	if l, err := OpenLocks(Bindings{dir: o.dir}); err != nil {
		t.Fatal(err)
	} else if ok, err := l.Lock(nameLock("#claude/ledger")); !ok || err != nil {
		t.Error("the old name is still held:", err)
	} else {
		l.Close()
	}
}

// Whatever fails, the session has the name from before, and nothing of the new one is left.
func TestARenameThatFails(t *testing.T) {
	for _, what := range []string{"/ls", "/ls 1", "/ls 3", "/register", "/token", "/status", "title", "binding", "file"} {
		t.Run(what, func(t *testing.T) {
			o := newOffice(t)
			h, titles := o.renamable()
			label := h.Label
			titles.has["s"] = "before"
			path, _, _ := strings.Cut(what, " ")
			switch what {
			case "/ls 1", "/ls 3":
				o.fail(path, int(what[4]-'0'), refusedHow)
			case "title":
				titles.fail, titles.late = []error{nil, errors.New("no answer")}, true
			case "binding":
				h.Bindings.dir = filepath.Join(o.dir, "nowhere")
			case "file":
				if err := os.Chmod(h.Dir, 0o500); err != nil {
					t.Fatal(err)
				}
			default:
				o.fail(path, 0, refusedHow)
			}
			said, err := h.Rename("after")
			if err == nil {
				t.Fatal(said)
			}
			o.fail("", 0, "")
			h.Bindings.dir = o.dir
			if err := os.Chmod(h.Dir, 0o700); err != nil {
				t.Fatal(err)
			}
			h.is(o, mine, label)
			if _, there := o.records()["#claude/after"]; there && what != "/ls" {
				t.Error("the new name's record is left:", err, h.lines())
			}
			if titles.has["s"] != "before" {
				t.Error("the conversation is called", titles.has["s"])
			}
			if said, err := h.Rename("after"); err != nil || !strings.Contains(said, "#claude/after (after)") {
				t.Error("once more:", said, err)
			}
		})
	}
}

func TestNoRename(t *testing.T) {
	for want, set := range map[string]func(*holding, *listed){
		"AGENT_BUS_NAME pins this address":  func(h *holding, _ *listed) { h.Start.Explicit = mine },
		"it is not renamed":                 func(h *holding, _ *listed) { h.AskAI = true },
		"was taken over":                    func(h *holding, _ *listed) { h.env["AGENT_BUS_LOST"] = "1" },
		"a reset of this session":           func(h *holding, _ *listed) { h.moving = true },
		"the launcher is stopping":          func(h *holding, _ *listed) { h.End() },
		"the session is between runs":       func(h *holding, _ *listed) { h.stopped() },
		"has not opened this conversation":  func(_ *holding, l *listed) { l.fail = []error{ErrNotNow} },
		"Rename the session first, or pass": func(*holding, *listed) {},
	} {
		o := newOffice(t)
		h, titles := o.renamable()
		label := h.Label
		set(h, titles)
		if said, err := h.Rename(""); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %q, %v", want, said, err)
		}
		h.is(o, mine, label)
	}
}

// Claude's own file says the title at once, and the next Claude is started with it.
func TestTheTitleInClaudesFile(t *testing.T) {
	c := &Claude{transcripts: t.TempDir()}
	if err := c.SetTitle(context.Background(), "s", "first"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(c.file("s")); !errors.Is(err, os.ErrNotExist) {
		t.Error("a conversation without a file gets one:", err)
	}
	if err := os.WriteFile(c.file("s"), []byte("{\"type\":\"user\"}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := c.SetTitle(context.Background(), "s", `say "hi" <b>`); err != nil {
		t.Fatal(err)
	}
	if title, err := c.Title(context.Background(), "s"); title != `say "hi" <b>` || err != nil {
		t.Error(title, err)
	}
	if args := c.titled(nil, "s"); args[0] != `--name=say "hi" <b>` {
		t.Error(args)
	}
}
