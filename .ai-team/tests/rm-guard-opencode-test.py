#!/usr/bin/env python3
"""The rm guard behind OpenCode: every case of rm-guard-test.py through hooks/opencode/index.js, and the adapter's own.
A stand-in gives the plugin the parts of OpenCode it uses. No rm is run.
Run: python3 .ai-team/tests/rm-guard-opencode-test.py [index.js]
     python3 .ai-team/tests/rm-guard-opencode-test.py --mutants   (each mutant must fail its named case)
"""
import importlib.util
import json
import os
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile
import time

HERE = Path(__file__).resolve().parent
PLUGIN = HERE.parent / 'hooks/opencode/index.js'
spec = importlib.util.spec_from_file_location('rm_guard_test', HERE / 'rm-guard-test.py')
guard = importlib.util.module_from_spec(spec)
spec.loader.exec_module(guard)

# Loads the plugin once per call, as OpenCode does for a session's folder, and reports what the hook did.
STAND_IN = '''
const { default: plugin } = await import(process.argv[2])
const said = []
console.error = (...text) => { said.push(text.join(' ')) }
process.on('uncaughtException', (error) => { said.push('uncaught: ' + error.message) })
const one = async ({ directory, tool, input, options }) => {
  let hook
  await plugin.setup({ options: options ?? {}, location: { directory }, tool: { hook: async (name, run) => { if (name === 'execute.before') hook = run } } })
  const before = said.length, began = Date.now()
  let refused = null
  try { await hook({ tool, input }) } catch (error) { refused = error.message }
  return { refused, said: said.slice(before), ms: Date.now() - began }
}
const calls = JSON.parse(await Bun.stdin.text()), answers = []
for (let at = 0; at < calls.length; at += 16) answers.push(...await Promise.all(calls.slice(at, at + 16).map(one)))
await Bun.write(Bun.stdout, JSON.stringify(answers))
process.exit(0) // at once: a process the guard left behind would keep this one waiting until it ends
'''

MUTANTS = [
    ('other-name', 'found = commands(event.input)', "found = event.tool === 'shell' ? commands(event.input) : []"),
    ('text-input', 'const call = read(input)', 'const call = input'),
    ('text-twice', "while (typeof value === 'string')", "if (typeof value === 'string')"),
    ('patch-block', '? JSON.parse(value) : undefined', '? JSON.parse(value) : JSON.parse(value)'),
    ('unreadable', '? JSON.parse(value) : undefined', '? undefined : undefined'),
    ('second', 'if (answer.failed) unchecked(answer.failed)', 'if (answer.failed) return unchecked(answer.failed)'),
    ('scheduled', 'action?.command]', ']'),
    ('scheduled-text', 'action = read(call?.action)', 'action = call?.action'),
    ('action-word', 'try { action = read(call?.action) } catch {}', 'action = read(call?.action)'),
    ('unreadable', "catch { return unchecked('the call is not readable') }", 'catch { return }'),
    ('both', 'for (const command of found) {', 'for (const command of found.slice(0, 1)) {'),
    ('no-words', " || 'rm-guard refused this command'", ''),
    ('long-words', "guard.on('close'", "guard.on('exit'"),
    ('other-tool', ".filter((command) => typeof command === 'string')", ''),
    ('own', 'CLAUDE_PROJECT_DIR: directory', ''),
    ('relative', "if (answer.code === 2) throw new Error(answer.said.trim() || 'rm-guard refused this command')", ''),
    ('relative', 'answer.said.trim() ||', ''),
    ('missing', 'console.error(`${why} and runs`)', ''),
    ('missing', "ctx.options?.onFailure === 'block'", 'true'),
    ('missing-block', "ctx.options?.onFailure === 'block'", 'false'),
    ('crash', 'code === 0 || code === 2 ?', 'code !== null ?'),
    ('hang', 'const LIMIT = 5000', 'const LIMIT = 9000'),
    ('hang', 'process.kill(-guard.pid', 'process.kill(guard.pid'),
    ('unread', "guard.stdin.on('error', () => {})", ''),
]


def suite(plugin):
    failed, passed = [], 0
    with tempfile.TemporaryDirectory(prefix='rm-guard-opencode-', dir=guard.scratch()) as top:
        root, hooks, fill = guard.repository(top, guard.HOOK)
        (hooks / 'opencode').mkdir()
        shutil.copy(plugin, hooks / 'opencode/index.js')
        (root / '.ai-team/ab-w2b/notes').mkdir()
        Path(top, 'stand-in.mjs').write_text(STAND_IN)

        def call(text, start='.ai-team/ab-w2b', tool='shell', **more):
            return {'directory': str(root / start), 'tool': tool, 'input': {'command': fill(text)}, **more}

        def ask(*calls):
            # As when OpenCode is started from another role's Claude session.
            env = {'PATH': os.environ['PATH'], 'HOME': str(Path(top, 'home')), 'CLAUDE_PROJECT_DIR': str(root / '.ai-team/dir')}
            done = subprocess.run(['bun', Path(top, 'stand-in.mjs'), hooks / 'opencode/index.js'], input=json.dumps(calls).encode(),
                                  env=env, cwd='/', capture_output=True, timeout=60)
            if done.returncode:
                return [{'refused': None, 'said': ['the stand-in ended: ' + done.stderr.decode()[-300:]], 'ms': 0} for _ in calls]
            return json.loads(done.stdout)

        def expect(name, got, refused=None, said=None):
            nonlocal passed
            good = (got['refused'] is None if refused is None else refused in (got['refused'] or '')) \
                and (not got['said'] if said is None else len(got['said']) == 1 and said in got['said'][0])
            passed += good
            if not good:
                failed.append(name)
                print(f'FAIL {name}: {got}')

        cases = [(name, why, call(text)) for name, why, text in guard.REFUSED] + [(name, None, call(text)) for name, text in guard.ALLOWED]
        own = 'rm -rf {R}/tmp/ab-w2b-x'
        unknown = 'not in a tmp/ folder known to be yours'
        relative = 'relative path "tmp"'

        def given(value, tool='shell', **more):
            return {**call('', tool=tool, **more), 'input': value}
        cases += [
            ('own', None, call(own)),
            ('own-below', None, call(own, start='.ai-team/ab-w2b/notes')),
            ('no-role', unknown, call(own, start='src')),
            ('other-start', unknown, call(own, start='.ai-team/tests')),
            ('outside', unknown, call(own, start='/')),
            ('other-name', relative, call('rm -rf tmp', tool='bash')),
            ('hint', '.ai-team/clean.sh', call('rm -rf tmp')),
            ('text-input', relative, given(json.dumps({'command': 'rm -rf tmp'}))),
            ('text-twice', relative, given(json.dumps(json.dumps({'command': 'rm -rf tmp'})))),
            ('scheduled', relative, given({'name': 'a', 'action': {'type': 'shell', 'command': 'rm -rf tmp'}}, 'automation_create')),
            ('scheduled-text', relative, given({'name': 'a', 'action': json.dumps({'type': 'shell', 'command': 'rm -rf tmp'})}, 'automation_create')),
            ('scheduled-fine', None, given({'name': 'a', 'action': {'type': 'shell', 'command': 'echo'}}, 'automation_create')),
            ('both', relative, given({'command': 'echo', 'action': {'command': 'rm -rf tmp'}})),
            ('action-word', None, given({'action': '{name} was here'}, 'browser')),
            ('no-input', None, given(None, 'list')),
        ]
        for (name, why, _), got in zip(cases, ask(*(case for _, _, case in cases))):
            expect(name, got, why)

        (hooks / 'off.local').touch()
        expect('off-switch', ask(call('rm -rf tmp'))[0])
        expect('unreadable', ask(given('{"command": "rm -rf tmp'))[0], said='the call is not readable')
        expect('unreadable-block', ask(given('{"command": "rm -rf tmp', options={'onFailure': 'block'}))[0], 'is blocked. The off switch is in')
        patch = '*** Begin Patch\n*** Update File: a.json\n@@\n-{"a": 1}\n+{"a": 2}\n*** End Patch'
        expect('patch-block', ask(given(patch, 'patch', options={'onFailure': 'block'}))[0])
        (hooks / 'off.local').unlink()

        broken = hooks / 'rm-guard'
        unchecked = 'the guard itself failed'
        broken.unlink()
        expect('missing', ask(call('rm -rf tmp'))[0], said=unchecked)
        expect('missing-block', ask(call('rm -rf tmp', options={'onFailure': 'block'}))[0], 'is blocked. The off switch is in')
        expect('other-tool', ask(given({'filePath': 'a', 'command': 7}, 'read'))[0])

        def stand(script):
            broken.write_text('#!/bin/bash\n' + script)
            broken.chmod(0o755)
        # The guard fails on the first command of a call and refuses the second.
        stand('grep -q first && exit 1\necho no >&2\nexit 2\n')
        expect('second', ask(given({'command': 'first', 'action': {'command': 'next'}}))[0], 'no', said='it ended with exit 1')
        stand('exit 2\n')
        expect('no-words', ask(call('echo'))[0], 'rm-guard refused this command')
        # The end of what the guard says arrives after it has ended.
        stand('(sleep 0.3; head -c 200000 /dev/zero | tr "\\0" x; echo " the end") >&2 &\nprintf "the start " >&2\nexit 2\n')
        got = ask(call('echo'))[0]
        expect('long-words', {**got, 'refused': got['refused'] and got['refused'].replace('x' * 200000, 'all of it')}, 'the start all of it the end')
        stand('exit 1\n')
        expect('crash', ask(call('rm -rf tmp'))[0], said='it ended with exit 1')
        # It closes its input unread and answers later, so the failed write comes first.
        stand('exec 0<&-\nsleep 0.5\nexit 0\n')
        expect('unread', ask(call('echo ' + 'x' * 2_000_000))[0])
        # The guard and a process it started, both named by their process ids.
        stand(f'sleep 30 & echo $$ $! >{top}/pids\nwait\n')
        got = ask(call('echo'))[0]
        expect('hang', got, said='no answer in 5 s, stopped')
        time.sleep(0.2)
        left = [pid for pid in Path(top, 'pids').read_text().split() if Path('/proc', pid).exists()]
        if left or not 4900 <= got['ms'] <= 7000:
            failed.append('hang')
            print(f'FAIL hang: {got["ms"]} ms, still running: {left}')
            for pid in left:
                os.kill(int(pid), 9)
    return passed, failed


def mutants():
    source, bad = PLUGIN.read_text(), 0
    with tempfile.TemporaryDirectory(prefix='rm-guard-opencode-mutants-', dir=guard.scratch()) as top:
        for name, old, new in MUTANTS:
            if source.count(old) != 1:
                print(f'NOT APPLIED {name}: {source.count(old)} places')
                bad += 1
                continue
            mutant = Path(top, 'index.js')
            mutant.write_text(source.replace(old, new))
            done = subprocess.run([sys.executable, '-B', __file__, mutant], capture_output=True, text=True)
            killed = f'FAIL {name}:' in done.stdout
            bad += not killed
            print('KILLED' if killed else 'SURVIVED', name, '|', new or f'without {old}')
    return bad


if __name__ == '__main__':
    if sys.argv[1:] == ['--mutants']:
        sys.exit(bool(mutants()))
    passed, wrong = suite(Path(sys.argv[1]) if sys.argv[1:] else PLUGIN)
    print(f'rm-guard-opencode-test: {passed} passed, {len(wrong)} failed')
    sys.exit(bool(wrong))
