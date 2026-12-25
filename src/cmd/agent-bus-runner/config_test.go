package main

import (
	"flag"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// What is installed loads as the approved formats say: a good agent with its
// instances, and every bad file refused by name rather than skipped.
func TestTheRunnerLoadsWhatIsInstalledAndRefusesTheRestByName(t *testing.T) {
	home := t.TempDir()
	agents, host := filepath.Join(home, "agent.d"), filepath.Join(home, "runner")
	writeFile(t, filepath.Join(agents, "hello", "agent.json"), `{"description":"Test agent","command":"./hello.sh","form":"args","processes":"0..3","idle":"5m"}`)
	writeFile(t, filepath.Join(agents, "mail", "agent.json"), `{"description":"Test agent","command":"./fetch.sh","processes":2}`)
	writeFile(t, filepath.Join(agents, "typo", "agent.json"), `{"comand":"./x.sh"}`)
	writeFile(t, filepath.Join(agents, "nocmd", "agent.json"), `{"form":"json"}`)
	writeFile(t, filepath.Join(agents, "badspan", "agent.json"), `{"description":"Test agent","command":"x","processes":"5..2"}`)
	writeFile(t, filepath.Join(agents, "bare", "README"), "no agent.json here")
	writeFile(t, filepath.Join(host, "agents.json"), `{
		"mail/work": {"enabled": true},
		"mail/home": {"enabled": false},
		"ghost": {"enabled": true}
	}`)

	list, err := load(agents, host)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]installed{}
	for _, in := range list {
		got[in.Key] = in
	}
	want := map[string]string{ // key: the refusal it must carry, "" for none
		"hello":     "",
		"mail/work": "",
		"mail/home": "",
		"typo":      `unknown field "comand"`,
		"nocmd":     "command is required",
		"badspan":   `processes "5..2"`,
		"bare":      "agent.json: missing",
		"ghost":     "no agent ghost is installed",
	}
	if len(got) != len(want) {
		t.Fatalf("loaded %d, want %d: %+v", len(got), len(want), list)
	}
	for key, refusal := range want {
		in, ok := got[key]
		switch {
		case !ok:
			t.Errorf("%s was not loaded", key)
		case refusal == "" && in.Refused != "":
			t.Errorf("%s was refused: %s", key, in.Refused)
		case refusal != "" && !strings.Contains(in.Refused, refusal):
			t.Errorf("%s: refused %q, want it to say %q", key, in.Refused, refusal)
		}
	}
	if s := got["hello"].Span; s.Min != 0 || s.Max != 3 {
		t.Errorf("hello's processes are %+v, want 0..3", s)
	}
	if s := got["mail/work"].Span; s.Min != 2 || s.Max != 2 {
		t.Errorf("mail's processes are %+v, want 2", s)
	}
	if got["mail/home"].enabled() || !got["mail/work"].enabled() || !got["hello"].enabled() {
		t.Error("enabled is not what agents.json says, with on as the default")
	}
}

// A broken agents.json refuses the whole load: every host decision is in it.
func TestABrokenHostFileRefusesTheLoad(t *testing.T) {
	home := t.TempDir()
	writeFile(t, filepath.Join(home, "agent.d", "hello", "agent.json"), `{"description":"Test agent","command":"x"}`)
	writeFile(t, filepath.Join(home, "runner", "agents.json"), `{"hello": {"enabld": true}}`)
	if _, err := load(filepath.Join(home, "agent.d"), filepath.Join(home, "runner")); err == nil || !strings.Contains(err.Error(), `unknown field "enabld"`) {
		t.Fatalf("a typo in agents.json was not refused by name: %v", err)
	}
}

// The agents this repository ships load cleanly: a typo in one is caught here,
// not when somebody first deploys it through the runner.
func TestTheShippedAgentsLoad(t *testing.T) {
	source, err := filepath.Abs(filepath.Join("..", "..", "agents"))
	if err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(source)
	if err != nil {
		t.Fatal(err)
	}
	packages := t.TempDir()
	for _, entry := range entries {
		// Shared contains bundled source, not an agent. Standalone agents have their own units; every runner package still
		// goes through load, including packages with a missing agent.json.
		if !entry.IsDir() || (entry.Name() == "standalone" || entry.Name() == "shared") {
			continue
		}
		dir := filepath.Join(packages, entry.Name())
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		author, err := os.ReadFile(filepath.Join(source, entry.Name(), "agent.json"))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "agent.json"), author, 0600); err != nil {
			t.Fatal(err)
		}
		// The picture agent.json names ships beside it (the package's image).
		if picture, err := os.ReadFile(filepath.Join(source, entry.Name(), "agent.webp")); err == nil {
			if err := os.WriteFile(filepath.Join(dir, "agent.webp"), picture, 0600); err != nil {
				t.Fatal(err)
			}
		}
	}
	list, err := load(packages, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if len(list) == 0 {
		t.Fatal("no shipped agent was found")
	}
	for _, in := range list {
		if in.Refused != "" {
			t.Errorf("shipped agent %s is refused: %s", in.Key, in.Refused)
		}
		// Messaging agents share the category declared in agent.json.
		if in.Key == "slack" && strings.Join(in.Agent.Tags, ",") != "messaging" {
			t.Errorf("the shipped slack agent's tags are %q, not [messaging]", in.Agent.Tags)
		}
		if in.Key == "telegram" && strings.Join(in.Agent.Tags, ",") != "messaging" {
			t.Errorf("the shipped telegram agent's tags are %q, not [messaging]", in.Agent.Tags)
		}
		if in.Key == "nc-talk" && strings.Join(in.Agent.Tags, ",") != "messaging" {
			t.Errorf("the shipped nc-talk agent's tags are %q, not [messaging]", in.Agent.Tags)
		}
	}
}

func TestDescriptionRequiredByName(t *testing.T) {
	for _, description := range []string{``, `,"description":""`, `,"description":"   "`} {
		home := t.TempDir()
		writeFile(t, filepath.Join(home, "agent.d", "unnamed", "agent.json"), `{"command":"true"`+description+`}`)
		list, err := load(filepath.Join(home, "agent.d"), filepath.Join(home, "runner"))
		if err != nil || len(list) != 1 || list[0].Key != "unnamed" || !strings.Contains(list[0].Refused, "description is required") {
			t.Fatalf("missing description must refuse unnamed: %+v, %v", list, err)
		}
	}
}

func TestLoadRejectsLinkedAuthorManifest(t *testing.T) {
	agents := t.TempDir()
	dir := filepath.Join(agents, "linked")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	private := filepath.Join(t.TempDir(), "manifest")
	writeFile(t, private, `{"description":"private-sentinel","command":"echo should-not-run"}`)
	if err := os.Symlink(private, filepath.Join(dir, "agent.json")); err != nil {
		t.Fatal(err)
	}
	got, err := load(agents, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || !strings.Contains(got[0].Refused, "agent.json") || got[0].Agent.Description != "" {
		t.Fatal("linked author manifest loaded instead of being refused")
	}
}

func TestRunnerRefusesRetiredInventoryFields(t *testing.T) {
	for _, field := range []string{"version", "origin", "first_started", "last_started"} {
		var entry hostEntry
		if err := strictData("agents.json", []byte(`{"`+field+`":null}`), &entry); err == nil {
			t.Fatalf("accepted retired %s", field)
		}
	}
	var entry hostEntry
	if err := strictData("agents.json", []byte(`{"enabled":true,"tags":["ops"],"name":"#worker@h","limits":{"memory":"64M"}}`), &entry); err != nil {
		t.Fatal(err)
	}
	if entry.Enabled == nil || !*entry.Enabled || entry.Name != "#worker@h" {
		t.Fatalf("current settings lost: %+v", entry)
	}
}

func TestRunnerInventoryUsesExactUniqueFields(t *testing.T) {
	for _, body := range []string{`{"Enabled":true}`, `{"enabled":true,"enabled":false}`, `{"enabled":true} {}`} {
		var entry hostEntry
		if err := strictData("agents.json", []byte(body), &entry); err == nil {
			t.Fatalf("accepted noncanonical inventory %s", body)
		}
	}
}

func TestRunnerFlagsRejectTrailingArgumentsBeforeStartup(t *testing.T) {
	for _, args := range [][]string{{"--host=/tmp/fixture", "junk", "-old"}, {"--host=/tmp/fixture", "--", "junk"}, {"-host=/tmp/fixture"}, {"-h"}} {
		fs := flag.NewFlagSet("runner", flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		fs.String("host", "", "")
		if err := parseRunnerFlags(fs, args); err == nil {
			t.Fatalf("accepted %q", args)
		}
	}
	fs := flag.NewFlagSet("runner", flag.ContinueOnError)
	host := fs.String("host", "", "")
	if err := parseRunnerFlags(fs, []string{"--host", "/tmp/fixture"}); err != nil || *host != "/tmp/fixture" {
		t.Fatalf("current flag: %q %v", *host, err)
	}
}
