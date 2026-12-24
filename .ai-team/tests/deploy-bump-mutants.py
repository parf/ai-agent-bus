#!/usr/bin/env python3
"""The mutants of deploy-bump.sh, by the test that must catch them: each must make it fail on an assertion (a FAIL line), never on a crash.
Run under your own slow hold on smoke-gate: python3 -B .ai-team/tests/deploy-bump-mutants.py [script]   (default .ai-team/deploy-bump.sh;
about two minutes). Exit 1 when a mutant survives, its pattern is not found exactly once, it does not parse, or the script itself fails
a test. --check looks only for the patterns and the parsing, runs no test and needs no hold. No mutant may name a real checkout by its path."""
import os, subprocess, sys, tempfile
from concurrent.futures import ThreadPoolExecutor
HERE = os.path.dirname(os.path.abspath(__file__))
CHECK, ARGS = '--check' in sys.argv, [a for a in sys.argv[1:] if a != '--check']
SCRIPT = os.path.abspath(ARGS[0]) if ARGS else os.path.join(HERE, '..', 'deploy-bump.sh')
TMP = os.path.join(HERE, '..', '..', 'tmp')
os.makedirs(TMP, exist_ok=True)
# The bus, the pack and the checkout it works on: deploy-bump-core-test.sh.
CORE = [('works on the checkout the script lies in', 'REPO=$(git rev-parse', 'REPO=$(git -C "$(dirname "${BASH_SOURCE[0]}")" rev-parse'),
     ('another checkout\'s script accepted', '[[ $REPO == "$own" ]] ||', 'true ||'),
     ('a copy takes the checkout around it', 'own=$(cd -P "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)', 'own=$(git -C "$(dirname "${BASH_SOURCE[0]}")" rev-parse --show-toplevel)'),
     ('git\'s variables choose the checkout', 'unset $(git rev-parse --local-env-vars)', ':'),
     ('the old variable passed over', '[[ -z ${DEPLOY_REPO+x} ]] ||', 'true ||'),
     ('main not required', 'refuse "$REPO is not on main"', 'true'),
     ('dirty file accepted', 'clean() { [[ -z $(g status --porcelain -- "$1") ]] || refuse', 'clean() { true || refuse'),
     ('missing changelog accepted', '[[ -f $REPO/$cl ]] || refuse', 'true || refuse'),
     ('empty window accepted', '((count > 0)) || refuse', '((1)) || refuse'),
     ('summary optional', 'if ((!have_summary)) || [[ -z ${summary//[[:space:]]/} ]]; then', 'if false; then'),
     ('long summary accepted', '|| refuse "$1 has more than two lines${3:+, and not every one begins with \'- \'}"', '|| true'),
     ('no list taken', 'lines "the summary" "$summary" list', 'lines "the summary" "$summary"'),
     ('a list of eleven', '((n <= 10))', '((n <= 11))'),
     ('a list of nine at most', '((n <= 10))', '((n <= 9))'),
     ('plain lines in a list', "[[ $line == '- '* ]] || list=", ':'),
     ('an item without its space', "[[ $line == '- '* ]] || list=", "[[ $line == '-'* ]] || list="),
     ('a blank item', '[[ $line == *[![:space:]-]* ]] ||', 'true ||'),
     ('an item that is a heading', '[[ ! $line =~ ^-\\ +#{1,6}(\\ |$) ]] ||', 'true ||'),
     ('blank line accepted', '|| refuse "$1 has a blank line"', '|| true'),
     ('heading twice accepted', '! grep -qE', 'grep -qE'),
     ('failed commit not restored', '  restore\n  echo "deploy-bump failed', '  echo "deploy-bump failed'),
     ('summary through awk -v', 'DB_HEAD=$2 DB_SUMMARY=$3 awk \'\n    !done && /^## / { print ENVIRON["DB_HEAD"]; print ""; print ENVIRON["DB_SUMMARY"];', 'DB_HEAD=$2 DB_SUMMARY=$3 awk -v s="$3" \'\n    !done && /^## / { print ENVIRON["DB_HEAD"]; print ""; print s;'),
     ('commit sweeps the index', 'g commit -q -m "Version $next" -- "${files[@]}"', 'g add "${files[@]}" && g commit -q -m "Version $next"'),
     ('pack never bumped', 'elif [[ -n $agents ]]; then', 'elif false; then'),
     ('pack bumped without an agents change', 'agents=$(g diff --name-only "$last" HEAD -- src/agents/ "${PACK_SKIP[@]}")', 'agents=x'),
     ('pack version files count as a change', 'src/agents/ "${PACK_SKIP[@]}")\nanext', 'src/agents/)\nanext'),
     ('agents summary optional', 'if ((!have_asummary)) || [[ -z ${asummary//[[:space:]]/} ]]; then', 'if false; then'),
     ('agents summary unchecked', 'lines "the agents summary" "$asummary"', ':'),
     ('extra agents summary accepted', 'elif ((have_asummary)); then', 'elif false; then'),
     ('window-set pack VERSION bumped again', 'if [[ -n $agents && -n $(g diff --name-only "$last" HEAD -- "$AV") ]]; then', 'if false; then'),
     ('missing pack changelog accepted', '[[ -f $REPO/$ACL ]] || refuse', 'true || refuse'),
     ('success exits 1 when no agent is bumped', 'if ((${#agent_line[@]})); then printf \'deploy-bump agent: %s\\n\' "${agent_line[@]}"; fi\nexit 0', '((${#agent_line[@]})) && printf \'deploy-bump agent: %s\\n\' "${agent_line[@]}"')]
# Which agents are bumped, and from where: deploy-bump-av1-test.sh.
AGENTS = [('a missed bump passed over', 'missed = bool(entered and', 'missed = bool(False and'),
     ('a new agent counted from the deploy before it', "    if before(rel, deploy) != '':\n        return deploy", '    return deploy'),
     ('a renamed agent taken for a new one', "moves(a, b).get(rel, '')", "''"),
     ('one that could be a renamed one taken for a new one', "return {now: None for now in came if gone - set(found.values())} | found", 'return found'),
     ('a new agent beside a renamed one counted as changed', 'if gone - set(found.values())', 'if gone'),
     ('the draft leaves out what came before the move', " + (shipped(was, start) if was and was != rel else [])", ''),
     ('a move hides a missed bump', "was = before(rel, previous, baseline) if previous else ''", "was = rel if previous and rel in agents(previous) else ''"),
     ('a bump before the move overlooked', "entered = release(was, previous) if was else", "entered = release(rel, baseline) if was else"),
     ('one that could be a renamed one refused as missed', 'if missed and was and not accept:', 'if missed and not accept:'),
     ('one that could be a renamed one counted again after its bump', 'release(rel, brought) if brought', 'release(rel, baseline) if brought'),
     ('one that could be a renamed one never missed', 'release(rel, brought) if brought else []', '[]'),
     ('an agent.json on one line not named', 'if not (VER.search(text) and REL.search(text)):', 'if False:'),
     ('a new agent counted from its first commit', '        landing = tip\n', '        pass\n'),
     ('a hand bump after the landing counted again', "landing and last_bump(rp, f'{landing}..HEAD') or landing", 'landing'),
     ('a log that starts too late counts nothing', '        landing = tip\n    return last_bump(rp)', '        landing = tip\n    return landing'),
     ('the draft of a new agent starts too early', 'for start in [start] if start != deploys[0] else deploys[:2]:', 'for start in deploys[:2]:'),
     ('the smoke map read again', "    pending, found = list(named(rel, commit)), set()\n", "    pending, found = list(named(rel, commit)), set()\n    pending += [x for c in json.loads(at(commit, 'src/smoke-map.json') or '{}').get('checks', {}).values() if f'{folder}/' in c.get('paths', []) for x in c['paths'] if x.startswith('src/agents/shared/')]\n"),
     ('the whole folder counted', "    pending, found = list(named(rel, commit)), set()\n", "    pending, found = list(named(rel, commit)) + [folder], set()\n"),
     ('the picture not counted', "[f'{folder}/{picture}'] * bool(picture) + ", ''),
     ('a changed package.sh not counted', "[f'{folder}/package.sh'] * own", '[]'),
     ('a comment in a package.sh counted', "if Path(n).name not in PACKERS or commands(", "if True or commands("),
     ('a comment in package-tree.sh counted', "PACKERS = {'package.sh', 'package-tree.sh'}", "PACKERS = {'package.sh'}"),
     ('package-tree.sh never counted', "UNCOUNTED = {", "UNCOUNTED = {'src/agents/package-tree.sh', "),
     ('a file named in a comment counted', "if line.strip() and not line.lstrip().startswith('#')", 'if line.strip()'),
     ('a licence and the VERSION files counted', 'return sorted(found - UNCOUNTED)', 'return sorted(found)'),
     ('protocol.json never counted', "UNCOUNTED = {", "UNCOUNTED = {'src/agents/protocol.json', "),
     ('a further file never counted, whichever', "UNCOUNTED = {", "UNCOUNTED = {'src/agents/shared/logo.webp', "),
     ('the lock of an outside package not counted', "[f'{folder}/package.json', f'{folder}/bun.lock']", "[f'{folder}/package.json']"),
     ('an outside package not counted', "(outside(os.path.dirname(path), commit) if packages else [])", '[]'),
     ('what the runtime has taken for an outside package', " and name.split(':')[0] not in ('node', 'bun')", ''),
     ('the changelog counted', "if Path(n).name != 'CHANGELOG.md'] if paths", '] if paths'),
     ('the words of a loop not filled in', "for value in loops[variable[1]] if variable else ['']:", "for value in [] if variable else ['']:"),
     ('an unknown name passed over', "        if variable and variable[1] not in loops:\n            sys.exit(", "        if variable and variable[1] not in loops:\n            continue\n            sys.exit("),
     ('a folder above the agent counted', "if path == folder or not path.startswith('.') and not folder.startswith(f'{path}/'):", "if not path.startswith('.'):"),
     ('the pack list not read', "        if word.startswith(f'{rel}/') or ", '        if '),
     ('the shared installer not counted', "word.startswith(f'{rel}/') or '/' in rel and os.path.dirname(word) == os.path.dirname(rel)", "word.startswith(f'{rel}/')"),
     ('an import as .js not followed', "if name.endswith('.js') and at(commit, name) is None else name", 'if False else name'),
     ('an import for types counted', 'IMPORT.finditer(text) if not m[1]]', 'IMPORT.finditer(text)]'),
     ('a late import of a bundle missed', 'm[2] or m[3]', "m[2] or 'none.ts'"),
     ('a module of its own taken for a shared one', "if at(commit, f'{folder}/{n}.py') is None and", 'if'),
     ('the client of a standalone script not counted', "any(n.split('.')[0] == 'agent_bus' for n in names)", 'False'),
     ('the imports of an import missed', '            pending += imports(path, folder, commit) if', "            pending += imports(path, folder, commit) if '/shared/' not in path and"),
     ('an unknown package passed over', "        if not paths:\n            print(f'refuse", "        if False:\n            print(f'refuse"),
     ('missed by what it ships today', 'shipped_names(shipped(rel, baseline), previous, baseline)', 'shipped_names(paths, previous, baseline)')]
SUITES = {'deploy-bump-core-test.sh': CORE, 'deploy-bump-av1-test.sh': AGENTS}
base = open(SCRIPT).read()
def run(test, name, a, b):
    if base.count(a) != 1:
        return f'{name}: PATTERN found {base.count(a)} times, want 1'
    if '/usr/' in b:
        return f'{name}: NAMES A PATH'
    fd, path = tempfile.mkstemp(prefix='deploy-bump-mutant.', dir=TMP)
    try:
        with os.fdopen(fd, 'w') as f: f.write(base.replace(a, b))
        os.chmod(path, 0o755)
        if subprocess.run(['bash', '-n', path], capture_output=True).returncode:
            return f'{name}: DOES NOT PARSE'
        try:
            compile(base.replace(a, b).split("<<'PYEOF' || true\n")[1].split('\nPYEOF\n')[0], name, 'exec')
        except SyntaxError as error:
            return f'{name}: DOES NOT PARSE: {error}'
        if CHECK:
            return f'{name}: in place'
        r = subprocess.run(['bash', os.path.join(HERE, test), path], capture_output=True, text=True, timeout=300)
        fails = [l for l in r.stdout.splitlines() if l.startswith('FAIL')]
        # A crash of the embedded Python also makes FAIL lines; only a mutant that runs shows that the test looks.
        crashed = 'Traceback' in r.stdout + r.stderr
        return f'{name}: {"CRASHED" if crashed else "killed" if r.returncode and fails else "SURVIVED"} rc={r.returncode} fails={len(fails)} {fails[0][:110] if fails else ""}'
    finally:
        os.unlink(path)
with ThreadPoolExecutor(12) as pool:
    # A test that fails on the script itself would "kill" every mutant.
    for test, r in () if CHECK else zip(SUITES, pool.map(lambda t: subprocess.run(['bash', os.path.join(HERE, t), SCRIPT], capture_output=True, text=True), SUITES)):
        if r.returncode or 'FAIL' in r.stdout:
            sys.exit(f'{test} fails on the script itself, so its mutants would tell nothing')
    told = list(pool.map(lambda m: run(*m), [(test, *m) for test, mutants in SUITES.items() for m in mutants]))
good = ': in place' if CHECK else ': killed '
bad = sum(good not in line for line in told)
print('\n'.join(line for line in told if not CHECK or good not in line)); print(f'{len(told)} mutants, {bad} not {"in place; none was run" if CHECK else "killed"}'); sys.exit(1 if bad else 0)
