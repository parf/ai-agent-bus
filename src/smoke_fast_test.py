"""A fast green must include an allowlisted test, not an empty match."""
import contextlib
import importlib.util
import io
import json
import os
from pathlib import Path
import tempfile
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

if __name__ == '__main__': unittest.main()
