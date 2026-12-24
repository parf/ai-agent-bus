#!/usr/bin/env bash
# Test the per-agent changelog entries of .ai-team/deploy-bump.sh (AV.3, T-57) on scratch git repos under tmp/; the live repo is never written.
# Run: bash .ai-team/tests/deploy-bump-av3-test.sh [path of the script under test]   (default .ai-team/deploy-bump.sh)
set -uo pipefail
. "$(dirname "$0")/deploy-bump-fixture.sh"
fails=0
check() { if [[ $2 == "$3" ]]; then echo "ok   $1"; else echo "FAIL $1: got '$2', want '$3'"; fails=$((fails+1)); fi; }
has() { if [[ $2 == *"$3"* ]]; then echo "ok   $1"; else echo "FAIL $1: '$3' not in: $2"; fails=$((fails+1)); fi; }
mkrepo() { # dir: main with agents a, b, standalone/c, each 1.0.0 with a changelog at 1.0.0, then the deploy commit
  local d=$1; rm -rf "$d"; mkdir -p "$d"; cd "$d" || exit 1
  git init -q -b main . || exit 1; git config user.email t@t; git config user.name t; place .
  mkdir -p src/internal/version src/agents/a src/agents/b src/agents/standalone/c src/clients/python/agent_bus
  echo 'cp "$here/x.py" "$here/agent.json" "$here/../../clients/python/agent_bus/"*.py x' >src/agents/a/package.sh
  echo 'cp "$here/x.py" "$here/agent.json" x' >src/agents/b/package.sh; echo 'files=( standalone/c/agent.json standalone/c/x.py )' >src/agents/package.sh; echo "c=1" >src/clients/python/agent_bus/client.py
  echo 1.0.4 >src/internal/version/VERSION; echo 1.0.0 >src/agents/VERSION
  printf '# Changes\n\n## 1.0.4 — 2026-01-01\n\nold\n' >CHANGELOG.1.0.md; printf '# Agents\n\n## 1.0.0 — 2026-01-01\n\nold\n' >src/agents/CHANGELOG.md
  for n in a b standalone/c; do
    printf '{\n  "description": "Agent %s",\n  "version": "1.0.0",\n  "released": "2026-01-01",\n  "command": "./x.py"\n}\n' "$n" >src/agents/$n/agent.json
    echo "print(1)" >src/agents/$n/x.py
    printf '# %s changelog\n\n## 1.0.0\n\nFirst version.\n' "$n" >src/agents/$n/CHANGELOG.md
  done
  git add -A && git commit -q -m seed && echo 1.0.5 >src/internal/version/VERSION && git commit -q -am "Version 1.0.5"
}
touch_commit() { local f=$1; echo "x$RANDOM" >>"$f"; git add "$f"; git commit -q -m "change $f"; }
run() { bash .ai-team/deploy-bump.sh --summary='s' "$@" 2>&1; }
head1() { grep -m1 '^## ' "$1"; }

# (w) the write: the bumped agent's entry is on top of its own changelog, inside the Version commit
mkrepo $base/w; touch_commit src/agents/a/x.py
out=$(run --agents-summary='p' --agent-note=a='Note for A.'); rc=$?; echo "$out" | tail -2
check "w  a deploy that bumps an agent exits 0" "$rc" "0"
check "w  a's changelog head is the new version" "$(head1 src/agents/a/CHANGELOG.md)" "## 1.0.1"
check "w  the note follows its heading, the old entry stays below" "$(sed -n '3,8p' src/agents/a/CHANGELOG.md | tr '\n' '|')" "## 1.0.1||Note for A.||## 1.0.0||"
check "w  the commit is Version 1.0.6" "$(git log -1 --format=%s)" "Version 1.0.6"
check "w  the Version commit holds a's CHANGELOG.md and agent.json" "$(git show --name-only --format= HEAD | grep -c '^src/agents/a/\(CHANGELOG.md\|agent.json\)$')" "2"
check "w  b's changelog is untouched" "$(git show --name-only --format= HEAD | grep -c 'agents/b/')" "0"
check "w  nothing left modified" "$(git status --porcelain | wc -l)" "0"
# (s) a changelog never ships: a changelog-only edit in the next window plans no bump
echo "more" >>src/agents/a/CHANGELOG.md; git commit -q -am "edit a changelog"
check "s  --plan after a changelog-only commit prints nothing" "$(bash .ai-team/deploy-bump.sh --plan | wc -l)" "0"
# (k) a changelog-only window: no pack bump, and --agents-summary is refused as no agents change
out=$(run --agents-summary='p'); has "k  --agents-summary refused: no agents change" "$out" "changed src/agents/"
check "k  the refusal committed nothing" "$(git log -1 --format=%s)" "edit a changelog"
out=$(run); rc=$?; echo "$out" | tail -1
check "k  a deploy that bumps no agent exits 0" "$rc" "0"
check "k  the bus bump commits without a pack bump" "$(git log -1 --format=%s) pack=$(cat src/agents/VERSION)" "Version 1.0.7 pack=1.0.1"
check "k  the commit holds no src/agents file" "$(git show --name-only --format= HEAD | grep -c '^src/agents/')" "0"
# (c) the bundled client alone changed: the agent is bumped and noted with no pack bump (the files list has no pack pair)
mkrepo $base/c; touch_commit src/clients/python/agent_bus/client.py
out=$(run --agent-note=a='Client note.'); echo "$out" | tail -2
check "c  the Version commit holds exactly the bus pair and a's pair" "$(git show --name-only --format= HEAD | LC_ALL=C sort | tr '\n' ' ')" "CHANGELOG.1.0.md src/agents/a/CHANGELOG.md src/agents/a/agent.json src/internal/version/VERSION "
check "c  a's entry and the pack version" "$(sed -n '3,5p' src/agents/a/CHANGELOG.md | tr '\n' '|') pack=$(cat src/agents/VERSION)" "## 1.0.1||Client note.| pack=1.0.0"
check "c  the bus changelog got the bus entry, not the note" "$(grep -c 'Client note' CHANGELOG.1.0.md)$(sed -n '5p' CHANGELOG.1.0.md)" "0s"
# (cc) a client-only window, as #ab-ceo met it: the plan, the notes and the summary check agree
mkrepo $base/cc; touch_commit src/clients/python/agent_bus/client.py
check "cc the plan bumps a, the agent bundling the client" "$(bash .ai-team/deploy-bump.sh --plan | grep -c $'^bump\ta\t')" "1"
before=$(git rev-parse HEAD)
out=$(run --agents-summary='p' --agent-note=a='N'); has "cc --agents-summary refused, saying why and what to do" "$out" "a bundled client change bumps only the agents that bundle it); drop --agents-summary"
out=$(run --agent-note=src/agents/a='N'); has "cc a note under another key refuses, naming the key it got" "$out" "  notes given for: src/agents/a "
out=$(run "--agent-note=a b=N"); has "cc one key holding several names shows as one escaped key" "$out" '  notes given for: a\ b '
out=$(run $'--agent-note=a\nb=N'); has "cc a key with a newline is escaped, unlike one with a space" "$out" "  notes given for: \$'a\\nb' "
out=$(run "--agent-note=a'b=N"); has "cc a key with a quote is escaped" "$out" "  notes given for: a\\'b "
check "cc no refusal committed anything" "$(git rev-parse HEAD) $(git status --porcelain | wc -l)" "$before 0"
out=$(run --agent-note=a='Bundles the new client.'); rc=$?; echo "$out" | tail -1
check "cc the same window with the plan's key and no --agents-summary deploys" "$rc $(git log -1 --format=%s) $(head1 src/agents/a/CHANGELOG.md)" "0 Version 1.0.6 ## 1.0.1"
# (m) a bump missed in the previous window: --accept-missed drafts from that window and writes the entry
mkrepo $base/m; touch_commit src/agents/b/x.py; git commit -q --allow-empty -m "other work"
echo 1.0.6 >src/internal/version/VERSION; git commit -q -am "Version 1.0.6"; git commit -q --allow-empty -m "later work"
out=$(bash .ai-team/deploy-bump.sh --plan --accept-missed); has "m  the draft comes from the missed window" "$out" "  draft: change src/agents/b/x.py"
out=$(run --accept-missed --agent-note=b='Missed note.'); echo "$out" | tail -1
check "m  the missed bump writes its entry" "$(sed -n '3,5p' src/agents/b/CHANGELOG.md | tr '\n' '|')" "## 1.0.1||Missed note.|"
# (rb) refuse-behind: the changelog head is older than the agent's version
mkrepo $base/rb; sed -i 's/^## 1.0.0/## 0.9.9/' src/agents/a/CHANGELOG.md; git commit -q -am "a changelog behind"; touch_commit src/agents/a/x.py
before=$(git rev-parse HEAD); out=$(run --agents-summary='p' --agent-note=a='N')
has "rb refuses naming the agent and both versions" "$out" "agent a CHANGELOG.md head is 0.9.9, agent.json version is 1.0.0"
check "rb nothing committed or modified" "$(git rev-parse HEAD) $(git status --porcelain | wc -l)" "$before 0"
has "rb --plan shows the same refusal" "$(bash .ai-team/deploy-bump.sh --plan)" "CHANGELOG.md head is 0.9.9, agent.json version is 1.0.0"
# (ra) refuse-ahead
mkrepo $base/ra; sed -i 's/^## 1.0.0/## 1.0.1/' src/agents/a/CHANGELOG.md; git commit -q -am "a changelog ahead"; touch_commit src/agents/a/x.py
out=$(run --agents-summary='p' --agent-note=a='N'); has "ra refuses a changelog ahead" "$out" "agent a CHANGELOG.md head is 1.0.1, agent.json version is 1.0.0"
# (rn) no heading, then no file: refused, never created
mkrepo $base/rn; printf '# a changelog\n' >src/agents/a/CHANGELOG.md; git commit -q -am "no heading"; touch_commit src/agents/a/x.py
out=$(run --agents-summary='p' --agent-note=a='N'); has "rn refuses a changelog without a heading" "$out" "agent a CHANGELOG.md head is missing, agent.json version is 1.0.0"
git rm -q src/agents/a/CHANGELOG.md; git commit -q -m "no file"
out=$(run --agents-summary='p' --agent-note=a='N'); has "rn refuses a missing changelog" "$out" "agent a has no CHANGELOG.md beside its agent.json (version 1.0.0)"
check "rn the file is not created" "$([[ -e src/agents/a/CHANGELOG.md ]] && echo there || echo absent)" "absent"
# (n) notes: missing names the agent; a note for an agent not bumped refuses; a duplicate refuses
mkrepo $base/n; touch_commit src/agents/a/x.py; touch_commit src/agents/standalone/c/x.py
before=$(git rev-parse HEAD)
out=$(run --agents-summary='p' --agent-note=a='N'); has "n  a missing note names the agent" "$out" "--agent-note=standalone/c='<one or two lines>' is required: agent standalone/c is bumped 1.0.0→1.0.1"
has "n  the missing-note refusal lists that agent's commits" "$out" "  change src/agents/standalone/c/x.py"
out=$(run --agents-summary='p' --agent-note=a='N' --agent-note=standalone/c='N' --agent-note=b='N'); has "n  a note for an agent not bumped refuses" "$out" "--agent-note given for agent b, which this deploy does not bump"
out=$(run --agents-summary='p' --agent-note=a='N' --agent-note=a='M'); has "n  a duplicate note refuses" "$out" "--agent-note given twice for agent a"
out=$(run --agents-summary='p' --agent-note=a=$'1\n2\n3' --agent-note=standalone/c='N'); has "n  a three-line note refuses" "$out" "the note for agent a has more than two lines"
out=$(run --agents-summary='p' --agent-note=a=$'- 1\n- 2\n- 3' --agent-note=standalone/c='N'); has "n  a note takes no list" "$out" "the note for agent a has more than two lines"
out=$(run --agents-summary=$'- 1\n- 2\n- 3' --agent-note=a='N' --agent-note=standalone/c='N'); has "n  an agents summary takes no list" "$out" "the agents summary has more than two lines"
out=$(run --agents-summary='p' --agent-note=a=$'Line one\n## 9.9.9' --agent-note=standalone/c='N'); has "n  a note line that is a heading refuses" "$out" "the note for agent a has a line that is a Markdown heading ('## 9.9.9')"
out=$(bash .ai-team/deploy-bump.sh --summary='# s' --agents-summary='p' --agent-note=a='N' --agent-note=standalone/c='N' 2>&1); has "n  a summary that is a heading refuses" "$out" "the summary has a line that is a Markdown heading ('# s')"
out=$(run --agents-summary=$'p\n###' --agent-note=a='N' --agent-note=standalone/c='N'); has "n  an agents summary line of bare ### refuses" "$out" "the agents summary has a line that is a Markdown heading ('###')"
check "n  no refusal committed or modified anything" "$(git rev-parse HEAD) $(git status --porcelain | wc -l)" "$before 0"
out=$(run --agents-summary='p' --agent-note=a='#say plays = 1' --agent-note=standalone/c=$'C one\n#######x'); echo "$out" | tail -3
check "n  both entries written: an agent name like #say is no heading, text after the first = kept" "$(sed -n '3,5p' src/agents/a/CHANGELOG.md | tr '\n' '|')$(sed -n '3,6p' src/agents/standalone/c/CHANGELOG.md | tr '\n' '|')" "## 1.0.1||#say plays = 1|## 1.0.1||C one|#######x|"
# (p) --plan: the note slot and the window's subjects as a draft, writing nothing
mkrepo $base/p; touch_commit src/agents/a/x.py; touch_commit src/agents/b/CHANGELOG.md
before=$(git rev-parse HEAD); out=$(bash .ai-team/deploy-bump.sh --plan)
has "p  the bump row is unchanged" "$out" $'bump\ta\t1.0.0\t1.0.1'
has "p  the note slot names the agent" "$out" "  note: --agent-note=a='<"
has "p  the draft is the window's subject" "$out" "  draft: change src/agents/a/x.py"
check "p  b (changelog only) has no row and no draft" "$(grep -c 'agents/b\|	b	' <<<"$out")" "0"
check "p  --plan wrote nothing" "$(git rev-parse HEAD) $(git status --porcelain | wc -l)" "$before 0"
cd /; rm -rf "$base"
echo "fails=$fails"; exit $((fails > 0))
