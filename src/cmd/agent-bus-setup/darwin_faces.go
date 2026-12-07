package main

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"html"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// The Web Face and the admin MCP on macOS (Plans/R1.1/macos.md#macp1-web-panel):
// two system LaunchDaemons running the release's compiled agent-bus-ts as one
// hidden role account (Q461), each on its loopback port over plain HTTP
// (Q462), on the daemon's shared socket, where every request carries its own
// caller's token. The daemon's and people's account sockets are never theirs.
type darwinFace struct {
	name  string // as setup names it to the person
	label string // the launchd label, also the plist's base name
	verb  string // agent-bus-ts's subcommand
	env   string // the variable that holds its listen address
	port  int
	probe func(port int) error // how setup sees it up, on loopback
}

type darwinFacesLayout struct {
	account string // the role account both jobs run as
	home    string // its writable home: HOME and the jobs' logs, 0700
	jobs    string // where the plists go
	faces   []darwinFace
}

var darwinFaceSet = darwinFacesLayout{
	account: "_agentbusweb",
	home:    "/usr/local/var/agent-bus/web",
	jobs:    "/Library/LaunchDaemons",
	faces: []darwinFace{
		{name: "the Web Face", label: "agent-bus-web", verb: "web", env: "AGENT_BUS_WEB_ADDR", port: 6780, probe: probeWebFace},
		{name: "the admin MCP", label: "agent-bus-admin-mcp", verb: "admin-mcp", env: "AGENT_BUS_ADMIN_MCP_ADDR", port: 6782, probe: probeAdminMCP},
	},
}

// How long setup waits for a face to answer after launchd starts it.
var darwinFaceWait = 20 * time.Second

func (f darwinFace) addr() string { return net.JoinHostPort("127.0.0.1", strconv.Itoa(f.port)) }

func (fl darwinFacesLayout) plist(f darwinFace) string {
	return filepath.Join(fl.jobs, f.label+".plist")
}

func (fl darwinFacesLayout) steps() []string {
	steps := []string{
		darwinRoleAccountStep(fl.account) + " for the Web Face and the admin MCP",
		fmt.Sprintf("make %s %s's own, 0700: their home and logs", fl.home, fl.account),
	}
	for _, f := range fl.faces {
		steps = append(steps, fmt.Sprintf("write %s and (re)load it into launchd's system domain: %s as %s on %s, then wait until it answers there", fl.plist(f), f.name, fl.account, f.addr()))
	}
	return steps
}

// job is a face's launchd job: the release's binary and nothing from the
// installer's environment, as the role account, kept alive after a failure.
func (fl darwinFacesLayout) job(f darwinFace, ts, web, socket string) string {
	return fl.jobOn(f, ts, web, socket, f.addr())
}

func (fl darwinFacesLayout) jobOn(f darwinFace, ts, web, socket, addr string) string {
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
`)
	str := func(k, v string) {
		fmt.Fprintf(&b, "\t<key>%s</key>\n\t<string>%s</string>\n", k, html.EscapeString(v))
	}
	str("Label", f.label)
	fmt.Fprintf(&b, "\t<key>ProgramArguments</key>\n\t<array>\n\t\t<string>%s</string>\n\t\t<string>%s</string>\n\t</array>\n",
		html.EscapeString(ts), html.EscapeString(f.verb))
	str("UserName", fl.account)
	str("GroupName", fl.account)
	str("WorkingDirectory", web)
	str("StandardOutPath", filepath.Join(fl.home, f.label+".log"))
	str("StandardErrorPath", filepath.Join(fl.home, f.label+".log"))
	b.WriteString("\t<key>EnvironmentVariables</key>\n\t<dict>\n")
	for _, kv := range [][2]string{
		{"AGENT_BUS_ADDR", socket},
		{f.env, addr},
		{"BUN_RUNTIME_TRANSPILER_CACHE_PATH", "0"},
		{"HOME", fl.home},
		{"PATH", "/usr/bin:/bin"},
	} {
		fmt.Fprintf(&b, "\t\t<key>%s</key>\n\t\t<string>%s</string>\n", kv[0], html.EscapeString(kv[1]))
	}
	b.WriteString("\t</dict>\n")
	// 077: what a face writes is the account's alone.
	b.WriteString("\t<key>Umask</key>\n\t<integer>63</integer>\n")
	b.WriteString("\t<key>RunAtLoad</key>\n\t<true/>\n")
	b.WriteString("\t<key>KeepAlive</key>\n\t<dict>\n\t\t<key>SuccessfulExit</key>\n\t\t<false/>\n\t</dict>\n")
	b.WriteString("\t<key>ThrottleInterval</key>\n\t<integer>2</integer>\n</dict>\n</plist>\n")
	return b.String()
}

// darwinPortHeld reports whether something listens on a loopback port: lsof
// with no listener exits 1 and says nothing. Tests replace it.
var darwinPortHeld = func(port int) (bool, error) {
	cmd := exec.Command("/usr/sbin/lsof", "-nP", "-iTCP:"+strconv.Itoa(port), "-sTCP:LISTEN", "-t")
	cmd.Env = []string{"PATH=/usr/bin:/bin:/usr/sbin:/sbin", "LC_ALL=C"}
	out, err := cmd.Output()
	var exited *exec.ExitError
	if errors.As(err, &exited) && exited.ExitCode() == 1 && strings.TrimSpace(string(out)) == "" {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("cannot list listeners on port %d: %w", port, err)
	}
	return strings.TrimSpace(string(out)) != "", nil
}

// installFaces installs both faces from the release at ts (its compiled
// agent-bus-ts, with web/ beside it), on the daemon's shared socket. Each face
// is installed or reported by name; one failing leaves the other, the daemon,
// the person's runner and the CLI as they are.
func (fl darwinFacesLayout) installFaces(ts, socket string) error {
	web := filepath.Join(filepath.Dir(ts), "web")
	for _, need := range []string{ts, web} {
		if _, err := os.Lstat(need); err != nil {
			return fmt.Errorf("the Web Face and the admin MCP need the release's %s: %w", need, err)
		}
	}
	if err := ensureRoleAccount(fl.account, fl.home, "agent-bus web faces"); err != nil {
		return err
	}
	uid, gid, err := darwinRoleIDs(fl.account)
	if err != nil {
		return err
	}
	// The daemon's install has made the home's protected parents.
	if err := darwinHomeChain(fl.home); err != nil {
		return err
	}
	home, err := prepareDarwinRoleDir(fl.home, uid, gid, 0o700, darwinHomeChain)
	if err != nil {
		return err
	}
	home.Close()
	var failed []error
	for _, f := range fl.faces {
		if err := fl.installFace(f, fl.job(f, ts, web, socket)); err != nil {
			failed = append(failed, err)
		}
	}
	return errors.Join(failed...)
}

// installFace replaces one face's job: the old one is unloaded first, so a
// repeat leaves one job per label, and its port must then be free, or another
// process holds it and the face is not started.
func (fl darwinFacesLayout) installFace(f darwinFace, job string) error {
	plist := fl.plist(f)
	if err := darwinHomeChain(plist); err != nil {
		return fmt.Errorf("%s: %w", f.name, err)
	}
	staged, err := stageDarwinSetupJob(plist, job, darwinHomeChain)
	if err != nil {
		return fmt.Errorf("%s: %w", f.name, err)
	}
	defer removeDarwinSetupJob(staged, darwinHomeChain)
	if err := darwinCommand(nil, "plutil", "-lint", "-s", staged); err != nil {
		return fmt.Errorf("%s: its job %s is not a valid property list: %w", f.name, f.label, err)
	}
	fmt.Printf("%s: OK\n", f.label)
	ctx, cancel := context.WithTimeout(context.Background(), launchdTimeout)
	defer cancel()
	if err := unloadLaunchdJob(ctx, daemonLaunchctl, "system/"+f.label); err != nil {
		return fmt.Errorf("%s: %w", f.name, err)
	}
	held, err := darwinPortHeld(f.port)
	if err != nil {
		return fmt.Errorf("%s: %w", f.name, err)
	}
	if held {
		return fmt.Errorf("%s was not started: port %d is held by another process", f.name, f.port)
	}
	if err := publishDarwinSetupJob(staged, plist, darwinHomeChain); err != nil {
		return fmt.Errorf("%s: %w", f.name, err)
	}
	if err := bootstrapLaunchdJob(ctx, daemonLaunchctl, "system", plist); err != nil {
		return fmt.Errorf("%s (%s) did not start: %w", f.name, f.label, err)
	}
	return fl.waitForFace(f, f.port)
}

func (fl darwinFacesLayout) waitForFace(f darwinFace, port int) error {
	deadline := time.Now().Add(darwinFaceWait)
	for {
		err := f.probe(port)
		if err == nil {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("%s (%s) did not answer on %s: %v; its log is %s", f.name, f.label, net.JoinHostPort("127.0.0.1", strconv.Itoa(port)), err, filepath.Join(fl.home, f.label+".log"))
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// darwinHomeChain checks the role home's place before root writes there;
// tests point it at their own directory and owner.
var darwinHomeChain = func(dir string) error { return rootOwnedChain(dir, "/", 0) }

// removeFaces unloads both faces and deletes their jobs; the role account,
// its home, the daemon and the person's runner stay.
func (fl darwinFacesLayout) removeFaces() error {
	ctx, cancel := context.WithTimeout(context.Background(), launchdTimeout)
	defer cancel()
	var failed []error
	for _, f := range fl.faces {
		if err := unloadLaunchdJob(ctx, daemonLaunchctl, "system/"+f.label); err != nil {
			failed = append(failed, fmt.Errorf("%s: %w", f.name, err))
			continue
		}
		if err := removeDarwinSetupJob(fl.plist(f), darwinHomeChain); err != nil && !errors.Is(err, os.ErrNotExist) {
			failed = append(failed, fmt.Errorf("%s: %w", f.name, err))
		}
	}
	return errors.Join(failed...)
}

// loopbackClient asks a face on loopback only: no proxy from the installer's
// environment, no redirect followed, a short deadline per request.
func loopbackClient() *http.Client {
	return &http.Client{
		Timeout:       time.Second,
		Transport:     &http.Transport{Proxy: nil},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

// The Web Face is up when its health page answers 200.
func probeWebFace(port int) error {
	r, err := loopbackClient().Get("http://" + net.JoinHostPort("127.0.0.1", strconv.Itoa(port)) + "/healthz")
	if err != nil {
		return err
	}
	r.Body.Close()
	if r.StatusCode != http.StatusOK {
		return fmt.Errorf("health answered %d", r.StatusCode)
	}
	return nil
}

// The admin MCP is up when it refuses a request with no token: setup holds
// no token to send, and needs none.
func probeAdminMCP(port int) error {
	r, err := loopbackClient().Post("http://"+net.JoinHostPort("127.0.0.1", strconv.Itoa(port))+"/mcp", "application/json", nil)
	if err != nil {
		return err
	}
	r.Body.Close()
	if r.StatusCode != http.StatusUnauthorized {
		return fmt.Errorf("a request with no token answered %d, not 401", r.StatusCode)
	}
	return nil
}

func (fl darwinFacesLayout) renderUpgradeFace(l darwinLayout, previous string, f darwinFace, old []byte) ([]byte, error) {
	args, err := plistDaemonArgs(old)
	if err != nil {
		return nil, err
	}
	root := l.releasePaths().root
	current := filepath.Join(root, "current")
	ts := filepath.Join(current, "agent-bus-ts")
	previousTS := filepath.Join(root, "releases", previous, "agent-bus-ts")
	if len(args) < 2 || (args[0] != ts && args[0] != previousTS) || args[1] != f.verb {
		return nil, errors.New("does not start the managed release face")
	}
	identity := darwinLayout{label: f.label, account: fl.account}
	if err := checkDarwinUpgradeJobIdentity(old, identity, args[0]); err != nil {
		return nil, err
	}
	addr, _, err := darwinUpgradeFaceListen(old, f.env)
	if err != nil {
		return nil, err
	}
	return []byte(fl.jobOn(f, ts, filepath.Join(current, "web"), filepath.Join(l.run, "bus.sock"), addr)), nil
}

type darwinPlistEntry struct {
	XMLName xml.Name
	Text    string             `xml:",chardata"`
	Entries []darwinPlistEntry `xml:",any"`
}

func darwinUpgradeFaceListen(job []byte, key string) (string, int, error) {
	var plist struct {
		Dict darwinPlistEntry `xml:"dict"`
	}
	if err := xml.Unmarshal(job, &plist); err != nil {
		return "", 0, err
	}
	env, err := darwinPlistEntryNamed(plist.Dict, "EnvironmentVariables", "dict")
	if err != nil {
		return "", 0, err
	}
	bind, err := darwinPlistEntryNamed(env, key, "string")
	if err != nil {
		return "", 0, err
	}
	host, port, err := net.SplitHostPort(bind.Text)
	n, portErr := strconv.Atoi(port)
	if err != nil || portErr != nil || host != "127.0.0.1" || n < 1 || n > 65535 {
		return "", 0, fmt.Errorf("%s must be on 127.0.0.1 at a valid port", key)
	}
	return bind.Text, n, nil
}

func darwinPlistEntryNamed(dict darwinPlistEntry, key, kind string) (darwinPlistEntry, error) {
	var found *darwinPlistEntry
	for i, entry := range dict.Entries {
		if entry.XMLName.Local != "key" || entry.Text != key {
			continue
		}
		if found != nil || i+1 == len(dict.Entries) || dict.Entries[i+1].XMLName.Local != kind {
			return darwinPlistEntry{}, fmt.Errorf("expected one launchd %s for %s", kind, key)
		}
		found = &dict.Entries[i+1]
	}
	if found == nil {
		return darwinPlistEntry{}, fmt.Errorf("missing launchd %s", key)
	}
	return *found, nil
}

func (ops darwinUpgradeOps) upgradeFace(label string) (darwinFace, bool) {
	if ops.faces != nil {
		for _, face := range ops.faces.faces {
			if face.label == label {
				return face, true
			}
		}
	}
	return darwinFace{}, false
}

func (ops darwinUpgradeOps) stopUpgradeFaces(j upgradeJournal) error {
	for _, change := range j.MacPlists {
		face, ok := ops.upgradeFace(change.Label)
		if !ok {
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), launchdTimeout)
		err := unloadLaunchdJob(ctx, ops.launchd, "system/"+face.label)
		cancel()
		if err != nil {
			return fmt.Errorf("stop %s: %w", face.label, err)
		}
	}
	return nil
}

func (ops darwinUpgradeOps) startUpgradeFaces(j upgradeJournal) error {
	for _, change := range j.MacPlists {
		face, ok := ops.upgradeFace(change.Label)
		if !ok {
			continue
		}
		// The listener is carried forward, so it is the same during rollback.
		_, port, err := darwinUpgradeFaceListen(change.Before, face.env)
		if err != nil {
			return fmt.Errorf("read %s bind: %w", face.label, err)
		}
		held, err := ops.facePortHeld(port)
		if err != nil {
			return fmt.Errorf("check %s's port: %w", face.label, err)
		}
		if held {
			return fmt.Errorf("%s was not started: port %d is held by another process", face.label, port)
		}
		ctx, cancel := context.WithTimeout(context.Background(), launchdTimeout)
		err = bootstrapLaunchdJob(ctx, ops.launchd, "system", ops.faces.plist(face))
		cancel()
		if err != nil {
			return fmt.Errorf("start %s: %w", face.label, err)
		}
		if err := ops.faces.waitForFace(face, port); err != nil {
			return err
		}
	}
	return nil
}
