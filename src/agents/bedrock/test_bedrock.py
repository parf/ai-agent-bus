"""#bedrock against a loopback fixture of the Bedrock APIs: no test calls AWS."""
import contextlib
import http.server
import importlib.util
import io
import json
import os
from pathlib import Path
import re
import signal
import socket
import subprocess
import sys
import tempfile
import threading
import time
import unittest
from unittest.mock import patch

HERE = Path(__file__).resolve().parent
spec = importlib.util.spec_from_file_location('bedrock', HERE / 'bedrock.py')
proxy = importlib.util.module_from_spec(spec)
spec.loader.exec_module(proxy)
import sigv4
from agent_bus.errors import Refusal
from agent_bus.message import Message, Secret

# Canaries: any of them in an answer or a log line is a leak.
ACCESS = 'AKIAFIXTURECANARY0001'
SECRET = 'fixture/secret+canary/0123456789abcdefGHIJ'
TOKEN = 'fixture-session-token-canary-QQQQ'
ENV = {'AWS_ACCESS_KEY_ID': ACCESS, 'AWS_SECRET_ACCESS_KEY': SECRET}
MODEL = 'openai.gpt-oss-120b-1:0'

# AWS's published SigV4 signing test suite, its session-token case (awslabs/aws-c-auth tests/aws-signing-test-suite/v4), read 2026-12-09.
SUITE = dict(access_key='AKIDEXAMPLE', secret_key='wJalrXUtnFEMI/K7MDENG+bPxRfiCYEXAMPLEKEY', region='us-east-1',
             service='service', amz_date='20150830T123600Z')
EMPTY = 'e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855'


class Provider(http.server.BaseHTTPRequestHandler):
    """Bedrock as its API reference describes it: Converse on bedrock-runtime, the catalogue on bedrock, AWS-style
    JSON errors. It records each request and can echo the credentials back, as a careless provider might."""

    def log_message(self, *_):
        pass

    def answer(self, status, value):
        raw = json.dumps(value).encode()
        self.send_response(status)
        self.send_header('Content-Length', str(len(raw)))
        self.send_header('Content-Type', 'application/json')
        self.end_headers()
        self.wfile.write(raw)

    def seen(self, body=b''):
        self.server.requests.append({'verb': self.command, 'path': self.path, 'headers': dict(self.headers), 'body': body})
        return self.server.requests[-1]

    def do_GET(self):
        self.seen()
        if self.server.status != 200:
            return self.answer(self.server.status, {'message': self.server.error})
        if self.path.startswith('/foundation-models?'):
            return self.answer(200, {'modelSummaries': [
                {'modelId': MODEL, 'modelName': 'gpt-oss-120b', 'providerName': 'OpenAI', 'inputModalities': ['TEXT'],
                 'outputModalities': ['TEXT'], 'inferenceTypesSupported': ['ON_DEMAND']},
                {'modelId': 'anthropic.claude-haiku-4-5-20251001-v1:0', 'modelName': 'Claude Haiku 4.5', 'providerName': 'Anthropic',
                 'inputModalities': ['TEXT', 'IMAGE'], 'outputModalities': ['TEXT'], 'inferenceTypesSupported': ['INFERENCE_PROFILE']},
                {'modelId': 'amazon.nova\x1b-x', 'modelName': 'Nova', 'providerName': 'Amazon', 'inputModalities': ['TEXT'],
                 'outputModalities': ['TEXT'], 'inferenceTypesSupported': ['ON_DEMAND']}]})
        if self.path.startswith('/foundation-models/'):
            return self.answer(200, {'modelDetails': {'modelId': MODEL, 'providerName': 'OpenAI', 'inputModalities': ['TEXT']}})
        self.answer(404, {'message': 'no such path'})

    def do_POST(self):
        request = self.seen(self.rfile.read(int(self.headers['Content-Length'])))
        if self.server.status != 200:
            return self.answer(self.server.status, {'message': self.server.error})
        sent = json.loads(request['body'])
        self.answer(200, {'output': {'message': {'role': 'assistant', 'content': [
            {'reasoningContent': {'reasoningText': {'text': 'thinking it over'}}},
            {'text': 'Hello from ' + self.path.split('/')[2]}]}},
            'stopReason': 'end_turn', 'usage': {'inputTokens': 1000, 'outputTokens': 2000, 'totalTokens': 3000},
            'metrics': {'latencyMs': 10}, 'echo': sent})


class OwnBus:
    """#bedrock's own side of the bus, as the client answers it: its Secret, its inbox, and what it sent back."""
    name = '#bedrock@t'

    def __init__(self, secret=None, queue=()):
        self.stored, self.queue, self.sent = secret, list(queue), []

    def __enter__(self):
        return self

    def __exit__(self, *_):
        return False

    @property
    def secret(self):
        if isinstance(self.stored, Exception):
            raise self.stored
        if self.stored is None:
            raise Refusal(404, 'no secret')
        return Secret(self.stored)

    def consume(self, *, wait, share):
        assert share
        if not self.queue:
            # The inbox is drained: stop as the runner stops a kept process.
            os.kill(os.getpid(), signal.SIGTERM)
            return None
        return Message.received(self.queue.pop(0), self)

    def reply(self, message, body):
        self.sent.append((message.id, body))

    def done(self, message):
        self.sent.append((message.id, None))


class Bedrock(unittest.TestCase):
    def setUp(self):
        self.server = http.server.ThreadingHTTPServer(('127.0.0.1', 0), Provider)
        self.server.requests, self.server.status, self.server.error = [], 200, ''
        create_connection = socket.create_connection

        def local_only(address, *args, **kwargs):
            if address[0] != '127.0.0.1':
                raise AssertionError('non-loopback test connection refused')
            return create_connection(address, *args, **kwargs)
        for guard in (patch('socket.create_connection', local_only),
                      patch.object(proxy, 'ENDPOINT', f'http://127.0.0.1:{self.server.server_port}'),
                      patch.object(proxy, 'NOW', lambda: time.struct_time((2026, 12, 9, 12, 0, 0, 2, 343, 0)))):
            guard.start()
            self.addCleanup(guard.stop)
        thread = threading.Thread(target=self.server.serve_forever, kwargs={'poll_interval': .01}, daemon=True)
        thread.start()
        self.addCleanup(self.server.server_close)
        self.addCleanup(thread.join)
        self.addCleanup(self.server.shutdown)
        self.log = io.StringIO()
        self.config = {}

    def call(self, body, env=ENV, config=None):
        with contextlib.redirect_stderr(self.log):
            output, code = proxy.answer({'from': '#alice@t', 'body': body}, self.config if config is None else config,
                                        proxy.Credentials(env))
        self.assertNoLeak(output)
        return output, code

    def kept(self, bus, env=None):
        """main() as the runner starts a kept process, with only env in its environment: (exit code, stderr)."""
        handlers = {n: signal.getsignal(n) for n in (signal.SIGTERM, signal.SIGINT, signal.SIGHUP)}
        self.addCleanup(lambda: [signal.signal(n, h) for n, h in handlers.items()])
        with patch.object(proxy, 'Bus', lambda timeout: bus), patch.dict(os.environ, env or {}, clear=True), \
                contextlib.redirect_stderr(self.log):
            code = proxy.main()
        self.assertNoLeak('')
        return code, self.log.getvalue()

    def assertNoLeak(self, text):
        for canary in (ACCESS, SECRET, TOKEN):
            self.assertNotIn(canary, text)
            self.assertNotIn(canary, self.log.getvalue())

    # --- signing -----------------------------------------------------------------------------------------------

    def test_the_signer_matches_awss_published_vector(self):
        cases = [
            ('get-vanilla-with-session-token', 'GET',
             {'host': 'example.amazonaws.com', 'x-amz-date': '20150830T123600Z',
              'x-amz-security-token': '6e86291e8372ff2a2260956d9b8aae1d763fbf315fa00fa31553b73ebf194267'}, EMPTY,
             '07ec1639c89043aa0e3e2de82b96708f198cceab042d4a97044c66dd9f74e7f8'),
        ]
        for name, verb, headers, payload_hash, signature in cases:
            value = sigv4.authorization(verb, '/', '', headers, payload_hash, **SUITE)
            self.assertTrue(value.endswith('Signature=' + signature), name)
            self.assertIn('Credential=AKIDEXAMPLE/20150830/us-east-1/service/aws4_request', value)

    def test_a_model_ids_colon_is_signed_encoded_twice_as_aws_does_for_bedrock(self):
        request, _ = sigv4.canonical_request('POST', '/model/openai.gpt-oss-120b-1%3A0/converse', '',
                                             {'host': 'h', 'x-amz-date': '20261209T120000Z'}, EMPTY)
        self.assertEqual(request.split('\n')[1], '/model/openai.gpt-oss-120b-1%253A0/converse')
        self.assertEqual(sigv4.canonical_query('byOutputModality=TEXT&a=b c'), 'a=b%20c&byOutputModality=TEXT')

    # --- ask ---------------------------------------------------------------------------------------------------

    def test_text_is_one_user_message_and_answers_text_and_tokens(self):
        output, code = self.call('ask Say hi')
        self.assertEqual(code, 0)
        self.assertEqual(output, f'Hello from {MODEL.replace(":", "%3A")}\n\n[tokens 1000 in, 2000 out]')
        sent = self.server.requests[-1]
        self.assertEqual((sent['verb'], sent['path']), ('POST', '/model/openai.gpt-oss-120b-1%3A0/converse'))
        self.assertEqual(json.loads(sent['body']), {'messages': [{'role': 'user', 'content': [{'text': 'Say hi'}]}]})
        auth = sent['headers']['authorization']
        self.assertRegex(auth, r'^AWS4-HMAC-SHA256 Credential=' + ACCESS + r'/20261209/us-east-2/bedrock/aws4_request, '
                         r'SignedHeaders=content-type;host;x-amz-date, Signature=[0-9a-f]{64}$')
        self.assertEqual(self.call('Say hi')[0], output, 'a bare prompt is an ask')

    def test_a_converse_request_answers_provider_json_with_its_usage(self):
        request = {'model': 'anthropic.claude-haiku-4-5-20251001-v1:0', 'messages': [{'role': 'user', 'content': [{'text': 'x'}]}],
                   'inferenceConfig': {'maxTokens': 5}}
        result = json.loads(self.call(json.dumps(request))[0])
        self.assertEqual(result['usage'], {'inputTokens': 1000, 'outputTokens': 2000, 'totalTokens': 3000})
        self.assertEqual(result['echo'], {k: v for k, v in request.items() if k != 'model'}, 'model goes in the path only')
        self.assertEqual(self.server.requests[-1]['path'], '/model/anthropic.claude-haiku-4-5-20251001-v1%3A0/converse')
        self.assertEqual(json.loads(self.call(json.dumps({'method': 'ask', 'prompt': request}))[0])['echo']['inferenceConfig'], {'maxTokens': 5})
        self.assertTrue(self.call(json.dumps({'method': 'ask', 'prompt': 'hi'}))[0].startswith('Hello from'))
        for bad in ({'modelId': 'x.y', 'messages': []}, {'stream': True, 'messages': []}, {'model': '../x', 'messages': []}):
            self.assertTrue(self.call(json.dumps(bad))[0].startswith('error: '), bad)

    # --- models ------------------------------------------------------------------------------------------------

    def test_models_lists_the_regions_text_models_with_the_default_marked(self):
        output = self.call('models')[0]
        self.assertEqual(self.server.requests[-1]['path'], '/foundation-models?byOutputModality=TEXT')
        lines = output.split('\n')
        self.assertEqual(lines[0].split(), ['id', 'provider', 'input', 'inference'])
        self.assertRegex(lines[1], r'^\* openai\.gpt-oss-120b-1:0\s+OpenAI\s+TEXT\s+ON_DEMAND$')
        self.assertRegex(lines[2], r'^  anthropic\.claude-haiku-4-5-20251001-v1:0\s+Anthropic\s+TEXT,IMAGE\s+INFERENCE_PROFILE$')
        self.assertIn('amazon.nova\\x1b-x', output, 'control characters are shown escaped')
        self.assertEqual(lines[-1], 'default: openai.gpt-oss-120b-1:0')
        self.assertEqual(self.call('models claude')[0].count('\n'), 2)
        self.assertEqual(len(json.loads(self.call('models --json haiku')[0])), 1)
        self.assertEqual(len(json.loads(self.call(json.dumps({'method': 'models', 'json': True}))[0])), 3)
        self.config['model'] = 'meta.llama-unlisted-v1:0'
        self.assertTrue(self.call('models')[0].endswith('default: meta.llama-unlisted-v1:0 (not listed)'))
        self.assertTrue(self.call('models are fun to build')[0].startswith('Hello from'), 'not the method: a prompt')

    # --- refusals, secrets and bounds --------------------------------------------------------------------------

    def test_the_region_is_a_closed_form_checked_before_any_connection(self):
        for region in ('us-east-2.evil.example', 'us-east-2/x', 'US-EAST-2', 'us-east', '', 'x' * 40, 7):
            output, _ = self.call('ask hi', config={'region': region})
            self.assertEqual(output, 'error: Configuration region must be an AWS region such as us-east-2', region)
        self.assertEqual(self.server.requests, [])
        self.call('ask hi', config={'region': 'us-gov-west-1'})
        self.assertIn('/us-gov-west-1/bedrock/', self.server.requests[-1]['headers']['authorization'])

    def test_configuration_never_takes_credentials_and_checks_its_values(self):
        for config, error in (({'AWS_SECRET_ACCESS_KEY': SECRET}, "AWS credentials belong in the record's Secret, never in Configuration"),
                              ({'aws_access_key_id': ACCESS}, "AWS credentials belong in the record's Secret, never in Configuration"),
                              ({'base_url': 'http://x'}, 'Configuration accepts only model and region'),
                              ({'model': '../../x'}, 'Configuration model must be a Bedrock model ID')):
            self.assertEqual(self.call('ask hi', config=config)[0], 'error: ' + error)
        self.assertEqual(self.server.requests, [])

    # --- the kept process ---------------------------------------------------------------------------------------

    def test_kept_processes_sign_with_the_records_own_secret_and_answer_each_message(self):
        bus = OwnBus(f'AWS_ACCESS_KEY_ID={ACCESS}\nAWS_SECRET_ACCESS_KEY={SECRET}\nAWS_SESSION_TOKEN={TOKEN}\n'.encode(), [
            {'message_id': 'r', 'receipt': 'ack', 'body': ''},
            {'message_id': 'a', 'from': '#alice@t', 'body': 'ask Say hi'},
            {'message_id': 'h', 'from': '#alice@t', 'ask': 'help-json', 'body': ''}])
        # Keys a host env file would put in the environment are never read.
        code, log = self.kept(bus, {'AWS_ACCESS_KEY_ID': 'AKIAHOSTFILEONLY0001', 'AWS_SECRET_ACCESS_KEY': 'host-file-only'})
        self.assertEqual(code, 0)
        self.assertEqual(bus.sent[0], ('a', f'Hello from {MODEL.replace(":", "%3A")}\n\n[tokens 1000 in, 2000 out]'))
        self.assertEqual((bus.sent[1][0], sorted(json.loads(bus.sent[1][1])['methods'])), ('h', ['ask', 'models']))
        self.assertEqual(len(bus.sent), 2, 'a receipt is never answered')
        headers = self.server.requests[-1]['headers']
        self.assertIn('Credential=' + ACCESS + '/', headers['authorization'])
        self.assertEqual(headers['x-amz-security-token'], TOKEN)
        self.assertEqual(json.loads(log)['caller'], '#alice@t')

    def test_a_secret_without_usable_keys_exits_78_before_reading_the_inbox(self):
        for secret, why in ((None, "AWS_ACCESS_KEY_ID and AWS_SECRET_ACCESS_KEY are not set; put them in the record's Secret"),
                            (b'', "AWS_ACCESS_KEY_ID and AWS_SECRET_ACCESS_KEY are not set; put them in the record's Secret"),
                            (f'AWS_ACCESS_KEY_ID={ACCESS}\n'.encode(), "AWS_SECRET_ACCESS_KEY is not set; put it in the record's Secret"),
                            (f'AWS_ACCESS_KEY_ID={ACCESS}\n{SECRET} {TOKEN}\n'.encode(), "the record's Secret is not an env file"),
                            (f'AWS_ACCESS_KEY_ID={ACCESS}\xff\n'.encode('latin-1'), "the record's Secret is not an env file"),
                            (Refusal(403, 'forbidden'), 'its Secret cannot be read (403)')):
            with self.subTest(why=why):
                self.log = io.StringIO()
                bus = OwnBus(secret, [{'message_id': 'a', 'from': '#alice@t', 'body': 'ask hi'}])
                self.assertEqual(self.kept(bus), (78, 'bedrock: ' + why + '\n'))
                self.assertEqual(len(bus.queue), 1, 'the inbox is never read')
        self.assertEqual(self.server.requests, [])

    def test_a_failing_message_is_answered_generically_and_never_logged(self):
        bus = OwnBus(f'AWS_ACCESS_KEY_ID={ACCESS}\nAWS_SECRET_ACCESS_KEY={SECRET}\n'.encode(), [
            {'message_id': 'a', 'from': '#alice@t', 'body': 'poison'},
            {'message_id': 'b', 'from': '#alice@t', 'body': 'ask hi'}])
        answer = proxy.answer

        def failing(envelope, *rest):
            if envelope['body'] == 'poison':
                raise RuntimeError(f'leaked {SECRET} {ACCESS}')
            return answer(envelope, *rest)
        with patch.object(proxy, 'answer', failing):
            code, log = self.kept(bus)
        self.assertEqual(code, 0)
        self.assertEqual(bus.sent[0], ('a', 'error: message handling failed'))
        self.assertTrue(bus.sent[1][1].startswith('Hello from '), 'the next message is still answered')
        self.assertIn('bedrock: message handling failed\n', log)

    def test_a_session_token_is_sent_and_signed(self):
        self.call('ask hi', env={**ENV, 'AWS_SESSION_TOKEN': TOKEN})
        headers = self.server.requests[-1]['headers']
        self.assertEqual(headers['x-amz-security-token'], TOKEN)
        self.assertIn('SignedHeaders=content-type;host;x-amz-date;x-amz-security-token,', headers['authorization'])

    def test_provider_errors_are_named_like_ais_and_never_carry_a_credential(self):
        env = {**ENV, 'AWS_SESSION_TOKEN': TOKEN}
        self.server.status, self.server.error = 403, f'The security token included in the request is invalid: {ACCESS} {SECRET} {TOKEN}'
        self.assertEqual(self.call('ask hi', env=env)[0],
                         'error: the provider refused the configured key (403: The security token included in the request is invalid: *** *** ***)')
        self.assertTrue(self.call('models', env=env)[0].startswith('error: the provider refused the configured key (403'))
        self.server.status, self.server.error = 429, 'Too many requests, please wait before trying again.'
        self.assertEqual(self.call('ask hi', env=env)[0], 'error: 429 Too many requests, please wait before trying again.')
        self.server.status, self.server.error = 400, 'The provided model identifier is invalid.'
        self.assertEqual(self.call('ask hi', env=env)[0], 'error: 400 The provided model identifier is invalid.')
        log = [json.loads(line) for line in self.log.getvalue().splitlines()]
        self.assertEqual(set(log[0]), {'caller', 'model', 'request_bytes', 'answer_bytes', 'status'})
        self.assertNotIn('Too many', self.log.getvalue(), 'provider text is never logged')

    def test_a_connection_failure_and_oversized_request_are_generic(self):
        self.server.shutdown()
        self.server.server_close()
        self.assertEqual(self.call('ask hi')[0], 'error: provider connection failed')
        self.assertEqual(self.call('x' * (1 << 20 + 1))[0], 'error: request exceeds 1048576 bytes or is not text')

    def test_the_package_serves_itself_through_its_bundled_client(self):
        with tempfile.TemporaryDirectory(dir=HERE.parents[2] / 'tmp' if (HERE.parents[2] / 'tmp').is_dir() else None) as out:
            dest = Path(out) / 'bedrock'
            subprocess.run([str(HERE / 'package.sh'), str(dest)], check=True, capture_output=True)
            self.assertEqual(sorted(p.name for p in dest.iterdir()),
                             ['LICENSE.md', 'agent.json', 'bedrock.py', 'env.dist', 'licenses', 'sigv4.py', 'support'])
            ran = subprocess.run([sys.executable, '-I', str(dest / 'bedrock.py')], input=b'{}', capture_output=True,
                                 env={'AGENT_BUS_ASK': 'help-json', 'PATH': os.environ['PATH']})
            self.assertEqual(sorted(json.loads(ran.stdout)['methods']), ['ask', 'models'])
            # The packaged program finds its client library: it gets as far as the bus, which is not there.
            ran = subprocess.run([sys.executable, '-I', str(dest / 'bedrock.py')], capture_output=True, timeout=30,
                                 env={'PATH': os.environ['PATH'], 'AGENT_BUS_ADDR': 'http://127.0.0.1:1',
                                      'AGENT_BUS_NAME': '#bedrock@t', 'AGENT_BUS_TOKEN': 'fixture-only'})
            self.assertEqual(ran.returncode, 1, ran.stderr)
            self.assertEqual(ran.stderr, b'bedrock: bus unavailable\n')
            self.assertTrue((dest / 'support/clients/python/agent_bus/client.py').is_file())
            self.assertTrue((dest / 'support/agents/shared/envfile.py').is_file())
            self.assertEqual(json.loads((dest / 'agent.json').read_text())['serves'], 'itself')


if __name__ == '__main__':
    unittest.main()
