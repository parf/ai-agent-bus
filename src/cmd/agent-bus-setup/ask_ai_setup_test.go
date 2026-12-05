package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/parf/ai-agent-bus/internal/api"
	"github.com/parf/ai-agent-bus/internal/execpath"
)

func TestSetupAskAIInstallsOnlyTheVerifiedInstallingLogin(t *testing.T) {
	for _, tc := range []struct {
		name, owner, login, you, refusal string
		socketErr                        error
	}{
		{name: "same login", owner: "alice", login: "alice", you: "alice"},
		{name: "root", owner: "root", login: "root", you: "root", refusal: "eligible non-root"},
		{name: "other owner", owner: "bob", login: "alice", you: "alice", refusal: "same unqualified name"},
		{name: "qualified owner", owner: "alice@node", login: "alice", you: "alice", refusal: "same unqualified name"},
		{name: "no account socket", owner: "alice", login: "alice", socketErr: os.ErrNotExist, refusal: "cannot verify the account socket"},
		{name: "wrong socket identity", owner: "alice", login: "alice", you: "bob", refusal: "answers as"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var steps []string
			err := provisionAskAIRunner(tc.owner, tc.login, func() (askAIAccount, error) {
				steps = append(steps, "socket")
				return askAIAccount{you: tc.you, socket: "/fixture/user-alice.sock"}, tc.socketErr
			}, func(*ownerClient) error {
				steps = append(steps, "install")
				return nil
			})
			if tc.refusal == "" {
				if err != nil || !slices.Equal(steps, []string{"socket", "install"}) {
					t.Fatalf("got steps %q, %v; want a verified socket before installing", steps, err)
				}
			} else if err == nil || !strings.Contains(err.Error(), tc.refusal) || slices.Contains(steps, "install") {
				t.Fatalf("got steps %q, %v; want refusal %q before installing", steps, err, tc.refusal)
			}
		})
	}
}

func TestSetupAskAIExecNeverInstallsTheSharedRunner(t *testing.T) {
	installed := false
	install := func() error { installed = true; return nil }
	err := setupAskAIRunnerForLayout(true, "alice", install)
	want := "--exec skips automatic user-runner installation"
	manual := "sudo /usr/local/bin/agent-bus-setup --runner install --user-runner --for 'alice'"
	if installed || err == nil || !strings.Contains(err.Error(), want) || !strings.Contains(err.Error(), manual) {
		t.Fatalf("checkout installed shared runner=%t, got %v; expected %q and %q", installed, err, want, manual)
	}
	host := setupInstallHost{login: "alice", loginUID: "unavailable"}
	if err := setupNodeAskAI("alice", host, nil, true, true); err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("node setup with --exec reached release checks: %v", err)
	}
	if err := setupAskAIRunnerForLayout(false, "alice", install); err != nil || !installed {
		t.Fatalf("the release did not reach provisioning: installed=%t, %v", installed, err)
	}
}

func TestSetupAskAIExecDryRunGivesLiveGuidance(t *testing.T) {
	err := setupAskAIRunnerForLayout(true, "alice", func() error { return nil })
	if got := askAISetupStep(true, "alice"); err == nil || got != err.Error() || !strings.Contains(got, "--runner install --user-runner") {
		t.Fatalf("--exec dry run = %q; want the same manual command as the live refusal (%v)", got, err)
	}
	if got := askAISetupStep(false, "alice"); !strings.Contains(got, "and report Ask AI readiness") {
		t.Fatalf("release dry run = %q; want the automatic provision step", got)
	}
}

func TestSetupAskAIRefusesPersonWritableSharedRunnerProgram(t *testing.T) {
	const name, release = "agent-bus-runner", "release-test"
	link := filepath.Join(installBin, name)
	releasePath := filepath.Join(installRoot, "releases", release, name)
	for _, tc := range []struct {
		name, linkTarget, canonical, foreign string
		mode                                 fs.FileMode
		want                                 string
	}{
		{"checked release", filepath.Join(installRoot, "current", name), releasePath, "", 0o755, ""},
		{"checkout link", "/home/alice/checkout/" + name, "/home/alice/checkout/" + name, "", 0o755, "installed release link"},
		{"foreign file", filepath.Join(installRoot, "current", name), releasePath, releasePath, 0o755, "owned by uid 1000"},
		{"writable ancestor", filepath.Join(installRoot, "current", name), releasePath, filepath.Dir(releasePath), 0o755, "owned by uid 1000"},
		{"writable binary", filepath.Join(installRoot, "current", name), releasePath, "", 0o775, "writable by group"},
		{"admin group writable bin", filepath.Join(installRoot, "current", name), releasePath, "", 0o755, installBin + " is writable by group or others"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resolve := func(path string) (string, error) {
				if path == link {
					return tc.canonical, nil
				}
				return path, nil
			}
			readlink := func(path string) (string, error) {
				switch path {
				case link:
					return tc.linkTarget, nil
				case filepath.Join(installRoot, "current"):
					return filepath.Join("releases", release), nil
				default:
					return "", os.ErrNotExist
				}
			}
			stat := func(path string) (int, fs.FileMode, error) {
				uid := 0
				if path == tc.foreign {
					uid = 1000
				}
				if path == tc.canonical {
					return uid, tc.mode, nil
				}
				if path == installBin && tc.name == "admin group writable bin" {
					return 0, fs.ModeDir | 0o775, nil
				}
				return uid, 0o755 | fs.ModeDir, nil
			}
			dirs := execpath.ProgramDirectoryPolicy{
				GOOS: "darwin",
				Lstat: func(path string) (int, int, fs.FileMode, error) {
					uid, mode, err := stat(path)
					return uid, 80, mode, err
				},
			}
			err := sharedRunnerProgram(name, release, resolve, readlink, stat, dirs)
			if tc.want == "" && err != nil || tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
				t.Fatalf("shared runner program got %v, expected %q", err, tc.want)
			}
		})
	}
}

func TestSetupAskAIProvisioningUsesVerifiedDaemon(t *testing.T) {
	dir, err := os.MkdirTemp("", "aa.")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	accountSocket := api.UserSocket(dir, "alice")
	pinned := api.UserSocket(dir, setupDaemonAccount())
	wrong := filepath.Join(dir, "other.sock")
	serve := func(socket string, handler http.HandlerFunc) {
		t.Helper()
		listener, err := net.Listen("unix", socket)
		if err != nil {
			t.Fatal(err)
		}
		server := &http.Server{Handler: handler}
		done := make(chan struct{})
		go func() { defer close(done); _ = server.Serve(listener) }()
		t.Cleanup(func() { _ = server.Close(); <-done })
	}
	serve(accountSocket, func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, `{"you":"alice"}`) })
	serve(pinned, func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "verified-daemon") })
	serve(wrong, func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "ambient-daemon") })
	t.Setenv("AGENT_BUS_ADDR", wrong)

	err = provisionAskAIRunner("alice", "alice", func() (askAIAccount, error) {
		return askAIAccountStatusAt(accountSocket, func(socket string) ([]byte, error) {
			client := http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return (&net.Dialer{}).DialContext(ctx, "unix", socket)
			}}}
			defer client.CloseIdleConnections()
			response, err := client.Get("http://unix/status")
			if err != nil {
				return nil, err
			}
			defer response.Body.Close()
			return io.ReadAll(response.Body)
		})
	}, func(bus *ownerClient) error {
		defer bus.http.CloseIdleConnections()
		code, body, err := bus.call("GET", "/accounts", nil)
		if err != nil || code != 200 || string(body) != "verified-daemon" {
			t.Fatalf("provisioning went to %q (HTTP %d, %v); expected the verified daemon", body, code, err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestSetupAskAIRequiresTmuxAtTheRunnersPath(t *testing.T) {
	f := newSetupPrereqFixture(t)
	f.available("tmux", "dnf")
	f.script(f.tools, "bwrap", "exit 0")
	f.script(f.tools, "age", "exit 0")
	host := f.linuxPrereq()
	host.bin = f.tools
	tmux := filepath.Join(f.tools, "tmux")
	if err := f.host.prepareLinux(linuxUpgrade, "", host, nil, false); err == nil || !strings.Contains(f.output.String(), tmux) {
		t.Fatalf("tmux found only through PATH: got %v; want the runner path named", err)
	}
	f.script(f.tools, "tmux", "exit 0")
	if err := f.host.prepareLinux(linuxUpgrade, "", host, nil, false); err != nil {
		t.Fatalf("tmux available at the runner path: %v", err)
	}
}

func TestSetupAskAIReportsFirstUnsafeClaudeDirectoryAndInterpreter(t *testing.T) {
	const home = "/home/alice"
	const installed = "/home/alice/share/Claude's files"
	claude, interpreter := installed+"/versions/claude", "/opt/node/bin/node"
	look := func(name string) (string, error) {
		switch name {
		case home + "/.local/bin/claude":
			return name, nil
		case "node":
			return interpreter, nil
		}
		return "", os.ErrNotExist
	}
	resolve := func(path string) (string, error) {
		if path == home+"/.local/bin/claude" {
			return claude, nil
		}
		return path, nil
	}
	head := func(path string) ([]byte, error) {
		if path != claude {
			t.Fatalf("read unexpected runtime %s", path)
		}
		return []byte("#!/usr/bin/env node\n"), nil
	}
	for _, tc := range []struct {
		unsafe map[string]fs.FileMode
		want   string
	}{
		{map[string]fs.FileMode{installed: 0o775, installed + "/versions": 0o775}, "chmod g-w '/home/alice/share/Claude'\\''s files'"},
		{map[string]fs.FileMode{"/opt/node": 0o775}, "Claude Code's interpreter: /opt/node"},
		{map[string]fs.FileMode{"/opt/node": 0o757}, "Claude Code's interpreter: /opt/node is writable"},
		{nil, ""},
	} {
		stat := func(path string) (int, fs.FileMode, error) {
			if path == claude || path == interpreter {
				return 1000, 0o755, nil
			}
			if mode := tc.unsafe[path]; mode != 0 {
				return 1000, mode | fs.ModeDir, nil
			}
			return 1000, 0o755 | fs.ModeDir, nil
		}
		argv, err := inspectClaude(home, 1000, look, resolve, stat, head)
		if tc.want != "" {
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v; want %q", err, tc.want)
			}
		} else if err != nil || !slices.Equal(argv, []string{interpreter, claude, "auth", "status", "--json"}) {
			t.Fatalf("got %q, %v; want canonical interpreter and runtime", argv, err)
		}
	}
}

func TestSetupAskAIReportsMissingEffectiveChannelGrant(t *testing.T) {
	const allowed = `{"channelsEnabled":true,"allowedChannelPlugins":[{"marketplace":"agent-bus-local","plugin":"agent-bus"}]}`
	const disallowed = `{"channelsEnabled":true,"allowedChannelPlugins":[{"marketplace":"other","plugin":"agent-bus"}]}`
	for _, tc := range []struct {
		name, local, remote, refusal string
	}{
		{name: "missing", refusal: "allowedChannelPlugins grant"},
		{name: "local", local: allowed, remote: "{}"},
		{name: "remote wins", local: allowed, remote: disallowed, refusal: "policy at remote"},
		{name: "remote alone", remote: allowed},
		{name: "remote omits grant", local: allowed, remote: `{"otherPolicy":true}`, refusal: "policy at remote"},
		{name: "remote cannot be parsed", local: allowed, remote: "invalid", refusal: "managed channel policy at remote"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			files := map[string]string{"local": tc.local, "remote": tc.remote}
			err := checkClaudeChannel("local", "remote", func(path string) ([]byte, error) {
				if files[path] == "" {
					return nil, os.ErrNotExist
				}
				return []byte(files[path]), nil
			})
			if tc.refusal == "" && err != nil || tc.refusal != "" && (err == nil || !strings.Contains(err.Error(), tc.refusal)) {
				t.Fatalf("got %v; want matching refusal %q", err, tc.refusal)
			}
		})
	}
}

func TestSetupAskAIReportsSignInAndReadiness(t *testing.T) {
	argv := []string{"/safe/claude", "auth", "status", "--json"}
	for _, tc := range []struct {
		status string
		err    error
		want   string
	}{
		{`{"loggedIn":true}`, nil, "Ask AI ready (not checked: TLS rule for remote access, managed-settings drop-ins)\n"},
		{`{"loggedIn":false}`, nil, "Ask AI not ready: sign in to Claude: run agent-bus cli in a terminal"},
		{"private output", errors.New("private error"), "Ask AI not ready: sign in to Claude: run agent-bus cli in a terminal"},
	} {
		err := checkClaudeLogin(argv, func(name string, args ...string) ([]byte, error) {
			if name != argv[0] || !slices.Equal(args, argv[1:]) {
				t.Fatalf("unexpected sign-in check %s %q", name, args)
			}
			return []byte(tc.status), tc.err
		})
		var output bytes.Buffer
		reportAskAI(&output, err)
		if !strings.HasPrefix(output.String(), tc.want) || strings.Contains(output.String(), "private") {
			t.Fatalf("printed %q; want %q without command output", output.String(), tc.want)
		}
	}
}

func TestSetupAskAIRequiresThePackagedChannelAndDefaultAdminEndpoint(t *testing.T) {
	for _, name := range []string{"agent-bus-runner", "agent-bus-ts", "agent-bus-mcp", ""} {
		stat := func(path string) (int, fs.FileMode, error) {
			if name != "" && path == filepath.Join("/opt/release", name) {
				return 0, 0, os.ErrNotExist
			}
			switch path {
			case "/opt/release/go.mod":
				return 0, 0, os.ErrNotExist
			case "/opt/release/agent-bus-runner", "/opt/release/agent-bus-ts", "/opt/release/agent-bus-mcp":
				return 0, 0o755, nil
			}
			return 0, fs.ModeDir | 0o755, nil
		}
		err := checkAskAIChannelExecutable("/opt/release", 1000, func(path string) (string, error) { return path, nil }, stat)
		if name == "" && err != nil || name != "" && (err == nil || !strings.Contains(err.Error(), name)) {
			t.Fatalf("missing %q: %v", name, err)
		}
	}
	for _, at := range []struct{ addr, tls string }{
		{"127.0.0.1:6782", ""}, {"0.0.0.0:6782", ""}, {"[::1]:6782", ""},
		{"127.0.0.1:6783", ""}, {"127.0.0.1:6782", "/certs"}, {"somewhere", ""},
	} {
		want := at == (struct{ addr, tls string }{"127.0.0.1:6782", ""}) || at == (struct{ addr, tls string }{"0.0.0.0:6782", ""})
		if got := askAIAdminEndpoint(at.addr, at.tls); (got == nil) != want {
			t.Errorf("admin endpoint %v: got %v, want accepted=%t", at, got, want)
		}
	}
}

// T-98: an upgrade keeps an active runner and sets up a missing one; an
// install always sets one up, without asking.
func TestUpgradeKeepsAnActiveRunnerAndSetsUpAMissingOne(t *testing.T) {
	asked := false
	if !keepUserRunner(false, func() bool { asked = true; return true }) || !asked {
		t.Fatal("an upgrade did not keep the active runner")
	}
	if keepUserRunner(false, func() bool { return false }) {
		t.Fatal("an upgrade kept a missing runner instead of setting it up")
	}
	if keepUserRunner(true, func() bool { t.Error("an install asked whether a runner is active"); return true }) {
		t.Fatal("an install kept a runner instead of setting it up")
	}
}

// T-98: where setup cannot start the Owner's runner it names the command; an
// upgrade by another login starts nothing and names the Owner's command.
func TestRunnerNotReadyNamesTheCommandAndNeverStartsAnotherLogins(t *testing.T) {
	own := setupNodeAskAI("alice", setupInstallHost{login: "alice", loginUID: "unknown"}, nil, false, false)
	if own == nil || !strings.HasSuffix(own.Error(), "; to start it: sudo /usr/local/bin/agent-bus-setup --runner install --user-runner --for 'alice'") {
		t.Fatalf("the Owner's not-ready line = %v", own)
	}
	other := setupNodeAskAI("alice", setupInstallHost{login: "bob", loginUID: "1001"}, nil, false, false)
	if other == nil || !strings.Contains(other.Error(), "node Owner") ||
		!strings.HasSuffix(other.Error(), "; the Owner starts theirs as alice: sudo /usr/local/bin/agent-bus-setup --runner install --user-runner --for 'alice'") {
		t.Fatalf("another login's not-ready line = %v", other)
	}
}
