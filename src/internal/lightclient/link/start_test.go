package link

import (
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestAPlaceIsThisAccountsAlone(t *testing.T) {
	root, err := os.MkdirTemp("", "lk-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(root)
	good := filepath.Join(root, "good")
	loose, linked, file := filepath.Join(root, "loose"), filepath.Join(root, "linked"), filepath.Join(root, "file")
	if err := os.Mkdir(loose, 0750); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(good, 0700); err != nil {
		t.Fatal(err)
	}
	_ = os.Symlink(good, linked)
	_ = os.WriteFile(file, nil, 0600)
	for name, dir := range map[string]string{"open to its group": loose, "a link": linked, "a file": file,
		"too long": filepath.Join(root, strings.Repeat("x", 100))} {
		if _, err := (Place{dir}).Dial("/bin/true"); err == nil {
			t.Errorf("a directory that is %s was used", name)
		}
	}
	p := Place{good}
	if err := os.WriteFile(p.Socket(), []byte("not a socket"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Dial("/bin/true"); err == nil {
		t.Error("a plain file at the socket's path was dialed")
	}
	if b, _ := os.ReadFile(p.Socket()); string(b) != "not a socket" {
		t.Error("a file that is not a socket was removed")
	}
	os.Remove(p.Socket())
	if _, err := p.Dial("true"); err == nil {
		t.Error("a backend was started from a path looked up in the environment")
	}
	if _, err := p.Dial("/nonexistent"); err == nil {
		t.Error("a start that failed was not reported")
	}
	if _, err := os.Lstat(p.Socket()); !os.IsNotExist(err) {
		t.Errorf("a failed start left its socket: %v", err)
	}
}

func TestAServedSocketIsDialedNotReplaced(t *testing.T) {
	root, err := os.MkdirTemp("", "lk-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(root)
	p := Place{root}
	l, err := net.Listen("unix", p.Socket())
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	c, err := p.Dial() // no command: starting one would fail
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if uid, err := PeerUID(c); err != nil || uid != os.Geteuid() {
		t.Errorf("the peer is %d: %v", uid, err)
	}
	a, _ := DefaultPlace()
	t.Setenv("HOME", root)
	t.Setenv("XDG_RUNTIME_DIR", root)
	if b, err := DefaultPlace(); err != nil || a != b {
		t.Errorf("the place follows the environment: %v, %v (%v)", a, b, err)
	}
	// Sessions of 1.1.31 and before wait there for the backend they start.
	if filepath.Base(a.Dir) != "client" {
		t.Errorf("the place without a release is now %v", a)
	}
	if v, err := VersionPlace("1.2.3"); err != nil || v.Dir != a.Dir+"-1.2.3" {
		t.Errorf("release 1.2.3 has %v, %v", v, err)
	}
}

// The program itself, not this test's: agent-bus holds C code that runs before
// main, and an environment it cannot take ends the backend with nothing said.
func TestTheBuiltProgramComesUpInTheEnvironmentItIsGiven(t *testing.T) {
	root, err := os.MkdirTemp("", "lk-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(root)
	program := filepath.Join(root, "agent-bus")
	if out, err := exec.Command("go", "build", "-o", program, "github.com/parf/ai-agent-bus/cmd/agent-bus").CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	p := Place{filepath.Join(root, "b")}
	if err := os.Mkdir(p.Dir, 0700); err != nil {
		t.Fatal(err)
	}
	c, err := p.Dial(program, "--version")
	if err != nil {
		t.Fatal(err)
	}
	c.Close()
	var log []byte
	for end := time.Now().Add(20 * time.Second); time.Now().Before(end) && !strings.Contains(string(log), "build_info"); time.Sleep(10 * time.Millisecond) {
		if log, _ = os.ReadFile(p.Log()); strings.Contains(string(log), "SIGSEGV") {
			break
		}
	}
	if !strings.Contains(string(log), "build_info") {
		t.Errorf("it did not come up: %.300s", log)
	}
}
