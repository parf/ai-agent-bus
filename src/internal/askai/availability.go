package askai

import (
	"errors"
	"os/user"
	"strings"
)

const (
	RunnerSetupURL = "https://github.com/parf/ai-agent-bus/blob/main/docs/runner/setup.md#a-persons-user-account-runner"

	RunnerContactAction = "Check that your user-account runner is running on its host, then try again."
	UseOwnRunnerAction  = "Use your own user-account runner on Linux or macOS."

	WrongRunnerOwner = "Ask AI is available only to this user-account runner's owner.\n" +
		"Use the account that owns this runner, or ask the node administrator to set up a runner for your own login.\n" + RunnerSetupURL
	RunnerLoginMismatch = "The user-account runner's owner and its local login must be the same person.\n" +
		"Use the login that owns the runner. If the names differ, ask the node administrator to fix the account mapping and runner setup.\n" + RunnerSetupURL
	LocalLoginUnknown = "Ask AI could not identify your local login.\n" +
		"Run it from an ordinary login on your runner host. If it still fails, ask the node administrator to check the account and runner setup.\n" + RunnerSetupURL
	BadRunnerStatus = "Your user-account runner did not return a usable Ask AI status.\n" +
		"Ask the node administrator to check the runner logs and make sure the runner and the client use the same release.\n" + RunnerSetupURL
)

// RunnerHelp fits the reason, next action and link on one line each, including
// when a transport error supplies a multi-line reason.
func RunnerHelp(reason, action string) string {
	reason = strings.Join(strings.Fields(reason), " ")
	return reason + "\n" + action + "\n" + RunnerSetupURL
}

func IneligibleLogin(goos, login string) string {
	return RunnerHelp("Ask AI is not available for the login "+login+". It needs "+LoginRule(goos)+".",
		"Use an eligible local login and ask the node administrator to set up its user-account runner.")
}

func LookupLocalLogin(current func() (*user.User, error)) (*user.User, error) {
	account, err := current()
	if err != nil {
		return nil, errors.New(LocalLoginUnknown)
	}
	return account, nil
}
