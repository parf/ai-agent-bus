"""BAT1 acceptance against a fixture OpenRouter batch API on loopback: no network and no paid call."""
import contextlib
import copy
import http.server
import importlib.util
import io
import json
from pathlib import Path
import random
import re
import socket
import threading
import unittest
from unittest.mock import patch

HERE = Path(__file__).resolve().parent
spec = importlib.util.spec_from_file_location('proxy', HERE / 'ai.py')
proxy = importlib.util.module_from_spec(spec)
spec.loader.exec_module(proxy)
from agent_bus.message import Message
from agent_bus.errors import Refusal
import os
import signal

KEY = 'private-credential-for-fixtures'
MODEL = 'fixture/batch-model'


class Provider(http.server.BaseHTTPRequestHandler):
    """OpenRouter's batch API as its docs describe it: POST /batches answers 202 with an id, GET /batches/{id}
    answers the status and, once completed, every result inline and out of order, matched by custom_id."""

    def log_message(self, *_):
        pass

    def answer(self, status, value):
        raw = json.dumps(value).encode()
        self.send_response(status)
        self.send_header('Content-Length', str(len(raw)))
        self.end_headers()
        self.wfile.write(raw)

    def do_GET(self):
        server = self.server
        server.gets.append(self.path)
        if self.path == f'/v1/models/{MODEL}/endpoints':
            return self.answer(200, {'data': {'id': MODEL, 'endpoints': [
                {'pricing': {'prompt': server.price, 'completion': '0.000002'}},
                {'pricing': {'prompt': '0.0000005', 'completion': '0.000004'}}]}})
        match = re.fullmatch(r'/v1/batches/(batch_[0-9]+)', self.path)
        if not match or match.group(1) not in server.batches:
            return self.answer(404, {'error': {'message': 'not found'}})
        if server.gone:
            return self.answer(410, {'error': {'message': 'gone'}})
        requests = server.batches[match.group(1)]
        step = server.script.pop(0) if server.script else 'completed'
        ids = [r['custom_id'] for r in requests]
        if step == 'in_progress':
            return self.answer(200, {'id': match.group(1), 'status': 'in_progress', 'results': None,
                                     'request_counts': {'total': len(ids), 'completed': len(ids) // 2, 'failed': 0}})
        answered = ids if step == 'completed' else ids[:len(ids) // 2]
        results = [{'custom_id': r['custom_id'], 'response': {'status_code': 200, 'body': {'choices': [
            {'message': {'content': 'answer to ' + r['body']['messages'][1]['content']}}]}}, 'error': None}
            for r in requests if r['custom_id'] in answered]
        if server.failing and results:
            results[0] = {'custom_id': results[0]['custom_id'], 'response': None, 'error': {'message': 'max_tokens too large'}}
        random.Random(len(results)).shuffle(results)
        self.answer(200, {'id': match.group(1), 'status': step, 'results': results,
                          'request_counts': {'total': len(ids), 'completed': len(results), 'failed': 0}})

    def do_POST(self):
        server = self.server
        body = json.loads(self.rfile.read(int(self.headers['Content-Length'])))
        if self.path != '/v1/batches':
            return self.answer(404, {'error': {'message': 'not found'}})
        server.submits.append(body)
        if server.refuse:
            return self.answer(400, {'error': {'message': 'model has no batch variant'}})
        if server.broken:
            return self.answer(502, {'error': {'message': 'upstream error'}})
        name = f'batch_{len(server.submits)}'
        server.batches[name] = body['requests']
        self.answer(202, {'id': name, 'object': 'batch', 'status': 'validating', 'results': None})


class KV:
    def __init__(self):
        self.values, self.refusals, self.refusal = {}, 0, 507

    def set(self, key, value, *, kind='string'):
        if '.page-' in key and self.refusals:
            self.refusals -= 1
            raise Refusal(self.refusal, 'store refused')
        self.values[key] = copy.deepcopy(value)

    def delete(self, key, *, kind='string'):
        if key not in self.values:
            raise Refusal(404, 'absent')
        del self.values[key]

    def get(self, key, *, kind='string'):
        return copy.deepcopy(self.values[key])

    def list(self):
        return {'json': [{'name': name} for name in self.values]}

    def json(self, key, *operations):
        """The daemon's atomic JSON edit, as far as set goes."""
        for operation in operations:
            assert operation['op'] == 'set'
            self.values.setdefault(key, {})[operation['key']] = copy.deepcopy(operation['value'])
        return [{'op': o['op'], 'key': o['key'], 'changed': True} for o in operations]


class Lease:
    def __init__(self, locks, name):
        self.locks, self.name = locks, name

    def release(self):
        self.locks.held.discard(self.name)


class Locks:
    def __init__(self):
        self.held = set()

    def try_acquire(self, name, *, ttl):
        if name in self.held:
            raise Refusal(409, 'busy')
        self.held.add(name)
        return Lease(self, name)


class Bigfile:
    def __init__(self):
        self.files, self.refusals = {}, 0

    def put(self, name, data, *, ttl):
        if self.refusals:
            self.refusals -= 1
            raise Refusal(507, 'bigfile store full')
        self.files[name] = (bytes(data), ttl)


class Bus:
    def __init__(self):
        self.sent = []

    def send(self, to, body, **options):
        self.sent.append((to, json.loads(body), options))


class Store:
    """#ai's own record: its KV, locks and bigfiles, and the bus its updates go out on."""
    def __init__(self):
        self.name = '#ai@t'
        self.kv, self.locks, self.bigfile, self.bus = KV(), Locks(), Bigfile(), Bus()


class Batch(unittest.TestCase):
    def setUp(self):
        self.server = http.server.ThreadingHTTPServer(('127.0.0.1', 0), Provider)
        self.server.submits, self.server.batches, self.server.gets, self.server.script = [], {}, [], []
        self.server.refuse = self.server.gone = self.server.failing = self.server.broken = False
        self.server.price = '0.000001'
        create_connection = socket.create_connection

        def local_only(address, *args, **kwargs):
            if address[0] != '127.0.0.1':
                raise AssertionError('non-loopback test connection refused')
            return create_connection(address, *args, **kwargs)
        guard = patch('socket.create_connection', local_only)
        guard.start()
        self.addCleanup(guard.stop)
        thread = threading.Thread(target=self.server.serve_forever, kwargs={'poll_interval': .01}, daemon=True)
        thread.start()
        self.addCleanup(self.server.server_close)
        self.addCleanup(thread.join)
        self.addCleanup(self.server.shutdown)
        self.config = {'model': MODEL, 'base_url': f'http://127.0.0.1:{self.server.server_port}/v1',
                       'batch_max_items': 100, 'batch_max_usd': 5, 'batch_poll': 5}
        self.store = Store()
        self.log = io.StringIO()
        self.answers = []

    def call(self, body, caller='#alice@t', replied=True, **route):
        """One message through #ai's handler; `replied` runs what the kept process does once the answer is sent."""
        envelope = {'from': caller, 'body': body, 'roles': [], 'topic': 'jobs', 'tag': 'b1', **route}
        proxy.AFTER_REPLY.clear()
        with contextlib.redirect_stderr(self.log):
            answer = proxy.handle(Message.received(envelope, None), self.config, KEY, self.store, None)
        while replied and proxy.AFTER_REPLY:
            proxy.AFTER_REPLY.pop(0)()
        return answer

    def start(self, items, caller='#alice@t', replied=True, **extra):
        """The answer to batch: the job's first state, which the caller sees before any update."""
        answer = self.call('batch ' + json.dumps({'prompt': 'Classify the review.', 'items': items, **extra}), caller, replied)
        if answer.startswith('{'):
            self.answers.append(json.loads(answer))
        return answer

    def poll(self, store=None):
        """One poll by a kept process: `store` is the same record seen from a restarted process."""
        with contextlib.redirect_stderr(self.log):
            proxy.batches(store or self.store, self.config, KEY, {}).poll()

    def updates(self):
        """Every state the caller saw: the batch answers, then the updates the poller sent."""
        return self.answers + [body for _, body, _ in self.store.bus.sent]

    def results(self, job, caller='#alice@t'):
        """Every result page of the job, read through batch-get as its caller."""
        state = json.loads(self.call('batch-get ' + json.dumps({'job': job}), caller=caller))
        items = []
        for page in range(1, state['pages'] + 1):
            answer = json.loads(self.call('batch-get ' + json.dumps({'job': job, 'page': page}), caller=caller))
            self.assertEqual(answer['page'], page)
            items += answer['results']
        return items

    def test_one_submit_and_results_in_the_callers_order(self):
        items = [f'review {i}' for i in range(20)]
        answer = json.loads(self.start(items))
        job = answer['job']
        self.assertEqual(len(self.server.submits), 1, 'exactly one provider batch')
        sent = self.server.submits[0]
        self.assertEqual((sent['endpoint'], sent['model'], len(sent['requests'])), ('/v1/chat/completions', MODEL, 20))
        self.assertEqual(list(sent)[-1], 'requests', 'requests come last: OpenRouter reads the body as a stream')
        self.server.script = ['in_progress', 'completed']
        self.poll()
        self.poll()
        final = self.updates()[-1]
        self.assertEqual((final['job'], final['state'], final['done'], final['waiting']), (job, 'done', 20, 0))
        self.assertEqual([i['answer'] for i in self.results(job)], ['answer to ' + item for item in items])
        self.assertEqual(self.store.bigfile.files, {}, 'results are served through batch-get only')
        self.assertEqual(len(self.server.submits), 1)

    def test_updates_name_the_job_with_an_increasing_seq_and_the_whole_state(self):
        job = json.loads(self.start(['a', 'b', 'c', 'd']))['job']
        self.server.script = ['in_progress', 'in_progress', 'completed']
        for _ in range(3):
            self.poll()
        updates = self.updates()
        self.assertEqual([u['seq'] for u in updates], [1, 2, 3], 'one update per state change, none for a repeat')
        self.assertTrue(all(u['job'] == job for u in updates))
        self.assertEqual([(u['state'], u['provider_status']) for u in updates],
                         [('running', 'validating'), ('running', 'in_progress'), ('done', 'completed')])
        self.assertEqual({k: updates[1][k] for k in ('items', 'done', 'failed', 'waiting')}, {'items': 4, 'done': 2, 'failed': 0, 'waiting': 2})
        self.assertTrue(all(to == '#alice@t' and options == {'topic': 'jobs', 'tag': 'b1'} for to, _, options in self.store.bus.sent))
        # A reconnect asks for the job by name and gets the latest state, with no second submit.
        latest = json.loads(self.call(json.dumps({'method': 'batch-get', 'job': job})))
        self.assertEqual(latest, updates[-1])
        self.assertEqual(len(self.server.submits), 1)

    def test_a_second_user_cannot_read_the_job(self):
        job = json.loads(self.start(['a']))['job']
        self.assertEqual(self.call('batch-get ' + json.dumps({'job': job}), caller='#bob@t'), f'error: no batch job {job} of yours')
        self.assertEqual(json.loads(self.call('batch-get ' + json.dumps({'job': job})))['job'], job)

    def test_a_restart_resumes_polling_the_same_provider_batch(self):
        items = ['x', 'y', 'z']
        self.start(items)
        restarted = Store()
        restarted.kv, restarted.bigfile = self.store.kv, self.store.bigfile
        self.server.script = ['completed']
        self.poll(restarted)
        final = restarted.bus.sent[-1][1]
        self.assertEqual((final['state'], final['done']), ('done', 3))
        self.assertEqual(len(self.server.submits), 1, 'the restart polls; it never submits again')

    def test_expiry_drops_the_unfinished_items_with_an_error_naming_each_and_resubmits_nothing(self):
        items = [f'item text {i}' for i in range(6)]
        self.start(items)
        self.server.script = ['expired']
        self.poll()
        self.poll()
        final = self.updates()[-1]
        self.assertEqual((final['state'], final['provider_status'], final['done']), ('done', 'expired', 3))
        self.assertEqual(final['dropped'], ['item-3', 'item-4', 'item-5'])
        result = self.results(final['job'])
        self.assertEqual([i['outcome'] for i in result], ['done'] * 3 + ['dropped'] * 3)
        self.assertEqual([i['answer'] for i in result[:3]], ['answer to ' + t for t in items[:3]])
        self.assertIn('dropped unfinished items: item-3, item-4, item-5', self.log.getvalue())
        self.assertNotIn('item text', self.log.getvalue(), 'the log names items, never their text')
        self.assertEqual(len(self.server.submits), 1)

    def test_a_provider_cancel_is_handled_as_expiry(self):
        self.start(['a', 'b'])
        self.server.script = ['cancelled']
        self.poll()
        self.assertEqual(self.updates()[-1]['dropped'], ['item-1'])

    def test_a_failed_request_ends_failed_with_the_providers_reason(self):
        self.start(['a', 'b'])
        self.server.failing = True
        self.poll()
        final = self.updates()[-1]
        self.assertEqual((final['done'], final['failed']), (1, 1))
        self.assertEqual(list(final['failed_items'].values()), ['max_tokens too large'])

    def test_a_caller_without_a_role_starts_a_job_and_a_job_over_the_caps_is_refused_before_any_call(self):
        self.assertIn('job', json.loads(self.start(['a'], caller='#plain@t')))
        self.server.submits.clear()
        self.server.gets.clear()
        self.config['batch_max_items'] = 3
        self.assertEqual(self.start(['a', 'b', 'c', 'd']), 'error: batch of 4 items is over batch_max_items 3; nothing was sent')
        self.assertEqual((self.server.submits, self.server.gets), ([], []), 'refused before any provider call')
        # 3 items × 1000 max_tokens × 0.000004 USD (the dearest endpoint's output, list price) = 0.012 USD.
        self.config['batch_max_usd'] = 0.01
        self.assertRegex(self.start(['a', 'b', 'c'], max_tokens=1000), r'^error: batch estimate 0\.0120 USD at list price is over batch_max_usd 0\.01')
        self.assertEqual(self.server.submits, [], 'the estimate refuses before the submit')
        del self.config['batch_max_usd']
        self.assertEqual(self.start(['a']), 'error: batch needs Configuration batch_max_items and batch_max_usd, positive finite numbers')

    def test_a_model_without_a_batch_variant_gets_the_providers_refusal(self):
        self.server.refuse = True
        self.assertEqual(self.start(['a']), 'error: 400 model has no batch variant')
        self.assertEqual(self.updates(), [], 'the refusal is the answer; no update follows')
        self.assertEqual([job['state'] for job in self.store.kv.values.values()], ['failed'])
        self.poll()
        self.assertEqual(len(self.server.submits), 1)

    def test_a_restart_between_record_and_batch_id_is_unknown_and_never_resent(self):
        from batch_job import Jobs
        pending = Jobs(self.store.kv, lambda _: None).create('#alice@t', {'to': '#alice@t'}, MODEL, 2)
        self.poll()
        self.assertEqual(json.loads(self.call('batch-get ' + json.dumps({'job': pending['job']})))['state'], 'submitting',
                         'a submit younger than its lease may still be in flight in the other process')
        record = self.store.kv.values[pending['job']]
        record['created'] -= 121
        self.poll()
        self.assertEqual(json.loads(self.call('batch-get ' + json.dumps({'job': pending['job']})))['state'], 'unknown')
        self.poll()
        self.assertEqual(self.server.submits, [])

    def test_a_job_another_process_holds_is_left_alone_and_a_vanished_batch_interrupts(self):
        job = json.loads(self.start(['a']))['job']
        self.store.locks.held.add(job)
        self.poll()
        self.assertEqual([u['seq'] for u in self.updates()], [1], 'locked elsewhere: not polled here')
        self.store.locks.held.clear()
        self.server.gone = True
        self.poll()
        self.assertEqual(self.updates()[-1]['state'], 'interrupted')

    def test_the_kept_process_polls_running_jobs_between_messages(self):
        job = json.loads(self.start(['a', 'b']))['job']
        self.server.script = ['completed']
        store = self.store

        class Bus:
            name = '#ai@t'

            def record(self, name):
                return store

            def consume(self, *, wait, share):
                os.kill(os.getpid(), signal.SIGTERM)
                return None
        handlers = {n: signal.getsignal(n) for n in (signal.SIGTERM, signal.SIGINT, signal.SIGHUP)}
        self.addCleanup(lambda: [signal.signal(n, h) for n, h in handlers.items()])
        with contextlib.redirect_stderr(self.log):
            self.assertEqual(proxy.serve(Bus(), self.config, KEY, None), 0)
        self.assertEqual((self.updates()[-1]['job'], self.updates()[-1]['state']), (job, 'done'))
        self.assertEqual(len(self.server.submits), 1)

    def test_a_lock_that_cannot_be_taken_is_logged_and_the_job_waits(self):
        job = json.loads(self.start(['a']))['job']
        self.store.locks.try_acquire = lambda name, *, ttl: (_ for _ in ()).throw(Refusal(403, 'forbidden'))
        self.poll()
        self.assertEqual(len(self.updates()), 1)
        self.assertIn(f'batch {job}: lock not taken, polling it later: Refusal 403', self.log.getvalue())

    def test_a_submit_answered_with_a_server_error_is_unknown_and_never_resent(self):
        self.server.broken = True
        answer = self.start(['a'])
        self.assertEqual(self.updates()[-1]['state'], 'unknown', 'a 5xx does not prove nothing was taken or billed')
        job = json.loads(answer)['job']
        self.server.broken = False
        self.poll()
        self.assertEqual(json.loads(self.call('batch-get ' + json.dumps({'job': job})))['state'], 'unknown')
        self.assertEqual(len(self.server.submits), 1)

    def test_a_final_job_is_not_locked_on_a_poll(self):
        self.start(['a'])
        self.poll()
        taken = []
        acquire = self.store.locks.try_acquire
        self.store.locks.try_acquire = lambda name, *, ttl: taken.append(name) or acquire(name, ttl=ttl)
        self.poll()
        self.assertEqual(taken, [])

    def test_a_provider_call_ends_before_the_job_lease(self):
        import inspect
        import batch
        import provider_http
        ceiling = inspect.signature(provider_http.arm_deadline).parameters['ceiling'].default
        self.assertLess(ceiling, batch.LOCK_TTL, 'a poll or submit must end while its job is still locked')

    def test_the_batch_answer_reaches_the_caller_before_any_update_through_the_kept_process(self):
        events = []
        store = self.store
        store.bus.send = lambda to, body, **options: events.append(('send', json.loads(body)))
        envelope = {'message_id': 'm1', 'from': '#alice@t', 'roles': [], 'topic': 'jobs', 'tag': 'b1',
                    'body': 'batch ' + json.dumps({'prompt': 'Classify.', 'items': ['a', 'b']})}

        class Bus:
            name = '#ai@t'
            queue = [envelope]

            def record(self, name):
                return store

            def consume(self, *, wait, share):
                if not self.queue:
                    os.kill(os.getpid(), signal.SIGTERM)
                    return None
                return Message.received(self.queue.pop(0), self)

            def reply(self, message, body):
                events.append(('reply', json.loads(body)))

            def done(self, message):
                events.append(('done', None))
        handlers = {n: signal.getsignal(n) for n in (signal.SIGTERM, signal.SIGINT, signal.SIGHUP)}
        self.addCleanup(lambda: [signal.signal(n, h) for n, h in handlers.items()])
        with contextlib.redirect_stderr(self.log):
            proxy.serve(Bus(), self.config, KEY, None)
        self.assertEqual([kind for kind, _ in events], ['reply'], 'the answer comes first and nothing precedes it')
        first = events[0][1]
        self.assertEqual((first['seq'], first['state'], first['items']), (1, 'running', 2))
        self.assertRegex(first['job'], r'^batch-[0-9a-f]{16}$')
        self.assertTrue(store.kv.values[first['job']]['acked'], 'acknowledged once the answer is sent, so updates may follow')

    def test_results_are_stored_before_done_and_a_refused_store_is_retried(self):
        job = json.loads(self.start(['a', 'b']))['job']
        self.store.kv.refusals = 1
        self.poll()
        self.assertEqual([k for k in self.store.kv.values if '.page-' in k], [])
        latest = json.loads(self.call('batch-get ' + json.dumps({'job': job})))
        self.assertEqual((latest['state'], latest['seq']), ('running', 1), 'never done without its stored result')
        self.assertIn(f'batch {job}: results not stored, trying again next poll: Refusal', self.log.getvalue())
        self.poll()
        final = self.updates()[-1]
        self.assertEqual((final['state'], final['seq'], final['pages']), ('done', 2, 1))
        self.assertEqual(len(self.results(job)), 2)
        self.assertEqual(len(self.server.submits), 1)

    def test_a_cap_or_price_that_is_not_a_finite_number_is_refused_before_the_submit(self):
        for cap in (float('nan'), float('inf')):
            self.config['batch_max_usd'] = cap
            self.assertEqual(self.start(['a']), 'error: batch needs Configuration batch_max_items and batch_max_usd, positive finite numbers')
        self.config['batch_max_usd'] = 5
        for price in ('NaN', 'Infinity', '-0.5'):
            self.server.price = price
            self.assertEqual(self.start(['a']), f'error: cannot price {MODEL}: the provider lists a price that is not a finite number of 0 or more')
        self.assertEqual(self.server.submits, [])


    def test_a_second_process_sends_no_update_before_the_first_state_is_answered(self):
        self.server.script = ['in_progress', 'in_progress']
        job = json.loads(self.start(['a', 'b'], replied=False))['job']
        other = proxy.batches(self.store, self.config, KEY, {})
        with contextlib.redirect_stderr(self.log):
            other.poll()
        self.assertEqual(self.store.bus.sent, [], 'no update may overtake the answer still being sent')
        proxy.AFTER_REPLY.pop(0)()  # the kept process sent the answer
        with contextlib.redirect_stderr(self.log):
            other.poll()
        self.assertEqual([(body['job'], body['seq']) for _, body, _ in self.store.bus.sent], [(job, 2)])

    def test_a_job_whose_answer_was_never_acknowledged_is_polled_after_its_lease(self):
        job = json.loads(self.start(['a'], replied=False))['job']
        proxy.AFTER_REPLY.clear()  # the process died between the submit and the answer
        self.store.kv.values[job]['created'] -= 121
        self.poll()
        self.assertEqual(self.updates()[-1]['state'], 'done', 'never stranded')


    def test_a_late_ack_leaves_a_job_finished_meanwhile_intact(self):
        job = json.loads(self.start(['a'], replied=False))['job']
        self.store.kv.values[job]['created'] -= 121
        self.poll()  # past the lease time: another process polls it to done
        finished = copy.deepcopy(self.store.kv.values[job])
        self.assertEqual((finished['state'], finished['seq']), ('done', 2))
        proxy.AFTER_REPLY.pop(0)()  # the answering process acks only now
        latest = json.loads(self.call('batch-get ' + json.dumps({'job': job})))
        self.assertEqual((latest['state'], latest['seq'], latest['pages']), ('done', 2, 1))
        self.assertEqual({**finished, 'acked': True}, self.store.kv.values[job])


if __name__ == '__main__':
    unittest.main()
