package agentmeta

import (
	"encoding/json"
	"github.com/parf/ai-agent-bus/internal/version"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const fixture = `{"description":"Fixture agent","asks":["help-config","help-secret","help-json"],"license":"MIT","version":"1.2.3","released":"2026-11-07","methods":{"read":{"help":"Read facts","args":[{"name":"format","help":"Output form","type":["text","json"],"optional":true}],"returns":"facts"},"destroy":{"help":"Remove it","role":"admin","destructive":true}},"config":{"format":{"help":"Output format","type":["text","json"],"example":"other"}}}`

func TestStrictMetadataAndGeneratedHelp(t *testing.T) {
	m, err := Decode([]byte(fixture))
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{
		strings.Replace(fixture, `"license"`, `"licence"`, 1),
		strings.Replace(fixture, `"optional"`, `"optionl"`, 1),
		strings.Replace(fixture, `["text","json"]`, `"float"`, 1),
		strings.Replace(fixture, `["text","json"]`, `[]`, 1),
		fixture + ` {}`,
	} {
		if _, err := Decode([]byte(bad)); err == nil {
			t.Fatalf("invalid metadata loaded: %s", bad)
		}
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "env.dist"), []byte("# Token description.\n# Second comment.\nTOKEN= # required\n# Optional endpoint.\nENDPOINT=never-print-this-sentinel\n"), 0600); err != nil {
		t.Fatal(err)
	}
	help, err := m.Answer(dir, "help", nil, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, word := range []string{"Fixture agent", "v1.2.3 · released 2026-11-07 · MIT", "More: agent-bus help <name> config | secret | json", "read [format]", "text|json"} {
		if !strings.Contains(help, word) {
			t.Fatalf("help missing %q: %s", word, help)
		}
	}
	if strings.Contains(help, "destroy") {
		t.Fatal("unheld method role shown")
	}
	owner, _ := m.Answer(dir, "help", []string{"owner"}, true)
	if !strings.Contains(owner, `"destroy"`) {
		t.Fatal(owner)
	}
	cfg, _ := m.Answer(dir, "help-config", nil, false)
	if !strings.Contains(cfg, `example: "other"`) {
		t.Fatalf("stated enum example hidden: %s", cfg)
	}
	for _, jsonForm := range []bool{false, true} {
		secrets, err := m.Answer(dir, "help-secret", nil, jsonForm)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(secrets, "never-print-this-sentinel") {
			t.Fatalf("help-secret exposed value: %s", secrets)
		}
		for _, word := range []string{"TOKEN", "Token description.", "Second comment.", "ENDPOINT", "required"} {
			if !strings.Contains(secrets, word) {
				t.Fatalf("secret metadata missing %q: %s", word, secrets)
			}
		}
	}
}

func TestConfigWarningsNameUnknownAndEnumKeysWithoutValues(t *testing.T) {
	m, err := Decode([]byte(fixture))
	if err != nil {
		t.Fatal(err)
	}
	warnings := m.ConfigWarnings([]string{`AGENT_BUS_CONFIG={"unknown":"sentinel","format":"outside"}`})
	if len(warnings) != 2 || !strings.Contains(strings.Join(warnings, " "), "enum") || strings.Contains(strings.Join(warnings, " "), "sentinel") {
		t.Fatal(warnings)
	}
	if warnings := m.ConfigWarnings([]string{`AGENT_BUS_CONFIG={"format":"text"}`}); len(warnings) != 0 {
		t.Fatal(warnings)
	}
}

func TestMethodRoleAnyOfAndAutomaticRoles(t *testing.T) {
	m, err := Decode([]byte(`{"description":"Roles","methods":{"restart":{"help":"Restart","role":["operate","admin"]}}}`))
	if err != nil {
		t.Fatal(err)
	}
	for _, role := range []string{"operate", "admin", "owner", "maintainer"} {
		body, err := m.Answer(t.TempDir(), "help", []string{role}, false)
		if err != nil || !strings.Contains(body, "restart:") {
			t.Fatalf("role %s missing method: %s %v", role, body, err)
		}
	}
	body, _ := m.Answer(t.TempDir(), "help", []string{"reader"}, false)
	if strings.Contains(body, "restart:") {
		t.Fatal("unheld method shown")
	}
	for _, raw := range []string{`[]`, `null`, `["admin","admin"]`, `["bad-role"]`, `7`} {
		if _, err := Decode([]byte(`{"description":"x","methods":{"m":{"help":"h","role":` + raw + `}}}`)); err == nil {
			t.Fatalf("bad role loaded: %s", raw)
		}
	}
}

func TestMachineHelpIncludesWholeDescriptionWithoutValues(t *testing.T) {
	m, err := Decode([]byte(fixture))
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "env.dist"), []byte("# Token purpose\nTOKEN=secret-sentinel-value\n"), 0600)
	for _, format := range []bool{false, true} {
		body, err := m.Answer(dir, "help-json", nil, format)
		if err != nil {
			t.Fatal(err)
		}
		var data map[string]json.RawMessage
		if err := json.Unmarshal([]byte(body), &data); err != nil {
			t.Fatal(err)
		}
		for _, key := range []string{"description", "license", "version", "methods", "config", "secrets", "asks"} {
			if _, ok := data[key]; !ok {
				t.Fatalf("missing %s: %s", key, body)
			}
		}
		if strings.Contains(body, "secret-sentinel-value") || strings.Contains(body, "destroy") {
			t.Fatal(body)
		}
		if !strings.Contains(body, `"required":false`) || !strings.Contains(body, "Token purpose") || !strings.Contains(body, "help-json") {
			t.Fatal(body)
		}
	}
}

func TestReadableHelpPreservesOrderAndSeparatesTextFromJSON(t *testing.T) {
	raw := `{"description":"Route conversations","asks":["help-config","help-secret","help-json"],"version":"1.2.3","released":"2026-11-07","license":"LicenseRef-PolyForm-Strict-1.0.0","author":"Full author","homepage":"https://example.test/repo","docs":"https://example.test/docs/agents/chat.md","arguments":{"channel":{"help":"Channel name","type":"string"}},"methods":{"post":{"help":"Post a message","args":[{"name":"channel"},{"name":"thread","help":"Thread ID","json_only":true},{"name":"text","help":"Message","rest":true}],"example":"agent-bus call '#chat@t' 'post #general Hello'"},"add":{"text":"sub add <channel> <target>","help":"Forward messages","args":[{"name":"channel"},{"name":"target","help":"Destination"}],"destructive":true},"help":{"help":"Help"}}}`
	m, err := Decode([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	body, err := m.Answer(t.TempDir(), "help", nil, false, "#chat/work@t")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"post <channel> <text...>:", "[destructive] sub add <channel> <target>:", "Arguments\nchannel (string): Channel name", "Examples\nagent-bus call", "v1.2.3 · released 2026-11-07 · PolyForm Strict · example.test/repo · © Full author\nDocs: https://example.test/docs/agents/chat.md\nMore: agent-bus help '#chat/work@t' config | secret | json"} {
		if !strings.Contains(body, want) {
			t.Fatalf("missing %q: %s", want, body)
		}
	}
	for _, absent := range []string{"<thread>", "help:", "Author:", "License:", "sub.add"} {
		if strings.Contains(body, absent) {
			t.Fatalf("text contains %q: %s", absent, body)
		}
	}
	if strings.Count(body, "Channel name") != 1 || strings.Index(body, "post <") > strings.Index(body, "sub add <") {
		t.Fatal("shared argument duplicated or author order lost: " + body)
	}

	// The same fixture must render identically in the native Python fallback.
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "agent.json"), []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	helper, err := filepath.Abs("../../agents/shared")
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("python3", "-c", "import sys; sys.path.insert(0,sys.argv[1]); from metadata import answer; print(answer(sys.argv[2], roles=[]))", helper, dir)
	cmd.Env = append(os.Environ(), "AGENT_BUS_NAME=#chat/work@t", "PYTHONDONTWRITEBYTECODE=1")
	native, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("Python help: %v: %s", err, native)
	}
	if strings.TrimSpace(string(native)) != body {
		t.Fatalf("Python/Go help differs:\nPython:\n%s\nGo:\n%s", native, body)
	}
	machine, _ := m.Answer(t.TempDir(), "help-json", nil, false)
	for _, want := range []string{`"thread"`, `"json_only":true`, `"author":"Full author"`, `"license":"LicenseRef-PolyForm-Strict-1.0.0"`, `"help":"Channel name"`} {
		if !strings.Contains(machine, want) {
			t.Fatalf("machine help lost %q: %s", want, machine)
		}
	}
	for _, bad := range []string{strings.Replace(raw, `"name":"channel"`, `"name":"missing"`, 1), strings.Replace(raw, `"json_only":true`, `"json_only":"yes"`, 1), strings.Replace(raw, `"text":"sub add <channel> <target>"`, `"text":3`, 1)} {
		if _, err := Decode([]byte(bad)); err == nil {
			t.Fatal("invalid metadata loaded: " + bad)
		}
	}
}

func TestNativeHelpDeclaration(t *testing.T) {
	for _, value := range []string{`"native"`, `""`} {
		m, err := Decode([]byte(`{"description":"fixture","help":` + value + `}`))
		if err != nil {
			t.Fatal(err)
		}
		if value == `"native"` && m.Help != "native" {
			t.Fatal("native help switch lost")
		}
	}
	for _, value := range []string{`"generic"`, `true`, `[]`} {
		if _, err := Decode([]byte(`{"description":"fixture","help":` + value + `}`)); err == nil {
			t.Fatalf("invalid help accepted: %s", value)
		}
	}
}

func TestSecretHelpShowsRequiredAndDefaultFlagsOnly(t *testing.T) {
	m, err := Decode([]byte(fixture))
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "env.dist"), []byte("A= # required\nB=private-default # required description\nC=\nD=other-default\n"), 0600); err != nil {
		t.Fatal(err)
	}
	text, err := m.Answer(dir, "help-secret", nil, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"A (required)", "B (required; has default)", "C (optional)", "D (optional; has default)"} {
		if !strings.Contains(text, want) {
			t.Fatal("missing declaration flags", text)
		}
	}
	whole, err := m.Answer(dir, "help-json", nil, false)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(text+whole, "private-default") || strings.Contains(text+whole, "other-default") || !strings.Contains(whole, `"has_default":true`) {
		t.Fatal("default secrecy or machine flags lost")
	}
}

func TestDocsLinkIsOptionalAndOnlyTheDocsKeyIsNew(t *testing.T) {
	m, err := Decode([]byte(`{"description":"Fixture","docs":"https://example.test/docs/agents/f.md"}`))
	if err != nil {
		t.Fatal(err)
	}
	data, err := m.Answer(t.TempDir(), "help-json", nil, false)
	if err != nil || !strings.Contains(data, `"docs":"https://example.test/docs/agents/f.md"`) {
		t.Fatalf("help-json lacks docs: %v %s", err, data)
	}
	m, err = Decode([]byte(`{"description":"Fixture","asks":["help-json"]}`))
	if err != nil {
		t.Fatal(err)
	}
	if body, _ := m.Answer(t.TempDir(), "help", nil, false); strings.Contains(body, "Docs:") || !strings.Contains(body, "\nMore: ") {
		t.Fatalf("no docs key must print no Docs line: %s", body)
	}
	if _, err := Decode([]byte(`{"description":"Fixture","doc":"https://example.test/"}`)); err == nil || !strings.Contains(err.Error(), `unknown field "doc"`) {
		t.Fatalf("misspelled docs key accepted: %v", err)
	}
}

func TestRejectUnsupportedManifestInputs(t *testing.T) {
	for _, input := range []string{
		`{"description":"fixture","needs":{"writable":["/work"]}}`,
		`{"description":"fixture","form":"std"}`,
		`{"description":"fixture","form":"msgpack"}`,
	} {
		if _, err := Decode([]byte(input)); err == nil {
			t.Fatalf("accepted unsupported manifest: %s", input)
		}
	}
	for _, form := range []string{"args", "json", "jsonl"} {
		if _, err := Decode([]byte(`{"description":"fixture","form":"` + form + `","needs":{"network":["example.com"],"memory":"64M"}}`)); err != nil {
			t.Fatalf("current form %s: %v", form, err)
		}
	}
}

func TestHelpReportsOnlyTheAgentsOwnVersionAndReleaseDay(t *testing.T) {
	write := func(path, text string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	// A package that carries the pack's VERSION and a source tree with the pack's tree VERSION: neither is the agent's.
	packaged := t.TempDir()
	write(filepath.Join(packaged, "support/agents/VERSION"), "9.8.7\n")
	tree := t.TempDir()
	write(filepath.Join(tree, "VERSION"), "9.8.6\n")
	write(filepath.Join(tree, "shared/metadata.py"), "")
	source := filepath.Join(tree, "chat")
	write(filepath.Join(source, "agent.json"), "{}")
	for _, c := range []struct {
		name, dir, version, released string
	}{
		{"package with a pack VERSION, no fields", packaged, "", ""},
		{"source tree with a pack VERSION, no fields", source, "", ""},
		{"a plain directory, no fields", t.TempDir(), "", ""},
		{"both fields", packaged, "2.0.1", "2026-11-07"},
		{"version only", source, "2.0.1", ""},
		{"released only", source, "", "2026-11-07"},
	} {
		manifest := Manifest{Description: "fixture", Version: c.version, Released: c.released}
		body, err := manifest.Answer(c.dir, "help-json", nil, false)
		if err != nil {
			t.Fatal(err)
		}
		var got map[string]json.RawMessage
		if err := json.Unmarshal([]byte(body), &got); err != nil {
			t.Fatal(err)
		}
		for field, want := range map[string]string{"version": c.version, "released": c.released} {
			raw, present := got[field]
			if want == "" && present {
				t.Errorf("%s: %s must be absent, got %s: %s", c.name, field, raw, body)
			}
			if want != "" && string(raw) != `"`+want+`"` {
				t.Errorf("%s: %s want %q, got %s", c.name, field, want, raw)
			}
		}
		text, err := manifest.Answer(c.dir, "help", nil, false)
		if err != nil {
			t.Fatal(err)
		}
		last := text[strings.LastIndex(text, "\n")+1:]
		for _, want := range []struct{ shown, token string }{{c.version, "v" + c.version}, {c.released, "released " + c.released}} {
			if (want.shown != "") != strings.Contains(text, want.token) {
				t.Errorf("%s: %q in the text help should be present=%v: %s", c.name, want.token, want.shown != "", text)
			}
		}
		if c.version == "" && c.released == "" && strings.Contains(text, "\n\n\n") {
			t.Errorf("%s: an empty footer line is written: %q", c.name, text)
		}
		if c.version == "" && c.released == "" && (strings.Contains(last, "v1.") || strings.Contains(last, "v0.") || strings.Contains(last, version.String)) {
			t.Errorf("%s: the footer names a version nobody declared: %q", c.name, last)
		}
	}
}
