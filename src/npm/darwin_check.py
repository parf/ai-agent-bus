#!/usr/bin/env python3
"""P.1c: the macOS platform package from the npm builder, on local tarballs only.

The macOS client archive is the Linux client's files under a darwin name, with
the db agent's psycopg_binary wheel tree replaced by a small macOS stand-in (the
builder never runs a binary), so this runs on any Linux node; the Mac itself runs
the acceptance steps in the plan. Nothing is published.

  NPM_DIST=<dir> python3 src/npm/darwin_check.py     reuses built Linux archives
"""
import contextlib
import errno
import hashlib
import importlib.util
import json
import os
from pathlib import Path
import shutil
import subprocess
import tarfile
import tempfile
import threading
import unittest

from registry import registry

ROOT = Path(__file__).resolve().parents[2]
spec = importlib.util.spec_from_file_location('npm_pack', Path(__file__).with_name('pack.py'))
pack = importlib.util.module_from_spec(spec)
spec.loader.exec_module(pack)

ARCH = 'aarch64' if os.uname().machine == 'aarch64' else 'x86_64'
# Loaded before an installed command: it sees a Mac with this build of Node.js, and MAC_SYSCTL is the Mac's sysctl.
MAC = '''"use strict";
Object.defineProperty(process, "platform", {value: "darwin"});
Object.defineProperty(process, "arch", {value: process.env.MAC_NODE});
const child = require("node:child_process"), run = child.spawnSync;
child.spawnSync = (file, ...rest) => run(file === "/usr/sbin/sysctl" ? process.env.MAC_SYSCTL : file, ...rest);
'''
# Its answer about the hardware; an Intel Mac does not know the name.
SYSCTL = '''#!/bin/sh
if [ "$*" = "-n hw.optional.arm64" ] && [ -n "$MAC_ARM64" ]; then echo "$MAC_ARM64"; exit 0; fi
echo "sysctl: unknown oid '$2'" >&2; exit 1
'''

# A macOS psycopg_binary wheel tree in miniature: its own extension module and dylib names.
DARWIN_WHEEL = {
    'agents/db/support/lib/psycopg_binary/__init__.py': '',
    'agents/db/support/lib/psycopg_binary/_psycopg.cpython-312-darwin.so': 'mach-o stand-in',
    'agents/db/support/lib/psycopg_binary/.dylibs/libpq.5.dylib': 'mach-o stand-in',
    'agents/db/support/lib/psycopg_binary-3.3.6.dist-info/WHEEL': 'Tag: cp312-cp312-macosx_11_0_arm64',
}


def rewrite(root, drop=lambda name: False, add=None):
    """Remove the files drop selects and write add's, keeping the release manifest consistent."""
    lines = []
    for line in (root / 'MANIFEST.sha256').read_text().splitlines():
        name = line.split('  ', 1)[1]
        if drop(name):
            path = root / name
            path.unlink()
            for parent in path.parents:
                if parent == root:
                    break
                try:
                    parent.rmdir()
                except OSError as exc:
                    if exc.errno != errno.ENOTEMPTY:
                        raise
                    break
        else:
            lines.append(line)
    for name, text in (add or {}).items():
        (root / name).parent.mkdir(parents=True, exist_ok=True)
        (root / name).write_text(text)
        lines.append(f'{pack.digest(root / name)}  {name}')
    (root / 'MANIFEST.sha256').write_text(''.join(line + '\n' for line in lines))


def darwin_archive(client_archive, version, out, wheel=DARWIN_WHEEL, change=None):
    """The Linux client's release directory under a darwin name, archived. Its Linux psycopg_binary
    wheel tree is replaced by wheel (none when empty); change edits the tree before archiving."""
    work = out / 'src'
    work.mkdir(parents=True)
    with tarfile.open(client_archive) as tar:
        tar.extractall(work, filter='data')
    old = next(work.iterdir())
    name = f'agent-bus-client-{version}-darwin-aarch64'
    old.rename(work / name)
    rewrite(work / name, drop=pack.platform_wheel, add=wheel)
    if change:
        change(work / name)
    archive = out / (name + '.tar.gz')
    with tarfile.open(archive, 'w:gz', compresslevel=1) as tar:
        tar.add(work / name, arcname=name)
    return archive


def slim(archive, out, version):
    """The release archive with every large file replaced by a small stand-in, its manifest and checksum kept
    consistent. The packing and wiring under test do not care what the programs are; agent-bus answers --version."""
    work = out / ('slim-' + archive.name.split('.tar')[0])
    work.mkdir(parents=True)
    with tarfile.open(archive) as tar:
        tar.extractall(work, filter='data')
    root = next(work.iterdir())
    lines = []
    for line in (root / 'MANIFEST.sha256').read_text().splitlines():
        name = line.split('  ', 1)[1]
        path = root / name
        if path.stat().st_size > 1 << 20:
            path.write_text(f'#!/bin/sh\necho {version}\n' if name == 'agent-bus' else '#!/bin/sh\nexit 0\n')
            line = f'{pack.digest(path)}  {name}'
        lines.append(line + '\n')
    (root / 'MANIFEST.sha256').write_text(''.join(lines))
    slimmed = out / archive.name
    with tarfile.open(slimmed, 'w:gz', compresslevel=1) as tar:
        tar.add(root, arcname=root.name)
    shutil.rmtree(work)
    return slimmed


class DarwinPackages(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        (ROOT / 'tmp').mkdir(exist_ok=True)
        scratch = tempfile.TemporaryDirectory(prefix='npm-darwin-', dir=ROOT / 'tmp')
        cls.addClassCleanup(scratch.cleanup)
        cls.work = Path(scratch.name)
        if 'NPM_DIST' in os.environ:
            dist = Path(os.environ['NPM_DIST'])
        else:
            dist = cls.work / 'dist'
            built = subprocess.run([str(ROOT / 'src/package.sh'), str(dist)], capture_output=True, text=True)
            if built.returncode:
                raise AssertionError('release build failed: ' + built.stderr[-1500:])
        full = next(p for p in dist.glob(f'agent-bus-*-linux-{ARCH}.tar.gz') if '-client-' not in p.name)
        cls.version = full.name.removeprefix('agent-bus-').split('-linux-')[0]
        (cls.work / 'slim').mkdir()
        cls.full = slim(full, cls.work / 'slim', cls.version)
        cls.client = slim(dist / full.name.replace('agent-bus-', 'agent-bus-client-', 1), cls.work / 'slim', cls.version)
        cls.names = pack.names()
        (cls.work / 'mac').mkdir()
        cls.mac = darwin_archive(cls.client, cls.version, cls.work / 'mac')
        # The release packed once with the macOS archive; the checks that read the result share it.
        cls.packed = cls.work / 'packed'
        cls.packed.mkdir()
        cls.sums_of([cls.full, cls.client, cls.mac], cls.packed)
        with contextlib.redirect_stdout(None):
            pack.build(cls.full, cls.client, cls.packed / 'SHA256SUMS', cls.packed / 'tarballs', darwin=[cls.mac])
        cls.tarballs = cls.packed / 'tarballs'
        (cls.work / 'mac.cjs').write_text(MAC)
        (cls.work / 'sysctl').write_text(SYSCTL)
        (cls.work / 'sysctl').chmod(0o755)

    @staticmethod
    def sums_of(archives, directory):
        path = directory / 'SHA256SUMS'
        path.write_text(''.join(f'{pack.digest(a)}  {a.name}\n' for a in archives))
        return path

    def sums(self, archives, directory):
        return self.sums_of(archives, directory)

    @staticmethod
    def metadata(tarball):
        with tarfile.open(tarball) as tar:
            return json.load(tar.extractfile('package/package.json')), tar.getnames()

    @classmethod
    def package(cls, tarballs, name):
        found = [p for p in tarballs.glob('*.tgz') if cls.metadata(p)[0]['name'] == name]
        return cls.metadata(found[0]) if found else (None, [])

    def test_the_packages_and_where_npm_installs_them(self):
        client, bus = self.names['client'], self.names['bus']
        cpu = {'aarch64': 'arm64', 'x86_64': 'x64'}[ARCH]
        found = {meta['name']: (meta['os'], meta['cpu']) for meta, _ in map(self.metadata, self.tarballs.glob('*.tgz'))}
        # An Intel build of Node.js on Apple silicon takes the macOS files too. Linux files are for one CPU.
        self.assertEqual(found, {client: (['linux', 'darwin'], ['x64', 'arm64']), bus: (['linux', 'darwin'], ['x64', 'arm64']),
                                 f'{client}-linux-{cpu}': (['linux'], [cpu]), f'{bus}-linux-{cpu}': (['linux'], [cpu]),
                                 f'{client}-darwin-arm64': (['darwin'], ['arm64', 'x64'])})
        meta, files = self.package(self.tarballs, f'{client}-darwin-arm64')
        self.assertEqual(meta['version'], self.version)
        for program in ('agent-bus', 'agent-bus-runner', 'agent-bus-ts', 'launchers/ab-claude', 'LICENSE.md'):
            self.assertTrue(any(f.endswith('/' + program) for f in files), f'the macOS package lacks {program}')
        self.assertNotIn('package/bundle/agent-busd', files, 'the daemon is not in a macOS client package')

    def test_both_command_packages_wire_the_macos_platform(self):
        mac = self.names['client'] + '-darwin-arm64'
        for kind in ('client', 'bus'):
            meta, _ = self.package(self.tarballs, self.names[kind])
            self.assertEqual({name: version for name, version in meta['optionalDependencies'].items() if 'darwin' in name}, {mac: self.version})
            self.assertEqual({key: name for key, name in meta['agentBus']['clientPlatforms'].items() if 'darwin' in key}, {'darwin-arm64': mac})
            self.assertIn('agent-bus', meta['bin'])
        self.assertFalse([k for k in meta['agentBus']['platforms'] if k.startswith('darwin')], 'the bus has no macOS platform')

    def install(self, tarballs, package, prefix, os_name, cpu):
        server = registry(tarballs)
        threading.Thread(target=server.serve_forever, daemon=True).start()
        self.addCleanup(lambda: (server.shutdown(), server.server_close()))
        env = {'PATH': os.environ['PATH'], 'HOME': str(prefix.parent), 'npm_config_cache': str(prefix.parent / 'cache'), 'npm_config_update_notifier': 'false'}
        done = subprocess.run(['npm', 'install', '-g', '--prefix', str(prefix), '--no-audit', '--no-fund', '--ignore-scripts', f'--os={os_name}', f'--cpu={cpu}',
                               '--registry', f'http://127.0.0.1:{server.server_port}', package + '@' + self.version], env=env, capture_output=True, text=True)
        self.assertEqual(done.returncode, 0, done.stderr[-1500:])
        return env

    def as_mac(self, prefix, env, program, *args, node='arm64', silicon=None, sysctl=True):
        """An installed command, started by this build of Node.js. silicon is the Mac's own answer; without sysctl it cannot be asked."""
        env = {**env, 'MAC_NODE': node, 'MAC_ARM64': silicon or '', 'MAC_SYSCTL': str(self.work / ('sysctl' if sysctl else 'none'))}
        return subprocess.run(['node', '--require', str(self.work / 'mac.cjs'), str(prefix / 'bin' / program), *args],
                              env=env, capture_output=True, text=True, timeout=30)

    def test_the_agent_bus_command_resolves_on_macos(self):
        # One install serves both: the bus package pulls the macOS client package in for its agent-bus command.
        prefix = self.work / 'prefix' / 'p'
        prefix.parent.mkdir()
        env = self.install(self.tarballs, self.names['bus'], prefix, 'darwin', 'arm64')
        result = self.as_mac(prefix, env, 'agent-bus', '--version')
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(result.stdout.splitlines()[0], self.version)
        # The daemon is Linux's: on macOS its command says so instead of running anything.
        refused = self.as_mac(prefix, env, 'agent-busd', '--version')
        self.assertNotEqual(refused.returncode, 0)
        self.assertIn('unsupported platform darwin-arm64', refused.stderr)

    def test_an_intel_mac_is_told_the_last_version_for_it(self):
        for kind, count in (('client', 7), ('bus', 10)):
            name = self.names[kind]
            prefix = self.work / ('intel-' + kind) / 'p'
            prefix.parent.mkdir()
            env = self.install(self.tarballs, name, prefix, 'darwin', 'x64')
            told = ('agent-bus: AgentBus for macOS is now made for Apple silicon only, no longer for Intel. '
                    f'The last npm version for Intel Macs is 1.1.15: npm install -g {name}@1.1.15\n')
            programs = sorted(path.name for path in (prefix / 'bin').iterdir())
            self.assertEqual(len(programs), count, programs)
            for program, answer in [*((program, {}) for program in programs), ('agent-bus', {'silicon': '0'})]:
                with self.subTest(package=name, program=program, answer=answer):
                    done = self.as_mac(prefix, env, program, '--version', node='x64', **answer)
                    self.assertEqual((done.returncode, done.stdout, done.stderr), (1, '', told))
            # The same build of Node.js on Apple silicon runs the programs; so does a Mac that cannot be asked.
            for answer in ({'silicon': '1'}, {'sysctl': False}):
                done = self.as_mac(prefix, env, 'agent-bus', '--version', node='x64', **answer)
                self.assertEqual((done.returncode, done.stdout.splitlines()[:1]), (0, [self.version]), (answer, done.stderr))

    def test_a_macos_archive_must_match_the_release(self):
        # a version that differs from the Linux set
        (self.work / 'badversion').mkdir()
        bad = darwin_archive(self.client, self.version, self.work / 'badversion')
        renamed = bad.with_name(bad.name.replace(self.version, '9.9.9'))
        bad.rename(renamed)
        directory = self.work / 'badver-out'
        directory.mkdir()
        sums = self.sums([self.full, self.client, renamed], directory)
        with self.assertRaises(ValueError) as caught:
            pack.build(self.full, self.client, sums, directory / 'tarballs', darwin=[renamed])
        self.assertIn('same version', str(caught.exception))
        # a macOS client archive that lacks a file the Linux client has, its manifest kept consistent
        (self.work / 'lacking').mkdir()
        short = darwin_archive(self.client, self.version, self.work / 'lacking')
        unpacked = self.work / 'lacking' / 'x'
        unpacked.mkdir()
        with tarfile.open(short) as tar:
            tar.extractall(unpacked, filter='data')
        release = next(unpacked.iterdir())
        (release / 'launchers/ab-claude').unlink()
        lines = (release / 'MANIFEST.sha256').read_text().splitlines()
        (release / 'MANIFEST.sha256').write_text(''.join(line + '\n' for line in lines if not line.endswith('  launchers/ab-claude')))
        with tarfile.open(short, 'w:gz', compresslevel=1) as tar:
            tar.add(release, arcname=release.name)
        directory = self.work / 'lacking-out'
        directory.mkdir()
        sums = self.sums([self.full, self.client, short], directory)
        with self.assertRaises(ValueError) as caught:
            pack.build(self.full, self.client, sums, directory / 'tarballs', darwin=[short])
        self.assertIn('differs from the Linux client in files: launchers/ab-claude', str(caught.exception))
        # an archive SHA256SUMS does not list
        directory = self.work / 'nosums-out'
        directory.mkdir()
        sums = self.sums([self.full, self.client], directory)
        with self.assertRaises(ValueError) as caught:
            pack.build(self.full, self.client, sums, directory / 'tarballs', darwin=[self.mac])
        self.assertIn('does not match SHA256SUMS', str(caught.exception))
        # two archives for one CPU
        twin = self.work / 'twin'
        twin.mkdir()
        duplicate = shutil.copy2(self.mac, twin / self.mac.name)
        sums = self.sums([self.full, self.client, self.mac], twin)
        with self.assertRaises(ValueError):
            pack.build(self.full, self.client, sums, twin / 'tarballs', darwin=[self.mac, Path(duplicate)])

    def refused(self, label, archive):
        directory = self.work / (label + '-out')
        directory.mkdir()
        sums = self.sums([self.full, self.client, archive], directory)
        with self.assertRaises(ValueError) as caught:
            pack.build(self.full, self.client, sums, directory / 'tarballs', darwin=[archive])
        return str(caught.exception)

    def test_a_macos_wheel_tree_may_differ_and_only_it(self):
        # the shared build already packed archives whose psycopg_binary tree differs from Linux's
        meta, files = self.package(self.tarballs, f"{self.names['client']}-darwin-arm64")
        self.assertTrue(any(f.endswith('/psycopg_binary/_psycopg.cpython-312-darwin.so') for f in files), 'the macOS wheel tree was not packed')
        self.assertFalse(any('psycopg_binary.libs/' in f for f in files), 'the Linux wheel libraries leaked into the macOS package')
        # a differing file beside the wheel tree, in the same lib directory, is still refused
        (self.work / 'beside').mkdir()
        beside = darwin_archive(self.client, self.version, self.work / 'beside',
                                change=lambda root: rewrite(root, add={'agents/db/support/lib/psycopg_extra/__init__.py': ''}))
        self.assertIn('differs from the Linux client in files: agents/db/support/lib/psycopg_extra/__init__.py', self.refused('beside', beside))

    def test_a_macos_archive_without_its_wheel_tree_is_refused(self):
        (self.work / 'nowheel').mkdir()
        bare = darwin_archive(self.client, self.version, self.work / 'nowheel', wheel={})
        self.assertIn('carries no macOS psycopg_binary wheel tree', self.refused('nowheel', bare))
        # the Linux tree under a darwin name is not a macOS tree either
        (self.work / 'linuxwheel').mkdir()
        linux = darwin_archive(self.client, self.version, self.work / 'linuxwheel', wheel={
            'agents/db/support/lib/psycopg_binary/_psycopg.cpython-312-x86_64-linux-gnu.so': 'elf stand-in'})
        self.assertIn('carries no macOS psycopg_binary wheel tree', self.refused('linuxwheel', linux))


if __name__ == '__main__':
    unittest.main(verbosity=2)
