"""The db package vendors its drivers from pinned wheels, not from the host's site-packages (J67)."""
import hashlib
import os
import subprocess
import tempfile
import unittest
import zipfile
from pathlib import Path

HERE = Path(__file__).resolve().parent
NAMES = {'pymysql': 'pymysql', 'psycopg': 'psycopg', 'psycopg-binary': 'psycopg_binary'}


def wheel(directory, dist, marker):
    module = NAMES[dist]
    path = directory / f'{module}-1.0-py3-none-any.whl'
    info = f'{module}-1.0.dist-info'
    with zipfile.ZipFile(path, 'w') as z:
        z.writestr(f'{module}/__init__.py', f'MARK = {marker!r}\n')
        z.writestr(f'{info}/METADATA', f'Metadata-Version: 2.1\nName: {dist}\nVersion: 1.0\n')
        z.writestr(f'{info}/WHEEL', 'Wheel-Version: 1.0\nGenerator: test\nRoot-Is-Purelib: true\nTag: py3-none-any\n')
        z.writestr(f'{info}/licenses/LICENSE', f'licence of {dist}\n')
        z.writestr(f'{info}/RECORD', '')
    return path


class Package(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self.tmp.cleanup)
        self.root = Path(self.tmp.name)
        self.wheels = self.root / 'wheels'
        self.wheels.mkdir()
        self.pins = []
        for dist in NAMES:
            w = wheel(self.wheels, dist, 'wheel')
            self.pins.append((dist, hashlib.sha256(w.read_bytes()).hexdigest()))
        # A host whose pymysql metadata has no RECORD (dist.files is None) and whose psycopg has none at all.
        self.host = self.root / 'host'
        (self.host / 'pymysql-9.9.dist-info').mkdir(parents=True)
        (self.host / 'pymysql-9.9.dist-info/METADATA').write_text('Metadata-Version: 2.1\nName: pymysql\nVersion: 9.9\n')
        (self.host / 'pymysql').mkdir()
        (self.host / 'pymysql/__init__.py').write_text("MARK = 'host'\n")

    def requirements(self, wrong=None):
        path = self.root / 'requirements.txt'
        path.write_text(''.join(f'{d}==1.0 --hash=sha256:{wrong or h}\n' for d, h in self.pins))
        return path

    def build(self, requirements):
        dest = self.root / 'out' / 'db'
        env = {**os.environ, 'HOME': str(self.root), 'PYTHONPATH': str(self.host), 'AB_DB_WHEELS': str(self.wheels),
               'AB_DB_REQUIREMENTS': str(requirements), 'PIP_CONFIG_FILE': os.devnull}
        run = subprocess.run(['sh', str(HERE / 'package.sh'), str(dest)], env=env, capture_output=True, text=True, timeout=120)
        return run, dest

    def test_drivers_come_from_the_pinned_wheels_and_not_from_the_host(self):
        run, dest = self.build(self.requirements())
        self.assertEqual(run.returncode, 0, run.stdout + run.stderr)
        lib = dest / 'support/lib'
        for module in NAMES.values():
            self.assertEqual((lib / module / '__init__.py').read_text(), "MARK = 'wheel'\n", module)
            self.assertTrue((lib / f'{module}-1.0.dist-info/licenses/LICENSE').is_file(), module)
        self.assertFalse(any(lib.rglob('RECORD')) or any(lib.rglob('INSTALLER')) or any(lib.rglob('*.pyc')) or any(lib.rglob('__pycache__')))

    def test_a_wheel_that_does_not_match_its_pin_is_refused_and_nothing_is_installed(self):
        run, dest = self.build(self.requirements(wrong='0' * 64))
        self.assertNotEqual(run.returncode, 0, run.stdout + run.stderr)
        self.assertFalse(dest.exists(), 'a refused build left a package behind')

    def abi_wheels(self, differ=None):
        """psycopg-binary as the archives get it: one wheel per CPython 3.10..3.14 for linux x86_64."""
        for path in self.wheels.glob('psycopg_binary-*'):
            path.unlink()
        pins = [(d, h) for d, h in self.pins if d != 'psycopg-binary']
        for minor in range(10, 15):
            path = self.wheels / f'psycopg_binary-1.0-cp3{minor}-cp3{minor}-manylinux_2_17_x86_64.whl'
            info = 'psycopg_binary-1.0.dist-info'
            with zipfile.ZipFile(path, 'w') as z:
                z.writestr('psycopg_binary/__init__.py', "MARK = 'wheel'\n" if minor != differ else "MARK = 'other'\n")
                z.writestr(f'psycopg_binary/_psycopg.cpython-3{minor}-x86_64-linux-gnu.so', f'abi {minor}\n')
                z.writestr('psycopg_binary/_psycopg.c', f'generated for {minor}\n')
                z.writestr('psycopg_binary.libs/libpq-0123.so.5', 'shared libpq\n')
                z.writestr(f'{info}/METADATA', 'Metadata-Version: 2.1\nName: psycopg-binary\nVersion: 1.0\n')
                z.writestr(f'{info}/WHEEL', f'Wheel-Version: 1.0\nRoot-Is-Purelib: false\nTag: cp3{minor}-cp3{minor}-manylinux_2_17_x86_64\n')
                z.writestr(f'{info}/licenses/LICENSE', 'licence of psycopg-binary\n')
                z.writestr(f'{info}/RECORD', '')
            pins.append(('psycopg-binary', hashlib.sha256(path.read_bytes()).hexdigest()))
        path = self.root / 'requirements.txt'
        lines = {}
        for d, h in pins:
            lines.setdefault(d, []).append(h)
        path.write_text(''.join(f'{d}==1.0 ' + ' '.join(f'--hash=sha256:{h}' for h in hs) + '\n' for d, hs in lines.items()))
        return path

    def build_for(self, requirements, goos='linux', goarch='amd64'):
        os.environ['GOOS'], os.environ['GOARCH'] = goos, goarch
        try:
            return self.build(requirements)
        finally:
            del os.environ['GOOS'], os.environ['GOARCH']

    def test_every_python_abi_lands_side_by_side_with_one_libpq(self):
        run, dest = self.build_for(self.abi_wheels())
        self.assertEqual(run.returncode, 0, run.stdout + run.stderr)
        lib = dest / 'support/lib/psycopg_binary'
        self.assertEqual(sorted(p.name for p in lib.glob('_psycopg.cpython-*.so')),
                         [f'_psycopg.cpython-3{m}-x86_64-linux-gnu.so' for m in range(10, 15)])
        self.assertTrue((dest / 'support/lib/psycopg_binary.libs/libpq-0123.so.5').is_file())
        self.assertFalse((lib / '_psycopg.c').exists(), 'generated C sources are not shipped')
        self.assertFalse((dest / '.wheels').exists())

    def test_code_that_differs_between_abi_wheels_is_refused(self):
        run, dest = self.build_for(self.abi_wheels(differ=12))
        self.assertNotEqual(run.returncode, 0, run.stdout + run.stderr)
        self.assertIn('psycopg_binary/__init__.py differs between wheels', run.stderr)
        self.assertFalse(dest.exists(), 'a refused build left a package behind')

    def test_a_missing_abi_wheel_is_named(self):
        self.abi_wheels()
        (self.wheels / 'psycopg_binary-1.0-cp313-cp313-manylinux_2_17_x86_64.whl').unlink()
        run, dest = self.build_for(self.root / 'requirements.txt')
        self.assertNotEqual(run.returncode, 0)
        self.assertIn('lacks a pinned wheel for CPython 3.13 on linux/amd64', run.stderr)
        self.assertFalse(dest.exists())


if __name__ == '__main__':
    unittest.main()
