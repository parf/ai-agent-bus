export const runnerSetupURL = "https://github.com/parf/ai-agent-bus/blob/main/docs/runner/setup.md#a-persons-user-account-runner";

export function runnerHelp(reason: string, action: string): string {
  return `${reason.trim().replace(/\s+/g, " ")}\n${action}\n${runnerSetupURL}`;
}

const contactAction = "Check that your user-account runner is running on its host, then try again.";

export function runnerContact(reason: string): string {
  return runnerHelp(reason, contactAction);
}

export const runnerUnreachable = "Your user-account runner could not be reached.";
export const runnerNoAnswer = "Your user-account runner did not answer.";
export const badRunnerStatus = runnerHelp("Your user-account runner did not return a usable Ask AI status.",
  "Ask the node administrator to check the runner logs and make sure the runner and the client use the same release.");
