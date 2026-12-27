#!/usr/bin/env python3
"""One bounded Voyage POST per message, without provider credentials on the bus; kept processes read #voyage's inbox."""
import http.client
import json
import os
from pathlib import Path
import re
import signal
import sys
import time
import urllib.parse

from collections.abc import Mapping

HERE = Path(__file__).resolve().parent
SUPPORT = HERE / 'support' if (HERE / 'support').exists() else HERE.parents[1]
sys.path.insert(0, str(SUPPORT / 'clients/python'))
sys.path.insert(0, str(SUPPORT / 'agents/shared'))
from metadata import dispatch
from agent_bus import Bus
from agent_bus.errors import BusError
from provider_http import MAX_BYTES, ProxyError, redact, scrub, provider_error, arm_deadline, connect, post
from batch import CONFIG_KEYS as BATCH_KEYS, Batches, Voyage as VoyageBatches, batch_call
from batch_runner import LOCK_TTL

# Only the process holding this lock polls batch jobs, so the other kept process always serves live embeds.
POLL_LOCK = 'batch-poll-tick'

ORIGIN = 'https://api.voyageai.com'


def request_bytes(body, config):
    if not isinstance(body, str) or len(body.encode()) > MAX_BYTES:
        raise ProxyError('request exceeds 1048576 bytes or is not text')
    if not isinstance(config, dict) or set(config) - {'model'} - BATCH_KEYS:
        raise ProxyError('Configuration accepts only model, batch_max_items, batch_max_usd, batch_poll and batch_usd_per_mtok')
    if body.startswith('request '):
        path, separator, raw = body[8:].partition(' ')
        if not separator:
            raise ProxyError('request takes a /v1/ path and a JSON body')
        model = ''
    else:
        if body.lstrip().startswith('{'):
            try:
                value = json.loads(body)
            except (ValueError, RecursionError):
                raise ProxyError("invalid_request: invalid JSON request. Use embed <text> for text starting with '{'.") from None
        else:
            value = {'method':'embed', 'text':body.removeprefix('embed ')}
        if not isinstance(value, dict):
            raise ProxyError('expected an embed or request object')
        if value.get('method') == 'request' and set(value) == {'method','path','body'}:
            path, raw, model = value['path'], value['body'], ''
        elif value.get('method') == 'embed' and not set(value) - {'method','text','model','input_type'}:
            text = value.get('text')
            model = value.get('model', config.get('model', 'voyage-3.5'))
            if not isinstance(text, str) or not text or not isinstance(model, str) or not re.fullmatch(r'[A-Za-z0-9._/-]{1,128}', model):
                raise ProxyError('embed needs non-empty text and a model ID (1..128 letters, digits, . _ / -)')
            payload = {'input':text, 'model':model}
            if 'input_type' in value:
                if value['input_type'] not in (None,'query','document'):
                    raise ProxyError('input_type must be query, document or null')
                payload['input_type'] = value['input_type']
            path, raw = '/v1/embeddings', json.dumps(payload, ensure_ascii=False)
        else:
            raise ProxyError('expected an embed or request object')
    # Paths are API names, never URLs or encoded/traversing filesystem paths.
    if not isinstance(path, str) or not re.fullmatch(r'/v1/[A-Za-z0-9_-]+(?:/[A-Za-z0-9_-]+)*', path):
        raise ProxyError('path must stay within /v1/')
    if re.match(r'/v1/(batches|files)(/|$)', path, re.IGNORECASE):
        # Batch and file operations bill and store under the key's project: only the batch methods reach them.
        raise ProxyError('request does not reach /v1/batches or /v1/files; use batch-embed, batch-get or batch-cancel')
    if not isinstance(raw, str) or len(raw.encode()) > MAX_BYTES:
        raise ProxyError('request exceeds 1048576 bytes or is not text')
    parsed = json.loads(raw)
    if not isinstance(parsed, dict) or parsed.get('stream'):
        raise ProxyError('expected a non-streaming JSON object')
    return path, raw.encode(), model


def answer(envelope, config, key):
    if not key:
        return 'error: VOYAGE_API_KEY is not set', 78
    timer = connection = None
    status, model, sent, received = 'invalid', '', 0, 0
    try:
        path, payload, model = request_bytes(envelope['body'], config)
        sent = len(payload)
        timer, remaining = arm_deadline(envelope)
        connection = connect(urllib.parse.urlsplit(ORIGIN), remaining)
        response = post(connection, path, payload, key)
        status = response.status
        raw = response.read(MAX_BYTES + 1)
        received = len(raw)
        if received > MAX_BYTES:
            raise ProxyError('provider answer exceeds 1048576 bytes')
        try:
            result = scrub(json.loads(raw), key)
        except (ValueError, UnicodeError):
            if status >= 300:
                return provider_error(status, redact(raw.decode('utf-8', errors='replace'), key)), 0
            raise ProxyError('provider did not return JSON') from None
        if status >= 300:
            error = result.get('error', result) if isinstance(result, dict) else result
            message = error.get('message', error) if isinstance(error, dict) else error
            return provider_error(status, message), 0
        output = json.dumps(result, ensure_ascii=False)
        if len(output.encode()) > MAX_BYTES:
            raise ProxyError('provider answer exceeds 1048576 bytes')
        return output, 0
    except TimeoutError:
        status = 'timeout'
        return 'error: provider request timed out', 0
    except ProxyError as error:
        return 'error: ' + redact(str(error), key), 0
    except (ValueError, TypeError, KeyError, AttributeError):
        return 'error: invalid request, Configuration or provider response', 0
    except (OSError, http.client.HTTPException):
        status = 'unavailable'
        return 'error: provider connection failed', 0
    finally:
        if timer is not None:
            signal.setitimer(signal.ITIMER_REAL, 0)
            signal.signal(signal.SIGALRM, timer)
        if connection is not None:
            connection.close()
        print(json.dumps({'model':redact(model, key), 'request_bytes':sent,
                          'answer_bytes':received, 'status':status}), file=sys.stderr)


def thaw(value):
    """A received envelope as the plain dicts and lists answer() reads."""
    if isinstance(value, Mapping):
        return {k: thaw(v) for k, v in value.items()}
    if isinstance(value, tuple):
        return [thaw(v) for v in value]
    return value


# Work to do once the current message's answer is sent: a batch job may be updated only after its first state.
AFTER_REPLY = []


def batches(store, config, key, envelope):
    """#voyage's batch jobs over its own record, with provider calls under the envelope's deadline (polls have none)."""
    def send(route, text):
        options = {k: route[k] for k in ('topic', 'tag') if route.get(k) is not None}
        store.bus.send(route['to'], text, **options)

    return Batches(store, VoyageBatches(ORIGIN, key, envelope), send,
                   lambda line: print('voyage: ' + redact(line, key), file=sys.stderr))


def poll_tick(store, poller):
    """Poll the batch jobs if no other #voyage process is polling; renew the lock before each job. True when it polled."""
    try:
        lease = store.locks.try_acquire(POLL_LOCK, ttl=LOCK_TTL)
    except Exception as error:
        if getattr(error, 'status', None) != 409:
            print('voyage: batch poll lock not taken; polling later', file=sys.stderr)
        poller.last_poll = poller.now()  # the other process polls; ask again at the next interval
        return False
    try:
        poller.poll(keep=lambda: lease.extend(LOCK_TTL))
    finally:
        try:
            lease.release()
        except Exception:
            pass
    return True


def batch_answer(batching, envelope, config, key, store):
    """batch-embed starts a job and answers its first state; batch-get and batch-cancel serve the caller who started it."""
    if store is None or not hasattr(store, 'kv'):
        return 'error: batch-embed needs the kept #voyage process, which keeps the jobs'
    if not isinstance(envelope.get('body'), str) or len(envelope['body'].encode()) > MAX_BYTES:
        raise ProxyError('request exceeds 1048576 bytes or is not text')
    if not isinstance(config, dict) or set(config) - {'model'} - BATCH_KEYS:
        raise ProxyError('Configuration accepts only model, batch_max_items, batch_max_usd, batch_poll and batch_usd_per_mtok')
    word, argument = batching
    caller = envelope.get('from')
    if not isinstance(caller, str) or not caller:
        raise ProxyError('batch-embed needs a caller')
    jobs = batches(store, config, key, envelope)
    if word == 'batch-get':
        return jobs.get(argument[0], caller, argument[1])
    if word == 'batch-cancel':
        return jobs.cancel(argument[0], caller)
    route = envelope.get('reply_to') or {}
    answer = jobs.start(argument, caller, {'to': route.get('name') or caller,
                                           'topic': route.get('topic', envelope.get('topic')),
                                           'tag': route.get('tag', envelope.get('tag'))}, config)
    if jobs.started:
        AFTER_REPLY.append(lambda: jobs.jobs.ack(jobs.started))
    return answer


def handle(message, config, key, store):
    """One message's answer text: a help ask, a batch method, or the same answer a per-call run gave."""
    asked = dispatch(HERE, message.ask)
    if asked is not None:
        return asked
    envelope = thaw(message.envelope)
    try:
        batching = batch_call(envelope.get('body')) if isinstance(envelope.get('body'), str) else None
        if batching is not None:
            return redact(batch_answer(batching, envelope, config, key, store), key)
    except ProxyError as error:
        return 'error: ' + redact(str(error), key)
    except TimeoutError:
        return 'error: provider request timed out'
    except (ValueError, TypeError, KeyError, AttributeError, RecursionError):
        return 'error: invalid request, Configuration or provider response'
    except (OSError, http.client.HTTPException):
        return 'error: provider connection failed'
    try:
        return answer(envelope, config, key)[0]
    except (ValueError, TypeError, RecursionError):
        return 'error: invalid message or Configuration'


def serve(bus, config, key):
    """Read #voyage's inbox in the main thread, so SIGALRM deadlines keep working, until SIGTERM or SIGHUP."""
    stopping = []
    # SIGHUP means the Configuration changed: finish, exit, and the runner starts a process with the new one.
    for number in (signal.SIGTERM, signal.SIGINT, signal.SIGHUP):
        signal.signal(number, lambda *_: stopping.append(True))
    store = bus.record(bus.name)
    poller = None
    # On demand: end after this long without work; the runner starts the agent when a message waits.
    idle, used = float(os.environ.get('AGENT_BUS_IDLE') or 'inf'), time.monotonic()
    while not stopping:
        # Between messages, at most once per batch_poll, and only if the other process is not polling already.
        try:
            if hasattr(store, 'kv') and isinstance(config, dict):
                poller = poller or batches(store, config, key, {})
                if poller.due(config):
                    poll_tick(store, poller)
        except Exception:
            print('voyage: batch poll failed', file=sys.stderr)
        message = bus.consume(wait=5, share=True)
        if message is None and time.monotonic() - used >= idle and not (poller and poller.open):
            return 0
        if message is None or message.receipt or message.re:
            continue
        AFTER_REPLY.clear()
        try:
            reply = handle(message, config, key, store).rstrip('\n')
        except Exception:
            # A malformed response or MemoryError must not kill the kept reader.
            # Never log the exception: it may include the payload.
            print('voyage: message handling failed', file=sys.stderr)
            reply = 'error: message handling failed'
        try:
            if reply:
                message.reply(reply)
            else:
                message.done()
        except BusError:
            # Unsent: a batch job stays un-acked, and pollers take it up once its lease time has passed.
            print('voyage: answer delivery failed', file=sys.stderr)
            AFTER_REPLY.clear()
        while AFTER_REPLY:
            try:
                AFTER_REPLY.pop(0)()
            except Exception:
                print('voyage: batch ack failed; the job is polled once its lease time has passed', file=sys.stderr)
        used = time.monotonic()
        if poller:
            poller.open = True  # this message may have started a job: the next poll tells
    return 0


def main():
    result = dispatch(HERE, os.environ.get('AGENT_BUS_ASK'))
    if result is not None:
        print(result)
        return 0
    key = os.environ.get('VOYAGE_API_KEY', '')
    if not key:
        print('VOYAGE_API_KEY is not set', file=sys.stderr)
        print('error: VOYAGE_API_KEY is not set')
        return 78
    try:
        config = json.loads(os.environ.get('AGENT_BUS_CONFIG', '{}'))
    except ValueError:
        print('voyage: Configuration is not JSON', file=sys.stderr)
        return 78
    try:
        with Bus(timeout=5) as bus:
            return serve(bus, config, key)
    except BusError:
        print('voyage: bus unavailable', file=sys.stderr)
        return 1


if __name__ == '__main__':
    sys.exit(main())
