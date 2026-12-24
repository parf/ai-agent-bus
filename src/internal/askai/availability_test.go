package askai

import (
	"errors"
	"os/user"
	"strings"
	"testing"

	"github.com/parf/ai-agent-bus/internal/protocol"
)

func TestAskAIRunnerAvailabilityRefusals(t *testing.T) {
	const setupGuide = "https://github.com/parf/ai-agent-bus/blob/main/docs/runner/setup.md#a-persons-user-account-runner"
	var off *Controller
	closed := &Controller{closed: true}
	request := Request{Action: Status}
	_, noRunner := FindRunner("alice", nil)
	_, duplicates := FindRunner("alice", []protocol.Record{
		{Name: "#runner/alice-user@first", Owner: "alice", Kind: protocol.KindAgent},
		{Name: "#runner/alice-user@second", Owner: "alice", Kind: protocol.KindAgent},
	})
	_, badLogin := FindRunner("Alice", nil)
	_, noLogin := LookupLocalLogin(func() (*user.User, error) { return nil, errors.New("fixture: local login unavailable") })
	for _, tc := range []struct{ name, got, reason, action string }{
		{"no_runner", errorText(noRunner), "Ask AI is not enabled yet. Your user-account runner is unavailable.", "Ask the node administrator to install or enable a user-account runner for your login."},
		{"duplicates", errorText(duplicates), "More than one user-account runner is registered for this account.", "Ask the node administrator to keep one user-account runner record for your login and remove the duplicates."},
		{"off", off.Dispatch(t.Context(), request).Message, "Ask AI is not enabled on this runner.", "Use your own user-account runner on Linux or macOS."},
		{"shutting_down", closed.Dispatch(t.Context(), request).Message, "Your user-account runner is shutting down.", "Wait for it to come back, or start it on its host, then try again."},
		{"no_login", errorText(noLogin), "Ask AI could not identify your local login.", "Run it from an ordinary login on your runner host. If it still fails, ask the node administrator to check the account and runner setup."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if want := tc.reason + "\n" + tc.action + "\n" + setupGuide; tc.got != want {
				t.Fatalf("refusal = %q, want %q", tc.got, want)
			}
		})
	}
	// A runner that is going will be back, so its no is marked as not the last word; another no is not.
	if !closed.Dispatch(t.Context(), request).Away || off.Dispatch(t.Context(), request).Away {
		t.Error("only the runner that is shutting down is away")
	}
	t.Run("ineligible_login", func(t *testing.T) {
		lines := strings.Split(errorText(badLogin), "\n")
		if len(lines) != 3 || !strings.HasPrefix(lines[0], "Ask AI is not available for the login Alice. It needs a login name of ") ||
			lines[1] != "Use an eligible local login and ask the node administrator to set up its user-account runner." || lines[2] != setupGuide {
			t.Fatalf("ineligible login refusal = %q", badLogin)
		}
	})
}

func errorText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}
