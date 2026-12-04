#!/usr/bin/env python3
"""Run the static essential-operation allowlist for one fast shard."""
import json
import os
from pathlib import Path
import re
import signal
import subprocess
import sys
import time

ROOT = Path(__file__).resolve().parent
FAST_BUDGET = 15
child = None

def stop(_signal, _frame):
    if child is not None:
        try: os.killpg(child.pid, signal.SIGKILL)
        except ProcessLookupError: pass
        child.wait()
    raise SystemExit(143)

def start(argv, cwd, env, stderr=subprocess.STDOUT):
    global child
    child = subprocess.Popen(argv, cwd=cwd, env=env,
                             stdout=subprocess.PIPE, stderr=stderr,
                             text=True, start_new_session=True)
    return child

def build_cargo_test(check, argv, cwd, env):
    global child
    # Ask Cargo for the executable once. Running cargo test again could wait
    # for the shared target lock or rebuild inside the test budget.
    separator = argv.index('--') if '--' in argv else len(argv)
    build = [*argv[:separator], '--no-run', '--message-format=json-render-diagnostics']
    print(f'FAST BUILD {check}: ' + ' '.join(build), flush=True)
    try:
        proc = start(build, cwd, env, stderr=subprocess.PIPE)
    except OSError as error:
        print(f'FAIL fast build {check}: {error}', flush=True)
        return None
    output, diagnostics = proc.communicate()
    child = None
    if diagnostics:
        print(diagnostics, end='', flush=True)
    if proc.returncode:
        print(f'FAIL fast build {check} (exit {proc.returncode})', flush=True)
        return None
    executables = []
    for line in output.splitlines():
        try:
            row = json.loads(line)
        except json.JSONDecodeError:
            continue
        if (isinstance(row, dict) and row.get('reason') == 'compiler-artifact' and
                row['target']['kind'] == ['test'] and row.get('executable')):
            executables.append(row['executable'])
    if len(executables) != 1:
        print(f'FAIL fast build {check}: expected one Cargo test executable, got {len(executables)}', flush=True)
        return None
    return [executables[0], *argv[separator+1:]]

def run(check):
    global child
    commands = json.loads((ROOT/'smoke-map.json').read_text())['fast'].get(check)
    if not commands:
        print('FAIL no fast allowlist for '+check)
        return 1
    env = dict(os.environ, PYTHONDONTWRITEBYTECODE='1')
    tests = []
    for command in commands:
        cwd = ROOT/command.get('cwd','')
        argv = command['argv']
        cargo = argv[:2] == ['cargo', 'test']
        if cargo:
            argv = build_cargo_test(check, argv, cwd, env)
            if argv is None:
                return 1
        tests.append((argv, cwd, cargo))

    started = time.monotonic()
    for argv, cwd, cargo in tests:
        print('FAST '+check+': '+' '.join(argv), flush=True)
        proc = start(argv, cwd, env)
        try:
            output, _ = proc.communicate(timeout=max(.01, FAST_BUDGET-(time.monotonic()-started)))
        except subprocess.TimeoutExpired:
            os.killpg(proc.pid, signal.SIGKILL)
            output, _ = proc.communicate()
            child = None
            print(output, end='')
            print(f'FAST OVER {FAST_BUDGET}s: '+check+' — report and narrow the allowlist', flush=True)
            return 1
        code = proc.returncode
        child = None
        print(output, end='', flush=True)
        empty = ('bun' == argv[0] and not re.search(r'^\s*[1-9]\d* pass$',output,re.M)) or '[no tests to run]' in output or 'Ran 0 tests' in output
        if cargo and not re.search(r'^test result: ok\. [1-9]\d* passed;', output, re.M):
            empty = True
        if code or empty:
            print('FAIL fast command '+check+' (nonzero exit or empty test selection)', flush=True)
            return 1
    elapsed = time.monotonic()-started
    print(f'FAST_TIMING {elapsed:.3f}s {check}\npassed 1, failed 0', flush=True)
    return 0

if __name__ == '__main__':
    signal.signal(signal.SIGTERM, stop)
    signal.signal(signal.SIGINT, stop)
    sys.exit(run(sys.argv[1]))
