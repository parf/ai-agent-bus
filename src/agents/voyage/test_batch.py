"""BAT1 slice 2 acceptance against a fixture Voyage batch API on loopback: no network and no paid call."""
import contextlib
import copy
import email.parser
import email.policy
import http.server
import importlib.util
import io
import json
import os
from pathlib import Path
import random
import re
import signal
import socket
import threading
import time
import unittest
from unittest.mock import patch

HERE = Path(__file__).resolve().parent
spec = importlib.util.spec_from_file_location('voyage', HERE / 'voyage.py')
proxy = importlib.util.module_from_spec(spec)
spec.loader.exec_module(proxy)
from agent_bus.errors import Refusal
from agent_bus.message import Message

KEY = 'fixture-private-voyage-key'


def vector(text):
    return [float(len(text)), 0.5] + [0.25] * (len(text) // 100)


class Provider(http.server.BaseHTTPRequestHandler):
    """Voyage's batch API as its docs describe it: an uploaded JSONL input file, a batch over it, and results in
    output and error files whose lines are out of order and matched by custom_id."""

    def log_message(self, *_):
        pass

    def answer(self, status, value, raw=None):
        raw = raw if raw is not None else json.dumps(value).encode()
        self.send_response(status)
        self.send_header('Content-Length', str(len(raw)))
        self.end_headers()
        self.wfile.write(raw)

    def do_POST(self):
        server = self.server
        body = self.rfile.read(int(self.headers['Content-Length']))
        assert self.headers['Authorization'] == 'Bearer ' + KEY
        if self.path == '/v1/embeddings':
            return self.answer(200, {'object': 'list', 'data': [{'object': 'embedding', 'index': 0, 'embedding': [0.25]}],
                                     'model': 'voyage-3.5', 'usage': {'total_tokens': 1}})
        if self.path == '/v1/files':
            server.uploads += 1
            if server.upload_status != 200:
                return self.answer(server.upload_status, {'detail': 'upload refused'})
            message = email.parser.BytesParser(policy=email.policy.HTTP).parsebytes(
                b'Content-Type: ' + self.headers['Content-Type'].encode() + b'\r\n\r\n' + body)
            parts = {part.get_param('name', header='content-disposition'): part.get_payload(decode=True) for part in message.iter_parts()}
            assert parts['purpose'] == b'batch'
            name = f'file-in-{server.uploads}'
            server.files[name] = [json.loads(line) for line in parts['file'].splitlines()]
            return self.answer(200, {'object': 'file', 'id': name, 'purpose': 'batch'})
        if self.path == '/v1/batches':
            request = json.loads(body)
            server.submits.append(request)
            if server.create_status != 200:
                return self.answer(server.create_status, {'detail': 'model has no batch support'})
            name = f'batch-{len(server.submits)}'
            server.batches[name] = server.files[request['input_file_id']]
            return self.answer(200, {'id': name, 'object': 'batch', 'status': 'validating'})
        match = re.fullmatch(r'/v1/batches/(batch-[0-9]+)/cancel', self.path)
        if match:
            server.cancels.append(match.group(1))
            if server.cancel_status != 200:
                return self.answer(server.cancel_status, {'detail': 'cancel trouble'})
            return self.answer(200, {'id': match.group(1), 'status': 'cancelling'})
        self.answer(404, {'detail': 'not found'})

    def do_GET(self):
        server = self.server
        server.gets.append(self.path)
        match = re.fullmatch(r'/v1/files/(file-[a-z]+-[0-9]+)/content', self.path)
        if match:
            if server.download_status != 200:
                status, server.download_status = server.download_status, 200
                return self.answer(status, {'detail': 'busy'})
            lines = list(server.files[match.group(1)])
            random.Random(len(lines)).shuffle(lines)
            return self.answer(200, None, ''.join(json.dumps(line) + '\n' for line in lines).encode())
        match = re.fullmatch(r'/v1/batches/(batch-[0-9]+)', self.path)
        if server.slow_poll:
            time.sleep(server.slow_poll)
        if not match or match.group(1) not in server.batches:
            return self.answer(404, {'detail': 'not found'})
        if server.gone:
            return self.answer(410, {'detail': 'gone'})
        name, requests = match.group(1), server.batches[match.group(1)]
        step = server.script.pop(0) if server.script else 'completed'
        total = len(requests)
        if step == 'mystery':
            return self.answer(200, {'id': name, 'status': 'mystery', 'output_file_id': None, 'error_file_id': None})
        if step in ('in_progress', 'cancelling'):
            return self.answer(200, {'id': name, 'status': step, 'output_file_id': None, 'error_file_id': None,
                                     'request_counts': {'total': total, 'completed': total // 2, 'failed': 0}})
        if step == 'failed':
            return self.answer(200, {'id': name, 'status': 'failed', 'errors': {'object': 'list', 'data': [{'code': 'invalid_json', 'line': 2, 'message': 'input line 2 is not JSON', 'param': None}]},
                                     'request_counts': {'total': total, 'completed': 0, 'failed': 0}})
        ran = requests if step == 'completed' else requests[:total // 2]
        output = [{'batch_id': name, 'custom_id': r['custom_id'], 'error': None, 'response': {'status_code': 200, 'body': {
            'object': 'list', 'data': [{'object': 'embedding', 'index': 0, 'embedding': vector(r['body']['input'][0])}]}}}
            for r in ran]
        errors = [{'batch_id': name, 'custom_id': r['custom_id'], 'response': None,
                   'error': {'code': 'batch_expired' if step in ('expired', 'partial') else 'batch_cancelled', 'message': 'not run'}}
                  for r in requests[len(ran):]]
        if server.failing and output:
            failed = output.pop(0)
            errors.append({'batch_id': name, 'custom_id': failed['custom_id'], 'error': None,
                           'response': {'status_code': 400, 'message': 'input too long'}})
        server.files[f'file-out-{name[6:]}'] = output
        server.files[f'file-err-{name[6:]}'] = errors
        status = {'cancelled': 'cancelled', 'partial': 'partially_completed'}.get(step, 'completed')
        self.answer(200, {'id': name, 'status': status,
                          'output_file_id': f'file-out-{name[6:]}' if output else None,
                          'error_file_id': f'file-err-{name[6:]}' if errors else None,
                          'request_counts': {'total': total, 'completed': len(output), 'failed': len(errors)}})


class KV:
    def __init__(self):
        self.values, self.refusals, self.refusal, self.skip, self.delete_refusals = {}, 0, 507, 0, 0

    def set(self, key, value, *, kind='string'):
        if '.page-' in key and self.refusals and self.skip:
            self.skip -= 1
        elif '.page-' in key and self.refusals:
            self.refusals -= 1
            raise Refusal(self.refusal, 'store refused')
        self.values[key] = copy.deepcopy(value)

    def delete(self, key, *, kind='string'):
        if '.page-' in key and self.delete_refusals:
            self.delete_refusals -= 1
            raise Refusal(503, 'store unavailable')
        if key not in self.values:
            raise Refusal(404, 'absent')
        del self.values[key]

    def get(self, key, *, kind='string'):
        return copy.deepcopy(self.values[key])

    def list(self):
        return {'json': [{'name': name} for name in self.values]}

    def json(self, key, *operations):
        for operation in operations:
            assert operation['op'] == 'set'
            self.values.setdefault(key, {})[operation['key']] = copy.deepcopy(operation['value'])
        return [{'op': o['op'], 'key': o['key'], 'changed': True} for o in operations]


class Lease:
    def __init__(self, locks, name):
        self.locks, self.name = locks, name

    def release(self):
        self.locks.held.discard(self.name)

    def extend(self, ttl):
        assert self.name in self.locks.held
        self.locks.extended.append(self.name)


class Locks:
    def __init__(self):
        self.held, self.extended = set(), []

    def try_acquire(self, name, *, ttl):
        if name in self.held:
            raise Refusal(409, 'busy')
        self.held.add(name)
        return Lease(self, name)


class Bigfile:
    def __init__(self):
        self.files, self.too_large = {}, False

    def put(self, name, data, *, ttl):
        if self.too_large:
            raise Refusal(413, 'bigfile exceeds 33554432 bytes')
        self.files[name] = (bytes(data), ttl)


class Bus:
    def __init__(self):
        self.sent = []

    def send(self, to, body, **options):
        self.sent.append((to, json.loads(body), options))


class Store:
    """#voyage's own record: its KV, locks and bigfiles, and the bus its updates go out on."""
    def __init__(self):
        self.name = '#voyage@t'
        self.kv, self.locks, self.bigfile, self.bus = KV(), Locks(), Bigfile(), Bus()


class Batch(unittest.TestCase):
    def setUp(self):
        self.server = http.server.ThreadingHTTPServer(('127.0.0.1', 0), Provider)
        server = self.server
        server.uploads, server.submits, server.cancels, server.gets = 0, [], [], []
        server.files, server.batches, server.script = {}, {}, []
        server.upload_status = server.create_status = server.download_status = 200
        server.gone = server.failing = False
        server.slow_poll = 0
        server.cancel_status = 200
        create_connection = socket.create_connection

        def local_only(address, *args, **kwargs):
            if address[0] != '127.0.0.1':
                raise AssertionError('non-loopback test connection refused')
            return create_connection(address, *args, **kwargs)
        for guard in (patch('socket.create_connection', local_only),
                      patch.object(proxy, 'ORIGIN', f'http://127.0.0.1:{server.server_port}')):
            guard.start()
            self.addCleanup(guard.stop)
        thread = threading.Thread(target=server.serve_forever, kwargs={'poll_interval': .01}, daemon=True)
        thread.start()
        self.addCleanup(server.server_close)
        self.addCleanup(thread.join)
        self.addCleanup(server.shutdown)
        self.config = {'model': 'voyage-3.5', 'batch_max_items': 100, 'batch_max_usd': 1, 'batch_poll': 5,
                       'batch_usd_per_mtok': 0.06}
        self.store = Store()
        self.log = io.StringIO()
        self.answers = []

    def call(self, body, caller='#alice@t', replied=True):
        """One message through #voyage's handler; `replied` runs what the kept process does once the answer is sent."""
        envelope = {'from': caller, 'body': body, 'topic': 'jobs', 'tag': 'v1'}
        proxy.AFTER_REPLY.clear()
        with contextlib.redirect_stderr(self.log):
            answer = proxy.handle(Message.received(envelope, None), self.config, KEY, self.store)
        while replied and proxy.AFTER_REPLY:
            proxy.AFTER_REPLY.pop(0)()
        return answer

    def start(self, texts, caller='#alice@t', replied=True, **extra):
        answer = self.call('batch-embed ' + json.dumps({'texts': texts, **extra}), caller, replied)
        if answer.startswith('{'):
            self.answers.append(json.loads(answer))
        return answer

    def poll(self, store=None):
        with contextlib.redirect_stderr(self.log):
            proxy.batches(store or self.store, self.config, KEY, {}).poll()

    def updates(self):
        return self.answers + [body for _, body, _ in self.store.bus.sent]

    def result(self, update, caller='#alice@t'):
        """Every result page of the job, read through batch-get as its caller."""
        items = []
        for page in range(1, update['pages'] + 1):
            answer = json.loads(self.call('batch-get ' + json.dumps({'job': update['job'], 'page': page}), caller=caller))
            self.assertEqual((answer['page'], answer['seq']), (page, update['seq']))
            items += answer['results']
        self.assertEqual(self.store.bigfile.files, {}, 'results are served through batch-get only')
        return items

    def test_one_upload_and_one_batch_and_vectors_in_the_callers_order(self):
        texts = [f'text number {i}' * (i + 1) for i in range(30)]
        first = json.loads(self.start(texts, input_type='document'))
        self.assertEqual((first['seq'], first['state'], first['items']), (1, 'running', 30))
        self.assertEqual((self.server.uploads, len(self.server.submits)), (1, 1))
        request = self.server.submits[0]
        self.assertEqual((request['endpoint'], request['completion_window'], request['request_params']),
                         ('/v1/embeddings', '12h', {'model': 'voyage-3.5', 'input_type': 'document'}))
        self.assertEqual([line['custom_id'] for line in self.server.files[request['input_file_id']]], [f'item-{i}' for i in range(30)])
        self.server.script = ['in_progress', 'completed']
        self.poll()
        self.poll()
        final = self.updates()[-1]
        self.assertEqual((final['state'], final['done'], final['seq']), ('done', 30, 3))
        self.assertEqual([item['answer'] for item in self.result(final)], [vector(text) for text in texts])
        self.assertEqual((self.server.uploads, len(self.server.submits)), (1, 1))

    def test_updates_follow_the_answer_with_an_increasing_seq_and_a_reconnect_gets_the_latest(self):
        job = json.loads(self.start(['a', 'b', 'c', 'd']))['job']
        self.server.script = ['in_progress', 'in_progress', 'completed']
        for _ in range(3):
            self.poll()
        self.assertEqual([u['seq'] for u in self.updates()], [1, 2, 3])
        self.assertTrue(all(to == '#alice@t' and options == {'topic': 'jobs', 'tag': 'v1'} for to, _, options in self.store.bus.sent))
        self.assertEqual(json.loads(self.call('batch-get ' + json.dumps({'job': job}))), self.updates()[-1])
        self.assertEqual(len(self.server.submits), 1)

    def test_a_second_user_can_neither_read_nor_cancel_the_job(self):
        job = json.loads(self.start(['a']))['job']
        for method in ('batch-get', 'batch-cancel'):
            self.assertEqual(self.call(method + ' ' + json.dumps({'job': job}), caller='#bob@t'), f'error: no batch job {job} of yours')
        self.assertEqual(self.server.cancels, [])

    def test_a_restart_resumes_polling_the_same_batch(self):
        self.start(['x', 'y'])
        restarted = Store()
        restarted.kv, restarted.bigfile = self.store.kv, self.store.bigfile
        self.poll(restarted)
        self.assertEqual(restarted.bus.sent[-1][1]['state'], 'done')
        self.assertEqual((self.server.uploads, len(self.server.submits)), (1, 1))

    def test_expiry_drops_the_unrun_texts_with_one_error_naming_each_and_sends_nothing_again(self):
        texts = [f'private text {i}' for i in range(6)]
        self.start(texts)
        self.server.script = ['expired']
        self.poll()
        self.poll()
        final = self.updates()[-1]
        self.assertEqual((final['state'], final['done'], final.get('dropped')), ('done', 3, ['item-3', 'item-4', 'item-5']))
        self.assertEqual([i['outcome'] for i in self.result(final)], ['done'] * 3 + ['dropped'] * 3)
        self.assertIn('dropped unfinished items: item-3, item-4, item-5', self.log.getvalue())
        self.assertNotIn('private text', self.log.getvalue())
        self.assertEqual(len(self.server.submits), 1)

    def test_the_caller_cancels_and_the_unrun_texts_are_dropped(self):
        job = json.loads(self.start(['a', 'b', 'c', 'd']))['job']
        cancelled = json.loads(self.call('batch-cancel ' + json.dumps({'job': job})))
        self.assertEqual((cancelled['state'], cancelled['provider_status']), ('running', 'cancelling'))
        self.assertEqual(self.server.cancels, ['batch-1'])
        self.server.script = ['cancelled']
        self.poll()
        final = self.updates()[-1]
        self.assertEqual((final['provider_status'], final['done'], final.get('dropped')), ('cancelled', 2, ['item-2', 'item-3']))
        self.assertIn('cancel asked by its caller', self.log.getvalue())
        self.assertEqual(self.call('batch-cancel ' + json.dumps({'job': job})), f'error: batch job {job} is done; nothing to cancel')
        self.assertEqual((len(self.server.cancels), len(self.server.submits)), (1, 1))

    def test_a_failed_text_ends_failed_with_the_providers_reason(self):
        self.start(['a', 'b'])
        self.server.failing = True
        self.poll()
        final = self.updates()[-1]
        self.assertEqual((final['done'], final['failed']), (1, 1))
        self.assertEqual(list(final['failed_items'].values()), ['input too long'])

    def test_a_failed_batch_ends_failed(self):
        self.start(['a'])
        self.server.script = ['failed']
        self.poll()
        self.assertEqual(self.updates()[-1]['state'], 'failed')
        self.assertIn('not JSON', self.updates()[-1]['error'])

    def test_an_unread_result_file_is_read_again_next_poll(self):
        self.start(['a'])
        self.server.download_status = 503
        self.poll()
        self.assertEqual(len(self.updates()), 1)
        self.poll()
        self.assertEqual(self.updates()[-1]['state'], 'done')

    def test_a_vanished_batch_interrupts(self):
        self.start(['a'])
        self.server.gone = True
        self.poll()
        self.assertEqual(self.updates()[-1]['state'], 'interrupted')

    def test_a_caller_without_a_role_starts_a_job_and_every_cap_refuses_before_any_provider_call(self):
        self.assertIn('job', json.loads(self.start(['a'], caller='#plain@t')))
        self.server.uploads, self.server.submits = 0, []
        self.config['batch_max_items'] = 2
        self.assertEqual(self.start(['a', 'b', 'c']), 'error: batch of 3 texts is over batch_max_items 2; nothing was sent')
        self.config['batch_max_items'] = 100
        # 400,000 characters ≈ 100,000 tokens × 10 USD per million = 1 USD.
        self.config['batch_usd_per_mtok'], self.config['batch_max_usd'] = 10, 0.5
        self.assertRegex(self.start(['x' * 200000, 'y' * 200000]), r'^error: batch estimate 1\.0000 USD at batch_usd_per_mtok is over batch_max_usd 0\.5')
        self.config['batch_max_usd'] = 1
        for price in (None, float('nan'), 0, float('inf'), True):
            self.config['batch_usd_per_mtok'] = price
            if price is None:
                del self.config['batch_usd_per_mtok']
            self.assertTrue(self.start(['a']).startswith('error: batch-embed needs Configuration batch_usd_per_mtok'), price)
        self.config['batch_usd_per_mtok'] = 0.06
        self.config['batch_max_items'] = 5000
        self.assertRegex(self.start(['t'] * 2000), r'^error: 2000 vectors of 1024 numbers would not fit one 32 MiB result')
        self.assertIn('job', json.loads(self.start(['t'] * 2000, output_dimension=256)))
        self.assertEqual((self.server.uploads, len(self.server.submits)), (1, 1), 'only the last job reached Voyage')

    def test_an_upload_refusal_sends_no_batch_and_a_create_refusal_is_the_answer(self):
        self.server.upload_status = 413
        self.assertEqual(self.start(['a']), 'error: 413 upload refused')
        self.assertEqual(self.server.submits, [])
        self.server.upload_status, self.server.create_status = 200, 400
        self.assertEqual(self.start(['a']), 'error: 400 model has no batch support')
        self.assertEqual(self.updates(), [])

    def test_a_create_answered_with_a_server_error_is_unknown_and_never_resent(self):
        self.server.create_status = 502
        answer = self.start(['a'])
        self.assertEqual(self.updates()[-1:] and self.updates()[-1]['state'], 'unknown', answer)
        job = json.loads(answer)['job']
        self.poll()
        self.assertEqual(json.loads(self.call('batch-get ' + json.dumps({'job': job})))['state'], 'unknown')
        self.assertEqual(len(self.server.submits), 1)

    def test_no_update_overtakes_the_answer_and_a_lost_answer_is_polled_after_the_lease(self):
        job = json.loads(self.start(['a'], replied=False))['job']
        self.poll()
        self.assertEqual(self.store.bus.sent, [])
        proxy.AFTER_REPLY.clear()  # the answer was never sent
        self.store.kv.values[job]['created'] -= 121
        self.poll()
        self.assertEqual(self.updates()[-1]['state'], 'done')

    def test_the_kept_process_answers_first_acks_and_polls_between_messages(self):
        events = []
        store = self.store
        store.bus.send = lambda to, body, **options: events.append(('send', json.loads(body)))
        queue = [{'message_id': 'm1', 'from': '#alice@t', 'body': 'batch-embed ' + json.dumps({'texts': ['a', 'b']})}]

        class Bus:
            name = '#voyage@t'

            def record(self, name):
                return store

            def consume(self, *, wait, share):
                if not queue:
                    os.kill(os.getpid(), signal.SIGTERM)
                    return None
                return Message.received(queue.pop(0), self)

            def reply(self, message, body):
                events.append(('reply', json.loads(body)))

            def done(self, message):
                events.append(('done', None))
        handlers = {n: signal.getsignal(n) for n in (signal.SIGTERM, signal.SIGINT, signal.SIGHUP)}
        self.addCleanup(lambda: [signal.signal(n, h) for n, h in handlers.items()])
        with contextlib.redirect_stderr(self.log):
            proxy.serve(Bus(), self.config, KEY)
        self.assertEqual([kind for kind, _ in events], ['reply'])
        job = events[0][1]['job']
        self.assertTrue(store.kv.values[job]['acked'])
        store.kv.values[job]['created'] -= 1  # a later process start polls it
        with contextlib.redirect_stderr(self.log):
            proxy.serve(Bus(), self.config, KEY)
        self.assertEqual(events[-1][0], 'send')
        self.assertEqual(events[-1][1]['state'], 'done')

    def serve_one(self, body):
        """One message through a kept #voyage process: what it answered, and how many seconds it took."""
        events, store = [], self.store
        queue = [{'message_id': 'm1', 'from': '#rag@t', 'body': body}]

        class Bus:
            name = '#voyage@t'

            def record(self, name):
                return store

            def consume(self, *, wait, share):
                if not queue:
                    os.kill(os.getpid(), signal.SIGTERM)
                    return None
                return Message.received(queue.pop(0), self)

            def reply(self, message, text):
                events.append((time.monotonic(), text))

            def done(self, message):
                pass
        handlers = {n: signal.getsignal(n) for n in (signal.SIGTERM, signal.SIGINT, signal.SIGHUP)}
        self.addCleanup(lambda: [signal.signal(n, h) for n, h in handlers.items()])
        began = time.monotonic()
        with contextlib.redirect_stderr(self.log):
            proxy.serve(Bus(), self.config, KEY)
        return events[0][1], events[0][0] - began

    def test_a_live_embed_is_answered_at_once_while_the_other_process_is_mid_poll(self):
        job = json.loads(self.start(['a']))['job']
        self.store.kv.values[job]['created'] -= 1
        self.server.slow_poll = 3  # a slow Voyage: any poll in this process would hold the embed back 3 s
        mid_poll = self.store.locks.try_acquire(proxy.POLL_LOCK, ttl=120)  # the other process's tick
        answer, took = self.serve_one('embed hello')
        self.assertIn('0.25', answer)
        self.assertLess(took, 1.5, 'the embed waited behind a poll')
        self.assertFalse([g for g in self.server.gets if g.startswith('/v1/batches/')], 'this process polled')
        mid_poll.release()

    def test_one_tick_polls_every_job_renewing_its_lock_and_lets_go(self):
        for _ in range(2):
            self.start(['a'])
        self.assertTrue(proxy.poll_tick(self.store, proxy.batches(self.store, self.config, KEY, {})))
        self.assertEqual(self.store.locks.extended, [proxy.POLL_LOCK] * 2)
        self.assertEqual(self.store.locks.held, set())
        self.assertEqual([u['state'] for u in self.updates()[2:]], ['done', 'done'])

    def test_a_batch_runs_only_the_model_its_rate_prices(self):
        self.assertEqual(self.start(['a'], model='voyage-3-large'),
                         'error: batch-embed runs only the Configuration model voyage-3.5, the one batch_usd_per_mtok prices; nothing was sent')
        self.assertEqual((self.server.uploads, self.server.submits), (0, []))
        self.assertIn('job', json.loads(self.start(['a'], model='voyage-3.5')))
        self.config['model'] = 'voyage-3-large'
        self.assertIn('job', json.loads(self.start(['a'])))
        self.assertEqual([r['request_params']['model'] for r in self.server.submits], ['voyage-3.5', 'voyage-3-large'])

    def test_the_raw_request_never_reaches_voyages_batch_or_file_endpoints(self):
        self.start(['a'])
        before = (self.server.uploads, len(self.server.submits), list(self.server.gets))
        for body in ('request /v1/batches {"endpoint":"/v1/embeddings"}', 'request /v1/batches/batch-1/cancel {}',
                     'request /v1/files {}', 'request /v1/Files/file-in-1/content {}',
                     json.dumps({'method': 'request', 'path': '/v1/batches/batch-1/cancel', 'body': '{}'})):
            self.assertEqual(self.call(body), 'error: request does not reach /v1/batches or /v1/files; '
                                              'use batch-embed, batch-get or batch-cancel', body)
        self.assertEqual((self.server.uploads, len(self.server.submits), self.server.gets, self.server.cancels), before + ([],))
        self.assertIn('0.25', self.call('request /v1/embeddings {"input":"x","model":"voyage-3.5"}'))

    def test_a_result_file_over_the_read_limit_ends_the_job_failed(self):
        import batch
        self.start(['a', 'b'])
        with patch.object(batch, 'DOWNLOAD_MAX', 40):
            self.poll()
            final = self.updates()[-1]
            self.assertEqual(final['state'], 'failed')
            self.assertEqual(final['error'], 'the output file exceeds 40 bytes')
            self.poll()
        self.assertEqual(len([g for g in self.server.gets if g.endswith('/content')]), 1, 'not downloaded again')

    def test_a_cancel_answered_with_a_server_error_is_unknown_and_polling_resolves_it(self):
        job = json.loads(self.start(['a', 'b', 'c', 'd']))['job']
        self.server.cancel_status = 502
        self.assertEqual(self.call('batch-cancel ' + json.dumps({'job': job})), 'error: cancel outcome unknown; batch-get will show it')
        self.assertIn('cancel outcome unknown', self.log.getvalue())
        self.assertEqual(self.store.bus.sent, [])
        self.server.script = ['cancelled']  # the cancel was taken after all
        self.poll()
        final = self.updates()[-1]
        self.assertEqual((final['state'], final['provider_status'], final['done']), ('done', 'cancelled', 2))
        self.assertEqual(json.loads(self.call('batch-get ' + json.dumps({'job': job})))['seq'], final['seq'])

    def test_a_cancel_the_provider_refuses_leaves_the_job_running(self):
        job = json.loads(self.start(['a']))['job']
        self.server.cancel_status = 400
        self.assertEqual(self.call('batch-cancel ' + json.dumps({'job': job})),
                         'error: the provider refused the cancel: 400 cancel trouble; the job runs on')
        self.assertEqual(json.loads(self.call('batch-get ' + json.dumps({'job': job})))['state'], 'running')

    def test_results_come_in_pages_through_batch_get_to_their_caller_only(self):
        import batch_runner
        texts = [f'text {i}' * (i + 1) for i in range(9)]
        job = json.loads(self.start(texts))['job']
        with patch.object(batch_runner, 'PAGE_BYTES', 150):
            self.poll()
        final = self.updates()[-1]
        self.assertGreater(final['pages'], 2)
        self.assertEqual([i['item'] for i in self.result(final)], list(range(9)), 'pages in the caller order, none lost')
        self.assertEqual([i['answer'] for i in self.result(final)], [vector(t) for t in texts])
        page = json.dumps({'job': job, 'page': 1})
        self.assertEqual(self.call('batch-get ' + page, caller='#bob@t'), f'error: no batch job {job} of yours')
        self.assertEqual(self.call('batch-get ' + json.dumps({'job': job, 'page': final['pages'] + 1})),
                         f"error: batch job {job} has {final['pages']} result pages")
        for bad in (0, -1, '1', 1.0, True):
            self.assertEqual(self.call('batch-get ' + json.dumps({'job': job, 'page': bad})),
                             'error: batch-get takes a job name and an optional page, a whole number from 1', bad)
        self.assertEqual(self.call('batch-cancel ' + page), 'error: batch-cancel takes exactly a job name')

    def test_an_answer_too_large_for_any_page_fails_that_item_alone(self):
        import batch_runner
        self.start(['a', 'b' * 3000])
        with patch.object(batch_runner, 'PAGE_BYTES', 120):
            self.poll()
        final = self.updates()[-1]
        self.assertEqual((final['done'], final['failed'], final.get('failed_items')), (1, 1, {'item-1': 'its answer exceeds 120 bytes'}))
        self.assertEqual([i['outcome'] for i in self.result(final)], ['done', 'failed'])

    def test_results_are_removed_a_week_after_the_job_finished(self):
        import batch_runner
        job = json.loads(self.start(['a', 'b', 'c']))['job']
        with patch.object(batch_runner, 'PAGE_BYTES', 120):
            self.poll()
        pages = self.updates()[-1]['pages']
        self.poll()
        self.assertEqual(len([k for k in self.store.kv.values if '.page-' in k]), pages, 'kept within the week')
        self.store.kv.values[job]['finished'] -= batch_runner.RESULT_TTL + 1
        self.assertEqual(self.call('batch-get ' + json.dumps({'job': job, 'page': 1})),
                         f'error: batch job {job} has no results to read; they were kept a week',
                         'past its week a page is refused before any poll removes it')
        self.poll()
        self.assertEqual([k for k in self.store.kv.values if '.page-' in k], [])
        state = json.loads(self.call('batch-get ' + json.dumps({'job': job})))
        self.assertEqual((state['state'], state.get('pages'), state['expired']), ('done', None, True))
        self.assertEqual(self.call('batch-get ' + json.dumps({'job': job, 'page': 1})),
                         f'error: batch job {job} has no results to read; they were kept a week')
        self.assertIn('results removed a week after the job finished', self.log.getvalue())

    def test_the_package_ships_the_batch_code(self):
        self.assertIn('install -m 0644 "$here/batch.py"', (HERE / 'package.sh').read_text())
        self.assertIn('batch_runner.py', (HERE / 'package.sh').read_text())

    def test_a_status_this_agent_does_not_know_is_logged_until_it_names_a_result_file(self):
        self.start(['a', 'b'])
        self.server.script = ['mystery', 'partial']
        self.poll()
        self.assertEqual(len(self.updates()), 1)
        self.assertIn("Voyage batch status 'mystery' is not one this agent knows, asking again next time", self.log.getvalue())
        self.poll()
        final = self.updates()[-1]
        self.assertEqual((final['state'], final['provider_status'], final['done'], final.get('dropped')),
                         ('done', 'partially_completed', 1, ['item-1']))

    def test_a_lost_answer_can_still_be_cancelled_after_the_lease_time(self):
        job = json.loads(self.start(['a', 'b'], replied=False))['job']
        proxy.AFTER_REPLY.clear()
        self.assertEqual(self.call('batch-cancel ' + json.dumps({'job': job})), f'error: batch job {job} is starting; ask again in a minute')
        self.store.kv.values[job]['created'] -= 121
        answer = self.call('batch-cancel ' + json.dumps({'job': job}))
        self.assertTrue(answer.startswith('{'), answer)
        self.assertEqual(json.loads(answer)['provider_status'], 'cancelling')
        self.assertEqual((self.server.cancels, self.store.bus.sent), (['batch-1'], []), 'the answer carries the cancel; no update before it')

    def test_a_job_finished_while_its_cancel_waits_for_the_lock_is_not_cancelled(self):
        job = json.loads(self.start(['a']))['job']
        take = self.store.locks.try_acquire

        def finish_first(name, *, ttl):
            self.store.locks.try_acquire = take
            self.poll()  # a poll in the other process finishes the job just before the cancel gets the lease
            return take(name, ttl=ttl)
        self.store.locks.try_acquire = finish_first
        self.assertEqual(self.call('batch-cancel ' + json.dumps({'job': job})), f'error: batch job {job} is done; nothing to cancel')
        self.assertEqual(self.server.cancels, [])

    def test_results_over_the_stores_limits_end_the_job_with_the_reason(self):
        self.start(['a'])
        self.store.kv.refusals, self.store.kv.refusal = 1, 413
        self.poll()
        final = self.updates()[-1]
        self.assertEqual(final['state'], 'failed')
        self.assertEqual(final['error'], "result page 1 of 1 exceeds the store's limits")
        self.poll()
        self.assertEqual(len([g for g in self.server.gets if g.endswith('/content')]), 1, 'not downloaded again')

    def test_a_later_page_over_the_stores_limits_takes_the_earlier_pages_with_it(self):
        import batch_runner
        self.start(['a', 'b', 'c'])
        self.store.kv.refusals, self.store.kv.refusal, self.store.kv.skip = 1, 413, 1
        with patch.object(batch_runner, 'PAGE_BYTES', 120):
            self.poll()
        final = self.updates()[-1]
        self.assertEqual(final['state'], 'failed')
        self.assertTrue(final['error'].startswith('result page 2 of '), final['error'])
        self.assertEqual([k for k in self.store.kv.values if '.page-' in k], [], 'no page is left that no state names')

    def test_a_refused_delete_of_an_unnamed_page_is_retried_by_the_next_poll(self):
        import batch_runner
        job = json.loads(self.start(['a', 'b', 'c']))['job']
        self.store.kv.refusals, self.store.kv.refusal, self.store.kv.skip = 1, 413, 1
        self.store.kv.delete_refusals = 1
        with patch.object(batch_runner, 'PAGE_BYTES', 120):
            self.poll()
        self.assertEqual(self.updates()[-1]['state'], 'failed')
        self.assertEqual(len([k for k in self.store.kv.values if '.page-' in k]), 1, 'the refused delete left page 1')
        self.assertEqual(self.store.kv.values[job]['orphan_pages'], 1)
        self.poll()
        self.assertEqual([k for k in self.store.kv.values if '.page-' in k], [], 'the next poll removed it')
        self.assertEqual(self.store.kv.values[job]['orphan_pages'], 0)
        self.assertNotIn('orphan_pages', json.loads(self.call('batch-get ' + json.dumps({'job': job}))))

    def test_a_page_is_cut_at_its_exact_stored_size(self):
        import batch_runner
        limit = batch_runner.PAGE_BYTES
        def item(n, size):
            body = {'item': n, 'outcome': 'done', 'answer': ''}
            body['answer'] = 'x' * (size - len(json.dumps(body).encode()))
            return body
        whole = item(0, limit - batch_runner.PAGE_ENVELOPE)
        self.assertEqual(batch_runner.page_bytes([whole]), limit)
        self.assertEqual(batch_runner.pages([whole]), [[whole]], 'a page of exactly the limit is kept')
        over = item(0, limit - batch_runner.PAGE_ENVELOPE + 1)
        self.assertEqual(batch_runner.pages([over])[0][0]['outcome'], 'failed', 'one byte over fails the item')
        half = (limit - batch_runner.PAGE_ENVELOPE - batch_runner.ITEM_SEPARATOR) // 2
        pair = [item(0, half), item(1, limit - batch_runner.PAGE_ENVELOPE - batch_runner.ITEM_SEPARATOR - half)]
        self.assertEqual(batch_runner.page_bytes(pair), limit)
        self.assertEqual(len(batch_runner.pages(pair)), 1, 'two items filling the page exactly share it')
        pair[1] = item(1, len(json.dumps(pair[1]).encode()) + 1)
        cut = batch_runner.pages(pair)
        self.assertEqual(len(cut), 2, 'one byte more starts a second page')
        self.assertTrue(all(batch_runner.page_bytes(page) <= limit for page in cut))

    def test_a_page_of_line_separators_is_sized_as_the_daemon_stores_it(self):
        import batch_runner
        # core/kv.go escapes U+2028 and U+2029 as six bytes each, where UTF-8 takes three.
        answers = [{'item': n, 'outcome': 'done', 'answer': '\u2028\u2029' * 20000} for n in range(12)]
        def stored(page):
            return len(json.dumps({'items': page}, ensure_ascii=True, separators=(',', ':')).encode())
        cut = batch_runner.pages(answers)
        self.assertGreater(len(cut), 1)
        self.assertTrue(all(stored(page) <= batch_runner.PAGE_BYTES for page in cut), [stored(p) for p in cut])
        self.assertEqual([i['item'] for page in cut for i in page], list(range(12)))

    def test_the_size_cap_holds_a_realistic_full_result(self):
        import batch
        import random as rnd
        r = rnd.Random(7)
        texts = batch.RESULT_MAX // (1024 * batch.FLOAT_BYTES)
        row = {'item': 0, 'outcome': 'done', 'answer': [r.gauss(0, 0.03) for _ in range(1024)]}
        size = len(json.dumps({'job': 'batch-0123456789abcdef', 'model': 'voyage-3.5', 'items': [row] * texts}).encode())
        self.assertLess(size, batch.RESULT_MAX, 'the largest job the cap admits still fits one bigfile')



if __name__ == '__main__':
    unittest.main()
