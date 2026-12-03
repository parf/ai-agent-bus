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
        'J130 .claude Markdown excluded',
        r'^(Plans|\.claude)/.+\.md$',
        r'^Plans/.+\.md$',
        'claude-docs',
    ),
    (
        'J121 source treated as docs pages',
        r'^docs/.+\.md$',
        r'^(docs/.+\.md|src/.+)$',
        'code-only',
    ),
    (
        'J121 rename hides the source path',
        'g diff --name-only --no-renames main HEAD --',
        'g diff --name-only main HEAD --',
        'docs-rename',
    ),
    (
        'J121 skip selector for mixed docs',
        'if ((docs_only && (!doc_pages || ${#non_docs[@]}))); then',
        'if ((docs_only && !doc_pages)); then',
        'mixed-docs-selected',
    ),
    (
        'J121 allow a missing Go test',
        'if ! grep -q "^--- PASS: $name (" <<<"$output"; then',
        'if false; then',
        'docs-go-renamed',
    ),
    (
        'J121 allow an empty agent guide run',
        "if ! grep -Eq '^passed [1-9][0-9]*, failed 0, skipped [0-9]+$' <<<\"$output\"; then",
        'if false; then',
        'docs-guide-empty',
    ),
    (
        'LICENSE treated as docs only',
        '$f != LICENSE.md',
        '$f != NOTLICENSE.md',
        'selyes LICENSE.md=l',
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
        'J117 Go warm-up never skipped',
        '((agents_only)) || (cd',
        '((0)) || (cd',
        'agents-one',
    ),
    (
        'J117 skipped checks named',
        '$2 != "skip" { print $1 }',
        '{ print $1 }',
        'agents-one',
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
