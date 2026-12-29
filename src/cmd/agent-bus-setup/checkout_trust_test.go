package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestDevelopmentCheckoutHooksKeepAskAITrustAcrossGitWrites(t *testing.T) {
	repo, git := checkoutTrustFixture(t)
	const launcher = "src/launchers/launcher.ts"
	mode := func(root, name string) os.FileMode {
		t.Helper()
		info, err := os.Lstat(filepath.Join(root, name))
		if err != nil {
			t.Fatal(err)
		}
		return info.Mode().Perm()
	}
	rewrite := func(content string) {
		t.Helper()
		writeBuildFixture(t, filepath.Join(repo, launcher), []byte(content), 0o644)
		git("add", launcher)
		git("commit", "-qm", content)
	}
	// Prove the fixture's real merge reproduces the problem before installing hooks.
	git("checkout", "-qb", "unprotected")
	rewrite("unprotected change")
	git("checkout", "-q", "main")
	git("merge", "--ff-only", "-q", "unprotected")
	if got := mode(repo, launcher); got != 0o664 {
		t.Fatalf("unprotected umask-002 merge mode = %#o, want 0664", got)
	}

	installTrustHooks(t, repo)
	installTrustHooks(t, repo)
	for _, name := range []string{".git", ".git/hooks", ".git/config"} {
		if got := mode(repo, name); got&0o022 != 0 {
			t.Errorf("Git hook trust path remains writable by group or others: %s mode %#o", name, got)
		}
	}
	for _, hook := range []string{"post-merge", "post-checkout", "post-rewrite", "post-index-change", "post-commit", "agent-bus-checkout-trust"} {
		checkBuildMode(t, repo, ".git/hooks/"+hook, 0o755)
	}
	for _, name := range []string{".", "src", "src/launchers", "src/agent-bus", "src/agent-bus-runner", launcher} {
		if got := mode(repo, name); got&0o022 != 0 {
			t.Errorf("Ask AI trust check FAIL on %s after hook install: %#o", name, got)
		}
	}

	git("checkout", "-qb", "protected")
	rewrite("protected change")
	git("checkout", "-q", "main")
	if got := mode(repo, launcher); got != 0o644 {
		t.Errorf("Ask AI trust check FAIL after checkout: launcher mode %#o", got)
	}
	// A merge need not rewrite an already group-writable MCP directory.
	for path, perm := range map[string]os.FileMode{"src/mcp": 0o775, "src/mcp/server.ts": 0o664} {
		if err := os.Chmod(filepath.Join(repo, path), perm); err != nil {
			t.Fatal(err)
		}
	}
	git("merge", "--ff-only", "-q", "protected")
	checkBuildMode(t, repo, "src/mcp", 0o755)
	checkBuildMode(t, repo, "src/mcp/server.ts", 0o644)
	if got := mode(repo, launcher); got != 0o644 {
		t.Errorf("Ask AI trust check FAIL after merge: launcher mode %#o", got)
	}
	if err := os.Chmod(filepath.Join(repo, launcher), 0o664); err != nil {
		t.Fatal(err)
	}
	git("commit", "--amend", "-qm", "rewritten")
	if got := mode(repo, launcher); got != 0o644 {
		t.Errorf("Ask AI trust check FAIL after rewrite: launcher mode %#o", got)
	}
	git("reset", "--hard", "unprotected")
	if got := mode(repo, launcher); got != 0o644 {
		t.Errorf("Ask AI trust check FAIL after reset --hard: launcher mode %#o", got)
	}
	git("cherry-pick", "protected")
	if got := mode(repo, launcher); got != 0o644 {
		t.Errorf("Ask AI trust check FAIL after cherry-pick: launcher mode %#o", got)
	}
	writeBuildFixture(t, filepath.Join(repo, launcher), []byte("pending edit"), 0o644)
	git("stash", "push", "-q")
	if got := mode(repo, launcher); got != 0o644 {
		t.Errorf("Ask AI trust check FAIL after stash: launcher mode %#o", got)
	}
	git("stash", "pop", "-q")
	if got := mode(repo, launcher); got != 0o644 {
		t.Errorf("Ask AI trust check FAIL after stash pop: launcher mode %#o", got)
	}
	git("checkout", "-q", "--", launcher)

	worktree := filepath.Join(filepath.Dir(repo), "linked")
	git("worktree", "add", "-q", "--detach", worktree)
	if got := mode(worktree, launcher); got != 0o664 {
		t.Errorf("a shared hook changed the linked worktree: launcher mode %#o", got)
	}
	// A merge may just have replaced the tracked normalizer. Hooks must
	// still use the copy installed under the protected Git metadata.
	writeBuildFixture(t, filepath.Join(repo, "src", "checkout-trust.sh"), []byte("#!/bin/sh\necho wrong-helper\nexit 1\n"), 0o664)
	if err := os.Chmod(filepath.Join(repo, launcher), 0o664); err != nil {
		t.Fatal(err)
	}
	if out := git("checkout", "-q", "main"); out != "" || mode(repo, launcher) != 0o644 {
		t.Errorf("Git ran the tracked helper or surfaced hook output: %q, launcher mode %#o", out, mode(repo, launcher))
	}
	// Even when the protected helper refuses to chmod a link, Git succeeds
	// and reports nothing about the refusal.
	binary := filepath.Join(repo, "src", "agent-bus")
	if err := os.Remove(binary); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(repo, launcher), binary); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(filepath.Join(repo, ".git", "hooks", "post-checkout"))
	cmd.Dir = repo
	out, err := cmd.CombinedOutput()
	const diagnostic = "checkout trust: refusing a symbolic link at src/agent-bus\n"
	if err != nil || string(out) != diagnostic {
		t.Errorf("want a successful hook with one line naming the link, got %v, %q", err, out)
	}
	git("checkout", "-q", "main") // Git can invoke both post-checkout and post-index-change.'
}

func TestDevelopmentHookReinstallReplacesWritableManagedHooks(t *testing.T) {
	repo, _ := checkoutTrustFixture(t)
	installTrustHooks(t, repo)
	names := []string{"post-merge", "post-checkout", "post-rewrite", "post-index-change", "post-commit", "agent-bus-checkout-trust"}
	stale := make(map[string]os.FileInfo)
	for _, name := range names {
		path := filepath.Join(repo, ".git", "hooks", name)
		if err := os.Chmod(path, 0o775); err != nil {
			t.Fatal(err)
		}
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		stale[name] = info
	}
	installTrustHooks(t, repo)
	for _, name := range names {
		path := filepath.Join(repo, ".git", "hooks", name)
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		uid := int(info.Sys().(*syscall.Stat_t).Uid)
		if info.Mode().Perm() != 0o755 || uid != os.Geteuid() || os.SameFile(info, stale[name]) {
			t.Errorf("managed hook %s mode = %#o, uid = %d, old inode reused = %t; want a new 0755 file owned by the checkout login",
				name, info.Mode().Perm(), uid, os.SameFile(info, stale[name]))
		}
	}
}

func TestDevelopmentHookInstallerKeepsAnExistingHook(t *testing.T) {
	repo, _ := checkoutTrustFixture(t)
	custom := filepath.Join(repo, ".git", "hooks", "post-checkout")
	const original = "#!/bin/sh\nexit 0\n"
	writeBuildFixture(t, custom, []byte(original), 0o755)
	cmd := exec.Command("/bin/sh", filepath.Join(repo, "src", "checkout-trust.sh"), "--install", repo)
	out, err := cmd.CombinedOutput()
	body, readErr := os.ReadFile(custom)
	if err == nil || !strings.Contains(string(out), "keeping existing .git/hooks/post-checkout") || readErr != nil || string(body) != original {
		t.Fatalf("existing hook was not preserved and named: %v, %s, read %v, body %q", err, out, readErr, body)
	}
}

func TestDevelopmentHookInstallerReplacesOlderManagedVersion(t *testing.T) {
	repo, _ := checkoutTrustFixture(t)
	installTrustHooks(t, repo)
	hook := filepath.Join(repo, ".git", "hooks", "post-checkout")
	helper := filepath.Join(repo, ".git", "hooks", "agent-bus-checkout-trust")
	for _, path := range []string{hook, helper} {
		file, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := file.WriteString("\n# older managed release\n"); err != nil {
			t.Fatal(err)
		}
		if err := file.Close(); err != nil {
			t.Fatal(err)
		}
	}
	installTrustHooks(t, repo)
	for path, source := range map[string]string{hook: "checkout-trust-hook.sh", helper: "checkout-trust.sh"} {
		got, err := os.ReadFile(path)
		want, sourceErr := os.ReadFile(filepath.Join(repo, "src", source))
		if err != nil || sourceErr != nil || string(got) != string(want) {
			t.Errorf("%s did not refresh from the current tracked source: %v, %v", path, err, sourceErr)
		}
	}
}

func TestDevelopmentCheckoutTrustRejectsHardLinks(t *testing.T) {
	repo, _ := checkoutTrustFixture(t)
	launcher := filepath.Join(repo, "src", "launchers", "launcher.ts")
	outside := filepath.Join(filepath.Dir(repo), "outside")
	writeBuildFixture(t, outside, []byte("outside"), 0o644)
	if err := os.Chmod(outside, 0o664); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(launcher); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(outside, launcher); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("/bin/sh", filepath.Join(repo, "src", "checkout-trust.sh"), repo)
	out, err := cmd.CombinedOutput()
	if err == nil || !strings.Contains(string(out), "src/launchers/launcher.ts must be a regular file") ||
		!strings.Contains(string(out), "only one hard link") {
		t.Errorf("normalizer did not refuse the hard link: %v, %s", err, out)
	}
	checkBuildMode(t, filepath.Dir(outside), filepath.Base(outside), 0o664)
}

func TestDevelopmentCheckoutTrustRefusesRoot(t *testing.T) {
	repo, _ := checkoutTrustFixture(t)
	tools := t.TempDir()
	writeBuildFixture(t, filepath.Join(tools, "id"), []byte("#!/bin/sh\necho 0\n"), 0o755)
	cmd := exec.Command("/bin/sh", filepath.Join(repo, "src", "checkout-trust.sh"), repo)
	cmd.Env = append(os.Environ(), "PATH="+tools+":"+os.Getenv("PATH"))
	out, err := cmd.CombinedOutput()
	if err == nil || !strings.Contains(string(out), "refusing to run as root") {
		t.Fatalf("normalizer did not refuse uid 0: %v, %s", err, out)
	}
}

func TestDevelopmentCheckoutTrustSecuresParentsBeforeLookingAtChildren(t *testing.T) {
	repo, _ := checkoutTrustFixture(t)
	tools := t.TempDir()
	realFind, err := exec.LookPath("find")
	if err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{repo, filepath.Join(repo, "src"), filepath.Join(repo, "src", "launchers")} {
		if err := os.Chmod(dir, 0o775); err != nil {
			t.Fatal(err)
		}
	}
	// Check the invariant at the actual child lookup, not just at script exit.
	spy := `#!/bin/sh
case "$2" in
    src) parent=. ;;
    src/*) parent=${2%/*} ;;
    *) exec "$REAL_FIND" "$@" ;;
esac
if "$REAL_FIND" -P "$parent" -prune -perm -020 -print | grep -q .; then
    printf '%s\n' "$2 inspected before $parent was protected" >> "$ORDER_LOG"
fi
exec "$REAL_FIND" "$@"
`
	writeBuildFixture(t, filepath.Join(tools, "find"), []byte(spy), 0o755)
	log := filepath.Join(tools, "order")
	cmd := exec.Command("/bin/sh", filepath.Join(repo, "src", "checkout-trust.sh"), repo)
	cmd.Env = append(os.Environ(), "PATH="+tools+":"+os.Getenv("PATH"), "REAL_FIND="+realFind, "ORDER_LOG="+log)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("normalizer: %v, %s", err, out)
	}
	if checked, err := os.ReadFile(log); err == nil {
		t.Errorf("unsafe order:\n%s", checked)
	} else if !os.IsNotExist(err) {
		t.Fatal(err)
	}
}

func TestDevelopmentHookInstallerRefusesIndirectRepositoryConfig(t *testing.T) {
	for _, tc := range []struct {
		name, key, value, file, reason string
	}{
		{"worktree", "extensions.worktreeConfig", "true", ".git/config.worktree", "extensions.worktreeConfig is set"},
		{"include", "include.path", "hooks-include", ".git/hooks-include", "include.path or includeIf"},
		{"conditional include", "includeIf.gitdir:/unused/.path", "hooks-include", ".git/hooks-include", "include.path or includeIf"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo, git := checkoutTrustFixture(t)
			writeBuildFixture(t, filepath.Join(repo, tc.file), []byte("[core]\n"), 0o600)
			if err := os.Chmod(filepath.Join(repo, tc.file), 0o664); err != nil {
				t.Fatal(err)
			}
			git("config", "--local", tc.key, tc.value)
			cmd := exec.Command("/bin/sh", filepath.Join(repo, "src", "checkout-trust.sh"), "--install", repo)
			cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null"}
			out, err := cmd.CombinedOutput()
			if err == nil || !strings.Contains(string(out), tc.reason) {
				t.Fatalf("unprotected Git config %s was not refused: %v, %s", tc.file, err, out)
			}
			if _, err := os.Lstat(filepath.Join(repo, ".git", "hooks", "post-checkout")); !os.IsNotExist(err) {
				t.Fatalf("a managed hook was installed despite the indirect config: %v", err)
			}
		})
	}
}

func TestDevelopmentHookInstallerReportsConfiguredHookOrigin(t *testing.T) {
	repo, git := checkoutTrustFixture(t)
	git("config", "--local", "core.hooksPath", "./existing-hooks")
	cmd := exec.Command("/bin/sh", filepath.Join(repo, "src", "checkout-trust.sh"), "--install", repo)
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null"}
	out, err := cmd.CombinedOutput()
	if err == nil || !strings.Contains(string(out), "core.hooksPath is set in file:.git/config") {
		t.Fatalf("configured hooks were not preserved and their origin named: %v, %s", err, out)
	}
}

func installTrustHooks(t *testing.T, repo string) {
	t.Helper()
	cmd := exec.Command("/bin/sh", filepath.Join(repo, "src", "checkout-trust.sh"), "--install", repo)
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null"}
	want := "checkout trust: protected .git, .git/hooks and .git/config from group and other writes\n"
	if out, err := cmd.CombinedOutput(); err != nil || string(out) != want {
		t.Fatalf("install development hooks: %v, %s", err, out)
	}
}

func checkoutTrustFixture(t *testing.T) (string, func(...string) string) {
	t.Helper()
	repo := filepath.Join(t.TempDir(), "checkout")
	if err := os.Mkdir(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("/bin/sh", "-c", `umask 002; exec git "$@"`, "git")
		cmd.Args = append(cmd.Args, args...)
		cmd.Dir = repo
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null"}
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %q: %v, %s", args, err, out)
		}
		return string(out)
	}
	git("init", "-q", "--template=", "-b", "main")
	git("config", "user.email", "fixture@example.invalid")
	git("config", "user.name", "Hook Fixture")
	if err := os.MkdirAll(filepath.Join(repo, ".git", "hooks"), 0o755); err != nil {
		t.Fatal(err)
	}
	for path, mode := range map[string]os.FileMode{".git": 0o775, ".git/hooks": 0o775, ".git/config": 0o664} {
		if err := os.Chmod(filepath.Join(repo, path), mode); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"checkout-trust.sh", "checkout-trust-hook.sh"} {
		body, err := os.ReadFile(filepath.Join("../..", name))
		if err != nil {
			t.Fatal(err)
		}
		writeBuildFixture(t, filepath.Join(repo, "src", name), body, 0o644)
	}
	writeBuildFixture(t, filepath.Join(repo, "src/launchers/launcher.ts"), []byte("base"), 0o644)
	for _, name := range []string{"agent-bus", "agent-bus-runner"} {
		path := filepath.Join(repo, "src", name)
		writeBuildFixture(t, path, []byte("binary"), 0o755)
		if err := os.Chmod(path, 0o775); err != nil {
			t.Fatal(err)
		}
	}
	writeBuildFixture(t, filepath.Join(repo, "src/mcp/server.ts"), []byte("mcp"), 0o644)
	git("add", "src")
	git("commit", "-qm", "base")
	return repo, git
}
