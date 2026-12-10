package main

import (
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/user"
	"regexp"
	"strings"

	"github.com/parf/ai-agent-bus/internal/api"
	"github.com/parf/ai-agent-bus/internal/protocol"
)

// Edge runners (M.6b, Plans/R1.2/runner.md#edge-runners). An edge box hosts
// agents and holds no bus state; its runner is #runner@<host>, the @ part
// naming the box. Setup has two halves:
//
//   - on the bus node, `--runner edge --host <host> [--for <person>]` creates
//     the record as its person and writes its token to stdout once;
//   - on the edge, `--runner install --bus <addr>` reads that token from
//     standard input and installs the host-runner layout pointed at the bus.
//
// The edge never registers or mints: it holds only the runner's own token.

// edgeCommand is --runner with --host or --bus: the bus node's issue, or
// one verb on an edge box. Each takes only its own flags.
func edgeCommand(fs *flag.FlagSet, verb, host, addr, person string, printToken, purge, dry bool) error {
	takes := map[string]bool{"runner": true, "dry-run": true}
	which := "--runner edge takes --host, --for, --print-token and --dry-run"
	if verb == "edge" {
		takes["host"], takes["for"], takes["print-token"] = true, true, true
	} else {
		takes["bus"], takes["purge"] = true, true
		which = "--runner with --bus takes --purge and --dry-run"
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
		return edgeVerb(verb, addr, purge, dry, os.Stdin)
	}
	if host == "" {
		return fmt.Errorf("--runner edge needs --host <host>, the edge box's name")
	}
	if forSet && !personName.MatchString(person) {
		return fmt.Errorf("--for %q: a person is a plain name, a lowercase letter, then letters, digits, _ and -, at most 22 characters", person)
	}
	info, err := os.Stdout.Stat()
	terminal := err == nil && info.Mode()&os.ModeCharDevice != 0
	return edgeIssue(newOwnerClient(), host, person, forSet, dry, os.Stdout, terminal, printToken)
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

// edgeIssue creates #runner@<host> on this node's bus, as its person, and
// writes its token to out once. A second run finds the person's record and
// mints nothing: a token is replaced only by rotating it.
func edgeIssue(bus *ownerClient, host, person string, forSet, dry bool, out io.Writer, outIsTerminal, printToken bool) error {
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
	if !forSet {
		person = s.You
	}
	name := "#runner@" + host
	if p, ok, err := bus.lookup(person); err != nil {
		return err
	} else if !ok || p["kind"] != "user" {
		return fmt.Errorf("%s is not an active bus User; an edge runner belongs to one", person)
	}
	rec, exists, err := bus.lookup(name)
	if err != nil {
		return err
	}
	if exists {
		if rec["kind"] != "agent" || rec["owner"] != person {
			return fmt.Errorf("%s is taken: it is not %s's agent; refusing to use it as an edge runner", name, person)
		}
		fmt.Fprintf(os.Stderr, "%s exists and is %s's; no token is issued again. To replace it: agent-bus token --rotate '%s'\n", name, person, name)
		return nil
	}
	if !dry && outIsTerminal && !printToken {
		return fmt.Errorf("the token goes to standard output, which is a terminal: pipe it to the edge's setup, or add --print-token")
	}
	if dry {
		fmt.Fprintf(os.Stderr, "would create %s, %s's agent, allowing @owner, and write its token to standard output\n", name, person)
		return nil
	}
	fmt.Fprintf(os.Stderr, "create %s, %s's agent, allowing @owner\n", name, person)
	if err := bus.mustAs(person, "create "+name, "POST", "/register", map[string]any{
		"name": name, "kind": "agent", "allow": []string{"@owner"},
		"descr": "edge runner on " + host + ": " + runnerCalls,
	}); err != nil {
		return err
	}
	code, body, err := bus.call("POST", "/token", map[string]any{"name": name})
	var t struct{ Token string }
	if err != nil || code != http.StatusOK || json.Unmarshal(body, &t) != nil || t.Token == "" {
		return fmt.Errorf("no token for %s: %d", name, code)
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
func edgeWho(addr, token string, hostnames []string) (string, error) {
	client, base := api.Dial(addr)
	req, err := http.NewRequest("GET", base+"/status", nil)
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
	if perr != nil || !n.Agent || n.Local != "runner" || n.Template != "" || n.Mount != "" || n.Realm == "" {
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
// to want, the network instead, and the bus address in the unit, so the
// runner.env stays one token.
func edgeUnit(exe, addr string) string {
	unit := hostUnit(exe)
	unit = strings.Replace(unit, "Wants=agent-busd.service\nAfter=agent-busd.service\n", "Wants=network-online.target\nAfter=network-online.target\n", 1)
	return strings.Replace(unit, "EnvironmentFile=", "Environment=AGENT_BUS_ADDR="+addr+"\nEnvironmentFile=", 1)
}

// edgeVerb runs one verb on an edge box. Only install reads a token.
func edgeVerb(verb, addr string, purge, dry bool, in io.Reader) error {
	if !runnerVerbs[verb] {
		return fmt.Errorf("--runner %q: the verbs are install, uninstall, enable and disable", verb)
	}
	if !edgeBusAddr.MatchString(addr) {
		return fmt.Errorf("--bus %q: an edge reaches its bus at an http:// or https:// address", addr)
	}
	if !dry && os.Geteuid() != 0 {
		return fmt.Errorf("a system runner is root's to install; run %s", sudoLine())
	}
	p, err := runnerFor(hostRunnerRole, "", "")
	if err != nil {
		return err
	}
	p.edge = true
	ops := runnerOps{}
	var st runnerState
	if verb == "install" {
		if ops.token, err = readEdgeToken(in); err != nil {
			return err
		}
		host, err := edgeWho(addr, ops.token, localHostnames())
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
	plan, err := runnerPlan(verb, p, st, edgeUnit(exe, addr), purge, ops)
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
