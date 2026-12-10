"""Starter policy checks; no host units or bus records are changed."""
import argparse
import contextlib
import io
import json
import importlib.util
import os
from pathlib import Path
import pwd
import subprocess
import sys
import tempfile
import unittest
from unittest.mock import patch

spec = importlib.util.spec_from_file_location('starter', Path(__file__).parents[1] / 'install.py')
starter = importlib.util.module_from_spec(spec)
spec.loader.exec_module(starter)


class CanonicalArguments(unittest.TestCase):
    def test_only_full_options_and_help_are_accepted_before_actions(self):
        for args in [['-h'], ['install', '--na', '#server-info@test'], ['install', '-name', '#server-info@test']]:
            with self.subTest(args=args), patch.object(sys, 'argv', ['install.py', *args]), patch.object(starter, 'install') as action, contextlib.redirect_stderr(io.StringIO()), contextlib.redirect_stdout(io.StringIO()):
                with self.assertRaises(SystemExit) as result: starter.main()
                self.assertEqual(result.exception.code, 2)
                action.assert_not_called()
        with patch.object(sys, 'argv', ['install.py', '--help']), patch.object(starter, 'install') as action, contextlib.redirect_stdout(io.StringIO()):
            with self.assertRaises(SystemExit) as result: starter.main()
            self.assertEqual(result.exception.code, 0)
            action.assert_not_called()
        with patch.object(sys, 'argv', ['install.py', 'install', '--name', '#server-info@test']), patch.object(starter, 'install', return_value='unit') as action, contextlib.redirect_stdout(io.StringIO()):
            self.assertEqual(starter.main(), 0)
            self.assertEqual(action.call_args.args[0].name, '#server-info@test')


class StarterPolicy(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        self.root = Path(self.temp.name)
        self.script = self.root / 'agent.py'
        self.script.write_text('#!/bin/sh\nexit 0\n')
        self.script.chmod(0o755)
        self.metadata = self.root / 'agent.json'
        self.metadata.write_text('{"description":"fixture description"}')
        self.args = argparse.Namespace(action='install', name='#server-info@parf.us', user='nobody',
            script=str(self.script), script_arg=[], allow=None, bus_binary=sys.executable, systemctl=sys.executable,
            useradd=sys.executable, unit_dir=str(self.root / 'units'), config_dir=str(self.root / 'config'))
        self.env = patch.dict(os.environ, {'AGENT_BUS_ADDR': 'http://localhost:1', 'AGENT_BUS_TOKEN': 'fixture'})
        self.env.start()
        self.addCleanup(self.env.stop)
        self.calls = []
        self.fragment = ''
        self.listing = '[]'
        self.status = '{"realm":"parf.us","you":"parf"}'
        self.status_fails = False
        def command(argv, env=None, optional=False):
            self.calls.append(argv)
            if argv[1] == 'status' and self.status_fails:
                raise RuntimeError('agent-bus status failed (exit 1)')
            out = self.listing if argv[1] == 'ls' else self.status if argv[1] == 'status' else self.fragment if argv[1] == 'show' else 'agent-credential' if argv[1] == 'token' else ''
            return subprocess.CompletedProcess(argv, 3 if argv[1] == 'is-active' else 0, out, '')
        self.command = patch.object(starter, 'command', side_effect=command)
        self.command.start()
        self.addCleanup(self.command.stop)

    # SN1: the bus lists a local record bare. A name in the bus's own realm is that record, as the daemon pairs
    # them; the realm comes from agent-bus status, and a status that cannot say refuses before anything changes.
    def files(self):
        return {p: p.read_bytes() for p in self.root.rglob('*') if p.is_file()}

    def test_remove_unregisters_the_bare_listed_record_of_a_realm_spelled_install(self):
        self.installed_as('#server-info@parf.us')
        self.listing = '[{"name":"#server-info","kind":"agent"}]'
        self.args.action = 'remove'
        starter.install(self.args)
        self.assertEqual([a[1:] for a in self.calls if a[1] == 'unregister'], [['unregister', '#server-info']])
        self.assertFalse((self.root / 'units/agent-bus-server-info.service').exists())

    def test_an_install_without_its_token_file_meets_the_bare_listed_record(self):
        self.listing = '[{"name":"#server-info","kind":"agent"}]'
        with self.assertRaisesRegex(ValueError, 'already exists outside this installation'):
            starter.install(self.args)
        self.assertFalse(any(a[1] in ('register', 'token') for a in self.calls))

    def installs(self):
        try:
            return starter.install(self.args)
        except ValueError as refused:
            self.fail(f'{self.args.name} was refused: {refused}')

    def installed_as(self, name):
        # The unit and env file as the starter wrote them before SN1, under this spelling, whatever it writes now.
        self.args.action, self.args.name = 'install', name
        unit = self.installs()
        for path in (Path(self.args.unit_dir) / unit, Path(self.args.config_dir) / unit.replace('.service', '.env')):
            written = path.read_text().partition('\n')[0][len(starter.MARK):]
            path.write_text(path.read_text().replace(written, name))
        return unit

    def assert_named(self, unit, name):
        # Every name the starter writes or passes to the bus is this one spelling.
        text = (Path(self.args.unit_dir) / unit).read_text()
        env = (Path(self.args.config_dir) / unit.replace('.service', '.env')).read_text()
        self.assertEqual(text.partition('\n')[0], starter.MARK + name)
        self.assertEqual(env.partition('\n')[0], starter.MARK + name)
        if getattr(self.args, 'serves_itself', False):
            self.assertIn(f'\nAGENT_BUS_NAME={name}\n', env)
        else:
            self.assertIn(f'"run" "{name}"', text)
        for verb in ('register', 'manage', 'token'):
            used = [a[2] for a in self.calls if a[1] == verb]
            if used:
                self.assertEqual(used[-1], name, verb)

    def test_a_bare_name_installs_and_continues_a_realm_spelled_install(self):
        self.installed_as('#server-info@parf.us')
        self.listing = '[{"name":"#server-info","kind":"agent"}]'
        self.args.name = '#server-info'
        unit = self.installs()
        text = (self.root / 'units' / unit).read_text()
        self.assertTrue(text.startswith('# agent-bus standalone: #server-info\n'))
        self.assertIn('"run" "#server-info"', text)
        self.assertTrue((self.root / 'config/agent-bus-server-info.env').read_text().startswith('# agent-bus standalone: #server-info\n'))
        self.args.name = '#systemd'
        self.assertEqual(self.installs(), 'agent-bus-systemd.service')
        self.assertEqual(next(a for a in reversed(self.calls) if a[1] == 'register')[2], '#systemd')

    def test_a_name_in_another_realm_is_another_installation(self):
        self.args.name = '#server-info@other.example'
        starter.install(self.args)
        before = self.files()
        self.args.name = '#server-info'
        for action in ('install', 'remove'):
            with self.subTest(action=action):
                self.args.action = action
                with self.assertRaisesRegex(ValueError, 'agent-bus-server-info.service already belongs to another installation'):
                    starter.install(self.args)
                self.assertEqual(self.files(), before)

    def test_two_realms_never_pair_even_when_one_is_the_buss_own(self):
        # Only a bare name pairs with the bus's own realm; two realms are told apart without asking the bus.
        for i, (installed, given) in enumerate((('#server-info@parf.us', '#server-info@other.example'),
                                                ('#server-info@other.example', '#server-info@parf.us'))):
            with self.subTest(installed=installed, given=given):
                self.args.unit_dir, self.args.config_dir = str(self.root / f'case{i}/units'), str(self.root / f'case{i}/config')
                self.installed_as(installed)
                before, done = self.files(), len(self.calls)
                self.args.name = given
                for action in ('install', 'remove'):
                    self.args.action = action
                    with self.assertRaisesRegex(ValueError, 'agent-bus-server-info.service already belongs to another installation'):
                        starter.install(self.args)
                    self.assertEqual(self.files(), before)
                self.assertFalse([a for a in self.calls[done:] if a[1] == 'status'])

    def test_a_bus_that_saves_no_realm_pairs_no_spelling(self):
        # Its status omits the realm, and its daemon keeps #x and #x@host apart: so does the starter.
        self.status = '{"up":"1s","you":"parf@localhost"}'
        self.args.name = '#server-info@localhost'
        self.assert_named(self.installs(), '#server-info@localhost')
        before = self.files()
        self.args.name = '#server-info'
        for action in ('install', 'remove'):
            with self.subTest(action=action):
                self.args.action = action
                with self.assertRaisesRegex(ValueError, 'agent-bus-server-info.service already belongs to another installation'):
                    starter.install(self.args)
                self.assertEqual(self.files(), before)

    def test_a_status_that_fails_or_cannot_be_read_refuses_and_changes_nothing(self):
        self.installed_as('#server-info@parf.us')
        self.listing = '[{"name":"#server-info","kind":"agent"}]'
        before = self.files()
        # The marker needs the realm for a bare name; under the same spelling, the listing needs it.
        unreadable = {'fails': '', 'not json': 'up 1s', 'not an object': '["parf.us"]', 'not a realm': '{"realm":"Parf.US/x"}',
                      'not a realm start': '{"realm":"-parf.us"}'}
        for name, action in (('#server-info', 'install'), ('#server-info', 'remove'), ('#server-info@parf.us', 'install'),
                             ('#server-info@parf.us', 'remove')):
            for failure, status in unreadable.items():
                with self.subTest(name=name, action=action, failure=failure):
                    self.status_fails, self.status = failure == 'fails', status
                    self.args.name, self.args.action = name, action
                    done = len(self.calls)
                    with self.assertRaisesRegex((RuntimeError, ValueError), 'status'):
                        starter.install(self.args)
                    self.assertEqual(self.files(), before)
                    self.assertFalse([a for a in self.calls[done:] if a[1] in ('disable', 'unregister', 'register', 'token')])

    # The daemon keeps the spelling a record was registered under, and `agent-bus run` and register under the
    # other spelling are refused as name-taken: every name written is the record's own spelling.
    def test_a_unit_written_before_sn1_is_rewritten_as_the_bus_lists_its_record(self):
        # The outage: the bus lists the record bare and the unit still ran the realm spelling.
        self.metadata.write_text('{"description":"fixture description","roles":["reader"]}')
        self.installed_as('#server-info@parf.us')
        self.listing = '[{"name":"#server-info","kind":"agent"}]'
        self.assert_named(self.installs(), '#server-info')

    def test_a_record_the_bus_still_lists_in_its_realm_keeps_that_spelling(self):
        # An app record SN1 did not move, or a back-out: written bare, it would be the outage in reverse.
        self.metadata.write_text('{"description":"fixture description","roles":["reader"]}')
        for serves in (False, True):
            with self.subTest(serves_itself=serves):
                self.args.unit_dir, self.args.config_dir = str(self.root / f'case{serves:d}/units'), str(self.root / f'case{serves:d}/config')
                self.args.serves_itself, self.listing = serves, '[]'
                self.installed_as('#server-info')
                self.listing = '[{"name":"#server-info@parf.us","kind":"agent"}]'
                self.assert_named(self.installs(), '#server-info@parf.us')

    def test_a_new_record_is_bare_in_the_buss_own_realm_and_as_given_elsewhere(self):
        for serves in (False, True):
            for i, (given, named) in enumerate((('#server-info@parf.us', '#server-info'), ('#server-info', '#server-info'),
                                                ('#server-info@other.example', '#server-info@other.example'))):
                with self.subTest(serves_itself=serves, given=given):
                    self.args.unit_dir, self.args.config_dir = str(self.root / f'new{serves:d}{i}/units'), str(self.root / f'new{serves:d}{i}/config')
                    self.args.serves_itself, self.args.name = serves, given
                    self.assert_named(self.installs(), named)

    def test_an_exact_spelling_wins_when_the_bus_holds_both_as_two_records(self):
        # Two records registered before pairing each keep their own spelling, as the daemon resolves them.
        for i, (given, listing) in enumerate((('#server-info@parf.us', ['#server-info', '#server-info@parf.us']),
                                              ('#server-info', ['#server-info@parf.us', '#server-info']))):
            with self.subTest(given=given):
                self.args.unit_dir, self.args.config_dir = str(self.root / f'both{i}/units'), str(self.root / f'both{i}/config')
                self.listing = '[]'
                self.installed_as(given)
                self.listing = json.dumps([{'name': n, 'kind': 'agent'} for n in listing])
                self.assert_named(self.installs(), given)
                self.args.action = 'remove'
                starter.install(self.args)
                self.assertEqual([a[2] for a in self.calls if a[1] == 'unregister'][-1], given)

    def test_a_realm_is_any_the_daemon_accepts_underscore_included(self):
        self.status = '{"realm":"edge_1.example","you":"parf"}'
        self.args.name = '#server-info@edge_1.example'
        self.assert_named(self.installs(), '#server-info')

    def test_a_bare_name_never_asks_for_the_realm(self):
        self.args.name = '#server-info'
        self.installs()
        self.listing = '[{"name":"#server-info","kind":"agent"}]'
        self.installs()
        self.assertFalse([a for a in self.calls if a[1] == 'status'])

    def test_a_new_record_is_named_before_anything_changes(self):
        self.status_fails = True
        with self.assertRaisesRegex(RuntimeError, 'status'):
            starter.install(self.args)
        self.assertFalse([a for a in self.calls if a[1] in ('register', 'manage', 'token', 'daemon-reload', 'enable', 'start')])
        self.assertFalse([p for p in self.files() if p.suffix in ('.service', '.env')])

    def test_stable_current_path_is_kept(self):
        current = self.root / 'current'
        current.symlink_to(self.root / 'release1', target_is_directory=True)
        (self.root / 'release1').mkdir()
        for name in ('agent.py', 'agent.json'):
            (self.root / 'release1' / name).write_bytes((self.root / name).read_bytes())
        (self.root / 'release1/agent.py').chmod(0o755)
        self.args.script = str(current / 'agent.py')
        unit = starter.install(self.args)
        self.assertIn(str(current / 'agent.py'), (self.root / 'units' / unit).read_text())
        self.assertNotIn(str(self.root / 'release1'), (self.root / 'units' / unit).read_text())

    def test_acl_is_set_only_when_installing(self):
        self.args.allow = '@owner'
        unit = starter.install(self.args)
        self.assertNotIn('"--allow"', (self.root / 'units' / unit).read_text())
        register = next(a for a in self.calls if a[1] == 'register')
        self.assertEqual(register[register.index('--allow') + 1], '@owner')

    def test_description_comes_from_agent_json(self):
        unit = starter.install(self.args)
        text = (self.root / 'units' / unit).read_text()
        self.assertIn('"--descr" "fixture description"', text)
        register = next(a for a in self.calls if a[1] == 'register')
        self.assertEqual(register[register.index('--descr') + 1], 'fixture description')

    def test_missing_or_empty_description_is_refused_by_name(self):
        for value in [None, {}, {"description":""}, {"description":"   "}, {"description":1}]:
            if value is None:
                self.metadata.unlink(missing_ok=True)
            else:
                self.metadata.write_text(json.dumps(value))
            with self.subTest(value=value), self.assertRaisesRegex(ValueError, '#server-info@parf.us.*description'):
                starter.install(self.args)
        self.assertFalse(any(a[1] == 'register' for a in self.calls))

    def test_manifest_tags_are_registered_and_kept_on_restart(self):
        self.metadata.write_text('{"description":"manages units","tags":["systemd"]}')
        unit = starter.install(self.args)
        self.assertIn('"--tags" "systemd"', (self.root / 'units' / unit).read_text())
        register = next(a for a in self.calls if a[1] == 'register')
        self.assertEqual(register[register.index('--tags') + 1], 'systemd')
        self.metadata.write_text('{"description":"manages units","tags":"systemd"}')
        with self.assertRaisesRegex(ValueError, 'agent.json tags'):
            starter.install(self.args)

    def test_manifest_roles_register_and_survive_restart(self):
        self.metadata.write_text('{"description":"manages units","roles":["operate","admin"]}')
        unit = starter.install(self.args)
        self.assertIn('"--roles" "operate,admin"', (self.root / 'units' / unit).read_text())
        manage = next(a for a in self.calls if a[1] == 'manage')
        self.assertEqual(manage[manage.index('--roles') + 1], 'operate,admin')
        for roles in ['admin', ['owner'], ['maintainer'], ['bad-role'], [1]]:
            self.metadata.write_text(json.dumps({'description':'fixture', 'roles':roles}))
            with self.assertRaisesRegex(ValueError, 'agent.json roles'):
                starter.install(self.args)

    def test_readable_names_and_instance(self):
        self.assertEqual(starter.install(self.args), 'agent-bus-server-info.service')
        self.args.name = '#systemd/web@h'
        self.assertEqual(starter.install(self.args), 'agent-bus-systemd-web.service')

    def test_foreign_unit_is_refused_by_name_unchanged(self):
        unit = self.root / 'units/agent-bus-server-info.service'
        unit.parent.mkdir()
        unit.write_text('[Service]\nExecStart=/bin/true\n')
        before = unit.read_bytes()
        with self.assertRaisesRegex(ValueError, 'agent-bus-server-info.service'):
            starter.install(self.args)
        self.assertEqual(unit.read_bytes(), before)
        self.assertFalse(list((self.root / 'config').glob('*.env')))
        self.assertFalse(any(a[1] == 'register' for a in self.calls))

    def test_vendor_unit_is_refused(self):
        self.fragment = '/usr/lib/systemd/system/agent-bus-server-info.service\n'
        with self.assertRaisesRegex(ValueError, 'agent-bus-server-info.service'):
            starter.install(self.args)
        self.assertFalse(list((self.root / 'units').glob('*.service')))

    def test_sanitized_or_other_host_collision_cannot_install_or_remove(self):
        self.args.name = '#systemd/web@h'
        starter.install(self.args)
        before = {p: p.read_bytes() for p in self.root.rglob('*') if p.is_file()}
        for name in ['#systemd-web@h', '#systemd/web@other']:
            for action in ['install', 'remove']:
                with self.subTest(name=name, action=action):
                    self.args.name, self.args.action = name, action
                    with self.assertRaisesRegex(ValueError, 'agent-bus-systemd-web.service'):
                        starter.install(self.args)
                    self.assertEqual({p: p.read_bytes() for p in before}, before)

    def test_sudo_uses_dedicated_account_and_retains_it_on_remove(self):
        self.args.user = None
        real_lookup = pwd.getpwnam
        def lookup(name):
            if name == 'ab-server-info':
                raise KeyError(name)
            return real_lookup(name)
        with patch.dict(os.environ, {'SUDO_UID': str(pwd.getpwnam('nobody').pw_uid)}), patch.object(starter.pwd, 'getpwnam', side_effect=lookup):
            starter.install(self.args)
        text = (self.root / 'units/agent-bus-server-info.service').read_text()
        self.assertIn('User=ab-server-info\n', text)
        created = next(a for a in self.calls if '--system' in a)
        self.assertIn('--no-create-home', created)
        self.assertEqual(created[created.index('--home-dir') + 1], '/nonexistent')
        self.assertTrue(created[created.index('--shell') + 1].endswith('/nologin'))
        self.assertEqual(created[-1], 'ab-server-info')
        self.args.action = 'remove'
        starter.install(self.args)
        self.assertFalse(any('userdel' in a[0] for a in self.calls))

    def test_refused_account_creation_stops_install(self):
        self.args.user = None
        original = starter.command
        def command(argv, env=None, optional=False):
            if '--system' in argv:
                return subprocess.CompletedProcess(argv, 1, '', 'refused')
            return original(argv, env, optional)
        real_lookup = pwd.getpwnam
        def lookup(name):
            if name == 'ab-server-info':
                raise KeyError(name)
            return real_lookup(name)
        with patch.object(starter, 'command', side_effect=command), patch.object(starter.pwd, 'getpwnam', side_effect=lookup):
            with self.assertRaisesRegex(ValueError, 'ab-server-info'):
                starter.install(self.args)
        self.assertFalse((self.root / 'units/agent-bus-server-info.service').exists())

    def test_existing_dedicated_account_is_reused_but_a_human_is_refused(self):
        self.args.user = None
        for shell, home, allowed in [('/usr/sbin/nologin', '/nonexistent', True), ('/bin/bash', '/home/person', False)]:
            account = argparse.Namespace(pw_uid=123, pw_shell=shell, pw_dir=home)
            with patch.object(starter.pwd, 'getpwnam', return_value=account):
                if allowed:
                    starter.install(self.args)
                else:
                    with self.assertRaisesRegex(ValueError, 'ab-server-info'):
                        starter.install(self.args)
        self.assertFalse(any('--system' in a for a in self.calls))

    def test_root_requires_explicit_user(self):
        self.args.user = 'root'
        starter.install(self.args)
        self.assertIn('User=root\n', (self.root / 'units/agent-bus-server-info.service').read_text())
        self.assertFalse(any('--system' in a for a in self.calls))

    def test_only_the_agents_credential_is_stored(self):
        starter.install(self.args)
        token_file = self.root / 'config/agent-bus-server-info.env'
        text = token_file.read_text()
        self.assertIn('AGENT_BUS_TOKEN=agent-credential\n', text)
        self.assertNotIn('AGENT_BUS_TOKEN=fixture', text)
        unit = (self.root / 'units/agent-bus-server-info.service').read_text()
        self.assertIn('"--stay-registered"', unit)
        self.assertIn('"--package-dir"', unit)
        self.assertIn(starter.quote(str(self.script.parent)), unit)

    def test_remove_needs_the_callers_credential_without_reading_the_stored_one(self):
        starter.install(self.args)
        with patch.dict(os.environ, {'AGENT_BUS_TOKEN': ''}):
            with self.assertRaisesRegex(ValueError, 'AGENT_BUS_TOKEN'):
                self.args.action = 'remove'
                starter.install(self.args)
        self.assertTrue((self.root / 'config/agent-bus-server-info.env').exists())

    def test_remove_does_not_need_a_stored_token_file(self):
        starter.install(self.args)
        (self.root / 'config/agent-bus-server-info.env').unlink()
        self.args.action = 'remove'
        starter.install(self.args)
        self.assertFalse((self.root / 'units/agent-bus-server-info.service').exists())

    def test_unit_disables_python_bytecode(self):
        unit = starter.install(self.args)
        self.assertIn("Environment=PYTHONDONTWRITEBYTECODE=1\n",
                      (self.root / "units" / unit).read_text())

    def test_generated_unit_has_no_systemd_warnings(self):
        self.args.user = "root"
        unit = starter.install(self.args)
        verified = subprocess.run(["systemd-analyze", "verify", "--man=no",
                                   str(self.root / "units" / unit)],
                                  capture_output=True, text=True, timeout=20,
                                  env={**os.environ, "SYSTEMD_UNIT_PATH": str(self.root / "units") + ":/usr/lib/systemd/system"})
        self.assertEqual(verified.returncode, 0, verified.stderr)
        self.assertEqual(verified.stdout + verified.stderr, "", "systemd verification must have no warnings")

    def test_environment_path_rejects_relative_or_special_characters(self):
        for value in ["relative", "/tmp/a b", "/tmp/a%b", "/tmp/a$b", '/tmp/a"b', "/tmp/a\\b"]:
            with self.subTest(value=value):
                self.args.config_dir = str(self.root / value.removeprefix("/tmp/")) if value.startswith("/tmp/") else value
                with self.assertRaisesRegex(ValueError, "config-dir"):
                    starter.install(self.args)
        self.assertEqual(self.calls, [])

    def test_fixture_rejects_quoted_environment_path(self):
        unit = starter.install(self.args)
        path = self.root / "units" / unit
        text = path.read_text()
        envfile = str(self.root / "config/agent-bus-server-info.env")
        path.write_text(text.replace("EnvironmentFile=" + envfile, 'EnvironmentFile="' + envfile + '"'))
        fixture = Path(__file__).parents[1] / "systemctl-fixture.py"
        result = subprocess.run([sys.executable, "-S", str(fixture), "start", unit],
                                env={**os.environ, "STANDALONE_TEST_ROOT": str(self.root)},
                                capture_output=True, text=True, timeout=5)
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("EnvironmentFile path is not absolute", result.stderr)
        self.assertNotIn("Traceback (most recent call last)", result.stderr)
        self.assertFalse((self.root / (unit + ".pid")).exists())

    def test_serves_itself_runs_directly_with_only_its_own_identity(self):
        self.args.serves_itself = True
        unit = starter.install(self.args)
        text = (self.root / 'units' / unit).read_text()
        self.assertIn('ExecStart=' + starter.quote(str(self.script)), text)
        self.assertNotIn('"run"', text)
        env = (self.root / 'config' / unit.replace('.service', '.env')).read_text()
        self.assertIn('\nAGENT_BUS_NAME=#server-info\n', env)
        self.assertIn('AGENT_BUS_TOKEN=agent-credential', env)
        self.assertNotIn('AGENT_BUS_TOKEN=fixture', env)

class ControllerExitRace(unittest.TestCase):
    def test_a_disappearing_proc_stat_means_inactive(self):
        import runpy
        from unittest.mock import patch
        controller = Path(__file__).resolve().parents[1] / 'systemctl-fixture.py'
        original = Path.read_text
        with tempfile.TemporaryDirectory(dir=Path(__file__).resolve().parents[4] / 'tmp') as root:
            Path(root, 'fixture.service.pid').write_text(str(os.getpid()))
            for error in [FileNotFoundError, ProcessLookupError]:
                def vanished(path, *args, **kwargs):
                    if str(path).startswith('/proc/'):
                        raise error()
                    return original(path, *args, **kwargs)
                with patch.dict(os.environ, STANDALONE_TEST_ROOT=root), patch.object(sys, 'argv', ['systemctl', 'is-active', 'fixture.service']), patch.object(Path, 'read_text', vanished):
                    try:
                        runpy.run_path(str(controller), run_name='__main__')
                        result = 'returned without exit'
                    except SystemExit as stopped:
                        result = stopped.code
                    except OSError as stopped:
                        result = type(stopped).__name__
                self.assertEqual(result, 3, 'a process exiting during /proc read is inactive')
