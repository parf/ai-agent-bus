"""J223: the private unit controller (fixture-unit.py) treats a unit process
that exits between its pidfile read and its /proc read, or before its signal,
as stopped, never as an error."""
import os
from pathlib import Path
import runpy
import shutil
import sys
import tempfile
import unittest
from unittest import mock

FIXTURE = str(Path(__file__).with_name('fixture-unit.py'))


class GoneBetweenReads(unittest.TestCase):
    def setUp(self):
        self.root = Path(tempfile.mkdtemp(prefix='fixture-unit-'))
        self.addCleanup(shutil.rmtree, self.root)
        (self.root / 'u.pid').write_text('424242')
        self.read_text = Path.read_text

    def run_fixture(self, verb):
        with mock.patch.dict(os.environ, {'B2_UNIT_ROOT': str(self.root)}), \
                mock.patch.object(sys, 'argv', ['fixture-unit.py', verb, 'u']):
            try:
                runpy.run_path(FIXTURE, run_name='fixture_unit')
            except SystemExit as exit:
                return exit.code
        return 0

    def stat_then_gone(self, states):
        """/proc/<pid>/stat reads give these states, then the process is gone."""
        left = list(states)

        def read(path, *args, **kwargs):
            if str(path).startswith('/proc/'):
                if left:
                    return '424242 (unit) ' + left.pop(0) + ' 1'
                raise ProcessLookupError(3, 'No such process')
            return self.read_text(path, *args, **kwargs)
        return read

    def test_is_active_when_the_process_exits_at_its_stat_read(self):
        with mock.patch.object(Path, 'read_text', self.stat_then_gone([])):
            self.assertEqual(self.run_fixture('is-active'), 3)

    def test_disable_when_the_process_exits_before_its_signal(self):
        def kill(pid, sig):
            raise ProcessLookupError(3, 'No such process')
        with mock.patch.object(Path, 'read_text', self.stat_then_gone(['S'])), \
                mock.patch.object(os, 'kill', kill):
            self.assertEqual(self.run_fixture('disable'), 0)
        self.assertFalse((self.root / 'u.pid').exists())

    def test_disable_when_the_process_exits_during_the_wait(self):
        with mock.patch.object(Path, 'read_text', self.stat_then_gone(['S'])), \
                mock.patch.object(os, 'kill', lambda pid, sig: None):
            self.assertEqual(self.run_fixture('disable'), 0)
        self.assertFalse((self.root / 'u.pid').exists())


if __name__ == '__main__':
    unittest.main()
