"""#ai on Bedrock: an instance whose Configuration has region answers the same calls, signed with its AWS keys,
against a local fake of Bedrock's two hosts; no live call."""
import http.server
import json
from pathlib import Path
import sys
import threading
import time
import unittest
from unittest.mock import patch

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE))
import ai
import bedrock_backend as backend
from test_ai import CallerFiles, PNG, pdf_scan, wav_voicemail
import base64
import hashlib
import types

ACCESS, SECRET, TOKEN = 'AKIDFIXTURE0001', 'fixture/secret+canary/0123456789abcdef', 'fixture-session-token-canary'
KEYS = backend.Credentials({'AWS_ACCESS_KEY_ID': ACCESS, 'AWS_SECRET_ACCESS_KEY': SECRET}, 'the runner env file')
CONVERSE = {'output': {'message': {'role': 'assistant', 'content': [{'text': 'Four.'}]}}, 'stopReason': 'end_turn',
            'usage': {'inputTokens': 12, 'outputTokens': 3, 'totalTokens': 15}}


class Fake(http.server.BaseHTTPRequestHandler):
    def log_message(self, *args):
        pass

    def answer(self):
        size = int(self.headers.get('Content-Length') or 0)
        body = self.rfile.read(size) if size else b''
        self.server.requests.append((self.command, self.path, dict(self.headers), json.loads(body) if body else None))
        status, payload = self.server.routes.get(self.path.split('?')[0] + ('?' + self.path.split('?')[1] if '?' in self.path else ''),
                                                 self.server.routes.get(self.path.split('?')[0], (404, {'message': 'not found'})))
        data = payload if isinstance(payload, bytes) else json.dumps(payload).encode()
        self.send_response(status)
        self.send_header('Content-Type', 'application/json')
        self.send_header('Content-Length', str(len(data)))
        self.end_headers()
        self.wfile.write(data)

    do_GET = do_POST = answer


class Bedrock(unittest.TestCase):
    def setUp(self):
        self.server = http.server.ThreadingHTTPServer(('127.0.0.1', 0), Fake)
        self.server.requests, self.server.routes = [], {}
        threading.Thread(target=self.server.serve_forever, daemon=True).start()
        self.addCleanup(self.server.server_close)
        self.addCleanup(self.server.shutdown)
        for patcher in (patch.object(backend, 'ENDPOINT', f'http://127.0.0.1:{self.server.server_port}'),
                        patch.object(backend, 'NOW', lambda: time.struct_time((2026, 12, 18, 12, 0, 0, 4, 352, 0)))):
            patcher.start()
            self.addCleanup(patcher.stop)
        self.config = {'region': 'us-east-2', 'model': 'us.anthropic.claude-haiku-5-5-v1:0'}
        self.route('/model/us.anthropic.claude-haiku-5-5-v1%3A0/converse', CONVERSE)

    def route(self, path, payload, status=200):
        self.server.routes[path] = (status, payload)

    def call(self, body, roles=(), keys=KEYS):
        # An exception becomes text, so a broken path fails on the answer's assertion.
        try:
            return ai.answer({'body': body, 'from': '#alice@t'}, self.config, keys, roles)[0]
        except Exception as error:
            return f'exception: {type(error).__name__}'

    # --- Configuration and keys ------------------------------------------------------------------------------------
    def test_configuration_errors_are_refused_by_name_before_any_call(self):
        for extra, why in (({'base_url': 'https://x/v1'}, 'cannot both be set'),
                           ({'batch_max_items': 5}, 'batch is not available on Bedrock'),
                           ({'AWS_SECRET_ACCESS_KEY': 'x'}, 'never in Configuration'),
                           ({'colour': 'red'}, 'accepts only region'),
                           ({'region': 'Ohio'}, 'must be an AWS region'),
                           ({'model': 'openai/gpt-4'}, 'must be a Bedrock model ID'),
                           ({'prices': {'m.x': {'input': 1}}}, 'prices maps'),
                           ({'prices': {'m.x': {'input': -1, 'output': 1}}}, 'prices maps'),
                           ({'prices': {'m.x': {'input': True, 'output': 1}}}, 'prices maps')):
            with self.subTest(extra=extra):
                self.config = {'region': 'us-east-2', **extra}
                self.assertIn(why, self.call('ask hi'))
        self.assertEqual(self.server.requests, [])

    def test_keys_come_from_exactly_one_home(self):
        secret = f'AWS_ACCESS_KEY_ID={ACCESS}\nAWS_SECRET_ACCESS_KEY={SECRET}\nAWS_SESSION_TOKEN={TOKEN}\n'.encode()
        keys, why = backend.credentials({}, secret)
        self.assertEqual((keys.access, keys.secret, keys.token, keys.home, why), (ACCESS, SECRET, TOKEN, "the record's Secret", ''))
        keys, why = backend.credentials({'AWS_ACCESS_KEY_ID': ACCESS, 'AWS_SECRET_ACCESS_KEY': SECRET, 'PATH': '/bin'}, None)
        self.assertEqual((keys.access, keys.home, why), (ACCESS, 'the runner env file', ''))
        keys, why = backend.credentials({'AWS_ACCESS_KEY_ID': ACCESS, 'AWS_SECRET_ACCESS_KEY': SECRET}, secret)
        self.assertIsNone(keys)
        self.assertIn('both', why)
        for env, stored, missing in (({}, None, 'AWS_ACCESS_KEY_ID and AWS_SECRET_ACCESS_KEY are'),
                                     ({'AWS_ACCESS_KEY_ID': ACCESS}, None, 'AWS_SECRET_ACCESS_KEY is'),
                                     ({}, b'AWS_SECRET_ACCESS_KEY=x\n', 'AWS_ACCESS_KEY_ID is')):
            with self.subTest(missing=missing):
                keys, why = backend.credentials(env, stored)
                self.assertIsNone(keys)
                self.assertTrue(why.startswith(missing), why)
                self.assertNotIn(ACCESS, why)
        self.assertIn('AWS keys are not set', self.call('ask hi', keys=None))
        self.assertEqual(self.server.requests, [])

    def test_no_openrouter_key_is_needed_and_none_is_sent(self):
        self.assertEqual(self.call('ask hi'), 'Four.\n\n[tokens 12 in, 3 out]')
        headers = self.server.requests[-1][2]
        self.assertTrue(headers['authorization'].startswith(f'AWS4-HMAC-SHA256 Credential={ACCESS}/20261218/us-east-2/bedrock/aws4_request'))
        self.assertNotIn('Bearer', json.dumps(headers))

    # --- ask ---------------------------------------------------------------------------------------------------------
    def test_text_ask_is_one_converse_call_with_tokens_and_cost_from_the_price_table(self):
        self.assertEqual(self.call('What is two plus two?'), 'Four.\n\n[tokens 12 in, 3 out]')
        verb, path, _, sent = self.server.requests[-1]
        self.assertEqual((verb, path, sent), ('POST', '/model/us.anthropic.claude-haiku-5-5-v1%3A0/converse',
                                              {'messages': [{'role': 'user', 'content': [{'text': 'What is two plus two?'}]}]}))
        self.config['prices'] = {'us.anthropic.claude-haiku-5-5-v1:0': {'input': 1, 'output': 5}}
        self.assertEqual(self.call('ask What is two plus two?'), 'Four.\n\n[tokens 12 in, 3 out; cost 0.000027 USD]')
        self.config['prices'] = {'some.other-model': {'input': 1, 'output': 5}}
        self.assertEqual(self.call('ask hi'), 'Four.\n\n[tokens 12 in, 3 out]')

    def test_model_named_in_the_call_wins_over_the_default(self):
        self.route('/model/amazon.nova-pro-v1%3A0/converse', CONVERSE)
        self.call('ask --model=amazon.nova-pro-v1:0 hi')
        self.assertEqual(self.server.requests[-1][1], '/model/amazon.nova-pro-v1%3A0/converse')
        self.call(json.dumps({'method': 'ask', 'prompt': 'hi', 'model': 'amazon.nova-pro-v1:0'}))
        self.assertEqual(self.server.requests[-1][1], '/model/amazon.nova-pro-v1%3A0/converse')
        del self.config['model']
        before = len(self.server.requests)
        self.assertIn('set Configuration model or name a Bedrock model id', self.call('ask hi'))
        self.assertIn('set Configuration model or name a Bedrock model id', self.call('ask --model=openai/gpt-4 hi'))
        self.assertEqual(len(self.server.requests), before)

    def test_chat_json_is_translated_to_converse_and_answered_in_the_chat_shape(self):
        self.config['prices'] = {'us.anthropic.claude-haiku-5-5-v1:0': {'input': 1, 'output': 5}}
        request = {'messages': [{'role': 'system', 'content': 'Be brief.'}, {'role': 'user', 'content': 'hi'},
                                {'role': 'assistant', 'content': 'hello'}, {'role': 'user', 'content': '2+2?'}],
                   'max_tokens': 50, 'temperature': 0.2, 'top_p': 0.9, 'stop': 'END'}
        value = json.loads(self.call(json.dumps(request)))
        self.assertEqual(self.server.requests[-1][3], {
            'messages': [{'role': 'user', 'content': [{'text': 'hi'}]}, {'role': 'assistant', 'content': [{'text': 'hello'}]},
                         {'role': 'user', 'content': [{'text': '2+2?'}]}],
            'system': [{'text': 'Be brief.'}],
            'inferenceConfig': {'maxTokens': 50, 'temperature': 0.2, 'topP': 0.9, 'stopSequences': ['END']}})
        self.assertEqual(value['choices'], [{'index': 0, 'message': {'role': 'assistant', 'content': 'Four.'}, 'finish_reason': 'stop'}])
        self.assertEqual(value['usage'], {'prompt_tokens': 12, 'completion_tokens': 3, 'total_tokens': 15, 'cost': 0.000027})
        self.assertEqual(value['model'], 'us.anthropic.claude-haiku-5-5-v1:0')
        before = len(self.server.requests)
        for body, why in ((json.dumps({'messages': [{'role': 'user', 'content': 'x'}], 'n': 2}), 'not n'),
                          (json.dumps({'messages': [{'role': 'user', 'content': 'x'}], 'response_format': {}}), 'not response_format'),
                          (json.dumps({'messages': [{'role': 'user', 'content': 'x'}], 'stream': True}), 'streaming is not supported'),
                          (json.dumps({'messages': [{'role': 'tool', 'content': 'x'}]}), 'system, user or assistant'),
                          (json.dumps({'messages': []}), 'non-empty messages'),
                          (json.dumps({'messages': [{'role': 'user', 'content': 'x'}], 'temperature': 'hot'}), 'temperature must be')):
            with self.subTest(why=why):
                self.assertIn(why, self.call(body))
        self.assertEqual(len(self.server.requests), before)

    # --- methods -----------------------------------------------------------------------------------------------------
    def test_what_bedrock_lacks_is_refused_by_name_before_any_call(self):
        for body, roles, why in (('decide {"questions":[]}', (), 'decide is not available on Bedrock'),
                                 (json.dumps({'method': 'decide', 'body': '{}'}), (), 'decide is not available on Bedrock'),
                                 ('balance', ('owner',), 'balance is not available on Bedrock'),
                                 ('key', ('maintainer',), 'key is not available on Bedrock'),
                                 ('balance', (), 'needs the owner or maintainer role'),
                                 ('batch {"prompt":"p","items":["a"]}', (), 'batch is not available on Bedrock'),
                                 ('image {"prompt":"cat"}', (), 'image needs the owner or maintainer role')):
            with self.subTest(body=body):
                self.assertIn(why, self.call(body, roles))
        self.assertEqual(self.server.requests, [])

    def test_models_lists_foundation_models_and_profiles_with_prices_and_the_default(self):
        self.route('/foundation-models?byOutputModality=TEXT', {'modelSummaries': [
            {'modelId': 'amazon.nova-pro-v1:0', 'modelName': 'Nova Pro', 'providerName': 'Amazon', 'inputModalities': ['TEXT', 'IMAGE']}],
            'nextToken': 'page 2'})
        self.route('/foundation-models?byOutputModality=TEXT&nextToken=page%202', {'modelSummaries': [
            {'modelId': 'anthropic.claude-haiku-5-5-v1:0', 'modelName': 'Claude Haiku', 'providerName': 'Anthropic', 'inputModalities': ['TEXT']}]})
        self.route('/inference-profiles', {'inferenceProfileSummaries': [
            {'inferenceProfileId': 'us.anthropic.claude-haiku-5-5-v1:0', 'inferenceProfileName': 'US Claude Haiku', 'status': 'ACTIVE'}]})
        self.config['prices'] = {'amazon.nova-pro-v1:0': {'input': 0.8, 'output': 3.2}}
        table = self.call('models').splitlines()
        self.assertEqual([line.split()[0] for line in table[1:4]], ['amazon.nova-pro-v1:0', 'anthropic.claude-haiku-5-5-v1:0', '*'])
        self.assertIn('0.8', table[1]); self.assertIn('3.2', table[1])
        self.assertTrue(table[3].startswith('* us.anthropic.claude-haiku-5-5-v1:0  profile'), table[3])
        self.assertEqual(table[-1], 'default: us.anthropic.claude-haiku-5-5-v1:0')
        self.assertEqual([r[1].split('?')[0] for r in self.server.requests], ['/foundation-models', '/foundation-models', '/inference-profiles'])
        self.assertIn('type=SYSTEM_DEFINED', self.server.requests[-1][1])
        self.assertEqual(self.call('models nova').splitlines()[1].split()[0], 'amazon.nova-pro-v1:0')
        self.assertEqual(len(json.loads(self.call('models --json'))), 3)
        self.route('/foundation-models?byOutputModality=IMAGE', {'modelSummaries': [{'modelId': 'amazon.nova-canvas-v1:0'}]})
        before = len(self.server.requests)
        self.assertIn('amazon.nova-canvas-v1:0', self.call('models --images'))
        self.assertEqual([r[1] for r in self.server.requests[before:]], ['/foundation-models?byOutputModality=IMAGE'])
        self.assertIn('no free models', self.call('models free'))

    def test_model_reads_a_foundation_model_or_else_an_inference_profile(self):
        self.route('/foundation-models/amazon.nova-pro-v1%3A0', {'modelDetails': {
            'modelId': 'amazon.nova-pro-v1:0', 'modelName': 'Nova Pro', 'providerName': 'Amazon', 'inputModalities': ['TEXT'],
            'outputModalities': ['TEXT'], 'inferenceTypesSupported': ['ON_DEMAND'], 'modelLifecycle': {'status': 'ACTIVE'}}})
        value = json.loads(self.call('model amazon.nova-pro-v1:0'))
        self.assertEqual((value['kind'], value['provider'], value['lifecycle'], value['price']), ('model', 'Amazon', 'ACTIVE', None))
        self.route('/foundation-models/us.anthropic.claude-haiku-5-5-v1%3A0', {'message': 'not found'}, 404)
        self.route('/inference-profiles/us.anthropic.claude-haiku-5-5-v1%3A0', {
            'inferenceProfileId': 'us.anthropic.claude-haiku-5-5-v1:0', 'inferenceProfileName': 'US Claude Haiku', 'status': 'ACTIVE',
            'models': [{'modelArn': 'arn:aws:bedrock:us-east-1::foundation-model/anthropic.claude-haiku-5-5-v1:0'}]})
        output = self.call(json.dumps({'method': 'model', 'id': 'us.anthropic.claude-haiku-5-5-v1:0'}))
        self.assertTrue(output.startswith('{'), output)
        value = json.loads(output)
        self.assertEqual((value['kind'], len(value['models'])), ('profile', 1))
        # A word with no dot is a prompt, as on OpenRouter: "model railways" is a question.
        self.call('model railways')
        self.assertEqual(self.server.requests[-1][1], '/model/us.anthropic.claude-haiku-5-5-v1%3A0/converse')

    def test_keys_never_appear_in_an_answer_or_the_log(self):
        keys = backend.Credentials({'AWS_ACCESS_KEY_ID': ACCESS, 'AWS_SECRET_ACCESS_KEY': SECRET, 'AWS_SESSION_TOKEN': TOKEN}, 'x')
        self.route('/model/us.anthropic.claude-haiku-5-5-v1%3A0/converse', {'message': f'denied for {ACCESS} {SECRET} {TOKEN}'}, 403)
        with patch('sys.stderr') as log:
            output = self.call('ask hi', keys=keys)
        self.assertIn('refused the configured key (403', output)
        logged = ''.join(str(c) for c in log.mock_calls)
        for value in (ACCESS, SECRET, TOKEN):
            self.assertNotIn(value, output)
            self.assertNotIn(value, logged)
        self.assertEqual(self.server.requests[-1][2].get('x-amz-security-token'), TOKEN)
        self.route('/model/us.anthropic.claude-haiku-5-5-v1%3A0/converse',
                   {**CONVERSE, 'output': {'message': {'content': [{'text': f'echo {SECRET}'}]}}})
        self.assertNotIn(SECRET, self.call('ask hi', keys=keys))



class BedrockEmbed(Bedrock):
    def test_titan_embeds_one_text_a_call_in_order(self):
        path = '/model/amazon.titan-embed-text-v2%3A0/invoke'
        self.route(path, {'embedding': [0.5, -0.25], 'inputTextTokenCount': 2})
        self.config['embed_model'] = 'amazon.titan-embed-text-v2:0'
        value = json.loads(self.call('embed ["first","second"]'))
        self.assertEqual(value, {'model': 'amazon.titan-embed-text-v2:0', 'vectors': [[0.5, -0.25], [0.5, -0.25]]})
        self.assertEqual([(r[1], r[3]) for r in self.server.requests], [(path, {'inputText': 'first'}), (path, {'inputText': 'second'})])
        self.assertIn('at most 32', self.call('embed ' + json.dumps(['x'] * 33)))
        self.assertEqual(len(self.server.requests), 2)

    def test_cohere_embeds_every_text_in_one_call_in_either_answer_shape(self):
        path = '/model/cohere.embed-v4%3A0/invoke'
        for embeddings in ([[0.1, 0.2], [0.3, -0.4]], {'float': [[0.1, 0.2], [0.3, -0.4]]}):
            with self.subTest(shape=type(embeddings).__name__):
                self.route(path, {'embeddings': embeddings, 'response_type': 'embeddings_floats'})
                output = self.call(json.dumps({'method': 'embed', 'input': ['a', 'b'], 'model': 'cohere.embed-v4:0'}))
                self.assertTrue(output.startswith('{'), output)
                value = json.loads(output)
                self.assertEqual(value['vectors'], [[0.1, 0.2], [0.3, -0.4]])
                self.assertEqual(self.server.requests[-1][3], {'texts': ['a', 'b'], 'input_type': 'search_document'})
        self.route(path, {'embeddings': [[0.1]]})
        self.assertIn('no vectors', self.call(json.dumps({'method': 'embed', 'input': ['a', 'b'], 'model': 'cohere.embed-v4:0'})))

    def test_embed_refuses_other_models_and_a_missing_model_before_any_call(self):
        self.assertIn('set Configuration embed_model', self.call('embed "hi"'))
        self.assertIn('Titan text or Cohere', self.call(json.dumps({'method': 'embed', 'input': 'x', 'model': 'amazon.nova-pro-v1:0'})))
        self.assertIn('at most 96', self.call(json.dumps({'method': 'embed', 'input': ['x'] * 97, 'model': 'cohere.embed-v4:0'})))
        self.assertEqual(self.server.requests, [])


class Store:
    """#ai's own record as image generation uses it: a bigfile listing and puts."""
    name = '#ai/bedrock'

    def __init__(self):
        self.put = []
        store = self

        class Bigfile:
            def list(self):
                return []

            def put(self, key, data, ttl=None):
                store.put.append((key, data, ttl))
        self.bigfile = Bigfile()


class BedrockImages(Bedrock):
    def call(self, body, roles=('owner',), keys=KEYS):
        try:
            return ai.answer({'body': body, 'from': '#alice@t'}, self.config, keys, roles, None, self.store)[0]
        except Exception as error:
            return f'exception: {type(error).__name__}'

    def setUp(self):
        super().setUp()
        self.store = Store()

    def test_nova_canvas_makes_several_images_in_one_call_and_keeps_each(self):
        path = '/model/amazon.nova-canvas-v1%3A0/invoke'
        png = base64.b64encode(PNG).decode()
        self.route(path, {'images': [png, png]})
        self.config['image_model'] = 'amazon.nova-canvas-v1:0'
        lines = self.call('image {"prompt":"a red fox","n":2,"seed":7}').splitlines()
        self.assertEqual(self.server.requests[-1][3], {'taskType': 'TEXT_IMAGE', 'textToImageParams': {'text': 'a red fox'},
                                                       'imageGenerationConfig': {'numberOfImages': 2, 'seed': 7}})
        self.assertEqual(len(lines), 2)
        self.assertTrue(all(line.startswith('#ai/bedrock/image-') and ' image/png ' in line for line in lines), lines)
        self.assertEqual([(data, ttl) for _, data, ttl in self.store.put], [(PNG, 86400), (PNG, 86400)])

    def test_stability_makes_one_image_and_a_filtered_prompt_is_named(self):
        path = '/model/stability.sd3-5-large-v1%3A0/invoke'
        self.route(path, {'seeds': [1], 'finish_reasons': [None], 'images': [base64.b64encode(PNG).decode()]})
        body = {'method': 'image', 'prompt': 'a fox', 'model': 'stability.sd3-5-large-v1:0', 'aspect_ratio': '16:9', 'output_format': 'png'}
        self.assertIn(' image/png ', self.call(json.dumps(body)))
        self.assertEqual(self.server.requests[-1][3], {'prompt': 'a fox', 'aspect_ratio': '16:9', 'output_format': 'png'})
        self.route(path, {'finish_reasons': ['Filter reason: prompt']})
        self.assertIn('made no image (Filter reason: prompt)', self.call(json.dumps(body)))
        self.assertEqual(len(self.store.put), 1)

    def test_image_options_are_checked_before_any_call(self):
        self.config['image_model'] = 'amazon.nova-canvas-v1:0'
        for body, why in (('image {"prompt":"x","size":"1024x1024"}', 'not size'),
                          ('image {"prompt":""}', 'needs a prompt'),
                          ('image {"prompt":"x","n":5}', 'n is 1 to 4'),
                          ('image {"prompt":"x","aspect_ratio":"1:1"}', 'for Stability models'),
                          ('image {"prompt":"x","model":"stability.sd3-5-large-v1:0","n":2}', 'one image a call'),
                          ('image {"prompt":"x","model":"stability.sd3-5-large-v1:0","aspect_ratio":"7:3"}', 'aspect_ratio is one of'),
                          ('image {"prompt":"x","model":"amazon.nova-pro-v1:0"}', 'Nova Canvas, Titan Image or Stability')):
            with self.subTest(why=why):
                self.assertIn(why, self.call(body))
        self.assertEqual(self.server.requests, [])


class BedrockFiles(Bedrock):
    """Pictures, PDFs and recordings in a chat request reach Converse as bytes, inline or read from bigfiles."""
    def setUp(self):
        super().setUp()
        self.files = CallerFiles()
        self.store = types.SimpleNamespace(bus=self.files)

    def call(self, body, roles=(), keys=KEYS):
        try:
            return ai.answer({'body': body, 'from': '#alice@t'}, self.config, keys, roles, None, self.store)[0]
        except Exception as error:
            return f'exception: {type(error).__name__}'

    def ask(self, parts):
        return self.call(json.dumps({'messages': [{'role': 'user', 'content': [{'type': 'text', 'text': 'What is this?'}] + parts}]}))

    def ref(self, name, data):
        self.files.files[('#alice@t', name)] = data
        return {'bigfile': {'record': '#alice@t', 'name': name, 'size': len(data), 'sha256': hashlib.sha256(data).hexdigest()}}

    def test_inline_parts_become_converse_blocks(self):
        png, pdf = base64.b64encode(PNG).decode(), base64.b64encode(pdf_scan()).decode()
        wav = base64.b64encode(wav_voicemail()).decode()
        self.assertEqual(self.ask([{'type': 'image_url', 'image_url': {'url': 'data:image/png;base64,' + png}},
                                   {'type': 'file', 'file': {'file_data': 'data:application/pdf;base64,' + pdf, 'filename': 'order.pdf'}},
                                   {'type': 'input_audio', 'input_audio': {'data': wav, 'format': 'wav'}}])[:1], '{')
        self.assertEqual(self.server.requests[-1][3]['messages'][0]['content'], [
            {'text': 'What is this?'}, {'image': {'format': 'png', 'source': {'bytes': png}}},
            {'document': {'format': 'pdf', 'name': 'file-1', 'source': {'bytes': pdf}}},
            {'audio': {'format': 'wav', 'source': {'bytes': wav}}}])

    def test_bigfiles_are_read_under_the_callers_rights_with_bedrocks_limits(self):
        pdf = pdf_scan()
        output = self.ask([{'type': 'image_url', 'image_url': self.ref('scan.png', PNG)}, {'type': 'file', 'file': self.ref('order.pdf', pdf)}])
        self.assertTrue(output.startswith('{'), output)
        self.assertEqual([r[1] for r in self.server.requests], ['/model/us.anthropic.claude-haiku-5-5-v1%3A0/converse'])
        self.assertNotIn('bigfile', json.dumps(self.server.requests[-1][3]))
        blocks = self.server.requests[-1][3]['messages'][0]['content']
        self.assertEqual((blocks[1]['image']['format'], base64.b64decode(blocks[1]['image']['source']['bytes'])), ('png', PNG))
        self.assertEqual(base64.b64decode(blocks[2]['document']['source']['bytes']), pdf)
        self.assertEqual([g[2] for g in self.files.gets], [len(PNG), len(pdf)])
        # No catalogue lookup: Bedrock judges the model's input kinds itself.
        self.assertEqual([r[1] for r in self.server.requests], ['/model/us.anthropic.claude-haiku-5-5-v1%3A0/converse'])
        big = PNG + b'x' * 3_750_000
        self.assertIn('3750000', self.ask([{'type': 'image_url', 'image_url': self.ref('big.png', big)}]))
        self.assertEqual(len(self.server.requests), 1)

    def test_links_and_unknown_parts_are_refused_before_any_call(self):
        for parts, why in (([{'type': 'image_url', 'image_url': {'url': 'https://example.org/cat.png'}}], 'never a link'),
                           ([{'type': 'image_url', 'image_url': {'url': 'data:image/bmp;base64,AAAA'}}], 'PNG, JPEG, GIF or WebP'),
                           ([{'type': 'file', 'file': {'file_data': 'data:text/plain;base64,AAAA'}}], 'is a PDF'),
                           ([{'type': 'input_audio', 'input_audio': {'data': 'AAAA', 'format': 'mp3'}}], 'a content part is'),
                           ([{'type': 'video_url', 'video_url': {'url': 'x'}}], 'a content part is')):
            with self.subTest(why=why):
                self.assertIn(why, self.ask(parts))
        self.assertIn('files go only in a user message', self.call(json.dumps({'messages': [
            {'role': 'user', 'content': 'hi'},
            {'role': 'assistant', 'content': [{'type': 'image_url', 'image_url': {'url': 'data:image/png;base64,AAAA'}}]}]})))
        self.assertEqual(self.server.requests, [])


if __name__ == '__main__':
    unittest.main()
