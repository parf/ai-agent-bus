package main

import (
	"strings"
	"testing"
)

// The host as an install leaves it: every piece present and right.
func installedState(p systemRunner, unit string) runnerState {
	return runnerState{
		user: true, account: true,
		root:    dirState{true, "root", 0o755},
		agents:  dirState{true, "root", 0o755},
		private: dirState{true, p.account, 0o700},
		unit:    unit, record: true, recordKind: "agent", recordOwner: p.person, envValid: true, enabled: true, active: true,
	}
}

func says(t *testing.T, plan []action) string {
	t.Helper()
	var out []string
	for _, a := range plan {
		out = append(out, a.say)
	}
	return strings.Join(out, "\n")
}

// Each verb leaves the host in its stated state, and a second run changes
// nothing (runner wave M.11). A named runner, here role ops for alice.
func TestEachRunnerVerbPlansOnlyWhatIsMissing(t *testing.T) {
	p, err := runnerFor("ops", "alice", "h")
	if err != nil {
		t.Fatal(err)
	}
	unit := runnerTemplate("/usr/bin/agent-bus-runner")

	// A fresh host: everything is planned, ending in the start.
	fresh, err := runnerPlan("install", p, runnerState{user: true}, unit, false, runnerOps{})
	if err != nil {
		t.Fatal(err)
	}
	got := says(t, fresh)
	for _, want := range []string{
		"create the system account agent-bus-runner-ops",
		"make /var/lib/agent-bus/agent.d root's own, 0755",
		"make /var/lib/agent-bus/runner-ops agent-bus-runner-ops's own, 0700",
		"write " + runnerTemplatePath,
		"create #runner/ops@h, alice's agent, allowing @owner",
		"write /var/lib/agent-bus/runner-ops/runner.env with #runner/ops@h's token, agent-bus-runner-ops's alone",
		"enable and start agent-bus-runner@ops.service",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("a fresh install does not %q:\n%s", want, got)
		}
	}

	// Installed: a second install plans nothing at all.
	done := installedState(p, unit)
	if again, err := runnerPlan("install", p, done, unit, false, runnerOps{}); err != nil || len(again) != 0 {
		t.Fatalf("a second install planned %q, %v", says(t, again), err)
	}
	// A token gone stale is written again and the running runner restarted.
	stale := done
	stale.envValid = false
	if got := says(t, mustPlan(t, "install", p, stale, unit, false)); !strings.Contains(got, "runner.env") || !strings.Contains(got, "restart agent-bus-runner@ops.service") {
		t.Errorf("a stale token planned:\n%s", got)
	}

	// Disable stops and disables, and keeps every file; then plans nothing.
	if got := says(t, mustPlan(t, "disable", p, done, unit, false)); got != "stop and disable agent-bus-runner@ops.service, keeping its files" {
		t.Errorf("disable planned:\n%s", got)
	}
	off := done
	off.enabled, off.active = false, false
	if again := mustPlan(t, "disable", p, off, unit, false); len(again) != 0 {
		t.Errorf("a second disable planned %q", says(t, again))
	}
	// Enable brings it back, and refuses a runner that is not installed.
	if got := says(t, mustPlan(t, "enable", p, off, unit, false)); got != "enable and start agent-bus-runner@ops.service" {
		t.Errorf("enable planned:\n%s", got)
	}
	if _, err := runnerPlan("enable", p, runnerState{user: true}, unit, false, runnerOps{}); err == nil || !strings.Contains(err.Error(), "not installed") {
		t.Errorf("enable on a bare host: %v", err)
	}

	// Uninstall leaves no account, unit or record behind, and keeps agent.d.
	gone := says(t, mustPlan(t, "uninstall", p, done, unit, false))
	for _, want := range []string{
		"stop and disable agent-bus-runner@ops.service",
		"remove #runner/ops@h from the bus",
		"remove /var/lib/agent-bus/runner-ops and keep /var/lib/agent-bus/agent.d",
		"delete the system account agent-bus-runner-ops",
		"remove " + runnerTemplatePath + ", the last named runner's",
	} {
		if !strings.Contains(gone, want) {
			t.Errorf("uninstall does not %q:\n%s", want, gone)
		}
	}
	// With another named runner on the host, the template stays.
	shared := done
	shared.others = 1
	if got := says(t, mustPlan(t, "uninstall", p, shared, unit, false)); strings.Contains(got, runnerTemplatePath) {
		t.Errorf("uninstall beside another runner removes the template:\n%s", got)
	}
	// Even --purge must leave the shared code for other runners.
	if got := says(t, mustPlan(t, "uninstall", p, done, unit, true)); strings.Contains(got, "agent.d included") || !strings.Contains(got, "keep /var/lib/agent-bus/agent.d") {
		t.Errorf("uninstall --purge planned:\n%s", got)
	}
	// Uninstalled: a second uninstall plans nothing.
	if again := mustPlan(t, "uninstall", p, runnerState{user: true, root: done.root, agents: done.agents}, unit, false); len(again) != 0 {
		t.Errorf("a second uninstall planned %q", says(t, again))
	}
}

func mustPlan(t *testing.T, verb string, p systemRunner, st runnerState, unit string, purge bool) []action {
	t.Helper()
	plan, err := runnerPlan(verb, p, st, unit, purge, runnerOps{})
	if err != nil {
		t.Fatal(err)
	}
	return plan
}

// A runner belongs to a bus User: one that is not an active User is refused.
// A role that cannot be part of an account's name, or is reserved, is refused.
func TestARunnerIsOnlyForABusUser(t *testing.T) {
	p, _ := runnerFor("ops", "ghost", "h")
	if _, err := runnerPlan("install", p, runnerState{}, "", false, runnerOps{}); err == nil || !strings.Contains(err.Error(), "ghost is not an active bus User") {
		t.Fatalf("installing for a non-User: %v", err)
	}
	// 15 characters fill agent-bus-runner-<role> to Linux's 32; a hyphen
	// would let runner-<role> be a login's <login>-runner link.
	for _, bad := range []string{"Ops", "a@b", "a/b", "a-b", "runner", strings.Repeat("a", 16)} {
		if _, err := runnerFor(bad, "alice", "h"); err == nil {
			t.Errorf("runnerFor(%q) was accepted", bad)
		}
	}
	if err := checkRole(hostRunnerRole); err == nil {
		t.Errorf("--name %s was accepted", hostRunnerRole)
	}
	if p, err := runnerFor(strings.Repeat("a", 15), "alice", "h"); err != nil || len(p.account) != 32 {
		t.Errorf("the longest role: %q, %v", p.account, err)
	}
	if _, err := runnerPlan("frobnicate", p, runnerState{user: true}, "", false, runnerOps{}); err == nil {
		t.Error("an unknown verb was planned")
	}
}

// The template runs each named runner as its role's own account and gives it
// that runner's token, starting nothing while there is none; the host
// runner's unit is the same with its own account and directory.
func TestTheRunnerTemplateIsEachPersonsOwn(t *testing.T) {
	for _, c := range []struct{ unit, account, dir string }{
		{runnerTemplate("/usr/bin/agent-bus-runner"), "agent-bus-runner-%i", "/var/lib/agent-bus/runner-%i"},
		{hostUnit("/usr/bin/agent-bus-runner"), "agent-bus-runner", "/var/lib/agent-bus/runner"},
	} {
		u := c.unit
		for _, want := range []string{
			"User=" + c.account + "\n",
			"EnvironmentFile=" + c.dir + "/runner.env\n",
			"ConditionPathExists=" + c.dir + "/runner.env\n",
			"ExecStart=/usr/bin/agent-bus-runner --agents /var/lib/agent-bus/agent.d --host " + c.dir + "\n",
			"ReadWritePaths=" + c.dir + "\n",
			"Delegate=yes\n", "NoNewPrivileges=yes\n", "Wants=agent-busd.service\n",
		} {
			if !strings.Contains(u, want) {
				t.Errorf("%s's unit lacks %q", c.account, strings.TrimSpace(want))
			}
		}
		for _, never := range []string{"Requires=", "AmbientCapabilities", "ab-runner"} {
			if strings.Contains(u, never) {
				t.Errorf("%s's unit has %q", c.account, never)
			}
		}
	}
}

// The host runner is the node's: its own account, directory, unit and bus
// name, built from one constant, and its uninstall removes its own unit file,
// never the named runners' template.
func TestTheHostRunnerIsNamedByItsRole(t *testing.T) {
	p, err := runnerFor(hostRunnerRole, "parf", "h")
	if err != nil {
		t.Fatal(err)
	}
	if p.account != "agent-bus-runner" || p.private != "/var/lib/agent-bus/runner" || p.unit != "agent-bus-runner.service" ||
		p.unitPath != hostUnitPath || p.name != "#runner/"+hostRunnerRole+"@h" || p.person != "parf" {
		t.Fatalf("the host runner: %+v", p)
	}
	unit := hostUnit("/usr/bin/agent-bus-runner")
	fresh := says(t, mustPlan(t, "install", p, runnerState{user: true}, unit, false))
	for _, want := range []string{
		"create the system account agent-bus-runner with home /var/lib/agent-bus/runner",
		"make /var/lib/agent-bus/runner agent-bus-runner's own, 0700",
		"write " + hostUnitPath,
		"create #runner/host@h, parf's agent, allowing @owner",
		"enable and start agent-bus-runner.service",
	} {
		if !strings.Contains(fresh, want) {
			t.Errorf("the host runner's install does not %q:\n%s", want, fresh)
		}
	}
	if strings.Contains(fresh, "parf-") || strings.Contains(fresh, runnerTemplatePath) {
		t.Errorf("the host runner's install names a login's runner or the template:\n%s", fresh)
	}
	done := installedState(p, unit)
	done.others = 0
	gone := says(t, mustPlan(t, "uninstall", p, done, unit, false))
	if !strings.Contains(gone, "remove "+hostUnitPath) || strings.Contains(gone, runnerTemplatePath) {
		t.Errorf("the host runner's uninstall:\n%s", gone)
	}
	if d := runnerDescr(p); !strings.HasPrefix(d, "the host runner: ") {
		t.Errorf("the host runner's description: %q", d)
	}
}

// A unit that is only enabled, or only running, is still stopped and disabled
// by disable, and only then does a second disable plan nothing.
func TestDisableActsOnAnEnabledOrActiveUnit(t *testing.T) {
	p, _ := runnerFor("ops", "alice", "h")
	unit := runnerTemplate("/usr/bin/agent-bus-runner")
	for name, flags := range map[string][2]bool{"enabled only": {true, false}, "active only": {false, true}} {
		st := installedState(p, unit)
		st.enabled, st.active = flags[0], flags[1]
		if got := says(t, mustPlan(t, "disable", p, st, unit, false)); !strings.HasPrefix(got, "stop and disable ") {
			t.Errorf("disable of a unit %s planned %q", name, got)
		}
	}
}
