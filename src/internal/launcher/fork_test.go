package launcher

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestAFork(t *testing.T) {
	o := newOffice(t)
	h, _ := o.renamable()
	fork := func(id string) (int, string) {
		return h.post("/fork", "Bearer "+h.control.key, `{"id":"`+id+`"}`)
	}
	before := fileEnv(t, h.File())
	const first, second = mine + ".job", mine + ".job.2"
	const noon = "33333333-3333-4333-8333-333333333333"
	for id, want := range map[string]string{night: first} {
		if status, said := fork(id); status != 200 || said != want {
			t.Fatal(status, said)
		}
	}
	file := func(id string) string { return filepath.Join(h.Dir, "fork-"+id+".json") }
	env := fileEnv(t, file(night))
	if you, err := o.client(env["AGENT_BUS_TOKEN"]).Who(t.Context()); you != first || err != nil || env["AGENT_BUS_NAME"] != first {
		t.Error("the fork's file is for", you, env["AGENT_BUS_NAME"], err)
	}
	if info, err := os.Stat(file(night)); err != nil || info.Mode().Perm() != 0o600 {
		t.Error(info.Mode(), err)
	}
	if _, takes := env["AGENT_BUS_TAKEOVER"]; takes || env["AGENT_BUS_RESET_PROOF"] == "" || env["AGENT_BUS_RESET_PROOF"] == before["AGENT_BUS_RESET_PROOF"] || env["AGENT_BUS_CONTROL_ADDR"] != before["AGENT_BUS_CONTROL_ADDR"] {
		t.Error("the fork can take a name or reset its parent, or does not reach the launcher")
	}
	if now := fileEnv(t, h.File()); now["AGENT_BUS_NAME"] != mine || now["AGENT_BUS_TOKEN"] != before["AGENT_BUS_TOKEN"] || h.known() != mine || o.bound("s") != mine {
		t.Error("the session itself has changed")
	}
	if o.bound("s+"+night) != first || !h.Locks.Holds(nameLock(first)) || o.records()[first].Descr != before["AGENT_BUS_DESCR"] {
		t.Errorf("the binding is %s, the record %+v", o.bound("s+"+night), o.records()[first])
	}
	// The same fork again has its name, another one a number.
	if status, said := fork(night); status != 200 || said != first {
		t.Error(status, said)
	}
	if status, said := fork(morning); status != 200 || said != second {
		t.Error(status, said)
	}
	// A failure leaves the forks that are there alone.
	for _, path := range []string{"/register", "/token", "/status"} {
		o.fail(path, 0, refusedHow)
		if name, err := h.Fork(night); err == nil {
			t.Error(path, name)
		}
		if name, err := h.Fork(noon); err == nil {
			t.Error(path, name)
		}
		o.fail("", 0, "")
		if len(o.records()) != 3 || !h.Locks.Holds(nameLock(first)) || o.bound("s+"+night) != first || o.bound("s+"+noon) != "" {
			t.Errorf("%s: %d records, the first fork's binding %q, the refused one's %q", path, len(o.records()), o.bound("s+"+night), o.bound("s+"+noon))
		}
	}

	// A fork can be taken over, and the session goes on.
	handsOver(t)
	next, err := OpenLocks(h.Bindings)
	if err != nil {
		t.Fatal(err)
	}
	defer next.Close()
	if taken, err := takeOver(t.Context(), next, filepath.Dir(h.Dir), first, func(string) {}); !taken || err != nil {
		t.Fatal(taken, err)
	}
	if fileEnv(t, file(night))["AGENT_BUS_LOST"] != "1" || o.bound("s+"+night) != "" || !next.Holds(nameLock(first)) || h.Locks.Holds(nameLock(first)) {
		t.Error("the fork is not told, or its name has not moved")
	}
	if h.lost.Load() != 0 || fileEnv(t, h.File())["AGENT_BUS_LOST"] == "1" || fileEnv(t, file(morning))["AGENT_BUS_LOST"] == "1" || !h.Locks.Holds(nameLock(mine)) {
		t.Error("the session or its other fork has lost its name too")
	}
	if lines := h.lines(); !strings.Contains(lines[len(lines)-1], first+", a fork of this session, was taken over") {
		t.Error(lines)
	}
	h.moving = true
	if name, err := h.Fork(noon); err == nil || !strings.Contains(err.Error(), "nothing was forked") {
		t.Error("in a reset:", name, err)
	}
}

// Neither a rename nor a fork holds up the end of the program or of the launcher while
// the bus is silent.
func TestTheEndDuringARename(t *testing.T) {
	for what, end := range map[string]func(*holding){
		"the program": func(h *holding) { h.exited(); h.stopped() },
		"a signal":    func(h *holding) { h.End() },
	} {
		for how, ask := range map[string]func(*holding) (string, error){
			"rename": func(h *holding) (string, error) { return h.Rename("after") },
			"fork":   func(h *holding) (string, error) { return h.Fork(night) },
		} {
			o := newOffice(t)
			h, _ := o.renamable()
			label := h.Label
			o.fail("/register", 0, stallHow)
			done := make(chan error, 1)
			go func() { _, err := ask(h); done <- err }()
			<-o.stall
			from := time.Now()
			end(h)
			if took := time.Since(from); took > giveBackWait+time.Second {
				t.Error(what, "waits", took, "for the", how)
			}
			if err := <-done; err == nil {
				t.Error("the", how, "goes on")
			}
			o.fail("", 0, "")
			h.is(o, mine, label)
		}
	}
}
