#!/bin/bash
set -eu
cd "$(dirname "$0")"
source ./smoke-options.sh
check() {
  local label=$1 want=$2; shift 2
  local got
  got=$(unset MODE TARGETS; smoke_options "$@"; echo "$MODE:$TARGETS:$SHARD")
  [ "$got" = "$want" ] || { echo "$label: $got, want $want"; exit 1; }
}
check default-fast fast::
check fast-alias fast:: --fast
check normal-changed normal:: --normal
check normal-override normal:A,F: --normal A,F
check slow-override slow:L: --slow L
check release slow:all: --slow all
check normal-shard normal::go_checks --normal --shard go_checks
[ "$(MODE=normal TARGETS=A; smoke_options --shard core; echo "$MODE:$TARGETS:$SHARD")" = normal:A:core ]
for flag in --heavy --all --unknown; do
  rc=0; smoke_options "$flag" >/dev/null 2>&1 || rc=$?
  [ "$rc" = 2 ] || { echo "$flag accepted: $rc"; exit 1; }
done
echo 'normal, fast, slow, inherited shard modes and removed flags: green'

# Run the actual driver up to port allocation in a disposable source tree.
# A port marker proves refusal happened before selection, a build or a shard.
mkdir -p ../tmp
d=$(mktemp -d "$(cd .. && pwd)/tmp/smoke-lock-test.XXXXXX")
trap 'rm -rf "$d"' EXIT
mkdir -p "$d/src/clients" "$d/src/agents" "$d/bin"
cp ./smoke.sh ./smoke-options.sh "$d/src/"
unset SMOKE_PLAN   # inside a smoke run this is that run's plan; every case here selects its own
printf '%s\n' 'echo reached-port >>"$SMOKE_PROBE_MARKER"; exit 77' >"$d/src/smoke-port.sh"
cat >"$d/src/smoke-select.py" <<'SELECT'
import os,pathlib,re,sys
out=pathlib.Path(sys.argv[sys.argv.index('--out')+1])
source=pathlib.Path('smoke.sh').read_text()
names=re.search(r'SHARDS=\((.*?)\)',source,re.S)[1].split()
out.write_text(''.join(f'{n}\t'+('normal' if n in ('go_checks','go_unit','go_release','agent_linear','readers','ttl') else 'skip')+'\n' for n in names+[f'core_{i}' for i in range(1,11)])
               +(f'@whole\t{os.environ["SMOKE_PROBE_WHOLE"]}\n' if os.environ.get('SMOKE_PROBE_WHOLE') else ''))
SELECT
cat >"$d/bin/agent-bus" <<'STUB'
#!/bin/bash
case $1 in
  status)
    [ "${SMOKE_PROBE_STATUS_ERROR:-0}" = 0 ] || exit 1
    [ "${SMOKE_PROBE_BAD_JSON:-0}" = 0 ] || { echo broken; exit; }
    printf '{"you":"%s"}\n' "${AGENT_BUS_NAME:-parf}" ;;
  holders)
    [ "$*" = "holders smoke-gate" ] || exit 3
    [ "${SMOKE_PROBE_HOLDER_ERROR:-0}" = 0 ] || exit 1
    if [ -n "$SMOKE_PROBE_HOLDER" ]; then echo "smoke-gate slow $SMOKE_PROBE_HOLDER 14m left"; else echo 'smoke-gate holds no locks'; fi ;;
  token) echo fixture-token ;;
  *) exit 3 ;;
esac
STUB
chmod +x "$d/bin/agent-bus"
export PATH="$d/bin:$PATH" SMOKE_PROBE_MARKER="$d/marker" AGENT_BUS_NAME='#worker@test'
export SMOKE_PROBE_HOLDER='' SMOKE_PROBE_STATUS_ERROR=0 SMOKE_PROBE_HOLDER_ERROR=0 SMOKE_PROBE_BAD_JSON=0
export SMOKE_CPU_PERCENT=0   # the probes below start no systemd scope each; the CPU cap has its own checks at the end
(
  unset AB_RELEASE MODE TARGETS
  # The only code available beyond the guard is this sentinel. Even a
  # missing guard cannot reach a real port reservation, build or shard.
  printf '%s\n' 'echo reached-setup >>"$SMOKE_PROBE_MARKER"; exit 76' >"$d/src/clients/cargo-target.sh"
  release_refusal() {
    local label=$1 rc=0 output
    shift
    output=$(timeout 2s bash "$d/src/smoke.sh" "$@" 2>&1) || rc=$?
    if [ "$rc" != 2 ] || [[ $output != *'normal and slow runs are for releases only; set AB_RELEASE=1'* ]] ||
        [ -e "$SMOKE_PROBE_MARKER" ]; then
      echo "$label: expected release refusal before setup, got rc=$rc: $output"
      exit 1
    fi
  }
  SMOKE_PROBE_HOLDER='#worker@test' release_refusal no-release-normal --normal
  SMOKE_PROBE_HOLDER='#worker@test' release_refusal no-release-subsystems --normal A,F
  SMOKE_PROBE_HOLDER='#worker@test' release_refusal no-release-slow --slow all
  AB_RELEASE=0 SMOKE_PROBE_HOLDER='#worker@test' release_refusal non-release-normal --normal
  MODE=normal SMOKE_PROBE_HOLDER='#worker@test' release_refusal no-release-inherited-driver
)
: >"$d/src/clients/cargo-target.sh"
echo 'normal, slow and inherited driver modes require AB_RELEASE=1 before setup: green'

probe() {
  local label=$1 want=$2; shift 2
  rm -f "$SMOKE_PROBE_MARKER"
  local rc=0 output
  output=$(bash "$d/src/smoke.sh" "$@" 2>&1) || rc=$?
  [ "$rc" = "$want" ] || { echo "$label: accepted or wrong refusal ($rc): $output"; exit 1; }
  if [ "$want" = 2 ]; then
    [ ! -e "$SMOKE_PROBE_MARKER" ] || { echo "$label: work began before refusal"; exit 1; }
    [[ $output == *smoke-gate* ]] || { echo "$label: unnamed refusal: $output"; exit 1; }
  else
    [ -e "$SMOKE_PROBE_MARKER" ] || { echo "$label: allowed run never reached port allocation: $output"; exit 1; }
  fi
  PROBE_OUTPUT=$output
}
(
  unset AB_RELEASE
  SMOKE_PROBE_HOLDER='#worker@test' probe no-release-normal-shard 77 --normal --shard agent_db
  SMOKE_PROBE_HOLDER='#worker@test' probe no-release-slow-shard 77 --slow --shard agent_db
  SMOKE_PROBE_HOLDER='' probe no-lock-normal-shard 2 --normal --shard agent_db
)
echo 'explicit shards skip the release opt-in and still require the slow lock: green'

export AB_RELEASE=1
probe no-lock-normal 2 --normal
[[ $PROBE_OUTPUT == *"A Claude worker: run smoke from your session shell (do not unset AGENT_BUS_SESSION_FILE) after taking the lock under your own name. A Codex worker: normal and slow runs are the gate's."* ]] || { echo 'no-lock-normal: missing actionable session-shell guidance'; exit 1; }
[[ $PROBE_OUTPUT == *'holder: none'* ]]
probe no-lock-slow 2 --slow all
SMOKE_PROBE_HOLDER=parf
probe worker-refuses-parf-holder 2 --normal
[[ $PROBE_OUTPUT == *'holder: parf'* ]]
SMOKE_PROBE_HOLDER='#stranger@test'
probe worker-refuses-other-worker 2 --normal
SMOKE_PROBE_HOLDER='#worker@test'
probe own-lock 77 --normal
AGENT_BUS_NAME=parf SMOKE_PROBE_HOLDER=parf probe gate-identity 77 --normal
AGENT_BUS_NAME=parf SMOKE_PROBE_HOLDER='#worker@test' probe parf-refuses-worker-holder 2 --normal
SMOKE_PROBE_STATUS_ERROR=1 probe status-error 2 --normal
SMOKE_PROBE_BAD_JSON=1 probe bad-status 2 --normal
SMOKE_PROBE_HOLDER_ERROR=1 probe holder-error 2 --normal
SMOKE_PROBE_HOLDER='' probe fast-needs-no-lock 77 --fast
SMOKE_PROBE_WHOLE=agent_speech SMOKE_PROBE_HOLDER='' probe fast-whole-suite-needs-the-lock 2 --fast
SMOKE_PROBE_WHOLE=agent_speech SMOKE_PROBE_HOLDER=parf probe fast-whole-suite-refuses-another-holder 2 --fast
SMOKE_PROBE_WHOLE=agent_speech SMOKE_PROBE_HOLDER='#worker@test' probe fast-whole-suite-own-lock 77 --fast
SMOKE_PROBE_HOLDER='' probe hand-normal-shard 2 --normal --shard agent_db
SMOKE_PROBE_HOLDER='' probe hand-slow-shard 2 --slow --shard agent_db
SMOKE_PROBE_HOLDER='' SMOKE_DRIVER_CHILD=1 probe stale-child-state 2 --normal --shard core
: >"$d/plan"
SMOKE_PROBE_HOLDER='' SMOKE_PLAN="$d/plan" probe plan-alone-is-not-a-child 2 --normal --shard core
SMOKE_PROBE_HOLDER='' SMOKE_CHILD_SHARD=core SMOKE_CHILD_PLAN="$d/plan" SMOKE_PLAN="$d/plan" probe actual-driver-child 77 --normal --shard core
SMOKE_PROBE_HOLDER='' SMOKE_CHILD_SHARD=agent_db SMOKE_CHILD_PLAN="$d/plan" SMOKE_PLAN="$d/plan" probe wrong-shard-marker 2 --normal --shard core
(
  export SMOKE_CHILD_SHARD=core SMOKE_CHILD_PLAN="$d/plan" SMOKE_PLAN="$d/plan"
  smoke_options --normal --shard core
  [ "$SMOKE_DRIVER_CHILD" = 1 ] && [ -z "${SMOKE_CHILD_SHARD+x}${SMOKE_CHILD_PLAN+x}" ] || { echo 'child marker was not consumed'; exit 1; }
  smoke_options --normal --shard core
  [ "$SMOKE_DRIVER_CHILD" = 0 ] || { echo 'a second hand run inherited the child exemption'; exit 1; }
)
echo 'driver and hand-shard lock refusal, gate identity and marked child inheritance: green'
# Exercise the driver's launch with a stub selector, build and shard checks.
# Let Linear go through common setup and dispatch to detect a daemon launch.
: >"$d/src/smoke-gofail.sh"
: >"$d/src/smoke-bun.sh"
cat >"$d/src/smoke-port.sh" <<'PORT'
smoke_port() {
  [ "$1" -le 1000 ] || { echo "smoke: $1 ports do not fit a block of 1000"; return 2; }
  if [ -n "$SHARD" ]; then
    [ -z "${SMOKE_PROBE_HAND:-}" ] || return 0
    [ "$SMOKE_DRIVER_CHILD" = 1 ] || { echo 'driver child lost its marker'; exit 96; }
    printf '%s\t%s\n' "$SHARD" "$PORT" >>"$SMOKE_PROBE_MARKER"
    if [ "$SHARD" != agent_linear ]; then
      if [ -n "${SMOKE_PROBE_ORDER:-}" ]; then echo "start $SHARD" >>"$SMOKE_PROBE_ORDER"; sleep .3; echo "end $SHARD" >>"$SMOKE_PROBE_ORDER"; fi
      echo '1 0 0' >"$SMOKE_OUT/$SHARD.result"
      exit 0
    fi
    return 0
  fi
  PORT=10000
}
PORT
cat >"$d/src/build.sh" <<'BUILD'
#!/bin/bash
cp ../bin/agent-bus ../bin/agent-busd "$1/"
BUILD
cat >"$d/src/agents/smoke.sh" <<'AGENT'
agent_linear() {
  sec "portless Linear"
  echo '  NOT RUN, needs root: a probe'
  echo "  PORT is ${PORT-unset}"
  ok_exit "dispatch portless Linear fixture" 0
}
AGENT
export SMOKE_PROBE_DAEMON_CALLS="$d/daemon.calls"
cat >"$d/bin/agent-busd" <<'DAEMON'
#!/bin/bash
printf '%s\n' "$*" >>"$SMOKE_PROBE_DAEMON_CALLS"
DAEMON
# If a daemon invocation slips through, simulate readiness without a socket.
cat >"$d/bin/curl" <<'CURL'
#!/bin/bash
if [ -s "$SMOKE_PROBE_DAEMON_CALLS" ]; then echo '{}'; fi
CURL
chmod +x "$d/bin/agent-busd" "$d/bin/curl"
: >"$d/src/smoke-quarantine.py"   # an empty quarantine list
rm -f "$SMOKE_PROBE_MARKER"
rc=0
output=$(TMPDIR="$d" SMOKE_PROBE_HOLDER='#worker@test' bash "$d/src/smoke.sh" --normal 2>&1) || rc=$?
[ ! -e "$SMOKE_PROBE_DAEMON_CALLS" ] || { echo "agent_linear invoked a fixture daemon: $(cat "$SMOKE_PROBE_DAEMON_CALLS")"; exit 1; }
[[ $output == *'ok   dispatch portless Linear fixture'* ]] || { echo "agent_linear did not reach its checks: $output"; exit 1; }
[[ $output == *'PORT is unset'* ]] || { echo "a shard without ports was given one: $output"; exit 1; }
expected=$(printf '%s\n' $'agent_linear\t0' $'go_checks\t0' $'go_release\t0' $'go_unit\t0' $'readers\t10000' $'ttl\t10015')
[ "$rc" = 0 ] && [[ $output == *'passed 6, failed 0'* ]] && [ "$(LC_ALL=C sort "$SMOKE_PROBE_MARKER")" = "$expected" ] || {
  echo "actual driver did not pass child markers and port ranges: rc $rc: $output"; exit 1;
}
times=$(printf '%s\n' "$output" | sed -n '/^Go check shards (ms):$/,/^shards by wall-clock/p')
for name in go_checks go_unit go_release; do
  grep -Eq "^[[:space:]]+[0-9]+ $name$" <<<"$times" || { echo "missing split-shard time for $name: $output"; exit 1; }
done
echo 'normal driver fits the default port block, dispatches Linear without invoking a daemon and times each Go shard: green'

# A landing's whole suites start after every other shard has ended, one after another, and what needs root is named.
export SMOKE_PROBE_ORDER="$d/order"
rm -f "$SMOKE_PROBE_MARKER"
rc=0
output=$(TMPDIR="$d" SMOKE_PROBE_WHOLE='go_unit ttl' SMOKE_PROBE_HOLDER='#worker@test' bash "$d/src/smoke.sh" --fast 2>&1) || rc=$?
[ "$rc" = 0 ] && [[ $output == *'passed 6, failed 0'* ]] || { echo "whole suites: rc $rc: $output"; exit 1; }
[ "$(tail -n 4 "$SMOKE_PROBE_ORDER")" = $'start go_unit\nend go_unit\nstart ttl\nend ttl' ] && [ "$(wc -l <"$SMOKE_PROBE_ORDER")" = 10 ] || {
  echo "whole suites did not run alone, after the others: $(cat "$SMOKE_PROBE_ORDER")"; exit 1;
}
[ "$(LC_ALL=C sort "$SMOKE_PROBE_MARKER")" = "$expected" ] || { echo "whole suites changed the port ranges: $(cat "$SMOKE_PROBE_MARKER")"; exit 1; }
[ "$(grep -c '^NOT RUN, needs root: a probe$' <<<"$output")" = 1 ] || { echo "the driver does not name what needs root: $output"; exit 1; }
unset SMOKE_PROBE_ORDER
echo 'print("the fast list of", __import__("sys").argv[1])' >"$d/src/smoke-fast.py"
output=$(TMPDIR="$d" SMOKE_PROBE_HAND=1 SMOKE_PROBE_WHOLE=go_unit SMOKE_PROBE_HOLDER='' bash "$d/src/smoke.sh" --fast --shard go_unit 2>&1) || { echo "hand-run fast shard: $output"; exit 1; }
[[ $output == *'the fast list of go_unit'* ]] || { echo "a hand-run fast shard ran a whole suite without the lock: $output"; exit 1; }
echo 'whole agent suites need the lock, run last and alone, and name what needs root: green'

# What a fast check gets of the caller's environment: one planted variable of each kind, and nothing but the allowed.
cat >"$d/src/smoke-fast.py" <<'SEEN'
import os
print('SEEN', ' '.join(sorted(n for n, v in os.environ.items() if v.startswith('planted') or n.startswith('BASH_FUNC_') or n == 'SHELLOPTS')))
SEEN
planted() { # runs a check for a caller that has these variables; sets output, and seen to those the check got
  local name; local -a env=()
  for name in "$@"; do env+=("$name=planted-$name"); done
  output=$(planted_function() { :; }; export -f planted_function
    env "${env[@]}" SMOKE_PROBE_HAND=1 SMOKE_PROBE_WHOLE=go_unit SMOKE_PROBE_HOLDER='' bash "$d/src/smoke.sh" --fast --shard go_unit 2>&1) || {
    echo "a run with planted variables: $output"; exit 1; }
  seen=$(sed -n 's/^SEEN *//p' <<<"$output")
}
dropped=(CLAUDE_CONFIG_DIR CLAUDECODE CLAUDE_CODE_MESSAGING_TOKEN AGENT_BUS_TOKEN AGENT_BUS_SESSION_FILE AGENT_BUS_ADDR
  HTTP_PROXY HTTPS_PROXY ALL_PROXY NO_PROXY http_proxy https_proxy all_proxy no_proxy
  GIT_DIR GIT_WORK_TREE GIT_INDEX_FILE GIT_SSH_COMMAND XDG_STATE_HOME XDG_CONFIG_HOME SSH_AUTH_SOCK DISPLAY BASH_ENV SHELLOPTS
  NPM_TOKEN NODE_AUTH_TOKEN OPENAI_API_KEY REGISTRY_AUTH_FILE CODEX_HOME AB_ROLE_OWNER B SHARD SELF an_unknown_one
  'npm_config_//registry.example/:_authToken' 'a.b')
kept=(GOPATH LC_PLANTED SMOKE_PLANTED TZ)
planted "${dropped[@]}" "${kept[@]}"
[ "$seen" = "${kept[*]}" ] || { echo "a check got [$seen] of the caller's variables, want [${kept[*]}]"; exit 1; }
for name in MUTANT AB_GO_CLIENT_PATH AB_FACE_PROGRAM; do
  rc=0; output=$(env "$name=planted" SMOKE_PROBE_HOLDER='' bash "$d/src/smoke.sh" --fast 2>&1) || rc=$?
  [ "$rc" = 2 ] && [[ $output == "smoke: $name does not reach a check"* ]] || { echo "$name, which chooses the code under test, was not refused: rc $rc: $output"; exit 1; }
done
# The caller's git settings are gone before the selection asks git what changed.
cp "$d/src/smoke-select.py" "$d/select"
echo 'import os; print("SELECTION SEES", os.environ.get("GIT_DIR"))' >>"$d/src/smoke-select.py"
planted GIT_DIR
[[ $output == *'SELECTION SEES None'* ]] || { echo "the caller's GIT_DIR reached the selection: $output"; exit 1; }
cp "$d/select" "$d/src/smoke-select.py"
echo "a check gets only the allowed ones of the caller's variables: green"

# The real #git and #systemd shards with every command stubbed: a landing starts none as root, a normal run all three.
root_commands() (
  MODE=$1
  source ./agents/smoke.sh
  sec() { :; }; ok_exit() { :; }; normal() { :; }; level() { echo normal; }; client_fixture() { echo fixture; }
  python3() { :; }; sudo() { echo 'AS ROOT'; }; timeout() { [[ " $* " != *' sudo '* ]] || echo 'AS ROOT'; }
  D=$d skipped=0
  { agent_git; agent_systemd; } | grep .
)
output=$(root_commands fast | grep -v '^ *$') || true
[ "$output" = "$(printf '  NOT RUN, needs root: %s\n' 'agents/standalone/git/ssh_check.py agents/standalone/git/check.py' agents/standalone/systemd/check.py)" ] || {
  echo "a landing's root parts: $output"; exit 1;
}
[ "$(root_commands normal | grep -c 'AS ROOT')" = 3 ] || { echo "a normal run lost a root part: $(root_commands normal)"; exit 1; }
echo 'a landing runs nothing as root and names what it left out: green'

# The CPU cap: a capped driver re-runs itself through systemd-run exactly once (children never wrap again), a scope
# that cannot start warns and runs uncapped; unset or SMOKE_CPU_PERCENT=0 says off and does not call it. A stub stands
# in for systemd-run; it records its arguments and runs the command after `--`.
cat >"$d/bin/systemd-run" <<'SD'
#!/bin/bash
echo "$*" >>"$SMOKE_SD_CALLS"
[ -z "${SMOKE_SD_FAIL:-}" ] || { echo 'stub: no user bus' >&2; exit 1; }
while [ $# -gt 0 ] && [ "$1" != -- ]; do shift; done
shift
exec "$@"
SD
chmod +x "$d/bin/systemd-run"
export SMOKE_SD_CALLS="$d/sd.calls"
capped() { # label calls pattern [env...]: every guard a capped gate's driver exports is unset first, then the case sets its own
  local label=$1 calls=$2 pattern=$3; shift 3
  rm -f "$SMOKE_PROBE_MARKER" "$SMOKE_SD_CALLS"; : >"$SMOKE_SD_CALLS"
  local rc=0 output
  output=$(env -u SMOKE_CAPPED -u SMOKE_CAP_MARK -u SMOKE_CHILD_SHARD -u SMOKE_CHILD_PLAN -u SMOKE_DRIVER_CHILD -u SMOKE_PLAN -u SMOKE_CPU_PERCENT -u SMOKE_SD_FAIL "$@" TMPDIR="$d" SMOKE_PROBE_HOLDER='#worker@test' bash "$d/src/smoke.sh" --normal 2>&1) || rc=$?
  [ "$rc" = 0 ] && [[ $output == *'passed 6, failed 0'* ]] || { echo "$label: the run did not pass (rc $rc): $output"; exit 1; }
  [ "$(grep -Ec "^smoke: /proc/loadavg .+; cores $(nproc)$" <<<"$output")" = 1 ] ||
    { echo "$label: expected one load and core-count header"; exit 1; }
  [ "$(wc -l <"$SMOKE_SD_CALLS")" = "$calls" ] || { echo "$label: systemd-run called $(wc -l <"$SMOKE_SD_CALLS") times, want $calls"; exit 1; }
  [[ $output == *$pattern* ]] || { echo "$label: output lacks [$pattern]: $output"; exit 1; }
  CAPPED_OUTPUT=$output
}
capped cap-default-off 0 'CPU cap off'
[ "$(grep -c '^smoke: CPU cap off$' <<<"$CAPPED_OUTPUT")" = 1 ] && [[ $CAPPED_OUTPUT != *WARNING* ]] || {
  echo "cap-default-off: expected one off line and no warning: $CAPPED_OUTPUT"; exit 1;
}
capped cap-wraps-once 1 'CPU capped at' SMOKE_CPU_PERCENT=600
grep -q 'CPUQuota=600%' "$SMOKE_SD_CALLS" || { echo "the scope was not asked for the quota: $(cat "$SMOKE_SD_CALLS")"; exit 1; }
capped cap-fallback-warns 1 'WARNING systemd-run could not start the capped scope' SMOKE_CPU_PERCENT=600 SMOKE_SD_FAIL=1
capped cap-off-says-so 0 'CPU cap off' SMOKE_CPU_PERCENT=0
echo 'the CPU cap defaults off, wraps once when requested and falls back loudly: green'
