#!/usr/bin/env python3
"""The mutants of deploy-bump-core-test.sh (from T-44): each must make the suite fail on an assertion (a FAIL line), never on a crash.
Run: python3 .ai-team/tests/deploy-bump-core-mutants.py [script]   (default .ai-team/deploy-bump.sh). Exit 1 when a mutant survives,
its pattern is not found exactly once, or it does not parse."""
import os, subprocess, sys, tempfile
HERE = os.path.dirname(os.path.abspath(__file__))
SCRIPT = os.path.abspath(sys.argv[1]) if len(sys.argv) > 1 else os.path.join(HERE, '..', 'deploy-bump.sh')
TEST = os.path.join(HERE, 'deploy-bump-core-test.sh')
TMP = '/usr/local/src/ai-agent-bus/tmp'
D = [('main not required', 'refuse "$REPO is not on main"', 'true'),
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
base = open(SCRIPT).read(); bad = 0
for name, a, b in D:
    if base.count(a) != 1:
        print(f'{name}: PATTERN found {base.count(a)} times, want 1'); bad += 1; continue
    fd, path = tempfile.mkstemp(prefix='deploy-bump-mutant.', dir=TMP)
    try:
        with os.fdopen(fd, 'w') as f: f.write(base.replace(a, b))
        os.chmod(path, 0o755)
        if subprocess.run(['bash', '-n', path], capture_output=True).returncode:
            print(f'{name}: DOES NOT PARSE'); bad += 1; continue
        r = subprocess.run(['bash', TEST, path], capture_output=True, text=True, timeout=300)
        fails = [l for l in r.stdout.splitlines() if l.startswith('FAIL')]
        killed = r.returncode != 0 and bool(fails)
        bad += not killed
        print(f'{name}: {"killed" if killed else "SURVIVED"} rc={r.returncode} fails={len(fails)} {fails[0][:110] if fails else ""}')
    finally:
        os.unlink(path)
print(f'{len(D)} mutants, {bad} not killed'); sys.exit(1 if bad else 0)
