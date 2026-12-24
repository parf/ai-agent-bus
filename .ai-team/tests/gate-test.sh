#!/usr/bin/env bash
# Gate landings in throwaway repositories with a stub bus, smoke and Go.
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
printf '#!/usr/bin/env bash\nprintf "go %%s\\n" "$1" >>"$CALLS"\n' >"$d/bin/go"
chmod +x "$d/bin/"*
unset AGENT_BUS_SESSION_FILE AGENT_BUS_TOKEN GATE_NOLOCK
# GIT_DIR and related overrides would defeat git -C's fixture isolation.
while IFS= read -r var; do unset "$var"; done < <(git rev-parse --local-env-vars)
export PATH="$d/bin:$PATH" GATE_SMOKE='src/smoke.sh --normal'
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
  for s in Plans/subsystems.md src/smoke-map.json src/smoke-select.py src/smoke-fast.py src/smoke-quarantine.py src/check-links.py src/check-markers.py; do
    cp "$tree/$s" "$R/$s"
  done
  # The shared list, cut to what this repository holds: the two checks above, a docs probe
  # that fails a page saying TOO LONG or a bus variable of the gate, and a command that is not for a docs landing.
  jq "${LIST:-.}"' | .fast.go_checks |= map(select(.argv[-1] | IN("check-links.py", "check-markers.py", "probe.sh", "code.sh")))' <<<"$(
    jq '.fast.go_checks += [{argv: ["bash", "code.sh"], docs: false}, {argv: ["bash", "probe.sh"], docs: true}]' "$tree/src/smoke-map.json")" >"$R/src/smoke-map.json"
  echo '! { grep -rn "TOO LONG" ../docs || env | grep "^AGENT_BUS_"; }' >"$R/src/probe.sh"
  echo 'echo "code check" >>"$CALLS"' >"$R/src/code.sh"
  cat >"$R/src/smoke.sh" <<'STUB'
#!/usr/bin/env bash
printf 'smoke %s\n' "$*" >>"$CALLS"
# J231: FAIL_FIRST fails the first run only; MOVE_MAIN commits to main during every run.
if [[ -n ${FAIL_FIRST:-} && ! -e $FAIL_FIRST ]]; then : >"$FAIL_FIRST"; exit 1; fi
if [[ -n ${MOVE_MAIN:-} ]]; then git -C "$MOVE_MAIN" commit -q --allow-empty -m moved; fi
case $1 in
  --normal|--fast) exit 0 ;;
  *) exit 3 ;;
esac
STUB
  chmod +x "$R/src/smoke.sh"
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

smoke_route='smoke (src/smoke.sh --normal)'
expect_docs() { # label: a Markdown-only diff runs the docs commands only, takes no lock, and lands
  [[ $receipt == "gate landed:"*", no bump, docs check "* ]] || bad "$1: $receipt"
  [[ ! -s $CALLS ]] || bad "$1: smoke, Go or the lock ran: $(tr '\n' ' ' <"$CALLS")"
  grep -rqs 'FAST go_checks: bash probe.sh' "$R/tmp/gate-logs" || bad "$1: the docs probe did not run"
  landed || bad "$1: main did not move"
}
expect_smoke() { # label: any other diff runs smoke under the lock, releases it, and lands
  [[ $receipt == "gate landed:"*", no bump, $smoke_route "* ]] || bad "$1: $receipt"
  grep -qx 'smoke --normal' "$CALLS" || bad "$1: smoke did not run"
  grep -q '^lock ' "$CALLS" || bad "$1: smoke ran without the lock"
  grep -q '^release ' "$CALLS" || bad "$1: the gate did not release its own lock"
  landed || bad "$1: main did not move"
}

# T-88: any diff of regular Markdown files, wherever they sit, is the docs route: the docs commands only.
case_repo docs Plans/p.md=p Plans/x/new.md=n CLAUDE.md=c
gate; expect_docs docs
case_repo docs-env Plans/p.md=p
AGENT_BUS_NAME='#gate' AGENT_BUS_FACE=x gate; expect_docs docs-env
n=0
for path in docs/a.md .claude/docs/x.md .claude/skills/example/SKILL.md README.md LICENSE.md x/notes.md \
  src/agents/README.md Plans/subsystems.md; do
  case_repo "md$((++n))" "$path=prose"
  gate; expect_docs "md $path"
done

case_repo docs-link-red 'docs/a.md=[missing](missing.md)'
gate
[[ $receipt == "gate red:"*"docs-only check rc=1"* ]] || bad "docs-link-red: $receipt"
grep -rqs '1 broken link(s)' "$R/tmp/gate-logs" || bad "docs-link-red: check-links did not report the broken link"
landed && bad "docs-link-red: a broken link landed"
[[ ! -s $CALLS ]] || bad "docs-link-red: smoke or the lock ran"

# A page that a marked command refuses does not land, and the receipt says which command and why.
case_repo docs-probe-red 'docs/a.md=TOO LONG'
gate
[[ $receipt == "gate red:"*"docs-only check rc=1"*"docs/a.md:1:TOO LONG"*"FAIL fast command go_checks"* ]] || bad "docs-probe-red: $receipt"
landed && bad "docs-probe-red: a page that a docs command refuses landed"
[[ ! -s $CALLS ]] || bad "docs-probe-red: smoke, the lock or a code check ran"

# A list that marks nothing is no green.
LIST='.fast.go_checks |= map(.docs = false)' case_repo docs-unmarked docs/a.md=p
gate
[[ $receipt == "gate red:"*"no docs command"* ]] || bad "docs-unmarked: $receipt"
landed && bad "docs-unmarked: a branch landed without a check"

# J29: a conflict marker renders as prose, so the docs route also runs check-markers.
case_repo marker CLAUDE.md=c 'Plans/p.md=||||||| parent of 1234567 (x)'
gate
[[ $receipt == "gate red:"*"docs-only check rc=1"* ]] || bad "marker: $receipt"
landed && bad "marker: a conflict marker landed"
grep -rqs 'Plans/p.md' "$R/tmp/gate-logs" || bad "marker: check-markers did not name the file"
[[ ! -s $CALLS ]] || bad "marker: smoke or the lock ran"

move_code_into_docs() {
  git -C "$R" config diff.renames true
  git -C "$R" mv -- "$MOVE_FROM" "$MOVE_TO"
  [[ $(git -C "$R" diff --cached --name-only HEAD --) == "$MOVE_TO" ]] || bad "${R##*/}: rename detection did not hide $MOVE_FROM"
}
add_docs_symlink() { ln -s a.md "$R/docs/link.md"; git -C "$R" add -- docs/link.md; }
add_docs_gitlink() { git -C "$R" update-index --add --cacheinfo "160000,$(git -C "$R" rev-parse HEAD),docs/project.md"; }
remove_docs_page() { git -C "$R" rm -q -- docs/a.md; }
make_docs_page_executable() { chmod +x "$R/docs/a.md"; git -C "$R" update-index --chmod=+x -- docs/a.md; }

# A regular Markdown file removed or made executable is still prose.
for prepare in remove_docs_page make_docs_page_executable; do
  PREPARE=$prepare case_repo "$prepare"
  gate; expect_docs "$prepare"
done

# Anything else takes smoke: code, non-Markdown under docs/, a mix, settings.
for c in "code-only src/x.go=y" "docs-non-markdown docs/settings.json={}" "mixed-docs-code docs/a.md=p src/x.go=y" \
  "mixed-claude .claude/docs/x.md=p src/x.go=y" "claude-settings .claude/settings.json={}"; do
  read -ra args <<<"$c"
  case_repo "${args[@]}"
  gate; expect_smoke "${args[0]}"
done

# The receipt names a wait for the lock apart from the run, green or red, and says nothing when there was none.
[[ $receipt != *'lock wait'* ]] || bad "no-lock-wait: $receipt"
for c in "lock-wait landed --normal" "lock-wait-red red --broken"; do
  read -r label outcome flag <<<"$c"
  case_repo "$label" src/x.go=y
  printf 'busy\ngrant\n' >"$PLAN"
  GATE_LOCK_PAUSE=3 GATE_SMOKE="src/smoke.sh $flag" gate
  [[ $receipt == "gate $outcome:"* && $receipt =~ [\ \(]([0-9]+)s,\ lock\ wait\ ([0-9]+)s ]] \
    && ((BASH_REMATCH[2] >= 3 && BASH_REMATCH[1] < 3)) || bad "$label: $receipt"
done

# Code renamed to a .md path is still code (both sides of the rename count).
for c in 'docs-rename src/x.go docs/x.md' 'docs-rename-python src/x.py docs/renamed.md'; do
  read -r label from to <<<"$c"
  MOVE_FROM=$from MOVE_TO=$to PREPARE=move_code_into_docs case_repo "$label"
  gate; expect_smoke "$label"
done

# A .md path that is not a regular file is not prose.
for c in 'docs-symlink add_docs_symlink' 'docs-gitlink add_docs_gitlink'; do
  read -r label prepare <<<"$c"
  PREPARE=$prepare case_repo "$label"
  gate; expect_smoke "$label"
done

# An empty diff runs nothing and still lands its commit.
case_repo empty Plans/p.md=p
git -C "$R" branch -f b "$(git -C "$R" commit-tree 'main^{tree}' -p main -m change)"
gate
[[ $receipt == "gate landed:"*", no bump, empty diff "* ]] || bad "empty: $receipt"
[[ ! -s $CALLS ]] || bad "empty: something ran for an empty diff: $(tr '\n' ' ' <"$CALLS")"
landed || bad "empty: main did not move"

case_repo wait src/x.go='package y'
printf 'self\nself\ngrant\n' >"$PLAN"
gate
[[ $receipt == "gate landed:"* ]] || bad "wait: $receipt"
[[ $(grep -c '^lock ' "$CALLS") == 3 ]] || bad "wait: $(grep -c '^lock ' "$CALLS") lock calls, want 3"

case_repo held src/x.go='package y'
echo self >"$PLAN"
GATE_LOCK_BOUND=2 gate
[[ $receipt == "gate failed:"*"not granted in 2s: held by smoke-gate slow parf 11m left (another parf session)"* ]] || bad "held: $receipt"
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
[[ $receipt == "gate landed:"*", no bump, $smoke_route "* ]] || bad "plain: $receipt"
[[ $(git -C "$R" show main:src/internal/version/VERSION) == 1.0.40 ]] || bad "plain: VERSION moved"
git -C "$R" diff --quiet main~1 main -- src/internal/version/VERSION CHANGELOG.1.0.md || bad "plain: the landing touched VERSION or the changelog"
case_repo stable src/internal/version/VERSION=1.1.0 'CHANGELOG.1.1.md=## 1.1.0 — x'
BODY='b T-1 stable -- reviewed tree and evidence' gate
[[ $receipt == "gate landed:"*"STABLE 1.1.0"* ]] || bad "stable: $receipt"
[[ $(git -C "$R" log -1 --format=%s main) == "STABLE - passed all tests and reviews" ]] || bad "stable: subject $(git -C "$R" log -1 --format=%s main)"
[[ $(git -C "$R" log -1 --format=%b main) == "reviewed tree and evidence" ]] || bad "stable: the evidence line was lost"

# J117: an agent-pack-only branch, by the normal selection's own answer, runs smoke
# under the lock, skips the Go warm-up, and its receipt says "agents only".
for c in "one|src/agents/slack/slack.ts=x" \
  "two|src/agents/slack/slack.ts=x src/agents/telegram/telegram.ts=x" \
  "shared|src/agents/shared/router.ts=x"; do
  IFS='|' read -r label kvs <<<"$c"
  read -ra changes <<<"$kvs"
  case_repo "agents-$label" "${changes[@]}"
  gate
  [[ $receipt == "gate landed:"*", no bump, $smoke_route, agents only "* ]] || bad "agents-$label: $receipt"
  grep -qx 'smoke --normal' "$CALLS" || bad "agents-$label: the normal gate did not run"
  grep -q '^go ' "$CALLS" && bad "agents-$label: the Go warm-up ran for an agent-only branch"
  grep -q '^lock ' "$CALLS" || bad "agents-$label: the normal gate ran without the lock"
done
case_repo agents-setup src/agents/slack/slack.ts=x src/cmd/agent-bus-setup/package_install.go=x
gate
[[ $receipt == "gate landed:"*", no bump, $smoke_route "* ]] || bad "agents-setup: $receipt"
grep -q '^go test' "$CALLS" || bad "agents-setup: a branch beyond the pack skipped the Go warm-up"
# The answer is the selector's alone: an error, even after the line, or another answer is plain smoke.
for c in "aerr|print('  agent pack only: checks that own no changed path are skipped'); raise SystemExit(1)" \
  "aodd|print('  agent pack only')"; do
  SELECTOR=${c#*|} case_repo "${c%%|*}" src/agents/slack/slack.ts=x
  gate
  [[ $receipt == "gate landed:"*", no bump, $smoke_route "* ]] || bad "${c%%|*}: $receipt"
  grep -q '^go test' "$CALLS" || bad "${c%%|*}: the Go warm-up was skipped without the selector's answer"
done

# J231: the gate's other refusals and receipts. Each leaves main alone.
held() { # label: refused before the lock and the run
  [[ -s $CALLS ]] && bad "$1: the gate ran something: $(tr '\n' ' ' <"$CALLS")"
  [[ $(git -C "$R" log -1 --format=%s main) == base ]] || bad "$1: main moved"
}
case_repo empty-body src/x.go='package y'
BODY=' ' gate
[[ $receipt == "gate refused: empty body; send '<branch> [<sha>] [T-n] [stable -- line]'" ]] || bad "empty-body: $receipt"
held empty-body
case_repo no-branch src/x.go='package y'
BODY='nosuch T-1' gate
[[ $receipt == "gate refused: T-1 nosuch — no local branch 'nosuch'" ]] || bad "no-branch: $receipt"
held no-branch
case_repo conflict src/x.go='package y'
echo 'package z' >"$R/src/x.go"; git -C "$R" commit -qam 'main edits x'
gate
[[ $receipt == "gate red: T-1 b — rebase on main conflicts: src/x.go  — rebase and resend (log "* ]] || bad "conflict: $receipt"
[[ -s $CALLS ]] && bad "conflict: the gate ran something: $(tr '\n' ' ' <"$CALLS")"
[[ $(git -C "$R" log -1 --format=%s main) == 'main edits x' ]] || bad "conflict: main moved"
case_repo nothing src/x.go='package y'
git -C "$R" merge -q --ff-only b
gate
[[ $receipt == "gate refused: T-1 b — nothing to land: b is already in main" ]] || bad "nothing: $receipt"
[[ -s $CALLS ]] && bad "nothing: the gate ran something: $(tr '\n' ' ' <"$CALLS")"
case_repo moving src/x.go='package y'
MOVE_MAIN=$R gate
[[ $receipt == "gate red: T-1 b — main kept moving during two cycles — resend (log "* ]] || bad "moving: $receipt"
[[ $(grep -cx 'smoke --normal' "$CALLS") == 2 ]] || bad "moving: not two cycles: $(tr '\n' ' ' <"$CALLS")"
[[ $(grep -c '^lock ' "$CALLS") == $(grep -c '^release ' "$CALLS") ]] || bad "moving: a lock was kept"
[[ $(git -C "$R" log --format=%s main) == *change* ]] && bad "moving: the branch landed"

# J231: a stable landing is refused before the lock and the run unless the branch is
# one commit raising VERSION to a higher X.Y.0 with its changelog heading.
stable_case() { # label, want, then path=content pairs
  local label=$1 want=$2; shift 2
  case_repo "$label" "$@"
  if [[ -n ${SECOND:-} ]]; then
    git -C "$R" checkout -q b; echo two >"$R/src/two.go"; git -C "$R" add src/two.go
    git -C "$R" commit -qm two; git -C "$R" checkout -q main
  fi
  BODY='b T-1 stable -- reviewed tree and evidence' gate
  [[ $receipt == "gate refused: T-1 b — stable: $want" ]] || bad "$label: $receipt"
  held "$label"
}
stable_case stable-patch "the branch's VERSION is '1.1.1', not X.Y.0" src/internal/version/VERSION=1.1.1 'CHANGELOG.1.1.md=## 1.1.1 — x'
stable_case stable-lower "the branch's VERSION 1.0.0 is not a higher X.Y.0 than main's 1.0.40" src/internal/version/VERSION=1.0.0 'CHANGELOG.1.0.md=## 1.0.0 — x'
stable_case stable-major "the branch's VERSION 0.9.0 is not a higher X.Y.0 than main's 1.0.40" src/internal/version/VERSION=0.9.0 'CHANGELOG.0.9.md=## 0.9.0 — x'
SECOND=1 stable_case stable-two "the branch must be exactly one commit above main" src/internal/version/VERSION=1.1.0 'CHANGELOG.1.1.md=## 1.1.0 — x'
stable_case stable-heading "CHANGELOG.1.1.md has no '## 1.1.0' heading in the branch" src/internal/version/VERSION=1.1.0 'CHANGELOG.1.1.md=## 1.1.01 — x'
case_repo stable-rerun src/internal/version/VERSION=1.1.0 'CHANGELOG.1.1.md=## 1.1.0 — x'
FAIL_FIRST=$d/stable-rerun.failed BODY='b T-1 stable -- reviewed tree and evidence' gate
[[ $receipt == "gate red: T-1 b — stable: green only on the rerun; a release needs a first-run green (log "* ]] || bad "stable-rerun: $receipt"
[[ $(grep -cx 'smoke --normal' "$CALLS") == 2 ]] || bad "stable-rerun: not run twice: $(tr '\n' ' ' <"$CALLS")"
grep -q '^release ' "$CALLS" || bad "stable-rerun: the lock was kept"
[[ $(git -C "$R" log -1 --format=%s main) == base ]] || bad "stable-rerun: main moved"
case_repo stable-noline src/internal/version/VERSION=1.1.0 'CHANGELOG.1.1.md=## 1.1.0 — x'
BODY='b T-1 stable' gate
[[ $receipt == "gate refused: T-1 b — stable needs '-- <reviewed tree and evidence>': the line becomes the commit body" ]] || bad "stable-noline: $receipt"
held stable-noline

# An ff-merge the main checkout refuses over a dirty overlap fails once; it is not main moving.
case_repo dirty src/x.go='package y'
echo 'package dirty' >"$R/src/x.go"
gate
[[ $receipt == "gate failed: T-1 b — ff-merge refused in the main checkout (dirty overlap?) (log "* ]] || bad "dirty: $receipt"
[[ $(grep -cx 'smoke --normal' "$CALLS") == 1 ]] || bad "dirty: not one cycle: $(tr '\n' ' ' <"$CALLS")"
grep -q '^release ' "$CALLS" || bad "dirty: the lock was kept"
[[ $(git -C "$R" log -1 --format=%s main) == base ]] || bad "dirty: main moved"
[[ $(<"$R/src/x.go") == 'package dirty' ]] || bad "dirty: the main checkout's edit was lost"

echo "gate cases complete"
exit "$fail"
