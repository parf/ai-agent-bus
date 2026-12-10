package main

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/parf/ai-agent-bus/internal/tlsdir"
)

// edgeBus is a fake daemon for the bus node's half: the owner's socket
// answers as parf, the shared one as whoever the token is.
type edgeBus struct {
	mu       sync.Mutex
	realm    string
	records  map[string]map[string]any
	tokens   map[string]string // token -> name
	minted   int
	register []map[string]any
	asWho    []string
	noToken  string // a name /token fails for
	caller   string // who a call without a token is
	inactive []map[string]any
}

func newEdgeBus(t *testing.T) (*edgeBus, *ownerClient) {
	t.Helper()
	b := &edgeBus{realm: "node", caller: "parf", tokens: map[string]string{}, records: map[string]map[string]any{
		"parf":  {"name": "parf", "kind": "user"},
		"alice": {"name": "alice", "kind": "user"},
		"#tool": {"name": "#tool", "kind": "agent", "owner": "parf"},
	}}
	dir := shortSocketDir(t)
	for _, name := range []string{"owner.sock", "bus.sock"} {
		l, err := listenTestUnix(t, filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		srv := &http.Server{Handler: b}
		go srv.Serve(l)
		t.Cleanup(func() { srv.Close() })
	}
	return b, newOwnerClientAt(filepath.Join(dir, "owner.sock"))
}

func (b *edgeBus) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	b.mu.Lock()
	defer b.mu.Unlock()
	who := b.caller
	if tok := r.Header.Get("X-Agent-Bus-Token"); tok != "" {
		if who = b.tokens[tok]; who == "" {
			http.Error(w, "bad token", http.StatusUnauthorized)
			return
		}
	}
	var body map[string]any
	if r.Body != nil {
		json.NewDecoder(r.Body).Decode(&body)
	}
	switch r.Method + " " + r.URL.Path {
	case "GET /status":
		json.NewEncoder(w).Encode(map[string]string{"you": who, "realm": b.realm})
	case "GET /inactive":
		json.NewEncoder(w).Encode(b.inactive)
	case "GET /lookup":
		rec, ok := b.records[r.URL.Query().Get("name")]
		if !ok {
			http.NotFound(w, r)
			return
		}
		json.NewEncoder(w).Encode(rec)
	case "POST /token":
		b.minted++
		name, _ := body["name"].(string)
		if name == b.noToken {
			http.Error(w, "no", http.StatusInternalServerError)
			return
		}
		tok := hex.EncodeToString([]byte(fmt.Sprintf("tok-%d-%s", b.minted, name)))
		b.tokens[tok] = name
		json.NewEncoder(w).Encode(map[string]string{"token": tok})
	case "POST /register":
		name, _ := body["name"].(string)
		taken := b.records[name] != nil
		for _, rec := range b.inactive {
			taken = taken || rec["name"] == name
		}
		if taken {
			http.Error(w, "name taken", http.StatusConflict)
			return
		}
		b.register = append(b.register, body)
		b.asWho = append(b.asWho, who)
		body["owner"] = who
		b.records[name] = body
		w.Write([]byte("{}"))
	default:
		http.NotFound(w, r)
	}
}

// captureStderr runs f with os.Stderr going to a file and returns what f
// wrote there.
func captureStderr(t *testing.T, f func()) string {
	t.Helper()
	file, err := os.Create(filepath.Join(t.TempDir(), "stderr"))
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stderr
	os.Stderr = file
	defer func() { os.Stderr = old }()
	f()
	b, err := os.ReadFile(file.Name())
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestEdgeIssueCreatesTheRunnerAsTheNodeOwnerAndWritesItsTokenOnce(t *testing.T) {
	fake, bus := newEdgeBus(t)
	var out bytes.Buffer
	var err error
	stderr := captureStderr(t, func() { err = edgeIssue(bus, "edge1", "", false, &out, false, false) })
	if err != nil {
		t.Fatal(err)
	}
	want := "parf"
	if len(fake.register) != 1 || fake.register[0]["name"] != "#runner@edge1" || fake.asWho[0] != want {
		t.Fatalf("register %v as %v, want #runner@edge1 as %s", fake.register, fake.asWho, want)
	}
	if allow, _ := json.Marshal(fake.register[0]["allow"]); string(allow) != `["@owner"]` {
		t.Fatalf("allow %s", allow)
	}
	token := strings.TrimSpace(out.String())
	if fake.tokens[token] != "#runner@edge1" || strings.Count(out.String(), "\n") != 1 {
		t.Fatalf("stdout %q is not the runner's one token", out.String())
	}
	if strings.Contains(stderr, token) {
		t.Fatalf("the token reached stderr: %q", stderr)
	}

	// A second run mints nothing and writes nothing to stdout.
	out.Reset()
	minted := fake.minted
	stderr = captureStderr(t, func() { err = edgeIssue(bus, "edge1", "", false, &out, false, false) })
	if err != nil || out.Len() != 0 || fake.minted != minted || len(fake.register) != 1 {
		t.Fatalf("second run: err %v, stdout %q, minted %d->%d, registers %d", err, out.String(), minted, fake.minted, len(fake.register))
	}
	if !strings.Contains(stderr, "token --rotate") {
		t.Fatalf("second run does not say how to replace the token: %q", stderr)
	}
}

func TestEdgeIssueSaysHowToHandOverWhenNoTokenComes(t *testing.T) {
	fake, bus := newEdgeBus(t)
	fake.noToken = "#runner@edge1"
	var out bytes.Buffer
	var err error
	captureStderr(t, func() { err = edgeIssue(bus, "edge1", "", false, &out, false, false) })
	if err == nil || len(fake.register) != 1 || out.Len() != 0 {
		t.Fatalf("err %v, registers %d, stdout %q", err, len(fake.register), out.String())
	}
	if !strings.Contains(err.Error(), "exists now") || !strings.Contains(err.Error(), "agent-bus token --rotate '#runner@edge1' |") {
		t.Fatalf("the refusal does not say how to hand the token over: %v", err)
	}
}

func TestEdgeIssueRefusals(t *testing.T) {
	for _, c := range []struct {
		name, host string
		terminal   bool
		taken      map[string]any
		inactive   map[string]any
		want       string
	}{
		{name: "bus realm", host: "node", want: "this bus's own realm"},
		{name: "not lowercase", host: "Edge1", want: "is a realm"},
		{name: "not a realm", host: "edge/1", want: "is a realm"},
		{name: "template", host: "edge1/x", want: "is a realm"},
		{name: "terminal", host: "edge1", terminal: true, want: "is a terminal"},
		{name: "someone else's", host: "edge1", taken: map[string]any{"name": "#runner@edge1", "kind": "agent", "owner": "alice"}, want: "409 name taken"},
		{name: "retired", host: "edge1", taken: map[string]any{"name": "#runner@edge1", "kind": "agent", "owner": "parf", "status": "retired"}, want: "reactivate it first"},
		{name: "retired, listed inactive", host: "edge1", inactive: map[string]any{"name": "#runner@edge1", "kind": "agent", "owner": "parf", "status": "retired"}, want: "reactivate it first"},
		{name: "inactive, someone else's", host: "edge1", inactive: map[string]any{"name": "#runner@edge1", "kind": "agent", "owner": "alice", "status": "down"}, want: "409 name taken"},
		{name: "not an agent", host: "edge1", taken: map[string]any{"name": "#runner@edge1", "kind": "service", "owner": "parf"}, want: "409 name taken"},
	} {
		t.Run(c.name, func(t *testing.T) {
			fake, bus := newEdgeBus(t)
			if c.taken != nil {
				fake.records["#runner@edge1"] = c.taken
			}
			if c.inactive != nil {
				fake.inactive = []map[string]any{c.inactive}
			}
			var out bytes.Buffer
			var err error
			captureStderr(t, func() { err = edgeIssue(bus, c.host, "", false, &out, c.terminal, false) })
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("err %v, want %q", err, c.want)
			}
			if len(fake.register) != 0 || out.Len() != 0 {
				t.Fatalf("a refusal registered %v or wrote %q", fake.register, out.String())
			}
		})
	}
}

func TestEdgeIssueToATerminalWithPrintTokenAndDryRun(t *testing.T) {
	fake, bus := newEdgeBus(t)
	var out bytes.Buffer
	var err error
	captureStderr(t, func() { err = edgeIssue(bus, "edge1", "", true, &out, true, false) })
	if err != nil || len(fake.register) != 0 || out.Len() != 0 {
		t.Fatalf("dry run: err %v, registers %v, stdout %q", err, fake.register, out.String())
	}
	captureStderr(t, func() { err = edgeIssue(bus, "edge1", "", false, &out, true, true) })
	if err != nil || len(fake.register) != 1 || out.Len() == 0 {
		t.Fatalf("--print-token: err %v, registers %v, stdout %q", err, fake.register, out.String())
	}
}

func TestReadEdgeTokenNeverEchoesItsInput(t *testing.T) {
	good := strings.Repeat("ab", 32)
	if got, err := readEdgeToken(strings.NewReader(good + "\n")); err != nil || got != good {
		t.Fatalf("got %q, %v", got, err)
	}
	for _, in := range []string{"", " \n", "secret-not-hex", good + " " + good, "zz" + good, strings.Repeat("a", edgeTokenMax+1), strings.Repeat("a", edgeTokenMax) + "\n\n"} {
		_, err := readEdgeToken(strings.NewReader(in))
		if err == nil {
			t.Fatalf("%.20q accepted", in)
		}
		if strings.TrimSpace(in) != "" && strings.Contains(err.Error(), strings.TrimSpace(in)[:8]) {
			t.Fatalf("the error repeats the input: %v", err)
		}
	}
}

func TestEdgeWhoAcceptsOnlyThisBoxsEdgeRunner(t *testing.T) {
	const token = "c0ffee"
	you := ""
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/status" || r.Header.Get("X-Agent-Bus-Token") != token {
			http.Error(w, "no", http.StatusUnauthorized)
			return
		}
		json.NewEncoder(w).Encode(map[string]string{"you": you, "realm": "node"})
	}))
	defer srv.Close()
	hosts := []string{"edge1.example.com", "edge1"}
	for _, c := range []struct{ you, token, want string }{
		{"#runner@edge1", token, ""},
		{"#runner@EDGE1.example.com", token, ""},
		{"#runner@edge1", "beef", "does not accept the token"},
		{"#runner@node", token, "own host runner"},
		{"#runner@edge2", token, "this box is"},
		{"#runner/ops@edge1", token, "not an edge runner"},
		{"#slack@edge1", token, "not an edge runner"},
		{"parf", token, "not an edge runner"},
		{"runner@edge1", token, "not an edge runner"},
		{"#runner/runner@edge1", token, "not an edge runner"},
	} {
		you = c.you
		host, err := edgeWho(srv.URL, c.token, "", hosts)
		if c.want == "" {
			if err != nil || !strings.EqualFold(host, strings.TrimPrefix(c.you, "#runner@")) {
				t.Fatalf("%s: host %q, err %v", c.you, host, err)
			}
			continue
		}
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Fatalf("%s with %s: err %v, want %q", c.you, c.token, err, c.want)
		}
		if strings.Contains(err.Error(), c.token) {
			t.Fatalf("the error carries the token: %v", err)
		}
	}
}

func TestEdgeUnitPointsAtTheRemoteBus(t *testing.T) {
	pin := "sha256:" + strings.Repeat("ab", 32)
	if unit := edgeUnit("/usr/bin/agent-bus-runner", "https://bus.example.com:6767", ""); strings.Contains(unit, "FINGERPRINT") {
		t.Fatalf("an unpinned unit carries a pin:\n%s", unit)
	}
	unit := edgeUnit("/usr/bin/agent-bus-runner", "https://bus.example.com:6767", pin)
	for _, want := range []string{"Wants=network-online.target\n", "After=network-online.target\n", "Environment=AGENT_BUS_ADDR=https://bus.example.com:6767\nEnvironment=AGENT_BUS_TLS_FINGERPRINT=" + pin + "\nEnvironmentFile="} {
		if !strings.Contains(unit, want) {
			t.Fatalf("unit lacks %q:\n%s", want, unit)
		}
	}
	if strings.Contains(unit, "agent-busd") {
		t.Fatalf("an edge unit wants a local daemon:\n%s", unit)
	}
}

func TestEdgeBusAddressFitsAUnitLine(t *testing.T) {
	for _, ok := range []string{"http://10.0.0.1:6767", "https://bus.example.com", "https://[::1]:6767/", "https://bus.example.com/ab"} {
		if !edgeBusAddr.MatchString(ok) {
			t.Fatalf("%s refused", ok)
		}
	}
	for _, bad := range []string{"", "bus.example.com", "ftp://bus", "/run/bus.sock", "https://bus example", "https://bus\"x", "https://bus%0a", "https://bus\\x", "https://bus\nExecStart=/bin/sh"} {
		if edgeBusAddr.MatchString(bad) {
			t.Fatalf("%q accepted", bad)
		}
	}
}

func TestEdgePlanNeverTouchesTheRecord(t *testing.T) {
	p, err := runnerFor(hostRunnerRole, "", "")
	if err != nil {
		t.Fatal(err)
	}
	p.edge, p.name = true, "#runner@edge1"
	for _, record := range []bool{true, false} {
		st := runnerState{record: record, recordKind: "agent"}
		plan, err := runnerPlan("install", p, st, "unit", false, runnerOps{token: "ab"})
		if err != nil {
			t.Fatal(err)
		}
		var says []string
		for _, a := range plan {
			says = append(says, a.say)
		}
		all := strings.Join(says, "\n")
		if !strings.Contains(all, "runner.env with #runner@edge1's token") || strings.Contains(all, "create #runner") {
			t.Fatalf("install plan, record %v:\n%s", record, all)
		}
	}
	var plan []action
	st := runnerState{record: true, recordKind: "agent", account: true, enabled: true}
	if plan, err = runnerPlan("uninstall", p, st, "unit", false, runnerOps{}); err != nil {
		t.Fatal(err)
	}
	for _, a := range plan {
		if strings.Contains(a.say, "from the bus") {
			t.Fatalf("an edge uninstall removes the bus record: %s", a.say)
		}
	}
	if !strings.Contains(p.installLine(), "--bus") {
		t.Fatalf("install line %q", p.installLine())
	}
}

func TestEdgeEnvValid(t *testing.T) {
	for _, c := range []struct {
		held, token string
		want        bool
	}{{"", "", false}, {"", "ab", false}, {"ab", "", true}, {"ab", "ab", true}, {"ab", "cd", false}} {
		if got := edgeEnvValid(c.held, c.token); got != c.want {
			t.Fatalf("held %q token %q: %v", c.held, c.token, got)
		}
	}
}

func TestEdgeCommandTakesOnlyItsOwnFlags(t *testing.T) {
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"--runner", "edge", "--host", "edge1", "--bus", "http://x"}, "not --bus"},
		{[]string{"--runner", "edge", "--host", "edge1", "--purge"}, "not --purge"},
		{[]string{"--runner", "edge"}, "needs --host"},
		{[]string{"--runner", "edge", "--host", "edge1", "--for", "Bad Name"}, "plain name"},
		{[]string{"--runner", "edge", "--host", "edge1", "--for", "alice"}, "the node Owner's socket"},
		{[]string{"--runner", "edge", "--host", "edge1", "--fingerprint", "ab"}, "not --fingerprint"},
		{[]string{"--runner", "install", "--bus", "http://x", "--host", "edge1"}, "not --host"},
		{[]string{"--runner", "install", "--bus", "http://x", "--for", "alice"}, "not --for"},
		{[]string{"--runner", "install", "--bus", "http://x", "--print-token"}, "not --print-token"},
		{[]string{"--runner", "enable", "--bus", "http://x", "--purge"}, "--purge goes with --runner uninstall"},
		{[]string{"--runner", "install", "--bus", "unix:/x", "--dry-run"}, "an https:// address"},
		{[]string{"--runner", "install", "--bus", "https://bus", "--fingerprint", "sha256:00", "--dry-run"}, "--fingerprint \"sha256:00\""},
		{[]string{"--runner", "edge-it", "--bus", "http://x", "--dry-run"}, "the verbs are"},
	} {
		fs := flag.NewFlagSet("t", flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		verb := fs.String("runner", "", "")
		host := fs.String("host", "", "")
		addr := fs.String("bus", "", "")
		person := fs.String("for", "", "")
		pin := fs.String("fingerprint", "", "")
		print := fs.Bool("print-token", false, "")
		purge := fs.Bool("purge", false, "")
		dry := fs.Bool("dry-run", false, "")
		if err := fs.Parse(c.args); err != nil {
			t.Fatal(err)
		}
		err := edgeCommand(fs, *verb, *host, *addr, *pin, *person, *print, *purge, *dry)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Fatalf("%v: err %v, want %q", c.args, err, c.want)
		}
	}
}

// setupFromUnit sends --runner edge and --runner with --bus to the edge
// command, and refuses the edge flags without --runner.
func TestSetupDispatchesTheEdgeFlags(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("edge runners are Linux setup's")
	}
	if os.Geteuid() == 0 {
		t.Skip("the purge case expects a non-root run")
	}
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"--host", "edge1"}, "go with --runner"},
		{[]string{"--bus", "http://x"}, "go with --runner"},
		{[]string{"--print-token"}, "go with --runner"},
		{[]string{"--runner", "edge", "--host", "edge1", "--name", "ops"}, "--runner edge takes"},
		{[]string{"--runner", "install", "--bus", "http://x", "--name", "ops"}, "--runner with --bus takes"},
	} {
		saved, savedFlags := os.Args, flag.CommandLine
		os.Args = append([]string{"agent-bus-setup"}, c.args...)
		flag.CommandLine = flag.NewFlagSet(os.Args[0], flag.ContinueOnError)
		flag.CommandLine.SetOutput(io.Discard)
		dir := t.TempDir()
		err := setupFromUnit(filepath.Join(dir, "none.service"), filepath.Join(dir, "tls"), nil)
		os.Args, flag.CommandLine = saved, savedFlags
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Fatalf("%v: err %v, want %q", c.args, err, c.want)
		}
	}
}

func TestEdgeBusIsHTTPSOrLoopback(t *testing.T) {
	pin := "sha256:" + strings.Repeat("ab", 32)
	for _, c := range []struct{ addr, pin, want string }{
		{"https://bus.example.com:6767", "", ""},
		{"https://10.0.0.1:6767", pin, ""},
		{"http://127.0.0.1:6767", "", ""},
		{"http://[::1]:6767", "", ""},
		{"http://localhost:6767", "", ""},
		{"http://10.0.0.1:6767", "", "in the clear"},
		{"http://bus.example.com", "", "in the clear"},
		{"http://localhost.example.com", "", "in the clear"},
		{"http://127.0.0.1:6767", pin, "pins an https:// bus"},
		{"ftp://bus", "", "an https:// address"},
	} {
		err := checkEdgeBus(c.addr, c.pin)
		if c.want == "" && err != nil || c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)) {
			t.Fatalf("%s pin %q: err %v, want %q", c.addr, c.pin, err, c.want)
		}
	}
}

func TestEdgePinTakesWhatTokenFingerprintPrints(t *testing.T) {
	want := "sha256:" + strings.Repeat("ab", 32)
	for _, in := range []string{want, strings.Repeat("AB", 32), "sha256:" + strings.TrimSuffix(strings.Repeat("ab:", 32), ":"), " " + want + "\n"} {
		if got, err := edgePin(in); err != nil || got != want {
			t.Fatalf("%q: %q, %v", in, got, err)
		}
	}
	for _, bad := range []string{"", "sha256:", "sha256:" + strings.Repeat("ab", 31), "sha256:" + strings.Repeat("ab", 33), "sha256:" + strings.Repeat("zz", 32), "sha256:" + strings.Repeat("ab", 32) + "a", want + "\nExecStart=/bin/sh"} {
		if got, err := edgePin(bad); err == nil {
			t.Fatalf("%q accepted as %q", bad, got)
		}
	}
}

func TestEdgeWhoPinsTheBusCertificate(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]string{"you": "#runner@edge1", "realm": "node"})
	}))
	defer srv.Close()
	pin := tlsdir.FingerprintDER(srv.Certificate().Raw)
	if host, err := edgeWho(srv.URL, "ab", pin, []string{"edge1"}); err != nil || host != "edge1" {
		t.Fatalf("pinned: %q, %v", host, err)
	}
	other := "sha256:" + strings.Repeat("00", 32)
	if _, err := edgeWho(srv.URL, "ab", other, []string{"edge1"}); err == nil || !strings.Contains(err.Error(), "not the pinned") {
		t.Fatalf("a wrong pin: %v", err)
	}
	if _, err := edgeWho(srv.URL, "ab", "", []string{"edge1"}); err == nil {
		t.Fatal("an unpinned self-signed bus was trusted")
	}
}

func TestEdgeCommandTakesThePinFromTheEnvironment(t *testing.T) {
	t.Setenv("AGENT_BUS_TLS_FINGERPRINT", "sha256:00")
	fs := flag.NewFlagSet("t", flag.ContinueOnError)
	fs.Parse(nil)
	err := edgeCommand(fs, "install", "", "https://bus", "", "", false, false, true)
	if err == nil || !strings.Contains(err.Error(), `--fingerprint "sha256:00"`) {
		t.Fatalf("err %v", err)
	}
}

func TestEdgeBoxHoldsNoBusState(t *testing.T) {
	dir := t.TempDir()
	socket, unit := filepath.Join(dir, "bus.sock"), filepath.Join(dir, "agent-bus-runner.service")
	if err := edgeBoxFree(socket, unit); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(unit, []byte(edgeUnit("/usr/bin/agent-bus-runner", "https://bus", "")), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := edgeBoxFree(socket, unit); err != nil {
		t.Fatalf("an edge's own unit: %v", err)
	}
	if err := os.WriteFile(unit, []byte(hostUnit("/usr/bin/agent-bus-runner")), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := edgeBoxFree(socket, unit); err == nil || !strings.Contains(err.Error(), "own host runner") {
		t.Fatalf("a bus node's host runner: %v", err)
	}
	os.Remove(unit)
	if err := os.WriteFile(socket, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := edgeBoxFree(socket, unit); err == nil || !strings.Contains(err.Error(), "runs a bus") {
		t.Fatalf("a local bus: %v", err)
	}
}

func TestEdgeWhoFollowsNoRedirect(t *testing.T) {
	var leaked string
	elsewhere := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		leaked = r.Header.Get("X-Agent-Bus-Token")
		json.NewEncoder(w).Encode(map[string]string{"you": "#runner@edge1", "realm": "node"})
	}))
	defer elsewhere.Close()
	bus := httptest.NewServer(http.RedirectHandler(elsewhere.URL+"/status", http.StatusFound))
	defer bus.Close()
	if _, err := edgeWho(bus.URL, "c0ffee", "", []string{"edge1"}); err == nil || !strings.Contains(err.Error(), "302") {
		t.Fatalf("a redirect was followed: %v", err)
	}
	if leaked != "" {
		t.Fatalf("the token reached the redirect's target")
	}
}

func TestEdgeIssueByAPersonOrForOne(t *testing.T) {
	for _, c := range []struct{ name, caller, forPerson, want string }{
		{"a person who is not the Owner", "alice", "", "alice"},
		{"the Owner for a person", "parf", "alice", "alice"},
	} {
		t.Run(c.name, func(t *testing.T) {
			fake, bus := newEdgeBus(t)
			fake.caller = c.caller
			var out bytes.Buffer
			var err error
			captureStderr(t, func() { err = edgeIssue(bus, "edge1", c.forPerson, false, &out, false, false) })
			if err != nil || len(fake.register) != 1 || fake.asWho[0] != c.want {
				t.Fatalf("err %v, registered %v as %v, want as %s", err, fake.register, fake.asWho, c.want)
			}
			if fake.tokens[strings.TrimSpace(out.String())] != "#runner@edge1" {
				t.Fatalf("stdout %q", out.String())
			}
			// A second run by the same person reuses it.
			out.Reset()
			captureStderr(t, func() { err = edgeIssue(bus, "edge1", c.forPerson, false, &out, false, false) })
			if err != nil || out.Len() != 0 || len(fake.register) != 1 {
				t.Fatalf("second run: %v, %q", err, out.String())
			}
		})
	}
}

func TestTheCallerClientCarriesThePersonsToken(t *testing.T) {
	var got string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Get("X-Agent-Bus-Token")
		w.Write([]byte(`{"you":"alice","realm":"node"}`))
	}))
	defer srv.Close()
	t.Setenv("AGENT_BUS_ADDR", srv.URL)
	t.Setenv("AGENT_BUS_TOKEN", "c0ffee")
	s, err := readStatus(newCallerClient().call("GET", "/status", nil))
	if err != nil || s.You != "alice" || got != "c0ffee" {
		t.Fatalf("%+v %v, token %q", s, err, got)
	}
}
