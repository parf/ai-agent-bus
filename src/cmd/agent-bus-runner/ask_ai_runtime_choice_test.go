//go:build linux || darwin

package main

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"syscall"
	"testing"
	"time"

	"github.com/parf/ai-agent-bus/internal/askai"
	"github.com/parf/ai-agent-bus/internal/protocol"
)

func clearTestAskAIRuntimeEnv(t *testing.T) {
	t.Helper()
	t.Setenv(askAIRuntimeEnv, "")
	if err := os.Unsetenv(askAIRuntimeEnv); err != nil {
		t.Fatal(err)
	}
}

func testRuntimeRequest(action, runtime string) protocol.Envelope {
	return protocol.Envelope{From: "alice", Roles: []string{"owner"}, Body: `ask-ai {"action":"` + action + `"` + runtime + `}`}
}

type runtimeLaunch struct {
	choice askai.RuntimeChoice
	peer   net.Conn
}

func runtimeChoiceRunner(t *testing.T, home string, check func(askai.RuntimeChoice) error) (*runner, <-chan runtimeLaunch, string) {
	t.Helper()
	home, err := filepath.EvalSymlinks(home)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(home, 0o700); err != nil {
		t.Fatal(err)
	}
	uid := os.Geteuid()
	state, err := askAIStateDir(home, uid)
	if err != nil {
		t.Fatal(err)
	}
	jobs, err := askai.OpenJobs(state, "alice")
	if err != nil {
		t.Fatal(err)
	}
	launches := make(chan runtimeLaunch, 4)
	r := &runner{name: "#runner/alice-user@h", person: "alice", realm: "h"}
	r.askAI = newAskAIController(t.Context(), func(_ context.Context, runtime askai.RuntimeChoice) (*askai.Session, error) {
		conn, peer := net.Pipe()
		t.Cleanup(func() { peer.Close() })
		launches <- runtimeLaunch{choice: runtime, peer: peer}
		return askai.NewSession(conn, askai.Runtime{Name: string(runtime)}), nil
	}, jobs, func(requested askai.RuntimeChoice) (askai.RuntimeChoice, error) {
		return prepareAskAIRuntime(requested, func() (string, int, error) {
			state, err := askAIStateDir(home, uid)
			return state, uid, err
		}, check)
	})
	t.Cleanup(r.askAI.Close)
	return r, launches, filepath.Join(state, askAIRuntimeFile)
}

func TestAskAIRuntimeChoiceOmittedByCurrentPanel(t *testing.T) {
	clearTestAskAIRuntimeEnv(t)
	home := t.TempDir()
	alias := filepath.Join(t.TempDir(), "login-home")
	if err := os.Symlink(home, alias); err != nil {
		t.Fatal(err)
	}
	r, launches, path := runtimeChoiceRunner(t, alias, askai.CheckRuntimeChoice)
	got := r.askAIResult(t.Context(), testRuntimeRequest("open", ""))
	if got.State != askai.Starting {
		t.Fatalf("the current panel did not start: %+v", got)
	}
	takeAskAILaunch(t, launches, askai.Claude)
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("starting with the default wrote a preference: %v", err)
	}
}

func TestAskAIRuntimeChoiceSymlinkCanBeReplacedWithoutFollowingIt(t *testing.T) {
	clearTestAskAIRuntimeEnv(t)
	r, launches, path := runtimeChoiceRunner(t, t.TempDir(), askai.CheckRuntimeChoice)
	target := filepath.Join(filepath.Dir(path), "another-file")
	const content = "\"claude\""
	if err := os.WriteFile(target, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Base(target), path); err != nil {
		t.Fatal(err)
	}
	if got := r.askAIResult(t.Context(), testRuntimeRequest("open", "")); got.State != askai.Failed || got.Message != askAIBadSavedRuntime {
		t.Fatalf("a symlinked runtime file was not refused: %+v", got)
	}
	if got := r.askAIResult(t.Context(), testRuntimeRequest("reset", `,"runtime":"claude"`)); got.State != askai.Starting {
		t.Fatalf("the explicit runtime choice did not replace the symlink: %+v", got)
	}
	takeAskAILaunch(t, launches, askai.Claude)
	info, err := os.Lstat(path)
	if err != nil || info.Mode() != 0o600 {
		t.Fatalf("replacement choice must be a mode-0600 file: %v, %v", info, err)
	}
	if data, err := os.ReadFile(target); err != nil || string(data) != content {
		t.Fatalf("choosing a runtime changed the symlink target: %q, %v", data, err)
	}
}

func takeAskAILaunch(t *testing.T, launches <-chan runtimeLaunch, want askai.RuntimeChoice) runtimeLaunch {
	t.Helper()
	select {
	case launch := <-launches:
		if launch.choice != want {
			t.Fatalf("launched runtime %q, want %q", launch.choice, want)
		}
		return launch
	case <-time.After(2 * time.Second):
		t.Fatalf("no launch for runtime %q", want)
		return runtimeLaunch{}
	}
}

func TestAskAIRuntimeRequestsUseOwnerAndEnabledList(t *testing.T) {
	clearTestAskAIRuntimeEnv(t)
	const (
		unknown  = "Unknown Ask AI runtime. Choose a runtime in the Ask AI panel."
		disabled = "That Ask AI runtime is unavailable. Choose an enabled runtime in the Ask AI panel."
	)
	for _, tc := range []struct{ name, from, action, field, want string }{
		{"another_principal", "bob", "open", `,"runtime":"claude"`, "Ask AI is available only to this user-account runner's owner."},
		{"unknown_runtime", "alice", "open", `,"runtime":"gemini"`, unknown},
		{"a_path", "alice", "open", `,"runtime":"/usr/bin/claude"`, unknown},
		{"empty_runtime", "alice", "open", `,"runtime":""`, unknown},
		{"null_runtime", "alice", "open", `,"runtime":null`, unknown},
		{"gated_codex", "alice", "open", `,"runtime":"codex"`, disabled},
		{"gated_opencode", "alice", "reset", `,"runtime":"opencode"`, disabled},
		{"non_start_action", "alice", "status", `,"runtime":"claude"`, "Only an Ask AI start or reset takes a runtime choice."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, launches, path := runtimeChoiceRunner(t, t.TempDir(), askai.CheckRuntimeChoice)
			e := testRuntimeRequest(tc.action, tc.field)
			e.From = tc.from
			got := r.askAIResult(t.Context(), e)
			if got.State != askai.Failed || got.Message != tc.want {
				t.Fatalf("runtime request returned %+v, want refusal %q", got, tc.want)
			}
			if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("refused request wrote the runtime file: %v", err)
			}
			select {
			case launch := <-launches:
				t.Fatalf("refused request launched %q", launch.choice)
			default:
			}
		})
	}
}

func TestAskAIStoredRuntimeRefusalCanBeReplaced(t *testing.T) {
	clearTestAskAIRuntimeEnv(t)
	for _, tc := range []struct{ name, contents, refusal string }{
		{"garbled", `{"oops":`, askAIBadSavedRuntime},
		{"unknown", `"gemini"`, askAIBadSavedRuntime},
		{"gated", `"codex"`, "That Ask AI runtime is unavailable. Choose an enabled runtime in the Ask AI panel."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, launches, path := runtimeChoiceRunner(t, t.TempDir(), askai.CheckRuntimeChoice)
			if err := os.WriteFile(path, []byte(tc.contents), 0o600); err != nil {
				t.Fatal(err)
			}
			if got := r.askAIResult(t.Context(), testRuntimeRequest("open", "")); got.State != askai.Failed || got.Message != tc.refusal {
				t.Fatalf("stored runtime returned %+v, want refusal %q", got, tc.refusal)
			}
			got := r.askAIResult(t.Context(), testRuntimeRequest("reset", `,"runtime":"claude"`))
			if got.State != askai.Starting {
				t.Fatalf("the explicit re-pick did not start: %+v", got)
			}
			takeAskAILaunch(t, launches, askai.Claude)
			data, err := os.ReadFile(path)
			if err != nil || string(data) != "\"claude\"\n" {
				t.Fatalf("the explicit re-pick wrote %q, %v", data, err)
			}
		})
	}
}

func TestAskAIRuntimeLegacyEnvironmentIsRefused(t *testing.T) {
	for _, value := range []string{"", "claude", "codex"} {
		t.Run("value="+value, func(t *testing.T) {
			t.Setenv(askAIRuntimeEnv, value)
			r, _, path := runtimeChoiceRunner(t, t.TempDir(), askai.CheckRuntimeChoice)
			got := r.askAIResult(t.Context(), testRuntimeRequest("open", `,"runtime":"claude"`))
			if got.State != askai.Failed || got.Message != askAIRetiredRuntimeEnv {
				t.Fatalf("legacy environment returned %+v, want refusal %q", got, askAIRetiredRuntimeEnv)
			}
			if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("legacy environment wrote the runtime file: %v", err)
			}
		})
	}
}

func TestAskAIChoicePersistsAcrossRunnerRestartAndReopenKeepsItsRuntime(t *testing.T) {
	clearTestAskAIRuntimeEnv(t)
	home := t.TempDir()
	// The fixture enables Codex so a saved choice differs from the default.
	// The owner envelope tests pin the real enabled list separately.
	enabled := func(runtime askai.RuntimeChoice) error {
		if runtime == askai.Codex {
			return nil
		}
		return askai.CheckRuntimeChoice(runtime)
	}
	first, launches, path := runtimeChoiceRunner(t, home, enabled)
	mask := syscall.Umask(0o277)
	got := first.askAI.Dispatch(t.Context(), askai.Request{Action: askai.Open, Runtime: askai.Codex})
	syscall.Umask(mask)
	if got.State != askai.Starting {
		t.Fatalf("the explicit choice did not start: %+v", got)
	}
	takeAskAILaunch(t, launches, askai.Codex)
	first.askAI.Close()
	info, err := os.Lstat(path)
	if err != nil || info.Mode() != 0o600 {
		t.Fatalf("persisted choice must be a mode-0600 file: %v, %v", info, err)
	}

	restarted, newLaunches, _ := runtimeChoiceRunner(t, home, enabled)
	if got := restarted.askAIResult(t.Context(), testRuntimeRequest("open", "")); got.State != askai.Starting {
		t.Fatalf("the current panel did not start from the persisted choice: %+v", got)
	}
	launch := takeAskAILaunch(t, newLaunches, askai.Codex)
	got = readyAskAIRuntime(t, restarted, launch)
	if got.Runtime != string(askai.Codex) {
		t.Fatalf("ready status runtime = %q, want codex", got.Runtime)
	}
	if got.EnabledRuntimes == nil || !reflect.DeepEqual(*got.EnabledRuntimes, []askai.RuntimeChoice{askai.Claude}) {
		t.Fatalf("enabled runtime advertisement = %v, want [claude]", got.EnabledRuntimes)
	}
	if got := restarted.askAIResult(t.Context(), testRuntimeRequest("open", `,"runtime":"claude"`)); got.State != askai.Ready || got.Runtime != string(askai.Codex) {
		t.Fatalf("reopening replaced the live Codex session: %+v", got)
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != "\"codex\"\n" {
		t.Fatalf("reopening changed the saved choice: %q, %v", data, err)
	}
}

func readyAskAIRuntime(t *testing.T, r *runner, launch runtimeLaunch) askai.Result {
	t.Helper()
	if err := launch.peer.SetDeadline(time.Now().Add(2 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if err := json.NewEncoder(launch.peer).Encode(map[string]string{"kind": "ready"}); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(2 * time.Second); ; {
		if got := r.askAIResult(t.Context(), testRuntimeRequest("status", "")); got.State == askai.Ready {
			return got
		}
		if time.Now().After(deadline) {
			t.Fatal("runner never reported ready")
		}
		time.Sleep(time.Millisecond)
	}
}

func completeAskAIRuntimeJob(t *testing.T, r *runner, peer net.Conn, id string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	if err := peer.SetDeadline(time.Now().Add(2 * time.Second)); err != nil {
		t.Fatal(err)
	}
	prompt := testRuntimeRequest("prompt", `,"prompt":"fixture question","job_id":"`+id+`"`)
	got := r.askAIResult(ctx, prompt)
	if got.Job == nil || got.Job.State != askai.Accepted || got.Job.Session == "" {
		t.Fatalf("the session did not admit the question: %+v", got)
	}
	var question struct{ Kind, ID string }
	if err := json.NewDecoder(peer).Decode(&question); err != nil || question.Kind != "prompt" || question.ID == "" {
		t.Fatalf("fixture bridge got %+v, %v, want a prompt", question, err)
	}
	if err := json.NewEncoder(peer).Encode(map[string]string{"kind": "answer", "id": question.ID, "text": "fixture answer"}); err != nil {
		t.Fatal(err)
	}
	finished := r.askAI.Dispatch(ctx, askai.Request{Action: askai.Watch, JobID: id, After: got.Job.Sequence})
	if finished.Job == nil || finished.Job.State != askai.Answer {
		t.Fatalf("the session did not finish the question: %+v", finished)
	}
	return got.Job.Session
}

func TestAskAIRuntimeResetRefusalKeepsTheReadySession(t *testing.T) {
	for _, tc := range []struct {
		name, field, want string
		breakChoice       func(*testing.T, string)
	}{
		{"garbled", "", askAIBadSavedRuntime, func(t *testing.T, path string) {
			if err := os.WriteFile(path, []byte("{"), 0o600); err != nil {
				t.Fatal(err)
			}
		}},
		{"retired_env", `,"runtime":"claude"`, askAIRetiredRuntimeEnv, func(t *testing.T, _ string) {
			t.Setenv(askAIRuntimeEnv, "")
		}},
		{"save_failure", `,"runtime":"claude"`, askAIRuntimeWriteError, func(t *testing.T, path string) {
			if err := os.Mkdir(path, 0o700); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			clearTestAskAIRuntimeEnv(t)
			r, launches, path := runtimeChoiceRunner(t, t.TempDir(), askai.CheckRuntimeChoice)
			if got := r.askAIResult(t.Context(), testRuntimeRequest("open", "")); got.State != askai.Starting {
				t.Fatalf("the fixture did not start: %+v", got)
			}
			launch := takeAskAILaunch(t, launches, askai.Claude)
			ready := readyAskAIRuntime(t, r, launch)
			before := completeAskAIRuntimeJob(t, r, launch.peer, "00000000-0000-4000-8000-000000000001")

			tc.breakChoice(t, path)
			if got := r.askAIResult(t.Context(), testRuntimeRequest("reset", tc.field)); got.State != askai.Failed || got.Message != tc.want {
				t.Fatalf("reset returned %+v, want refusal %q", got, tc.want)
			}
			if got := r.askAIResult(t.Context(), testRuntimeRequest("status", "")); got.State != askai.Ready || got.Runtime != ready.Runtime {
				t.Fatalf("refused reset stopped or changed the ready session: %+v", got)
			}
			select {
			case launch := <-launches:
				t.Fatalf("refused reset launched %q", launch.choice)
			default:
			}
			after := completeAskAIRuntimeJob(t, r, launch.peer, "00000000-0000-4000-8000-000000000002")
			if after != before {
				t.Fatalf("refused reset changed the session generation from %q to %q", before, after)
			}
		})
	}
}
