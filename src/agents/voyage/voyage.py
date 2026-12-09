#!/usr/bin/env python3
"""One bounded Voyage POST per message, without provider credentials on the bus; kept processes read #voyage's inbox."""
import http.client
import json
import os
from pathlib import Path
import re
import signal
import sys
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

ORIGIN = 'https://api.voyageai.com'


def request_bytes(body, config):
    if not isinstance(body, str) or len(body.encode()) > MAX_BYTES:
        raise ProxyError('request exceeds 1048576 bytes or is not text')
    if not isinstance(config, dict) or set(config) - {'model'}:
        raise ProxyError('Configuration accepts only model')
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


def handle(message, config, key, store):
    """One message's answer text: a help ask, or the same answer a per-call run gave."""
    asked = dispatch(HERE, message.ask)
    if asked is not None:
        return asked
    try:
        return answer(thaw(message.envelope), config, key)[0]
    except (ValueError, TypeError, RecursionError):
        return 'error: invalid message or Configuration'


def serve(bus, config, key):
    """Read #voyage's inbox in the main thread, so SIGALRM deadlines keep working, until SIGTERM or SIGHUP."""
    stopping = []
    # SIGHUP means the Configuration changed: finish, exit, and the runner starts a process with the new one.
    for number in (signal.SIGTERM, signal.SIGINT, signal.SIGHUP):
        signal.signal(number, lambda *_: stopping.append(True))
    store = bus.record(bus.name)
    while not stopping:
        message = bus.consume(wait=5, share=True)
        if message is None or message.receipt or message.re:
            continue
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
            print('voyage: answer delivery failed', file=sys.stderr)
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
