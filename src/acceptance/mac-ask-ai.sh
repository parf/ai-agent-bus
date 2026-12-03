#!/bin/sh
# T-73 S5a: the macOS Ask AI session, checked on the Mac itself.
#
# Run as the Mac's user from a checkout under ~/agent-bus-dev:
#     sh src/acceptance/mac-ask-ai.sh
# It needs Go and tmux (brew install tmux). It uses no sudo, no sign-in, no
# model and no bus: Claude is a stand-in. Close any open Ask AI session of
# this login first; the session test uses the login's own socket.
set -eu
cd "$(dirname "$0")/.."
[ "$(uname -s)" = Darwin ] || { echo "FAIL: run this on macOS" >&2; exit 1; }
out=$(mktemp -t mac-ask-ai)
trap 'rm -f "$out"' EXIT

check() { # check <package> <test>...
	pkg=$1; shift
	pattern=$(printf '%s|' "$@"); pattern="^(${pattern%|})\$"
	if ! go test -count=1 -v -run "$pattern" "$pkg" >"$out" 2>&1; then
		cat "$out"; echo "FAIL: $pkg" >&2; exit 1
	fi
	# A test that was renamed, skipped or never ran is a failure here.
	for name in "$@"; do
		grep -q "^--- PASS: $name " "$out" || { cat "$out"; echo "FAIL: $name did not pass in $pkg" >&2; exit 1; }
		echo "ok   $name"
	done
}

echo "== build and vet for this Mac"
go vet ./internal/askai/ ./internal/askaiexec/ ./internal/api/ ./cmd/agent-bus-runner/ ./cmd/agent-bus/
echo "== tmux and the private temp directory"
check ./internal/askai/ TestMacTmuxComesOnlyFromATrustedInstall
check ./internal/api/ TestDarwinUserTempDirIsAdmittedBeforeUse
echo "== the unconfined launch under the Mac's own tmux"
check ./internal/askaiexec/ TestUnconfinedSessionRunsClaudeWithTheSharedLimits
echo "== the runner: trust record, socket length, start order"
check ./cmd/agent-bus-runner/ TestAskAIRecordsTrustForItsOwnDirectoryOnly TestAskAIMacSocketsFitTheSystemLimit \
	TestAskAIMacStartPreparesTheSessionInOrder
echo "== a session with a stand-in Claude: start, stop, start again (real temp directory, tmux, LOCAL_PEERCRED)"
check ./cmd/agent-bus-runner/ TestMacAskAISessionStartsStopsAndStartsAgain
echo "== agent-bus cli"
check ./cmd/agent-bus/ TestAskAICLIAttachesWhereTheRunnerPutTheSession

echo "PASS: mac-ask-ai"
echo "tmux: $(command -v tmux)   temp: $(getconf DARWIN_USER_TEMP_DIR)"
echo "disk: $(du -sh "$HOME/agent-bus-dev" 2>/dev/null | cut -f1) in ~/agent-bus-dev"
cat <<'DESK'

Not provable over SSH; the owner's steps at the Mac's desk, once a person's
runner runs there (S5b). Install Claude Code as the person first: one owned
by another login, such as an administrator's Homebrew copy, is refused.
 1. In Terminal, sign in to the dedicated profile (the Keychain is locked over SSH):
      CLAUDE_CONFIG_DIR="$HOME/.local/state/agent-bus-ask-ai/claude" claude auth login
 2. As an administrator, allow the Ask AI channel in
      /Library/Application Support/ClaudeCode/managed-settings.json
 3. Run `agent-bus cli`: real Claude starts with no folder-trust prompt, in
    the Ask AI working directory, and answers a question in the panel channel.
 4. Close it and run `agent-bus cli` again: the second start also succeeds.
 5. Ask a question holding a unique marker: it comes back in the answer.
 6. From another existing login, connect to the bridge socket (for example
    `sudo -u nobody nc -U <bridge>`): the runner refuses that peer. The
    stand-in session above proves only the accepting side of the peer check.
 7. Put a fixture hook in your own ~/.claude/settings.json: it does not run
    in the Ask AI session.
DESK
