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
import time

TREE = Path(__file__).resolve().parents[2]
HOOK = TREE / '.ai-team/hooks/rm-guard'

# name, the reason a refusal must give, command. {R} is a throwaway repository root, {S} the session's scratchpad, {H} a home.
REFUSED = [
    ('relative', 'relative path "tmp"', 'rm -rf tmp'),
    ('relative-dot', 'relative path "./tmp"', 'rm -rf ./tmp'),
    ('relative-after-cd', 'relative path "build"', 'cd {R}/tmp/ab-w2b-x && rm -rf build'),
    ('bare-pattern', 'relative path "*"', 'rm -rf *'),
    ('second-target', 'relative path "tmp"', 'rm -rf {R}/tmp/ab-w2b-x tmp'),
    ('tmp', 'shared tmp/ itself', 'rm -rf {R}/tmp'),
    ('tmp-slash', 'shared tmp/ itself', 'rm -rf {R}/tmp/'),
    ('tmp-quoted', 'shared tmp/ itself', "rm -rf '{R}/tmp'"),
    ('tmp-dots', 'shared tmp/ itself', 'rm -rf {R}/tmp/ab-w2b-x/..'),
    ('tmp-link', 'shared tmp/ itself', 'rm -rf {R}/way/'),
    ('tmp-pattern', 'shared tmp/ itself', 'rm -rf {R}/tmp/ab-w2b-*'),
    ('root', 'repository root', 'rm -rf {R}'),
    ('above-root', 'a folder that holds the repository', 'rm -rf {P}'),
    ('slash', 'a folder that holds the repository', 'rm -rf /'),
    ('root-pattern', 'in the repository and not in your own', 'rm -rf {R}/t*'),
    ('root-braces', 'in the repository and not in your own', 'rm -rf {R}/{tmp,x}'),
    ('above-root-braces', 'a folder that holds the repository', 'rm -rf {P}/{repo,x}'),
    ('above-root-pattern', 'a folder that holds the repository', 'rm -rf {P}/*'),
    ('other-role', 'in the repository and not in your own tmp/ab-w2b-*', 'rm -rf {R}/tmp/ab-w1b-x'),
    ('longer-role', 'in the repository and not in your own tmp/ab-w2b-*', 'rm -rf {R}/tmp/ab-w2b2-x'),
    ('gate-folder', 'in the repository and not in your own tmp/ab-w2b-*', 'rm -rf {R}/tmp/gate'),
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
    ('find-exec', 'relative path "."', r'find . -name x -exec rm -rf {} \;'),
    ('find-exec-variable', 'variable or substitution', r'find /x -exec rm -rf "$W" \;'),
    ('shell-heredoc', 'relative path', 'bash <<EOF\nrm -rf tmp\nEOF'),
    ('after-heredoc', 'relative path', "cat <<'EOF'\ntext\nEOF\nrm -rf tmp"),
    ('usr', 'a folder that holds the repository', 'rm -rf /usr/local/../../'),
    ('home-own', 'a home directory', 'rm -rf {H}'),
    ('home-own-all', 'a home directory', 'rm -rf {H}/*'),
    ('home-tilde', 'a home directory', 'rm -rf ~'),
    ('home-user', 'a home directory', 'rm -rf /home/someone/'),
    ('home-users', 'a home directory', 'rm -rf /home/some*'),
    ('home-all', 'a home directory', 'rm -rf /home'),
    ('home-root', 'a home directory', 'rm -rf /root'),
    ('notes', 'the team keeps that', 'rm -rf {H}/.local/state/ab-dvp-notes'),
    ('notes-below', 'the team keeps that', 'rm -rf {H}/.local/state/ab-dvp-notes/a/b'),
    ('notes-inside-pattern', 'the team keeps that', 'rm -rf {H}/.local/state/ab-dvp-notes/*'),
    ('rollback', 'the team keeps that', 'rm -rf {H}/.local/state/ab-dvp-rollback'),
    ('rollback-below', 'the team keeps that', 'rm -rf {H}/.local/state/ab-dvp-rollback/x'),
    ('kept-link', 'the team keeps that', 'rm -rf {H}/notes-way/a'),
    ('kept-above', 'the team keeps that', 'rm -rf {H}/.local/state'),
    ('kept-pattern', 'the team keeps that', 'rm -rf {H}/.local/state/ab-*'),
    ('repo-git', 'in the repository and not', 'rm -rf {R}/.git'),
    ('repo-src', 'in the repository and not', 'rm -rf {R}/src'),
    ('repo-team', 'in the repository and not', 'rm -rf {R}/.ai-team'),
    ('repo-pattern', 'in the repository and not', 'rm -rf {R}/*.md'),
    ('repo-dots', 'in the repository and not', 'rm -rf {R}/tmp/ab-w2b-x/../../Plans'),
    ('repo-link', 'in the repository and not', 'rm -rf {H}/repo-way/Plans'),
    ('home-variable', 'the team keeps that', 'rm -rf "$HOME/.local/state"'),
    ('home-variable-braces', 'the team keeps that', 'rm -rf ${HOME}/.local/state'),
    ('home-longer-name', 'variable or substitution', 'rm -rf "$HOMES/x"'),
    ('home-default', 'variable or substitution', 'rm -rf "${HOME:-/}/x"'),
    ('home-reset', 'variable or substitution', 'HOME=/x; rm -rf "$HOME/y"'),
    ('home-quoted-tilde', 'relative path "~/x"', "rm -rf '~/x'"),
    ('home-other-user', 'relative path "~root/x"', 'rm -rf ~root/x'),
    ('find-start', 'in the repository and not', r'find {R}/src -name x -exec rm -rf {} +'),
    ('find-second-exec', 'in the repository and not', r'find {R}/src -exec echo {} \; -exec rm -rf {} \;'),
    ('find-no-start', 'relative path "."', r'find -name x -exec rm -rf {} +'),
    ('find-exec-shell', 'variable or substitution', r"find /x -exec sh -c 'rm -rf \"$1\"' _ {} \;"),
    ('find-delete', 'in the repository and not', 'find {R}/src -name x -delete'),
    ('find-delete-sudo', 'in the repository and not', 'sudo find -L {R}/src -delete'),
    ('git-clean', 'relative path "."', 'git clean -fd'),
    ('git-clean-ignored', 'relative path "."', 'git clean -f -x'),
    ('git-clean-path', 'the repository root', 'git -c a.b=c -C {R} clean -fdx'),
    ('dash-heredoc-ends', 'relative path', 'cat <<-EOF\n\ttext\n\tEOF\nrm -rf tmp'),
    ('tabs', 'relative path "tmp"', 'rm\t-rf\ttmp'),
    ('carriage-return', 'relative path', 'true\r\nrm -rf tmp\r\n'),
    ('dollar-quote-escape', 'relative path "tmp"', r"echo $'it\'s' 'x'; rm -rf tmp"),
    ('dollar-quote-hidden', 'variable or substitution', r"rm -rf $'/x\x2fy'"),
    ('bash-c-dashes', 'relative path', "bash -c -- 'rm -rf tmp'"),
    ('bash-c-options', 'relative path', "bash -ec 'rm -rf tmp'"),
    ('time-p', 'relative path', 'time -p rm -r tmp'),
    ('which-rm', 'relative path', '$(which rm) -r tmp'),
    ('which-rm-backticks', 'relative path', '`which rm` -r tmp'),
    ('piped-to-bash', 'relative path', "echo 'rm -rf tmp' | bash"),
    ('piped-through', 'relative path', "echo 'rm -rf tmp' | tee log | sudo bash"),
    ('heredoc-piped', 'relative path', 'cat <<EOF | bash\nrm -rf tmp\nEOF'),
    ('here-string', 'relative path', "bash <<< 'rm -rf tmp'"),
    ('sourced', 'relative path', "source <(echo 'rm -rf tmp')"),
    ('dot-sourced', 'relative path', ". <(printf 'rm -rf tmp')"),
    ('too-long', 'over 256 KiB', 'echo ' + 'x' * 256 * 1024),
    ('nested-variable', 'variable or substitution', 'bash -c "rm -rf $D"'),
    ('nested-variable-below', 'variable or substitution', 'sudo sh -c "rm -rf $W/tmp"'),
    ('nested-eval', 'variable or substitution', 'eval "rm -rf $D"'),
    ('nested-substitution', 'variable or substitution', 'bash -c "rm -rf $(cat list)"'),
    ('nested-backticks', 'variable or substitution', 'bash -c "rm -rf `cat list`"'),
    ('nested-piped', 'variable or substitution', 'echo rm -rf $D | sh'),
    ('nested-piped-quoted', 'variable or substitution', 'echo "rm -rf $D" | sh'),
    ('nested-twice', 'variable or substitution', "bash -c \"bash -c 'rm -rf $D/x'\""),
    ('nested-heredoc', 'variable or substitution', 'bash <<EOF\nrm -rf $D\nEOF'),
    ('pattern-link', 'with a / after it', 'rm -r {H}/notes-w*/'),
    ('pattern-link-tmp', 'with a / after it', 'rm -r {H}/repo-w*/tmp'),
    ('pattern-braces-up', 'with a / after it', 'rm -rf {R}/tmp/ab-w2b-x/{a,../../src}'),
    ('home-outer', 'relative path "~/usr"', "HOME=/ bash -c 'rm -rf ~/usr'"),
    ('unreadable-git', 'cannot be read', "git -C {R} clean -fdx 'x"),
    ('unreadable-find', 'cannot be read', "find {R}/tmp -delete 'x"),
    ('unreadable-after-git', 'the repository root', "git -C {R} clean -fdx\necho it's"),
    ('unreadable-after-find', 'shared tmp/ itself', "find {R}/tmp -delete\necho it's"),
    ('group-braces', 'relative path "tmp"', "{ echo 'rm -rf tmp'; echo x; } | bash"),
    ('group-brackets', 'relative path "tmp"', "(echo 'rm -rf tmp'; echo x) 2>&1 | bash"),
    ('group-nested', 'relative path "tmp"', "( (echo 'rm -rf tmp'; echo x) | cat; echo y) | bash"),
    ('group-loop', 'variable or substitution', 'for d in a b; do echo "rm -rf $d"; done | sh'),
    ('printf-line', 'relative path "tmp"', r"printf '%s\n' 'rm -rf tmp' | bash"),
    ('printf-word', 'relative path "tmp"', "printf %s 'rm -rf tmp' | bash"),
    ('echo-second-line', 'relative path "tmp"', r"echo -e 'ls\nrm -rf tmp' | bash"),
    ('git-work-tree', 'the repository root', 'git -C {R}/tmp/ab-w2b-x --work-tree={R} clean -fdx'),
    ('git-work-tree-apart', 'the repository root', 'git -C {R}/tmp/ab-w2b-x --work-tree {R} clean -fdx'),
    ('git-two-starts', 'in the repository and not', 'git -C {R}/tmp/ab-w2b-x -C ../../src clean -fdx'),
    ('git-clean-named', 'in the repository and not', 'git -C {R}/tmp/ab-w2b-x clean -fdx {R}/src'),
    ('git-clean-relative', 'relative path "."', 'git clean -fdx src'),
    ('git-submodules', 'relative path "."', 'git submodule foreach --recursive git clean -fdx'),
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
    ('home-below', 'rm -rf {H}/src/x /home/someone/x'),
    ('home-some', 'rm -rf {H}/old-*'),
    ('state-beside', 'rm -rf {H}/.local/state/other {H}/.local/state/ab-dvp-notes2'),
    ('notes-file', 'rm {H}/.local/state/ab-dvp-notes/one.md'),
    ('rollback-file', 'rm -f {H}/.local/state/ab-dvp-rollback/one'),
    ('home-tilde-below', 'rm -rf ~/x'),
    ('home-variable-below', 'rm -rf "$HOME/x" ${HOME}/y'),
    ('find-outside', 'find /outside/path -name x -exec rm -rf {} +'),
    ('find-delete-outside', 'find /outside/path -name x -delete'),
    ('find-delete-own', 'find {R}/tmp/ab-w2b-x -name x -delete'),
    ('find-plain', 'find . -name rm'),
    ('git-clean-own', 'git -C {R}/tmp/ab-w2b-x clean -fdx'),
    ('git-clean-dry', 'git clean -ndx'),
    ('git-clean-files', 'git clean -f'),
    ('carried-git-rm', 'time git rm -r old'),
    ('piped-elsewhere', "echo 'rm -rf tmp' | cat"),
    ('or-is-no-pipe', "echo 'rm -rf tmp' || bash"),
    ('own-piped-to-bash', "echo 'rm -rf {R}/tmp/ab-w2b-x' | bash"),
    ('dollar-quote', "rm -rf $'{S}/probe'"),
    ('dollar-double-quote', 'rm -rf $"{S}/probe"'),
    ('plain-heredoc-ends', 'cat <<EOF\n\tEOF\nrm -rf tmp\nEOF'),
    ('nested-own', 'bash -c "rm -rf {R}/tmp/ab-w2b-x && echo $D"'),
    ('git-clean-own-named', 'git clean -fdx {R}/tmp/ab-w2b-x'),
    ('git-clean-exclude', 'git -C {R}/tmp/ab-w2b-x clean -fdx -e notes'),
    ('git-clean-exclude-rooted', 'git -C {R}/tmp/ab-w2b-x clean -fdx -e /home'),
    ('group-elsewhere', "(echo 'rm -rf tmp') | cat; bash x"),
    ('group-not-piped', "(echo 'rm -rf tmp'); bash x"),
    ('unreadable-after-own', "git -C {R}/tmp/ab-w2b-x clean -fdx\necho it's"),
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
# Input the guard cannot use: it blocks and says that it failed.
BROKEN = [
    ('bad-json', 'not json'),
    ('bad-byte', b'{"tool_input":{"command":"\xff"}}'),
    ('bad-call', '[]'),
    ('bad-tool-input', '{"tool_input":"rm -rf tmp"}'),
    ('bad-command', '{"tool_input":{"command":7}}'),
    ('too-deep', json.dumps({'tool_input': {'command': '"$(' * 60000}})),
]
# Long commands under the limit must still be judged well inside the hook's timeout of 5 seconds.
SLOW = [
    ('slow-dollars', '$x' * 120000),
    ('slow-rm-words', "rm " * 80000 + "'"),
    ('slow-quotes', '"$(' * 300 + ')"' * 300),
    ('slow-pipes', 'a|' * 120000),
    ('slow-shells', 'bash a|' * 30000),
    ('slow-groups', '(' * 60000 + 'a' + ')|a' * 60000),
    ('slow-unread', 'git clean ' * 26000 + "'"),
    ('slow-heredocs', 'cat <<E\nE\n' * 20000),
]
MUTANTS = [
    ('nested-variable', 'Lexer(text, context.home)', "Lexer(text.replace(UNSEEN, ''), context.home)"),
    ('nested-piped', "' '.join(words_out)", "' '.join(words_out).replace(UNSEEN, '')"),
    ('pattern-link', "if '/' in name[word.glob_at:]:", 'if False:'),
    ('home-outer', 'Context(context.role, lexer.home is not None)', 'Context(context.role, True)'),
    ('unreadable-git', r"|\bgit\b", r"|\bgitx\b"),
    ('unreadable-find', r"|\bfind\b", r"|\bfindx\b"),
    ('unreadable-after-own', 'UNREAD.search(text, lexer.start)', 'UNREAD.search(text)'),
    ('group-braces', 'if words[0].text in GROUPS:', 'if False:'),
    ('group-loop', "'for': 'done', ", ''),
    ('group-brackets', "closed = opened.pop() if opened else None", 'closed = None'),
    ('group-not-piped', 'if piped and closed is not None:', 'if closed is not None:'),
    ('slow-groups', 'self.commands[last].group = start', 'pass'),
    ('printf-word', " + [text for text in words_out if ' ' in text]", ''),
    ('echo-second-line', "text.replace('\\\\n', '\\n')", 'text'),
    ('git-work-tree', 'target(tree or base, context)', 'target(base, context)'),
    ('git-two-starts', "Word(base.text + '/' + given.text)", 'base'),
    ('git-clean-named', "        if word.text.startswith('/'):\n            target", '        if False:\n            target'),
    ('git-clean-own-named', "if not paths or any(not w.text.startswith('/') for w in paths):", 'if True:'),
    ('git-clean-exclude-rooted', "elif text in ('-e', '--exclude'):", 'elif False:'),
    ('git-submodules', "if words[0].text == 'submodule' and", 'if False and'),
    ('relative', "if not name.startswith('/'):", 'if False:'),
    ('variable', '    if word.variable:', '    if False:'),
    ('substitution', "            word.ran.append(text)\n        elif self.s.startswith('{'", "            word.ran.append(text)\n            return\n        elif self.s.startswith('{'"),
    ('tmp', 'if path == SHARED:', 'if False:'),
    ('tmp-dots', "(os.path.realpath(fixed), os.path.normpath('/' + fixed.lstrip('/')))", '(fixed,)'),
    ('tmp-link', "(os.path.realpath(fixed), os.path.normpath('/' + fixed.lstrip('/')))", "(os.path.normpath('/' + fixed.lstrip('/')),)"),
    ('tmp-pattern', 'if word.glob_at is not None:', 'if False:'),
    ('root', 'if path == ROOT and pattern is None:', 'if False:'),
    ('repo-git', "if (path + '/').startswith(ROOT + '/'):", "if (path + '/').startswith(SHARED + '/'):"),
    ('repo-pattern', "if (path + '/').startswith(ROOT + '/'):", "if path.startswith(ROOT + '/'):"),
    ('repo-dots', "(os.path.realpath(fixed), os.path.normpath('/' + fixed.lstrip('/')))", '(fixed,)'),
    ('repo-link', "(os.path.realpath(fixed), os.path.normpath('/' + fixed.lstrip('/')))", "(os.path.normpath('/' + fixed.lstrip('/')),)"),
    ('above-root', 'elif takes(ROOT, path, pattern):', 'elif False:'),
    ('above-root-pattern', "'{' in pattern or fnmatch.fnmatchcase(folder", "'{' in pattern or False and fnmatch.fnmatchcase(folder"),
    ('above-root-braces', "'{' in pattern or fnmatch.fnmatchcase(folder", 'fnmatch.fnmatchcase(folder'),
    ('pattern-beside-root', "'{' in pattern or fnmatch.fnmatchcase(folder", 'True or fnmatch.fnmatchcase(folder'),
    ('other-role', "if not folder.startswith(role + '-'):", 'if not folder:'),
    ('longer-role', "folder.startswith(role + '-')", 'folder.startswith(role)'),
    ('no-role', '            if not role:', "            if not role and (role := 'ab-w2b') is None:"),
    ('other-start', "name.removeprefix('ab-') in roles", 'True'),
    ('after-cd', "[os.environ.get('CLAUDE_PROJECT_DIR'), call.get('cwd')]", "[call.get('cwd')]"),
    ('codex', "[os.environ.get('CLAUDE_PROJECT_DIR'), call.get('cwd')]", "[os.environ.get('CLAUDE_PROJECT_DIR')]"),
    ('home-own', 'path == os.path.realpath(HOME) or ', ''),
    ('home-user', '(/[^/]+)?', ''),
    ('home-all', '/home(/[^/]+)?', '/home/[^/]+'),
    ('home-root', "r'/root|", "r'"),
    ('home-users', "path == '/home' or ", ''),
    ('home-own-all', " or fnmatch.fnmatchcase('any-name', pattern)", ''),
    ('home-some', "fnmatch.fnmatchcase('any-name', pattern)", 'True'),
    ('home-tilde-below', "elif c == '~' and word is None", "elif False and word is None"),
    ('home-other-user', r"[/\s;|&()<>]|$", ''),
    ('home-variable-below', "if name.group(0) == 'HOME' and self.home:", 'if False:'),
    ('home-variable-braces', "if text == 'HOME' and self.home:", "if text == 'HOME' and self.home and word.add('/x', True) is None:"),
    ('home-default', "if text == 'HOME' and", "if text.startswith('HOME') and"),
    ('home-reset', r" and not re.search(r'\bHOME=', text)", ''),
    ('notes', "'ab-dvp-rollback', 'ab-dvp-notes'", "'ab-dvp-rollback',"),
    ('rollback', "'ab-dvp-rollback', 'ab-dvp-notes'", "'ab-dvp-notes',"),
    ('notes-below', "(path + '/').startswith(folder + '/')", 'path == folder'),
    ('state-beside', "(path + '/').startswith(folder + '/')", 'path.startswith(folder)'),
    ('kept-above', ' or takes(folder, path, pattern):', ':'),
    ('xargs', 'if fed:', 'if False:'),
    ('find-exec', "elif name == 'find':", 'elif False:'),
    ('find-outside', "found if found and word.text.startswith('{}') else [word]", '[word]'),
    ('find-second-exec', 'command(run, context, found=starts)', 'return command(run, context, found=starts)'),
    ('find-no-start', "starts = starts or [Word('.')]", 'pass'),
    ('find-delete', "if word.text == '-delete':", 'if False:'),
    ('find-delete-sudo', "re.fullmatch(r'-[HLP]+|-O\\d', words[0].text)", 'False'),
    ('git-clean', "elif name == 'git':", 'elif False:'),
    ('git-clean-ignored', "set('dxX') &", "set('d') &"),
    ('git-clean-path', "('-C', '-c', '--work-tree', ", "('-C', '--work-tree', "),
    ('git-clean-own', "base = given if", "base = base if"),
    ('git-clean-dry', "if 'n' in short or", 'if'),
    ('git-clean-files', " or not set('dxX') & set(short):", ':'),
    ('carried-git-rm', "('rm', 'find', 'git')", "('rm', 'find')"),
    ('sudo', "{'sudo', 'doas'", "{'doas'"),
    ('time-p', "'exec', 'time', 'stdbuf'", "'exec', 'stdbuf'"),
    ('which-rm', r" or any(re.search(r'\brm\b', text) for text in words[0].ran)", ''),
    ('bash-c', '        if text is not None:', '        if False:'),
    ('bash-c-dashes', " if not w.text.startswith('-')), None)", '), None)'),
    ('bash-c-options', "r'-[a-zA-Z]*c[a-zA-Z]*'", "r'-c'"),
    ('eval', "elif name == 'eval':", 'elif False:'),
    ('inside-substitution', '    for inner in lexer.inner:', '    for inner in []:'),
    ('unreadable', "raise Refused('a recursive rm in a command that cannot be read') from None", 'pass'),
    ('flags-capital', "'r' in text or 'R' in text", "'r' in text"),
    ('flags-short-long', "'--recursive'.startswith(text)", "text == '--recursive'"),
    ('not-recursive', '    if not recursive:', '    if False:'),
    ('shell-heredoc', 'words.fed + upstream:', 'upstream:'),
    ('commit-heredoc', '        if reads_commands(words):', '        if True:'),
    ('piped-to-bash', 'words.fed + upstream:', 'words.fed:'),
    ('piped-through', 'upstream += written(words)', 'upstream = written(words)'),
    ('heredoc-piped', "for text in texts] + words.fed", 'for text in texts]'),
    ('or-is-no-pipe', 'end_command(piped=not both)', 'end_command(piped=True)'),
    ('here-string', "elif skip == '<<<':", 'elif False:'),
    ('sourced', 'for source in words.sourced:', 'for source in []:'),
    ('dot-sourced', "names[0] in ('source', '.')", "names[0] == 'source'"),
    ('dash-heredoc-ends', "(line.lstrip('\\t') if dashed else line)", 'line'),
    ('plain-heredoc-ends', "(line.lstrip('\\t') if dashed else line)", "line.lstrip('\\t')"),
    ('tabs', "elif c in ' \\t':", "elif c == ' ':"),
    ('dollar-quote', "elif c == '$' and self.s.startswith(\"'\", self.i):\n                    self", 'elif False:\n                    self'),
    ('dollar-double-quote', """elif c == '$' and self.s.startswith('"', self.i):""", 'elif False:'),
    ('dollar-quote-escape', r"((?:[^'\\]|\\.)*)", "([^']*)"),
    ('dollar-quote-hidden', '            word.add(UNSEEN, True)\n\n    def dollar(', '            pass\n\n    def dollar('),
    ('comment', "elif c == '#' and word is None:", 'elif False:'),
    ('too-long', 'if len(text) > LONGEST:', 'if False:'),
    ('bad-json', '    except Exception as error:', '    except ZeroDivisionError as error:'),
    ('list-command', 'if isinstance(text, list):', 'if False:'),
    ('slow-shells', 'upstream = []  # judged', 'pass  # judged'),
    ('slow-quotes', 'if not self.nested:', 'if True:'),
    ('off-switch', 'if os.path.exists(OFF):', 'if False:'),
    ('hint', '{why}. {HINT}', '{why}.'),
]


def repository(top, hook):
    """A throwaway repository with this guard in it, beside a scratchpad and a home."""
    parent = Path(top, 'src')
    root = parent / 'repo'
    hooks = root / '.ai-team/hooks'
    for folder in (hooks, root / '.ai-team/ab-w2b', root / '.ai-team/dir', root / '.ai-team/tests', root / 'tmp/ab-w2b-x', Path(top, 'pad'), Path(top, 'home/.local/state/ab-dvp-notes/a')):
        folder.mkdir(parents=True)
    shutil.copy(hook, hooks / 'rm-guard')
    (root / '.ai-team/roster').write_text('# role account\ndir x Director\nw2b x Worker\n')
    (root / 'way').symlink_to(root / 'tmp')
    Path(top, 'home/repo-way').symlink_to(root)
    Path(top, 'home/notes-way').symlink_to(Path(top, 'home/.local/state/ab-dvp-notes'))

    def fill(text):
        return text.replace('{R}', str(root)).replace('{P}', str(parent)).replace('{S}', str(Path(top, 'pad'))).replace('{H}', str(Path(top, 'home')))
    return root, hooks, fill


def suite(hook):
    failed = []
    with tempfile.TemporaryDirectory(prefix='rm-guard-', dir=scratch()) as top:
        root, hooks, fill = repository(top, hook)

        def ask(text, start='.ai-team/ab-w2b', cwd=None, raw=None):
            env = {'PATH': os.environ['PATH'], 'HOME': str(Path(top, 'home'))}
            if start:
                env['CLAUDE_PROJECT_DIR'] = str(root / start)
            call = {'hook_event_name': 'PreToolUse', 'tool_name': 'Bash', 'cwd': str(root / cwd) if cwd else '/', 'tool_input': {'command': text}}
            done = subprocess.run([hooks / 'rm-guard'], input=json.dumps(call).encode() if raw is None else raw if isinstance(raw, bytes) else raw.encode(), env=env, cwd='/', capture_output=True, timeout=10)
            return done.returncode, done.stdout.decode(), done.stderr.decode()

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
        for name, raw in BROKEN:
            code, out, err = ask(None, raw=raw)
            if code != 2 or out or 'the guard itself failed' not in err or err.count('\n') != 1 or 'off switch' not in err:
                failed.append(name)
                print(f'FAIL {name}: exit {code}, {out!r}, {err!r}')
        expect('list-command', ask(None, raw='{"tool_input":{"command":["bash","-lc","rm -rf tmp"]}}'), 'relative path "tmp"')
        for name, text in SLOW:
            began = time.monotonic()
            try:
                ask(text)
            except subprocess.TimeoutExpired:
                pass
            if time.monotonic() - began > 2:
                failed.append(name)
                print(f'FAIL {name}: took {time.monotonic() - began:.1f} s')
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
    print(f'rm-guard-test: {len(REFUSED) + len(ALLOWED) + len(BROKEN) + len(SLOW) + 9 - len(wrong)} passed, {len(wrong)} failed')
    sys.exit(bool(wrong))
