"""Every agent has a check of its own, and that check's row in smoke-map.json names every file the agent loads.

A landing runs the whole suite of each check that owns a changed path. A file missing from a row would leave an
agent's tests out in silence. What an agent loads is read from its imports, its tests' included.
"""
import ast
import json
from pathlib import Path
import re
import unittest

SRC = Path(__file__).resolve().parent.parent
AGENTS = SRC/'agents'
SHARED = AGENTS/'shared'


def python_imports(file):
    names = set()
    for node in ast.walk(ast.parse(file.read_bytes())):
        if isinstance(node, ast.Import):
            names |= {alias.name for alias in node.names}
        elif isinstance(node, ast.ImportFrom) and node.module:
            names |= {node.module} | {f'{node.module}.{alias.name}' for alias in node.names}
    # A shared file is imported by its bare name, another agent's by its path from src/.
    files = {SHARED/f'{part}.py' for name in names for part in name.split('.')}
    files |= {SRC/(name.replace('.', '/')+'.py') for name in names if name.startswith('agents.')}
    return {found for found in files if found.is_file()}


def typescript_imports(file):
    found = set()
    for name in re.findall(r'''(?:\bfrom|\bimport|\brequire)\s*\(?\s*['"](\.{1,2}/[^'"]+)['"]''', file.read_text()):
        path = (file.parent/name).resolve()
        found |= {path} if path.is_file() else {path.with_name(path.name+'.ts')}
    return {path for path in found if path.is_file()}


def loads(files):
    """These files and everything they import from the repository, also through one another."""
    seen, todo = set(), list(files)
    while todo:
        file = todo.pop()
        if file not in seen:
            seen.add(file)
            todo += python_imports(file) if file.suffix == '.py' else typescript_imports(file) if file.suffix == '.ts' else ()
    return seen


def code(folder):
    return [file for file in folder.rglob('*') if file.suffix in ('.py', '.ts')
            and not {'node_modules', '__pycache__'} & set(file.parts)]


def is_test(file):
    return re.search(r'^test_|_test\.py$|\.test\.ts$|fixture|_fake', file.name) is not None


def agents(root=AGENTS):
    return sorted(file.parent for pattern in ('*/agent.json', 'standalone/*/agent.json') for file in root.glob(pattern))


def stale(checks, folders):
    """What the map lacks, one line each."""
    lacks = []
    for folder in folders:
        name = folder.relative_to(SRC.parent).as_posix()+'/'
        owners = {check: tuple(row['paths']) for check, row in checks.items()
                  if check.startswith('agent_') and name in row.get('paths', ())}
        if not owners:
            lacks.append(f'{name} has no check: add its suite to src/agents/smoke.sh, its name to SHARDS in src/smoke.sh and its row here')
        for file in sorted(loads(code(folder))):
            path = file.relative_to(SRC.parent).as_posix()
            if path.startswith('src/agents/'):
                lacks += [f'{check} does not name {path}, which {name} loads'
                          for check, paths in owners.items() if not path.startswith(paths)]
    return lacks


class AgentMap(unittest.TestCase):
    checks = json.loads((SRC/'smoke-map.json').read_text())['checks']

    def test_every_check_names_what_its_agents_load(self):
        self.assertGreater(len(agents()), 20)
        self.assertEqual(stale(self.checks, agents()), [], 'src/smoke-map.json')

    def test_a_row_without_a_loaded_file_is_named(self):
        # One of each kind: a direct import, one through another shared file, and another agent's file.
        for check, path, agent in (('agent_discord', 'src/agents/shared/router.ts', 'discord'),
                                   ('agent_discord', 'src/agents/slack/daemon.ts', 'discord'),
                                   ('agent_filescan', 'src/agents/shared/subscription_filters.py', 'filescan')):
            with self.subTest(check=check, path=path):
                row = self.checks[check]
                checks = {**self.checks, check: {**row, 'paths': [kept for kept in row['paths'] if kept != path]}}
                self.assertEqual(stale(checks, agents()), [f'{check} does not name {path}, which src/agents/{agent}/ loads'])

    def test_the_imports_agree_with_what_each_package_ships(self):
        # The other record of the same fact. A form of import this file cannot read shows here.
        compared = 0
        for folder in agents():
            if not (folder/'package.sh').is_file():
                continue
            script = (folder/'package.sh').read_text()
            names = re.findall(r'shared/([\w.-]+\.(?:py|ts))', script)
            for listed in re.findall(r'for file in ([^;]+);', script):
                names += listed.split()
            shipped = {name for name in names if (SHARED/name).is_file()}
            if shipped:
                compared += 1
                loaded = {file.name for file in loads(file for file in code(folder) if not is_test(file)) if file.parent == SHARED}
                self.assertEqual(loaded, shipped, folder.name)
        self.assertGreater(compared, 15)

    def test_every_fast_command_is_part_of_the_whole_suite(self):
        # The whole suite replaces the fast list, so a test only the list names would no longer run.
        fast = json.loads((SRC/'smoke-map.json').read_text())['fast']
        script = (AGENTS/'smoke.sh').read_text()
        folders = {folder.relative_to(SRC.parent).as_posix()+'/' for folder in agents()}
        seen = 0
        for check, row in self.checks.items():
            if not check.startswith('agent_') or not folders & set(row.get('paths', ())):
                continue
            body = re.search(rf'^{check}\(\) \{{\n(.*?)^\}}', script, re.M | re.S)[1]
            for loop in re.findall(r'for a in ([^;]+);', body):
                body += ''.join(body.replace('$a', name) for name in loop.split())
            for command in fast[check]:
                argv = command['argv']
                if 'discover' in argv:
                    wanted = {(argv[argv.index('-s')+1], argv[argv.index('-p')+1])}
                else:
                    files = [arg for arg in argv if arg.endswith('.ts')] or [
                        '/'.join(filter(None, (command.get('cwd'), *arg.split('.')))) for arg in argv if '.test_' in f'.{arg}']
                    wanted = {(str(Path(name).parent if name.endswith('.ts') else re.sub(r'/test_.*', '', name)), None) for name in files}
                self.assertTrue(wanted, command)
                for folder, pattern in wanted:
                    seen += 1
                    with self.subTest(check=check, folder=folder, pattern=pattern):
                        if folder == 'agents/shared':
                            self.assertRegex(body, re.escape(pattern) if pattern else r'\./agents/shared/')
                        else:
                            whole = (f"-s {folder} -p 'test_*.py'", f'./{folder} ', folder.replace('/', '.')+'.test_')
                            self.assertTrue(any(form in body for form in whole), body)
        self.assertGreater(seen, 40)


if __name__ == '__main__': unittest.main()
