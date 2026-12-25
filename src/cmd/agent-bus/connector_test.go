package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/parf/ai-agent-bus/internal/lightclient/backend"
	clientlink "github.com/parf/ai-agent-bus/internal/lightclient/link"
)

func TestConnectorStartsItsOwnExecutableInTheSelectedPlace(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_RUNTIME_DIR", "/a value of the environment")
	// Without a place the connector chooses the session's.
	for _, dir := range []string{"", filepath.Join(t.TempDir(), "private place")} {
		want := []string{exe, "client-backend"}
		if dir != "" {
			want = append(want, "--dir="+dir)
		}
		cfg, err := connectorConfig(want[2:])
		if err != nil || cfg.Place.Dir != dir || !slices.Equal(cfg.Command, want) {
			t.Fatalf("directory %q: got %q %q, %v", dir, cfg.Place.Dir, cfg.Command, err)
		}
		if !strings.HasPrefix(cfg.Searched, "$XDG_RUNTIME_DIR/agent-bus/bus.sock, /") || strings.Contains(cfg.Searched, "a value") {
			t.Errorf("a session without a bus is told %q", cfg.Searched)
		}
	}
	for _, args := range [][]string{{"--dir="}, {"--dir=relative"}, {"--dir", "/tmp"}, {"--dir=/one", "--dir=/two"}, {"/tmp"}, {"--unknown"}} {
		if _, err := clientPlace(args); err == nil {
			t.Errorf("accepted %q", args)
		}
	}
}

// Only the attach runs, so the bus needs to prove a name and nothing more.
type connectorBus struct{ closed *atomic.Bool }

func (connectorBus) Who(context.Context) (string, error) { return "#parent@h", nil }
func (connectorBus) Take(context.Context, string) (backend.Taken, error) {
	panic("a refused fork must not read")
}
func (connectorBus) Confirm(context.Context, string) error { return nil }
func (connectorBus) Follow(backend.Client)                 {}
func (b connectorBus) Close()                              { b.closed.Store(true) }

// Run the CLI against a real backend with one name held. Discovery has to
// select the scratch bus even though the environment points elsewhere.
// Where nothing names a session nobody expects a bus, and the connector leaves
// as today's face does. A session that is named and cannot be served is loud.
func TestConnectorIsQuietOnlyWhereNothingNamesASession(t *testing.T) {
	const quiet = "agent-bus: no launcher session and no token here; nothing to serve\n"
	const loud = "connector: cannot read the private launcher session file; restart this session\n"
	broken := filepath.Join(t.TempDir(), "bus-env.json")
	if err := os.WriteFile(broken, []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		names, says string
		code        int
	}{
		{"AGENT_BUS_FACE=light", quiet, 0},
		{"AGENT_BUS_SESSION_FILE=", quiet, 0},
		{"AGENT_BUS_TOKEN=session-token", loud, 1},
		{"AGENT_BUS_SESSION_FILE=" + broken + "-is-gone", loud, 1},
		{"AGENT_BUS_SESSION_FILE=" + broken, loud, 1},
	} {
		dir := filepath.Join(t.TempDir(), "client")
		cmd := exec.Command(os.Args[0], "-test.run=^TestSessionFileMainFixture$")
		cmd.Env = []string{tc.names, "AB_SESSION_FILE_FIXTURE=1", "AB_SESSION_FILE_ARGS=connector\x1f--dir=" + dir,
			"AB_GO_TEST_HOST_XDG_RUNTIME_DIR=" + os.Getenv("AB_GO_TEST_HOST_XDG_RUNTIME_DIR")}
		var out, says bytes.Buffer
		cmd.Stdout, cmd.Stderr = &out, &says
		_ = cmd.Run()
		if code := cmd.ProcessState.ExitCode(); code != tc.code || says.String() != tc.says || strings.Contains(out.String(), "jsonrpc") {
			t.Errorf("%s: exit %d, says %q, answers %q; want exit %d and %q", tc.names, code, says.String(), out.String(), tc.code, tc.says)
		}
		if _, err := os.Stat(dir); !os.IsNotExist(err) {
			t.Errorf("%s: it made a place for a backend: %v", tc.names, err)
		}
	}
}

// Without --dir the launcher's variable says which backend. The session's file is
// broken, so that no start comes as far as this account's own backend.
func TestConnectorAsksTheLaunchersVariableForItsBackend(t *testing.T) {
	broken := filepath.Join(t.TempDir(), "bus-env.json")
	if err := os.WriteFile(broken, []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	for release, says := range map[string]string{
		"/x":    "connector: AGENT_BUS_LIGHT_RELEASE is not a release; restart this session\n",
		"0.0.1": "connector: cannot read the private launcher session file; restart this session\n",
	} {
		cmd := exec.Command(os.Args[0], "-test.run=^TestSessionFileMainFixture$")
		cmd.Env = []string{"AGENT_BUS_SESSION_FILE=" + broken, "AGENT_BUS_LIGHT_RELEASE=" + release, "AB_SESSION_FILE_FIXTURE=1", "AB_SESSION_FILE_ARGS=connector",
			"AB_GO_TEST_HOST_XDG_RUNTIME_DIR=" + os.Getenv("AB_GO_TEST_HOST_XDG_RUNTIME_DIR")}
		var got bytes.Buffer
		cmd.Stderr = &got
		_ = cmd.Run()
		if cmd.ProcessState.ExitCode() != 1 || got.String() != says {
			t.Errorf("%q: exit %d, says %q", release, cmd.ProcessState.ExitCode(), got.String())
		}
	}
}

// A launcher asks before it starts a session, whatever the environment says.
func TestConnectorSaysThatItHandsMessagesOver(t *testing.T) {
	cmd := exec.Command(os.Args[0], "-test.run=^TestSessionFileMainFixture$")
	cmd.Env = []string{"AGENT_BUS_SESSION_FILE=/nowhere", "AB_SESSION_FILE_FIXTURE=1", "AB_SESSION_FILE_ARGS=connector\x1f--hands-over",
		"AB_GO_TEST_HOST_XDG_RUNTIME_DIR=" + os.Getenv("AB_GO_TEST_HOST_XDG_RUNTIME_DIR")}
	if out, err := cmd.Output(); err != nil || !strings.HasPrefix(string(out), "yes\n") {
		t.Errorf("%q, %v", out, err)
	}
}

func TestConnectorDiscoversTheBusAndLeavesTheParentOnAFailedFork(t *testing.T) {
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	base, err := filepath.EvalSymlinks("/tmp")
	check(err)
	root, err := os.MkdirTemp(base, "connector-")
	check(err)
	defer os.RemoveAll(root)
	addr := filepath.Join(root, "agent-bus", "bus.sock")
	check(os.Mkdir(filepath.Dir(addr), 0700))
	bus, err := net.Listen("unix", addr)
	check(err)
	defer bus.Close()
	check(os.Chmod(addr, 0600))
	var asked atomic.Int32
	launcher := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/fork" {
			asked.Add(1)
		}
		w.WriteHeader(http.StatusConflict)
	}))
	defer launcher.Close()
	p := clientlink.Place{Dir: root}
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: p.Socket(), Net: "unix"})
	check(err)
	var attaches atomic.Int32
	var parentClosed atomic.Bool
	b := backend.New(backend.Options{Place: p, Open: func(a clientlink.Attach) (backend.Client, error) {
		first := attaches.Add(1) == 1
		if a.Addr != addr || a.Token.Reveal() != "session-token" || a.Name != "#parent@h" {
			t.Error("wrong bus or identity at attach")
			return nil, backend.ErrCredential
		}
		if !first && (a.RuntimeID == "" || !a.TakeOver) {
			t.Error("the fixture did not exercise inherited take-over")
		}
		if first {
			return connectorBus{&parentClosed}, nil
		}
		return connectorBus{new(atomic.Bool)}, nil
	}})
	ctx, stop := context.WithTimeout(t.Context(), 10*time.Second)
	done := make(chan error, 1)
	go func() { done <- b.Serve(ctx, listener) }()
	defer func() { stop(); check(<-done) }()
	parent, err := p.Dial()
	check(err)
	defer parent.Close()
	check(parent.SetDeadline(time.Now().Add(8 * time.Second)))
	wire := clientlink.New(parent, clientlink.Connector)
	check(wire.Attach(clientlink.Attach{Level: clientlink.Level, Name: "#parent@h", Addr: addr, Token: clientlink.NewSecret("session-token"), Attachment: "parent"}))
	piece, err := wire.Next()
	check(err)
	if piece.Type != clientlink.TypeAttached {
		t.Fatal("parent did not attach")
	}
	file := filepath.Join(root, "bus-env.json")
	data, err := json.Marshal(map[string]string{
		"AGENT_BUS_NAME": "#parent@h", "AGENT_BUS_TOKEN": "session-token", "AGENT_BUS_SESSION_ID": "parent", "AGENT_BUS_TAKEOVER": "1",
		"AGENT_BUS_CONTROL_ADDR": launcher.URL, "AGENT_BUS_CONTROL_TOKEN": "control-token",
	})
	check(err)
	check(os.WriteFile(file, data, 0600))
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestSessionFileMainFixture$")
	cmd.Env = []string{
		"AB_SESSION_FILE_FIXTURE=1", "AB_SESSION_FILE_ARGS=connector\x1f--dir=" + root,
		"AGENT_BUS_SESSION_FILE=" + file, "CLAUDE_CODE_SESSION_ID=11111111-2222-3333-4444-555555555555",
		"AGENT_BUS_TOKEN=ambient", "AGENT_BUS_ADDR=/unused", "XDG_RUNTIME_DIR=" + root,
		"AB_GO_TEST_HOST_XDG_RUNTIME_DIR=" + os.Getenv("AB_GO_TEST_HOST_XDG_RUNTIME_DIR"),
	}
	in, err := cmd.StdinPipe()
	check(err)
	out, err := cmd.StdoutPipe()
	check(err)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	check(cmd.Start())
	defer func() {
		in.Close()
		if err := cmd.Wait(); err != nil {
			t.Errorf("connector: %v %s", err, stderr.String())
		}
	}()
	lines := bufio.NewReader(out)
	for id, method := range []string{"initialize", "tools/call"} {
		_, err = fmt.Fprintf(in, `{"jsonrpc":"2.0","id":%d,"method":%q}`+"\n", id, method)
		check(err)
		line, err := lines.ReadString('\n')
		check(err)
		if !strings.Contains(line, "#parent@h is already read by another session") {
			t.Fatalf("%s did not report the held name", method)
		}
	}
	if parentClosed.Load() {
		t.Fatal("the parent lost its attachment")
	}
	if asked.Load() != 1 || attaches.Load() != 2 {
		t.Fatalf("%d fork requests, %d attaches", asked.Load(), attaches.Load())
	}
}
