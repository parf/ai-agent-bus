package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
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
	for _, hook := range []string{"post-merge", "post-checkout", "post-rewrite", "agent-bus-checkout-trust"} {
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
	git("merge", "--ff-only", "-q", "protected")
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
	if out := git("checkout", "-q", "main"); out != "" {
		t.Errorf("hook failure appeared in Git output: %q", out)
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
	git("add", "src")
	git("commit", "-qm", "base")
	return repo, git
}
