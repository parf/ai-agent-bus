#!/usr/bin/env python3
"""Every refusal and every allowed case of .ai-team/hooks/rm-guard. No rm is run: the hook only reads text.
Run: python3 .ai-team/tests/rm-guard-test.py [rm-guard]
     python3 .ai-team/tests/rm-guard-test.py --mutants   (each mutant must fail its named case)
"""
import json
import os
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile

TREE = Path(__file__).resolve().parents[2]
HOOK = TREE / '.ai-team/hooks/rm-guard'

# name, the reason a refusal must give, command. {R} is a throwaway repository root, {S} the session's scratchpad.
REFUSED = [
    ('relative', 'relative path "tmp"', 'rm -rf tmp'),
    ('relative-dot', 'relative path "./tmp"', 'rm -rf ./tmp'),
    ('relative-after-cd', 'relative path "build"', 'cd {R}/tmp/ab-w2b-x && rm -rf build'),
    ('home', 'relative path "~/x"', 'rm -rf ~/x'),
    ('bare-pattern', 'relative path "*"', 'rm -rf *'),
    ('second-target', 'relative path "tmp"', 'rm -rf {R}/tmp/ab-w2b-x tmp'),
    ('tmp', 'shared tmp/ itself', 'rm -rf {R}/tmp'),
    ('tmp-slash', 'shared tmp/ itself', 'rm -rf {R}/tmp/'),
    ('tmp-quoted', 'shared tmp/ itself', "rm -rf '{R}/tmp'"),
    ('tmp-dots', 'shared tmp/ itself', 'rm -rf {R}/tmp/ab-w2b-x/..'),
    ('tmp-link', 'shared tmp/ itself', 'rm -rf {R}/way/'),
    ('tmp-pattern', 'shared tmp/ itself', 'rm -rf {R}/tmp/ab-w2b-*'),
    ('root', 'repository root', 'rm -rf {R}'),
    ('above-root', 'repository root', 'rm -rf {P}'),
    ('slash', 'repository root', 'rm -rf /'),
    ('root-pattern', 'takes in the repository', 'rm -rf {R}/t*'),
    ('root-braces', 'takes in the repository', 'rm -rf {R}/{tmp,x}'),
    ('above-root-pattern', 'takes in the repository', 'rm -rf {P}/*'),
    ('other-role', 'not in your own tmp/ab-w2b-*', 'rm -rf {R}/tmp/ab-w1b-x'),
    ('longer-role', 'not in your own tmp/ab-w2b-*', 'rm -rf {R}/tmp/ab-w2b2-x'),
    ('gate-folder', 'not in your own tmp/ab-w2b-*', 'rm -rf {R}/tmp/gate'),
    ('variable', 'variable or substitution', 'rm -rf "$W"'),
    ('variable-inside', 'variable or substitution', 'rm -rf {R}/tmp/ab-w2b-x/$name'),
    ('variable-braces', 'variable or substitution', 'rm -rf "${W}/x"'),
    ('substitution', 'variable or substitution', 'rm -rf $(cat list)'),
    ('backticks', 'variable or substitution', 'rm -rf `cat list`'),
    ('loop', 'variable or substitution', 'for d in a b; do rm -rf "$d"; done'),
    ('flags-apart', 'relative path', 'rm -f -r tmp'),
    ('flags-capital', 'relative path', 'rm -Rf tmp'),
    ('flags-after', 'relative path', 'rm tmp -rf'),
    ('flags-long', 'relative path', 'rm --force --recursive tmp'),
    ('flags-short-long', 'relative path', 'rm --rec tmp'),
    ('double-dash', 'relative path', 'rm -rf -- tmp'),
    ('full-name', 'relative path', '/bin/rm -rf tmp'),
    ('escaped-name', 'relative path', r'\rm -rf tmp'),
    ('assignment', 'relative path', 'LC_ALL=C rm -rf tmp'),
    ('then', 'relative path', 'if true; then rm -rf tmp; fi'),
    ('after-and', 'relative path', 'true && rm -rf tmp'),
    ('after-or', 'relative path', 'true||rm -rf tmp'),
    ('after-newline', 'relative path', 'true\nrm -rf tmp'),
    ('continued-line', 'relative path', 'rm -rf \\\n tmp'),
    ('background', 'relative path', 'sleep 1 & rm -rf tmp'),
    ('subshell', 'relative path', '(rm -rf tmp)'),
    ('group', 'relative path', '{ rm -rf tmp; }'),
    ('redirected', 'relative path', 'rm -rf tmp 2>/dev/null'),
    ('redirect-first', 'relative path', '>/dev/null rm -rf tmp'),
    ('inside-substitution', 'relative path', 'echo "$(rm -rf tmp)"'),
    ('inside-backticks', 'relative path', 'echo `rm -rf tmp`'),
    ('process-substitution', 'relative path', 'cat <(rm -rf tmp)'),
    ('bash-c', 'relative path', "bash -c 'rm -rf tmp'"),
    ('bash-lc', 'relative path', 'bash -lc "cd /x && rm -rf tmp"'),
    ('eval', 'relative path', "eval 'rm -rf tmp'"),
    ('sudo', 'relative path', 'sudo -n rm -rf tmp'),
    ('timeout', 'relative path', 'timeout 5 rm -rf tmp'),
    ('sudo-bash', 'relative path', "sudo bash -c 'rm -rf tmp'"),
    ('xargs', 'come from another command', 'ls | xargs rm -rf'),
    ('find-exec', 'relative path "{}"', r'find . -name x -exec rm -rf {} \;'),
    ('find-exec-variable', 'variable or substitution', r'find /x -exec rm -rf "$W" \;'),
    ('shell-heredoc', 'relative path', 'bash <<EOF\nrm -rf tmp\nEOF'),
    ('after-heredoc', 'relative path', "cat <<'EOF'\ntext\nEOF\nrm -rf tmp"),
    ('unreadable', 'cannot be read', "rm -rf 'tmp"),
]
ALLOWED = [
    ('own-folder', 'rm -rf {R}/tmp/ab-w2b-x'),
    ('own-folder-below', 'rm -rf {R}/tmp/ab-w2b-x/build'),
    ('own-folder-pattern', 'rm -rf {R}/tmp/ab-w2b-x/*'),
    ('own-folder-quoted', 'rm -rf "{R}/tmp/ab-w2b-x"'),
    ('find-exec-plain', r'find /x -exec rm -rf /x/y \;'),
    ('own-two', 'rm -rf {R}/tmp/ab-w2b-x {R}/tmp/ab-w2b-y'),
    ('scratchpad', 'rm -rf {S}/probe'),
    ('scratchpad-pattern', 'rm -rf {S}/*'),
    ('elsewhere', 'rm -rf /home/someone/own/folder'),
    ('pattern-beside-root', 'rm -rf {P}/*.bak'),
    ('not-recursive', 'rm tmp/file'),
    ('not-recursive-variable', 'rm -f "$file"'),
    ('git-rm', 'git rm -r old'),
    ('worktree-remove', 'git worktree remove {R}/tmp/ab-w2b-x'),
    ('commit-message', 'git commit -m "never rm -rf tmp"'),
    ('commit-heredoc', "git commit -F - <<'EOF'\nnever run\nrm -rf tmp\nEOF"),
    ('grep', "grep -rn 'rm -rf tmp' ."),
    ('echo-words', 'echo rm -rf tmp'),
    ('comment', 'ls # then; rm -rf tmp'),
    ('dollar-single', "rm -rf '{R}/tmp/ab-w2b-x/$name'"),
    ('redirect-target', 'rm -rf {R}/tmp/ab-w2b-x >out 2>&1'),
    ('unreadable-other', "echo 'it"),
    ('empty', ''),
]
MUTANTS = [
    ('relative', "if not name.startswith('/'):", 'if False:'),
    ('variable', '    if word.variable:', '    if False:'),
    ('substitution', "            self.inner.append(self.until(')'))\n        elif", "            self.inner.append(self.until(')'))\n            return\n        elif"),
    ('tmp', 'if path == shared:', 'if False:'),
    ('tmp-dots', "(os.path.realpath(fixed), os.path.normpath('/' + fixed.lstrip('/')))", '(fixed,)'),
    ('tmp-link', "(os.path.realpath(fixed), os.path.normpath('/' + fixed.lstrip('/')))", '(os.path.normpath(fixed),)'),
    ('tmp-pattern', 'if word.glob_at is not None:', 'if False:'),
    ('root', '            if pattern is None:', '            if False:'),
    ('root-pattern', "if '{' in pattern or fnmatch", "if '{' in pattern or False and fnmatch"),
    ('root-braces', "if '{' in pattern or fnmatch", 'if fnmatch'),
    ('pattern-beside-root', "if '{' in pattern or fnmatch", 'if True or fnmatch'),
    ('other-role', 'if not role or not folder.startswith', 'if not role or False and not folder.startswith'),
    ('longer-role', "folder.startswith(role + '-')", 'folder.startswith(role)'),
    ('no-role', 'if not role or not folder', 'if role and not folder'),
    ('other-start', "name.removeprefix('ab-') in roles", 'True'),
    ('after-cd', "[os.environ.get('CLAUDE_PROJECT_DIR'), call.get('cwd')]", "[call.get('cwd')]"),
    ('codex', "[os.environ.get('CLAUDE_PROJECT_DIR'), call.get('cwd')]", "[os.environ.get('CLAUDE_PROJECT_DIR')]"),
    ('xargs', "if fed:", 'if False:'),
    ('find-exec-plain', "name == 'find':", 'False:'),
    ('sudo', "{'sudo', 'doas'", "{'doas'"),
    ('bash-c', '    elif name in SHELLS:', '    elif False:'),
    ('eval', "elif name == 'eval':", 'elif False:'),
    ('inside-substitution', '    for inner in lexer.inner:', '    for inner in []:'),
    ('unreadable', "raise Refused('a recursive rm in a command that cannot be read') from None", 'pass'),
    ('flags-capital', "'r' in text or 'R' in text", "'r' in text"),
    ('flags-short-long', "'--recursive'.startswith(text)", "text == '--recursive'"),
    ('not-recursive', '    if not recursive:', '    if False:'),
    ('shell-heredoc', 'in SHELLS:\n                        self.inner', 'in ():\n                        self.inner'),
    ('commit-heredoc', 'if owner and os.path.basename(owner[0].text) in SHELLS:', 'if owner:'),
    ('comment', "elif c == '#' and word is None:", 'elif False:'),
    ('off-switch', 'if os.path.exists(OFF):', 'if False:'),
    ('hint', '{why}. {HINT}', '{why}.'),
]


def suite(hook):
    failed = []
    with tempfile.TemporaryDirectory(prefix='rm-guard-', dir=scratch()) as top:
        parent = Path(top, 'src')
        root = parent / 'repo'
        hooks = root / '.ai-team/hooks'
        for folder in (hooks, root / '.ai-team/ab-w2b', root / '.ai-team/dir', root / '.ai-team/tests', root / 'tmp/ab-w2b-x', Path(top, 'pad')):
            folder.mkdir(parents=True)
        shutil.copy(hook, hooks / 'rm-guard')
        (root / '.ai-team/roster').write_text('# role account\ndir x Director\nw2b x Worker\n')
        (root / 'way').symlink_to(root / 'tmp')

        def ask(text, start='.ai-team/ab-w2b', cwd=None, raw=None):
            env = {'PATH': os.environ['PATH']}
            if start:
                env['CLAUDE_PROJECT_DIR'] = str(root / start)
            call = {'hook_event_name': 'PreToolUse', 'tool_name': 'Bash', 'cwd': str(root / cwd) if cwd else '/', 'tool_input': {'command': text}}
            done = subprocess.run([hooks / 'rm-guard'], input=json.dumps(call) if raw is None else raw, env=env, cwd='/', capture_output=True, text=True, timeout=20)
            return done.returncode, done.stdout, done.stderr

        def fill(text):
            return text.replace('{R}', str(root)).replace('{P}', str(parent)).replace('{S}', str(Path(top, 'pad')))

        def expect(name, got, why=None):
            code, out, err = got
            if why is None:
                good = (code, out, err) == (0, '', '')
            else:
                good = code == 2 and out == '' and why in err and err.count('\n') == 1 and '.ai-team/clean.sh' in err and 'full path of your own directory' in err
            if not good:
                failed.append(name)
                print(f'FAIL {name}: exit {code}, {out!r}, {err!r}')

        for name, why, text in REFUSED:
            expect(name, ask(fill(text)), why)
        for name, text in ALLOWED:
            expect(name, ask(fill(text)))
        own = fill('rm -rf {R}/tmp/ab-w2b-x')
        expect('after-cd', ask(own, cwd='src'))
        expect('codex', ask(own, start=None, cwd='.ai-team/ab-w2b'))
        expect('plain-folder-role', ask(fill('rm -rf {R}/tmp/ab-dir-x'), start='.ai-team/dir'))
        expect('no-role', ask(own, start=None), 'known to be yours; run it from your own .ai-team/ folder')
        expect('other-start', ask(fill('rm -rf {R}/tmp/ab-tests-x'), start='.ai-team/tests'), 'not in a tmp/ folder known to be yours')
        expect('no-command', ask(None, raw='{"tool_name":"Bash","tool_input":{}}'))
        code, _, _ = ask(None, raw='not json')
        if code in (0, 2):
            failed.append('bad-input')
            print(f'FAIL bad-input: exit {code}, wanted a failure that is no verdict')
        if 'FAIL hint' not in failed and '.ai-team/clean.sh' not in ask('rm -rf tmp')[2]:
            failed.append('hint')
            print('FAIL hint: a refusal does not say what to do instead')
        (hooks / 'off.local').touch()
        expect('off-switch', ask('rm -rf tmp'))
    return failed


def scratch():
    folder = TREE / 'tmp'
    folder.mkdir(exist_ok=True)
    return folder


def mutants():
    source, bad = HOOK.read_text(), 0
    with tempfile.TemporaryDirectory(prefix='rm-guard-mutants-', dir=scratch()) as top:
        for name, old, new in MUTANTS:
            if source.count(old) != 1:
                print(f'NOT APPLIED {name}: {source.count(old)} places')
                bad += 1
                continue
            mutant = Path(top, 'rm-guard')
            mutant.write_text(source.replace(old, new))
            mutant.chmod(0o755)
            compile(mutant.read_text(), name, 'exec')
            done = subprocess.run([sys.executable, '-B', __file__, mutant], capture_output=True, text=True)
            killed = f'FAIL {name}:' in done.stdout
            bad += not killed
            print('KILLED' if killed else 'SURVIVED', name)
    return bad


if __name__ == '__main__':
    if sys.argv[1:] == ['--mutants']:
        sys.exit(bool(mutants()))
    wrong = suite(Path(sys.argv[1]) if sys.argv[1:] else HOOK)
    print(f'rm-guard-test: {len(REFUSED) + len(ALLOWED) + 9 - len(wrong)} passed, {len(wrong)} failed')
    sys.exit(bool(wrong))
