package main

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// With no target it checks the local bus's bare #debug, whatever the realm in
// the caller's status or the host's name.
func TestDeployCheckPrintsOnlyBodyAndDefaultsToTheBareDebug(t *testing.T) {
	script, err := filepath.Abs("../../check-deploy.sh")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	for name, body := range map[string]string{
		"hostname": "#!/bin/sh\nprintf fixture.example",
		"agent-bus": `#!/bin/sh
if [ "$1" = status ]; then printf '%s' "$STATUS"; exit 0; fi
if [ "$1" = ls ] && [ "$2" = '#bus' ]; then printf '{"name":"#bus","owner":"tester@bus.example"}'; exit 0; fi
if [ "$1" = ls ]; then printf '[]'; exit 0; fi
printf '%s' "$2" > "$TARGET_FILE"
printf 'ack chatter\n' >&2
printf '%s' "$ANSWER"
`,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0700); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		answer string
		status string
		args   []string
		want   string
		ok     bool
	}{
		{`{"body":"✅ one\n✅ two\n✅ three\n✅ four\n✅ five\n✅ six\nChecks: 6","from":"hidden-envelope"}`, `{"you":"tester@bus.example"}`, nil, "#debug", true},
		{`{"body":"✅ one\n✅ two\nChecks: 2"}`, `{"you":"tester@bus.example"}`, nil, "#debug", true},
		{"✅ one\n❌ failed", "", []string{"#debug@other"}, "#debug@other", false},
		{`{"body":12}`, "invalid status", nil, "#debug", false},
	} {
		cmd := exec.Command(script, tc.args...)
		cmd.Env = append(os.Environ(), "PATH="+dir+":"+os.Getenv("PATH"), "STATUS="+tc.status, "ANSWER="+tc.answer, "TARGET_FILE="+filepath.Join(dir, "target"),
			"CHECK_DEPLOY_UNIT_DIR="+t.TempDir(), "CHECK_DEPLOY_SETTLE=0")
		out, err := cmd.CombinedOutput()
		if (err == nil) != tc.ok {
			t.Fatalf("exit %v output %s", err, out)
		}
		target, _ := os.ReadFile(filepath.Join(dir, "target"))
		if string(target) != tc.want {
			t.Fatalf("target %q", target)
		}
		if strings.Contains(string(out), "ack chatter") || strings.Contains(string(out), "hidden-envelope") || strings.Contains(string(out), `"body"`) {
			t.Fatalf("printed envelope: %s", out)
		}
		if tc.ok && !strings.Contains(string(out), "Checks:") {
			t.Fatalf("missing body: %s", out)
		}
	}
}

func TestDeployCheckReportsFirstCallError(t *testing.T) {
	script, _ := filepath.Abs("../../check-deploy.sh")
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "agent-bus"), []byte("#!/bin/sh\nprintf 'permission denied\\nsecond detail\\n' >&2\nexit 1\n"), 0700); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(script, "#missing@h")
	cmd.Env = append(os.Environ(), "PATH="+dir+":"+os.Getenv("PATH"))
	out, err := cmd.CombinedOutput()
	if err == nil || !strings.Contains(string(out), "permission denied") || strings.Contains(string(out), "second detail") {
		t.Fatalf("missing or excessive error: %v %q", err, out)
	}
}

// With no target, every enabled agent must have a reader: a runner's enabled
// agents by its own status, and each standalone unit systemd has enabled by
// its first-line marker, matched in either spelling. A crash-looping agent has
// none, and the check fails naming it.
func TestDeployCheckFailsAnEnabledAgentNobodyReads(t *testing.T) {
	script, _ := filepath.Abs("../../check-deploy.sh")
	dir := t.TempDir()
	stubs := map[string]string{
		"agent-bus": `#!/bin/sh
echo "$*" >> "$CALLS"
case "$1" in
status) printf '{"realm":"node.example","you":"%s"}' "${YOU:-owner}" ;;
ls) if [ "$2" = '#bus' ]; then printf '{"name":"#bus","owner":"owner"}'; else printf '%s' "$LS"; fi ;;
call)
  case "$2" in
  '#runner') printf '{"body":%s}' "$RUNNER" ;;
  '#runner/broken') echo 'no answer from #runner/broken' >&2; exit 1 ;;
  '#runner/garbled') printf 'not json' ;;
  *) printf '{"body":"✅ one\\nChecks: 1"}' ;;
  esac ;;
esac
`,
		"systemctl": "#!/bin/sh\nprintf '%s\\n' \"$UNIT_STATE\"\n",
	}
	for name, body := range stubs {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0700); err != nil {
			t.Fatal(err)
		}
	}
	units := t.TempDir()
	if err := os.WriteFile(filepath.Join(units, "agent-bus-git.service"), []byte("# agent-bus standalone: #git@node.example\n[Unit]\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(units, "agent-bus-other.service"), []byte("[Unit]\n"), 0644); err != nil {
		t.Fatal(err)
	}
	ls := func(git, a int) string {
		return fmt.Sprintf(`[{"name":"#runner","kind":"agent","readers":1},{"name":"#a","kind":"agent","readers":%d},{"name":"#b@node.example","kind":"agent","readers":1},{"name":"#git","kind":"agent","readers":%d}]`, a, git)
	}
	status := func(aState string) string {
		b, _ := json.Marshal(fmt.Sprintf(`{"agents":[{"name":"#a","enabled":true,"state":%q},{"name":"#b","enabled":true,"state":"idle"},{"name":"#c","enabled":false,"state":"disabled"}]}`, aState))
		return string(b)
	}
	for _, tc := range []struct {
		label, ls, runner, unit string
		args                    []string
		want                    string
		ok                      bool
	}{
		{"all read", ls(1, 1), status("running"), "enabled", nil, "✅ every enabled agent is read", true},
		{"dead standalone", ls(0, 1), status("running"), "enabled", nil, "#git@node.example (agent-bus-git.service): no reader", false},
		{"disabled unit", ls(0, 1), status("running"), "disabled", nil, "✅ every enabled agent is read", true},
		{"restarting", ls(1, 1), status("restarting"), "enabled", nil, "#a (on #runner): restarting", false},
		{"running unread", ls(1, 0), status("running"), "enabled", nil, "#a (on #runner): no reader", false},
		{"no record", `[{"name":"#runner","kind":"agent","readers":1},{"name":"#a","kind":"agent","readers":1},{"name":"#git","kind":"agent","readers":1}]`, status("running"), "enabled", nil, "#b (on #runner): no record", false},
		{"explicit target", ls(0, 0), status("restarting"), "enabled", []string{"#debug@other"}, "Checks: 1", true},
		// A runner that is down, or whose status cannot be had, fails: its agents are unknown.
		// A person's user runner runs only while their user manager does: a warning, not a failure.
		{"unread user runner", strings.Replace(ls(1, 1), `[`, `[{"name":"#runner/alice-user","kind":"agent","readers":0},`, 1), status("running"), "enabled", nil, "⚠ #runner/alice-user: user runner not running; its agents unchecked\n✅ every enabled agent is read", true},
		{"unread runner", strings.Replace(ls(1, 1), `[`, `[{"name":"#runner/u","kind":"agent","readers":0},`, 1), status("running"), "enabled", nil, "#runner/u: runner has no reader", false},
		{"status call fails", strings.Replace(ls(1, 1), `[`, `[{"name":"#runner/broken","kind":"agent","readers":1},`, 1), status("running"), "enabled", nil, "#runner/broken: status failed: no answer from #runner/broken", false},
		{"status not JSON", strings.Replace(ls(1, 1), `[`, `[{"name":"#runner/garbled","kind":"agent","readers":1},`, 1), status("running"), "enabled", nil, "#runner/garbled: status failed", false},
		// Declared down or retired: meant to be unread, never a failure.
		{"retired runner, down standalone", `[{"name":"#runner","kind":"agent","readers":1},{"name":"#runner@edge1","kind":"agent","status":"retired","readers":0},{"name":"#a","kind":"agent","readers":1},{"name":"#b","kind":"agent","readers":1},{"name":"#git","kind":"agent","status":"down","readers":0}]`, status("running"), "enabled", nil, "✅ every enabled agent is read", true},
	} {
		cmd := exec.Command(script, tc.args...)
		cmd.Env = append(os.Environ(), "PATH="+dir+":"+os.Getenv("PATH"), "LS="+tc.ls, "RUNNER="+tc.runner, "UNIT_STATE="+tc.unit,
			"CHECK_DEPLOY_UNIT_DIR="+units, "CHECK_DEPLOY_SETTLE=0", "CALLS="+filepath.Join(dir, "calls"))
		out, err := cmd.CombinedOutput()
		if (err == nil) != tc.ok || !strings.Contains(string(out), tc.want) {
			t.Fatalf("%s: exit %v, want %q in:\n%s", tc.label, err, tc.want, out)
		}
		if tc.args != nil && strings.Contains(string(out), "every enabled agent") {
			t.Fatalf("%s: an explicit target ran the reader check:\n%s", tc.label, out)
		}
	}
}

// Only the daemon Owner sees every record. Any other caller is refused before
// the listing and the runner calls, naming the Owner. How to run as them is
// said outside a session's shell only. The selftest still runs.
func TestDeployCheckReadersNeedTheOwner(t *testing.T) {
	script, _ := filepath.Abs("../../check-deploy.sh")
	dir := t.TempDir()
	stub := `#!/bin/sh
echo "$*" >> "$CALLS"
case "$1" in
status) printf '{"realm":"node.example","you":"#ab-ceo"}' ;;
ls) printf '{"name":"#bus","owner":"parf"}' ;;
call) printf '{"body":"✅ one\\nChecks: 1"}' ;;
esac
`
	if err := os.WriteFile(filepath.Join(dir, "agent-bus"), []byte(stub), 0700); err != nil {
		t.Fatal(err)
	}
	calls := filepath.Join(dir, "calls")
	for session, want := range map[string]string{
		"":                  "❌ the readers check needs the Owner: run as parf (env -u AGENT_BUS_SESSION_FILE -u AGENT_BUS_TOKEN src/check-deploy.sh)\n",
		"/run/bus-env.json": "❌ the readers check needs the Owner, parf: ask them to run it. If you are the Owner, use a terminal of your own.\n",
	} {
		cmd := exec.Command(script)
		cmd.Env = append(os.Environ(), "PATH="+dir+":"+os.Getenv("PATH"), "CALLS="+calls, "CHECK_DEPLOY_UNIT_DIR="+t.TempDir(), "CHECK_DEPLOY_SETTLE=0", "AGENT_BUS_SESSION_FILE="+session)
		out, err := cmd.CombinedOutput()
		if err == nil || !strings.Contains(string(out), want) || !strings.Contains(string(out), "Checks: 1") {
			t.Fatalf("session file %q: exit %v, want the selftest and %q in:\n%s", session, err, want, out)
		}
		if session != "" && strings.Contains(string(out), "env -u") {
			t.Errorf("a session's shell is told how to act as the Owner:\n%s", out)
		}
	}
	log, _ := os.ReadFile(calls)
	for _, line := range strings.Split(strings.TrimSpace(string(log)), "\n") {
		if strings.HasPrefix(line, "ls --all") || (strings.HasPrefix(line, "call ") && !strings.HasPrefix(line, "call #debug ")) {
			t.Fatalf("listed or polled before refusing: %q in\n%s", line, log)
		}
	}
}
