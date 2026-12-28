#!/usr/bin/env python3
"""Require each gate mutation to parse and fail its named fixture assertion.

Run: python3 .ai-team/tests/gate-mutants.py [directory holding gate.sh and gate-lock.sh]
"""
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile


HERE = Path(__file__).resolve().parent
TREE = HERE.parent.parent
TEST = HERE / 'gate-test.sh'
COMPLETE = 'gate cases complete'
AGENT_ANSWER = "grep -qx '  agent pack only: checks that own no changed path are skipped'"
MUTANTS = (
    (
        'the docs route checks links only',
        'python3 -B src/smoke-fast.py go_checks --docs)',
        'python3 -B src/check-links.py)',
        'docs-probe-red',
    ),
    (
        'the docs route checks links and markers only',
        'python3 -B src/smoke-fast.py go_checks --docs)',
        'python3 -B src/check-links.py && python3 -B src/check-markers.py)',
        'docs-probe-red',
    ),
    (
        'the docs route runs the whole go_checks list',
        'src/smoke-fast.py go_checks --docs)',
        'src/smoke-fast.py go_checks)',
        'docs',
    ),
    (
        "the docs commands see the gate's bus variables",
        'unset "${!AGENT_BUS_@}" && ',
        '',
        'docs-env',
    ),
    (
        'a red docs check lands',
        '((rc == 0)) || receipt red "docs-only check',
        'true || receipt red "docs-only check',
        'marker',
    ),
    (
        'T-88 rename hides the source path',
        'g diff --name-only -z --no-renames "$base" HEAD --',
        'g diff --name-only -z "$base" HEAD --',
        'docs-rename',
    ),
    (
        'T-88 a symlink counts as prose',
        "''|100644|100755) ;;",
        "''|100644|100755|120000) ;;",
        'docs-symlink',
    ),
    (
        'T-88 non-Markdown counts as prose',
        'if [[ $f != *.md ]] || ! regular_docs_path',
        'if false && ! regular_docs_path',
        'code-only',
    ),
    (
        'T-88 an empty diff runs a check',
        'if ((${#paths[@]} == 0)); then',
        'if false; then',
        'empty',
    ),
    (
        'T-44 retired bump accepted',
        '((bump)) && receipt refused "bump is retired',
        '((0)) && receipt refused "bump is retired',
        'bump',
    ),
    (
        'T-44 line without stable accepted',
        '((!stable)) && [[ -n $note ]] && receipt refused',
        'false && receipt refused',
        'line',
    ),
    (
        'J117 agent answer never read',
        AGENT_ANSWER,
        "grep -qx 'never'",
        'agents-one',
    ),
    (
        'J117 selector status ignored',
        '--out "$log.normal" 2>&1) \\\n      && grep',
        '--out "$log.normal" 2>&1; true) \\\n      && grep',
        'aerr',
    ),
    (
        'J231 empty body accepted',
        '[[ -n ${branch:-} ]] || {',
        'true || {',
        'empty-body',
    ),
    (
        'J231 missing branch accepted',
        '|| receipt refused "no local branch \'$branch\'"',
        '|| true',
        'no-branch',
    ),
    (
        'J231 rebase conflict ignored',
        'if ! g rebase -q main >>"$log" 2>&1; then',
        'if ! g rebase -q main >>"$log" 2>&1 && false; then',
        'conflict',
    ),
    (
        'J231 nothing to land accepted',
        '[[ -n $(g log --oneline main..HEAD) ]] ||',
        'true ||',
        'nothing',
    ),
    (
        'J231 no second cycle',
        'cycle; [[ $? == 2 ]] && { echo "== main moved, second cycle" >>"$log"; cycle; }',
        'cycle',
        'moving',
    ),
    (
        'J231 stable takes any X.Y.Z',
        r'[[ $bv =~ ^([0-9]+)\.([0-9]+)\.0$ ]]',
        r'[[ $bv =~ ^([0-9]+)\.([0-9]+)\.[0-9]+$ ]]',
        'stable-patch',
    ),
    (
        'J231 stable takes a lower minor',
        '(10#$bmaj == 10#$mmaj && 10#$bmin > 10#$mmin)',
        '(10#$bmaj == 10#$mmaj && 10#$bmin >= 10#$mmin)',
        'stable-lower',
    ),
    (
        'J231 stable takes a lower major',
        '((10#$bmaj > 10#$mmaj ||',
        '((10#$bmaj != 10#$mmaj ||',
        'stable-major',
    ),
    (
        'J231 stable takes several commits',
        '[[ $(g rev-list --count main..HEAD) == 1 ]] ||',
        'true ||',
        'stable-two',
    ),
    (
        'J231 stable heading need not end the word',
        r'grep -qE "^## ${bv//./\\.}( |\$)"',
        r'grep -qE "^## ${bv//./\\.}"',
        'stable-heading',
    ),
    (
        'the gate accepts a green retry',
        '(cd "$WT" && $SMOKE) >>"$log" 2>&1; rc=$?',
        '(cd "$WT" && $SMOKE) >>"$log" 2>&1 || (cd "$WT" && $SMOKE) >>"$log" 2>&1; rc=$?',
        'plain-red',
    ),
    (
        'J231 stable takes no line',
        '((stable)) && [[ -z $note ]] && receipt refused "stable needs',
        'false && receipt refused "stable needs',
        'stable-noline',
    ),
    (
        'ff-merge refusal read as main moving',
        '[[ $(git -C "$REPO" rev-parse main) == "$base" ]] && receipt failed "ff-merge refused',
        'false && receipt failed "ff-merge refused',
        'dirty',
    ),
    (
        'J117 Go warm-up never skipped',
        '((agents_only)) || (cd',
        '((0)) || (cd',
        'agents-one',
    ),
    (
        'the smoke time includes the wait for the lock',
        'secs=$((SECONDS - t0 - waited))',
        'secs=$((SECONDS - t0))',
        'lock-wait',
    ),
    (
        'the receipt does not name the wait',
        '((waited == 0)) || wait_note=',
        '((1)) || wait_note=',
        'lock-wait',
    ),
    (
        'the receipt names a wait of 0 s',
        '((waited == 0)) || wait_note=',
        'wait_note=',
        'no-lock-wait',
    ),
    (
        'a red receipt does not name the wait',
        'smoke ($SMOKE) rc=$rc (${secs}s${wait_note}, log',
        'smoke ($SMOKE) rc=$rc (${secs}s, log',
        'lock-wait-red',
    ),
)


def run_suite(scripts):
    return subprocess.run(
        ['bash', str(TEST), str(scripts)], capture_output=True, text=True, timeout=120,
    )


def main(scripts):
    baseline = run_suite(scripts)
    if baseline.returncode != 0 or COMPLETE not in baseline.stdout.splitlines():
        print('gate suite baseline failed', file=sys.stderr)
        print(baseline.stdout + baseline.stderr, file=sys.stderr)
        return 1

    source = (scripts / 'gate.sh').read_text()
    scratch = TREE / 'tmp'
    scratch.mkdir(exist_ok=True)
    failures = 0
    with tempfile.TemporaryDirectory(prefix='gate-mutants.', dir=scratch) as temp:
        directory = Path(temp)
        shutil.copyfile(scripts / 'gate-lock.sh', directory / 'gate-lock.sh')
        for name, before, after, test_case in MUTANTS:
            matches = source.count(before)
            if matches != 1:
                print(f'{name}: expected one mutation site, found {matches}')
                failures += 1
                continue
            mutant = directory / 'gate.sh'
            mutant.write_text(source.replace(before, after))
            syntax = subprocess.run(['bash', '-n', str(mutant)], capture_output=True, text=True)
            if syntax.returncode != 0:
                print(f'{name}: did not parse: {syntax.stderr.strip()}')
                failures += 1
                continue
            result = run_suite(directory)
            lines = result.stdout.splitlines()
            assertion = next((line for line in lines if line.startswith(f'FAIL {test_case}:')), '')
            if result.returncode == 1 and COMPLETE in lines and assertion:
                print(f'{name}: killed by {assertion}')
            else:
                print(f'{name}: expected FAIL {test_case}:, got exit {result.returncode}')
                print(result.stdout + result.stderr, end='')
                failures += 1

    print(f'{len(MUTANTS)} mutants, {failures} not killed')
    return int(bool(failures))


if __name__ == '__main__':
    sys.exit(main(Path(sys.argv[1]).resolve() if len(sys.argv) > 1 else HERE.parent))
