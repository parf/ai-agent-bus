"""A fast green must include an allowlisted test, not an empty match."""
import contextlib
import importlib.util
import io
import json
import os
from pathlib import Path
import re
import signal
import subprocess
import sys
import tempfile
import threading
import time
import unittest
from unittest.mock import patch, Mock

spec = importlib.util.spec_from_file_location('fast_checks', Path(__file__).with_name('smoke-fast.py'))
fast = importlib.util.module_from_spec(spec)
spec.loader.exec_module(fast)

class Fast(unittest.TestCase):
    def test_empty_bun_match_and_command_failure_are_not_green(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            bun = root/'bun'
            (root/'smoke-map.json').write_text(json.dumps({'fast':{'probe':[{'argv':['bun','test']} ]}}))
            for body, expected in [('echo " 0 pass"',1), ('echo " 1 pass"; exit 1',1), ('echo " 1 pass"',0)]:
                bun.write_text('#!/bin/sh\n'+body+'\n')
                bun.chmod(0o700)
                with patch.object(fast,'ROOT',root), patch.dict(os.environ,{'PATH':directory+':'+os.environ['PATH']}), contextlib.redirect_stdout(io.StringIO()):
                    self.assertEqual(fast.run('probe'),expected,body)
            with patch.object(fast,'ROOT',root),contextlib.redirect_stdout(io.StringIO()):
                self.assertEqual(fast.run('missing'),1)

    def run_rust(self, build_delay='0', test_delay='0', build_exit='0', passed='1'):
        source = Path(__file__).resolve().parent
        (source.parent/'tmp').mkdir(exist_ok=True)
        with tempfile.TemporaryDirectory(dir=source.parent/'tmp') as directory:
            root = Path(directory)
            (root/'clients/rust').mkdir(parents=True)
            commands = json.loads((source/'smoke-map.json').read_text())['fast']['client_rust']
            (root/'smoke-map.json').write_text(json.dumps({'fast': {'client_rust': commands}}))

            cargo = root/'cargo'
            cargo.write_text("""#!/bin/sh
printf 'build\n' >>"$CALLS"
sleep "$BUILD_DELAY"
if [ "$BUILD_EXIT" != 0 ]; then
    echo 'fixture compiler error' >&2
    exit "$BUILD_EXIT"
fi
case " $* " in
    *" --no-run "*)
        printf '%s\n' "$ARTIFACT"
        ;;
    *)
        exec "$TEST_EXE" "$TEST_NAME" --exact
        ;;
esac
""")
            cargo.chmod(0o700)
            executable = root/'client test binary'
            executable.write_text("""#!/bin/sh
printf 'test\n' >>"$CALLS"
[ "$PWD" = "$CRATE" ] && [ "$#" = 2 ] &&
    [ "$1" = "$TEST_NAME" ] && [ "$2" = --exact ] || exit 2
sleep "$TEST_DELAY"
printf 'test result: ok. %s passed; 0 failed\n' "$PASSED"
""")
            executable.chmod(0o700)
            calls = root/'calls'
            artifact = {'reason': 'compiler-artifact', 'target': {'kind': ['test']},
                        'executable': str(executable)}
            env = {
                'PATH': f'{root}:{os.environ["PATH"]}', 'CALLS': str(calls),
                'CRATE': str(root/'clients/rust'), 'ARTIFACT': json.dumps(artifact),
                'TEST_EXE': str(executable),
                'TEST_NAME': 'on_reply_gets_an_unclaimed_answer_exactly_once_and_answers_nothing',
                'BUILD_DELAY': build_delay, 'TEST_DELAY': test_delay, 'BUILD_EXIT': build_exit,
                'PASSED': passed,
            }
            with (patch.object(fast, 'ROOT', root), patch.object(fast, 'FAST_BUDGET', 1),
                  patch.dict(os.environ, env), contextlib.redirect_stdout(io.StringIO()) as output):
                rc = fast.run('client_rust')
            return rc, output.getvalue(), calls.read_text().splitlines()

    def test_slow_rust_build_is_outside_the_test_budget(self):
        rc, output, calls = self.run_rust(build_delay='1.4', test_delay='0.1')
        self.assertEqual(rc, 0, output)
        self.assertEqual(calls, ['build', 'test'])

    def test_slow_rust_test_exceeds_the_budget(self):
        rc, output, calls = self.run_rust(test_delay='1.4')
        self.assertEqual(rc, 1, output)
        self.assertIn('FAST OVER 1s: client_rust', output)
        self.assertEqual(calls, ['build', 'test'])

    def test_rust_build_failure_names_the_shard_and_skips_the_test(self):
        rc, output, calls = self.run_rust(build_exit='42')
        self.assertEqual(rc, 1, output)
        self.assertIn('fixture compiler error', output)
        self.assertIn('FAIL fast build client_rust (exit 42)', output)
        self.assertEqual(calls, ['build'])

    def test_cargo_must_run_an_allowlisted_test(self):
        rc, output, calls = self.run_rust(passed='0')
        self.assertEqual(rc, 1, output)
        self.assertIn('empty test selection', output)
        self.assertEqual(calls, ['build', 'test'])

    def test_budget_is_shared_across_commands(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            (root/'smoke-map.json').write_text(json.dumps({'fast':{'probe':[{'argv':['probe']},{'argv':['probe']}]}}))
            process = Mock(returncode=0)
            process.communicate.return_value = ('ok\n',None)
            with patch.object(fast,'ROOT',root), patch.object(fast.subprocess,'Popen',return_value=process), patch.object(fast.time,'monotonic',side_effect=[0,0,14,14.1]), contextlib.redirect_stdout(io.StringIO()):
                self.assertEqual(fast.run('probe'),0)
            self.assertEqual([call.kwargs['timeout'] for call in process.communicate.call_args_list],[15,1])

    def test_docs_runs_the_marked_commands_alone_and_in_turn(self):
        root = self.commands({name: 'echo '+name for name in ('code', 'page', 'other', 'last')}, beside=('page',))
        def mark(**marks):
            listed = json.loads((root/'smoke-map.json').read_text())
            for command in listed['fast']['probe']:
                command.pop('docs', None)
                if command['argv'][1] in marks: command['docs'] = marks[command['argv'][1]]
            (root/'smoke-map.json').write_text(json.dumps(listed))
        def probe():
            with patch.object(fast, 'ROOT', root), contextlib.redirect_stdout(io.StringIO()) as output:
                rc = fast.run('probe', docs=True)
            return rc, [line for line in output.getvalue().splitlines() if not line.startswith('FAST')]
        mark(code=False, page=True, last=True)
        self.assertEqual(probe(), (0, ['page', 'last', 'passed 1, failed 0']))
        (root/'page').write_text('echo too long; exit 1')
        self.assertEqual(probe(), (1, ['too long', 'FAIL fast command probe (nonzero exit or empty test selection)']))
        mark(code=False)
        self.assertEqual(probe(), (1, ['FAIL no docs command in the fast allowlist for probe']))

    def test_a_call_it_does_not_know_gets_the_usage(self):
        for args in ([], ['--docs'], ['go_checks', '--doc'], ['go_checks', '--docs', 'more']):
            with self.subTest(args=args):
                ran = subprocess.run([sys.executable, '-B', str(Path(__file__).with_name('smoke-fast.py')), *args], capture_output=True, text=True, timeout=5)
                self.assertEqual((ran.returncode, ran.stdout, ran.stderr), (1, '', 'usage: smoke-fast.py <shard> [--docs]\n'))

    # The commands marked "beside": every script is one command, and the names in `beside` are marked.

    def commands(self, scripts, beside):
        scratch = Path(__file__).resolve().parent.parent/'tmp'
        scratch.mkdir(exist_ok=True)
        directory = tempfile.TemporaryDirectory(dir=scratch)
        self.addCleanup(directory.cleanup)
        root = Path(directory.name)
        for name, body in scripts.items():
            (root/name).write_text(body)
        (root/'smoke-map.json').write_text(json.dumps({'fast': {'probe': [
            {'argv': ['sh', name], **({'beside': True} if name in beside else {})} for name in scripts]}}))
        return root

    def run_probe(self, root, budget=15):
        with patch.object(fast, 'ROOT', root), patch.object(fast, 'FAST_BUDGET', budget), contextlib.redirect_stdout(io.StringIO()) as output:
            rc = fast.run('probe')
        return rc, output.getvalue()

    # A process that is still there 10 seconds later says so in the file "outlived".
    LINGER = 'echo {0} began; (sleep 10; touch outlived) & echo $! >{0}.tmp; mv {0}.tmp {0}.pid'

    def began(self, root, names):
        """Wait until every named script has said what it runs, and return those process ids."""
        until = time.perf_counter()+8
        while not all((root/f'{name}.pid').exists() for name in names):
            self.assertLess(time.perf_counter(), until, 'not all of them run at once')
            time.sleep(.005)
        return [int((root/f'{name}.pid').read_text()) for name in names]

    def assert_gone(self, root, pids):
        for pid in pids:
            until = time.perf_counter()+3
            while time.perf_counter() < until:
                try: os.kill(pid, 0)
                except ProcessLookupError: break
                time.sleep(.005)
            else:
                self.fail(f'process {pid} outlives the run')
        self.assertFalse((root/'outlived').exists(), 'a process ended by itself, not by the run')

    def test_marked_commands_run_beside_the_others_and_report_whole_in_order(self):
        # Each waits for another, so one after another they would never end. The first
        # also writes more than a pipe holds before anyone could come to read it.
        wait = 'until [ -e {} ]; do sleep .01; done\n'
        root = self.commands({
            'first': 'head -c 300000 /dev/zero | tr "\\0" x; echo; touch wrote\n'+wait.format('second.on'),
            'plain': wait.format('wrote')+'echo plain; touch plain.on\n',
            'second': wait.format('plain.on')+'echo second; touch second.on\n',
        }, beside=('first', 'second'))
        with patch.object(fast, 'processes', []), patch.object(os, 'killpg', wraps=os.killpg) as killpg:
            rc, output = self.run_probe(root, budget=6)
        self.assertEqual(rc, 0, output.replace('x'*1000, ''))
        killpg.assert_not_called()  # the id of a command that has ended may be another process's by now
        self.assertEqual(re.sub(r'TIMING \S+', 'TIMING', output),
                         'FAST probe: sh plain\nplain\nFAST probe: sh first\n'+'x'*300000+'\nFAST probe: sh second\nsecond\n'
                         'FAST_TIMING probe\npassed 1, failed 0\n')

    def test_one_failure_beside_turns_the_shard_red(self):
        names = ('one', 'two', 'three')
        for bad in names:
            for body, said in (('echo broken; exit 3', 'broken'), ('echo Ran 0 tests', 'Ran 0 tests')):
                with self.subTest(bad=bad, body=body):
                    root = self.commands({'plain': 'echo plain', **{name: body if name == bad else 'echo '+name for name in names}}, beside=names)
                    rc, output = self.run_probe(root)
                    self.assertEqual(rc, 1, output)
                    self.assertEqual(output, 'FAST probe: sh plain\nplain\n'+''.join(
                        f'FAST probe: sh {name}\n'+(f'{said}\nFAIL fast command probe (nonzero exit or empty test selection)\n' if name == bad else name+'\n')
                        for name in names))

    def test_over_the_budget_every_running_command_is_stopped_and_named(self):
        # "hangs" waits for its own child; "leaves" ends, but its child still holds the output.
        hangs, leaves = self.LINGER.format('hangs')+'; wait', self.LINGER.format('leaves')
        plain = self.LINGER.format('plain')+'; wait'
        for scripts, beside, readings in (
                ({'done': 'echo done', 'hangs': hangs, 'leaves': leaves}, ('done', 'hangs', 'leaves'), [0, 0]),
                ({'plain': plain, 'hangs': hangs}, ('hangs',), [0])):
            with self.subTest(beside=beside):
                root = self.commands(scripts, beside)
                late, pids, clock = [name for name in scripts if name != 'done'], [], iter(readings)
                def monotonic():  # the budget is used up as soon as every late one has begun
                    reading = next(clock, None)
                    if reading is None:
                        pids[:] = self.began(root, late)
                        reading = 100
                    return reading
                with patch.object(fast.time, 'monotonic', monotonic):
                    rc, output = self.run_probe(root)
                self.assertEqual(rc, 1, output)
                self.assertEqual(output, ('' if 'done' not in scripts else 'FAST probe: sh done\ndone\n')+''.join(
                    f'FAST probe: sh {name}\n{name} began\nFAIL fast command probe (stopped after 15s: sh {name})\n' for name in late)
                    + 'FAST OVER 15s: probe — report and narrow the allowlist\n')
                self.assert_gone(root, pids)

    def test_a_process_that_escapes_the_kill_does_not_hold_the_run(self):
        # In a session of its own it outlives the kill and keeps the output open, here for 12 seconds.
        # The output stops in the middle of a character.
        escape = 'printf "said\\303"; {} sh -c "echo \\$\\$ >stray.tmp; mv stray.tmp stray.pid; exec sleep 12" & '
        for beside in ((), ('one',)):
            for how, then in (('setsid', 'sleep 12'), ('setsid', 'exit 0'), ('', 'sleep 12')):
                with self.subTest(beside=beside, how=how, then=then):
                    root, clock, stray = self.commands({'one': escape.format(how)+then}, beside), iter([0]), []
                    def monotonic():  # the budget is used up as soon as the process has escaped
                        reading = next(clock, None)
                        if reading is None:
                            stray[:] = self.began(root, ['stray'])
                            reading = 100
                        return reading
                    began = time.perf_counter()
                    with patch.object(fast, 'AFTER_KILL', .3), patch.object(fast.time, 'monotonic', monotonic):
                        try: rc, output = self.run_probe(root)
                        except UnicodeDecodeError as error: rc, output = 'crashed', str(error)
                    took = time.perf_counter()-began
                    for pid in stray:
                        with contextlib.suppress(ProcessLookupError): os.kill(pid, signal.SIGKILL)
                    self.assertLess(took, 9, 'the run waited for the process that escaped')
                    self.assertEqual((rc, output), (1, 'FAST probe: sh one\nsaid\ufffd'
                        'FAIL fast command probe (stopped after 15s: sh one)\n'
                        +('a process it started still runs and holds its output\n' if how else '')+
                        'FAST OVER 15s: probe — report and narrow the allowlist\n'))

    def test_budget_is_shared_by_the_marked_commands(self):
        root = self.commands({'plain': 'echo plain', 'one': 'echo one', 'two': 'echo two'}, beside=('one', 'two'))
        waited, join = [], threading.Thread.join
        def record(thread, timeout=None):
            waited.append(timeout)
            join(thread, 15)
        with patch.object(threading.Thread, 'join', record), patch.object(fast.time, 'monotonic', side_effect=[0, 0, 9, 14, 14.1]):
            rc, output = self.run_probe(root)
        self.assertEqual((rc, waited), (0, [6, 1]), output)

    def stop_from_outside(self, root, names, number):
        (root/'smoke-fast.py').write_text(Path(__file__).with_name('smoke-fast.py').read_text())
        run = subprocess.Popen([sys.executable, '-B', str(root/'smoke-fast.py'), 'probe'], stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL,
                               env={**os.environ, 'PATH': f'{root}:{os.environ["PATH"]}'})
        pids = self.began(root, names)
        run.send_signal(number)
        try: ended = run.wait(8)
        except subprocess.TimeoutExpired:
            run.kill()
            ended = f'it never ended, killed: {run.wait()}'
        self.assertEqual(ended, 143)
        self.assert_gone(root, pids)

    def test_a_stop_from_outside_ends_every_command(self):
        names = ('one', 'two', 'plain')
        for number in (signal.SIGTERM, signal.SIGINT):
            with self.subTest(signal=number.name):
                root = self.commands({name: self.LINGER.format(name)+'; wait' for name in names}, beside=('one', 'two'))
                self.stop_from_outside(root, names, number)

    def test_a_stop_from_outside_ends_a_cargo_build(self):
        root = self.commands({'cargo': '#!/bin/sh\n'+self.LINGER.format('cargo')+'; wait'}, beside=())
        (root/'cargo').chmod(0o700)
        (root/'smoke-map.json').write_text(json.dumps({'fast': {'probe': [{'argv': ['cargo', 'test', 'x']}]}}))
        self.stop_from_outside(root, ('cargo',), signal.SIGTERM)

    def test_a_stop_while_a_command_starts_ends_that_command_too(self):
        # The signal comes right after the process exists, before its start has returned.
        popen, begin = subprocess.Popen, threading.Thread.start
        for beside, moment in (((), 'process'), (('one',), 'process'), (('one',), 'reader')):
            with self.subTest(beside=beside, moment=moment):
                root, started = self.commands({'one': self.LINGER.format('one')+'; wait'}, beside), []
                def process(*args, **options):
                    started.append(popen(*args, **options))
                    if moment == 'process': fast.stop(signal.SIGTERM, None)
                    return started[0]
                def reader(thread):
                    if moment == 'reader': fast.stop(signal.SIGTERM, None)
                    begin(thread)
                with patch.object(fast, 'ending', False), patch.object(fast.subprocess, 'Popen', process), patch.object(threading.Thread, 'start', reader):
                    with self.assertRaises(SystemExit) as end:
                        self.run_probe(root)
                self.assertEqual(end.exception.code, 143)
                self.assert_gone(root, [started[0].pid])

    def test_a_command_that_cannot_start_leaves_no_other_running(self):
        root = self.commands({'one': self.LINGER.format('one')+'; wait', 'missing': ''}, beside=('one', 'missing'))
        popen, pids = subprocess.Popen, []
        def process(argv, **options):
            if argv == ['sh', 'missing']:
                pids[:] = self.began(root, ['one'])
                argv = [str(root/'missing')]  # a file that is no program
            return popen(argv, **options)
        with patch.object(fast.subprocess, 'Popen', process):
            try: ended = self.run_probe(root)
            except Exception as error: ended = type(error)
        self.assertIs(ended, PermissionError)
        self.assert_gone(root, pids)

    def test_a_stop_during_a_wait_ends_the_run(self):
        # Popen waits under a lock that one thread can't take twice. A real signal comes while it is held: once in the
        # wait for a command that ends, and once more in the wait that follows the stop.
        root = self.commands({'one': 'echo one'}, beside=())
        (root/'smoke-fast.py').write_text(Path(__file__).with_name('smoke-fast.py').read_text())
        (root/'stops.py').write_text("""import os, runpy, signal, sys
waitpid, stops, endless = os.waitpid, int(sys.argv[1]), 0
def wait(pid, options):
    global stops, endless
    endless += not options & os.WNOHANG
    if stops:
        stops -= 1
        os.kill(os.getpid(), signal.SIGTERM)
    return waitpid(pid, options)
os.waitpid, sys.argv = wait, ['smoke-fast.py', 'probe']
try: runpy.run_path('smoke-fast.py', run_name='__main__')
finally: print(stops, 'stops not sent,', endless, 'waits without a limit')
""")
        for stops in ('1', '2'):
            with self.subTest(stops=stops):
                run = subprocess.Popen([sys.executable, '-B', 'stops.py', stops], cwd=root, stdout=subprocess.PIPE, text=True)
                try: said = run.communicate(timeout=8)[0]
                except subprocess.TimeoutExpired:
                    run.kill()
                    said = run.communicate()[0]+'it never ended'
                self.assertEqual((run.returncode, said), (143, 'FAST probe: sh one\n0 stops not sent, 0 waits without a limit\n'))

    def test_only_the_main_thread_takes_a_stop(self):
        # One that a reader's thread takes does not wake the main thread, which goes on waiting until the budget ends.
        root = self.commands({'one': 'echo one', 'two': 'echo two', 'plain': 'echo plain'}, beside=('one', 'two'))
        wait, blocked = subprocess.Popen.wait, []
        def record(process, *args, **options):
            blocked.append((threading.current_thread() is threading.main_thread(), signal.pthread_sigmask(signal.SIG_BLOCK, [])))
            return wait(process, *args, **options)
        before = signal.pthread_sigmask(signal.SIG_BLOCK, [])
        with patch.object(subprocess.Popen, 'wait', record):
            rc, output = self.run_probe(root)
        self.assertEqual(rc, 0, output)
        readers = [mask-before for main, mask in blocked if not main]
        self.assertEqual(readers, [{signal.SIGTERM, signal.SIGINT}]*2)
        self.assertEqual({frozenset(mask) for main, mask in blocked if main}, {frozenset(before)}, 'the main thread takes them')
        self.assertEqual(signal.pthread_sigmask(signal.SIG_BLOCK, []), before)

if __name__ == '__main__': unittest.main()
