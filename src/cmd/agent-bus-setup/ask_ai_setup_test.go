package main

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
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
			err := provisionAskAIRunner(tc.owner, tc.login, func() (string, error) {
				steps = append(steps, "socket")
				return tc.you, tc.socketErr
			}, func() error {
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

func TestSetupAskAIRequiresTmuxAtTheRunnersPath(t *testing.T) {
	f := newSetupPrereqFixture(t)
	f.available("tmux", "tar")
	f.host.tmuxPath = filepath.Join(f.tools, "tmux")
	if err := f.host.prepare("linux", headlessLayout); err == nil || !strings.Contains(err.Error(), f.host.tmuxPath) {
		t.Fatalf("tmux found only through PATH: got %v; want the runner path named", err)
	}
	f.script(f.tools, "tmux", "exit 0")
	if err := f.host.prepare("linux", headlessLayout); err != nil {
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
		{`{"loggedIn":true}`, nil, "Ask AI ready\n"},
		{`{"loggedIn":false}`, nil, "Ask AI not ready: sign in to Claude: run ab-claude once"},
		{"private output", errors.New("private error"), "Ask AI not ready: sign in to Claude: run ab-claude once"},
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
