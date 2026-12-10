#!/usr/bin/env bash
# T-123: a body naming a sha lands only that head. Throwaway repositories, stub bus and smoke.
# Run: bash .ai-team/tests/gate-sha-test.sh [gate.sh]
#      bash .ai-team/tests/gate-sha-test.sh --mutants   (each mutant must fail its named case; fields split at @)
set -euo pipefail
HERE=$(cd "$(dirname "$0")" && pwd)
TREE=$(cd "$HERE/../.." && pwd)

if [[ ${1:-} == --mutants ]]; then
  src=$HERE/../gate.sh rc=0
  mkdir -p "$TREE/tmp"; m=$(mktemp -d "$TREE/tmp/gate-sha-mutants.XXXXXX"); trap 'rm -rf "$m"' EXIT
  cp "$HERE/../gate-lock.sh" "$m/"
  while IFS='@' read -r name before after want; do
    [[ $(grep -cF -- "$before" "$src") == 1 ]] || { echo "$name: expected one mutation site"; rc=1; continue; }
    python3 -c 'import sys; s=open(sys.argv[1]).read(); open(sys.argv[2],"w").write(s.replace(sys.argv[3],sys.argv[4]))' \
      "$src" "$m/gate.sh" "$before" "$after"
    bash -n "$m/gate.sh" || { echo "$name: did not parse"; rc=1; continue; }
    out=$(bash "$0" "$m/gate.sh" 2>&1) && st=0 || st=$?
    if ((st == 1)) && grep -q "^  FAIL $want" <<<"$out"; then echo "$name: killed by $(grep -m1 "^  FAIL $want" <<<"$out")"
    else echo "$name: NOT killed (exit $st)"; printf '%s\n' "$out"; rc=1; fi
  done <<'MUTANTS'
moved branch not compared@[[ -z $sha || $head == "$sha"* ]] ||@[[ 1 ]] ||@moved
branch name checked out, not the verified head@g checkout -q --detach "${pin:-$branch}"@g checkout -q --detach "$branch"@race
misplaced sha ignored@((++n > 1)) && [[@((++n > 99)) && [[@third-word
MUTANTS
  exit "$rc"
fi

GATE=${1:-$HERE/../gate.sh}
mkdir -p "$TREE/tmp"
SCRATCH=$(mktemp -d "$TREE/tmp/gate-sha-test.XXXXXX")
trap 'rm -rf "$SCRATCH"' EXIT
mkdir -p "$SCRATCH/bin"
cp "$HERE/fixtures/agent-bus" "$SCRATCH/bin/"
printf '#!/usr/bin/env bash\nexit 0\n' >"$SCRATCH/bin/go"
chmod +x "$SCRATCH/bin/"*
unset AGENT_BUS_SESSION_FILE AGENT_BUS_TOKEN GATE_NOLOCK
while IFS= read -r var; do unset "$var"; done < <(git rev-parse --local-env-vars)
export PATH="$SCRATCH/bin:$PATH" CALLS PLAN GATE_LOCK_BOUND=5 GATE_LOCK_PAUSE=1
export GIT_CONFIG_NOSYSTEM=1 GIT_CONFIG_GLOBAL=/dev/null
[[ $(command -v agent-bus) == "$SCRATCH/bin/agent-bus" ]] || { echo "agent-bus stub is missing from PATH" >&2; exit 2; }
pass=0 fail=0
ok() { if eval "$2"; then echo "  ok   $1"; pass=$((pass+1)); else echo "  FAIL $1: $receipt"; fail=$((fail+1)); fi; }

repo() { # main, branch b with feature.txt, and ref later: b plus later.txt
  R=$SCRATCH/$1
  mkdir -p "$R/src"
  echo base >"$R/base.txt"
  git -C "$R" init -q --template= -b main
  git -C "$R" config user.name gate; git -C "$R" config user.email g@g
  git -C "$R" add -A; git -C "$R" commit -qm base
  git -C "$R" checkout -qb b
  echo feature >"$R/feature.txt"; git -C "$R" add feature.txt; git -C "$R" commit -qm feature
  git -C "$R" checkout -qb later
  echo later >"$R/later.txt"; git -C "$R" add later.txt; git -C "$R" commit -qm later
  git -C "$R" checkout -q main
  CALLS=$R/.bus-calls PLAN=$R/.bus-plan; : >"$CALLS"; echo grant >"$PLAN"
  # Smoke passes; with RACE set, its first run moves main and then the branch, so
  # the gate's second cycle checks out again.
  cat >"$R/stub-smoke.sh" <<STUB
if [ -n "\${RACE:-}" ] && [ ! -e "$R/.raced" ]; then
  : >"$R/.raced"
  git -C "$R" commit -q --allow-empty -m mainmove
  git -C "$R" branch -f b later
fi
echo 'passed 1, failed 0'
STUB
}
gate() {
  local envelope
  envelope=$(jq -nc --arg body "$1" '{from:"#t",body:$body}')
  receipt=$(GATE_REPO=$R GATE_SMOKE="bash $R/stub-smoke.sh" bash "$GATE" <<<"$envelope")
}
on_main() { git -C "$R" cat-file -e "main:$1" 2>/dev/null; }

echo "== named short sha matches the head: lands"
repo short; gate "b $(git -C "$R" rev-parse --short=7 b) T-1"
ok short '[[ $receipt == "gate landed: T-1 b"* ]] && on_main feature.txt'

echo "== named full sha, upper case: lands"
repo full; gate "b $(git -C "$R" rev-parse b | tr a-f A-F) T-1"
ok full '[[ $receipt == "gate landed: T-1 b"* ]] && on_main feature.txt'

echo "== the branch moved after the sha was named: refused before any work"
repo moved; named=$(git -C "$R" rev-parse --short=9 b); git -C "$R" branch -f b later
gate "b $named T-1"
ok moved '[[ $receipt == "gate refused: T-1 b — branch moved: head $(git -C "$R" rev-parse b | cut -c1-12), named $named" ]] && ! on_main feature.txt && [[ ! -d $R/tmp/gate && ! -s $CALLS ]]'

echo "== no sha: today's behaviour, the branch as it is"
repo nosha; git -C "$R" branch -f b later; gate "b T-1"
ok nosha '[[ $receipt == "gate landed: T-1 b"* ]] && on_main later.txt'

echo "== a sha after the second word is refused, never ignored"
repo third-word; gate "b T-1 $(git -C "$R" rev-parse --short b)"
ok third-word '[[ $receipt == "gate refused: T-1 b — a sha goes second: <branch> <sha> <topic>" ]] && ! on_main feature.txt && [[ ! -d $R/tmp/gate && ! -s $CALLS ]]'

echo "== a sha second and another hex word later: refused too"
repo two-shas; gate "b $(git -C "$R" rev-parse --short b) T-1 deadbeef"
ok two-shas '[[ $receipt == *"a sha goes second"* ]] && ! on_main feature.txt'

echo "== the branch moves during the run: the second cycle lands the named head, not the push"
repo race; RACE=1 gate "b $(git -C "$R" rev-parse --short b) T-1"
ok race '[[ $receipt == "gate landed: T-1 b"* && -e $R/.raced ]] && on_main feature.txt && ! on_main later.txt'

echo "passed $pass, failed $fail"
((fail == 0))
