package app

import (
	"bytes"
	"context"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"
)

// foreign runs a Python program as another account of this machine, without
// being root: in a user namespace of its own, on one of the ids that
// /etc/subuid gives this account. It may still pass this account's 0700
// directories, so that only the check of who is at the other end is left.
func foreign(t *testing.T, program string, args ...string) *exec.Cmd {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	t.Cleanup(cancel)
	as := []string{"--map-auto", "--map-root-user", "--", "python3", "-c", `
import ctypes, os, socket, sys
def other():
    ctypes.CDLL(None).prctl(8, 1, 0, 0, 0)  # PR_SET_KEEPCAPS
    os.setgroups([]); os.setresgid(5, 5, 5); os.setresuid(5, 5, 5)
    class H(ctypes.Structure): _fields_ = [("v", ctypes.c_uint32), ("pid", ctypes.c_int)]
    class D(ctypes.Structure): _fields_ = [("e", ctypes.c_uint32), ("p", ctypes.c_uint32), ("i", ctypes.c_uint32)]
    if ctypes.CDLL(None).capset(ctypes.byref(H(0x20080522, 0)), (D * 2)(D(2, 2, 0), D(0, 0, 0))): sys.exit("capset")  # CAP_DAC_OVERRIDE
s = socket.socket(socket.AF_UNIX)
` + program}
	probe := exec.CommandContext(ctx, "unshare", append(as[:4:4], "-c", "import os; os.setresuid(5, 5, 5)")...)
	if out, err := probe.CombinedOutput(); err != nil {
		t.Skipf("NOT TESTED: no other account can be had here without root: %v %s", err, out)
	}
	cmd := exec.CommandContext(ctx, "unshare", append(as, args...)...)
	cmd.Stderr = os.Stderr
	return cmd
}

func TestAConnectorTellsAnotherAccountNothing(t *testing.T) {
	w := newWorld(t)
	w.noBackend = true
	check(t, os.Mkdir(w.place.Dir, 0700))
	spy := foreign(t, `
s.bind(sys.argv[1])
os.chmod(sys.argv[1], 0o666)
other()
s.listen(9)
print("listens", flush=True)
s.settimeout(3)
got = b""
n = 0
try:
    while True:
        c, _ = s.accept(); n += 1
        c.settimeout(1)
        try: got += c.recv(1 << 16)
        except OSError: pass
except OSError: pass
print(n, len(got), flush=True)
`, w.place.Socket())
	out, err := spy.StdoutPipe()
	check(t, err)
	check(t, spy.Start())
	ready := make([]byte, len("listens\n"))
	if _, err := io.ReadFull(out, ready); err != nil {
		t.Fatal(err)
	}
	one := w.session("#one@h")
	hello := one.hello()
	rest, err := io.ReadAll(out)
	check(t, err)
	check(t, spy.Wait())
	calls, bytes, _ := strings.Cut(strings.TrimSpace(string(rest)), " ")
	if n, _ := strconv.Atoi(calls); n < 1 || bytes != "0" {
		t.Errorf("another account's socket was called %s times and told %s bytes; it must be called and told nothing", calls, bytes)
	}
	if got := one.find(func(l line) bool { return string(l.ID) == strconv.Itoa(hello) && l.Result.Instructions != "" }); len(got) != 0 {
		t.Errorf("the session was served: %q", got[0].raw)
	}
}

func TestABackendHearsNoOtherAccount(t *testing.T) {
	w := newWorld(t)
	one := w.begins("#one@h")
	got, err := foreign(t, `
other()
s.connect(sys.argv[1])
s.settimeout(5)
try: s.sendall(b"x" * 100)
except OSError: pass
try: print("told", len(s.recv(1 << 16)))
except ConnectionResetError: print("told", 0)
`, w.place.Socket()).Output()
	if string(got) != "told 0\n" || err != nil {
		t.Errorf("another account's connection ended with %q, %v", got, err)
	}
	if log, _ := os.ReadFile(w.place.Log()); !bytes.Contains(log, []byte("a connection from another account was closed")) {
		t.Errorf("the backend's log says nothing of it:\n%s", log)
	}
	one.tool("#bus", "ab_ls", nil)
}

// About 7 MB for each session is accepted, so this only has to notice that the
// backend keeps something of every call.
func TestTheBackendDoesNotGrowWithItsCalls(t *testing.T) {
	w := newWorld(t)
	one := w.begins("#one@h")
	pid, _ := w.backend()
	size := func() int {
		out, err := exec.Command("ps", "-o", "rss=", "-p", strconv.Itoa(pid)).Output()
		check(t, err)
		kib, err := strconv.Atoi(strings.TrimSpace(string(out)))
		check(t, err)
		return kib >> 10
	}
	value := strings.Repeat("v", 32<<10)
	calls := func(n int) {
		for range n / 10 {
			var ids []int
			for range 10 {
				ids = append(ids, one.calls("ab_kv_set", map[string]any{"record": "#one@h", "name": "k", "value": value}))
			}
			for _, id := range ids {
				if l := one.answer(id); l.Result.IsError || len(l.Result.Content) == 0 {
					t.Fatalf("a call is answered %q", l.raw)
				}
			}
			one.mu.Lock()
			one.lines = nil
			one.mu.Unlock()
		}
	}
	calls(500)
	before := size()
	calls(2000) // 64 MB of requests
	if after := size(); after > before+24 {
		t.Errorf("the backend had %d MB after 500 calls, and %d MB after 2,000 more", before, after)
	} else {
		t.Logf("%d MB, then %d MB", before, after)
	}
}
