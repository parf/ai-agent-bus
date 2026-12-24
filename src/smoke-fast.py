#!/usr/bin/env python3
"""Run the static essential-operation allowlist for one fast shard.

  smoke-fast.py <shard>          every command of its list
  smoke-fast.py <shard> --docs   only the commands marked "docs": true, one after another
"""
import io
import json
import os
from pathlib import Path
import re
import signal
import subprocess
import sys
import threading
import time

ROOT = Path(__file__).resolve().parent
FAST_BUDGET = 15
AFTER_KILL = 2  # seconds to wait for the rest of a killed command's output
STOPS = (signal.SIGTERM, signal.SIGINT)
processes = []  # every command this run has started
starting = ending = False

def kill(some):
    for process in some:
        if process.returncode is None:
            try: os.killpg(process.pid, signal.SIGKILL)
            except ProcessLookupError: pass

def leave():
    # Only kills. The stop may have come during a wait(), which holds a lock:
    # another wait() here would block on it for ever. run() waits afterwards, with
    # a limit; a stop during a Cargo build, before the tests, leaves without a wait.
    kill(processes)
    raise SystemExit(143)

def stop(_signal, _frame):
    global ending
    ending = True
    if not starting:  # else start() leaves, as soon as it knows the process to kill
        leave()

def start(argv, cwd, env, stderr=subprocess.STDOUT):
    global starting
    starting = True
    try:
        process = subprocess.Popen(argv, cwd=cwd, env=env,
                                   stdout=subprocess.PIPE, stderr=stderr,
                                   text=True, errors='replace', start_new_session=True)
        processes.append(process)
        return process
    finally:
        starting = False
        if ending:
            leave()

def start_beside(argv, cwd, env):
    # With a reader of its own: a pipe nobody reads fills up and stops the command.
    # It keeps every piece at once, so that what came before a kill can be printed.
    proc = start(argv, cwd, env)
    output = []
    def read():
        with proc.stdout:
            while piece := os.read(proc.stdout.fileno(), 65536):
                output.append(piece)
        proc.wait()
    reader = threading.Thread(target=read, daemon=True)
    # A stop is for the main thread: one that a reader's thread takes would not
    # wake it. The new thread starts with the stops blocked and keeps them so.
    before = signal.pthread_sigmask(signal.SIG_BLOCK, STOPS)
    try: reader.start()
    finally: signal.pthread_sigmask(signal.SIG_SETMASK, before)
    return proc, reader, output

def text(output):
    # As start() has Popen read it: a character that a kill cut in two is no error.
    return io.TextIOWrapper(io.BytesIO(output), errors='replace').read()

def build_cargo_test(check, argv, cwd, env):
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

def refused(check, argv, cargo, code, output):
    empty = ('bun' == argv[0] and not re.search(r'^\s*[1-9]\d* pass$',output,re.M)) or '[no tests to run]' in output or 'Ran 0 tests' in output
    if cargo and not re.search(r'^test result: ok\. [1-9]\d* passed;', output, re.M):
        empty = True
    if code or empty:
        print('FAIL fast command '+check+' (nonzero exit or empty test selection)', flush=True)
    return code or empty

def stopped(check, argv, held):
    print(f'FAIL fast command {check} (stopped after {FAST_BUDGET}s: {" ".join(argv)})', flush=True)
    if held:  # a process in a session of its own is out of the kill's reach
        print('a process it started still runs and holds its output', flush=True)

def run(check, docs=False):
    commands = json.loads((ROOT/'smoke-map.json').read_text())['fast'].get(check)
    if not commands:
        print('FAIL no fast allowlist for '+check)
        return 1
    if docs:
        # In turn, so that a red run ends with the command that failed.
        commands = [{**command, 'beside': False} for command in commands if command.get('docs') is True]
        if not commands:
            print('FAIL no docs command in the fast allowlist for '+check)
            return 1
    env = dict(os.environ, PYTHONDONTWRITEBYTECODE='1')
    tests, marked = [], []
    for command in commands:
        cwd = ROOT/command.get('cwd','')
        argv = command['argv']
        cargo = argv[:2] == ['cargo', 'test']
        if cargo:
            argv = build_cargo_test(check, argv, cwd, env)
            if argv is None:
                return 1
        (marked if command.get('beside') else tests).append((argv, cwd, cargo))

    started = time.monotonic()
    # The commands marked "beside" start now, run beside all the others under the
    # same budget, and are reported after them, each whole and in the list's order.
    beside, failed, over = [], False, False
    try:
        for argv, cwd, _ in marked:
            beside.append(start_beside(argv, cwd, env))
        for argv, cwd, cargo in tests:
            print('FAST '+check+': '+' '.join(argv), flush=True)
            proc = start(argv, cwd, env)
            try:
                output, _ = proc.communicate(timeout=max(.01, FAST_BUDGET-(time.monotonic()-started)))
            except subprocess.TimeoutExpired:
                os.killpg(proc.pid, signal.SIGKILL)
                held = False
                try: output, _ = proc.communicate(timeout=AFTER_KILL)
                except subprocess.TimeoutExpired as late:
                    output, held = text(late.output or b''), True
                print(output, end='')
                stopped(check, argv, held)
                over = True
                break
            print(output, end='', flush=True)
            if refused(check, argv, cargo, proc.returncode, output):
                failed = True
                break
        for (proc, reader, output), (argv, _, cargo) in zip(beside, marked):
            print('FAST '+check+': '+' '.join(argv), flush=True)
            reader.join(max(.01, FAST_BUDGET-(time.monotonic()-started)))
            late = reader.is_alive()
            if late:
                kill([proc])
                reader.join(AFTER_KILL)
            said = text(b''.join(output))
            print(said, end='', flush=True)
            if late:
                stopped(check, argv, reader.is_alive())
                over = True
            elif refused(check, argv, cargo, proc.returncode, said):
                failed = True
    finally:
        kill(processes)
        for process in processes:
            process.wait(5)  # gone before the run ends; never waited for without a limit
    if over:
        print(f'FAST OVER {FAST_BUDGET}s: '+check+' — report and narrow the allowlist', flush=True)
    if over or failed:
        return 1
    elapsed = time.monotonic()-started
    print(f'FAST_TIMING {elapsed:.3f}s {check}\npassed 1, failed 0', flush=True)
    return 0

if __name__ == '__main__':
    for number in STOPS:
        signal.signal(number, stop)
    if len(sys.argv) < 2 or sys.argv[1].startswith('-') or sys.argv[2:] not in ([], ['--docs']):
        sys.exit('usage: smoke-fast.py <shard> [--docs]')
    sys.exit(run(sys.argv[1], docs=bool(sys.argv[2:])))
