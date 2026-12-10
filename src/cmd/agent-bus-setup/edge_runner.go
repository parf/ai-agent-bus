package main

import (
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/user"
	"regexp"
	"strings"
	"time"

	"github.com/parf/ai-agent-bus/internal/api"
	"github.com/parf/ai-agent-bus/internal/protocol"
	"github.com/parf/ai-agent-bus/internal/tlsdir"
)

// Edge runners (M.6b, Plans/R1.2/runner.md#edge-runners). An edge box hosts
// agents and holds no bus state; its runner is #runner@<host>, the @ part
// naming the box. Setup has two halves:
//
//   - on the bus node, `--runner edge --host <host> [--for <person>]`
//     registers the record as any agent is registered, by the caller or, with
//     --for, by the node Owner for that person, and writes its token once;
//   - on the edge, `--runner install --bus <addr> [--fingerprint <pin>]`
//     reads that token from standard input and installs the host-runner
//     layout pointed at the bus, pinned to its certificate.
//
// The edge never registers or mints: it holds only the runner's own token.

// edgeCommand is --runner with --host or --bus: the bus node's issue, or
// one verb on an edge box. Each takes only its own flags.
func edgeCommand(fs *flag.FlagSet, verb, host, addr, pin, person string, printToken, purge, dry bool) error {
	takes := map[string]bool{"runner": true, "dry-run": true}
	which := "--runner edge takes --host, --for, --print-token and --dry-run"
	if verb == "edge" {
		takes["host"], takes["for"], takes["print-token"] = true, true, true
	} else {
		takes["bus"], takes["fingerprint"], takes["purge"] = true, true, true
		which = "--runner with --bus takes --fingerprint, --purge and --dry-run"
	}
	var contrary []string
	forSet := false
	fs.Visit(func(f *flag.Flag) {
		forSet = forSet || f.Name == "for"
		if !takes[f.Name] {
			contrary = append(contrary, "--"+f.Name)
		}
	})
	if len(contrary) != 0 {
		return fmt.Errorf("%s, not %s", which, strings.Join(contrary, ", "))
	}
	if verb != "edge" {
		if purge && verb != "uninstall" {
			return fmt.Errorf("--purge goes with --runner uninstall")
		}
		if pin == "" {
			pin = os.Getenv(api.PinEnv)
		}
		return edgeVerb(verb, addr, pin, purge, dry, os.Stdin)
	}
	if host == "" {
		return fmt.Errorf("--runner edge needs --host <host>, the edge box's name")
	}
	info, err := os.Stdout.Stat()
	terminal := err == nil && info.Mode()&os.ModeCharDevice != 0
	if !forSet {
		return edgeIssue(newCallerClient(), host, "", dry, os.Stdout, terminal, printToken)
	}
	if !personName.MatchString(person) {
		return fmt.Errorf("--for %q: a person is a plain name, a lowercase letter, then letters, digits, _ and -, at most 22 characters", person)
	}
	if !dry && os.Geteuid() != 0 {
		return fmt.Errorf("--for registers for another person through the node Owner's socket; run %s", sudoLine())
	}
	return edgeIssue(newOwnerClient(), host, person, dry, os.Stdout, terminal, printToken)
}

// edgeTokenMax bounds what standard input may carry: a token is short hex.
const edgeTokenMax = 4096

// edgeBusAddr is an address a unit's Environment= line can carry as is: an
// http or https URL, no space, quote, backslash or percent sign.
var edgeBusAddr = regexp.MustCompile(`^https?://[A-Za-z0-9._~\-\[\]:]+(/[A-Za-z0-9._~\-/]*)?$`)

// checkEdgeHost refuses a host that cannot be a realm.
func checkEdgeHost(host string) error {
	n, err := protocol.ParseName("#runner@" + host)
	if err != nil || n.Realm != host || n.Mount != "" || n.Template != "" {
		return fmt.Errorf("--host %q: an edge's host is a realm, lowercase letters, digits, '.', '_' and '-'", host)
	}
	return nil
}

// busStatus is who a call is and the bus's own realm.
type busStatus struct {
	You   string `json:"you"`
	Realm string `json:"realm"`
}

func readStatus(code int, out []byte, err error) (busStatus, error) {
	var s busStatus
	if err != nil {
		return s, err
	}
	if code != http.StatusOK || json.Unmarshal(out, &s) != nil || s.You == "" {
		return s, fmt.Errorf("the bus answered %d to status", code)
	}
	return s, nil
}

// ---------------------------------------------------------------- bus node

// edgeCaller is a caller of this node's daemon: the person's own credential,
// or with --for the node Owner's socket.
type edgeCaller interface {
	call(method, path string, body any) (int, []byte, error)
}

// callerClient is the person running setup, by their own credential: their
// token if AGENT_BUS_TOKEN holds one, else their account socket.
type callerClient struct {
	client      *http.Client
	base, token string
}

func newCallerClient() *callerClient {
	client, base := api.DialClient(os.Getenv("AGENT_BUS_ADDR"))
	return &callerClient{client: client, base: base, token: os.Getenv("AGENT_BUS_TOKEN")}
}

func (c *callerClient) call(method, path string, body any) (int, []byte, error) {
	var r io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		r = strings.NewReader(string(b))
	}
	req, err := http.NewRequest(method, c.base+path, r)
	if err != nil {
		return 0, nil, err
	}
	if c.token != "" {
		req.Header.Set(api.HeaderToken, c.token)
	}
	res, err := c.client.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer res.Body.Close()
	out, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	return res.StatusCode, out, nil
}

// edgeIssue registers #runner@<host> as an agent, as any agent is
// registered: by the caller, or with forPerson by the node Owner for that
// person. The daemon's registration, ACL and ownership decide; setup adds
// no rule of its own beyond the name. It writes the token to out once; a
// second run finds the person's record and mints nothing.
func edgeIssue(bus edgeCaller, host, forPerson string, dry bool, out io.Writer, outIsTerminal, printToken bool) error {
	if err := checkEdgeHost(host); err != nil {
		return err
	}
	s, err := readStatus(bus.call("GET", "/status", nil))
	if err != nil {
		return fmt.Errorf("read the bus status: %w", err)
	}
	if strings.EqualFold(host, s.Realm) {
		return fmt.Errorf("--host %s is this bus's own realm; an edge runner names another box", host)
	}
	person := s.You
	if forPerson != "" {
		person = forPerson
	}
	name := "#runner@" + host
	rec, exists, err := lookupWith(bus.call, name)
	if err != nil {
		return err
	}
	if !exists {
		rec, exists = inactiveWith(bus.call, name)
	}
	if exists && rec["owner"] == person && rec["kind"] == "agent" {
		if rec["status"] == "retired" {
			return fmt.Errorf("%s is retired; reactivate it first, then rotate its token: agent-bus token --rotate '%s'", name, name)
		}
		fmt.Fprintf(os.Stderr, "%s exists and is %s's; no token is issued again. To replace it: agent-bus token --rotate '%s'\n", name, person, name)
		return nil
	}
	if !dry && outIsTerminal && !printToken {
		return fmt.Errorf("the token goes to standard output, which is a terminal: pipe it to the edge's setup, or add --print-token")
	}
	if dry {
		fmt.Fprintf(os.Stderr, "would register %s as %s's agent, allowing @owner, and write its token to standard output\n", name, person)
		return nil
	}
	fmt.Fprintf(os.Stderr, "register %s as %s's agent, allowing @owner\n", name, person)
	record := map[string]any{
		"name": name, "kind": "agent", "allow": []string{"@owner"},
		"descr": "edge runner on " + host + ": " + runnerCalls,
	}
	if owner, ok := bus.(*ownerClient); ok && forPerson != "" {
		err = owner.mustAs(person, "register "+name, "POST", "/register", record)
	} else if code, body, cerr := bus.call("POST", "/register", record); cerr != nil {
		err = fmt.Errorf("register %s: %w", name, cerr)
	} else if code != http.StatusOK {
		err = fmt.Errorf("register %s: %d %s", name, code, strings.TrimSpace(string(body)))
	}
	if err != nil {
		return err
	}
	code, body, err := bus.call("POST", "/token", map[string]any{"name": name})
	var t struct{ Token string }
	if err != nil || code != http.StatusOK || json.Unmarshal(body, &t) != nil || t.Token == "" {
		return fmt.Errorf("%s exists now, but no token came for it (%d); hand one over with: agent-bus token --rotate '%s' | ssh <edge> sudo agent-bus-setup --runner install --bus <address>", name, code, name)
	}
	_, err = fmt.Fprintln(out, t.Token)
	return err
}

// ---------------------------------------------------------------- edge box

// readEdgeToken is the runner's token from standard input: one line of hex.
// Its value is never part of an error.
func readEdgeToken(in io.Reader) (string, error) {
	b, err := io.ReadAll(io.LimitReader(in, edgeTokenMax+1))
	if err != nil {
		return "", fmt.Errorf("read the token from standard input: %w", err)
	}
	if len(b) > edgeTokenMax {
		return "", fmt.Errorf("standard input is longer than a token")
	}
	token := strings.TrimSpace(string(b))
	if token == "" {
		return "", fmt.Errorf("no token on standard input: pipe the bus node's `agent-bus-setup --runner edge --host <host>` into this command")
	}
	if _, err := hex.DecodeString(token); err != nil || strings.ContainsAny(token, " \t\r\n") {
		return "", fmt.Errorf("standard input is not a runner token")
	}
	return token, nil
}

// edgeWho asks the bus at addr who token is, and checks that it is an edge
// runner for this box: #runner@<host>, host not the bus's own realm.
func edgeWho(addr, token, pin string, hostnames []string) (string, error) {
	// A redirect never takes the token header elsewhere, https to http included.
	client := &http.Client{Timeout: 30 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	if strings.HasPrefix(addr, "https://") {
		client.Transport = &http.Transport{TLSClientConfig: tlsdir.ClientConfig(pin, nil, "--fingerprint")}
	}
	req, err := http.NewRequest("GET", strings.TrimSuffix(addr, "/")+"/status", nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("X-Agent-Bus-Token", token)
	res, err := client.Do(req)
	var s busStatus
	if err == nil {
		defer res.Body.Close()
		out, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
		s, err = readStatus(res.StatusCode, out, nil)
	}
	if err != nil {
		return "", fmt.Errorf("the bus at %s does not accept the token: %w", addr, err)
	}
	n, perr := protocol.ParseName(s.You)
	if perr != nil || !n.Agent || n.Local != "runner" || n.Template != "" || n.Realm == "" {
		return "", fmt.Errorf("the token is %s's, not an edge runner's #runner@<host>", s.You)
	}
	if strings.EqualFold(n.Realm, s.Realm) {
		return "", fmt.Errorf("the token is %s, the bus's own host runner, not an edge's", s.You)
	}
	for _, h := range hostnames {
		if strings.EqualFold(n.Realm, h) {
			return n.Realm, nil
		}
	}
	return "", fmt.Errorf("the token is %s, but this box is %s", s.You, strings.Join(hostnames, " or "))
}

// localHostnames are the names this box answers to: its host name, and its
// first label when the name has more.
func localHostnames() []string {
	h, err := os.Hostname()
	if err != nil || h == "" {
		return nil
	}
	h = strings.ToLower(h)
	if short, _, ok := strings.Cut(h, "."); ok && short != "" {
		return []string{h, short}
	}
	return []string{h}
}

// edgeUnit is the host-runner unit pointed at a remote bus: no local daemon
// to want, the network instead, and the bus address and its certificate's
// pin in the unit, so the runner.env stays one token.
func edgeUnit(exe, addr, pin string) string {
	unit := hostUnit(exe)
	unit = strings.Replace(unit, "Wants=agent-busd.service\nAfter=agent-busd.service\n", "Wants=network-online.target\nAfter=network-online.target\n", 1)
	env := "Environment=AGENT_BUS_ADDR=" + addr + "\n"
	if pin != "" {
		env += "Environment=" + api.PinEnv + "=" + pin + "\n"
	}
	return strings.Replace(unit, "EnvironmentFile=", env+"EnvironmentFile=", 1)
}

// edgePin is the fingerprint as the unit carries it, sha256:<64 hex>, from
// what a person may type: with or without the prefix, colons, any case.
func edgePin(pin string) (string, error) {
	hexed := strings.ToLower(strings.ReplaceAll(strings.TrimPrefix(strings.TrimSpace(pin), "sha256:"), ":", ""))
	if b, err := hex.DecodeString(hexed); err != nil || len(b) != 32 {
		return "", fmt.Errorf("--fingerprint %q: a certificate's sha256:<hex>, as agent-bus token --fingerprint prints it", pin)
	}
	return "sha256:" + hexed, nil
}

// checkEdgeBus refuses an address the edge cannot use safely: plain http
// carries the token in the clear, so it is for loopback only (an SSH
// tunnel); a pin goes with https.
func checkEdgeBus(addr, pin string) error {
	if !edgeBusAddr.MatchString(addr) {
		return fmt.Errorf("--bus %q: an edge reaches its bus at an https:// address", addr)
	}
	u, err := url.Parse(addr)
	if err != nil {
		return fmt.Errorf("--bus %q: %w", addr, err)
	}
	if u.Scheme == "http" {
		h := u.Hostname()
		if ip := net.ParseIP(h); h != "localhost" && (ip == nil || !ip.IsLoopback()) {
			return fmt.Errorf("--bus %q: plain http carries the token in the clear; use https:// (with --fingerprint for a self-signed bus), or an SSH tunnel to a loopback http:// address", addr)
		}
		if pin != "" {
			return fmt.Errorf("--fingerprint pins an https:// bus; %s is plain http", addr)
		}
	}
	return nil
}

// edgeVerb runs one verb on an edge box. Only install reads a token.
func edgeVerb(verb, addr, pin string, purge, dry bool, in io.Reader) error {
	if !runnerVerbs[verb] {
		return fmt.Errorf("--runner %q: the verbs are install, uninstall, enable and disable", verb)
	}
	if pin != "" {
		var err error
		if pin, err = edgePin(pin); err != nil {
			return err
		}
	}
	if err := checkEdgeBus(addr, pin); err != nil {
		return err
	}
	if !dry && os.Geteuid() != 0 {
		return fmt.Errorf("a system runner is root's to install; run %s", sudoLine())
	}
	p, err := runnerFor(hostRunnerRole, "", "")
	if err != nil {
		return err
	}
	if err := edgeBoxFree(api.SystemSocket(), p.unitPath); err != nil {
		return err
	}
	p.edge = true
	ops := runnerOps{}
	var st runnerState
	if verb == "install" {
		if ops.token, err = readEdgeToken(in); err != nil {
			return err
		}
		host, err := edgeWho(addr, ops.token, pin, localHostnames())
		if err != nil {
			return err
		}
		p.name = "#runner@" + host
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	exe, err := runnerProgram(self, verb)
	if err != nil {
		return err
	}
	st = observeEdge(p, ops.token)
	plan, err := runnerPlan(verb, p, st, edgeUnit(exe, addr, pin), purge, ops)
	if err != nil {
		return err
	}
	if len(plan) == 0 {
		fmt.Println("the edge runner: nothing to change")
	}
	for _, a := range plan {
		if dry {
			fmt.Println("would " + a.say)
			continue
		}
		fmt.Println(a.say)
		if err := a.do(); err != nil {
			return fmt.Errorf("%s: %w", a.say, err)
		}
	}
	if verb == "uninstall" {
		fmt.Println("its #runner@<host> record stays on the bus; the bus node removes it with agent-bus unregister")
	}
	return nil
}

// edgeBoxFree refuses a box that holds bus state of its own: a local bus's
// socket, or a host runner unit that is not an edge's (one without the
// remote address edgeUnit writes).
func edgeBoxFree(socket, unitPath string) error {
	if _, err := os.Stat(socket); err == nil {
		return fmt.Errorf("this box runs a bus (%s); an edge runner is for a box without one", socket)
	}
	if b, err := os.ReadFile(unitPath); err == nil && !strings.Contains(string(b), "\nEnvironment=AGENT_BUS_ADDR=") {
		return fmt.Errorf("%s is this box's own host runner; an edge runner is for a box without one", unitPath)
	}
	return nil
}

// observeEdge is observeRunner without the bus: the record is the bus
// node's, and the token already proved it.
func observeEdge(p systemRunner, token string) runnerState {
	st := runnerState{user: true, record: true, recordKind: "agent"}
	_, err := user.Lookup(p.account)
	st.account = err == nil
	st.root, st.agents, st.private = dirAt(stateRoot), dirAt(p.agents), dirAt(p.private)
	if b, err := os.ReadFile(p.unitPath); err == nil {
		st.unit = string(b)
	}
	st.envValid = edgeEnvValid(envToken(p.envFile()), token)
	st.enabled = systemCommand("systemctl", "is-enabled", "--quiet", p.unit).Run() == nil
	st.active = systemCommand("systemctl", "is-active", "--quiet", p.unit).Run() == nil
	return st
}

// edgeEnvValid is whether runner.env, holding held, is current: install
// checks it holds the token it was given; the other verbs have none, and an
// installed edge is one whose runner.env holds a token.
func edgeEnvValid(held, token string) bool {
	return held != "" && (token == "" || held == token)
}
