import base64
import importlib.util
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest
import urllib.parse

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE.parent / 'shared'))
import deepgram_fake as fake

spec = importlib.util.spec_from_file_location('transcribe', HERE / 'transcribe.py')
transcribe = importlib.util.module_from_spec(spec)
spec.loader.exec_module(transcribe)
RESULT = {'metadata': {'duration': 2.5}, 'results': {'channels': [{'detected_language': 'en', 'alternatives': [
    {'transcript': 'Your balance is $1,200', 'confidence': 0.99,
     'paragraphs': {'transcript': '\nSpeaker 0: Your balance is $1,200\n'}}]}]}}
URL = 'https://example.org/call.mp3'


class Transcribe(unittest.TestCase):
    def setUp(self):
        self.server = fake.start(self, transcribe, json.dumps(RESULT).encode(), 'application/json')

    def sent(self):
        path, auth, content_type, payload = self.server.requests[-1]
        url = urllib.parse.urlsplit(path)
        return url.path, dict(urllib.parse.parse_qsl(url.query)), auth, content_type, payload

    def test_a_link_is_fetched_by_deepgram_and_the_answer_is_the_transcript(self):
        for body in [URL, 'transcribe ' + URL, json.dumps({'method': 'transcribe', 'url': URL})]:
            answer, log = fake.call(transcribe, body)
            self.assertEqual(json.loads(answer), {'transcript': 'Your balance is $1,200', 'confidence': 0.99,
                                                  'duration': 2.5, 'model': 'nova-3', 'language': 'en'})
            path, query, auth, content_type, payload = self.sent()
            self.assertEqual((path, auth, content_type, json.loads(payload)),
                             ('/v1/listen', 'Token ' + fake.KEY, 'application/json', {'url': URL}))
            self.assertEqual(query, {'model': 'nova-3', 'smart_format': 'true', 'detect_language': 'true'})
            self.assertNotIn('balance', log)

    def test_audio_bytes_are_sent_as_is_with_their_type(self):
        audio = b'\x00\x01fixture-audio'
        fake.call(transcribe, json.dumps({'method': 'transcribe', 'audio_base64': base64.b64encode(audio).decode(),
                                          'content_type': 'audio/wav', 'language': 'en-US'}))
        _, query, _, content_type, payload = self.sent()
        self.assertEqual((content_type, payload, query.get('language'), 'detect_language' in query),
                         ('audio/wav', audio, 'en-US', False))

    def test_diarize_adds_speaker_paragraphs(self):
        answer, _ = fake.call(transcribe, json.dumps({'method': 'transcribe', 'url': URL, 'diarize': True}))
        self.assertEqual(json.loads(answer)['paragraphs'], 'Speaker 0: Your balance is $1,200')
        self.assertEqual((self.sent()[1]['diarize'], self.sent()[1]['paragraphs']), ('true', 'true'))

    def test_configuration_sets_model_and_language(self):
        fake.call(transcribe, URL, {'model': 'nova-2', 'language': 'multi'})
        self.assertEqual(self.sent()[1], {'model': 'nova-2', 'smart_format': 'true', 'language': 'multi'})

    def test_bad_requests_are_refused_before_any_post(self):
        for body, config, reason in [
            ('http://example.org/a.mp3', None, 'https://'),
            ('file:///etc/passwd', None, 'https://'),
            (json.dumps({'method': 'transcribe', 'url': URL, 'audio_base64': 'AA=='}), None, 'exactly one of'),
            (json.dumps({'method': 'transcribe'}), None, 'exactly one of'),
            (json.dumps({'method': 'transcribe', 'audio_base64': 'not base64!'}), None, 'not base64'),
            (json.dumps({'method': 'transcribe', 'audio_base64': ''}), None, 'empty'),
            (json.dumps({'method': 'transcribe', 'audio_base64': 'AA==', 'content_type': 'text/html'}), None, 'content_type'),
            (json.dumps({'method': 'transcribe', 'url': URL, 'language': 'english please'}), None, 'language'),
            (json.dumps({'method': 'transcribe', 'url': URL, 'diarize': 'yes'}), None, 'diarize'),
            (json.dumps({'method': 'transcribe', 'url': URL, 'callback': 'https://x'}), None, 'expected'),
            (URL, {'key': 'x'}, 'Configuration accepts only'),
        ]:
            answer, _ = fake.call(transcribe, body, config)
            self.assertIn(reason, answer)
            self.assertTrue(answer.startswith('error: '), answer)
        self.assertEqual(self.server.requests, [])

    def test_provider_refusal_gives_its_reason_without_the_key(self):
        self.server.status = 400
        self.server.payload = json.dumps({'err_code': 'Bad Request', 'err_msg': 'could not fetch ' + fake.KEY}).encode()
        answer, log = fake.call(transcribe, URL)
        self.assertEqual(answer, 'error: 400 could not fetch ***')
        self.assertNotIn(fake.KEY, answer + log)
        self.server.status, self.server.payload = 200, b'{"results":{}}'
        self.assertEqual(fake.call(transcribe, URL)[0], 'error: invalid provider response')

    def test_package_answers_help_and_refuses_without_a_key(self):
        with tempfile.TemporaryDirectory() as directory:
            package = Path(directory) / 'transcribe'
            subprocess.run([str(HERE / 'package.sh'), str(package)], check=True, capture_output=True)
            env = {'PATH': os.environ['PATH']}
            result = subprocess.run([str(package / 'transcribe.py')], text=True, capture_output=True, cwd=directory,
                                    env={**env, 'AGENT_BUS_ASK': 'help-json'}, timeout=5)
            self.assertEqual(set(json.loads(result.stdout)['methods']), {'transcribe'})
            result = subprocess.run([str(package / 'transcribe.py')], input='{}', text=True, capture_output=True,
                                    cwd=directory, env=env, timeout=5)
            self.assertEqual(result.returncode, 78)
            self.assertIn('DEEPGRAM_API_KEY is not set', result.stdout)
        self.assertEqual(self.server.requests, [])


if __name__ == '__main__':
    unittest.main()
