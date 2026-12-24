#!/usr/bin/env bash
# shellcheck source-path=SCRIPTDIR
# Exercise the lock helper with scripted bus replies and a simulated pause.
# Run: bash .ai-team/tests/gate-lock-test.sh [gate-lock.sh]
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
tree=$(cd "$here/../.." && pwd)
helper=${1:-$here/../gate-lock.sh}
mkdir -p "$tree/tmp"
d=$(mktemp -d "$tree/tmp/gate-lock-test.XXXXXX")
trap 'rm -rf "$d"' EXIT
mkdir -p "$d/bin"
cp "$here/fixtures/agent-bus" "$d/bin/"
chmod +x "$d/bin/agent-bus"
unset AGENT_BUS_SESSION_FILE AGENT_BUS_TOKEN
export PATH="$d/bin:$PATH" CALLS PLAN
[[ $(command -v agent-bus) == "$d/bin/agent-bus" ]] || { echo "agent-bus stub is missing from PATH" >&2; exit 2; }

fail=0
bad() { echo "FAIL $1"; fail=1; }
run() { # label, bound, then one reply for each lock attempt
  local label=$1
  export GATE_LOCK_BOUND=$2 GATE_LOCK_PAUSE=10
  shift 2
  CALLS=$d/$label.calls
  PLAN=$d/$label.plan
  : >"$CALLS"
  printf '%s\n' "$@" >"$PLAN"
  (
    # shellcheck source=../gate-lock.sh
    source "$helper"
    sleep() {
      printf 'sleep %s\n' "$1" >>"$CALLS"
      SECONDS=$((SECONDS + $1))
    }
    SECONDS=0
    rc=0
    take_gate_lock smoke-gate slow "$d/$label.log" || rc=$?
    printf '%s\n' "$rc" "$GATE_LOCK_HOLDER" "$GATE_LOCK_ERROR"
  ) >"$d/$label.out"
  mapfile -t outcome <"$d/$label.out"
  trace=$(awk '{ print $1 }' "$CALLS" | paste -sd ' ')
}

run busy-then-free 50 busy self grant
[[ ${outcome[0]} == 0 ]] || bad "busy-then-free: expected a grant"
[[ $trace == 'lock holders sleep lock holders sleep lock' ]] || bad "busy-then-free: $trace"
[[ $(grep -xc 'sleep 10' "$CALLS") == 2 ]] || bad "busy-then-free: expected both pauses to use 10 seconds"

run held-past-bound 30 self
[[ ${outcome[0]} == 1 ]] || bad "held-past-bound: expected a busy result"
[[ ${outcome[1]} == 'smoke-gate slow parf 11m left' ]] || bad "held-past-bound: holder '${outcome[1]}'"
[[ $trace == 'lock holders sleep lock holders sleep lock holders' ]] || bad "held-past-bound: $trace"

run refused 50 acl
[[ ${outcome[0]} == 2 ]] || bad "refused: expected a non-busy refusal"
[[ ${outcome[2]} == *'"kind":"acl"'* ]] || bad "refused: did not carry the ACL answer"
[[ $trace == 'lock' ]] || bad "refused: $trace"

run granted 50 grant
[[ ${outcome[0]} == 0 && $trace == 'lock' ]] || bad "granted: ${outcome[0]} $trace"
# The hold outlasts the longest landing: every whole suite (392 s for the agents, 27 s for the MCP face) after the fast checks
# (100 s), and all of it once more for a rerun (measured 2026-12-23, .claude/docs/testing.md#agent-shards).
hold=$(sed -n 's/^lock .*--ttl=\([0-9]*\)s.*/\1/p' "$CALLS")
((${hold:-0} > 2 * (392 + 27 + 100))) || bad "granted: a hold of ${hold:-no} seconds ends before the longest run and its rerun"

echo "gate lock cases complete"
exit "$fail"
