"""Focused tests of the release archive checks, with no build or npm subprocess."""
from contextlib import redirect_stdout
import hashlib
import io
from pathlib import Path
import tarfile
import tempfile
import unittest
from unittest.mock import patch

import pack


SCRATCH = Path(__file__).resolve().parents[2] / 'tmp'
VERSION = '1.2.3'
DB = 'agents/db/support/lib'
EXTENSION = f'{DB}/psycopg_binary/_psycopg.cpython-312-darwin.so'
WHEEL = f'{DB}/psycopg_binary-1.0.dist-info/WHEEL'
LINUX_LIBS = f'{DB}/psycopg_binary.libs'
SHARED = {
    'internal/version/VERSION': VERSION,
    'LICENSE.md': 'license',
    'licenses/NOTICE.md': 'notices',
}


def archive(directory, name, files, *, member_names=None, dirs=()):
    files = {path: text.encode() for path, text in files.items()}
    manifest = ''.join(f'{hashlib.sha256(data).hexdigest()}  {path}\n' for path, data in files.items())
    files['MANIFEST.sha256'] = manifest.encode()
    target = directory / (name + '.tar.gz')
    with tarfile.open(target, 'w:gz') as tar:
        for path, data in files.items():
            member = tarfile.TarInfo(name + '/' + (member_names or {}).get(path, path))
            member.size = len(data)
            tar.addfile(member, io.BytesIO(data))
        for path in dirs:
            member = tarfile.TarInfo(name + '/' + path)
            member.type = tarfile.DIRTYPE
            tar.addfile(member)
    return target


class ReleaseArchiveChecks(unittest.TestCase):
    def setUp(self):
        SCRATCH.mkdir(exist_ok=True)
        scratch = tempfile.TemporaryDirectory(prefix='npm-pack-checks-', dir=SCRATCH)
        self.addCleanup(scratch.cleanup)
        self.root = Path(scratch.name)
        linux = {**SHARED, f'{LINUX_LIBS}/libpq.so': 'Linux library stand-in'}
        self.full = archive(self.root, f'agent-bus-{VERSION}-linux-x86_64', linux)
        self.client = archive(self.root, f'agent-bus-client-{VERSION}-linux-x86_64', linux)

    def mac(self, arch='aarch64', cpu='arm64', *, additions=None, member_names=None, dirs=()):
        files = {**SHARED, f'{DB}/psycopg_binary/__init__.py': '', EXTENSION: 'macOS extension stand-in',
                 WHEEL: f'Wheel-Version: 1.0\nTag: cp312-cp312-macosx_11_0_{cpu}\n'}
        files.update(additions or {})
        return archive(self.root, f'agent-bus-client-{VERSION}-darwin-{arch}', files,
                       member_names=member_names, dirs=dirs)

    def build(self, *mac):
        sums = self.root / 'SHA256SUMS'
        sums.write_text(''.join(f'{pack.digest(path)}  {path.name}\n' for path in (self.full, self.client, *mac)))
        # The archives, manifests, wheel checks and staging are real. Nothing is published or installed.
        with patch('pack.subprocess.run') as npm, redirect_stdout(None):
            npm.return_value.stdout = '[{"filename":"fixture.tgz"}]'
            pack.build(self.full, self.client, sums, self.root / 'output', darwin=mac)
        return npm.call_count

    def test_native_and_universal_wheels_match_the_archive(self):
        mac = self.mac(additions={WHEEL: 'Tag: cp312-cp312-macosx_11_0_arm64.macosx_11_0_universal2\n'})
        self.assertEqual(self.build(mac), 5)

    def test_an_archive_for_intel_macs_is_refused(self):
        with self.assertRaisesRegex(ValueError, 'for Apple silicon.*-darwin-x86_64'):
            self.build(self.mac(), self.mac('x86_64', 'x86_64'))

    def test_a_wrong_cpu_in_any_wheel_tag_is_refused(self):
        mac = self.mac(additions={
            f'{DB}/psycopg_binary-2.0.dist-info/WHEEL':
                'Tag: cp312-cp312-macosx_11_0_arm64\nTag: cp313-cp313-macosx_11_0_x86_64\n',
        })
        with self.assertRaisesRegex(ValueError, '2.0.dist-info/WHEEL.*x86_64.*macOS arm64 archive'):
            self.build(mac)

    def test_missing_wheel_metadata_is_refused(self):
        mac = self.mac(additions={WHEEL: 'Wheel-Version: 1.0\n'})
        with self.assertRaisesRegex(ValueError, 'WHEEL has no wheel tags'):
            self.build(mac)

    def test_macos_refuses_linux_wheel_libraries(self):
        for libs in ({'additions': {f'{LINUX_LIBS}/libpq.so': 'Linux library stand-in'}},
                     {'dirs': (LINUX_LIBS,)}):
            with self.subTest(libs=libs):
                mac = self.mac(**libs)
                with self.assertRaisesRegex(ValueError, r'macOS arm64 archive carries Linux psycopg_binary\.libs'):
                    self.build(mac)

    def test_exempt_wheel_member_refuses_a_parent_component(self):
        mac = self.mac(member_names={EXTENSION: EXTENSION.replace('/_psycopg', '/../psycopg_binary/_psycopg')})
        with self.assertRaisesRegex(ValueError, r'parent component: .*psycopg_binary/\.\./psycopg_binary/'):
            self.build(mac)


if __name__ == '__main__':
    unittest.main()
