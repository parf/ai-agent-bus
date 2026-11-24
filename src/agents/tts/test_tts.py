import base64
import importlib.util
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import time
import unittest
import urllib.parse

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE.parent / 'shared'))
import deepgram_fake as fake

spec = importlib.util.spec_from_file_location('tts', HERE / 'tts.py')
tts = importlib.util.module_from_spec(spec)
spec.loader.exec_module(tts)
AUDIO = b'ID3fixture-audio'


class Tts(unittest.TestCase):
    def setUp(self):
        self.server = fake.start(self, tts, AUDIO, 'audio/mpeg')

    def sent(self):
        path, auth, content_type, payload = self.server.requests[-1]
        url = urllib.parse.urlsplit(path)
        return url.path, dict(urllib.parse.parse_qsl(url.query)), auth, content_type, json.loads(payload)

    def test_text_becomes_base64_audio_with_the_key_in_a_token_header(self):
        for body in ['Hello there', 'speak Hello there', json.dumps({'method': 'speak', 'text': 'Hello there'})]:
            answer, log = fake.call(tts, body)
            reply = json.loads(answer)
            self.assertEqual(base64.b64decode(reply['audio_base64']), AUDIO)
            self.assertEqual((reply['content_type'], reply['bytes'], reply['characters']), ('audio/mpeg', len(AUDIO), 11))
            path, query, auth, content_type, payload = self.sent()
            self.assertEqual((path, query, auth, content_type, payload),
                             ('/v1/speak', {'model': 'aura-2-thalia-en', 'encoding': 'mp3'}, 'Token ' + fake.KEY,
                              'application/json', {'text': 'Hello there'}))
            self.assertNotIn('Hello', log)
            self.assertEqual(set(json.loads(log)), {'model', 'characters', 'request_bytes', 'answer_bytes', 'status'})

    def test_model_and_encoding_from_the_call_or_configuration(self):
        fake.call(tts, json.dumps({'method': 'speak', 'text': 'hi', 'model': 'aura-2-orion-en', 'encoding': 'wav'}))
        self.assertEqual(self.sent()[1], {'model': 'aura-2-orion-en', 'encoding': 'linear16', 'container': 'wav'})
        answer, _ = fake.call(tts, 'hi', {'model': 'aura-2-luna-en', 'encoding': 'opus'})
        self.assertEqual(self.sent()[1], {'model': 'aura-2-luna-en', 'encoding': 'opus', 'container': 'ogg'})
        self.assertEqual(json.loads(answer)['content_type'], 'audio/ogg')

    def test_bad_requests_are_refused_before_any_post(self):
        for body, config, reason in [
            ('', None, 'speak needs text'),
            ('x' * 2001, None, 'at most 2000'),
            (json.dumps({'method': 'speak', 'text': 'hi', 'model': 'Bad Model'}), None, 'voice ID'),
            (json.dumps({'method': 'speak', 'text': 'hi', 'encoding': 'mulaw'}), None, 'encoding is one of'),
            (json.dumps({'method': 'speak', 'text': 'hi', 'voice': 'x'}), None, 'expected'),
            ('hi', {'token': 'x'}, 'Configuration accepts only'),
        ]:
            answer, _ = fake.call(tts, body, config)
            self.assertIn(reason, answer)
            self.assertTrue(answer.startswith('error: '), answer)
        self.assertEqual(self.server.requests, [])

    def test_provider_refusal_gives_its_reason_without_the_key(self):
        self.server.status = 400
        self.server.payload = json.dumps({'err_code': 'BAD', 'err_msg': 'bad voice ' + fake.KEY}).encode()
        answer, log = fake.call(tts, 'hi')
        self.assertEqual(answer, 'error: 400 bad voice ***')
        self.assertNotIn(fake.KEY, answer + log)
        self.server.status, self.server.payload = 401, b'Invalid credentials.'
        self.assertEqual(fake.call(tts, 'hi')[0], 'error: 401 Invalid credentials.')

    def test_audio_over_the_reply_limit_is_refused(self):
        self.server.payload = b'x' * (tts.MAX_AUDIO + 1)
        self.assertIn('send shorter text', fake.call(tts, 'hi')[0])
        self.server.payload = b'x' * tts.MAX_AUDIO
        reply = json.loads(fake.call(tts, 'hi')[0])
        self.assertLessEqual(len(json.dumps(reply)), 1 << 20)

    def test_one_post_no_redirect_and_the_deadline_holds(self):
        self.server.status = 302
        self.assertTrue(fake.call(tts, 'hi')[0].startswith('error: 302 '))
        self.assertEqual(len(self.server.requests), 1)
        self.server.delay = .3
        start = time.monotonic()
        self.assertEqual(fake.call(tts, 'hi', deadline=fake.soon(.2))[0], 'error: provider request timed out')
        self.assertLess(time.monotonic() - start, .5)

    def test_package_answers_help_and_refuses_without_a_key(self):
        with tempfile.TemporaryDirectory() as directory:
            package = Path(directory) / 'tts'
            subprocess.run([str(HERE / 'package.sh'), str(package)], check=True, capture_output=True)
            env = {'PATH': os.environ['PATH']}
            for ask in ['help', 'help-json', 'help-config', 'help-secret']:
                result = subprocess.run([str(package / 'tts.py')], text=True, capture_output=True, cwd=directory,
                                        env={**env, 'AGENT_BUS_ASK': ask}, timeout=5)
                self.assertEqual(result.returncode, 0, result.stderr)
                if ask == 'help-json':
                    self.assertEqual(set(json.loads(result.stdout)['methods']), {'speak'})
                if ask == 'help-secret':
                    self.assertIn('DEEPGRAM_API_KEY', result.stdout)
            result = subprocess.run([str(package / 'tts.py')], input='{}', text=True, capture_output=True,
                                    cwd=directory, env=env, timeout=5)
            self.assertEqual(result.returncode, 78)
            self.assertIn('DEEPGRAM_API_KEY is not set', result.stdout)
        self.assertEqual(self.server.requests, [])


if __name__ == '__main__':
    unittest.main()
