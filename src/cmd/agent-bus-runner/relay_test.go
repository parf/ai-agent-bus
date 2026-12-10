package main

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/parf/ai-agent-bus/internal/api"
	"github.com/parf/ai-agent-bus/internal/sandbox"
	"github.com/parf/ai-agent-bus/internal/tlsdir"
)

func TestARunnerOnATCPBusGivesAgentsTheRelay(t *testing.T) {
	host := filepath.Join(shortSocketDir(t), "runner")
	r := &runner{name: "#runner@edge1", addr: "https://bus.example.com:6767", host: host, say: io.Discard}
	stop, err := r.startRelay()
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	want := filepath.Join(host, "relay", "bus.sock")
	if r.childAddr() != want {
		t.Fatalf("an agent is given %q, not the relay %q", r.childAddr(), want)
	}
	st, err := os.Stat(want)
	if err != nil || st.Mode()&os.ModeSocket == 0 || st.Mode().Perm() != 0o600 {
		t.Fatalf("relay socket %v, %v", st, err)
	}
	if dir, err := os.Stat(filepath.Dir(want)); err != nil || dir.Mode().Perm() != 0o700 {
		t.Fatalf("relay directory %v, %v", dir, err)
	}
	stop()
	if _, err := os.Lstat(want); !os.IsNotExist(err) {
		t.Fatalf("the relay outlived its stop: %v", err)
	}
}

func TestARunnerOnALocalSocketNeedsNoRelay(t *testing.T) {
	host := filepath.Join(t.TempDir(), "runner")
	r := &runner{addr: "/run/agent-bus/bus.sock", host: host, say: io.Discard}
	stop, err := r.startRelay()
	if err != nil {
		t.Fatal(err)
	}
	stop()
	if r.childAddr() != "/run/agent-bus/bus.sock" {
		t.Fatalf("an agent is given %q", r.childAddr())
	}
	if _, err := os.Lstat(filepath.Join(host, "relay")); !os.IsNotExist(err) {
		t.Fatalf("a relay was made for a local bus: %v", err)
	}
}

func TestARunnerRefusesABusAddressTheRelayCannotCarry(t *testing.T) {
	r := &runner{addr: "https://bus.example.com/ab", host: t.TempDir(), say: io.Discard}
	if _, err := r.startRelay(); err == nil || !strings.Contains(err.Error(), "host and port only") {
		t.Fatalf("err %v", err)
	}
}

// The proof: an agent in the default sandbox, its network off, reaches a
// TLS bus through the relay with its own token, and cannot reach the bus
// directly.
func TestASandboxedAgentReachesARemoteBusOnlyThroughTheRelay(t *testing.T) {
	if err := sandbox.ProbeBwrap(); err != nil {
		t.Skipf("the proof needs bubblewrap: %v", err)
	}
	if _, err := os.Stat("/usr/bin/curl"); err != nil {
		t.Skip("the proof's agent is curl")
	}
	bus := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("you=" + r.Header.Get(api.HeaderToken)))
	}))
	defer bus.Close()
	t.Setenv(api.PinEnv, tlsdir.FingerprintDER(bus.Certificate().Raw))
	root := shortSocketDir(t)
	r := &runner{name: "#runner@edge1", addr: bus.URL, host: filepath.Join(root, "runner"), say: io.Discard, ctx: context.Background()}
	stop, err := r.startRelay()
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	work := filepath.Join(r.host, "work", "probe")
	if err := os.MkdirAll(work, 0o700); err != nil {
		t.Fatal(err)
	}
	script := `curl -sS --max-time 5 --unix-socket "$AGENT_BUS_ADDR" -H "X-Agent-Bus-Token: $AGENT_BUS_TOKEN" http://bus/status; echo; ` +
		`if curl -sk --max-time 2 ` + bus.URL + `/status >/dev/null 2>&1; then echo direct=reached; else echo direct=refused; fi; ` +
		`echo "pin=${AGENT_BUS_TLS_FINGERPRINT-unset}"`
	s := &served{name: "#probe@edge1", bus: unconfiguredClient(), dir: root, work: work, cmd: "/bin/sh -c '" + script + "'", box: sandbox.Bwrap{}, jail: &jail{}}
	k := &keeper{r: r, s: s, token: "c0ffee"}
	if w, err := k.socketToWatch(); err != nil || w == nil || w.path != r.relay {
		t.Fatalf("the watched socket is %+v, %v, not the relay", w, err)
	}
	cmd, _, err := k.command()
	if err != nil {
		t.Fatal(err)
	}
	if args := strings.Join(cmd.Args, " "); !strings.Contains(args, "--bind "+r.relay+" "+r.relay) || strings.Contains(args, "--share-net") {
		t.Fatalf("the sandbox does not bind the relay alone: %s", args)
	}
	var out, stderr strings.Builder
	cmd.Stdout, cmd.Stderr = &out, &stderr
	done := make(chan error, 1)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("the agent failed: %v: %s", err, stderr.String())
		}
	case <-time.After(20 * time.Second):
		cmd.Process.Kill()
		t.Fatal("the agent did not finish")
	}
	got := out.String()
	for _, want := range []string{"you=c0ffee\n", "direct=refused\n", "pin=unset\n"} {
		if !strings.Contains(got, want) {
			t.Fatalf("the agent said %q, missing %q (stderr %s)", got, want, stderr.String())
		}
	}
}

func TestARunnerRepairsAnOpenRelayDirectory(t *testing.T) {
	host := filepath.Join(shortSocketDir(t), "runner")
	if err := os.MkdirAll(filepath.Join(host, "relay"), 0o755); err != nil {
		t.Fatal(err)
	}
	os.Chmod(filepath.Join(host, "relay"), 0o755)
	r := &runner{name: "#runner@edge1", addr: "https://bus.example.com", host: host, say: io.Discard}
	stop, err := r.startRelay()
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	if dir, err := os.Stat(filepath.Join(host, "relay")); err != nil || dir.Mode().Perm() != 0o700 {
		t.Fatalf("relay directory %v, %v", dir, err)
	}
}
