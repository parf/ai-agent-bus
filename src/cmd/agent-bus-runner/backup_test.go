package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/parf/ai-agent-bus/internal/api"
	"github.com/parf/ai-agent-bus/internal/backup"
	"github.com/parf/ai-agent-bus/internal/protocol"
)

func backupKey(t *testing.T) (string, string) {
	t.Helper()
	p := filepath.Join(t.TempDir(), "id_ed25519")
	if out, err := exec.Command("ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-f", p).CombinedOutput(); err != nil {
		t.Fatalf("ssh-keygen: %v %s", err, out)
	}
	pub, err := os.ReadFile(p + ".pub")
	if err != nil {
		t.Fatal(err)
	}
	return p, strings.TrimSpace(string(pub))
}

// keysDaemon answers /runner/backup-keys with recipients, as the daemon does
// for the Owner's runner, and records each call's body and every sent answer.
type keysDaemon struct {
	mu     sync.Mutex
	bodies []string
	sent   []protocol.Envelope
}

func (d *keysDaemon) serve(t *testing.T, recipients ...string) *client {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		d.mu.Lock()
		defer d.mu.Unlock()
		b, _ := io.ReadAll(req.Body)
		switch req.URL.Path {
		case "/runner/backup-keys":
			d.bodies = append(d.bodies, string(b))
			json.NewEncoder(w).Encode(api.RunnerBackupKeys{Owner: "alice@h", Recipients: recipients})
		case "/send":
			var e protocol.Envelope
			json.Unmarshal(b, &e)
			d.sent = append(d.sent, e)
			io.WriteString(w, `{}`)
		default:
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(srv.Close)
	return &client{http: srv.Client(), base: srv.URL, token: "RUNNER"}
}

// The secrets a runner/ holds, by where they sit; each is plain text a backup
// must never carry unencrypted.
var hostFixture = map[string]string{
	"runner.env":                  "AGENT_BUS_TOKEN=runner-token-fixture\n",
	"agents.json":                 `{"mail/home":{"enabled":true}}` + "\n",
	"tokens/%23mail%2Fhome@h":     "kept-token-fixture",
	"mail/env":                    "PASSWORD=agent-wide-secret-fixture\n",
	"mail/home/env":               "IMAP_USER=instance-secret-fixture\n",
	"mail/agent.json":             `{"processes":2}`,
	"mail/home/settings.json":     `{"retry":{"enabled":false}}`,
	"work/mail/home/db":           "work-data-fixture",
	".deploy/id_ed25519":          "deploy-key-fixture",
	".merged/mail/.files/x":       "merged-fixture",
	"backups/previous.tar.gz.age": "previous-backup-fixture",
}

func backupFixture(t *testing.T) (*runner, *keysDaemon, string) {
	t.Helper()
	home := t.TempDir()
	_, public := backupKey(t)
	r := &runner{name: "#runner/alice@h", agents: filepath.Join(home, "agent.d"), host: filepath.Join(home, "runner"), say: io.Discard}
	for name, body := range hostFixture {
		writeFile(t, filepath.Join(r.host, filepath.FromSlash(name)), body)
	}
	r.installed = []installed{
		{Key: "mail", Dir: "mail", Source: r.agents, Path: filepath.Join(r.agents, "mail")},
		{Key: "mail/home", Dir: "mail", Source: r.agents, Path: filepath.Join(r.agents, "mail")},
		{Key: "memex", Dir: "memex", Source: r.agents, Path: "/home/alice/src/memex"},
		{Key: "hello", Dir: "hello", Source: "/usr/local/lib/agent-bus/current/agents", Bundled: true},
	}
	d := &keysDaemon{}
	r.bus = d.serve(t, public)
	return r, d, public
}

// newBackups is what the backup call added to runner/backups.
func newBackups(t *testing.T, r *runner) []string {
	t.Helper()
	list, _ := filepath.Glob(filepath.Join(r.host, "backups", "runner-*.tar.gz.age"))
	sort.Strings(list)
	return list
}

// RBK1 (Plans/R1.1/TODO.md#backup-acceptance): created from the Owner's public
// key alone, restored with the matching private key, refused with any other.
func TestBackupRestoresWithTheOwnersKeyAndNoOther(t *testing.T) {
	r, d, _ := backupFixture(t)
	private, public := backupKey(t)
	unrelated, _ := backupKey(t)
	r.bus = d.serve(t, public) // the runner is told the public key only
	answer, err := r.backup(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(d.bodies) != 1 || strings.TrimSpace(d.bodies[0]) != "{}" {
		t.Fatalf("the keys call carried %q, want an empty object", d.bodies)
	}
	at := strings.LastIndex(answer, "\nwritten runner/backups/")
	if at < 0 {
		t.Fatalf("the answer names no archive: %q", answer)
	}
	sidecar, where := answer[:at], answer[at+1:]
	for name, body := range hostFixture {
		if strings.Contains(answer, strings.TrimSpace(body)) {
			t.Fatalf("the answer carries %s's content", name)
		}
	}
	archives := newBackups(t, r)
	if len(archives) != 1 || !strings.Contains(where, filepath.Base(archives[0])) {
		t.Fatalf("archives %v, answer %q", archives, where)
	}
	cipher, err := os.ReadFile(archives[0])
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(cipher, []byte("age-encryption.org/v1\n")) {
		t.Fatal("the archive is not age ciphertext")
	}
	for name, body := range hostFixture {
		if bytes.Contains(cipher, []byte(strings.TrimSpace(body))) {
			t.Fatalf("the archive carries %s in plain text", name)
		}
	}
	if info, err := os.ReadFile(archives[0] + ".info"); err != nil || string(info) != sidecar {
		t.Fatalf("the answer is not the sidecar written beside the archive: %v", err)
	}

	// An unrelated key opens nothing, and writes nothing.
	target := filepath.Join(t.TempDir(), "restored")
	var out, errs bytes.Buffer
	if code := restoreMain([]string{archives[0], "--key=" + unrelated, "--host=" + target}, &out, &errs); code == 0 {
		t.Fatalf("an unrelated key restored: %s", out.String())
	}
	if _, err := os.Lstat(target); !os.IsNotExist(err) {
		t.Fatalf("a refused restore left %s", target)
	}

	// The Owner's key restores runner/ exactly, without what the backup leaves out.
	out.Reset()
	errs.Reset()
	if code := restoreMain([]string{archives[0], "--key=" + private, "--host=" + target}, &out, &errs); code != 0 {
		t.Fatalf("restore: %d %s", code, errs.String())
	}
	for name, body := range hostFixture {
		got, err := os.ReadFile(filepath.Join(target, filepath.FromSlash(name)))
		top, _, _ := strings.Cut(name, "/")
		switch {
		case top == "work" || top == ".deploy" || top == ".merged" || top == "backups":
			if !os.IsNotExist(err) {
				t.Errorf("restored %s, which the backup leaves out", name)
			}
		case err != nil || string(got) != body:
			t.Errorf("%s restored as %q, %v", name, got, err)
		}
	}
	for _, want := range []string{
		"reinstall mail: it was " + filepath.Join(r.agents, "mail") + "\n",
		"reinstall memex: it was " + filepath.Join(r.agents, "memex") + ", a link to /home/alice/src/memex\n",
		"bundled hello: comes with agent-bus",
		"re-provision host git access under runner/.deploy/",
		"work/ is not in the backup",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("restore did not say %q:\n%s", want, out.String())
		}
	}
	if strings.Count(out.String(), "reinstall mail") != 1 {
		t.Errorf("a package with two instances is named twice:\n%s", out.String())
	}
}

// No archive ever holds a backup, the agents' work, the host's git access or
// the merged overrides, however many backups runner/backups already holds.
func TestABackupNeverHoldsABackup(t *testing.T) {
	r, d, _ := backupFixture(t)
	private, public := backupKey(t)
	r.bus = d.serve(t, public)
	for i := 0; i < 2; i++ {
		if _, err := r.backup(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	archives := newBackups(t, r)
	if len(archives) != 2 {
		t.Fatalf("archives %v", archives)
	}
	cipher, err := os.ReadFile(archives[1])
	if err != nil {
		t.Fatal(err)
	}
	plain, err := backup.Decrypt(context.Background(), cipher, private)
	if err != nil {
		t.Fatal(err)
	}
	manifest, files, err := backup.Unpack(plain)
	if err != nil {
		t.Fatal(err)
	}
	if manifest.Info.Kind != backup.KindRunner || manifest.Info.Who != r.name || len(manifest.Info.Recipients) != 1 {
		t.Fatalf("info %+v", manifest.Info)
	}
	for name := range files {
		for _, out := range []string{"runner/backups/", "runner/work/", "runner/.deploy/", "runner/.merged/"} {
			if strings.HasPrefix(name, out) {
				t.Errorf("the archive holds %s", name)
			}
		}
	}
	if _, ok := files["runner/runner.env"]; !ok {
		t.Error("the archive lacks runner.env")
	}
}

// restore writes only into an empty directory: a runner's files are never
// overwritten, and a refused restore writes nothing.
func TestRestoreRefusesATargetThatHoldsAnything(t *testing.T) {
	r, d, _ := backupFixture(t)
	private, public := backupKey(t)
	r.bus = d.serve(t, public)
	if _, err := r.backup(context.Background()); err != nil {
		t.Fatal(err)
	}
	target := t.TempDir()
	writeFile(t, filepath.Join(target, "agents.json"), "{}\n")
	var out, errs bytes.Buffer
	if code := restoreMain([]string{"--key=" + private, "--host=" + target, newBackups(t, r)[0]}, &out, &errs); code != 1 || !strings.Contains(errs.String(), "not empty") {
		t.Fatalf("restore over a runner's files: %d %s %s", code, out.String(), errs.String())
	}
	entries, _ := os.ReadDir(target)
	if b, _ := os.ReadFile(filepath.Join(target, "agents.json")); len(entries) != 1 || string(b) != "{}\n" {
		t.Fatalf("a refused restore changed the target: %d entries, agents.json %q", len(entries), b)
	}
}

// Without age the backup is refused by name before anything is asked or
// written; it never falls back to plain text.
func TestBackupWithoutAgeIsRefusedByName(t *testing.T) {
	r, d, _ := backupFixture(t)
	t.Setenv("PATH", t.TempDir())
	if _, err := r.backupForPlatform(context.Background(), "linux", nil); err == nil || !strings.Contains(err.Error(), "needs the age command") {
		t.Fatalf("backup without age: %v", err)
	}
	if len(d.bodies) != 0 || len(newBackups(t, r)) != 0 {
		t.Fatalf("a refused backup asked for keys (%d) or wrote %v", len(d.bodies), newBackups(t, r))
	}
}

func TestLinuxBackupAndRestoreRefuseWritableAge(t *testing.T) {
	for _, tc := range []struct {
		name, reason      string
		dirMode, fileMode os.FileMode
	}{
		{"writable file", "no write permission for group or others", 0o700, 0o777},
		{"writable ancestor", "is writable by group or others", 0o775, 0o755},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, d, _ := backupFixture(t)
			parent := canonicalTestPath(t, t.TempDir())
			bin := filepath.Join(parent, "bin")
			if err := os.Mkdir(bin, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(parent, tc.dirMode); err != nil {
				t.Fatal(err)
			}
			executable := filepath.Join(bin, "age")
			if err := os.WriteFile(executable, []byte("#!/bin/sh\nexit 19\n"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(executable, tc.fileMode); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", bin)
			checkRefusal := func(operation string, err error) {
				t.Helper()
				if err == nil || !strings.Contains(err.Error(), executable) || !strings.Contains(err.Error(), tc.reason) {
					t.Errorf("Linux %s did not refuse unsafe age by path: %v", operation, err)
				}
			}
			_, err := r.backupForPlatform(context.Background(), "linux", nil)
			checkRefusal("backup", err)
			if len(d.bodies) != 0 || len(newBackups(t, r)) != 0 {
				t.Error("backup with unsafe age reached the daemon or wrote a file")
			}
			root := t.TempDir()
			archive := filepath.Join(root, "runner.tar.gz.age")
			target := filepath.Join(root, "restored")
			writeFile(t, archive, "age-encryption.org/v1\nfixture ciphertext\n")
			_, err = restore(context.Background(), archive, filepath.Join(root, "identity"), target, "linux", nil)
			checkRefusal("restore", err)
			if _, err := os.Stat(target); !os.IsNotExist(err) {
				t.Fatalf("restore with unsafe age touched the target: %v", err)
			}
		})
	}
}

func TestDarwinBackupUsesHomebrewAgeOutsidePath(t *testing.T) {
	r, _, _ := backupFixture(t)
	appleSilicon, intel := t.TempDir(), t.TempDir()
	if err := os.Mkdir(filepath.Join(appleSilicon, "age"), 0755); err != nil {
		t.Fatal(err)
	}
	linkFixtureAge(t, intel)
	t.Setenv("PATH", t.TempDir())
	if _, err := r.backupForPlatform(context.Background(), "darwin", []string{appleSilicon, intel}); err != nil {
		t.Fatalf("backup did not run the Homebrew age executable: %v", err)
	}
	if got := newBackups(t, r); len(got) != 1 {
		t.Fatalf("Homebrew age backup wrote %d archives, want one", len(got))
	}
}

func TestDarwinRestoreUsesHomebrewAgeOutsidePath(t *testing.T) {
	root, homebrew := t.TempDir(), t.TempDir()
	archive := filepath.Join(root, "runner.tar.gz.age")
	target := filepath.Join(root, "restored")
	const body = "fixture runner state\n"
	packed, err := backup.Pack(backup.Info{Kind: backup.KindRunner}, map[string][]byte{
		packagesFile:        []byte("[]"),
		"runner/runner.env": []byte(body),
	})
	if err != nil {
		t.Fatal(err)
	}
	executable := linkFixtureAge(t, homebrew)
	private, public := backupKey(t)
	cipher, err := backup.EncryptWithAge(context.Background(), executable, packed, []string{public})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(archive, cipher, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", t.TempDir())
	if _, err := restore(context.Background(), archive, private, target, "darwin", []string{homebrew}); err != nil {
		t.Fatalf("restore did not run the Homebrew age executable: %v", err)
	}
	restored, err := os.ReadFile(filepath.Join(target, "runner.env"))
	if err != nil || string(restored) != body {
		t.Fatalf("restored runner.env: %q, %v", restored, err)
	}
}

// Stage a Homebrew-style link to the installed age. A fake executable
// under scratch cannot pass the directory-chain check.
func linkFixtureAge(t *testing.T, bin string) string {
	t.Helper()
	executable, err := exec.LookPath("age")
	if err != nil {
		t.Fatal(err)
	}
	executable = canonicalTestPath(t, executable)
	if err := os.Symlink(executable, filepath.Join(bin, "age")); err != nil {
		t.Fatal(err)
	}
	return executable
}

func TestRunnerAgePrefersPathAndKeepsFallbackDarwinOnly(t *testing.T) {
	bin, appleSilicon, intel := t.TempDir(), t.TempDir(), t.TempDir()
	for dir, executable := range map[string]string{bin: "/bin/sh", appleSilicon: "/usr/bin/env", intel: "/bin/ls"} {
		if err := os.Symlink(executable, filepath.Join(dir, "age")); err != nil {
			t.Fatal(err)
		}
	}
	dirs := []string{appleSilicon, intel}
	t.Setenv("PATH", bin)
	if got, err := runnerAge("darwin", dirs, os.Geteuid()); err != nil || got != canonicalTestPath(t, filepath.Join(bin, "age")) {
		t.Fatalf("PATH should win: %q, %v", got, err)
	}
	t.Setenv("PATH", t.TempDir())
	if got, err := runnerAge("darwin", dirs, os.Geteuid()); err != nil || got != canonicalTestPath(t, filepath.Join(appleSilicon, "age")) {
		t.Fatalf("Apple Silicon Homebrew should precede Intel Homebrew: %q, %v", got, err)
	}
	if _, err := runnerAge("linux", dirs, os.Geteuid()); err == nil || !strings.Contains(err.Error(), "install age") {
		t.Fatalf("Linux must keep PATH-only lookup: %v", err)
	}
	firstFallback := filepath.Join(appleSilicon, "age")
	if err := os.Remove(firstFallback); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(firstFallback, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if got, err := runnerAge("darwin", dirs, os.Geteuid()); got != "" || err == nil || !strings.Contains(err.Error(), "executable file") {
		t.Fatalf("Darwin should refuse the first non-executable file: %q, %v", got, err)
	}
	if _, err := runnerAge("darwin", []string{t.TempDir()}, os.Geteuid()); err == nil ||
		!strings.Contains(err.Error(), "brew install age") || !strings.Contains(err.Error(), "src/INSTALL.md") {
		t.Fatalf("missing age on macOS should name Homebrew and INSTALL.md: %v", err)
	}
}

func TestDarwinAgeChecksSymlinkTargetsOnPathAndInHomebrew(t *testing.T) {
	root := canonicalTestPath(t, t.TempDir())
	for _, name := range []string{"path", "apple", "intel", "Cellar"} {
		if err := os.Mkdir(filepath.Join(root, name), 0755); err != nil {
			t.Fatal(err)
		}
	}
	pathDir, apple, intel := filepath.Join(root, "path"), filepath.Join(root, "apple"), filepath.Join(root, "intel")
	target := filepath.Join(root, "Cellar", "age")
	if err := os.WriteFile(target, []byte("#!/bin/sh\nexit 0\n"), 0755); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{pathDir, apple, intel} {
		if err := os.Symlink(target, filepath.Join(dir, "age")); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chmod(target, 0777); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, path string
		dirs       []string
	}{
		{"PATH", pathDir, []string{apple, intel}},
		{"Apple Silicon", "", []string{apple, intel}},
		{"Intel", "", []string{intel}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("PATH", tc.path)
			got, err := runnerAge("darwin", tc.dirs, os.Geteuid())
			if got != "" || err == nil || !strings.Contains(err.Error(), target) ||
				!strings.Contains(err.Error(), "no write permission for group or others") {
				t.Fatalf("writable age target was not refused by name: %q, %v", got, err)
			}
		})
	}
	if err := os.Chmod(target, 0755); err != nil {
		t.Fatal(err)
	}
	// The fixture's owner stands in for the Homebrew installer. Simulate
	// a runner belonging to another login, without requiring sudo.
	owner := os.Geteuid()
	if owner == 0 {
		owner = 12345
		for _, path := range []string{apple, intel, target} {
			if err := os.Chown(path, owner, -1); err != nil {
				t.Fatal(err)
			}
		}
	}
	caller := owner + 1
	t.Setenv("PATH", pathDir)
	if got, err := runnerAge("darwin", []string{apple, intel}, caller); got != "" ||
		err == nil || !strings.Contains(err.Error(), target) ||
		!strings.Contains(err.Error(), fmt.Sprintf("user ID %d", owner)) {
		t.Fatalf("age owned by a different login on PATH was not refused by name: %q, %v", got, err)
	}
	// The package owner rule is pinned with a protected home chain in
	// internal/execpath. Here any writable or foreign ancestor must refuse.
	if err := os.Chmod(root, 0o775); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", "")
	for _, dir := range []string{apple, intel} {
		got, err := runnerAge("darwin", []string{dir}, caller)
		if got != "" || err == nil || !strings.Contains(err.Error(), target) ||
			!(strings.Contains(err.Error(), "is writable by group or others") || strings.Contains(err.Error(), "is owned by uid")) {
			t.Fatalf("unsafe package-owned age in %s not refused: %q, %v", dir, got, err)
		}
	}
}

func canonicalTestPath(t *testing.T, path string) string {
	t.Helper()
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		t.Fatal(err)
	}
	return resolved
}

// A link under runner/ stops the backup by name: a quiet skip would restore a
// host that is not the one backed up.
func TestBackupRefusesALinkUnderRunner(t *testing.T) {
	r, _, _ := backupFixture(t)
	if err := os.Symlink("/etc/hostname", filepath.Join(r.host, "mail", "linked.json")); err != nil {
		t.Fatal(err)
	}
	if _, err := r.backup(context.Background()); err == nil || !strings.Contains(err.Error(), "runner/mail/linked.json is a symbolic link") {
		t.Fatalf("backup through a link: %v", err)
	}
	if len(newBackups(t, r)) != 0 {
		t.Fatal("a refused backup wrote an archive")
	}
}

// backup reaches every secret under runner/: only its Owner and Maintainers call it.
func TestBackupIsForTheOwnerAndMaintainers(t *testing.T) {
	r, d, _ := backupFixture(t)
	r.handle(protocol.Envelope{ID: "1", From: "#other@h", Body: "backup"})
	if len(d.sent) != 1 || !strings.Contains(d.sent[0].Body, "backup is for the runner's Owner and Maintainers") || len(d.bodies) != 0 {
		t.Fatalf("a caller with no role: %+v, keys asked %d times", d.sent, len(d.bodies))
	}
}
