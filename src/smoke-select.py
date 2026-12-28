#!/usr/bin/env python3
"""Resolve existing subsystem prefixes and a static check map; start no tests."""
import argparse
import json
from pathlib import Path
import re
import subprocess

ROOT = Path(__file__).resolve().parent.parent
ALL = 'ABCDEFGHIJKLMNOPQR'
NO_EXECUTABLE_CHECKS = 'no executable checks for changed paths: all fast'
RUST_ROOT = 'src/clients/rust/'
RUST_CHANGELOGS = {RUST_ROOT + 'CHANGELOG', RUST_ROOT + 'CHANGELOG.md'}
RUST_VERSION_FILES = {RUST_ROOT + 'Cargo.toml', RUST_ROOT + 'Cargo.lock'}


def prefixes(root):
    rows = []
    for line in (root/'Plans/subsystems.md').read_text().splitlines():
        match = re.match(r'\| ([A-R]) \| ([^|]+)\|', line)
        if match:
            rows.extend((prefix, match[1]) for prefix in re.findall(r'`([^`]+)`', match[2]))
    return rows


def ignored(path):
    return (path in ('src/internal/version/VERSION', 'src/agents/VERSION', 'src/agents/CHANGELOG.md')
            or re.fullmatch(r'CHANGELOG\..*\.md', path) is not None
            or re.fullmatch(r'src/agents/(standalone/)?[^/]+/CHANGELOG\.md', path) is not None)


def rust_package_version_neutral(data, lock):
    # Only the local package's version is exempt. A dependency change, another
    # package's version or any other edit to either file must still select Rust.
    header = r'\[\[package\]\]' if lock else r'\[package\]'
    sections = re.split(r'(?=^\[)', data, flags=re.M)
    candidates = [i for i, section in enumerate(sections)
                  if re.match(header + r'\s*\n', section)
                  and re.search(r'^name = "agent-bus"$', section, re.M)
                  and (not lock or not re.search(r'^source\s*=', section, re.M))]
    if len(candidates) != 1:
        return data
    i, = candidates
    sections[i] = re.sub(r'^version = "[^"\n]+"$', 'version = "<version>"', sections[i], count=1, flags=re.M)
    return ''.join(sections)


def rust_version_only(root, git, path):
    file = root/path
    if file.is_symlink() or not file.is_file():
        return False
    try:
        base = git('merge-base', 'main', 'HEAD').decode().strip()
        previous = git('show', f'{base}:{path}').decode()
        current = file.read_bytes().decode()
    except (subprocess.CalledProcessError, OSError, UnicodeError):
        return False
    lock = path.endswith('Cargo.lock')
    return previous != current and rust_package_version_neutral(previous, lock) == rust_package_version_neutral(current, lock)


def changed(root):
    def git(*args):
        return subprocess.check_output(['git', '-C', str(root), *args], stderr=subprocess.DEVNULL)
    try:
        git('rev-parse', '--verify', 'main')
        names = (git('diff', '--name-only', '--no-renames', '-z', 'main...HEAD')
                 + git('diff', '--name-only', '--no-renames', '-z', 'HEAD')
                 + git('ls-files', '--others', '--exclude-standard', '-z'))
        paths = {name.decode(errors='surrogateescape') for name in names.split(b'\0') if name}
        return sorted(path for path in paths
                      if path not in RUST_VERSION_FILES
                      or not rust_version_only(root, git, path))
    except subprocess.CalledProcessError:
        return None


def smoke_functions(root):
    return {name for script in ('src/smoke.sh', 'src/agents/smoke.sh')
            for name in re.findall(r'^(\w+)\(\) *\{', (root/script).read_text(), re.M)}


def use_owned_sets(root, config, paths, levels):
    # Reverse dependencies may need their fast checks. A normal set can only
    # replace a missing fast allowlist when its own paths actually changed.
    owned = [name for name, row in config['checks'].items()
             if any(path.startswith(tuple(row.get('paths', ()))) for path in paths)]
    needs_set = [name for name in owned if not config['fast'].get(name)]
    normal = smoke_functions(root) if needs_set else set()
    release_only = []
    for name in owned:
        if config['fast'].get(name):
            levels[name] = 'fast'
        elif name not in normal:
            raise ValueError(f'{name}: mapped check has no fast or normal set')
        elif name in config.get('release', {}):
            release_only.append(name)
        else:
            levels[name] = 'normal'
    return release_only


def whole_suites(root, config, paths):
    # A landing that changes an agent, or a file its suite loads, runs that agent's whole suite. An agent's check
    # is one whose row names the agent's own folder; agents/agent_map_test.py keeps the rows complete.
    # Any other check runs whole when a path under its row's whole_paths changed.
    folders = {file.parent.relative_to(root).as_posix() + '/' for pattern in ('*/agent.json', 'standalone/*/agent.json')
               for file in (root/'src/agents').glob(pattern)}
    changed_code = [path for path in paths if path.startswith('src/agents/')]
    return [name for name, row in config['checks'].items()
            if name.startswith('agent_') and folders & set(row.get('paths', ()))
            and any(path.startswith(tuple(row['paths'])) for path in changed_code)
            or any(path.startswith(tuple(row.get('whole_paths', ()))) for path in paths)]


def whole_go(root, config, paths, levels):
    # A landing runs all tests of each Go package it changes: (those packages, the ones too slow for that, the tests
    # left out). What a fast list that runs already has whole is not run twice. src/clients/go is client_go's.
    src, slow, changed = root/'src', config.get('slow_go', {}), set()
    for path in paths:
        if path.startswith(('src/cmd/', 'src/internal/', 'src/clients/fixture/')):
            folder = next(p for p in (root/path).parents if p == src or any(p.glob('*_test.go')))
            changed.add('./' + folder.relative_to(src).as_posix())
    changed -= {arg for check, rows in config['fast'].items() if levels[check] == 'fast' for row in rows
                if row['argv'][:2] == ['go', 'test'] and not any(a.startswith('-run') for a in row['argv']) for arg in row['argv']}
    changed.discard('./.')
    late = {package for package in changed if isinstance(slow.get(package), (int, float))}
    return sorted(changed - late), sorted(late), sorted(name for p in changed - late for name in slow.get(p, ()))


def plan(root, mode, targets='', paths=None):
    config = json.loads((root/'src/smoke-map.json').read_text())
    paths = changed(root) if paths is None else paths
    if paths is not None:
        paths = [path for path in paths if path not in RUST_CHANGELOGS]
    if not targets and paths is not None:
        docs_only = bool(paths) and all(path.endswith('.md') and not (root/path).is_symlink()
                                        and (not (root/path).exists() or (root/path).is_file()) for path in paths)
        if docs_only or all(ignored(path) for path in paths):
            # The live gate still recognizes this exact docs-only line.
            return {'action': 'links' if docs_only else 'empty', 'paths': paths,
                    'fallback': NO_EXECUTABLE_CHECKS if docs_only else '',
                    'modes': {}, 'reasons': {}, 'checks': dict.fromkeys(config['checks'], 'skip'),
                    'agents_only': False}
    paths = None if paths is None else [p for p in paths if not ignored(p)]
    # Path-only checks do not participate in subsystem or shared-path promotion.
    path_checks = {name: tuple(row['paths']) for name, row in config['checks'].items()
                   if row.get('paths_only')}
    explicit_release = mode == 'slow' and targets == 'all'
    path_levels = {name: 'fast' if explicit_release or any(path.startswith(scope) for path in paths or ()) else 'skip'
                   for name, scope in path_checks.items()}
    if explicit_release and 'client_rust' in path_levels:
        path_levels['client_rust'] = 'slow'
    path_prefixes = tuple(prefix for scope in path_checks.values() for prefix in scope)
    general_paths = None if paths is None else [path for path in paths if not path.startswith(path_prefixes)]
    rows = prefixes(root)
    direct, why, fallback = {}, {}, ''
    if targets:
        letters = ALL if targets == 'all' else targets.replace(',', '')
        if targets != 'all' and re.fullmatch(r'[A-R](?:,[A-R])*', targets) is None:
            raise ValueError('subsystems must be comma-separated letters A–R or all')
        direct = {c: [] for c in letters}
        why = {c: 'explicit override' for c in letters}
    elif general_paths is None:
        fallback = 'missing main diff base'
    else:
        for path in general_paths:
            if path.startswith('src/smoke') or path == 'src/agents/test-pool.py' or path.endswith(('/go.mod', '/go.sum', '/bun.lock', '/package-lock.json', '/Cargo.lock')) or path in ('go.mod', 'go.sum', 'Plans/subsystems.md'):
                fallback = 'shared test/build dependency: '+path
                break
            letter = next((letter for prefix, letter in rows if path.startswith(prefix)), None)
            if letter is None:
                fallback = 'unmapped path: '+path
                break
            direct.setdefault(letter, []).append(path)
            why[letter] = 'changed: '+', '.join(direct[letter])
    promoted = set(direct)
    broad = set(direct) if targets else set()
    if fallback:
        promoted, broad = set(ALL), set(ALL)
        why = {c: fallback for c in ALL}
    # A shared helper outside a platform prefix affects every check of its letter.
    for letter, files in direct.items():
        scoped = [prefix for row in config['checks'].values() if letter in row['tags'] and not row.get('paths_only') for prefix in row.get('paths', [])]
        if any(not any(path.startswith(prefix) for prefix in scoped) for path in files):
            broad.add(letter)
    todo = list(promoted)
    while todo:
        source = todo.pop()
        for target in config['reverse'].get(source, ''):
            broad.add(target)
            if target not in promoted:
                promoted.add(target)
                why[target] = 'reverse dependency of '+source
                todo.append(target)
    # The agent pack has its own tests and version: a change inside it runs
    # only the checks that own a changed path, never the daemon's or another
    # agent's (.claude/docs/testing.md#agent-shards).
    agents_only = not targets and not fallback and 'L' in direct and set(direct) <= set('LNOP')
    modes = {c: mode if c in promoted else 'fast' for c in ALL}
    levels = {}
    for check, row in config['checks'].items():
        if check in path_levels:
            levels[check] = path_levels[check]
            continue
        if not targets and general_paths == []:
            levels[check] = 'skip'
            continue
        active = []
        for tag in row['tags']:
            if tag not in promoted:
                continue
            if 'paths' not in row or tag in broad or targets or any(p.startswith(prefix) for p in direct.get(tag, []) for prefix in row['paths']):
                active.append(modes[tag])
        levels[check] = max(active, key=lambda x: ('fast','normal','slow').index(x)) if active else ('skip' if mode == 'fast' or agents_only else 'fast')
    # A non-docs path with no owning check still gets conservative coverage.
    if all(value == 'skip' for value in levels.values()):
        fallback = NO_EXECUTABLE_CHECKS
        levels = {name: path_levels.get(name, 'fast') for name in levels}
    # A fast set is an explicit essential-operation allowlist, never the
    # entire normal suite with its race detector removed.
    for check in levels:
        if levels[check] == 'fast' and check not in config['fast']:
            levels[check] = 'skip'
    release_only, whole, go = [], [], ([], [], [])
    if mode == 'fast' and not targets and general_paths:
        release_only = use_owned_sets(root, config, general_paths, levels)
        whole = whole_suites(root, config, general_paths)
        levels.update(dict.fromkeys(whole, 'normal'))
        go = whole_go(root, config, general_paths, levels)
        levels['go_packages'] = 'fast' if go[0] or go[1] else 'skip'
    # Stateful core sections share fixture prerequisites; retain those at fast.
    if any(level in ('normal','slow') for check,level in levels.items() if check.startswith('core_')):
        for check in levels:
            if check.startswith('core_') and levels[check] == 'skip': levels[check] = 'fast'
    # Release packaging runs only in the release run (.claude/docs/testing.md#gate-sets);
    # outside it a release check keeps at most its fast allowlist.
    if not (mode == 'slow' and targets == 'all'):
        for check in config.get('release', {}):
            if levels[check] != 'skip':
                levels[check] = 'fast' if check in config['fast'] else 'skip'
    return {'action': 'checks', 'paths': paths, 'fallback': fallback, 'modes': modes, 'reasons': why, 'checks': levels,
            'agents_only': agents_only, 'alone': config['alone'] if explicit_release else [],
            'release_only': release_only, 'whole': whole, 'go': go}


if __name__ == '__main__':
    parser = argparse.ArgumentParser()
    parser.add_argument('--mode', choices=['fast','normal','slow'], required=True)
    parser.add_argument('--targets', default='')
    parser.add_argument('--out', required=True)
    args = parser.parse_args()
    try:
        result = plan(ROOT,args.mode,args.targets)
    except ValueError as error:
        parser.error(str(error))
    rows = ''.join(f'{name}\t{level}\n' for name, level in result['checks'].items())
    if result['action'] != 'checks':
        rows += f"@action\t{result['action']}\n"
    if result.get('alone'):
        rows += f"@alone\t{' '.join(result['alone'])}\n"
    if result.get('whole'):
        rows += f"@whole\t{' '.join(result['whole'])}\n"
    for name, words in zip(('@go', '@go_slow', '@go_skip'), result.get('go', ())):
        rows += f"{name}\t{' '.join(words)}\n"
    Path(args.out).write_text(rows)
    print(f'SELECTION {args.mode.upper()}')
    if result['fallback']:
        print('  fallback: '+result['fallback'])
    if result['action'] == 'links':
        print('  Markdown only: check-links, no smoke shards')
    elif result['action'] == 'empty':
        print('  nothing changed: no checks')
    if result['agents_only']:
        print('  agent pack only: checks that own no changed path are skipped')
    for letter,level in result['modes'].items():
        print(f"  {letter}: {level if args.mode != 'fast' or letter in result['reasons'] else 'not selected'} — {result['reasons'].get(letter,'unchanged')}")
    for name, level in result['checks'].items():
        if level != 'skip': print(f'  check {name}: {level}')
    if result.get('whole'):
        print('  whole suites, one after another: ' + ' '.join(result['whole']))
    for name in result.get('release_only', ()):
        print(f'  release-only: {name}')
