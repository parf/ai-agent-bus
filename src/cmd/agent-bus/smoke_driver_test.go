package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// A shard that starts late is a loaded host, not a failure: the wait is on the
// shard's own start signal, bounded generously, and ends at once if the driver
// itself exits (J69).
const (
	smokeStartWithin = 30 * time.Second
	smokeExitWithin  = 15 * time.Second
)

// Exercise the real driver's traps with one harmless shard and no build.
func TestSmokeInterruptStopsItsTimeoutShard(t *testing.T) { smokeInterrupt(t, 0) }

// The same, with the shard starting later than the old fixed three-second wait.
func TestSmokeInterruptWaitsForALateShard(t *testing.T) { smokeInterrupt(t, 3500*time.Millisecond) }

// The real go_unit shard exports slow mode but consumes its child stamps.
// A fixture driver must be isolated from both that mode and any future stamp.
func TestSmokeInterruptUnderInheritedSlowEnvironment(t *testing.T) {
	t.Setenv("MODE", "slow")
	t.Setenv("TARGETS", "A,C,E,H")
	t.Setenv("SMOKE_PLAN", "/nonexistent/j73-parent-plan")
	t.Setenv("SMOKE_CHILD_SHARD", "j73-must-not-survive")
	t.Setenv("SMOKE_CHILD_PLAN", "/nonexistent/j73-parent-plan")
	t.Setenv("SMOKE_DRIVER_CHILD", "1")
	smokeInterrupt(t, 0)
}

func smokeInterrupt(t *testing.T, startDelay time.Duration) {
	source, err := os.ReadFile("../../smoke.sh")
	if err != nil {
		t.Fatal(err)
	}
	driver := strings.Split(string(source), "\n# A shard:")[0]
	driver = regexp.MustCompile(`(?ms)^SHARDS=\(.*?\)`).ReplaceAllString(driver, "SHARDS=(fixture)")
	driver = strings.Replace(driver, `python3 ./smoke-select.py --mode "$MODE" --targets "$TARGETS" --out "$SMOKE_PLAN" || exit 2`, `printf "fixture\tnormal\n" >"$SMOKE_PLAN"`, 1)
	driver = strings.Replace(driver, `nice -n 19 bash ./build.sh "$B/bin" || exit 1`, `mkdir -p "$B/bin"`, 1)
	// The shard publishes its pid with a rename: the poll below must never read
	// the file between the shell's truncate and its write.
	driver = strings.Replace(driver, `if [ -z "$SHARD" ]; then`, `if [ -n "$SHARD" ]; then sleep `+strconv.FormatFloat(startDelay.Seconds(), 'f', 3, 64)+`; echo "$$" >"$SMOKE_PROBE_PID.new"; mv "$SMOKE_PROBE_PID.new" "$SMOKE_PROBE_PID"; exec sleep 30; fi`+"\n"+`if [ -z "$SHARD" ]; then`, 1)
	dir := t.TempDir()
	script, pidfile := filepath.Join(dir, "driver.sh"), filepath.Join(dir, "child.pid")
	// The driver sources these beside itself.
	for _, name := range []string{"smoke-options.sh", "smoke-port.sh", "smoke-gofail.sh", "smoke-bun.sh", "clients/cargo-target.sh", "agents/smoke.sh"} {
		body, err := os.ReadFile("../../" + name)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), body, 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "smoke-first.sh"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(script, []byte(driver), 0700); err != nil {
		t.Fatal(err)
	}
	out, err := os.Create(filepath.Join(dir, "output"))
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close()
	// This stub belongs only to this fixture's PATH. A mode leak cannot reach
	// the real bus, and its calls are counted even if its fake lock would allow it.
	stubDir := filepath.Join(dir, "stub-bin")
	if err := os.Mkdir(stubDir, 0700); err != nil {
		t.Fatal(err)
	}
	lockCalls := filepath.Join(dir, "lock.calls")
	stub := `#!/bin/bash
printf '%s\n' "$1" >>"$SMOKE_PROBE_LOCK_CALLS"
case "$1" in
 status) printf '%s\n' '{"you":"fixture@j73"}' ;;
 holders) printf '%s\n' 'smoke-gate slow fixture@j73' ;;
 *) exit 91 ;;
esac
`
	if err := os.WriteFile(filepath.Join(stubDir, "agent-bus"), []byte(stub), 0700); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("bash", script)
	// Its port claim locks in the test's own directory, never the host's.
	for _, entry := range os.Environ() {
		name, _, _ := strings.Cut(entry, "=")
		if name == "MODE" || name == "TARGETS" || name == "PORT" || name == "PATH" || strings.HasPrefix(name, "SMOKE_") || strings.HasPrefix(name, "AGENT_BUS_") {
			continue
		}
		cmd.Env = append(cmd.Env, entry)
	}
	cmd.Env = append(cmd.Env, "PATH="+stubDir+string(os.PathListSeparator)+os.Getenv("PATH"), "SMOKE_PROBE_LOCK_CALLS="+lockCalls, "SMOKE_PROBE_PID="+pidfile, "SMOKE_CPU_PERCENT=0", "TMPDIR="+dir, "SMOKE_PORT_LOCKS="+filepath.Join(dir, "ports"))
	cmd.Stdout, cmd.Stderr = out, out
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	child, group := 0, 0
	defer func() {
		if group > 0 {
			_ = syscall.Kill(-group, syscall.SIGKILL)
		}
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}()
	until := time.Now().Add(smokeStartWithin)
	for time.Now().Before(until) {
		select {
		case err := <-exited:
			text, _ := os.ReadFile(filepath.Join(dir, "output"))
			t.Fatalf("the driver exited (%v) before its fixture shard started: %s", err, text)
		default:
		}
		if b, err := os.ReadFile(pidfile); err == nil {
			child, err = strconv.Atoi(strings.TrimSpace(string(b)))
			if err != nil {
				t.Fatal(err)
			}
			if child > 0 {
				break
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	if child == 0 {
		t.Fatal("the fixture shard did not start")
	}
	group, err = syscall.Getpgid(child)
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	select {
	case <-exited:
	case <-time.After(smokeExitWithin):
		t.Fatal("interrupted smoke driver did not exit")
	}
	if calls, err := os.ReadFile(lockCalls); err == nil && len(calls) > 0 {
		t.Fatalf("nested driver inherited gate state and consulted the lock: %s", calls)
	} else if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	text, err := os.ReadFile(filepath.Join(dir, "output"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(text), "No such file or directory") {
		t.Fatalf("fixture driver omitted a sourced helper: %s", text)
	}
	if err := syscall.Kill(child, 0); err == nil {
		t.Fatal("interrupted smoke left its timeout shard running")
	}
}

// The real scheduler and result reader, with a private git history, fake lock,
// build, smoke and shards. No daemon or release checks run here.
func TestSmokeCircle(t *testing.T) {
	root := t.TempDir()
	src := filepath.Join(root, "src")
	write := func(name, body string) {
		t.Helper()
		path := filepath.Join(src, name)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0700); err != nil {
			t.Fatal(err)
		}
	}
	for _, file := range []string{"smoke.sh", "smoke-options.sh"} {
		b, err := os.ReadFile("../../" + file)
		if err != nil {
			t.Fatal(err)
		}
		body := regexp.MustCompile(`(?ms)^SHARDS=\(.*?\)`).ReplaceAllString(string(b), "SHARDS=(a b c d e f g h i j k l)")
		// Fault in the fixture's traversal only, after the driver has saved
		// the required names. The last slot repeats c instead of running b.
		body = strings.Replace(body, `  echo "Selected `, `  if [[ $SMOKE_PROBE = duplicate ]]; then SHARDS[11]=c; fi
  echo "Selected `, 1)
		write(file, body)
	}
	for _, file := range []string{"clients/cargo-target.sh", "smoke-gofail.sh", "smoke-bun.sh", "agents/smoke.sh", "build.sh"} {
		write(file, "")
	}
	write(".gitignore", "/logs/\n")
	write("agent-bus", `#!/bin/bash
case "$1" in
status) echo '{"you":"fixture"}' ;;
holders) echo 'smoke-gate slow fixture' ;;
esac
`)
	write("smoke-select.py", `import sys
open(sys.argv[-1],"w").write("".join(x+"\tslow\n" for x in "abcdefghijkl")+"@alone\tcpu\n")
`)
	write("smoke-first.sh", `echo "$PPID" >logs/driver; echo smoke >>logs/steps; [[ $SMOKE_PROBE != smoke ]]`)
	write("smoke-port.sh", `smoke_port() {
  PORT=12345
  [[ -n "$SHARD" ]] || return 0
  echo "$SHARD" >>logs/steps
  # The earlier failure in the wrapped order finishes last. Keep other
  # slots occupied until the driver sees red, independent of machine speed.
  wait_for_red() {
    for i in {1..500}; do [ ! -e "$SMOKE_OUT/../red" ] || return 0; sleep .01; done
    exit 1
  }
  case "$SMOKE_PROBE:$SHARD" in
    wrap:l) wait_for_red; echo '0 1 0' >"$SMOKE_OUT/$SHARD.result"; exit 1 ;;
    interrupt:b) wait_for_red; echo '1 0 0' >"$SMOKE_OUT/$SHARD.result"; kill -TERM "$(cat logs/driver)"; exit 0 ;;
    interrupt:c|first:g|wrap:a|timing:cpu) echo '0 1 0' >"$SMOKE_OUT/$SHARD.result"; exit 1 ;;
    missing:d) exit 0 ;;
    dirty:e) touch changed; echo '1 0 0' >"$SMOKE_OUT/$SHARD.result" ;;
    skip:f) echo '1 0 1' >"$SMOKE_OUT/$SHARD.result" ;;
    first:*) wait_for_red; echo '1 0 0' >"$SMOKE_OUT/$SHARD.result" ;;
    *) echo '1 0 0' >"$SMOKE_OUT/$SHARD.result" ;;
  esac
  exit 0
}`)
	for _, d := range []string{"logs", "../tmp"} {
		if err := os.Mkdir(filepath.Join(src, d), 0700); err != nil {
			t.Fatal(err)
		}
	}
	write("../.gitignore", "/tmp/\n")
	run := func(probe string, args ...string) string {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), smokeStartWithin)
		defer cancel()
		cmd := exec.CommandContext(ctx, args[0], args[1:]...)
		cmd.Dir = src
		cmd.Env = []string{"PATH=" + src + ":" + os.Getenv("PATH"), "HOME=" + root, "AB_RELEASE=1", "SMOKE_PROBE=" + probe}
		out, err := cmd.CombinedOutput()
		if ctx.Err() != nil || (err != nil) != (probe != "" && probe != "pass") || (err != nil && strings.Contains(string(out), "release passed")) {
			t.Fatalf("%s %v: %v\n%s", probe, args, err, out)
		}
		if probe == "duplicate" {
			if cmd.ProcessState.ExitCode() != 1 || strings.Contains(string(out), "circle complete") ||
				strings.Count(string(out), "\noutstanding (1): b\n") != 1 {
				t.Fatalf("wrong incomplete circle report: %s", out)
			}
		}
		if probe == "duplicate" || probe == "again" || probe == "pass" {
			t.Logf("%s exit %d\n%s", probe, cmd.ProcessState.ExitCode(), out)
		}
		return string(out)
	}
	commit := func() {
		run("", "git", "-c", "user.name=fixture", "-c", "user.email=fixture@example.org", "commit", "--allow-empty", "-qm", "fix")
	}
	run("", "git", "init", "-q", "..")
	run("", "git", "add", "..")
	commit()
	check := func(probe string, want ...string) string {
		t.Helper()
		write("logs/steps", "")
		out := run(probe, "bash", "smoke.sh", "--slow", "all")
		for _, s := range want {
			if !strings.Contains(out, s) {
				t.Fatalf("%s missing %q:\n%s", probe, s, out)
			}
		}
		steps, _ := os.ReadFile(filepath.Join(src, "logs/steps"))
		if probe != "again" && !strings.HasPrefix(string(steps), "smoke\n") {
			t.Fatalf("smoke must run first: %s", steps)
		}
		return string(steps)
	}
	if got := check("smoke"); got != "smoke\n" {
		t.Fatalf("work after smoke failure: %s", got)
	}
	commit()
	check("first", "resume g", "i j k l cpu")
	if got := check("again", "already failed"); got != "" {
		t.Fatalf("retried a failed revision: %s", got)
	}
	commit()
	check("wrap", "shards: g h i j k l a b", "resume l")
	commit()
	got := check("pass", "shards: l a b c d e f g h i j k", "release passed")
	checkSteps := func(got, want string) {
		t.Helper()
		steps := strings.Fields(got)
		slices.Sort(steps)
		if strings.Join(steps, " ") != want || !strings.HasSuffix(got, "cpu\n") {
			t.Fatalf("want %s with timing last, got %s", want, got)
		}
	}
	const complete = "a b c cpu d e f g h i j k l smoke"
	checkSteps(got, complete)
	commit()
	if got := check("skip", "skipped (1): f"); strings.Contains(got, "cpu") {
		t.Fatal("timing ran after a required skip")
	}
	commit()
	check("timing", "circle complete", "failed (1): cpu")
	commit()
	check("interrupt")
	check("again", "c failed")
	// An operator cleared an external failure. Keep the name and grant no passes.
	state := filepath.Join(root, "tmp", "circle")
	saved, err := os.ReadFile(state)
	if err != nil {
		t.Fatal(err)
	}
	write("../tmp/circle", "reset "+strings.SplitN(string(saved), " ", 2)[1])
	duplicate := check("duplicate", "passed (13): c d e f g h i j k l a c cpu", "failed (0)", "resume b")
	checkSteps(duplicate, "a c c cpu d e f g h i j k l smoke")
	check("again", "already failed", "outstanding (1): b")
	commit()
	checkSteps(check("pass", "passed (13): b c d e f g h i j k l a cpu", "outstanding (0)", "circle complete", "release passed"), complete)
	commit()
	check("missing", "failed (1): d")
	commit()
	check("dirty", "worktree changed during release")
	run("dirty", "bash", "smoke.sh", "--slow", "all")
}
