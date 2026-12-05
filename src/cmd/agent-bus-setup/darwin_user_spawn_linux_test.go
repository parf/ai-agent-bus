package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"golang.org/x/sys/unix"
)

const darwinSpawnFixtureArg = "test-only-darwin-detached-daemon"

func init() {
	if len(os.Args) != 2 || os.Args[1] != darwinSpawnFixtureArg {
		return
	}
	// The fixture is our own test binary. Exit here before TestMain opens
	// its temp directory so the child only uses the inherited descriptors.
	if err := checkDarwinSpawnFixture(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Fprintln(os.Stderr, "detached fixture passed")
	os.Exit(0)
}

func checkDarwinSpawnFixture() error {
	home := os.Getenv("HOME")
	wantEnv := []string{"HOME=" + home, "LC_ALL=C", systemPath}
	env := os.Environ()
	slices.Sort(env)
	if !slices.Equal(env, wantEnv) {
		return fmt.Errorf("unexpected child environment names or values")
	}
	dir, err := os.Getwd()
	if err != nil || dir != home {
		return fmt.Errorf("the child did not start in its data home: %v", err)
	}
	if sid, err := unix.Getsid(0); err != nil || sid != os.Getpid() {
		return fmt.Errorf("child SID = %d, %v; want its own PID", sid, err)
	}
	null, err := os.Stat(os.DevNull)
	if err != nil {
		return err
	}
	for _, file := range []*os.File{os.Stdin, os.Stdout} {
		if info, err := file.Stat(); err != nil || !os.SameFile(info, null) {
			return fmt.Errorf("child fd %d is not /dev/null: %v", file.Fd(), err)
		}
	}
	log, err := os.Stat(filepath.Join(home, "logs", "stderr.log"))
	if err != nil {
		return err
	}
	if info, err := os.Stderr.Stat(); err != nil || !os.SameFile(info, log) {
		return fmt.Errorf("child stderr is not its log: %v", err)
	}
	if got := unix.Umask(0o077); got != 0o077 {
		return fmt.Errorf("child umask = %04o, want 0077", got)
	}
	return nil
}

func TestDarwinUserSpawnUsesCleanEnvironmentAndDetaches(t *testing.T) {
	_, home := userInstallFixture(t)
	l, err := darwinUserLayout(home, os.Geteuid(), "alice")
	if err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{l.home, filepath.Join(l.home, "logs"), l.run} {
		if err := l.privateDir(dir); err != nil {
			t.Fatal(err)
		}
	}
	fixture, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("AGENT_BUS_TOKEN", "fixture-only")
	t.Setenv("SSH_AUTH_SOCK", "/fixture/agent.sock")
	saved := inspectDarwinDetachedProcess
	t.Cleanup(func() { inspectDarwinDetachedProcess = saved })
	child := 0
	inspectDarwinDetachedProcess = func(pid int) (darwinDetachedProcess, error) {
		child = pid
		return darwinDetachedProcess{PID: pid, Seconds: 42}, nil
	}
	oldMask := unix.Umask(0o002)
	t.Cleanup(func() { unix.Umask(oldMask) })
	if err := spawnDarwinUserDaemon(l, []string{fixture, darwinSpawnFixtureArg}); err != nil {
		t.Fatal(err)
	}
	if child <= 1 {
		t.Fatalf("spawn did not record its child PID: %d", child)
	}
	var status unix.WaitStatus
	for {
		_, err = unix.Wait4(child, &status, 0, nil)
		if !errors.Is(err, unix.EINTR) {
			break
		}
	}
	if err != nil || !status.Exited() || status.ExitStatus() != 0 {
		log, _ := os.ReadFile(filepath.Join(l.home, "logs", "stderr.log"))
		t.Fatalf("fixture exited with status %v, %v: %s", status, err, log)
	}
	if got := unix.Umask(0o002); got != 0o002 {
		t.Fatalf("spawn changed the parent's umask to %04o", got)
	}
	if record, err := l.readDetachedUserDaemon(); err != nil || record.PID != child {
		t.Fatalf("detached record = %+v, %v, want PID %d", record, err, child)
	}
}
