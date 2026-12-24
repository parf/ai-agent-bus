#!/usr/bin/env bash
# deploy-bump: one version bump per deploy (TD6, Plans/Team.v2/DECISIONS.md).
# #ab-ceo runs it in the main checkout before a deploy; a landing never bumps. It works on the checkout it is called in, which
# must be the one this script lies in: a trial in a clone changes that clone alone.
# Usage: .ai-team/deploy-bump.sh --summary='<one or two lines, or a list>' [--agents-summary='<one or two lines>'] [--agent-note=<agent dir>='<one or two lines>']... [--seed]
# AV.3: every agent the plan bumps also gets its own changelog entry, "## <new version>" and its --agent-note, on top of
# src/agents/<agent dir>/CHANGELOG.md in the same commit. A bumped agent without a note refuses by name, and so does a note
# for an agent that is not bumped. The entry is written only when that changelog's top heading is the agent's version before
# the bump: ahead, behind, without a heading or without the file refuses, naming the agent and both versions; the file is
# never created. A seed or stamp row takes no note and writes no entry. CHANGELOG.md never counts, so the entry starts no bump.
# AV.1: every bundled agent has its own version and released (agent.json). Besides the bus and pack bumps below,
# each agent whose shipped files changed since the last deploy gets PATCH+1 and released=<today UTC>, written together into its agent.json inside the
# same commit, measured from the newest deploy commit (the `Version X.Y.Z` commit that changed src/internal/version/VERSION):
# what an agent shipped up to it is deployed already. An agent that deploy did not hold yet has no release: it
# missed nothing, and counts from the landing that brought it, which main's own log here shows as one step; until
# something changes after that it ships at the version it was written with. One whose folder was renamed since is no new
# agent: git's rename detection finds the folder it had, and it counts from the deploy. When an agent went and git cannot say
# which of those that came it is, each of them counts as changed.
# An agent ships what the packagers name, and nothing else counts: "$here/..." in its own package.sh and <agent dir>/... in the
# list of src/agents/package.sh, with agent.json's picture and what a TypeScript bundle, or a standalone script, imports,
# the client included, down to the package.json and bun.lock that fix a bundle's outside packages. protocol.json counts for every
# agent whose package holds a copy. package.sh and package-tree.sh count when their commands change, not their comments.
# A test, a README or a fake server in its folder does not count. Of what packages hold, two kinds never do: the VERSION files and
# CHANGELOG.md, which are the bump itself, and three licence files, LICENSE.md, src/clients/LICENSE.md and licenses/NOTICE.md. An
# agent's version tells its user that the agent changed, and that text, the same for the whole pack, changes nothing an agent does;
# a new dependency shows in the agent's own files.
# .ai-team/tests/deploy-bump-ship-test.py holds this against the packages as they are really built.
# --seed is the first per-agent bump: an agent.json without version gets 1.0.0 and without released the day;
# an agent that has both is bumped as usual. Without --seed, a bundled agent lacking either refuses, naming it.
# --ship=<agent dir, e.g. standalone/git> prints the paths that agent ships as the checkout stands, uncommitted changes included, and exits.
# A bump the previous deploy window missed (shipped changes, no version/released change in that window) refuses by
# agent name with the commit range; --accept-missed bumps those agents now.
# --plan prints the per-agent plan (kind, agent, old, new; nothing for an agent not bumped) and exits, writing nothing.
# Under each bump row it prints the note slot to fill and the window's commit subjects for that agent's shipped paths.
# The window is every commit since the last one that changed the bus VERSION.
# It raises PATCH in src/internal/version/VERSION once and writes one entry
#   ## X.Y.Z — YYYY-MM-DD
#   <summary>
# on top of CHANGELOG.<X.Y>.md (resolved from VERSION, never created). When the
# window changed src/agents/ beyond the pack's own VERSION and any CHANGELOG.md (the pack's or an agent's), it
# also raises the agent pack's PATCH in src/agents/VERSION and writes the same
# form of entry, from --agents-summary, on top of src/agents/CHANGELOG.md; then
# --agents-summary is required, and it is refused when the window has no agents
# change. A window that itself created or edited src/agents/VERSION (the pack's
# first version, or a hand bump) has its pack version already: no pack bump, and
# --agents-summary is refused. Everything goes into one commit, "Version X.Y.Z", holding those files
# alone. A missing summary refuses and prints the subjects to write it from.
# Refuses, changing nothing: called in another checkout than its own; not on main; a version file or changelog modified or
# staged; a version not X.Y.Z; a changelog missing or already holding the new
# heading; no commit since the last VERSION change; a summary empty, over two
# lines (--summary alone may be a list: up to ten lines, each beginning with "- "), with a blank line or with a line that is a Markdown heading (one to six "#", then a space or the end). Exit 0 committed, 1 refused, 2 the commit failed
# (every file restored).
set -uo pipefail
V=src/internal/version/VERSION AV=src/agents/VERSION ACL=src/agents/CHANGELOG.md
# Bookkeeping that never starts a pack bump: the pack's own VERSION and every CHANGELOG.md under src/agents/, an agent's too.
PACK_SKIP=(":(exclude)$AV" ":(exclude,glob)src/agents/**/CHANGELOG.md")
refuse() { echo "deploy-bump refused: $1" >&2; exit 1; }
g() { git -C "$REPO" "$@"; }
usage="usage: deploy-bump.sh --summary='<one or two lines, or a list>' [--agents-summary='<one or two lines>'] [--agent-note=<agent dir>='<one or two lines>']... [--seed] [--accept-missed]
       deploy-bump.sh --plan | --ship=<agent dir> | --help | -h"
help() {
  cat <<H
$usage

  --summary=<text>         required: one or two lines for the bus changelog entry, or a list: up to ten lines, each beginning
                           with "- "
  --agents-summary=<text>  one or two lines for src/agents/CHANGELOG.md; required when the window changed src/agents/,
                           refused when it did not or when the window already sets src/agents/VERSION
  --agent-note=<dir>=<text>  repeatable, one per bumped agent (for example --agent-note=standalone/git='...'): one or two
                           lines for that agent's own CHANGELOG.md entry; required for every agent --plan shows as bump,
                           refused for any other; the changelog's top heading must be the agent's version before the bump
  --seed                   the first per-agent bump: an agent.json without version gets 1.0.0 and without released the day;
                           without it, a bundled agent lacking either is refused by name
  --accept-missed          bump now an agent whose shipped files changed in the previous deploy window without its version
                           or released changing there (otherwise refused by name, with the commit range)
  --plan                   print the per-agent plan (kind, agent, old, new) and exit; writes nothing; each bump row is
                           followed by its --agent-note slot and the window's commit subjects as a draft
  --ship=<agent dir>       print the paths that agent ships (for example standalone/git) and exit; writes nothing
  --help, -h               this text; changes nothing

One "Version X.Y.Z" commit per deploy on main, in the checkout it is called in, which must be the one this script lies in.
Exit 0 committed, 1 refused, 2 the commit failed (every file restored).
H
}

summary="" have_summary=0 asummary="" have_asummary=0 seed=0 plan_only=0 ship= accept_missed=0
declare -A note=()
for a in "$@"; do
  case $a in
    --help|-h) help; exit 0 ;;
    --summary=*) summary=${a#--summary=}; have_summary=1 ;;
    --agents-summary=*) asummary=${a#--agents-summary=}; have_asummary=1 ;;
    --agent-note=*)
      nv=${a#--agent-note=}
      [[ $nv == ?*=* ]] || refuse "--agent-note needs <agent dir>=<text>, got '$nv'"
      [[ -z ${note[${nv%%=*}]+x} ]] || refuse "--agent-note given twice for agent ${nv%%=*}"
      note[${nv%%=*}]=${nv#*=} ;;
    --seed) seed=1 ;;
    --plan) plan_only=1 ;;
    --accept-missed) accept_missed=1 ;;
    --ship=*) ship=${a#--ship=} ;;
    *) refuse "unknown argument '$a'; $usage" ;;
  esac
done
# Git's own variables could name another repository than the one it stands in.
unset $(git rev-parse --local-env-vars)
REPO=$(git rev-parse --show-toplevel 2>/dev/null) || refuse "not called in a git checkout"
# The folder it lies in, not that folder's checkout: a plain copy below a checkout belongs to none.
own=$(cd -P "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
[[ $REPO == "$own" ]] || refuse "called in the checkout $REPO, but this script belongs to $own: call the one of the checkout that is meant, inside it"
[[ -z ${DEPLOY_REPO+x} ]] || refuse "DEPLOY_REPO no longer chooses the checkout: call the script of the one that is meant, inside it"

read -r -d '' AV_PY <<'PYEOF' || true
import ast, collections, datetime, functools, json, os, re, subprocess, sys
from pathlib import Path
repo, mode, seed, today = Path(sys.argv[1]), sys.argv[2], sys.argv[3] == '1', sys.argv[4]
AG = repo / 'src/agents'
VER = re.compile(r'^(\s*"version"\s*:\s*)"[^"]*"', re.M)
REL = re.compile(r'^(\s*"released"\s*:\s*)"[^"]*"', re.M)
def git(*a):
    return subprocess.run(['git', '-C', str(repo), *a], capture_output=True, text=True, check=True).stdout
def manifests():
    return sorted(p for p in AG.rglob('agent.json') if 'node_modules' not in p.parts)
blobs = subprocess.Popen(['git', '-C', str(repo), 'cat-file', '--batch'], stdin=subprocess.PIPE, stdout=subprocess.PIPE)
@functools.lru_cache(None)
def at(commit, path):
    """A file's text as of a commit, or as the checkout stands for ''; None when there is no such file."""
    if not commit:
        return (repo / path).read_text(errors='replace') if (repo / path).is_file() else None
    blobs.stdin.write(f'{commit}:{path}\n'.encode()); blobs.stdin.flush()
    head = blobs.stdout.readline().split()
    if head[-1] == b'missing':
        return None
    text = blobs.stdout.read(int(head[2]) + 1)[:-1].decode(errors='replace')
    return text if head[1] == b'blob' else None
# Packages hold these too, and they never count: the header says why.
UNCOUNTED = {'src/internal/version/VERSION', 'src/agents/VERSION', 'LICENSE.md', 'src/clients/LICENSE.md', 'licenses/NOTICE.md'}
# These decide what a package holds without being in it: they count when their commands change.
PACKERS = {'package.sh', 'package-tree.sh'}
# A TypeScript import, its first group set when it brings types alone, which no bundle holds.
IMPORT = re.compile(r"""\b(?:import|export)\s+(type\s+)?(?:[^'";]*?\bfrom\s*)?["']([^"'\n]+)["']|\bimport\s*\(\s*["']([^"'\n]+)["']""")
def commands(text):
    """A packager without its comments and blank lines, which change nothing it ships."""
    return '\n'.join(line for line in (text or '').splitlines() if line.strip() and not line.lstrip().startswith('#'))
def named(rel, commit):
    """The files the packagers name for an agent: "$here/..." in its own package.sh, a loop's words filled in, and <rel>/...
    in the list of the pack's package.sh, which ships the standalone agents and the installer beside their folders."""
    folder, text, loops = f'src/agents/{rel}', commands(at(commit, f'src/agents/{rel}/package.sh')), {}
    for name, words in re.findall(r'\bfor (\w+) in ([^;\n]+)', text):
        loops[name] = loops.get(name, []) + words.split()
    for word in re.findall(r'\$\{?here\}?"?/((?:\$\{\w+\}|[^\s"\';)}])*(?:"\*[\w.]*)?)', text):
        word = word.replace('"', '')
        variable = re.search(r'\$\{?(\w+)\}?', word)
        if variable and variable[1] not in loops:
            sys.exit(f'{folder}/package.sh{commit and " at " + commit[:8]}: cannot tell which file "$here/{word}" is')
        for value in loops[variable[1]] if variable else ['']:
            path = os.path.normpath(f'{folder}/{word.replace(variable[0], value) if variable else word}')
            # A folder above the agent is where a search starts, not something that is copied.
            if path == folder or not path.startswith('.') and not folder.startswith(f'{path}/'):
                yield path
    for word in commands(at(commit, 'src/agents/package.sh')).split():
        if word.startswith(f'{rel}/') or '/' in rel and os.path.dirname(word) == os.path.dirname(rel):
            yield f'src/agents/{word}'
def outside(folder, commit):
    """What fixes the version of a package from outside that a file in this folder loads: the nearest package.json and its lock."""
    while folder and at(commit, f'{folder}/package.json') is None:
        folder = os.path.dirname(folder)
    return [f'{folder}/package.json', f'{folder}/bun.lock'] if folder else []
def imports(path, folder, commit):
    """What a source file loads from this checkout. TypeScript names a file by its path (.js is the .ts beside it), or a package
    from outside; Python names the client, or a shared module when the agent has no module of that name itself."""
    text = at(commit, path) if path.endswith(('.ts', '.py')) else None
    if text is None:
        return []
    if path.endswith('.ts'):
        names = [m[2] or m[3] for m in IMPORT.finditer(text) if not m[1]]
        beside = [os.path.normpath(f'{os.path.dirname(path)}/{name}') for name in names if name.startswith('.')]
        # node: and bun are the runtime's own.
        packages = [name for name in names if not name.startswith('.') and name.split(':')[0] not in ('node', 'bun')]
        return [f'{name[:-3]}.ts' if name.endswith('.js') and at(commit, name) is None else name for name in beside] + (outside(os.path.dirname(path), commit) if packages else [])
    names = set()
    for node in ast.walk(ast.parse(text)):
        names |= {a.name for a in node.names} if isinstance(node, ast.Import) else {node.module or ''} if isinstance(node, ast.ImportFrom) else set()
    client = ['src/clients/python/agent_bus/*.py'] * any(n.split('.')[0] == 'agent_bus' for n in names)
    return client + [f'src/agents/shared/{n}.py' for n in sorted(names) if at(commit, f'{folder}/{n}.py') is None and at(commit, f'src/agents/shared/{n}.py') is not None]
def shipped(rel, commit='HEAD'):
    """What an agent's package is made of as of a commit, read from the packagers alone: the files they name, the picture
    agent.json names, and what a bundle, or a script that runs from the checkout, imports in turn. Empty when none names it."""
    folder = f'src/agents/{rel}'
    pending, found = list(named(rel, commit)), set()
    if f'{folder}/agent.json' not in pending:
        return []
    picture = json.loads(at(commit, f'{folder}/agent.json') or '{}').get('image')
    own = at(commit, f'{folder}/package.sh') is not None
    pending += [f'{folder}/{picture}'] * bool(picture) + [f'{folder}/package.sh'] * own
    while pending:
        path = pending.pop()
        if path not in found:
            found.add(path)
            # A package.sh names every Python module it copies; a bundle holds what its entry imports.
            pending += imports(path, folder, commit) if path.endswith('.ts') or not own else []
    return sorted(found - UNCOUNTED)
def deploy_commits():
    """The deploy commits, newest first: the `Version X.Y.Z` subject that changes src/internal/version/VERSION. An agent
    has shipped everything up to the newest, so it is bumped only for shipped files changed since, never since its own
    last bump."""
    # The subject alone: a body line that reads "Version 1.0.2" never makes a deploy commit.
    out = git('log', '--format=%H %s', '--', 'src/internal/version/VERSION')
    return [line.split(' ', 1)[0] for line in out.splitlines() if re.fullmatch(r'\S+ Version [0-9]+\.[0-9]+\.[0-9]+', line)]
def shipped_names(paths, a, b):
    """Which of these files changed from a to b. An agent's CHANGELOG.md is the bump's own record."""
    names = [n for n in git('diff', '--name-only', a, b, '--', *paths).splitlines() if Path(n).name != 'CHANGELOG.md'] if paths else []
    return [n for n in names if Path(n).name not in PACKERS or commands(at(a, n)) != commands(at(b, n))]
@functools.lru_cache(None)
def agents(commit):
    """The folders below src/agents that hold an agent as of a commit."""
    names = git('ls-tree', '-r', '--name-only', commit, '--', 'src/agents/').splitlines()
    return {os.path.dirname(name).removeprefix('src/agents/') for name in names if os.path.basename(name) == 'agent.json'}
@functools.lru_cache(None)
def moves(a, b):
    """Where the agents that b holds and a does not come from: the folder most of their files had at a, by git's rename
    detection, or None when no file tells and an agent of a is gone without a trace: it may be this one. A new agent has no entry."""
    gone, came, votes = agents(a) - agents(b), agents(b) - agents(a), collections.Counter()
    if gone and came:
        for line in git('diff', '--find-renames', '--diff-filter=R', '--name-status', a, b, '--', 'src/agents/').splitlines():
            old, new = line.split('\t')[1:]
            votes.update((now, was) for now in came for was in gone if new.startswith(f'src/agents/{now}/') and old.startswith(f'src/agents/{was}/'))
    found = {}
    for (now, was), _ in votes.most_common():
        found.setdefault(now, was)
    return {now: None for now in came if gone - set(found.values())} | found
def before(rel, a, b='HEAD'):
    """The folder that an agent of b had at a: its own, another when it was renamed, '' when it is new, None when nobody can tell."""
    return rel if rel in agents(a) else moves(a, b).get(rel, '')
def release(rel, commit):
    """An agent's version and released lines as of a commit, as they are written there: a reformat counts as a change too."""
    return re.findall(r'^\s*"(?:version|released)"\s*:.*', at(commit, f'src/agents/{rel}/agent.json') or '', re.M)
def last_bump(rp, window='HEAD'):
    """The newest commit of the window that changed an agent's version or released; its first commit is one."""
    return git('log', '-1', '--format=%H', '-G^\\s*"(version|released)"\\s*:', window, '--', rp).strip()
def counted_from(rel, deploy):
    """The commit an agent's changes count from: the newest deploy or, when the agent is new since, the landing that brought it:
    the first state of main with it, by main's log. Only this checkout has that log, and its entries expire (after 90 days
    unless git is told otherwise). When it does not reach back to a main without the agent, every commit since the agent's
    first counts: too many rather than too few."""
    if before(rel, deploy) != '':
        return deploy
    rp, landing = f'src/agents/{rel}/agent.json', ''
    for tip in git('reflog', 'show', '--format=%H', 'main').split():
        if rel not in agents(tip):
            return landing and last_bump(rp, f'{landing}..HEAD') or landing or last_bump(rp)
        landing = tip
    return last_bump(rp)
def changelog_head(rel):
    """The top version heading of the agent's own CHANGELOG.md: None without the file, '' without a heading."""
    path = AG / rel / 'CHANGELOG.md'
    if not path.is_file():
        return None
    found = re.search(r'^## (\S+)', path.read_text(), re.M)
    return found[1] if found else ''
def subjects(rel):
    """The window's commit subjects for what this agent ships, newest first: the draft for its note."""
    deploys = deploy_commits()
    if not deploys:
        return
    # A bump missed in the previous deploy window (--accept-missed) has its commits there, not after the newest deploy.
    start = counted_from(rel, deploys[0])
    for start in [start] if start != deploys[0] else deploys[:2]:
        # What a renamed agent shipped from its old folder is part of its story.
        was = before(rel, start)
        paths = shipped(rel) + (shipped(was, start) if was and was != rel else [])
        found = [line.split(' ', 1) for line in git('log', '--format=%H %s', f'{start}..HEAD', '--', *paths).splitlines()]
        found = [subject for commit, subject in found if shipped_names(paths, f'{commit}~1', commit)]
        if found:
            print('\n'.join(found)); return
def plan():
    deploys = deploy_commits()
    baseline = deploys[0] if deploys else ''
    previous = deploys[1] if len(deploys) > 1 else ''
    accept = os.environ.get('AV_ACCEPT_MISSED') == '1'
    for path in manifests():
        rel = str(path.parent.relative_to(AG))
        text = path.read_text()
        data = json.loads(text)
        have_v, have_r = 'version' in data, 'released' in data
        if not (have_v and have_r) and not seed:
            print(f'refuse\t{rel}\tlacks {"version" if not have_v else "released"}; --seed writes the first pair')
            continue
        if not have_v:
            print(f'seed\t{rel}\t-\t1.0.0'); continue
        if not have_r:
            print(f'stamp\t{rel}\t{data["version"]}\t{data["version"]}'); continue
        if not (VER.search(text) and REL.search(text)):
            print(f'refuse\t{rel}\tagent.json does not start a line each with version and released, where the bump reads and writes them'); continue
        rp = str(path.relative_to(repo))
        # The pair moves together: the last bump is the newest commit that changed either line.
        last = last_bump(rp)
        if not last:
            print(f'refuse\t{rel}\tno commit changed its version'); continue
        if not baseline:
            print(f'refuse\t{rel}\tno deploy commit (Version X.Y.Z) to measure from'); continue
        shown = git('show', '--format=', '-U0', last, '--', rp)
        changed = lambda key: re.search(r'^[+-]\s*"' + key + r'"\s*:', shown, re.M) is not None
        # A reformat of either line counts as a change here, so it is a bump: the pair is only ever moved by the bump.
        first_stamp = re.search(r'^\+\s*"released"\s*:', shown, re.M) and not re.search(r'^-\s*"released"\s*:', shown, re.M)
        # A second bump on the same UTC day leaves released as it was: that day is still right.
        same_day = datetime.datetime.fromtimestamp(int(git('show', '-s', '--format=%ct', last).strip()), datetime.timezone.utc).strftime('%Y-%m-%d') == json.loads(git('show', f'{last}:{rp}')).get('released')
        if changed('version') and not changed('released') and not same_day:
            print(f'refuse\t{rel}\tcommit {last[:8]} changed version without released: the pair must move together'); continue
        if changed('released') and not changed('version') and not first_stamp:
            print(f'refuse\t{rel}\tcommit {last[:8]} changed released without version: the pair must move together'); continue
        paths, start = shipped(rel), counted_from(rel, baseline)
        if not paths:
            print(f'refuse\t{rel}\tno package.sh names its agent.json, so what it ships is unknown'); continue
        names = shipped_names(paths, start, 'HEAD')
        # A bump must never be missed silently: shipped changes in the previous deploy window without a version or
        # released change in that same window (an older script, a hand-made Version commit) were lost to the baseline.
        # What the agent shipped then is what counts: one that did not exist missed nothing, nor did one that took a file
        # up later miss that file's change. One renamed there keeps the release it had under its old name. When nobody can tell
        # where it came from, it went into that window with the release it was brought with, and it counts as changed.
        was = before(rel, previous, baseline) if previous else ''
        brought = was is None and git('log', '-1', '--diff-filter=A', '--format=%H', f'{previous}..{baseline}', '--', rp).strip()
        entered = release(was, previous) if was else release(rel, brought) if brought else []
        missed = bool(entered and entered == release(rel, baseline) and shipped_names(shipped(rel, baseline), previous, baseline))
        if missed and was and not accept:
            print(f'refuse\t{rel}\tmissed bump: shipped files changed in {previous[:8]}..{baseline[:8]} with no version or released change; --accept-missed bumps it now'); continue
        if missed:
            names = names or ['(missed in the previous deploy window)']
        if names:
            # The agent's own changelog must stand at the version being left, or the new entry would sit on a gap.
            head = changelog_head(rel)
            if head is None:
                print(f'refuse\t{rel}\thas no CHANGELOG.md beside its agent.json (version {data["version"]}): write it by hand first'); continue
            if head != data['version']:
                print(f'refuse\t{rel}\tCHANGELOG.md head is {head or "missing"}, agent.json version is {data["version"]}: bring the changelog to {data["version"]} by hand first'); continue
            major, minor, patch = data['version'].split('.')
            print(f'bump\t{rel}\t{data["version"]}\t{major}.{minor}.{int(patch) + 1}')
def edit(path, new):
    text = Path(path).read_text()
    if VER.search(text):
        text = VER.sub(lambda m: m[1] + json.dumps(new), text, 1)
    elif new != '-':
        text = re.sub(r'^(\s*"description"\s*:.*\n)', lambda m: m[1] + f'  "version": {json.dumps(new)},\n', text, 1, re.M)
    line = f'"released": "{today}"'
    if REL.search(text):
        text = REL.sub(lambda m: m[1] + json.dumps(today), text, 1)
    else:
        text = re.sub(r'^(\s*"version"\s*:.*\n)', lambda m: m[1] + f'  {line},\n', text, 1, re.M)
    json.loads(text)
    sys.stdout.write(text)
if mode == 'plan':
    plan()
elif mode == 'ship':
    print('\n'.join(shipped(sys.argv[5], '') or sys.exit(f'no package.sh names src/agents/{sys.argv[5]}/agent.json')))
elif mode == 'subjects':
    subjects(sys.argv[5])
else:
    edit(sys.argv[5], sys.argv[6])
PYEOF

clean() { [[ -z $(g status --porcelain -- "$1") ]] || refuse "$1 has uncommitted changes"; }
bumped() { # version-file label: prints PATCH+1; refuses anything but X.Y.Z
  local cur; cur=$(tr -d '[:space:]' <"$REPO/$1" 2>/dev/null)
  [[ $cur =~ ^([0-9]+)\.([0-9]+)\.([0-9]+)$ ]] || refuse "$2 is '$cur', not X.Y.Z"
  echo "${BASH_REMATCH[1]}.${BASH_REMATCH[2]}.$((10#${BASH_REMATCH[3]} + 1))"
}
fresh() { ! grep -qE "^## ${2//./\\.}( |$)" "$REPO/$1" || refuse "$1 already has a '## $2' heading"; }
lines() { # what text [list]: one or two lines, none blank; with list also up to ten that all begin with "- "
  local line list=${3-} n=0
  while IFS= read -r line; do
    n=$((n + 1)); [[ $line == '- '* ]] || list=
  done <<<"$2"
  if [[ $list ]]; then
    ((n <= 10)) || refuse "$1 is a list of more than ten lines"
    while IFS= read -r line; do
      [[ $line == *[![:space:]-]* ]] || refuse "$1 has an empty item"
      [[ ! $line =~ ^-\ +#{1,6}(\ |$) ]] || refuse "$1 has a line that is a Markdown heading ('${line:0:20}')"
    done <<<"$2"
    return
  fi
  [[ $2 != *$'\n'*$'\n'* ]] || refuse "$1 has more than two lines${3:+, and not every one begins with '- '}"
  [[ $2 != *$'\n'* || ( -n ${2%%$'\n'*} && -n ${2#*$'\n'} ) ]] || refuse "$1 has a blank line"
  while IFS= read -r line; do
    [[ ! $line =~ ^#{1,6}(\ |$) ]] || refuse "$1 has a line that is a Markdown heading ('${line:0:20}'): it would read as an entry"
  done <<<"$2"
}

if [[ -n $ship ]]; then
  python3 -I -c "$AV_PY" "$REPO" ship 0 "$(date -u +%F)" "$ship"; exit $?
fi
if ((plan_only)); then
  rows=$(AV_ACCEPT_MISSED=$accept_missed python3 -I -c "$AV_PY" "$REPO" plan "$seed" "$(date -u +%F)") || exit $?
  while IFS=$'\t' read -r kind rel old new; do
    [[ -n $kind ]] || continue
    printf '%s\t%s\t%s%s\n' "$kind" "$rel" "$old" "${new:+$'\t'$new}"
    [[ $kind == bump ]] || continue
    echo "  note: --agent-note=$rel='<one or two lines for src/agents/$rel/CHANGELOG.md, ## $new>'"
    python3 -I -c "$AV_PY" "$REPO" subjects "$seed" "$(date -u +%F)" "$rel" | sed 's/^/  draft: /'
  done <<<"$rows"
  exit 0
fi
[[ $(g symbolic-ref -q --short HEAD) == main ]] || refuse "$REPO is not on main"
clean "$V"
next=$(bumped "$V" VERSION) || exit 1
cl=CHANGELOG.${next%.*}.md
[[ -f $REPO/$cl ]] || refuse "no $cl for VERSION $(tr -d '[:space:]' <"$REPO/$V"): start a new line's changelog by hand"
clean "$cl"
last=$(g log -1 --format=%H -- "$V")
[[ -n $last ]] || refuse "no commit has changed $V"
count=$(g rev-list --count "$last..HEAD")
((count > 0)) || refuse "no commit since the last VERSION change (${last:0:8})"
fresh "$cl" "$next"
# The pack is bumped only for a change to the agents themselves.
agents=$(g diff --name-only "$last" HEAD -- src/agents/ "${PACK_SKIP[@]}")
anext=""
if [[ -n $agents && -n $(g diff --name-only "$last" HEAD -- "$AV") ]]; then
  ((!have_asummary)) || refuse "--agents-summary given, but the window already sets $AV ($(tr -d '[:space:]' <"$REPO/$AV")): the pack is not bumped again"
elif [[ -n $agents ]]; then
  [[ -f $REPO/$AV ]] || refuse "no $AV for the agents change"
  [[ -f $REPO/$ACL ]] || refuse "no $ACL for the agents change: start it by hand"
  clean "$AV"; clean "$ACL"
  anext=$(bumped "$AV" "$AV") || exit 1
  fresh "$ACL" "$anext"
elif ((have_asummary)); then
  refuse "--agents-summary given, but no commit since ${last:0:8} changed src/agents/: the pack is not bumped (a bundled client change bumps only the agents that bundle it); drop --agents-summary"
fi
# Each bundled agent's own bump, planned before anything is written.
utoday=$(date -u +%F)
plan=$(AV_ACCEPT_MISSED=$accept_missed python3 -I -c "$AV_PY" "$REPO" plan "$seed" "$utoday") || refuse "cannot plan the per-agent bumps"
agent_rel=() agent_new=() agent_line=() note_rel=() note_new=()
while IFS=$'\t' read -r kind rel old new; do
  [[ -n $kind ]] || continue
  case $kind in
    refuse) refuse "agent $rel $old" ;;
    *) clean "src/agents/$rel/agent.json"; agent_rel+=("$rel"); agent_new+=("$new"); agent_line+=("$rel $kind ${old/#-/none}→$new")
       # Only a bump writes a changelog entry; the plan has already held its changelog head to the old version.
       if [[ $kind == bump ]]; then
         [[ -n ${note[$rel]+x} && -n ${note[$rel]//[[:space:]]/} ]] || {
           echo "deploy-bump refused: --agent-note=$rel='<one or two lines>' is required: agent $rel is bumped $old→$new; its commits:" >&2
           # A note under another key (src/agents/ai, ai/) is named, so the mismatch shows.
           ((${#note[@]} == 0)) || echo "  notes given for: $(printf '%q\n' "${!note[@]}" | LC_ALL=C sort | tr '\n' ' ')" >&2
           python3 -I -c "$AV_PY" "$REPO" subjects "$seed" "$utoday" "$rel" | sed 's/^/  /' >&2
           exit 1; }
         lines "the note for agent $rel" "${note[$rel]}"
         clean "src/agents/$rel/CHANGELOG.md"; fresh "src/agents/$rel/CHANGELOG.md" "$new"
         note_rel+=("$rel"); note_new+=("$new")
       fi ;;
  esac
done <<<"$plan"
for rel in "${!note[@]}"; do
  [[ " ${note_rel[*]} " == *" $rel "* ]] || refuse "--agent-note given for agent $rel, which this deploy does not bump"
done
if ((!have_summary)) || [[ -z ${summary//[[:space:]]/} ]]; then
  echo "deploy-bump refused: --summary='<one or two lines, or a list>' is required; the $count commits since ${last:0:8}:" >&2
  g log --format='  %s' "$last..HEAD" >&2
  exit 1
fi
lines "the summary" "$summary" list
if [[ -n $anext ]]; then
  if ((!have_asummary)) || [[ -z ${asummary//[[:space:]]/} ]]; then
    echo "deploy-bump refused: --agents-summary='<one or two lines>' is required: the window changed src/agents/; its commits:" >&2
    g log --format='  %s' "$last..HEAD" -- src/agents/ "${PACK_SKIP[@]}" >&2
    exit 1
  fi
  lines "the agents summary" "$asummary"
fi

# Compute every file first, then rename each into place.
files=("$V" "$cl") tmps=()
[[ -n $anext ]] && files+=("$AV" "$ACL")
nbase=${#files[@]}
for rel in "${agent_rel[@]}"; do files+=("src/agents/$rel/agent.json"); done
ncl=${#files[@]}
for rel in "${note_rel[@]}"; do files+=("src/agents/$rel/CHANGELOG.md"); done
trap 'rm -f "${tmps[@]}"' EXIT
for f in "${files[@]}"; do
  t=$(mktemp "$REPO/$f.XXXXXX") || refuse "cannot write temporary files"
  tmps+=("$t")
done
entry() { # changelog heading text out; the text goes through the environment: awk -v would turn "\n" into a newline
  DB_HEAD=$2 DB_SUMMARY=$3 awk '
    !done && /^## / { print ENVIRON["DB_HEAD"]; print ""; print ENVIRON["DB_SUMMARY"]; print ""; done=1 } { print }
    END { if (!done) { print ""; print ENVIRON["DB_HEAD"]; print ""; print ENVIRON["DB_SUMMARY"] } }' "$REPO/$1" >"$4"
}
today=$(date +%F)
{ printf '%s\n' "$next" >"${tmps[0]}" && entry "$cl" "## $next — $today" "$summary" "${tmps[1]}"; } || refuse "cannot build the bus entry"
if [[ -n $anext ]]; then
  { printf '%s\n' "$anext" >"${tmps[2]}" && entry "$ACL" "## $anext — $today" "$asummary" "${tmps[3]}"; } || refuse "cannot build the agents entry"
fi
for i in "${!agent_rel[@]}"; do
  python3 -I -c "$AV_PY" "$REPO" edit "$seed" "$utoday" "$REPO/${files[nbase+i]}" "${agent_new[i]}" >"${tmps[nbase+i]}" || refuse "cannot write ${files[nbase+i]}"
done
for i in "${!note_rel[@]}"; do
  entry "${files[ncl+i]}" "## ${note_new[i]}" "${note[${note_rel[i]}]}" "${tmps[ncl+i]}" || refuse "cannot build the entry for agent ${note_rel[i]}"
done
restore() { g checkout -q HEAD -- "${files[@]}"; }
for i in "${!files[@]}"; do
  chmod --reference="$REPO/${files[i]}" "${tmps[i]}"
  mv "${tmps[i]}" "$REPO/${files[i]}" || { restore; refuse "cannot rename ${files[i]} into place"; }
done
if ! g commit -q -m "Version $next" -- "${files[@]}"; then
  restore
  echo "deploy-bump failed: the commit was refused; ${files[*]} are restored" >&2
  exit 2
fi
echo "deploy-bump: $next${anext:+ and agent pack $anext} committed $(g rev-parse --short HEAD) for $count commits since ${last:0:8}"
if ((${#agent_line[@]})); then printf 'deploy-bump agent: %s\n' "${agent_line[@]}"; fi
exit 0
