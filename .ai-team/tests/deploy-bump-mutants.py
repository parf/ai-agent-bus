#!/usr/bin/env python3
"""The mutants of deploy-bump.sh, by the test that must catch them: each must make it fail on an assertion (a FAIL line), never on a crash.
Run under your own slow hold on smoke-gate: python3 -B .ai-team/tests/deploy-bump-mutants.py [script]   (default .ai-team/deploy-bump.sh;
under a minute). Exit 1 when a mutant survives, its pattern is not found exactly once, or it does not parse."""
import os, subprocess, sys, tempfile
from concurrent.futures import ThreadPoolExecutor
HERE = os.path.dirname(os.path.abspath(__file__))
SCRIPT = os.path.abspath(sys.argv[1]) if len(sys.argv) > 1 else os.path.join(HERE, '..', 'deploy-bump.sh')
TMP = '/usr/local/src/ai-agent-bus/tmp'
# The bus and the pack: deploy-bump-core-test.sh.
CORE = [('main not required', 'refuse "$REPO is not on main"', 'true'),
     ('dirty file accepted', 'clean() { [[ -z $(g status --porcelain -- "$1") ]] || refuse', 'clean() { true || refuse'),
     ('missing changelog accepted', '[[ -f $REPO/$cl ]] || refuse', 'true || refuse'),
     ('empty window accepted', '((count > 0)) || refuse', '((1)) || refuse'),
     ('summary optional', 'if ((!have_summary)) || [[ -z ${summary//[[:space:]]/} ]]; then', 'if false; then'),
     ('long summary accepted', '|| refuse "$1 has more than two lines"', '|| true'),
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
AGENTS = [('a new agent refused as missed', 'bool(previous and start == baseline and', 'bool(previous and'),
     ('an agent that was there not refused', 'bool(previous and start == baseline and', 'bool(False and'),
     ('a new agent counted from the deploy before it', '    if held(deploy):\n        return deploy', '    return deploy'),
     ('a new agent counted from its first commit', '        landing = tip\n', '        pass\n'),
     ('a hand bump after the landing counted again', "landing and last_bump(rp, f'{landing}..HEAD') or landing", 'landing'),
     ('a log that starts too late counts nothing', '        landing = tip\n    return last_bump(rp)', '        landing = tip\n    return landing'),
     ('the draft of a new agent starts too early', 'for start in [start] if start != deploys[0] else deploys[:2]:', 'for start in deploys[:2]:')]
SUITES = {'deploy-bump-core-test.sh': CORE, 'deploy-bump-av1-test.sh': AGENTS}
base = open(SCRIPT).read()
def run(test, name, a, b):
    if base.count(a) != 1:
        return f'{name}: PATTERN found {base.count(a)} times, want 1'
    fd, path = tempfile.mkstemp(prefix='deploy-bump-mutant.', dir=TMP)
    try:
        with os.fdopen(fd, 'w') as f: f.write(base.replace(a, b))
        os.chmod(path, 0o755)
        if subprocess.run(['bash', '-n', path], capture_output=True).returncode:
            return f'{name}: DOES NOT PARSE'
        r = subprocess.run(['bash', os.path.join(HERE, test), path], capture_output=True, text=True, timeout=300)
        fails = [l for l in r.stdout.splitlines() if l.startswith('FAIL')]
        # A crash of the embedded Python also makes FAIL lines; only a mutant that runs shows that the test looks.
        crashed = 'Traceback' in r.stdout + r.stderr
        return f'{name}: {"CRASHED" if crashed else "killed" if r.returncode and fails else "SURVIVED"} rc={r.returncode} fails={len(fails)} {fails[0][:110] if fails else ""}'
    finally:
        os.unlink(path)
with ThreadPoolExecutor(8) as pool:
    told = list(pool.map(lambda m: run(*m), [(test, *m) for test, mutants in SUITES.items() for m in mutants]))
bad = sum(': killed ' not in line for line in told)
print('\n'.join(told)); print(f'{len(told)} mutants, {bad} not killed'); sys.exit(1 if bad else 0)
