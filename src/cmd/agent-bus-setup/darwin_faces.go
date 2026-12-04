package main

import (
	"context"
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
	"syscall"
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
		fmt.Sprintf("create the hidden role account %s, with no login shell and no password, for the Web Face and the admin MCP", fl.account),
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
		{f.env, f.addr()},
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
		if _, err := os.Stat(need); err != nil {
			return fmt.Errorf("the Web Face and the admin MCP need the release's %s: %w", need, err)
		}
	}
	if err := ensureRoleAccount(fl.account, fl.home, "agent-bus web faces"); err != nil {
		return err
	}
	// Root changes the home's owner and mode by its path: only along a chain
	// no one else can rewrite, and only on a real directory, never a link.
	// The daemon's install has made the home's parents; the faces make none,
	// so nothing is written before the chain is checked.
	if err := darwinHomeChain(fl.home); err != nil {
		return err
	}
	if err := os.Mkdir(fl.home, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	if info, err := os.Lstat(fl.home); err != nil || !info.IsDir() {
		return fmt.Errorf("%s must be a directory, not a link or a file: %v", fl.home, err)
	}
	if err := checkDarwinPathACL(fl.home); err != nil {
		return err
	}
	if err := darwinCommand(nil, "chown", fl.account+":"+fl.account, fl.home); err != nil {
		return err
	}
	if err := os.Chmod(fl.home, 0o700); err != nil {
		return err
	}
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
	staged := plist + ".new"
	if err := os.WriteFile(staged, []byte(job), 0o644); err != nil {
		return fmt.Errorf("%s: %w", f.name, err)
	}
	defer os.Remove(staged)
	if err := darwinCommand(nil, "plutil", "-lint", staged); err != nil {
		return fmt.Errorf("%s: its job %s is not a valid property list: %w", f.name, staged, err)
	}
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
	if err := os.Rename(staged, plist); err != nil {
		return fmt.Errorf("%s: %w", f.name, err)
	}
	if err := bootstrapLaunchdJob(ctx, daemonLaunchctl, "system", plist); err != nil {
		return fmt.Errorf("%s (%s) did not start: %w", f.name, f.label, err)
	}
	deadline := time.Now().Add(darwinFaceWait)
	for {
		err := f.probe(f.port)
		if err == nil {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("%s (%s) did not answer on %s: %v; its log is %s", f.name, f.label, f.addr(), err, filepath.Join(fl.home, f.label+".log"))
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// darwinHomeChain checks the role home's place before root writes there;
// tests point it at their own directory and owner.
var darwinHomeChain = func(dir string) error { return rootOwnedChain(dir, "/", 0) }

// rootOwnedChain checks every ancestor up to top before setup writes by path.
func rootOwnedChain(dir, top string, owner uint32) error {
	return darwinProtectedParents(dir, top, owner, false)
}

// Fresh installs may create missing directories below a protected parent.
func darwinProtectedParents(dir, top string, owner uint32, allowMissing bool) error {
	p := filepath.Dir(dir)
	if p != top && p != filepath.Dir(p) {
		if err := darwinProtectedParents(p, top, owner, allowMissing); err != nil {
			return err
		}
	}
	info, err := os.Lstat(p)
	if errors.Is(err, os.ErrNotExist) {
		if allowMissing {
			return nil
		}
		return fmt.Errorf("%s is missing; the daemon's install makes it; refusing to prepare %s", p, dir)
	}
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("%s is not a directory but a link or a file; refusing to prepare %s under it", p, dir)
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return fmt.Errorf("cannot read the owner of %s; refusing to prepare %s under it", p, dir)
	}
	if st.Uid != owner || info.Mode().Perm()&0o022 != 0 {
		return fmt.Errorf("%s can be changed by an account other than root (owner %d, mode %04o); refusing to prepare %s under it", p, st.Uid, info.Mode().Perm(), dir)
	}
	return checkDarwinPathACL(p)
}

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
		if err := os.Remove(fl.plist(f)); err != nil && !errors.Is(err, os.ErrNotExist) {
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
