"""One bounded Deepgram POST per runner call; shared by the say and transcribe agents."""
import http.client
import json
import os
import signal
import sys
import urllib.parse

from metadata import dispatch
from provider_http import MAX_BYTES, ProxyError, redact, scrub, provider_error, arm_deadline, connect

ORIGIN = 'https://api.deepgram.com'
KEY_NAME = 'DEEPGRAM_API_KEY'


def message(status, raw, key):
    """The provider's own reason from a refusal, without the key."""
    try:
        value = scrub(json.loads(raw), key)
    except (ValueError, UnicodeError):
        return provider_error(status, redact(raw.decode('utf-8', errors='replace')[:500], key))
    if isinstance(value, dict):
        value = value.get('err_msg') or value.get('message') or value.get('reason') or value
    return provider_error(status, value if isinstance(value, str) else json.dumps(value, ensure_ascii=False)[:500])


def call(envelope, key, path, query, payload, content_type, shape, log, limit=MAX_BYTES, ceiling=60.0):
    """POST payload to path?query once; shape(content_type, raw) turns a 2xx answer of at most limit bytes into the reply."""
    timer = connection = None
    status, received = 'invalid', 0
    try:
        timer, remaining = arm_deadline(envelope, ceiling)
        connection = connect(urllib.parse.urlsplit(ORIGIN), remaining)
        # One POST, no redirects and no retry, even on an uncertain result.
        connection.request('POST', path + '?' + urllib.parse.urlencode(query), payload,
                           {'Authorization': 'Token ' + key, 'Content-Type': content_type})
        response = connection.getresponse()
        status = response.status
        raw = response.read(limit + 1)
        received = len(raw)
        if received > limit:
            raise ProxyError(f'provider answer exceeds {limit} bytes')
        if status >= 300:
            return message(status, raw, key)
        return shape(response.getheader('Content-Type', ''), raw)
    except TimeoutError:
        status = 'timeout'
        return 'error: provider request timed out'
    except ProxyError as error:
        return 'error: ' + redact(str(error), key)
    except (ValueError, TypeError, KeyError, AttributeError, IndexError):
        return 'error: invalid provider response'
    except (OSError, http.client.HTTPException):
        status = 'unavailable'
        return 'error: provider connection failed'
    finally:
        if timer is not None:
            signal.setitimer(signal.ITIMER_REAL, 0)
            signal.signal(signal.SIGALRM, timer)
        if connection is not None:
            connection.close()
        log.update({'model': redact(log.get('model', ''), key), 'request_bytes': len(payload),
                    'answer_bytes': received, 'status': status})
        print(json.dumps(log), file=sys.stderr)


def main(here, answer):
    """The runner entry point: help asks, the key check, then answer(envelope, config, key)."""
    result = dispatch(here, os.environ.get('AGENT_BUS_ASK'))
    if result is not None:
        print(result)
        return 0
    key = os.environ.get(KEY_NAME, '')
    if not key:
        print(KEY_NAME + ' is not set', file=sys.stderr)
        print('error: ' + KEY_NAME + ' is not set; put it in this agent\'s private host env file')
        return 78
    try:
        raw = sys.stdin.buffer.read(8 * MAX_BYTES + 1)
        if len(raw) > 8 * MAX_BYTES:
            raise ValueError()
        config = json.loads(os.environ.get('AGENT_BUS_CONFIG', '{}'))
        output = answer(json.loads(raw), config, key)
    except ProxyError as error:
        output = 'error: ' + redact(str(error), key)
    except (ValueError, TypeError, KeyError):
        output = 'error: invalid message or Configuration'
    print(output)
    return 0
