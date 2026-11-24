import importlib.util
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest
from unittest.mock import patch

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE.parent / 'shared'))
import deepgram_fake as fake

spec = importlib.util.spec_from_file_location('say', HERE / 'say.py')
say = importlib.util.module_from_spec(spec)
spec.loader.exec_module(say)
WAV = b'RIFFfixture-wav'


class Say(unittest.TestCase):
    """No sound: players and engines are stubs on a private PATH that record what they were asked."""

    def setUp(self):
        self.server = fake.start(self, say, WAV, 'audio/wav')
        directory = tempfile.TemporaryDirectory()
        self.addCleanup(directory.cleanup)
        self.bin, self.log = Path(directory.name) / 'bin', Path(directory.name) / 'ran.log'
        self.bin.mkdir()
        env = patch.dict(os.environ, {'PATH': str(self.bin), 'XDG_RUNTIME_DIR': directory.name,
                                      'AGENT_BUS_WORK': directory.name, 'STUB_LOG': str(self.log)})
        env.start()
        self.addCleanup(env.stop)

    def stub(self, name, rc=0, copy=False):
        # A player stub copies the file it was given, so a test can check the bytes that would have been heard.
        keep = '/bin/cp "$1" "$STUB_LOG.audio"; ' if copy else ''
        (self.bin / name).write_text(f'#!/bin/sh\necho "{name} $*" >>"$STUB_LOG"\n{keep}echo stub failure >&2\nexit {rc}\n')
        (self.bin / name).chmod(0o755)

    def ran(self):
        return self.log.read_text().splitlines() if self.log.exists() else []

    def test_with_the_key_a_deepgram_wav_is_played_by_the_first_player_found(self):
        self.stub('pw-play', copy=True)
        self.stub('paplay')
        answer, log = fake.call(say, 'Hello there', key=fake.KEY)
        reply = json.loads(answer)
        self.assertEqual((reply['spoken'], reply['engine'], reply['player'], reply['characters']), (True, 'deepgram', 'pw-play', 11))
        path, auth, _, payload = self.server.requests[-1]
        self.assertTrue(path.startswith('/v1/speak?'), path)
        self.assertIn('encoding=linear16', path)
        self.assertIn('container=wav', path)
        self.assertEqual((auth, json.loads(payload)), ('Token ' + fake.KEY, {'text': 'Hello there'}))
        self.assertEqual(len(self.ran()), 1)
        self.assertTrue(self.ran()[0].startswith('pw-play '))
        self.assertEqual(Path(str(self.log) + '.audio').read_bytes(), WAV)
        self.assertNotIn('Hello', log)

    def test_without_the_key_a_local_engine_speaks_and_deepgram_is_not_called(self):
        self.stub('espeak-ng')
        reply = json.loads(fake.call(say, 'say Hello there', key='')[0])
        self.assertEqual((reply['engine'], reply['player']), ('espeak-ng', 'espeak-ng'))
        self.assertEqual(self.ran(), ['espeak-ng Hello there'])
        self.stub('spd-say')
        fake.call(say, 'Hi', key='')
        self.assertEqual(self.ran()[-1], 'spd-say -w -- Hi')
        self.assertEqual(self.server.requests, [])

    def test_a_named_engine_is_used_even_with_the_key(self):
        self.stub('espeak-ng')
        self.stub('pw-play')
        fake.call(say, json.dumps({'method': 'say', 'text': 'Hi', 'engine': 'espeak-ng'}), key=fake.KEY)
        self.assertEqual(self.ran(), ['espeak-ng Hi'])
        self.assertEqual(self.server.requests, [])

    def test_missing_pieces_are_refused_by_name(self):
        self.assertIn('nothing can speak here', fake.call(say, 'Hi', key='')[0])
        self.assertIn('no audio player here', fake.call(say, 'Hi', key=fake.KEY)[0])
        self.assertIn('needs DEEPGRAM_API_KEY', fake.call(say, json.dumps({'method': 'say', 'text': 'Hi', 'engine': 'deepgram'}), key='')[0])
        self.assertIn('is not installed here', fake.call(say, json.dumps({'method': 'say', 'text': 'Hi', 'engine': 'spd-say'}), key='')[0])
        with patch.dict(os.environ, {'XDG_RUNTIME_DIR': ''}):
            self.assertIn('no desktop audio session', fake.call(say, 'Hi', key=fake.KEY)[0])
        self.assertEqual(self.server.requests, [])

    def test_a_failing_player_or_refusing_provider_is_an_error_answer(self):
        self.stub('pw-play', rc=3)
        self.assertEqual(fake.call(say, 'Hi', key=fake.KEY)[0], 'error: pw-play failed (3): stub failure')
        self.server.status, self.server.payload = 401, b'Invalid credentials.'
        self.assertEqual(fake.call(say, 'Hi', key=fake.KEY)[0], 'error: 401 Invalid credentials.')
        self.assertEqual(len(self.ran()), 1)

    def test_bad_requests_are_refused_before_anything_runs(self):
        self.stub('pw-play')
        self.stub('espeak-ng')
        for body, config, reason in [
            ('', None, 'say needs text'),
            ('x' * 2001, None, 'at most 2000'),
            (json.dumps({'method': 'say', 'text': 'hi', 'engine': 'festival'}), None, 'engine is'),
            (json.dumps({'method': 'say', 'text': 'hi', 'model': 'Bad Model'}), None, 'voice ID'),
            (json.dumps({'method': 'say', 'text': 'hi', 'volume': 3}), None, 'expected'),
            ('hi', {'player': 'x'}, 'Configuration accepts only'),
        ]:
            answer = fake.call(say, body, config, key=fake.KEY)[0]
            self.assertIn(reason, answer)
        self.assertEqual((self.ran(), self.server.requests), ([], []))

    def test_package_answers_help_without_a_key(self):
        with tempfile.TemporaryDirectory() as directory:
            package = Path(directory) / 'say'
            subprocess.run([str(HERE / 'package.sh'), str(package)], check=True, capture_output=True,
                           env={**os.environ, 'PATH': '/usr/bin:/bin'})
            result = subprocess.run([str(package / 'say.py')], text=True, capture_output=True, cwd=directory,
                                    env={'PATH': '/usr/bin:/bin', 'AGENT_BUS_ASK': 'help-json'}, timeout=5)
            self.assertEqual(set(json.loads(result.stdout)['methods']), {'say'})


if __name__ == '__main__':
    unittest.main()
