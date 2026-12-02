package main

import (
	"fmt"
	"os"
	"os/exec"
	"syscall"
	"testing"
	"time"

	"github.com/parf/ai-agent-bus/internal/cgroup"
)

// A process past its deadline is killed with what it started, and the pool's
// other processes, in the same cgroup, keep what they hold. The cgroup needs a
// delegated subtree, so the check re-runs itself in a transient user unit that
// has one (the helper process below), and skips where there is no such unit.
func TestJsonlDeadlineKillSparesOtherProcessesInThePool(t *testing.T) {
	if os.Getenv("AB_STREAM_KILL_HELPER") != "1" {
		if _, err := exec.LookPath("systemd-run"); err != nil {
			t.Skip("needs systemd-run for a delegated cgroup")
		}
		c := exec.Command("systemd-run", "--user", "--quiet", "--wait", "--pipe", "--collect", "--unit=ab-stream-kill-"+fmt.Sprint(os.Getpid()),
			"--property=Delegate=yes", "--setenv=AB_STREAM_KILL_HELPER=1", os.Args[0], "-test.run=^TestJsonlDeadlineKillSparesOtherProcessesInThePool$", "-test.v")
		out, err := c.CombinedOutput()
		switch verdict := delegatedVerdict(out, err); verdict {
		case "skip":
			t.Skipf("no delegated user unit here: %v\n%s", err, out)
		case "pass":
		default:
			t.Fatalf("the check failed in its delegated unit (%s):\n%s", verdict, out)
		}
		return
	}
	tree, err := cgroup.Delegated()
	if err != nil {
		t.Fatal(err)
	}
	group, err := tree.Agent("stream-kill", cgroup.Limits{})
	if err != nil {
		t.Fatal(err)
	}
	defer group.Remove()
	defer group.Kill()
	start := func() (*exec.Cmd, chan error) {
		c := exec.Command("/bin/sh", "-c", "sleep 30 & wait")
		c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, UseCgroupFD: true, CgroupFD: group.FD()}
		if err := c.Start(); err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() { done <- c.Wait() }()
		return c, done
	}
	expired, done := start()
	_, sibling := start()
	s := &served{jail: &jail{group: group}}
	st := &stream{r: &runner{}, s: s}
	st.kill(&streamChild{cmd: expired})
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("the expired process did not exit")
	}
	select {
	case err := <-sibling:
		t.Fatalf("the deadline kill also killed a different pool process: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
}
