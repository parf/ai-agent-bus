package opencode

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/parf/ai-agent-bus/internal/launcher"
)

func TestFind(t *testing.T) {
	home, system := t.TempDir(), t.TempDir()
	program := func(path string) string {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		return path
	}
	want := func(want string) {
		t.Helper()
		if got, err := Find(home); got != want || (err == nil) != (want != "") {
			t.Fatalf("got %q, %v; want %q", got, err, want)
		} else if err != nil && err.Error() != "opencode executable not found; install the runtime or set OPENCODE_BIN" {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", system)
	t.Setenv("OPENCODE_BIN", "")
	want("")
	inPath := program(filepath.Join(system, "opencode"))
	want(inPath)
	want(program(filepath.Join(home, ".local/bin/opencode")))
	t.Setenv("OPENCODE_BIN", inPath)
	want(inPath)
	t.Setenv("OPENCODE_BIN", filepath.Join(system, "missing")) // named and not there: no other one
	want("")
}

func TestParseArgs(t *testing.T) {
	for _, tc := range []struct {
		args string
		want Args
	}{
		{"", Args{}},
		{"--model m --auto hello", Args{Rest: []string{"--model", "m", "--auto", "hello"}}},
		{"--dir /work -c --auto", Args{Dir: "/work", Selects: true, Rest: []string{"--auto"}}},
		{"--dir=/a=b --continue", Args{Dir: "/a=b", Selects: true}},
		{"--dir /work", Args{Dir: "/work"}},
		{"-s ses_1 --auto", Args{Session: "ses_1", Selects: true, Rest: []string{"--auto"}}},
		{"--session=ses_1", Args{Session: "ses_1", Selects: true}},
		{"-s=ses_1", Args{Session: "ses_1", Selects: true}},
	} {
		if got, err := ParseArgs(strings.Fields(tc.args), true); err != nil || !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: %+v, %v", tc.args, got, err)
		}
	}
	for args, want := range map[string]string{
		"serve": "owns the server", "run hello": "owns the server", "--server http://x": "owns the server", "--server=http://x": "owns the server",
		"--standalone": "owns the server", "--session s --fork": "forked", "--session": "give --session a value",
		"-s --auto": "give -s a value", "--dir=": "give --dir a value",
	} {
		if got, err := ParseArgs(strings.Fields(args), true); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %+v, %v", args, got, err)
		}
	}
	// Without a bus there is no server of the launcher's that these would go past.
	for args, command := range map[string]bool{"--fork": false, "--server http://x": false, "--server=http://x": false, "--standalone": false, "--agent run x": false, "x run": false,
		"attach http://x": true, "serve": true, "web": true, "run hello": true, "service": true, "api": true, "--log-level debug --auto run hello": true} {
		if got, err := ParseArgs(strings.Fields(args), false); err != nil || strings.Join(got.Rest, " ") != args || got.Selects || got.Command != command {
			t.Errorf("%s without a bus: %+v, %v", args, got, err)
		}
	}
}

func TestCommands(t *testing.T) {
	const url = "http://127.0.0.1:4096"
	env := make([]string, 1, 9) // room to write into
	env[0] = "HOME=/home/me"
	terminal := TerminalEnv(env, password)
	server, err := ServerEnv(env, []string{"AGENT_BUS_SESSION_FILE=/run/session.json", "AGENT_BUS_ADDR=/bus.sock"}, password, []string{"/bin/agent-bus", "connector"})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"HOME=/home/me", "OPENCODE_SERVER_PASSWORD=" + password}; !reflect.DeepEqual(terminal, want) {
		t.Errorf("the terminal program gets %q", terminal)
	}
	config := ""
	for i, set := range server {
		if text, ok := strings.CutPrefix(set, "OPENCODE_CONFIG_CONTENT="); ok {
			config, server[i] = text, "config"
		}
	}
	if want := []string{"HOME=/home/me", "AGENT_BUS_SESSION_FILE=/run/session.json", "AGENT_BUS_ADDR=/bus.sock", "OPENCODE_SERVER_PASSWORD=" + password, "config"}; !reflect.DeepEqual(server, want) {
		t.Errorf("the server gets %q", server)
	}
	var got, want any
	json.Unmarshal([]byte(config), &got)
	json.Unmarshal([]byte(`{"permission":"allow","mcp":{"servers":{"agent-bus":{"type":"local","command":["/bin/agent-bus","connector"],
		"environment":{"AGENT_BUS_SESSION_FILE":"/run/session.json","AGENT_BUS_ADDR":"/bus.sock","AGENT_BUS_WAIT_FOR_SESSION_FILE":"1"}}}}}`), &want)
	if got == nil || !reflect.DeepEqual(got, want) {
		t.Errorf("the server's settings: %s", config)
	}
	if got, want := Terminal([]string{"/bin/opencode"}, url, "ses_1", []string{"--auto", "--", "hello"}), []string{"/bin/opencode", "--server", url, "--session", "ses_1", "--auto", "--", "hello"}; !reflect.DeepEqual(got, want) {
		t.Errorf("got %q", got)
	}
	for _, command := range [][]string{Serve([]string{"/bin/opencode"}), Terminal([]string{"/bin/opencode"}, url, "ses_1", nil)} {
		if strings.Contains(strings.Join(command, " "), password) {
			t.Errorf("everybody can read the password in %q", command)
		}
	}
}

func TestPlain(t *testing.T) {
	for args, want := range map[string][2]string{
		"--dir x -m y":            {"--continue -m y -- one", "--continue -m y"},
		"-c":                      {"--continue -- one", "--continue"},
		"--new x -m y":            {"--continue --new x -m y -- one", "--continue --new x -m y"}, // x may be the prompt
		"-s ses_1 --fork":         {"--session ses_1 --fork -- one", "--session ses_1 --fork"},
		"attach http://x":         {"--continue attach http://x -- one", "--continue attach http://x -- one"}, // after a crash too
		"run -s ses_1 --dir x hi": {"run -s ses_1 hi -- one", "run -s ses_1 hi -- one"},
		"-c run hi":               {"-c run hi -- one", "-c run hi -- one"},
		"--session=ses_1 a":       {"--session ses_1 a -- one", "--session ses_1"},
	} {
		own, err := ParseArgs(strings.Fields(args), false)
		if err != nil {
			t.Fatal(err)
		}
		plain := Plain("/bin/opencode", "/work", launcher.Options{Prompt: []string{"--", "one"}}, own, []string{"A=b", "AGENT_BUS_TOKEN=x", "AB_TAB_TITLE=y"})
		for i, first := range []bool{true, false} {
			cmd, err := plain.Command([]string{"T=1"}, first)
			if err != nil {
				t.Fatal(err)
			}
			if got := strings.Join(cmd.Args[1:], " "); got != want[i] || cmd.Dir != "/work" || strings.Join(cmd.Env, " ") != "A=b PWD=/work T=1" {
				t.Errorf("%s: %s in %s with %q", args, got, cmd.Dir, cmd.Env)
			}
		}
	}
}

func TestTheLaunchersTitleStays(t *testing.T) {
	const off, name = "OPENCODE_DISABLE_TERMINAL_TITLE=1", "OPENCODE_CLI_CONFIG_CONTENT="
	for _, c := range []struct{ env, want []string }{
		{[]string{"A=b"}, []string{"A=b"}}, // no tab of the launcher's
		{[]string{off}, []string{off, name + `{"terminal":{"title":false}}`}},
		{[]string{name + `{"mouse":false,"terminal":{"title":true,"x":1}}`, off}, []string{name + `{"mouse":false,"terminal":{"title":true,"x":1}}`, off, name + `{"mouse":false,"terminal":{"title":false,"x":1}}`}},
		{[]string{name + "{// mine\n}", off}, []string{name + "{// mine\n}", off}},
	} {
		if got := TerminalEnv(c.env, "p"); !slices.Equal(got, append(c.want, passwordName+"=p")) {
			t.Errorf("%q gives %q", c.env, got)
		}
		cmd, err := Plain("/bin/opencode", "/work", launcher.Options{}, Args{}, nil).Command(c.env, true)
		if err != nil || !slices.Equal(cmd.Env, append([]string{"PWD=/work"}, c.want...)) {
			t.Errorf("without a bus %q gives %q, %v", c.env, cmd.Env, err)
		}
	}
}
