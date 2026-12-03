#!/bin/sh
# T-78: the macOS Ask AI launcher session, checked on the Mac itself.
#
# Run as the Mac's user from a checkout under ~/agent-bus-dev:
#     sh src/acceptance/mac-ask-ai.sh
# It needs Go and tmux (brew install tmux). It uses no sudo, no sign-in, no
# model and no bus: the launcher is a stand-in.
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
echo "== the launcher session under the Mac's own tmux"
check ./internal/askaiexec/ TestLauncherSessionRunsThePersonsLauncherInTmuxAndNeverAsRoot \
	TestLauncherStartThatCannotRecordItsSocketStopsItsServer TestLauncherServerThatDoesNotStopKeepsItsSocketAndRecord
echo "== the runner: trusted programs, socket length, the bridge and its peer check (LOCAL_PEERCRED)"
check ./cmd/agent-bus-runner/ TestAskAIAcceptsAMacHomebrewTmuxOwnedByItsAdmin TestAskAIMacSocketsFitTheSystemLimit \
	TestAskAIBridgeReadsTheUnixPeerUID TestAskAILauncherBridgeKeepsOneConnectionLive \
	TestAskAILauncherBridgeChecksEveryConnectionAndTakesTheChannelBack
echo "== agent-bus cli"
check ./cmd/agent-bus/ TestAskAICLIAttachesWhereTheRunnerPutTheSession

echo "PASS: mac-ask-ai"
echo "tmux: $(command -v tmux)   temp: $(getconf DARWIN_USER_TEMP_DIR)"
echo "disk: $(du -sh "$HOME/agent-bus-dev" 2>/dev/null | cut -f1) in ~/agent-bus-dev"
cat <<'DESK'

Not provable over SSH; the owner's steps at the Mac's desk, once a person's
runner runs there.
 1. In Terminal, run `ab-claude` once and sign in to Claude (the Keychain is
    locked over SSH).
 2. Run `agent-bus cli`: Claude starts in your home, as you, and answers.
 3. Close it and run `agent-bus cli` again: the second start also succeeds.
 4. From another existing login, connect to the bridge socket (for example
    `sudo -u nobody nc -U <bridge>`): the runner refuses that peer.
DESK
