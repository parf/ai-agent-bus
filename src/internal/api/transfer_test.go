package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/parf/ai-agent-bus/internal/auth"
	"github.com/parf/ai-agent-bus/internal/authkeys"
	"github.com/parf/ai-agent-bus/internal/backup"
	"github.com/parf/ai-agent-bus/internal/core"
	"github.com/parf/ai-agent-bus/internal/protocol"
	"github.com/parf/ai-agent-bus/internal/store/memory"
)

func transferServer(t *testing.T) (*Server, *auth.Tokens) {
	t.Helper()
	b := core.New()
	store := memory.NewState()
	if err := b.Persistence(store); err != nil {
		t.Fatal(err)
	}
	if e := b.EstablishDaemonOwner("owner@h"); e != nil {
		t.Fatal(e)
	}
	tokens, e := auth.Load(store.Tokens())
	if e != nil {
		t.Fatal(e)
	}
	return New(b, tokens, "owner@h"), tokens
}
func localTransfer(t *testing.T, s *Server, who, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	raw, e := json.Marshal(body)
	if e != nil {
		t.Fatal(e)
	}
	n, e := protocol.ParseName(who)
	if e != nil {
		t.Fatal(e)
	}
	w := httptest.NewRecorder()
	s.HandlerFor(n).ServeHTTP(w, httptest.NewRequest("POST", path, bytes.NewReader(raw)))
	return w
}
func TestRecordTransferAPIEnrolledRecipientAndOriginalAuthority(t *testing.T) {
	s, tokens := transferServer(t)
	for _, name := range []string{"administrator@h", "ordinary@h"} {
		if _, e := s.bus.SetUser("owner@h", protocol.User{Name: name}, true); e != nil {
			t.Fatal(e)
		}
	}
	if e := s.bus.SetGroup("owner@h", core.AdministratorsGroup, []string{"owner@h", "administrator@h"}); e != nil {
		t.Fatal(e)
	}
	key := filepath.Join(t.TempDir(), "id_ed25519")
	if out, e := exec.Command("ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-f", key).CombinedOutput(); e != nil {
		t.Fatalf("ssh-keygen: %s", out)
	}
	pub, e := os.ReadFile(key + ".pub")
	if e != nil {
		t.Fatal(e)
	}
	enrolled := filepath.Join(t.TempDir(), ".ssh", "authorized_keys")
	line, e := authkeys.Line("/usr/local/bin/agent-bus-token", "owner@h", string(pub))
	if e != nil {
		t.Fatal(e)
	}
	if e = authkeys.Write(enrolled, []string{line}); e != nil {
		t.Fatal(e)
	}
	s.SSHKeys(enrolled, "/usr/local/bin/agent-bus-token")
	dir := t.TempDir()
	s.RecordBackups(dir)
	if _, e = s.bus.Register(protocol.Record{Name: "#fixture@h", Kind: protocol.KindAgent, Owner: "owner@h"}); e != nil {
		t.Fatal(e)
	}
	if _, e = s.bus.SetSecret("#fixture@h", "owner@h", "KEY=private-api-fixture"); e != nil {
		t.Fatal(e)
	}
	secretToken, e := tokens.Issue("#fixture@h")
	if e != nil {
		t.Fatal(e)
	}
	for _, who := range []string{"administrator@h", "ordinary@h"} {
		for _, path := range []string{"/records/export", "/records/import"} {
			w := localTransfer(t, s, who, path, map[string]any{})
			if w.Code != http.StatusForbidden {
				t.Fatalf("%s %s: %d", who, path, w.Code)
			}
		}
	}
	w := localTransfer(t, s, "owner@h", "/records/export", ExportRequest{Download: true})
	if w.Code != http.StatusOK {
		t.Fatalf("export: %d %s", w.Code, w.Body.String())
	}
	if strings.Contains(w.Body.String(), "private-api-fixture") || strings.Contains(w.Body.String(), secretToken) {
		t.Fatal("export API leaked plaintext")
	}
	var reply ExportReply
	if json.Unmarshal(w.Body.Bytes(), &reply) != nil {
		t.Fatal("export response")
	}
	plain, e := backup.Decrypt(context.Background(), reply.Ciphertext, key)
	if e != nil {
		t.Fatal(e)
	}
	manifest, files, e := backup.Unpack(plain)
	if e != nil {
		t.Fatal(e)
	}
	if manifest.Info.Who != "owner@h" || len(manifest.Info.Recipients) != 1 {
		t.Fatal("recipient/caller info")
	}
	var data core.RecordBackup
	if json.Unmarshal(files["records.json"], &data) != nil {
		t.Fatal("record payload")
	}
	dest, _ := transferServer(t)
	w = localTransfer(t, dest, "owner@h", "/records/import", ImportRequest{Data: data, Choices: core.ImportChoices{KeepExisting: []string{"all"}}})
	if w.Code != http.StatusOK {
		t.Fatalf("import: %d %s", w.Code, w.Body.String())
	}
	if _, pair, ok := dest.tokens.Credential(secretToken); !ok || dest.bus.CheckCredential("#fixture@h", pair) != nil {
		t.Fatal("API import lost credential")
	}
	// Default mode stores only ciphertext plus an adjacent public sidecar.
	w = localTransfer(t, s, "owner@h", "/records/export", ExportRequest{})
	if w.Code != http.StatusOK {
		t.Fatalf("default export: %d", w.Code)
	}
	if json.Unmarshal(w.Body.Bytes(), &reply) != nil {
		t.Fatal("default response")
	}
	cipher, e := os.ReadFile(reply.ArchivePath)
	if e != nil {
		t.Fatal(e)
	}
	sidecar, e := os.ReadFile(reply.InfoPath)
	if e != nil {
		t.Fatal(e)
	}
	p, e := backup.Decrypt(context.Background(), cipher, key)
	if e != nil {
		t.Fatal(e)
	}
	m, _, e := backup.Unpack(p)
	if e != nil {
		t.Fatal(e)
	}
	if e = backup.CheckSidecar(cipher, m, sidecar); e != nil {
		t.Fatal(e)
	}
	// Missing enrolled key must not produce an unencrypted export.
	s.SSHKeys("", "")
	w = localTransfer(t, s, "owner@h", "/records/export", ExportRequest{Download: true})
	if w.Code == http.StatusOK {
		t.Fatal("unenrolled recipient exported")
	}
}

func TestRecordImportAPIRequiresLocalSocketEvenWithOwnerToken(t *testing.T) {
	s, tokens := transferServer(t)
	token, e := tokens.Issue("owner@h")
	if e != nil {
		t.Fatal(e)
	}
	req := httptest.NewRequest("POST", "/records/import", strings.NewReader(`{"data":{"format":1}}`))
	req.Header.Set(HeaderToken, token)
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusForbidden {
		t.Fatal("remote Owner submitted plaintext import")
	}
}

func TestRecordTransferOwnerGateBeforeReadingPrivateBody(t *testing.T) {
	s, _ := transferServer(t)
	if _, e := s.bus.SetUser("owner@h", protocol.User{Name: "administrator@h"}, true); e != nil {
		t.Fatal(e)
	}
	if e := s.bus.SetGroup("owner@h", core.AdministratorsGroup, []string{"owner@h", "administrator@h"}); e != nil {
		t.Fatal(e)
	}
	who, _ := protocol.ParseName("administrator@h")
	for _, path := range []string{"/records/export", "/records/import"} {
		body := &countedBody{Reader: strings.NewReader(`{"data":{"format":1}}`)}
		req := httptest.NewRequest("POST", path, nil)
		req.Body = body
		w := httptest.NewRecorder()
		s.HandlerFor(who).ServeHTTP(w, req)
		if w.Code != http.StatusForbidden || body.read != 0 {
			t.Fatalf("%s: Owner gate read %d bytes or answered %d", path, body.read, w.Code)
		}
	}
}

func fixtureKey(t *testing.T) (string, string) {
	t.Helper()
	key := filepath.Join(t.TempDir(), "id_ed25519")
	if out, e := exec.Command("ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-f", key).CombinedOutput(); e != nil {
		t.Fatalf("ssh-keygen: %s", out)
	}
	pub, e := os.ReadFile(key + ".pub")
	if e != nil {
		t.Fatal(e)
	}
	return key, strings.TrimSpace(string(pub))
}

// A runner's backup keys are its Owner's enrolled keys, answered only to the
// host runner #runner or a #runner/… agent, and always with its own Owner's; the call cannot name a key
// (Plans/R1.1/TODO.md#backup-acceptance). The person is the record's Owner,
// not the runner's name (J191): a root runner and a user-account runner of one
// bare-named Owner are both answered, as the installed ones are.
func TestRunnerBackupKeysOnlyTheOwnersOwnRunner(t *testing.T) {
	s, _ := transferServer(t)
	people := []string{"alice@h", "bob@h", "dave@h", "parf", "erin@h"}
	for _, name := range people {
		if _, e := s.bus.SetUser("owner@h", protocol.User{Name: name}, true); e != nil {
			t.Fatal(e)
		}
	}
	pub := map[string]string{}
	var lines []string
	for _, name := range people[:4] {
		_, p := fixtureKey(t)
		k, e := authkeys.Ed25519(p)
		if e != nil {
			t.Fatal(e)
		}
		pub[name] = k
		line, e := authkeys.Line("/usr/local/bin/agent-bus-token", name, p)
		if e != nil {
			t.Fatal(e)
		}
		lines = append(lines, line)
	}
	enrolled := filepath.Join(t.TempDir(), ".ssh", "authorized_keys")
	if e := authkeys.Write(enrolled, lines); e != nil {
		t.Fatal(e)
	}
	s.SSHKeys(enrolled, "/usr/local/bin/agent-bus-token")
	for name, owner := range map[string]string{
		"#runner/alice@h": "alice@h", "#runner/bob@h": "bob@h", "#runner/erin@h": "erin@h",
		"#runner/dave@h": "bob@h", // bob's runner, named for dave
		// One bare-named Owner's root runner and user-account runner.
		"#runner/parf@h": "parf", "#runner/parf-user@h": "parf",
		"#hello@h":         "alice@h",
		"#runner-up/bob@h": "bob@h", // a runner in name only
		// The host runner, bare #runner: one is parf's, one bob's on
		// another realm; neither gives power over a #runner/… record.
		"#runner@h": "parf", "#runner@other": "bob@h",
		"#hello/runner@h": "alice@h", "#runners@h": "alice@h", // runner as an instance, a longer name
	} {
		if _, e := s.bus.Register(protocol.Record{Name: name, Kind: protocol.KindAgent, Owner: owner}); e != nil {
			t.Fatal(e)
		}
	}
	keysOf := func(who string, body any) (int, string, RunnerBackupKeys) {
		w := localTransfer(t, s, who, "/runner/backup-keys", body)
		var out RunnerBackupKeys
		if w.Code == http.StatusOK && json.Unmarshal(w.Body.Bytes(), &out) != nil {
			t.Fatalf("%s: answer %s", who, w.Body.String())
		}
		return w.Code, w.Body.String(), out
	}
	for who, want := range map[string]string{
		"#runner/alice@h": "alice@h", "#runner/bob@h": "bob@h",
		"#runner/parf@h": "parf", "#runner/parf-user@h": "parf",
		// Named for dave, who has a key of his own: bob's runner gets bob's.
		"#runner/dave@h": "bob@h",
		// The bare #runner is answered its own Owner's keys, whoever that is.
		"#runner@h": "parf", "#runner@other": "bob@h",
	} {
		code, body, out := keysOf(who, map[string]any{})
		if code != http.StatusOK || out.Owner != want || len(out.Recipients) != 1 || out.Recipients[0] != pub[want] || len(out.Fingerprints) != 1 {
			t.Fatalf("%s: %d %s", who, code, body)
		}
		for name, k := range pub {
			if name != want && strings.Contains(body, strings.Fields(k)[1]) {
				t.Fatalf("%s was answered %s's key", who, name)
			}
		}
	}
	// A runner's Owner, an agent that is no runner and one of another template
	// are refused, and see no key at all.
	for _, who := range []string{"alice@h", "parf", "#hello@h", "#runner-up/bob@h", "#hello/runner@h", "#runners@h"} {
		code, body, _ := keysOf(who, map[string]any{})
		if code != http.StatusForbidden || strings.Contains(body, "ssh-ed25519") {
			t.Fatalf("%s: %d %s", who, code, body)
		}
	}
	// A key in the call is refused, even from the Owner's own runner.
	for _, body := range []map[string]any{{"key": pub["bob@h"]}, {"recipients": []string{pub["bob@h"]}}} {
		code, answer, _ := keysOf("#runner/alice@h", body)
		if code != http.StatusBadRequest || strings.Contains(answer, "ssh-ed25519") {
			t.Fatalf("a key in the call: %d %s", code, answer)
		}
	}
	// No enrolled key: refused by name, never an empty list to encrypt to.
	if code, body, _ := keysOf("#runner/erin@h", map[string]any{}); code != http.StatusBadRequest || !strings.Contains(body, "erin@h") {
		t.Fatalf("no key: %d %s", code, body)
	}
}
