"""The selection contract, without building or running any runtime fixture."""
import functools
import importlib.util
import json
import os
from pathlib import Path
import re
import shutil
import subprocess
import tempfile
import unittest
from unittest.mock import patch

spec = importlib.util.spec_from_file_location('select_checks', Path(__file__).with_name('smoke-select.py'))
selector = importlib.util.module_from_spec(spec)
spec.loader.exec_module(selector)
ROOT = Path(__file__).resolve().parent.parent
spec = importlib.util.spec_from_file_location('check_test_lists', ROOT/'src/check-test-lists.py')
lists = importlib.util.module_from_spec(spec)
spec.loader.exec_module(lists)

# Where a command starts in smoke.sh, past the variables set for it; a name anywhere else is only a word.
COMMAND = (r'(?=(?:^|\$\(|[;|&({!]|\b(?:then|do|else|if|while|until|env)\b)\s*'
           r'(?:[A-Za-z_]\w*=(?:"[^"]*"|\$\([^()]*\)|[^\s"]*)\s+)*([A-Za-z_]\w*)(?![\w=.-]))')
# A port, or what smoke.sh sets up with the common daemon.
DAEMON = re.compile(r'\$\{?(?:PORT|TOKEN|OWNER|ACCOUNT)\b|\$\(\(\s*PORT\b|\$\{?D\}?/(?:bus\.(?:sock|db)|daemon\.log)')


@functools.lru_cache(maxsize=None)
def commands(body):
    # mcp_face is handed the function to run after its title, and that one's words after it.
    return set(re.findall(COMMAND, body, re.M)) | set(re.findall(r'\bmcp_face "[^"]*" (\w+)', body))


def wrong_daemon_shards(text):
    """(shards on DAEMON_SHARDS that use neither its ports nor the common daemon, shards off it that use one),
    followed through every function a shard calls. A program that finds the daemon by itself is not seen."""
    _, functions = lists.functions_of([lists.strip_shell_comment(line) for line in text.split('\n')])
    shards, listed = (re.search(name + r'=\((.*?)\)', text, re.S)[1].split() for name in ('\nSHARDS', '\nDAEMON_SHARDS'))

    def uses(name, seen):
        if name in seen or name not in functions:
            return False
        seen.add(name)
        body = functions[name]
        return bool(DAEMON.search(body)) or any(uses(other, seen) for other in commands(body) - {'cleanup'})

    using = {name for name in shards
             if any(uses(part, set()) for part in ([f'core_{n}' for n in range(1, 11)] if name == 'core' else [name]))}
    return sorted(set(listed) - using), sorted(using - set(listed))

class Selection(unittest.TestCase):
    def plan(self, paths, mode='normal', targets=''):
        return selector.plan(ROOT, mode, targets, paths)

    def test_one_agent_runs_only_its_own_checks_and_the_pack_contract(self):
        for mode in ('normal', 'fast'):
            p = self.plan(['src/agents/telegram/receive.ts'], mode)
            self.assertTrue(p['agents_only'])
            self.assertEqual(p['checks']['agent_telegram'], 'normal')
            self.assertEqual(p['whole'], ['agent_telegram'] if mode == 'fast' else [])
            self.assertEqual(p['checks']['agent_pack'], mode)
            running = {name for name, level in p['checks'].items() if level != 'skip'}
            self.assertEqual(running, {'agent_telegram', 'agent_pack'}, mode)

    def whole(self, *paths):
        p = self.plan(list(paths), 'fast')
        self.assertEqual({p['checks'][name] for name in p['whole']} - {'normal'}, set())
        return set(p['whole']), {name for name, level in p['checks'].items() if name.startswith('agent_') and level == 'fast'}

    def test_a_landing_runs_the_whole_suite_of_every_agent_that_loads_a_changed_file(self):
        self.assertEqual(self.whole('src/agents/shared/mail.py'), ({'agent_smtp', 'agent_imap'}, {'agent_pack'}))
        self.assertEqual(self.whole('src/agents/debug/debug.py'), ({'agent_debug'}, {'agent_pack'}))
        # Slack's fake daemon also serves the tests of the other chat agents.
        chat = {'agent_slack', 'agent_discord', 'agent_telegram', 'agent_nc_talk'}
        self.assertEqual(self.whole('src/agents/slack/daemon.ts'), (chat, {'agent_pack'}))
        # The shared file's own tests stay a fast check beside the agents'.
        self.assertEqual(self.whole('src/agents/shared/change_sync.py'), ({'agent_filescan', 'agent_dbsync'}, {'agent_pack', 'agent_subscriptions'}))
        python, _ = self.whole('src/agents/shared/metadata.py')
        self.assertEqual((len(python), python & {'agent_telegram', 'agent_slack', 'agent_discord'}), (22, set()))

    def test_a_landing_keeps_the_fast_lists_when_no_agents_own_code_changed(self):
        agents = {name for name in json.loads((ROOT/'src/smoke-map.json').read_text())['fast'] if name.startswith('agent_')}
        for path, fast in (('src/internal/core/core.go', agents), ('src/agents/protocol.json', agents - {'agent_guide'}),
                           ('src/clients/python/agent_bus.py', None), ('src/testdata/subscriptions.json', None), ('src/smoke.sh', agents)):
            with self.subTest(path=path):
                whole, running = self.whole(path)
                self.assertEqual(whole, set())
                self.assertTrue(running)
                self.assertEqual(running, fast or running)
        # Another layer's change beside an agent's makes no other agent's suite whole.
        whole, running = self.whole('src/internal/core/core.go', 'src/agents/ai/ai.py')
        self.assertEqual(whole, {'agent_ai'})
        self.assertIn('agent_git', running)

    def test_an_agent_change_beside_another_layers_keeps_every_check_that_layer_selects(self):
        for path in ('src/internal/core/core.go', 'src/clients/python/agent_bus.py'):
            for mode in ('fast', 'normal'):
                with self.subTest(path=path, mode=mode):
                    alone, both = (self.plan(paths, mode)['checks'] for paths in ([path], [path, 'src/agents/ai/ai.py']))
                    order = ('skip', 'fast', 'normal').index
                    self.assertEqual([name for name in alone if order(both[name]) < order(alone[name])], [])

    def test_a_landing_that_changes_the_mcp_code_runs_the_faces_own_tests_whole(self):
        for path, whole in (('src/mcp/server.ts', ['face_tests']), ('src/mcp/face.test.ts', ['face_tests']), ('src/launchers/native-config.ts', []),
                            ('src/internal/core/core.go', [])):
            with self.subTest(path=path):
                p = self.plan([path], 'fast')
                self.assertEqual((p['whole'], p['checks']['face_tests'], p['checks']['mcp_rpc']), (whole, 'normal' if whole else 'skip', 'fast'))
        self.assertEqual(self.plan(['src/launchers/native-config.ts'])['checks']['face_tests'], 'normal')

    def test_an_agent_change_runs_setups_bundle_contract(self):
        # An agent file setup's bundle contract does not list makes setup refuse the release archive,
        # and an agent-only change selects no Go check: the pack contract runs the two setup tests that see it.
        for path in ('src/agents/ai/batch.py', 'src/agents/shared/batch_job.py', 'src/agents/package.sh'):
            with self.subTest(path=path):
                self.assertEqual(self.plan([path], 'fast')['checks']['agent_pack'], 'fast')
        config = json.loads((ROOT/'src/smoke-map.json').read_text())
        self.assertIn({'argv': ['go', 'test', '-count=1', './cmd/agent-bus-setup', '-run',
                                '^(TestEveryFileTheAgentPackagerWritesIsInTheBundleContract|TestPackagerOutputIsAcceptedBySetup)$']},
                      config['fast']['agent_pack'])

    def test_a_packager_or_the_bump_script_changing_runs_the_test_of_what_the_bump_counts(self):
        for path in ('src/agents/nc-talk/package.sh', 'src/agents/standalone/tmux-sessions/package.sh', 'src/agents/package-tree.sh',
                     'src/agents/package.sh', '.ai-team/deploy-bump.sh', '.ai-team/tests/deploy-bump-ship-test.py'):
            with self.subTest(path=path):
                self.assertEqual(self.plan([path], 'fast')['checks']['agent_pack'], 'fast')
        config = json.loads((ROOT/'src/smoke-map.json').read_text())
        self.assertIn({'argv': ['python3', '-B', '../.ai-team/tests/deploy-bump-ship-test.py'], 'beside': True}, config['fast']['agent_pack'])

    def test_a_shared_agent_helper_runs_the_agents_that_use_it_and_no_other(self):
        p = self.plan(['src/agents/shared/mail.py'])
        running = {name for name, level in p['checks'].items() if level != 'skip'}
        self.assertEqual(running, {'agent_smtp', 'agent_imap', 'agent_pack'})

    def test_a_daemon_or_runner_change_still_runs_the_agents_at_normal(self):
        # The pack narrows only an agent-only change; another layer's change
        # keeps its reverse dependency on the agents, as before the pack.
        for path in ('src/internal/core/core.go', 'src/internal/protocol/envelope.go',
                     'src/cmd/agent-bus-runner/serve.go', 'src/package.sh'):
            with self.subTest(path=path):
                p = self.plan([path])
                self.assertFalse(p['agents_only'])
                self.assertEqual(p['modes']['L'], 'normal')
                for name in ('agent_pack', 'agent_slack', 'agent_systemd', 'agent_git'):
                    self.assertEqual(p['checks'][name], 'normal', (path, name))

    def test_shards_that_install_or_sandbox_agents_keep_their_layer_tags(self):
        # Standalone installs through setup (G); SSH identity (B), journals (C),
        # privilege loss under the process boundary (F).
        config = json.loads((ROOT/'src/smoke-map.json').read_text())
        self.assertEqual({n: config['checks'][n]['tags'] for n in ('agent_git', 'agent_logwatch', 'agent_server_info', 'agent_systemd')},
                         {'agent_git': 'BGL', 'agent_logwatch': 'CGL', 'agent_server_info': 'GL', 'agent_systemd': 'FGL'})

    def test_imap_changes_include_bundle_and_runtime_contract_checks(self):
        for path in ('imap.py', 'agent.json', 'folders.py', 'package.sh'):
            with self.subTest(path=path):
                plan = self.plan(['src/agents/imap/' + path])
                self.assertEqual(plan['checks']['agent_imap'], 'normal')
                self.assertEqual(plan['checks']['agent_pack'], 'normal')
                for shard in ('go_checks', 'go_unit', 'go_release', 'agent_slack'):
                    self.assertEqual(plan['checks'][shard], 'skip', shard)

    def test_every_bundled_manifest_selects_the_runner_reload_gate(self):
        import json
        manifests = list((ROOT / 'src/agents').rglob('agent.json'))
        manifests = [path for path in manifests if 'node_modules' not in path.parts]
        self.assertTrue(manifests, 'no bundled manifest was checked')
        for path in manifests:
            rel = path.relative_to(ROOT).as_posix()
            with self.subTest(path=rel):
                self.assertEqual(self.plan([rel], 'fast')['checks']['agent_pack'], 'fast')
                self.assertEqual(self.plan([rel], 'normal')['checks']['agent_pack'], 'normal')
        shard = (ROOT / 'src/agents/smoke.sh').read_text()
        self.assertIn("./cmd/agent-bus-runner -run '^TestEveryBundledManifestPassesRunnerReload$'", shard)

    def test_every_agent_manifest_selects_setup_runtime_checks_with_its_reason(self):
        manifests = sorted((ROOT / 'src/agents').rglob('agent.json'))
        manifests = [p.relative_to(ROOT).as_posix() for p in manifests if 'node_modules' not in p.parts]
        self.assertIn('src/agents/rag/agent.json', manifests)
        for path in manifests:
            with self.subTest(path=path):
                plan = self.plan([path], 'normal')
                self.assertEqual(plan['checks']['agent_pack'], 'normal', path + ': setup runtime tests omitted')
                self.assertEqual(plan['reasons']['L'], 'changed: ' + path)

    def test_rag_manifest_selection_output_names_the_reason(self):
        import shutil, subprocess, tempfile
        (ROOT/'tmp').mkdir(exist_ok=True)
        with tempfile.TemporaryDirectory(dir=ROOT/'tmp') as directory:
            repo = Path(directory)
            for relative in ('src/smoke-select.py','src/smoke-map.json','Plans/subsystems.md'):
                target = repo/relative
                target.parent.mkdir(parents=True,exist_ok=True)
                shutil.copy(ROOT/relative,target)
            manifest = repo/'src/agents/rag/agent.json'
            manifest.parent.mkdir(parents=True)
            manifest.write_text('{}\n')
            def git(*args):
                subprocess.run(['git','-C',str(repo),'-c','core.hooksPath=/dev/null','-c','commit.gpgSign=false',*args],check=True,capture_output=True,timeout=10)
            git('init','-q','-b','main')
            git('add','src/smoke-select.py','src/smoke-map.json','Plans/subsystems.md','src/agents/rag/agent.json')
            git('-c','user.name=Fixture','-c','user.email=fixture@example.test','commit','-qm','base')
            manifest.write_text('{}\n\n')
            run = subprocess.run(['python3',str(repo/'src/smoke-select.py'),'--mode','normal','--out',str(repo/'plan')],capture_output=True,text=True,timeout=10)
            self.assertEqual(run.returncode,0,run.stdout+run.stderr)
            self.assertIn('L: normal — changed: src/agents/rag/agent.json',run.stdout)
            self.assertIn('check agent_pack: normal',run.stdout)
            self.assertIn('agent pack only',run.stdout)
            self.assertNotIn('check go_unit',run.stdout)
            self.assertNotIn('@whole',(repo/'plan').read_text())
            run = subprocess.run(['python3',str(repo/'src/smoke-select.py'),'--mode','fast','--out',str(repo/'plan')],capture_output=True,text=True,timeout=10)
            self.assertEqual(run.returncode,0,run.stdout+run.stderr)
            self.assertIn('  whole suites, one after another: agent_rag',run.stdout.splitlines())
            self.assertIn('@whole\tagent_rag',(repo/'plan').read_text().splitlines())

    def test_shared_router_selects_both_platforms(self):
        p = self.plan(['src/agents/shared/router.ts'])
        self.assertEqual(p['checks']['agent_telegram'], 'normal')
        self.assertEqual(p['checks']['agent_slack'], 'normal')

    def test_helper_outside_leaf_prefixes_broadens_the_subsystem(self):
        p = self.plan(['src/agents/standalone/metadata.py'])
        self.assertEqual(p['checks']['agent_telegram'], 'normal')
        self.assertEqual(p['checks']['agent_systemd'], 'normal')

    def test_lower_layer_includes_reverse_dependencies(self):
        p = self.plan(['src/internal/protocol/envelope.go'])
        for letter in 'ABCEFGHIJKL': self.assertEqual(p['modes'][letter], 'normal', letter)
        p = self.plan(['src/internal/core/core.go'])
        self.assertEqual(p['modes']['I'], 'normal')
        self.assertEqual(p['checks']['agent_telegram'], 'normal')

    def test_the_light_client_runs_its_own_checks_and_the_faces(self):
        for path in ('src/internal/lightclient/backend/session.go', 'src/internal/busclient/client.go'):
            p = self.plan([path])
            self.assertLessEqual({'H', 'J', 'R'}, {c for c, m in p['modes'].items() if m == 'normal'}, path) # agent-bus itself is H
            for check in ('light_client', 'go_unit', 'mcp_rpc', 'mcp_smoke'):
                self.assertEqual(p['checks'][check], 'normal', (path, check))
            self.assertEqual(self.plan([path], 'fast')['checks']['light_client'], 'fast')
        for path in ('src/internal/protocol/envelope.go', 'src/internal/api/client.go', 'src/cmd/agent-bus/main.go', 'src/mcp/server.ts'):
            self.assertEqual(self.plan([path])['checks']['light_client'], 'normal', path)

    def test_a_go_launcher_runs_the_tests_of_its_packages(self):
        fast = json.loads((ROOT/'src/smoke-map.json').read_text())['fast']['launcher_go']
        tested = {arg.removesuffix('/...') for command in fast for arg in command['argv'] if arg.startswith('./internal/')}
        for package in ('launcher', 'launcher/abclaude', 'launcher/abagy', 'launcher/abcodex', 'launcher/abopencode', 'agy', 'codex', 'opencode', 'runtimeserver'):
            self.assertIn('./internal/' + package, tested)
            self.assertEqual(self.plan([f'src/internal/{package}/x.go'], 'fast')['checks']['launcher_go'], 'fast', package)

    def test_a_landing_runs_every_test_of_the_go_packages_it_changes(self):
        config = json.loads((ROOT/'src/smoke-map.json').read_text())
        left_out = sorted(config['slow_go']['./cmd/agent-bus'])
        core, runner, cli, api = 'src/internal/core/', 'src/cmd/agent-bus-runner/', 'src/cmd/agent-bus/', 'src/internal/api/'
        for paths, want in (([core+'core.go'], (['./internal/core'], [], [])),
                            ([core+'core_test.go', api+'testdata/deep/a.json'], (['./internal/api', './internal/core'], [], [])),
                            ([cli+'main.go'], (['./cmd/agent-bus'], [], left_out)),
                            ([runner+'serve.go', core+'core.go'], (['./internal/core'], ['./cmd/agent-bus-runner'], [])),
                            (['src/internal/gone/a.go', 'src/clients/go/bus.go', 'src/smoke.sh'], ([], [], [])),
                            # launcher_go and light_client run these whole in their fast lists.
                            (['src/internal/codex/a.go', 'src/internal/busclient/client.go'], ([], [], []))):
            with self.subTest(paths=paths):
                p = self.plan(paths, 'fast')
                self.assertEqual((p['go'], p['checks']['go_packages']), (want, 'fast' if want[0] or want[1] else 'skip'))
        for mode, targets in (('normal', ''), ('slow', 'all')):  # go_unit runs every package there
            self.assertEqual(self.plan([core+'core.go'], mode, targets)['checks']['go_packages'], 'skip')

    def test_every_subsystem_row_has_a_letter_the_selector_knows(self):
        rows = re.findall(r'^\| ([A-Z]) \|', (ROOT/'Plans/subsystems.md').read_text(), re.M)
        self.assertEqual(sorted(rows), sorted(selector.ALL))

    def test_version_and_every_root_changelog_are_always_ignored(self):
        for paths in (['src/internal/version/VERSION'], ['CHANGELOG.0.9.md'], ['CHANGELOG.manual.md'],
                      ['src/agents/VERSION'], ['src/agents/CHANGELOG.md'],
                      ['src/agents/telegram/CHANGELOG.md'], ['src/agents/standalone/git/CHANGELOG.md']):
            p = self.plan(paths)
            self.assertEqual(p['action'], 'links' if paths[0].endswith('.md') else 'empty')
            self.assertEqual(set(p['checks'].values()), {'skip'})
        p = self.plan(['CHANGELOG.0.9.md', 'src/agents/telegram/config.ts'])
        self.assertEqual(p['checks']['agent_slack'], 'skip')
        self.assertEqual(p['checks']['agent_telegram'], 'normal')
        # An agent's own changelog is ignored only beside its agent.json, and never hides a real change next to it.
        p = self.plan(['src/agents/telegram/CHANGELOG.md', 'src/agents/telegram/config.ts'])
        self.assertEqual((p['checks']['agent_telegram'], p['checks']['agent_slack']), ('normal', 'skip'))
        p = self.plan(['src/agents/telegram/docs/CHANGELOG.md'])
        self.assertEqual(p['action'], 'links')

    def test_container_image_is_its_own_subsystem(self):
        # The image is release packaging; outside the release run a container
        # change runs the image's stubbed tests, its fast allowlist (T-47).
        for mode in ('fast', 'normal'):
            with self.subTest(mode=mode):
                p = self.plan(['src/container/Containerfile'], mode)
                self.assertEqual({c for c, m in p['modes'].items() if m != 'fast'}, set() if mode == 'fast' else {'Q'})
                running = {c for c, l in p['checks'].items() if l != 'skip'}
                self.assertIn('container_image', running)
                self.assertEqual(p['checks']['container_image'], 'fast')
                self.assertEqual({c for c, l in p['checks'].items() if l in ('normal', 'slow')}, set())
        self.assertEqual(self.plan([], 'normal', 'Q')['checks']['container_image'], 'fast')
        self.assertEqual(self.plan([], 'slow', 'all')['checks']['container_image'], 'slow')

    def test_release_packaging_runs_only_in_the_release_run(self):
        # Owner, 2026-11-06: "no release bundles until the release".
        config = json.loads((ROOT/'src/smoke-map.json').read_text())
        self.assertEqual(set(config['release']), {'go_release', 'container_image', 'distro_install', 'install_md', 'npm_container'})
        self.assertEqual(set(config['release']) & set(config['fast']), {'container_image', 'distro_install'})
        paths = ['install.sh', 'src/acceptance/distro/in-container.sh', 'src/cmd/agent-bus-setup/upgrade.go',
                 'src/build.sh', 'src/package.sh', 'src/container/Containerfile', 'src/smoke.sh',
                 'src/INSTALL.md', 'src/acceptance/install_md_test.py', 'src/git-install.sh',
                 'src/npm/container-check.sh', 'src/npm/container_test.py', 'src/acceptance/npm-clean-install.sh']
        plans = [(path, mode, self.plan([path], mode)) for path in paths for mode in ('fast', 'normal', 'slow')]
        plans += [('', mode + ':' + t, self.plan([], mode, t)) for mode in ('fast', 'normal', 'slow') for t in selector.ALL]
        for path, mode, p in plans:
            with self.subTest(path=path, mode=mode):
                self.assertEqual({p['checks'][n] for n in ('go_release', 'install_md', 'npm_container')}, {'skip'})
                self.assertIn(p['checks']['distro_install'], ('skip', 'fast'))
                self.assertIn(p['checks']['container_image'], ('skip', 'fast'))
        self.assertEqual(self.plan(['src/acceptance/distro/run.sh'], 'fast')['checks']['distro_install'], 'fast')
        checks = self.plan([], 'slow', 'all')['checks']
        self.assertEqual({checks[n] for n in config['release']}, {'slow'})
        self.assertEqual(self.plan([], 'slow', 'all')['alone'], ['agent_guide_cpu'])
        self.assertFalse(self.plan([], 'normal', 'all')['alone'])

    def test_the_install_md_release_check_narrows_no_other_check(self):
        # J161: install_md runs only in the release run, so its paths could never select it; they would only narrow
        # its letters' other checks. src/git-install.sh is in no other G check's paths, so G stays broad and the
        # container image's fast allowlist still runs, as before install_md.
        config = json.loads((ROOT/'src/smoke-map.json').read_text())
        self.assertNotIn('paths', config['checks']['install_md'])
        for mode in ('fast', 'normal'):
            with self.subTest(mode=mode):
                p = self.plan(['src/git-install.sh'], mode)
                self.assertEqual(p['checks']['container_image'], 'fast')
                self.assertEqual(p['checks']['install_md'], 'skip')

    def test_agent_guide_shard_is_selected_with_a_named_reason_for_each_of_its_paths(self):
        # One shard runs every guide example (src/acceptance/agent-guide); each owner of what it exercises selects it.
        cases = {
            'H': 'src/cmd/agent-bus/run.go', 'F': 'src/cmd/agent-bus-runner/serve.go',
            'K': 'src/clients/examples/agent-guide/packages/time-simple/time-simple.sh',
            'N': 'docs/user/write-agent-cli.md', 'M': 'src/acceptance/agent-guide/guide.sh',
        }
        for letter, path in cases.items():
            with self.subTest(letter=letter, path=path):
                paths = [path, 'src/web/server.ts'] if path.endswith('.md') else [path]
                p = self.plan(paths)
                self.assertEqual(p['checks']['agent_guide'], 'normal')
                self.assertEqual(p['reasons'][letter], 'changed: ' + path)
                fast = self.plan(paths, 'fast')
                self.assertEqual(fast['checks']['agent_guide'], 'fast')
        # Unrelated code of another face leaves it at fast, and fast is only the bash time service.
        p = self.plan(['src/clients/go/bus.go'])
        self.assertEqual(p['checks']['agent_guide'], 'fast')
        import json
        config = json.loads((ROOT/'src/smoke-map.json').read_text())
        self.assertEqual(config['fast']['agent_guide'], [{'argv': ['bash', 'acceptance/agent-guide/guide.sh', 'fast']}])

    def test_shared_or_unknown_fails_closed(self):
        # The subsystem table is the selector's own input, so a change to it can move any selection.
        for path in ['src/smoke.sh', 'src/go.mod', 'src/web/bun.lock', 'new-unknown-file', 'Plans/subsystems.md']:
            paths = [path, 'src/web/server.ts'] if path.endswith('.md') else [path]
            p = self.plan(paths)
            config = json.loads((ROOT/'src/smoke-map.json').read_text())
            path_only = {name for name, row in config['checks'].items() if row.get('paths_only')}
            self.assertEqual({check for check, level in p['checks'].items() if level != 'normal'}, set(config['release']) | path_only | {'go_packages'}, path)

    def test_a_linked_node_modules_is_not_a_change(self):
        # Every worktree links node_modules from the main checkout. A symlink is a file to git, so
        # ignore patterns written for directories ("node_modules/") let it through as untracked, and
        # a docs-only diff then selected the web, MCP, client and every agent check at normal (J25).
        import shutil, subprocess, tempfile
        (ROOT/'tmp').mkdir(exist_ok=True)
        repo = Path(tempfile.mkdtemp(prefix='select-ignore-', dir=ROOT/'tmp'))
        try:
            def git(*args): subprocess.run(['git', '-C', str(repo), *args], check=True, capture_output=True)
            git('init', '-q', '-b', 'main')
            git('config', 'user.email', 't@t'); git('config', 'user.name', 't')
            shutil.copy(ROOT/'.gitignore', repo/'.gitignore')
            (repo/'README.md').write_text('x\n')
            git('add', '.gitignore', 'README.md'); git('commit', '-q', '-m', 'base')
            target = repo/'elsewhere'
            (target/'node_modules').mkdir(parents=True)
            for where in ('src/web', 'src/mcp', 'src/clients/typescript'):
                (repo/where).mkdir(parents=True)
                (repo/where/'node_modules').symlink_to(target/'node_modules')
            (repo/'Plans/R1.0-Release').mkdir(parents=True)
            (repo/'Plans/R1.0-Release/TODO.md').write_text('docs only\n')
            self.assertEqual(selector.changed(repo), ['Plans/R1.0-Release/TODO.md'])
            p = selector.plan(ROOT, 'normal', paths=selector.changed(repo))
            self.assertEqual(p['action'], 'links')
            self.assertEqual(set(p['checks'].values()), {'skip'})
        finally:
            shutil.rmtree(repo, ignore_errors=True)

    def test_override_and_release(self):
        p = self.plan([], 'slow', 'L')
        self.assertEqual(p['checks']['agent_slack'], 'slow')
        self.assertEqual(p['checks']['web_ts'], 'fast')
        self.assertEqual({level for name, level in self.plan([], 'slow', 'all')['checks'].items() if name != 'go_packages'}, {'fast', 'slow'})
        self.assertEqual(self.plan([], 'normal', 'A,F')['modes']['F'], 'normal')
        for target in ['Z', 'L,I,', '--normal', 'L L']:
            with self.assertRaises(ValueError): self.plan([], targets=target)

    def test_docs_and_empty_diffs_select_no_shards(self):
        for paths, action in [([], 'empty'), (['docs/00-overview.md'], 'links'),
                              (['Plans/R1.0-Release/TODO.md', 'src/INSTALL.md'], 'links')]:
            with self.subTest(paths=paths):
                plan = self.plan(paths, 'fast')
                self.assertEqual(set(plan['checks'].values()), {'skip'})
                self.assertEqual(plan['action'], action)

    def test_mixed_changes_keep_the_code_shards(self):
        plan = self.plan(['Plans/R1.1/TODO.md', 'src/web/server.ts'], 'fast')
        self.assertEqual(plan['action'], 'checks')
        self.assertEqual(plan['checks']['web_ts'], 'fast')
        self.assertEqual(plan['checks']['agent_telegram'], 'skip')

    def test_rust_changes_run_only_the_single_rust_check(self):
        for mode in ('fast', 'normal', 'slow'):
            for file in ('tests/client.rs', 'Cargo.lock'):
                with self.subTest(mode=mode, file=file):
                    plan = self.plan(['src/clients/rust/' + file], mode)
                    checks = {name: level for name, level in plan['checks'].items() if level != 'skip'}
                    self.assertEqual(checks, {'client_rust': 'fast'})
        config = json.loads((ROOT/'src/smoke-map.json').read_text())
        [command] = config['fast']['client_rust']
        self.assertEqual(command['argv'][:2], ['cargo', 'test'])
        self.assertEqual(command['argv'][-3:], [
            '--', 'on_reply_gets_an_unclaimed_answer_exactly_once_and_answers_nothing', '--exact',
        ])

    def test_unrelated_changes_never_select_rust(self):
        for mode in ('fast', 'normal', 'slow'):
            for path in ('src/smoke-fast.py', 'src/smoke-map.json', 'src/internal/core/core.go',
                         'src/clients/php/tests/replaced_reader.php', 'src/testdata/client-conformance/corpus.json'):
                with self.subTest(mode=mode, path=path):
                    self.assertEqual(self.plan([path], mode)['checks']['client_rust'], 'skip')

    def test_rust_is_absent_without_paths_except_in_the_release(self):
        for mode in ('fast', 'normal', 'slow'):
            for targets in ('', 'K'):
                with self.subTest(mode=mode, targets=targets):
                    self.assertEqual(self.plan([], mode, targets)['checks']['client_rust'], 'skip')
        for paths in ([], ['src/clients/rust/tests/client.rs']):
            release = self.plan(paths, 'slow', 'all')['checks']
            self.assertEqual(release['client_rust'], 'slow')
            self.assertEqual(release['npm_pack'], 'fast')  # the complete test_pack.py
            for name, level in self.plan(paths, 'normal', 'all')['checks'].items():
                if level == 'normal':
                    self.assertEqual(release[name], 'slow', name)

    def test_npm_archive_checks_are_fast_and_only_selected_for_npm_changes(self):
        for mode in ('fast', 'normal', 'slow'):
            with self.subTest(mode=mode):
                checks = self.plan(['src/npm/pack.py'], mode)['checks']
                self.assertEqual({name: level for name, level in checks.items() if level != 'skip'},
                                 {'npm_pack': 'fast'})
                for path in ('.github/workflows/release.yml', 'src/smoke-map.json', 'src/web/server.ts'):
                    self.assertEqual(self.plan([path], mode)['checks']['npm_pack'], 'skip', path)
        config = json.loads((ROOT/'src/smoke-map.json').read_text())
        self.assertEqual(config['fast']['npm_pack'], [{'cwd': 'npm', 'argv': ['python3', '-B', 'test_pack.py']}])
        self.assertEqual(self.plan([], 'slow', 'all')['checks']['go_release'], 'slow')

    def test_a_rust_version_only_diff_runs_nothing(self):
        (ROOT/'tmp').mkdir(exist_ok=True)
        with tempfile.TemporaryDirectory(dir=ROOT/'tmp') as scratch:
            repo = Path(scratch)
            for relative in ('src/smoke-map.json', 'Plans/subsystems.md'):
                file = repo/relative
                file.parent.mkdir(parents=True, exist_ok=True)
                shutil.copyfile(ROOT/relative, file)
            client = repo/'src/clients/rust'
            source = client/'src/lib.rs'
            source.parent.mkdir(parents=True)
            source.write_text('// fixture\n')
            (client/'Cargo.toml').write_text(
                '[package]\nname = "agent-bus"\nversion = "0.0.0"\n\n[dependencies]\nreqwest = "0.12"\n')
            (client/'Cargo.lock').write_text(
                'version = 4\n\n[[package]]\nname = "agent-bus"\nversion = "0.0.0"\n'
                'dependencies = ["asn1-rs"]\n\n[[package]]\nname = "asn1-rs"\nversion = "0.7.2"\n'
                'source = "registry+https://github.com/rust-lang/crates.io-index"\n')

            def git(*args):
                subprocess.run(['git', '-C', str(repo), '-c', 'core.hooksPath=/dev/null',
                                '-c', 'user.name=Fixture', '-c', 'user.email=fixture@example.test',
                                '-c', 'commit.gpgsign=false', *args], check=True, capture_output=True, timeout=10)

            git('init', '-qb', 'main')
            git('add', 'src', 'Plans')
            git('commit', '-qm', 'base')
            git('switch', '-qc', 'version')
            for name in ('Cargo.toml', 'Cargo.lock'):
                file = client/name
                old = file.read_text()
                new = old.replace('name = "agent-bus"\nversion = "0.0.0"',
                                  'name = "agent-bus"\nversion = "1.2.3"', 1)
                self.assertNotEqual(new, old)
                file.write_text(new)
            (client/'CHANGELOG.md').write_text('Version 1.2.3\n')
            git('add', 'src')
            git('commit', '-qm', 'version only')
            plan = selector.plan(repo, 'fast')
            self.assertEqual(plan['action'], 'empty')
            self.assertEqual(set(plan['checks'].values()), {'skip'})

            source.write_text('// source change\n')
            plan = selector.plan(repo, 'fast')
            self.assertEqual({n for n, level in plan['checks'].items() if level != 'skip'}, {'client_rust'})

            source.write_text('// fixture\n')
            lock = client/'Cargo.lock'
            lock.write_text(lock.read_text().replace('name = "asn1-rs"\nversion = "0.7.2"',
                                                    'name = "asn1-rs"\nversion = "0.7.3"', 1))
            plan = selector.plan(repo, 'fast')
            self.assertEqual({n for n, level in plan['checks'].items() if level != 'skip'}, {'client_rust'})

    def test_php_client_only_diff_selects_the_php_fast_check(self):
        path = 'src/clients/php/tests/replaced_reader.php'
        self.assertEqual(self.plan([path], 'fast')['checks']['client_php'], 'fast')
        paths = [path, 'src/clients/rust/tests/client.rs', 'Plans/issues/2026-12/2026-12-04.md']
        checks = self.plan(paths, 'fast')['checks']
        self.assertEqual([checks[name] for name in ('client_rust', 'client_php')], ['fast', 'fast'])

    def test_each_path_scoped_check_selects_work_for_an_owned_path(self):
        config = json.loads((ROOT/'src/smoke-map.json').read_text())
        for name, row in config['checks'].items():
            if not row.get('paths'):
                continue
            path = row['paths'][0]
            if path.endswith('/'):
                path += 'changed-file'
            with self.subTest(check=name, path=path):
                self.assertNotEqual(self.plan([path], 'fast')['checks'][name], 'skip')

    def test_a_python_client_change_promotes_only_its_own_check(self):
        checks = self.plan(['src/clients/python/tests/test_transport.py'], 'fast')['checks']
        self.assertEqual({name for name, level in checks.items() if level == 'normal'}, {'client_python'})
        self.assertEqual(checks['client_php'], 'skip')
        self.assertEqual(checks['mcp_rpc'], 'fast')

    def test_a_mapped_check_without_any_executable_set_is_named(self):
        with patch.object(selector, 'smoke_functions', return_value=set()):
            with self.assertRaisesRegex(ValueError, 'client_python: mapped check has no fast or normal set'):
                self.plan(['src/clients/python/tests/test_transport.py'], 'fast')

    def test_docs_and_empty_driver_do_no_shard_work(self):
        (ROOT/'tmp').mkdir(exist_ok=True)
        with tempfile.TemporaryDirectory(dir=ROOT/'tmp') as scratch:
            repo = Path(scratch)/'repo'
            for name in ('src/smoke.sh', 'src/smoke-options.sh', 'src/smoke-select.py',
                         'src/smoke-map.json', 'src/check-links.py', 'Plans/subsystems.md'):
                dest = repo/name
                dest.parent.mkdir(parents=True, exist_ok=True)
                shutil.copyfile(ROOT/name, dest)
            cargo = repo/'src/clients/cargo-target.sh'
            cargo.parent.mkdir()
            cargo.write_text('echo "unexpected smoke setup"; exit 76\n')
            page = repo/'Plans/page with spaces.md'
            page.write_text('# Page\n')
            def git(*args):
                subprocess.run(['git', '-c', 'core.hooksPath=/dev/null', '-c', 'commit.gpgSign=false', *args],
                               cwd=repo, check=True, capture_output=True, timeout=5)
            git('init', '-q', '-b', 'main')
            git('add', '.')
            git('-c', 'user.name=Fixture', '-c', 'user.email=fixture@example.test', 'commit', '-qm', 'base')
            def run():
                return subprocess.run(['bash', 'src/smoke.sh', '--fast'], cwd=repo,
                                      env=dict(os.environ, TMPDIR=scratch), capture_output=True, text=True, timeout=5)
            result = run()
            self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
            self.assertIn('  nothing changed: no checks', result.stdout.splitlines())
            page.write_text('[missing](missing.md)\n')
            result = run()
            self.assertEqual(result.returncode, 1, result.stdout + result.stderr)
            self.assertIn('  fallback: no executable checks for changed paths: all fast', result.stdout.splitlines())
            self.assertIn('Plans/page with spaces.md:1: missing.md -> no such file', result.stdout)
            git('mv', 'src/clients/cargo-target.sh', 'Plans/old-script.md')
            self.assertIn('src/clients/cargo-target.sh', selector.changed(repo))
            self.assertEqual(selector.plan(repo, 'fast')['action'], 'checks')

    def test_fast_uses_only_explicit_allowlists_and_normal_keeps_regressions(self):
        import json
        config = json.loads((ROOT/'src/smoke-map.json').read_text())
        path_only = {name for name, row in config['checks'].items() if row.get('paths_only')}
        p = self.plan(['src/smoke.sh'], 'fast')
        self.assertEqual({check for check,level in p['checks'].items() if level != 'skip'}, set(config['fast']) - path_only)
        p = self.plan(['src/smoke.sh'])
        self.assertEqual({check for check,level in p['checks'].items() if level != 'normal'}, set(config['release']) | path_only | {'go_packages'})

    def test_a_change_to_the_smoke_driver_runs_the_tests_that_copy_it(self):
        import json
        fast = json.loads((ROOT/'src/smoke-map.json').read_text())['fast']
        for path in ('src/smoke.sh', 'src/smoke-options.sh', 'src/smoke-port.sh', 'src/cmd/agent-bus/smoke_driver_test.go'):
            with self.subTest(path=path):
                checks = self.plan([path], 'fast')['checks']
                run = [' '.join(entry['argv']) for name, level in checks.items() if level == 'fast' for entry in fast.get(name, ())]
                self.assertIn('bash smoke-options.test.sh', run)
                self.assertIn('go test -count=1 ./cmd/agent-bus -run ^TestSmokeInterrupt', run)

    def test_a_shard_gets_the_common_daemon_and_ports_exactly_when_it_uses_them(self):
        text = lists.smoke_text()
        self.assertEqual(wrong_daemon_shards(text), ([], []))

        def changed(old, new):
            self.assertEqual(text.count(old), 1, old)
            return wrong_daemon_shards(text.replace(old, new))
        self.assertEqual(changed('mcp_rename samples tls_port)\nsmoke', 'mcp_rename samples)\nsmoke'), ([], ['tls_port']))
        self.assertEqual(changed('DAEMON_SHARDS=(core', 'DAEMON_SHARDS=(agent_sms core'), (['agent_sms'], []))
        for line in ('curl "http://127.0.0.1:$((PORT+1))/"', 'ab alice@srv1 status', 'out=$(ab alice@srv1 status)', 'curl --unix-socket "$D/bus.sock" x'):
            with self.subTest(line=line):
                self.assertEqual(changed('agent_sms() {\n', 'agent_sms() {\n  ' + line + '\n'), ([], ['agent_sms']))
        self.assertEqual(changed('mcp_rpc_body() {\n', 'mcp_rpc_body() {\n  mcp_names\n'), ([], ['mcp_rpc']))
        self.assertEqual(changed('agent_sms() {\n', 'agent_sms() {\n  ok_exit "a tok or an ab in a title" 0   # $PORT\n'), ([], []))

    def test_the_launcher_parts_have_every_runtime_once_and_are_chosen_together(self):
        def parts(text):
            called = re.findall(r'^(\w+)\(\) \{ mcp_face "[^"]+" mcp_launcher_body ([\w,]+); \}$', text, re.M)
            return [name for name, _ in called], sorted(r for _, runtimes in called for r in runtimes.split(','))
        known = re.search(r'^const RUNTIMES = (\[.+?\]) as const', (ROOT/'src/launchers/smoke.ts').read_text(), re.M)
        text = lists.smoke_text()
        names, runtimes = parts(text)
        self.assertEqual(runtimes, sorted(json.loads(known[1])))
        body = re.search(r'^mcp_launcher_body\(\) \{.*?^\}', text, re.M | re.S)[0]
        self.assertRegex(body, r'timeout 120 env TEST_RUNTIME_ONLY="\$1" [^|;]*\bbun run launchers/smoke\.ts')  # or each part runs everything
        for old, new in (('mcp_launcher_body opencode;', 'mcp_launcher_body codex;'), ('mcp_launcher_body claude;', 'mcp_launcher_body claude,codex;')):
            self.assertEqual(text.count(old), 1, old)
            self.assertNotEqual(parts(text.replace(old, new))[1], runtimes)
        for mode in ('fast', 'normal', 'slow'):
            for path in ('src/launchers/launcher.ts', 'src/launchers/smoke.ts', 'src/launchers/ab-claude', 'src/mcp/bus.ts', 'src/internal/core/core.go', 'docs/README.md'):
                with self.subTest(mode=mode, path=path):
                    checks = self.plan([path], mode)['checks']
                    levels = {checks.get(name) for name in names}
                    self.assertEqual(len(levels), 1, levels)
                    if mode != 'fast' and path.startswith('src/launchers/'):
                        self.assertEqual(levels, {mode})

    def test_split_go_checks_keep_the_original_selection_for_every_subsystem(self):
        for mode in ('fast', 'normal', 'slow'):
            for target in selector.ALL:
                with self.subTest(mode=mode, target=target):
                    selected = self.plan([], mode, target)['checks']
                    self.assertEqual(selected['go_unit'], selected['go_checks'])
                    self.assertEqual(selected['go_release'], 'skip')
        for paths in (['src/internal/core/core.go'], ['src/smoke.sh']):
            selected = self.plan(paths)['checks']
            self.assertEqual([selected[n] for n in ('go_checks', 'go_unit', 'go_release')], ['normal', 'normal', 'skip'])

    def test_web_changes_select_the_runner_ask_ai_authority_contract(self):
        for path in ('src/web/ask-ai.ts', 'src/web/ui/ask-ai.tsx', 'src/web/server.ts'):
            with self.subTest(path=path):
                plan = self.plan([path])
                self.assertEqual(plan['checks'].get('runner_web'), 'normal')
                self.assertEqual(plan['checks']['web_ts'], 'normal')
                self.assertEqual(plan['checks']['go_unit'], 'fast')
        smoke = (ROOT/'src/smoke.sh').read_text()
        shard = re.search(r'^runner_web\(\) \{\n(.*?)^\}', smoke, re.M | re.S)
        self.assertIsNotNone(shard)
        self.assertIn('./cmd/agent-bus-runner', shard.group(1))
        self.assertIn('TestAskAIWebFaceOnTheRunnerInbox', shard.group(1))

    def test_daemon_api_doc_selects_the_go_route_contract(self):
        # In a mixed diff, the API page still selects the route contract (J111).
        paths = ['docs/09-daemon-api.md', 'src/web/server.ts']
        p = self.plan(paths)
        self.assertEqual(self.plan(paths, 'fast')['fallback'], '')
        self.assertEqual(p['reasons']['E'], 'changed: docs/09-daemon-api.md')
        self.assertEqual(p['checks']['go_unit'], 'normal')

    # In a mixed diff, a page read by code selects its reader's normal subsystem.
    # The docs checks already run through the fast Go allowlist.
    DOCS_CHECK_READERS = {
        'src/check-links.py', 'src/check-markers.py',
        'src/agents/agent_docs_test.py', 'src/agents/docs_order_test.py',
    }
    # (file, path): a literal that names a Markdown file and never reads it; one reason each.
    NAMES_ONLY = {
        ('src/internal/display/urls.go', 'docs/agents/bus.md'): 'the source URL printed in help',
        ('src/cmd/agent-bus-runner/main.go', 'docs/runner/configuration.md'): 'the source URL printed in help',
        ('src/cmd/agent-bus/usage.go', 'docs/user/cli.md'): 'the source URL printed in help',
        ('src/cmd/agent-bus/usage.go', 'docs/user/dedicated-runner.md'): 'the source URL printed in help',
        ('src/cmd/agent-bus/usage_test.go', 'docs/user/cli.md'): 'asserts the help URL text',
        ('src/cmd/agent-bus/run_stdin_test.go', 'docs/user/dedicated-runner.md'): 'asserts the help URL text',
    }

    def markdown_literals(self):
        """(file, path) for each string literal in src/ code naming a tracked Markdown file under docs/, Plans/ or the root."""
        import os, subprocess
        files = subprocess.check_output(['git', '-C', str(ROOT), 'ls-files'], text=True).split()
        tracked = set(files)
        literal = re.compile(r'''["'`]([A-Za-z0-9_./-]*/[A-Za-z0-9_.-]+\.md)["'`]''')
        found = set()
        for name in files:
            # This file's literals are selection inputs and the lists above, not reads.
            if not name.startswith('src/') or '/node_modules/' in name or name == 'src/smoke_select_test.py':
                continue
            if not name.endswith(('.go', '.py', '.ts', '.js', '.sh', '.rs')):
                continue
            for line in (ROOT/name).read_text(errors='replace').splitlines():
                if line.strip().startswith(('#', '//', '*')):
                    continue
                for m in literal.finditer(line):
                    for path in {os.path.normpath(os.path.join(os.path.dirname(name), m[1])), os.path.normpath(m[1].lstrip('/'))}:
                        if path in tracked and (path.startswith(('docs/', 'Plans/')) or '/' not in path):
                            found.add((name, path))
        return found

    def test_every_markdown_read_by_code_runs_its_reader_in_a_mixed_diff(self):
        import json
        found = self.markdown_literals()
        self.assertIn(('src/internal/api/route_contract_test.go', 'docs/09-daemon-api.md'), found)
        fast = json.dumps(json.loads((ROOT/'src/smoke-map.json').read_text())['fast']['go_checks'])
        for reader in self.DOCS_CHECK_READERS:
            self.assertIn(Path(reader).name, fast, reader)
        rows = selector.prefixes(ROOT)
        def runs_reader(name, path):
            letter = next((letter for prefix, letter in rows if name.startswith(prefix)), None)
            modes = self.plan([path, 'src/web/server.ts'])['modes']
            return all(m == 'normal' for m in modes.values()) if letter is None else modes[letter] == 'normal'
        self.assertTrue(runs_reader('src/internal/api/route_contract_test.go', 'docs/09-daemon-api.md'))
        self.assertFalse(runs_reader('src/internal/api/route_contract_test.go', 'docs/glossary.md'))
        unowned = []
        for name, path in sorted(found):
            if name in self.DOCS_CHECK_READERS or (name, path) in self.NAMES_ONLY:
                continue
            if not runs_reader(name, path):
                unowned.append(f'{name} reads {path}')
        self.assertEqual(unowned, [], "map the page to the reader's subsystem, or list a name-only literal with a reason")
        stale = sorted(set(self.NAMES_ONLY) - found)
        self.assertEqual(stale, [], 'NAMES_ONLY entries no longer in src/: remove them')
        self.assertTrue(all(reason.strip() for reason in self.NAMES_ONLY.values()))

    def test_every_go_checks_command_says_whether_a_docs_landing_runs_it(self):
        # The gate runs the commands marked "docs" for a Markdown-only branch. What reads a page is marked.
        import json
        listed = json.loads((ROOT/'src/smoke-map.json').read_text())['fast']['go_checks']
        unsaid = [' '.join(c['argv']) for c in listed if not isinstance(c.get('docs'), bool)]
        self.assertEqual(unsaid, [], 'mark it "docs": true when it reads the pages of this tree, else false')
        marked = {next((word for word in c['argv'] if word.endswith(('.py', '.sh'))), ' '.join(c['argv'])) for c in listed if c['docs']}
        self.assertEqual(marked, {Path(reader).name for reader in self.DOCS_CHECK_READERS} | {
            'smoke_privacy_test.py',     # every tracked file
            'smoke_select_test.py',      # which pages exist, and Plans/subsystems.md
        })

    def test_an_agent_file_no_check_owns_runs_every_agent_check(self):
        # Fail closed: a pack file outside every check's paths is a shared
        # helper, so every agent check runs, and still nothing outside the pack.
        p = self.plan(['src/agents/protocol.json'], 'normal')
        config = json.loads((ROOT/'src/smoke-map.json').read_text())
        agent_checks = {n for n, row in config['checks'].items() if 'L' in row['tags']}
        self.assertGreater(len(agent_checks), 10)
        self.assertEqual({n for n in agent_checks if p['checks'][n] != 'normal'}, set())
        # Beyond them only the core sections an L-tagged core section needs, at fast.
        others = {n: level for n, level in p['checks'].items() if level != 'skip' and n not in agent_checks}
        self.assertEqual({n for n, level in others.items() if not n.startswith('core_') or level != 'fast'}, set())

    def test_every_agent_file_is_owned(self):
        # Every tracked src/agents/ file is owned by a check's paths, by the
        # pack contract (agent_pack reads or runs it), or is prose.
        pack = {'src/agents/' + f for f in (
            'VERSION', 'CHANGELOG.md', 'smoke.sh', 'package.sh', 'agent_docs.py', 'agent_docs_test.py',
            'docs_order_test.py', 'shared/test_help_golden.py', 'shared/metadata_contract.py', 'shared/test_envfile.py',
            'protocol.json', 'protocol_test.py', 'agent_versions_test.py', 'agent_map_test.py',
            'shared/image.ts', 'shared/image.test.ts', 'shared/test_image.py')}
        config = json.loads((ROOT/'src/smoke-map.json').read_text())
        prefixes = [prefix for row in config['checks'].values() for prefix in row.get('paths', [])]
        files = subprocess.check_output(['git', '-C', str(ROOT), 'ls-files', 'src/agents/'], text=True).split()
        self.assertGreater(len(files), 100)
        unowned = [f for f in files if f not in pack and not f.endswith('.md') and not any(f.startswith(p) for p in prefixes)]
        self.assertEqual(unowned, [], 'own each in src/smoke-map.json or the pack list above')
        for f in pack:
            self.assertIn(f, files, 'a pack-owned file that no longer exists')

    def test_map_covers_every_shard_and_core_section(self):
        script = (ROOT/'src/smoke.sh').read_text()
        names = re.search(r'SHARDS=\((.*?)\)', script, re.S)[1].split()
        expected = (set(names)-{'core'}) | {f'core_{n}' for n in range(1,11)}
        actual = set(self.plan([])['checks'])
        self.assertEqual(actual, expected)
        for prefix, letter in selector.prefixes(ROOT):
            self.assertIn(letter, selector.ALL)
        self.assertEqual(self.plan(['src/cmd/agent-bus-runner/serve.go'])['modes']['F'], 'normal')

if __name__ == '__main__': unittest.main()
