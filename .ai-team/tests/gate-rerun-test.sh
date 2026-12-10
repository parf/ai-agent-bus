#!/usr/bin/env bash
# J120 rerun and quarantine in throwaway repositories with stub smoke and bus.
# Run: bash .ai-team/tests/gate-rerun-test.sh [gate.sh] [--j-ids-only]
set -euo pipefail
HERE=$(cd "$(dirname "$0")" && pwd)
GATE=${1:-$HERE/../gate.sh}
TREE=$(cd "$HERE/../.." && pwd)
mkdir -p "$TREE/tmp"
SCRATCH=$(mktemp -d "$TREE/tmp/gate-rerun-test.XXXXXX")
trap 'rm -rf "$SCRATCH"' EXIT
mkdir -p "$SCRATCH/bin"
cp "$HERE/fixtures/agent-bus" "$SCRATCH/bin/"
printf '#!/usr/bin/env bash\necho "unexpected Go invocation" >&2\nexit 3\n' >"$SCRATCH/bin/go"
chmod +x "$SCRATCH/bin/"*
unset AGENT_BUS_SESSION_FILE AGENT_BUS_TOKEN GATE_NOLOCK
# GIT_DIR and related overrides would defeat git -C's fixture isolation.
while IFS= read -r var; do unset "$var"; done < <(git rev-parse --local-env-vars)
export PATH="$SCRATCH/bin:$PATH" CALLS PLAN
export GATE_LOCK_BOUND=5 GATE_LOCK_PAUSE=1
export GIT_CONFIG_NOSYSTEM=1 GIT_CONFIG_GLOBAL=/dev/null
[[ $(command -v agent-bus) == "$SCRATCH/bin/agent-bus" ]] || { echo "agent-bus stub is missing from PATH" >&2; exit 2; }
pass=0 fail=0
ok() { if eval "$2"; then echo "  ok   $1"; pass=$((pass+1)); else echo "  FAIL $1"; fail=$((fail+1)); fi; }

# The first run's output: a Go test in a ⚠️ package and one in the CLI, a named
# title in a web shard, and a fast failure that names nothing.
FIRST=$'[go_unit]   FAIL go race: exit 1\n[go_unit]     --- FAIL: TestCoreRace (0.10s)\n[go_unit]     FAIL\tgithub.com/parf/ai-agent-bus/internal/core\t1.0s\n[go_unit]     --- FAIL: TestCLIRestart (5.00s)\n[go_unit]     FAIL\tgithub.com/parf/ai-agent-bus/cmd/x\t6.0s\n[web_ts]   FAIL a web title: exit 1\n[agent_slack] FAIL fast command agent_slack (nonzero exit)\npassed 10, failed 4'
RISKY=$'[go_unit]     --- FAIL: TestCoreRace (0.10s)\n[go_unit]     FAIL\tgithub.com/parf/ai-agent-bus/internal/core\t1.0s\npassed 10, failed 1'
SAFE=$'[go_unit]     --- FAIL: TestCLIRestart (0.10s)\n[go_unit]     FAIL\tgithub.com/parf/ai-agent-bus/cmd/x\t1.0s\npassed 10, failed 1'

repo() { # a fresh repository with main and branch feat; the stub smoke plays $@ in turn
  R=$SCRATCH/$1; shift
  mkdir -p "$R"/src/internal/{core,version} "$R"/src/cmd/x "$R"/Plans/issues/2026-11 "$R"/src/agents
  cp "$TREE"/src/smoke-quarantine.py "$TREE"/src/smoke-select.py "$TREE"/src/go.mod "$R"/src/
  cp "$TREE"/Plans/subsystems.md "$R"/Plans/
  echo 1.0.40 >"$R"/src/internal/version/VERSION
  printf '%s\n' 'ok_exit "a web title" "$rc"' >"$R"/src/smoke.sh
  : >"$R"/src/agents/smoke.sh
  printf 'package core\nimport "testing"\nfunc TestCoreRace(t *testing.T) {}\n' >"$R"/src/internal/core/core_test.go
  printf 'package x\nimport "testing"\nfunc TestCLIRestart(t *testing.T) {}\n' >"$R"/src/cmd/x/x_test.go
  printf '# Issues — Nov 1, 2026\n\n## Old\n\n' >"$R"/Plans/issues/2026-11/2026-11-01.md
  [[ -z ${MAIN_J-J130} ]] || printf -- '- ⚪ %s an open item.\n' "${MAIN_J-J130}" >>"$R"/Plans/issues/2026-11/2026-11-01.md
  cat >"$R"/src/smoke-map.json <<'MAP'
{
  "reverse": {},
  "checks": {
    "core_1": {
      "tags": "ABDEH"
    },
    "go_unit": {
      "tags": "ABCDEFGHM"
    },
    "web_ts": {
      "tags": "I"
    },
    "agent_slack": {
      "tags": "L"
    }
  },
  "fast": {}
}
MAP
  git -C "$R" init -q --template= -b main
  git -C "$R" config user.name gate
  git -C "$R" config user.email g@g
  git -C "$R" add -A
  git -C "$R" commit -qm base
  git -C "$R" checkout -qb feat
  echo change >"$R"/feature.txt
  git -C "$R" add feature.txt
  git -C "$R" commit -qm feature
  git -C "$R" checkout -q main
  CALLS=$R/.bus-calls
  PLAN=$R/.bus-plan
  : >"$CALLS"
  echo grant >"$PLAN"
  : >"$R"/.calls
  local i=0
  for run in "$@"; do i=$((i+1)); printf '%s' "$run" >"$R/.run$i"; done
  cat >"$R"/stub-smoke.sh <<'STUB'
n=$(( $(wc -l <"$STUB_R/.calls") + 1 )); echo run >>"$STUB_R/.calls"
f=$STUB_R/.run$n
if [ -s "$f" ]; then cat "$f"; echo; exit 1; fi
echo 'passed 14, failed 0'
STUB
}
gate() { # body: the receipt on stdout
  local envelope
  envelope=$(jq -nc --arg body "$1" '{from:"#t",body:$body}')
  STUB_R=$R GATE_REPO=$R GATE_SMOKE='bash ../../stub-smoke.sh' bash "$GATE" <<<"$envelope"
}
calls() { wc -l <"$R/.calls"; }
qmap() { git -C "$R" show main:src/smoke-map.json | python3 -c 'import json,sys; print(json.dumps(json.load(sys.stdin).get("quarantine")))'; }
issues() { git -C "$R" grep -h -E '^- ⚪ J13[1-4] |\.run1' main -- Plans/issues; }
allocated_j() { git -C "$R" show main:src/smoke-map.json | jq -r '.quarantine.go_unit.TestCLIRestart // "(none)"'; }

allocation_case() {
  local label=$1 main_id=$2 worker_id=$3 want=$4
  local worker_path=${5:-Plans/issues/2026-11/2026-11-02.md} path out got
  MAIN_J='' repo "$label" "$SAFE"
  if [[ -n $main_id ]]; then
    path=Plans/issues/2026-11/2026-11-01.md
    printf -- '- ⚪ %s filed on main.\n' "$main_id" >>"$R/$path"
    git -C "$R" add -- "$path"
    git -C "$R" commit -qm 'File on main'
  fi
  if [[ -n $worker_id ]]; then
    git -C "$R" checkout -qb worker/fix
    mkdir -p "$R/$(dirname "$worker_path")"
    printf -- '- ⚪ %s filed on the worker branch.\n' "$worker_id" >"$R/$worker_path"
    git -C "$R" add -- "$worker_path"
    git -C "$R" commit -qm 'File on worker branch'
    git -C "$R" checkout -q main
  fi
  out=$(gate 'feat T-6')
  got=$(allocated_j)
  ok "$label: expected $want, got $got" '[[ $got == "$want" && $(tail -n 1 <<<"$out") == "gate landed:"* ]]'
}

allocation_grep_failure() {
  local out receipt got base stub=$SCRATCH/bad-git
  MAIN_J='' repo grep-error "$SAFE"
  base=$(git -C "$R" rev-parse main)
  mkdir -p "$stub"
  cat >"$stub/git" <<'STUB'
#!/usr/bin/env bash
if [[ ${1:-} == -C && ${3:-} == grep ]]; then
  echo 'fixture: cannot read the grep tree' >&2
  exit 2
fi
exec "$REAL_GIT" "$@"
STUB
  chmod +x "$stub/git"
  out=$(REAL_GIT=$(command -v git) PATH="$stub:$PATH" gate 'feat T-6')
  receipt=$(tail -n 1 <<<"$out")
  got=$(allocated_j)
  ok "grep-error: expected failed allocation and unchanged main; got $receipt, quarantine $got" \
    '[[ $receipt == "gate failed: T-6 feat — cannot allocate a quarantine J id (exit 2;"* &&
         $(git -C "$R" rev-parse main) == "$base" && $got == "(none)" ]] &&
     grep -Fxq "git grep for quarantine J ids failed (exit 2)" "$R"/tmp/gate-logs/*.log'
}

allocation_cases() {
  echo '== quarantine J IDs follow local branches'
  allocation_case branch-only '' J1 J2
  allocation_case main-only J130 '' J131
  allocation_case branch-higher J99 J102 J103
  allocation_case team-note-only '' J86 J87 .ai-team/worker/checkpoint.md
  allocation_case no-ids '' '' J1
  allocation_grep_failure
}

results() { echo; echo "passed $pass, failed $fail"; [[ $fail == 0 ]]; }
if [[ ${2:-} == --j-ids-only ]]; then
  allocation_cases
  results
  exit
fi

echo "== red then green: names every shard, quarantines the safe tests, files every one, lands"
repo a "$FIRST"
out=$(gate "feat T-1"); echo "$out" | sed 's/^/     | /'
ok "the smoke ran twice" '[ "$(calls)" = 2 ]'
ok "the stub lock was acquired and released once" '[[ $(awk "{print \$1}" "$CALLS" | paste -sd " ") == "lock release" ]]'
ok "the receipt starts with RERUN-GREEN naming each shard" '[[ $(head -n 1 <<<"$out") == "RERUN-GREEN go_unit, web_ts, agent_slack: quarantined 2 with a J-item" ]]'
ok "the ⚠️ test is OPEN as NEEDS LEAD" 'grep -qx "OPEN J131: go_unit / TestCoreRace not quarantined (⚠️ NEEDS LEAD)" <<<"$out"'
ok "the unnamed failure is OPEN as UNNAMED" 'grep -qx "OPEN J134: agent_slack not quarantined (UNNAMED)" <<<"$out"'
ok "exactly two OPEN lines" '[ "$(grep -c "^OPEN " <<<"$out")" = 2 ]'
ok "then the landed text" '[[ $(tail -n 1 <<<"$out") == "gate landed: T-1 feat — main "* ]] && [[ $out != *"green on rerun"* ]]'
ok "main holds the quarantine of the two safe tests only" '[ "$(qmap)" = "{\"go_unit\": {\"TestCLIRestart\": \"J132\"}, \"web_ts\": {\"a web title\": \"J133\"}}" ]'
ok "main is the feature plus one quarantine commit" '[ "$(git -C "$R" log --format=%s main | head -n 2 | paste -sd"|")" = "RERUN-GREEN go_unit, web_ts, agent_slack: quarantined 2 with a J-item|feature" ]'
ok "four J-items filed, J131 to J134" '[ "$(issues | grep -oE "^- ⚪ J[0-9]+" | paste -sd" ")" = "- ⚪ J131 - ⚪ J132 - ⚪ J133 - ⚪ J134" ]'
ok "the first run is kept beside the log and cited" 'compgen -G "$R/tmp/gate-logs/*.run1" >/dev/null && [[ $(issues) == *".run1"* ]]'

echo "== green first: no RERUN-GREEN, nothing filed"
repo b
out=$(gate "feat T-2"); echo "$out" | sed 's/^/     | /'
ok "the smoke ran once" '[ "$(calls)" = 1 ]'
ok "the receipt is the landed text alone" '[ "$(wc -l <<<"$out")" = 1 ] && [[ $out == "gate landed: T-2 feat — main "* ]]'
ok "no RERUN-GREEN or OPEN anywhere" '! grep -qE "RERUN-GREEN|^OPEN " <<<"$out"'
ok "main is the feature alone, map without quarantine" '[ "$(git -C "$R" log -1 --format=%s main)" = feature ] && [ "$(qmap)" = null ]'
ok "no first-run file kept" '! compgen -G "$R/tmp/gate-logs/*.run1" >/dev/null'

echo "== red twice: stays red, nothing lands or is filed"
repo c "$FIRST" "$FIRST"
out=$(gate "feat T-3"); echo "$out" | sed 's/^/     | /'
ok "the smoke ran twice" '[ "$(calls)" = 2 ]'
ok "the receipt is red, twice" '[[ $out == "gate red: T-3 feat — smoke (bash ../../stub-smoke.sh) rc=1 twice"* ]] && ! grep -q RERUN-GREEN <<<"$out"'
ok "main did not move" '[ "$(git -C "$R" log -1 --format=%s main)" = base ]'

echo "== only a ⚠️ test: lands, files the J, skips nothing, says NEEDS LEAD"
repo d "$RISKY"
out=$(gate "feat T-4"); echo "$out" | sed 's/^/     | /'
ok "RERUN-GREEN says nothing quarantined" '[[ $(head -n 1 <<<"$out") == "RERUN-GREEN go_unit: nothing quarantined" ]]'
ok "OPEN NEEDS LEAD" 'grep -qx "OPEN J131: go_unit / TestCoreRace not quarantined (⚠️ NEEDS LEAD)" <<<"$out"'
ok "it landed" '[[ $(tail -n 1 <<<"$out") == "gate landed: T-4 feat"* ]]'
ok "no quarantine on main" '[ "$(qmap)" = null ]'
ok "the J is filed on main" 'grep -q "^- ⚪ J131 .*TestCoreRace" <<<"$(issues)"'

echo "== stable is refused while a quarantine stands"
repo e "$FIRST"
gate "feat T-5" >/dev/null
git -C "$R" checkout -qb rel main
echo 1.1.0 >"$R"/src/internal/version/VERSION
echo '## 1.1.0 — x' >"$R"/CHANGELOG.1.1.md
git -C "$R" add src/internal/version/VERSION CHANGELOG.1.1.md
git -C "$R" commit -qm rel
git -C "$R" checkout -q main
out=$(gate "rel stable -- tree x"); echo "$out" | sed 's/^/     | /'
ok "refused, naming the quarantined tests" '[[ $out == "gate refused: rel rel — stable: src/smoke-map.json still quarantines go_unit/TestCLIRestart web_ts/a web title "* ]]'
ok "the smoke did not run again" '[ "$(calls)" = 2 ]'

allocation_cases
results
