#!/usr/bin/env bash
# Gate landings in throwaway repositories with a stub bus, smoke, Go and guide.
# Run: bash .ai-team/tests/gate-test.sh [directory holding gate.sh and gate-lock.sh]
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
tree=$(cd "$here/../.." && pwd)
scripts=${1:-$here/..}
mkdir -p "$tree/tmp"
d=$(mktemp -d "$tree/tmp/gate-test.XXXXXX")
trap 'rm -rf "$d"' EXIT
mkdir -p "$d/bin" "$d/gate"
cp "$scripts/gate.sh" "$scripts/gate-lock.sh" "$d/gate/"
cp "$here/fixtures/agent-bus" "$d/bin/"
printf '#!/usr/bin/env bash\necho docs-check >>"$CALLS"\nexit "${DOCS_RC:-0}"\n' >"$d/bin/docs-stub"
printf '#!/usr/bin/env bash\necho docs-tests >>"$CALLS"\nexit "${DOCS_TESTS_RC:-0}"\n' >"$d/bin/tests-stub"
printf '#!/usr/bin/env bash\necho docs-page-tests >>"$CALLS"\nexit "${DOCS_PAGE_TESTS_RC:-0}"\n' >"$d/bin/page-tests-stub"
cat >"$d/bin/go" <<'STUB'
#!/usr/bin/env bash
printf 'go %s\n' "$1" >>"$CALLS"
[[ " $* " == *' ./internal/api ./internal/display '* ]] || exit 0
verbose=0
pattern='.'
while (($#)); do
  case $1 in
    -v) verbose=1 ;;
    -run) shift; pattern=$1 ;;
  esac
  shift
done
for name in TestEveryRegisteredRouteHasAContractRow TestEveryStableRoutePathIsInTheClientContract \
  TestProjectHomepages TestNoOldHomepageLiterals; do
  if [[ $name == "${DOCS_GO_RENAMED:-}" ]]; then name+=Renamed; fi
  if ((verbose)) && [[ $name =~ $pattern ]]; then printf '%s\n' "--- PASS: $name (0.00s)"; fi
done
printf 'ok\tinternal/api\nok\tinternal/display\n'
STUB
chmod +x "$d/bin/"*
unset AGENT_BUS_SESSION_FILE AGENT_BUS_TOKEN GATE_NOLOCK
# GIT_DIR and related overrides would defeat git -C's fixture isolation.
while IFS= read -r var; do unset "$var"; done < <(git rev-parse --local-env-vars)
export PATH="$d/bin:$PATH" GATE_SMOKE='src/smoke.sh --normal'
export GATE_DOCS_CHECK="$d/bin/docs-stub" GATE_DOCS_TESTS="$d/bin/tests-stub"
export GATE_DOCS_PAGE_TESTS="$d/bin/page-tests-stub"
export GATE_LOCK_BOUND=5 GATE_LOCK_PAUSE=1
export GIT_CONFIG_NOSYSTEM=1 GIT_CONFIG_GLOBAL=/dev/null
[[ $(command -v agent-bus) == "$d/bin/agent-bus" ]] || { echo "agent-bus stub is missing from PATH" >&2; exit 2; }
fail=0
bad() { echo "FAIL $1"; fail=1; }
case_repo() { # label, then path=content pairs; SELECTOR replaces the selector; PREPARE edits the staged changes
  local label=$1; shift
  R=$d/$label; mkdir -p "$R/src/internal/version" "$R/docs"
  git -C "$R" init -q --template= -b main; git -C "$R" config user.email t@t; git -C "$R" config user.name t
  echo 1.0.40 >"$R/src/internal/version/VERSION"; printf '# c\n\n## 1.0.40 — x\n\nold\n' >"$R/CHANGELOG.1.0.md"
  echo a >"$R/docs/a.md"; echo 'package x' >"$R/src/x.go"; mkdir -p "$R/Plans" "$R/src/agents"
  echo 'value = 1' >"$R/src/x.py"
  local s
  for s in Plans/subsystems.md src/smoke-map.json src/smoke-select.py src/smoke-quarantine.py src/check-links.py src/check-markers.py; do
    cp "$tree/$s" "$R/$s"
  done
  cat >"$R/src/smoke.sh" <<'STUB'
#!/usr/bin/env bash
printf 'smoke %s\n' "$*" >>"$CALLS"
case $1 in
  --normal|--fast) exit 0 ;;
  *) exit 3 ;;
esac
STUB
  chmod +x "$R/src/smoke.sh"
  mkdir -p "$R/src/acceptance/agent-guide"
  cat >"$R/src/acceptance/agent-guide/guide.sh" <<'STUB'
printf 'guide %s\n' "$1" >>"$CALLS"
printf '%s\n' "${DOCS_GUIDE_SUMMARY:-passed 20, failed 0, skipped 0}"
STUB
  [[ -z ${SELECTOR:-} ]] || printf '%s\n' "$SELECTOR" >"$R/src/smoke-select.py"
  git -C "$R" add -A; git -C "$R" commit -qm base
  git -C "$R" checkout -qb b
  local kv; for kv in "$@"; do mkdir -p "$R/$(dirname "${kv%%=*}")"; echo "${kv#*=}" >"$R/${kv%%=*}"; done
  git -C "$R" add -A
  if [[ -n ${PREPARE:-} ]]; then "$PREPARE"; fi
  git -C "$R" commit -qm change; git -C "$R" checkout -q main
  CALLS=$d/$label.calls PLAN=$d/$label.plan; : >"$CALLS"; echo grant >"$PLAN"; export CALLS PLAN
}
gate() {
  local envelope
  envelope=$(jq -nc --arg body "${BODY:-b T-1}" '{from:"#t",body:$body}')
  receipt=$(GATE_REPO=$R bash "$d/gate/gate.sh" <<<"$envelope")
}
landed() { [[ $(git -C "$R" log -1 --format=%s main) == change ]]; }

case_repo docs Plans/p.md=p Plans/x/new.md=n CLAUDE.md=c
gate
[[ $receipt == "gate landed:"*"docs check"* ]] || bad "docs: $receipt"
grep -qx docs-check "$CALLS" || bad "docs: the docs check did not run"
grep -qx docs-tests "$CALLS" || bad "docs: the docs tests did not run"
grep -q '^smoke ' "$CALLS" && bad "docs: smoke ran for a docs-only branch"
grep -q '^lock ' "$CALLS" && bad "docs: a docs-only branch took the lock"
landed || bad "docs: main did not move"

for path in .claude/docs/x.md .claude/skills/example/SKILL.md; do
  case_repo "${path##*/}" "$path=prose"
  gate
  [[ $receipt == "gate landed:"*", docs check "* ]] || bad "claude-docs: $path: $receipt"
  [[ $(cat "$CALLS") == $'docs-check\ndocs-tests' ]] || bad "claude-docs: $path did not use only the docs checks"
  landed || bad "claude-docs: $path did not land"
done

# User docs use the link and marker check and the docs tests.
docs_page_calls=$'docs-check\ndocs-tests\ndocs-page-tests'
for path in docs/a.md docs/00-overview.md docs/09-daemon-api.md; do
  case_repo "${path##*/}" "$path=prose"
  gate
  [[ $receipt == "gate landed:"*", docs check "* ]] || bad "docs-pages: $path: $receipt"
  [[ $(cat "$CALLS") == "$docs_page_calls" ]] || bad "docs-pages: $path did not run the docs checks in order; got $(tr '\n' ' ' <"$CALLS")"
  landed || bad "docs-pages: $path did not land"
done

case_repo docs-link-red 'docs/a.md=[missing](missing.md)'
GATE_DOCS_CHECK='python3 -B src/check-links.py && python3 -B src/check-markers.py' gate
[[ $receipt == "gate red:"*"docs-only check rc=1"* ]] || bad "docs-link-red: $receipt"
grep -rqs '1 broken link(s)' "$R/tmp/gate-logs" || bad "docs-link-red: check-links did not report the broken link"
landed && bad "docs-link-red: a broken link landed"
[[ ! -s $CALLS ]] || bad "docs-link-red: extra checks or lock calls ran"

case_repo docs-tests-red docs/a.md=prose
DOCS_TESTS_RC=2 gate
[[ $receipt == "gate red:"*"docs-only check rc=2"* ]] || bad "docs-tests-red: $receipt"
[[ $(cat "$CALLS") == $'docs-check\ndocs-tests' ]] || bad "docs-tests-red: both docs checks must run in order"
landed && bad "docs-tests-red: failing docs tests landed"

case_repo docs-page-tests-red docs/a.md=prose
DOCS_PAGE_TESTS_RC=3 gate
[[ $receipt == "gate red:"*"docs-only check rc=3"* ]] || bad "docs-page-tests-red: $receipt"
[[ $(cat "$CALLS") == "$docs_page_calls" ]] || bad "docs-page-tests-red: the docs checks ran out of order"
landed && bad "docs-page-tests-red: failing docs page tests landed"

# Use the default page-test commands against stubs that can report a successful
# process exit with a missing Go name or empty guide run.
unset GATE_DOCS_PAGE_TESTS
case_repo docs-contracts-present docs/a.md=p
gate
[[ $receipt == "gate landed:"*", docs check "* ]] || bad "docs-contracts-present: $receipt"
[[ $(cat "$CALLS") == $'docs-check\ndocs-tests\ngo test\nguide fast' ]] || bad "docs-contracts-present: the docs checks did not run in order"

case_repo docs-go-renamed docs/a.md=p
DOCS_GO_RENAMED=TestEveryRegisteredRouteHasAContractRow gate
[[ $receipt == "gate red:"*"docs page Go test did not report PASS: TestEveryRegisteredRouteHasAContractRow"* ]] || bad "docs-go-renamed: the missing Go test did not refuse landing: $receipt"
landed && bad "docs-go-renamed: main advanced with a missing test"
[[ $(cat "$CALLS") == $'docs-check\ndocs-tests\ngo test' ]] || bad "docs-go-renamed: the guide ran after a missing Go test"

case_repo docs-guide-empty docs/a.md=p
DOCS_GUIDE_SUMMARY='passed 0, failed 0, skipped 3' gate
[[ $receipt == "gate red:"*"docs page agent guide reported no passing checks"* ]] || bad "docs-guide-empty: the empty guide run did not refuse landing: $receipt"
landed && bad "docs-guide-empty: main advanced after an empty guide run"
export GATE_DOCS_PAGE_TESTS="$d/bin/page-tests-stub"

case_repo mixed-docs-plans docs/00-overview.md=p Plans/p.md=p
gate
[[ $receipt == "gate landed:"*", docs check "* ]] || bad "mixed-docs-plans: $receipt"
[[ $(cat "$CALLS") == "$docs_page_calls" ]] || bad "mixed-docs-plans: the mixed prose branch did not use the docs checks"

move_code_into_docs() {
  git -C "$R" config diff.renames true
  git -C "$R" mv -- "$MOVE_FROM" "$MOVE_TO"
  [[ $(git -C "$R" diff --cached --name-only HEAD --) == "$MOVE_TO" ]] || bad "${R##*/}: rename detection did not hide $MOVE_FROM"
}
add_docs_symlink() {
  ln -s a.md "$R/docs/link.md"
  git -C "$R" add -- docs/link.md
}
add_docs_gitlink() {
  git -C "$R" update-index --add --cacheinfo "160000,$(git -C "$R" rev-parse HEAD),docs/project.md"
}
remove_docs_page() { git -C "$R" rm -q -- docs/a.md; }
make_docs_page_executable() {
  chmod +x "$R/docs/a.md"
  git -C "$R" update-index --chmod=+x -- docs/a.md
}

for prepare in remove_docs_page make_docs_page_executable; do
  PREPARE=$prepare case_repo "$prepare"
  gate
  [[ $receipt == "gate landed:"*", docs check "* ]] || bad "$prepare: $receipt"
  [[ $(cat "$CALLS") == "$docs_page_calls" ]] || bad "$prepare: changed a regular doc outside the docs route"
done

# Shared selector inputs and files outside the docs-only class take normal.
for c in "code src/x.go=y" "table Plans/subsystems.md=t" "readme README.md=r" \
  "license LICENSE.md=l" "deep x/notes.md=n" "claude-settings .claude/settings.json={}" \
  "claude-writing .claude/docs/WRITING.md=w"; do
  read -r label kv <<<"$c"
  case_repo "$label" Plans/p.md=p $kv
  gate
  [[ $receipt == "gate landed:"*"normal"* ]] || bad "$label: $receipt"
  grep -qx 'smoke --normal' "$CALLS" || bad "$label: $kv did not force the normal gate"
  grep -qx docs-check "$CALLS" && bad "$label: the docs check stood in for normal"
  grep -q '^release ' "$CALLS" || bad "$label: the gate did not release its own lock"
done

expect_normal_route() {
  local label=$1
  [[ $receipt == "gate landed:"*", normal "* ]] || bad "$label: $receipt"
  grep -qx 'smoke --normal' "$CALLS" || bad "$label: the normal gate did not run"
  if grep -qx docs-check "$CALLS"; then bad "$label: the docs check stood in for normal"; fi
}

for c in 'code-only src/x.go=y' 'mixed-docs-code docs/a.md=p src/x.go=y' \
  'docs-non-markdown docs/settings.json={}' 'mixed-docs-subsystems docs/a.md=p Plans/subsystems.md=t' \
  'mixed-docs-readme docs/a.md=p README.md=r'; do
  read -ra args <<<"$c"
  case_repo "${args[@]}"
  gate
  expect_normal_route "${args[0]}"
done

SELECTOR='raise SystemExit(3)' case_repo mixed-docs-selerr docs/a.md=p Plans/p.md=p
gate
expect_normal_route mixed-docs-selerr

# Give the same mixed diff to both selector stubs. They reject a docs/ path
# in the query and leave CALLS to the gate's actual test commands.
mixed_selector_stub() {
  cat <<PY
from pathlib import Path

ROOT = Path.cwd()

def plan(root, mode, *, paths):
    assert mode == 'fast' and paths == ['Plans/subsystems.md'], (mode, paths)
    return {'fallback': '$1', 'checks': {'go_unit': 'fast'}}
PY
}
SELECTOR=$(mixed_selector_stub '') case_repo mixed-docs-selected docs/a.md=p Plans/subsystems.md=t
gate
expect_normal_route mixed-docs-selected
SELECTOR=$(mixed_selector_stub 'no executable checks for changed paths: all fast') case_repo mixed-docs-fallback docs/a.md=p Plans/subsystems.md=t
gate
[[ $receipt == "gate landed:"*", docs check "* ]] || bad "mixed-docs-fallback: $receipt"
[[ $(cat "$CALLS") == "$docs_page_calls" ]] || bad "mixed-docs-fallback: the selector fallback did not allow the docs route"

for c in 'docs-rename src/x.go docs/x.md' 'docs-rename-python src/x.py docs/renamed.md'; do
  read -r label from to <<<"$c"
  MOVE_FROM=$from MOVE_TO=$to PREPARE=move_code_into_docs case_repo "$label"
  gate
  expect_normal_route "$label"
done

for c in 'docs-symlink add_docs_symlink' 'docs-gitlink add_docs_gitlink'; do
  read -r label prepare <<<"$c"
  PREPARE=$prepare case_repo "$label"
  gate
  expect_normal_route "$label"
done

case_repo mixed-claude .claude/docs/x.md=p 'src/x.go=package y'
gate
[[ $receipt == "gate landed:"*", normal "* ]] || bad "mixed-claude: $receipt"
grep -qx 'smoke --normal' "$CALLS" || bad "mixed-claude: smoke normal did not run"

case_repo srcmd src/agents/README.md=r
gate
[[ $receipt == "gate landed:"*", agents only ("* ]] || bad "srcmd: $receipt"
grep -qx 'smoke --normal' "$CALLS" || bad "srcmd: smoke normal did not run for pack Markdown"

case_repo red Plans/p.md=p
DOCS_RC=1 gate
[[ $receipt == "gate red:"*"docs-only check rc=1"* ]] || bad "red: $receipt"
landed && bad "red: a red docs check landed"
grep -qx docs-tests "$CALLS" && bad "red: the docs tests ran after a red docs check"

# The selector fails closed: an error, or an answer without the no-checks line, runs normal.
# selcrash prints the docs-only line and then fails: the exit status alone must force normal.
for c in "selerr|import sys; sys.exit(3)" "selodd|print('SELECTION LANDING RUN')" \
  "selcrash|print('  fallback: no executable checks for changed paths: all fast'); raise SystemExit(1)"; do
  SELECTOR=${c#*|} case_repo "${c%%|*}" Plans/p.md=p
  gate
  [[ $receipt == "gate landed:"*"normal"* ]] || bad "${c%%|*}: $receipt"
  grep -qx 'smoke --normal' "$CALLS" || bad "${c%%|*}: a selector that said nothing usable did not force normal"
  grep -qx docs-check "$CALLS" && bad "${c%%|*}: the docs check stood in for normal"
done

# The shape rule stands on its own even if the selector always answers docs-only.
n=0
for kv in LICENSE.md=l src/agents/README.md=r x/notes.md=n; do
  SELECTOR="print('  fallback: no executable checks for changed paths: all fast')" case_repo selyes$((++n)) Plans/p.md=p "$kv"
  gate
  [[ $receipt == "gate landed:"*"normal"* ]] || bad "selyes $kv: $receipt"
  grep -qx docs-check "$CALLS" && bad "selyes $kv: the docs check stood in for normal"
done
SELECTOR="print('  fallback: no executable checks for changed paths: all fast')" case_repo selyes-page docs/a.md=p
gate
[[ $(cat "$CALLS") == "$docs_page_calls" ]] || bad "docs-pages: the docs checks changed when the selector said docs-only"
SELECTOR="print('  fallback: no executable checks for changed paths: all fast')" case_repo selyesok Plans/p.md=p
gate
[[ $receipt == "gate landed:"*", docs check "* ]] || bad "selyesok: the stub selector did not reach the docs path: $receipt"
[[ $(cat "$CALLS") == $'docs-check\ndocs-tests' ]] || bad "selyesok: Plans-only did not keep both docs checks"

# The real docs check (check-links and check-markers): a plan line that is a conflict
# marker (J29) is refused; the same branch without it lands.
case_repo marker CLAUDE.md=c 'Plans/p.md=||||||| parent of 1234567 (x)'
GATE_DOCS_CHECK='' gate
[[ $receipt == "gate red:"*"docs-only check rc=1"* ]] || bad "marker: $receipt"
landed && bad "marker: a conflict marker landed"
grep -rqs 'Plans/p.md' "$R/tmp/gate-logs" || bad "marker: check-markers did not name the file"
grep -qx docs-tests "$CALLS" && bad "marker: the docs tests ran after a red docs check"
case_repo clean CLAUDE.md=c 'Plans/p.md=a plain line'
GATE_DOCS_CHECK='' gate
[[ $receipt == "gate landed:"*"docs check"* ]] || bad "clean: $receipt"
grep -qx docs-tests "$CALLS" || bad "clean: the docs tests did not run"
grep -q '^lock ' "$CALLS" && bad "clean: a docs-only branch took the lock"

case_repo wait src/x.go='package y'
printf 'self\nself\ngrant\n' >"$PLAN"
gate
[[ $receipt == "gate landed:"* ]] || bad "wait: $receipt"
[[ $(grep -c '^lock ' "$CALLS") == 3 ]] || bad "wait: $(grep -c '^lock ' "$CALLS") lock calls, want 3"

case_repo held src/x.go='package y'
echo self >"$PLAN"
GATE_LOCK_BOUND=2 gate
[[ $receipt == "gate failed:"*"not granted in 2s: held by smoke-gate@parf.us slow parf 11m left (another parf session)"* ]] || bad "held: $receipt"
grep -q '^smoke ' "$CALLS" && bad "held: normal smoke ran without the lock"
grep -q '^release ' "$CALLS" && bad "held: the gate released a hold it never took"

case_repo acl src/x.go='package y'
echo acl >"$PLAN"
gate
[[ $receipt == "gate failed:"*"lock refused:"*'"kind":"acl"'* ]] || bad "acl: $receipt"
[[ $(grep -c '^lock ' "$CALLS") == 1 ]] || bad "acl: a non-busy refusal was retried"

# T-44: a landing never bumps (TD6). "bump" and a "-- line" without stable are refused
# before the rebase, the lock and the run; a landing leaves VERSION and the changelog alone.
for c in "bump|b T-1 bump|bump is retired: #ab-ceo bumps at deploy" "line|b T-1 -- a changelog line|'-- line' goes only with stable: the changelog is written at deploy"; do
  IFS='|' read -r label body want <<<"$c"
  case_repo "$label" src/x.go='package y'
  BODY=$body gate
  [[ $receipt == "gate refused: T-1 b — $want" ]] || bad "$label: $receipt"
  landed && bad "$label: a refused body landed"
  [[ -d $R/tmp/gate ]] && bad "$label: the gate created its worktree for a refused body"
  [[ -s $CALLS ]] && bad "$label: the gate ran something: $(tr '\n' ' ' <"$CALLS")"
done
case_repo plain src/x.go='package y'
gate
[[ $receipt == "gate landed:"*", no bump, normal"* ]] || bad "plain: $receipt"
[[ $(git -C "$R" show main:src/internal/version/VERSION) == 1.0.40 ]] || bad "plain: VERSION moved"
git -C "$R" diff --quiet main~1 main -- src/internal/version/VERSION CHANGELOG.1.0.md || bad "plain: the landing touched VERSION or the changelog"
case_repo stable src/internal/version/VERSION=1.1.0 'CHANGELOG.1.1.md=## 1.1.0 — x'
BODY='b T-1 stable -- reviewed tree and evidence' gate
[[ $receipt == "gate landed:"*"STABLE 1.1.0"* ]] || bad "stable: $receipt"
[[ $(git -C "$R" log -1 --format=%s main) == "STABLE - passed all tests and reviews" ]] || bad "stable: subject $(git -C "$R" log -1 --format=%s main)"
[[ $(git -C "$R" log -1 --format=%b main) == "reviewed tree and evidence" ]] || bad "stable: the evidence line was lost"

# J117: an agent-pack-only branch lands on the normal gate, whose selection runs only the
# owning checks and the pack contract; the gate skips the Go warm-up and names those checks.
for c in "one|agent_pack agent_slack|src/agents/slack/slack.ts=x" \
  "two|agent_pack agent_slack agent_telegram|src/agents/slack/slack.ts=x src/agents/telegram/telegram.ts=x" \
  "shared|agent_discord agent_pack agent_slack agent_telegram|src/agents/shared/router.ts=x"; do
  IFS='|' read -r label want kvs <<<"$c"
  read -ra changes <<<"$kvs"
  case_repo "agents-$label" "${changes[@]}"
  gate
  [[ $receipt == "gate landed:"*", no bump, agents only ($want) "* ]] || bad "agents-$label: $receipt"
  grep -qx 'smoke --normal' "$CALLS" || bad "agents-$label: the normal gate did not run"
  grep -q '^go ' "$CALLS" && bad "agents-$label: the Go warm-up ran for an agent-only branch"
  grep -q '^lock ' "$CALLS" || bad "agents-$label: the normal gate ran without the lock"
done
case_repo agents-setup src/agents/slack/slack.ts=x src/cmd/agent-bus-setup/package_install.go=x
gate
[[ $receipt == "gate landed:"*", no bump, normal "* ]] || bad "agents-setup: $receipt"
grep -q '^go test' "$CALLS" || bad "agents-setup: a branch beyond the pack skipped the Go warm-up"
# The answer is the selector's alone: an error, even after the line, or another answer is plain normal.
for c in "aerr|print('  agent pack only: checks that own no changed path are skipped'); raise SystemExit(1)" \
  "aodd|print('  agent pack only')"; do
  SELECTOR=${c#*|} case_repo "${c%%|*}" src/agents/slack/slack.ts=x
  gate
  [[ $receipt == "gate landed:"*", no bump, normal "* ]] || bad "${c%%|*}: $receipt"
  grep -q '^go test' "$CALLS" || bad "${c%%|*}: the Go warm-up was skipped without the selector's answer"
done

echo "gate cases complete"
exit "$fail"
