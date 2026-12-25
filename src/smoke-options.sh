# Shared by smoke.sh and its mode-contract check; no work is started here.

# A check sees only these of the caller's variables: no session, credential, proxy or git setting of the caller
# reaches one. A check that needs another sets it itself; one that no check can set is added here, with its reason.
# AGENT_BUS_* stays until smoke.sh has checked the caller's hold on the gate lock, then goes too.
# Called with smoke.sh's own arguments, before anything else.
smoke_environment() {
  # Bash hands on a name it cannot hold itself (npm's npm_config_//host/:_authToken, an exported function) and cannot
  # unset it, so a run that has one starts again without it.
  if python3 -I -c 'import os, re, sys; sys.exit(all(re.fullmatch("[A-Za-z_][A-Za-z0-9_]*", n) for n in os.environ))'; then
    exec python3 -I -c 'import os, re, sys
os.execve(sys.argv[1], sys.argv[1:], {n: v for n, v in os.environ.items() if re.fullmatch("[A-Za-z_][A-Za-z0-9_]*", n)})' \
      "$BASH" "./$(basename "$0")" "$@"
  fi
  # No variable of its own: the caller could have exported one of that name.
  set -- $(compgen -e)
  while [ $# -gt 0 ]; do
    case $1 in
      PATH|HOME|USER|LOGNAME|SHELL|PWD|TERM|TZ|LANG|LC_*) ;;               # who and where the run is
      TMPDIR) ;;                                                          # scratch; macOS gives each user their own
      XDG_RUNTIME_DIR|DBUS_SESSION_BUS_ADDRESS) ;;                        # podman's run root, the user's systemd
      XDG_CACHE_HOME|GOCACHE|GOPATH|GOMODCACHE|GOFLAGS|GOMAXPROCS|GOTOOLCHAIN|BUN_INSTALL_CACHE_DIR) ;;   # build caches and limits
      CARGO_HOME|CARGO_TARGET_DIR|CARGO_BUILD_JOBS|RUSTUP_HOME) ;;
      SMOKE_*|MODE|TARGETS|PORT|AB_RELEASE|BUILD_STARTED|BUILD_FINISHED) ;;   # smoke's own, and what a driver tells its shards
      AGENT_BUS_*) ;;
      # These choose the code a check tests. Dropped without a word, the run would go green on the other code.
      MUTANT|AB_*_CLIENT_PATH|AB_FACE_PROGRAM)
        echo "smoke: $1 does not reach a check from here; run the check's own script directly with it, or unset it" >&2; exit 2 ;;
      *) unset "$1" 2>/dev/null || export -n "$1" ;;                       # a readonly one can only be kept from the checks
    esac
    shift
  done
}
smoke_options() {
  # A driver stamps only its immediate shard launch. Consume that stamp here:
  # commands started by the shard must obtain their own lock check.
  local child_shard=${SMOKE_CHILD_SHARD:-} child_plan=${SMOKE_CHILD_PLAN:-}
  unset SMOKE_CHILD_SHARD SMOKE_CHILD_PLAN
  SMOKE_DRIVER_CHILD=0
  MODE=${MODE:-fast}; TARGETS=${TARGETS:-}; SHARD=""
  while [ $# -gt 0 ]; do
    case $1 in
      --fast) MODE=fast; TARGETS="" ;;
      --normal|--slow)
        MODE=${1#--}; TARGETS=""
        if [ $# -gt 1 ] && [[ $2 != --* ]]; then TARGETS=$2; shift; fi ;;
      --shard) SHARD=${2:-}; shift ;;
      *) echo "usage: smoke.sh [--fast | --normal [A,F] | --slow [L|all]] [--shard NAME]" >&2; return 2 ;;
    esac
    shift
  done
  if [ -n "$SHARD" ] && [ "$child_shard" = "$SHARD" ] &&
      [ -n "$child_plan" ] && [ "$child_plan" = "${SMOKE_PLAN:-}" ] && [ -f "$child_plan" ]; then
    SMOKE_DRIVER_CHILD=1
  fi
}

# The caller's bus identity is checked before smoke.sh clears its session.
# Only marked children of a checked driver may reuse its lock check.
# A fast run needs the lock only when it starts whole agent suites: it says so with "whole".
smoke_require_gate_lock() {
  [ "$MODE" = normal ] || [ "$MODE" = slow ] || [ "${1:-}" = whole ] || return 0
  [ "$SMOKE_DRIVER_CHILD" = 0 ] || return 0
  local status caller holders holder
  status=$(timeout 10s agent-bus status) || {
    echo 'smoke-gate: cannot verify caller; no shards started' >&2; return 2;
  }
  caller=$(python3 -c 'import json,sys
try:
 value=json.load(sys.stdin).get("you")
 if not isinstance(value,str) or not value or any(c.isspace() for c in value): raise ValueError()
 print(value)
except (ValueError,TypeError,AttributeError): sys.exit(1)' <<<"$status") || {
    echo 'smoke-gate: invalid caller status; no shards started' >&2; return 2;
  }
  holders=$(timeout 10s agent-bus holders smoke-gate) || {
    echo 'smoke-gate: cannot read holder; no shards started' >&2; return 2;
  }
  holder=$(awk '$1 == "smoke-gate" && $2 == "slow" {print $3}' <<<"$holders")
  if [ "$holder" != "$caller" ]; then
    echo "smoke-gate: $caller must hold slow; holder: ${holder:-none}; no shards started" >&2
    echo "smoke-gate: Whoever holds slow under their session's name runs smoke from that session's shell (do not unset AGENT_BUS_SESSION_FILE). Codex workers: normal and slow runs are the gate's." >&2
    return 2
  fi
}
