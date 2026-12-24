#!/usr/bin/env bash
# Test the per-agent bump selection of .ai-team/deploy-bump.sh (AV.1) on scratch git repos under tmp/; the live repo is never written.
# Run: bash .ai-team/tests/deploy-bump-av1-test.sh [path of the script under test]   (default .ai-team/deploy-bump.sh)
# Since AV.3 (T-57) a bump needs the agent's changelog at its version and an --agent-note: the fixture has the changelogs and
# run() gives every agent the plan bumps a note. The notes and entries themselves are tested in deploy-bump-av3-test.sh.
set -uo pipefail
. "$(dirname "$0")/deploy-bump-fixture.sh"
today=$(date -u +%F); fails=0
check() { if [[ $2 == "$3" ]]; then echo "ok   $1"; else echo "FAIL $1: got '$2', want '$3'"; fails=$((fails+1)); fi; }
mkrepo() { # dir; leaves a main with agents a and b (their package.sh copies files), d (its package.sh bundles x.ts) and standalone/c
  # (the pack's package.sh lists its files); window boundary commit made
  local d=$1 n; rm -rf "$d"; mkdir -p "$d"; cd "$d" || exit 1
  git init -q -b main . || exit 1; git config user.email t@t; git config user.name t; place .
  mkdir -p src/internal/version src/agents/{a,b,d,standalone/c,shared} src/clients/{python/agent_bus,typescript/src,tests} src/cmd/runner licenses
  echo 1.0.5 >src/internal/version/VERSION; echo 1.0.0 >src/agents/VERSION
  printf '# Changes\n' >CHANGELOG.1.0.md; printf '# Agents\n' >src/agents/CHANGELOG.md
  for n in a b d standalone/c; do
    printf '{\n  "description": "Agent %s",\n  "version": "1.0.0",\n  "released": "2026-01-01",\n  "image": "agent.webp",\n  "command": "./x.py"\n}\n' "$n" >src/agents/$n/agent.json
    echo "print(1)" >src/agents/$n/x.py; echo p >src/agents/$n/agent.webp
    printf '# %s changelog\n\n## 1.0.0\n\nFirst version.\n' "$n" >src/agents/$n/CHANGELOG.md
  done
  for n in LICENSE.md licenses/NOTICE.md src/clients/LICENSE.md src/agents/package-tree.sh src/agents/protocol.json; do echo 1 >$n; done
  cat >src/agents/a/package.sh <<'P'
#!/bin/sh
here=$(cd "$(dirname "$0")" && pwd)
. "$here/../package-tree.sh"
# "$here/notes.md" stays here
install -m 0755 "$here/x.py" "$dest/x.py"
install -m 0644 "$here/agent.json" "$here/CHANGELOG.md" "$here/../../../LICENSE.md" "$dest/"
for file in metadata.py sa.py; do
  install -m 0644 "$here/../shared/$file" "$dest/support/agents/shared/"
done
install -m 0644 "$here/../../clients/python/agent_bus/"*.py "$dest/support/clients/python/agent_bus/"
install -m 0644 "$here/../../internal/version/VERSION" "$dest/support/internal/version/"
install -m 0644 "$here/../VERSION" "$here/../protocol.json" "$dest/support/agents/"
for legal in "$here/../.." "$here/../../.."; do [ -f "$legal/LICENSE.md" ] && break; done
install -m 0644 "$legal/LICENSE.md" "$here/../../../licenses/NOTICE.md" "$here/../../clients/LICENSE.md" "$dest/licenses/"
P
  echo 'cp "$here/x.py" "$here/agent.json" "${PINS:-$here/pins.txt}" "$dest/"; cp "$here/../shared/metadata.py" "$here/../shared/sb.py" "$dest/support/"' >src/agents/b/package.sh
  echo 1 >src/agents/b/pins.txt
  printf 'bun build "$here/x.ts" --target=bun --outfile "$tmp/x.js"\nsed s/x.ts/x.js/ "$here/agent.json" >"$tmp/agent.json"\n' >src/agents/d/package.sh
  printf 'import { serve } from "bun";\nimport { readFileSync } from "node:fs";\nimport { n } from "../shared/names.js";\nimport {\n  t,\n} from "../shared/test-network.ts";\nimport type { T } from "../shared/types.ts";\nimport type {\n  U,\n} from "../shared/types.ts";\nimport { Bus } from "../../clients/typescript/src/index.js";\nconst own = await import("./own.ts");\n' >src/agents/d/x.ts
  echo 'export { deep } from "./deep.ts";' >src/agents/shared/names.ts
  for n in d/own shared/deep shared/test-network shared/types; do echo "t=1" >src/agents/$n.ts; done
  printf 'files=(\n  package-tree.sh\n  shared/metadata.py\n  standalone/c/agent.json standalone/c/agent.webp standalone/c/x.py standalone/c/filters.py\n  standalone/install.py\n)\n' >src/agents/package.sh
  printf 'import os, one\nfrom filters import f\ndef later():\n    import late\n    from agent_bus.errors import BusError\n' >src/agents/standalone/c/x.py
  echo "import two" >src/agents/shared/one.py
  for n in standalone/c/filters standalone/install shared/{filters,two,late,metadata,sa,sb,sn,test_sb}; do echo "s=1" >src/agents/$n.py; done
  echo "go=1" >src/cmd/runner/main.go; echo "k=1" >src/clients/tests/kv.py; echo "c=1" >src/clients/python/agent_bus/client.py; printf 'import { parse } from "lossless-json";\nimport type { V } from "types-only";\n' >src/clients/typescript/src/bus.ts; echo 'export { Bus } from "./bus.js";' >src/clients/typescript/src/index.ts
  for n in clients/typescript agents/d; do echo '{}' >src/$n/package.json; echo '{}' >src/$n/bun.lock; done
  # What the checks of an agent load, its tests included: nothing the bump may read.
  echo '{"checks":{"agent_b":{"tags":"L","paths":["src/agents/b/","src/agents/shared/sb.py","src/agents/shared/sn.py","src/agents/shared/test_sb.py"]}}}' >src/smoke-map.json
  git add -A && git commit -q -m seed && echo 1.0.5 >src/internal/version/VERSION && git commit -q -am "Version 1.0.5 boundary" --allow-empty
  git commit -q --allow-empty -m "boundary marker"
}
deploy() { echo "$1" >src/internal/version/VERSION; git commit -qam "Version $1"; }
plan() { .ai-team/deploy-bump.sh --plan "$@" 2>&1 | sed '/^  note/d; s/^  draft: /< /' | tr '\t\n' '  '; } # rows with their drafts, on one line
touch_commit() { local f=$1; echo "x$RANDOM" >>"$f"; git add "$f"; git commit -q -m "change $f"; }
ver() { python3 -c "import json,sys;d=json.load(open(sys.argv[1]));print(d.get('version','-'),d.get('released','-'))" "$1"; }
run() { # a note for every agent the plan bumps, under the same --seed and --accept-missed
  local notes=() flags=() a kind rel rest
  for a in "$@"; do [[ $a == --seed || $a == --accept-missed ]] && flags+=("$a"); done
  while IFS=$'\t' read -r kind rel rest; do [[ $kind == bump ]] && notes+=("--agent-note=$rel=n"); done < <(.ai-team/deploy-bump.sh --plan "${flags[@]}")
  .ai-team/deploy-bump.sh --summary='s' "$@" "${notes[@]}" 2>&1
}
# a version change of the bus VERSION marks the window start
window() { echo 1.0.5 >src/internal/version/VERSION; git commit -q -am "Version 1.0.5" ; git commit -q -m "VERSION touch" --allow-empty; }

# (c1) a shared file only A ships bumps A and not B
mkrepo $base/c1; echo 1.0.5 >src/internal/version/VERSION; echo "1.0.5 " >src/internal/version/VERSION; git commit -qam "Version 1.0.5"
touch_commit src/agents/shared/sa.py
out=$(run --agents-summary='a'); echo "$out" | tail -3
check "c1 A bumped to 1.0.1 and today (UTC)" "$(ver src/agents/a/agent.json)" "1.0.1 $today"
check "c1 B unchanged pair" "$(ver src/agents/b/agent.json)" "1.0.0 2026-01-01"
check "c1 version and released moved in one commit with the bus Version" "$(git show --stat --format=%s HEAD | grep -c 'agents/a/agent.json')" "1"
check "c1 the Version commit holds A's agent.json and not B's" "$(git show --name-only --format= HEAD | grep -c 'agents/b/agent.json')" "0"
# (c2) a shared file neither ships bumps neither, though the smoke map lists it for B's tests
mkrepo $base/c2; echo "1.0.5 " >src/internal/version/VERSION; git commit -qam "Version 1.0.5"
touch_commit src/agents/shared/sn.py
out=$(run --agents-summary='n'); echo "$out" | tail -2
check "c2 A unchanged" "$(ver src/agents/a/agent.json)" "1.0.0 2026-01-01"
check "c2 B unchanged" "$(ver src/agents/b/agent.json)" "1.0.0 2026-01-01"
# (c3) the client bumps exactly the agents that copy or load it
mkrepo $base/c3; echo "1.0.5 " >src/internal/version/VERSION; git commit -qam "Version 1.0.5"
touch_commit src/clients/python/agent_bus/client.py
out=$(run); echo "$out" | tail -2
check "c3 A (bundles the client) bumped" "$(ver src/agents/a/agent.json)" "1.0.1 $today"
check "c3 B unchanged" "$(ver src/agents/b/agent.json)" "1.0.0 2026-01-01"
check "c3 standalone/c (its script imports the client) bumped" "$(ver src/agents/standalone/c/agent.json)" "1.0.1 $today"
# (m2) a Go file, a client test and a shared test never bump an agent
mkrepo $base/m2; echo "1.0.5 " >src/internal/version/VERSION; git commit -qam "Version 1.0.5"
check "m2 the plan right after seeding prints no bump" "$(.ai-team/deploy-bump.sh --plan | wc -l)" "0"
touch_commit src/cmd/runner/main.go; touch_commit src/clients/tests/kv.py; touch_commit src/agents/shared/test_sb.py
check "m2 --plan prints no bump for those paths" "$(.ai-team/deploy-bump.sh --plan | wc -l)" "0"
out=$(run --agents-summary='n'); echo "$out" | tail -1
check "m2 B unchanged" "$(ver src/agents/b/agent.json)" "1.0.0 2026-01-01"
# (i1) a shared file bumps exactly the agents that ship it: package.sh copies and what a bundle imports
mkrepo $base/i1; echo "1.0.5 " >src/internal/version/VERSION; git commit -qam "Version 1.0.5"
touch_commit src/agents/shared/metadata.py
out=$(run --agents-summary='m'); echo "$out" | tail -1
check "i1 metadata.py: A (package.sh copy) bumped" "$(ver src/agents/a/agent.json)" "1.0.1 $today"
check "i1 metadata.py: B (package.sh copy) bumped" "$(ver src/agents/b/agent.json)" "1.0.1 $today"
check "i1 metadata.py: standalone/c (does not import it) unchanged" "$(ver src/agents/standalone/c/agent.json)" "1.0.0 2026-01-01"
touch_commit src/agents/shared/names.ts
out=$(run --agents-summary='n'); echo "$out" | tail -1
check "i1 names.ts: D (its bundle imports it) bumped" "$(ver src/agents/d/agent.json)" "1.0.1 $today"
check "i1 names.ts: A not bumped again" "$(ver src/agents/a/agent.json)" "1.0.1 $today"
# (t1) test-network.ts is no test: D's bundle holds it, so it bumps D; test_sb.py never bumps anybody
mkrepo $base/t1; echo "1.0.5 " >src/internal/version/VERSION; git commit -qam "Version 1.0.5"
touch_commit src/agents/shared/test_sb.py
check "t1 test_sb.py (a test pattern) bumps nobody" "$(.ai-team/deploy-bump.sh --plan | wc -l)" "0"
touch_commit src/agents/shared/test-network.ts
check "t1 test-network.ts (in D's bundle) bumps D" "$(.ai-team/deploy-bump.sh --plan | grep -c '^bump.d\b')" "1"
# (f1) a file bumps exactly the agents whose packages hold it, wherever it lies
mkrepo $base/f1; echo "1.0.5 " >src/internal/version/VERSION; git commit -qam "Version 1.0.5"
bumped_by() { touch_commit "$1"; .ai-team/deploy-bump.sh --plan 2>&1 | awk -F'\t' '/^[^ ]/ {printf "%s%s", s, $1 == "bump" ? $2 : $0; s = " "}'; git reset -q --hard HEAD~1; }
while read -r file want why; do check "f1 $file: $why" "$(bumped_by "$file")" "$(sed 's/^-$//; s/,/ /g' <<<"$want")"; done <<'T'
src/agents/a/x.py a copied
src/agents/a/agent.webp a the picture agent.json names
src/agents/a/package.sh a its commands decide what the package holds
src/agents/a/notes.md - named in a comment only
src/agents/a/README.md - not packaged
src/agents/a/fake_server.py - not packaged
src/agents/a/CHANGELOG.md - packaged, but the record of the bumps
src/agents/b/pins.txt b named as a default
src/agents/shared/sa.py a named in a loop
src/agents/shared/metadata.py a,b named in a loop and directly
src/agents/shared/sn.py - only the smoke map lists it, for the tests of b
src/agents/shared/filters.py - standalone/c has a module of that name itself
src/agents/standalone/c/filters.py standalone/c listed by the pack
src/agents/standalone/c/check.py - not listed by the pack
src/agents/standalone/install.py standalone/c the installer beside its folder
src/agents/shared/one.py standalone/c its script imports it
src/agents/shared/two.py standalone/c an imported module imports it
src/agents/shared/late.py standalone/c a function imports it late
src/agents/shared/names.ts d imported as .js
src/agents/shared/deep.ts d an imported file exports from it
src/agents/shared/types.ts - imported for its types alone
src/agents/d/own.ts d imported late
src/agents/d/fake.ts - not imported
src/clients/python/agent_bus/client.py a,standalone/c copied by a pattern, and imported late
src/clients/typescript/src/bus.ts d in its bundle
src/clients/typescript/package.json d its bundle holds a package from outside
src/clients/typescript/bun.lock d and that file fixes the version
src/agents/d/package.json - beside files that import only what the runtime has
src/agents/protocol.json a its package holds a copy
src/agents/package-tree.sh a its commands build the package
src/agents/package.sh - the pack's list names nothing more
src/agents/VERSION - the bump itself
src/internal/version/VERSION - the bump itself
src/clients/LICENSE.md - legal text
licenses/NOTICE.md - legal text
LICENSE.md - legal text
T
check "f1 what packages hold and never counts is exactly this" "$(grep '^UNCOUNTED = {.*}$' .ai-team/deploy-bump.sh | grep -o "'[^']*'" | tr -d "'" | sort | tr '\n' ' ')" "LICENSE.md licenses/NOTICE.md src/agents/VERSION src/clients/LICENSE.md src/internal/version/VERSION "
for f in src/agents/a/package.sh src/agents/package-tree.sh; do sed -i '1a # a comment, and a blank line\n' $f; done; git commit -qam "a comment in two packagers"
check "f1 a comment in a package.sh or package-tree.sh bumps nobody" "$(.ai-team/deploy-bump.sh --plan | wc -l)" "0"
check "f1 a packager's comments and blank lines hide no command beside them" "$(sed -i 's/0755/0750/' src/agents/a/package.sh; git commit -qam "a command"; .ai-team/deploy-bump.sh --plan | grep -c '^bump.a\b')" "1"
# (q1) what an agent ships must be known: one that no packager names, and a name that cannot be followed, are refused
mkrepo $base/q1; echo "1.0.5 " >src/internal/version/VERSION; git commit -qam "Version 1.0.5"
sed -i 's/standalone.c.agent.json//' src/agents/package.sh; git commit -qam "the pack forgets c"
check "q1 an agent no packager names is refused by name" "$(.ai-team/deploy-bump.sh --plan | cut -f1-3 | tr '\t' ' ')" "refuse standalone/c no package.sh names its agent.json, so what it ships is unknown"
echo 'cp "$here/$other" x' >>src/agents/b/package.sh; git commit -qam "an unknown name"
out=$(.ai-team/deploy-bump.sh --plan 2>&1); check "q1 a name that cannot be followed stops the plan and says which" "$? $out" "1 src/agents/b/package.sh at HEAD: cannot tell which file \"\$here/\$other\" is"
# (w1) what an agent shipped then decides what it missed: a file it took up after the previous deploy was not missed by it
mkrepo $base/w1; echo "1.0.4 " >src/internal/version/VERSION; git commit -qam "Version 1.0.4"
touch_commit src/agents/shared/sn.py; echo "1.0.5 " >src/internal/version/VERSION; git commit -qam "Version 1.0.5"
check "w1 a file that no agent ships was missed by nobody" "$(.ai-team/deploy-bump.sh --plan | wc -l)" "0"
sed -i 's/metadata.py sa.py/metadata.py sa.py sn.py/' src/agents/a/package.sh; git commit -qam "a takes sn.py up"
check "w1 the agent that takes it up is bumped, not refused" "$(.ai-team/deploy-bump.sh --plan | grep -v '^  ' | tr '\t' ' ')" "bump a 1.0.0 1.0.1"
# (v1) an agent whose folder was renamed since the last deploy counts from that deploy, by whichever order it was changed and
# moved in, and its draft tells what came before the move too
moved() { git mv src/agents/b src/agents/$1; git commit -qam "b moves to $1"; }
mkrepo $base/v1; deploy 1.0.7; touch_commit src/agents/b/x.py; touch_commit src/agents/b/README.md; moved e; touch_commit src/agents/e/x.py
check "v1 changed, moved, changed again" "$(plan)" "bump e 1.0.0 1.0.1 < change src/agents/e/x.py < b moves to e < change src/agents/b/x.py "
mkrepo $base/v1; deploy 1.0.7; touch_commit src/agents/b/x.py; moved e
check "v1 changed, then moved" "$(plan)" "bump e 1.0.0 1.0.1 < b moves to e < change src/agents/b/x.py "
mkrepo $base/v1; deploy 1.0.7; echo "print(2)" >src/agents/b/x.py; moved e
check "v1 changed and moved in one" "$(plan)" "bump e 1.0.0 1.0.1 < b moves to e "
mkrepo $base/v1; deploy 1.0.7; moved standalone/e
check "v1 only moved: a package under another name" "$(plan)" "bump standalone/e 1.0.0 1.0.1 < b moves to standalone/e "
# (v2) a new agent beside it is still new; when an agent went and none that came has its files, each that came counts as changed
newer() { mkdir src/agents/$1; echo 'cp "$here/n.py" "$here/agent.json" "$dest/"' >src/agents/$1/package.sh; echo "$1 = 7" >src/agents/$1/n.py
  printf '# %s\n\n## 2.0.0\n' $1 >src/agents/$1/CHANGELOG.md; printf '{\n  "released": "2026-07-07",\n  "version": "2.0.0"\n}\n' >src/agents/$1/agent.json; git add src/agents/$1; git commit -qm "$1 is new"; }
mkrepo $base/v2; deploy 1.0.7; moved e; newer f
check "v2 one renamed, one new" "$(plan)" "bump e 1.0.0 1.0.1 < b moves to e "
mkrepo $base/v2; deploy 1.0.7; git rm -rq src/agents/b; git commit -qm "b goes"; newer f
check "v2 one gone, one that could be it" "$(plan)" "bump f 2.0.0 2.0.1 < f is new "
# (v3) a rename does not hide a bump that the previous deploy window missed, and is none itself
mkrepo $base/v3; deploy 1.0.6; touch_commit src/agents/b/x.py; moved e; deploy 1.0.7
check "v3 missed before the move: refused by its new name" "$(plan | sed 's/in .* with/in RANGE with/')" "refuse e missed bump: shipped files changed in RANGE with no version or released change; --accept-missed bumps it now "
check "v3 --accept-missed bumps it, with the draft of that window" "$(plan --accept-missed)" "bump e 1.0.0 1.0.1 < b moves to e < change src/agents/b/x.py "
mkrepo $base/v3; deploy 1.0.6; sed -i 's/"1.0.0"/"1.0.1"/; s/2026-01-01/2026-02-02/' src/agents/b/agent.json; git commit -qam "b is bumped"; moved e; deploy 1.0.7
check "v3 bumped before the move: nothing was missed" "$(plan)" ""
mkrepo $base/v3; deploy 1.0.6; git rm -rq src/agents/b; git commit -qm "b goes"; newer f; deploy 1.0.7
check "v3 one that could be a renamed one counts as changed, not as missed" "$(plan)" "bump f 2.0.0 2.0.1 < f is new "
mkrepo $base/v3; deploy 1.0.6; git rm -rq src/agents/b; git commit -qm "b goes"; newer f; sed -i 's/"2.0.0"/"2.0.1"/; s/2026-07-07/2026-08-08/' src/agents/f/agent.json; git commit -qam "f is bumped"; deploy 1.0.7
check "v3 unless it was bumped since it came" "$(plan)" ""
# (l1) version and released are read and written on lines of their own; an agent.json that has them elsewhere is refused, moved or not
for how in stays moves; do
  mkrepo $base/l1; echo '{"description": "B", "version": "1.0.0", "released": "2026-01-01"}' >src/agents/b/agent.json; git commit -qam "one line"; deploy 1.0.7
  touch_commit src/agents/b/x.py; [[ $how == stays ]] || moved e
  check "l1 an agent.json on one line, whose folder $how" "$(plan)" "refuse $([[ $how == stays ]] && echo b || echo e) agent.json does not start a line each with version and released, where the bump reads and writes them "
done
# (r1) a commit that changes released without version refuses, except the first stamp that adds it
mkrepo $base/r1; python3 - <<'P'
import json
p='src/agents/b/agent.json'; d=json.load(open(p)); d['released']='2026-02-02'; open(p,'w').write(json.dumps(d,indent=2)+'\n')
P
git commit -qam "released only"; echo "1.0.5 " >src/internal/version/VERSION; git commit -qam "Version 1.0.5"; touch_commit src/agents/b/x.py
out=$(run --agents-summary='n'); check "r1 refuses a released-only commit, naming b" "$(echo "$out" | grep -c 'refused: agent b commit .* changed released without version')" "1"
mkrepo $base/r2; python3 - <<'P'
import json
p='src/agents/b/agent.json'; d=json.load(open(p)); del d['released']; open(p,'w').write(json.dumps(d,indent=2)+'\n')
P
git commit -qam "strip released"; python3 - <<'P'
import json
p='src/agents/b/agent.json'; d=json.load(open(p)); d['released']='2026-03-03'; open(p,'w').write(json.dumps(d,indent=2)+'\n')
P
git commit -qam "first stamp"; echo "1.0.5 " >src/internal/version/VERSION; git commit -qam "Version 1.0.5"; touch_commit src/agents/b/x.py
out=$(run --agents-summary='n' --seed); check "r2 the first stamp is allowed" "$(echo "$out" | grep -c 'refused')" "0"
# (k1) after the seed, editing an agent's CHANGELOG.md, adding a nested one, its help.golden.json and a test file leaves the plan empty
mkrepo $base/k1; echo "1.0.5 " >src/internal/version/VERSION; git commit -qam "Version 1.0.5"
for n in a b standalone/c; do echo "more" >>src/agents/$n/CHANGELOG.md; echo '{}' >src/agents/$n/help.golden.json; echo "t" >src/agents/$n/x_test.py; done
git add -A; git commit -qm "changelogs, goldens and tests"; mkdir -p src/agents/b/docs; echo c >src/agents/b/docs/CHANGELOG.md; git add -A; git commit -qm "nested changelog"
echo x >>src/agents/a/help.golden.json; git commit -qam "golden edit"
check "k1 the plan is empty" "$(.ai-team/deploy-bump.sh --plan | wc -l)" "0"
touch_commit src/agents/b/x.py
check "k1 a real change still bumps B" "$(.ai-team/deploy-bump.sh --plan | grep -c '^bump.b\b')" "1"
# (p1) a shipped change landed before the previous Version commit was deployed with it: nothing bumps again, from the agent's own older bump commit
mkrepo $base/p1; touch_commit src/agents/shared/sa.py; touch_commit src/agents/b/x.py; echo "1.0.5 " >src/internal/version/VERSION; git commit -qam "Version 1.0.5"
check "p1 the plan since that deploy is empty" "$(.ai-team/deploy-bump.sh --plan | wc -l)" "0"
touch_commit src/agents/b/x.py
check "p1 a change after the deploy bumps B only" "$(.ai-team/deploy-bump.sh --plan | grep -v '^  ' | tr '\n' ' ' | sed 's/\t/ /g')" "bump b 1.0.0 1.0.1 "
# (x1) a previous deploy window that changed A's shipped files without A's version/released changing is refused by name, never silent
mkrepo $base/x1; echo "1.0.4 " >src/internal/version/VERSION; git commit -qam "Version 1.0.4"
touch_commit src/agents/shared/sa.py; echo "1.0.5 " >src/internal/version/VERSION; git commit -qam "Version 1.0.5"
check "x1 --plan refuses the missed agent, naming a and the range" "$(.ai-team/deploy-bump.sh --plan | grep -cE '^refuse.a.missed bump: .*[0-9a-f]{8}\.\.[0-9a-f]{8}')" "1"
touch_commit src/agents/b/x.py
out=$(run --agents-summary='m'); check "x1 the deploy itself refuses, changing nothing" "$(echo "$out" | grep -c 'refused: agent a missed bump')$(git status --porcelain | wc -l)" "10"
out=$(run --agents-summary='m' --accept-missed); echo "$out" | tail -2
check "x1 --accept-missed bumps A now" "$(ver src/agents/a/agent.json)" "1.0.1 $today"
# (x2) the seed window is not flagged: the same window changes the agent's version and released
mkrepo $base/x2; echo "1.0.4 " >src/internal/version/VERSION; git commit -qam "Version 1.0.4"
python3 - <<'P'
import json
p='src/agents/a/agent.json'; d=json.load(open(p)); d['version']='1.0.1'; d['released']='2026-02-02'; open(p,'w').write(json.dumps(d,indent=2)+'\n')
P
git commit -qam "seed-like bump of A"; touch_commit src/agents/shared/sa.py; echo "1.0.5 " >src/internal/version/VERSION; git commit -qam "Version 1.0.5"
check "x2 --plan prints nothing: the window holds A's version change" "$(.ai-team/deploy-bump.sh --plan | wc -l)" "0"
# (n1) an agent that no deploy has held yet missed nothing, and only what changed after the landing that brought it bumps it; an
# agent that was there is still refused for the same shared file
mkrepo $base/n1; echo "1.0.4 " >src/internal/version/VERSION; git commit -qam "Version 1.0.4"
touch_commit src/agents/shared/sa.py; echo "1.0.5 " >src/internal/version/VERSION; git commit -qam "Version 1.0.5"
rows() { .ai-team/deploy-bump.sh --plan | awk -F'\t' '/^[^ ]/ {on = $2 == "new"} on && !/^  note/' | sed 's/^  draft: change src.agents.new./ /' | tr '\t\n' '  '; }
git checkout -qb landing; mkdir src/agents/new; cp src/agents/b/{agent.json,CHANGELOG.md} src/agents/new/; echo "print(1)" >src/agents/new/x.py
echo 'cp "$here/x.py" "$here/agent.json" "$here/../shared/sa.py" "$dest/"' >src/agents/new/package.sh
git add src/agents/new; git commit -qm "the new agent"; touch_commit src/agents/new/x.py
check "n1 before it lands every commit after its first counts" "$(rows)" "bump new 1.0.0 1.0.1  x.py "
git checkout -q main; git merge -q --ff-only landing
check "n1 landed, the new agent has no row: it ships at the version it was written with" "$(rows)" ""
check "n1 the agent that was there is refused for the same file" "$(.ai-team/deploy-bump.sh --plan | grep -c '^refuse.a.missed bump')" "1"
echo "print(2)" >src/agents/new/x.py; git commit -qam "change src/agents/new/two"
check "n1 a change after the landing bumps it, and the draft starts there" "$(rows)" "bump new 1.0.0 1.0.1  two "
sed -i 's/"1.0.0"/"1.1.0"/; s/2026-01-01/2026-02-02/' src/agents/new/agent.json; sed -i 's/^## 1.0.0/## 1.1.0/' src/agents/new/CHANGELOG.md; git commit -qam "a bump by hand"
check "n1 a bump by hand after the landing is where it counts from" "$(rows)" ""
git reflog expire --expire=all refs/heads/main; touch_commit src/agents/new/x.py
check "n1 when main's log does not reach back to the landing, everything since its last bump counts" "$(rows)" "bump new 1.1.0 1.1.1  x.py "
# (h1) deploy commits are recognised by subject only: a hand fix whose BODY says "Version 1.0.2" is not a baseline
mkrepo $base/h1; echo "1.0.5 " >src/internal/version/VERSION; git commit -qam "Version 1.0.5"
touch_commit src/agents/shared/sa.py
echo "hand" >>src/internal/version/VERSION; git commit -qam "Hand fix of VERSION" -m "Version 1.0.2"
check "h1 the change before the hand fix still bumps A" "$(.ai-team/deploy-bump.sh --plan | grep -c '^bump.a\b')" "1"
# (u1) --help and -h print usage naming every flag, exit 0 and change nothing
mkrepo $base/u1; echo "1.0.5 " >src/internal/version/VERSION; git commit -qam "Version 1.0.5"; touch_commit src/agents/shared/sa.py
head=$(git rev-parse HEAD); for h in --help -h; do
  out=$(.ai-team/deploy-bump.sh $h); rc=$?
  check "u1 $h exits 0" "$rc" "0"
done
out=$(.ai-team/deploy-bump.sh --help); for flag in --summary --agents-summary --agent-note --seed --accept-missed --plan --ship --help -h; do [[ $(echo "$out" | grep -c -- "$flag") -ge 1 ]] && echo "ok   u1 usage names $flag" || { echo "FAIL u1 usage names $flag"; fails=$((fails+1)); }; done
check "u1 help changed nothing" "$(git rev-parse HEAD)$(git status --porcelain | wc -l)" "${head}0"
# (d1) a version change without released in the same commit refuses by agent name
mkrepo $base/d1; python3 - <<'P'
import json
p='src/agents/b/agent.json'; d=json.load(open(p)); d['version']='1.1.0'; open(p,'w').write(json.dumps(d,indent=2)+'\n')
P
git commit -qam "hand minor bump"; echo "1.0.5 " >src/internal/version/VERSION; git commit -qam "Version 1.0.5"; touch_commit src/agents/b/x.py
out=$(run --agents-summary='n'); check "d1 refuses the drifted pair, naming b" "$(echo "$out" | grep -c 'refused: agent b commit .* changed version without released')" "1"
check "d1 and changes nothing" "$(git status --porcelain | wc -l)" "0"
# (b/own folder) a change in B's own folder bumps B only; a CHANGELOG.md edit alone bumps nobody
mkrepo $base/b1; echo "1.0.5 " >src/internal/version/VERSION; git commit -qam "Version 1.0.5"
touch_commit src/agents/standalone/c/x.py; touch_commit src/agents/b/CHANGELOG.md
out=$(run --agents-summary='c'); echo "$out" | tail -2
check "b1 standalone/c bumped" "$(ver src/agents/standalone/c/agent.json)" "1.0.1 $today"
check "b1 B (CHANGELOG.md only) unchanged" "$(ver src/agents/b/agent.json)" "1.0.0 2026-01-01"
# the next deploy bumps from the agent's own last bump commit, not from the window: a second deploy with nothing new leaves it
touch_commit src/agents/shared/sb.py
out=$(run --agents-summary='b'); echo "$out" | tail -2
check "b1 second deploy: B bumped once" "$(ver src/agents/b/agent.json)" "1.0.1 $today"
check "b1 second deploy: standalone/c not bumped again" "$(ver src/agents/standalone/c/agent.json)" "1.0.1 $today"
# (seed) an agent lacking the pair refuses without --seed, is seeded with it; one with a version only gets released
mkrepo $base/s1; python3 - <<'P'
import json
p='src/agents/b/agent.json'; d=json.load(open(p)); del d['version']; del d['released']; open(p,'w').write(json.dumps(d,indent=2)+'\n')
p='src/agents/a/agent.json'; d=json.load(open(p)); del d['released']; d['version']='0.4.2'; open(p,'w').write(json.dumps(d,indent=2)+'\n')
P
git commit -qam "strip"; echo "1.0.5 " >src/internal/version/VERSION; git commit -qam "Version 1.0.5"; touch_commit src/agents/shared/sn.py
out=$(run --agents-summary='n'); check "s1 refuses without --seed, naming an agent and its missing field" "$(echo "$out" | grep -cE 'refused: agent (a lacks released|b lacks version)')" "1"
check "s1 the refusal changed nothing" "$(git status --porcelain | wc -l)" "0"
out=$(run --agents-summary='n' --seed); echo "$out" | tail -3
check "s1 seeded B" "$(ver src/agents/b/agent.json)" "1.0.0 $today"
check "s1 A keeps 0.4.2, gains released" "$(ver src/agents/a/agent.json)" "0.4.2 $today"
check "s1 standalone/c complete and unchanged" "$(ver src/agents/standalone/c/agent.json)" "1.0.0 2026-01-01"
cd / && rm -rf "$base"
((fails == 0)) && echo "ALL OK" || { echo "$fails FAILED"; exit 1; }
