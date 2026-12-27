#!/usr/bin/env python3
"""One Amazon Bedrock call per message, signed with the record's AWS credentials, which never reach callers.

`ask` sends a prompt (or a Converse request) to the Converse API and answers the assistant text with its token
usage; `models` lists the region's text models. Kept processes read #bedrock's inbox through the bundled client,
and each reads the credentials from the record's own Secret at start. Every answer, error and log line is
scrubbed of them: the runner never reads that Secret, so it cannot mask it.
"""
import base64
import http.client
import json
import os
from pathlib import Path
import re
import signal
import sys
import time
import urllib.parse

HERE = Path(__file__).resolve().parent
SUPPORT = HERE / 'support' if (HERE / 'support').exists() else HERE.parents[1]
sys.path.insert(0, str(SUPPORT / 'clients/python'))
sys.path.insert(0, str(SUPPORT / 'agents/shared'))
sys.path.insert(0, str(HERE))
from metadata import dispatch
from agent_bus import Bus
from agent_bus.errors import BusError, Refusal
from envfile import parse as parse_env
from provider_http import MAX_BYTES, ProxyError, provider_error, arm_deadline
from bigfile_input import FILE_MAX, Files
from file_caller import file_caller
import sigv4

# The hosts: bedrock-runtime for Converse, bedrock for the model catalogue. Both sign as service "bedrock".
ENDPOINT = 'https://{host}.{region}.amazonaws.com'
SERVICE = 'bedrock'
MODEL_ID = r'[A-Za-z0-9][A-Za-z0-9._:-]{0,127}'
# A closed form: the region becomes part of the host name, so nothing else may.
REGION = r'[a-z]{2}(?:-gov)?-[a-z]+-[0-9]{1,2}'
FILTER_WORD = r'[A-Za-z0-9._:-]{1,64}'
DEFAULT_MODEL = 'openai.gpt-oss-120b-1:0'
DEFAULT_REGION = 'us-east-2'
CONFIG_KEYS = ('model', 'region')
SECRET_NAMES = ('AWS_ACCESS_KEY_ID', 'AWS_SECRET_ACCESS_KEY', 'AWS_SESSION_TOKEN')
NOW = time.gmtime
# Where a Converse message carries a file's bytes, and what each place takes, at Bedrock's own per-file limits in its
# decimal megabytes: a 4,539,212-byte document is refused as over "4.5 MB". Audio has no published limit, so the
# shared 25 MiB cap holds.
FILE_BLOCKS = {'document': (('pdf',), 4_500_000, 'a document block'),
               'image': (('png', 'jpeg'), 3_750_000, 'an image block'),
               'audio': (('wav',), FILE_MAX, 'an audio block')}


class Credentials:
    """The record's AWS credentials, and the one place that masks them in any text or JSON going out."""

    def __init__(self, env):
        self.access = env.get('AWS_ACCESS_KEY_ID', '')
        self.secret = env.get('AWS_SECRET_ACCESS_KEY', '')
        self.token = env.get('AWS_SESSION_TOKEN', '')

    def missing(self):
        return [name for name, value in (('AWS_ACCESS_KEY_ID', self.access), ('AWS_SECRET_ACCESS_KEY', self.secret)) if not value]

    def redact(self, text):
        # Longest first, so a value containing another is masked whole.
        for value in sorted((v for v in (self.secret, self.token, self.access) if v), key=len, reverse=True):
            text = text.replace(value, '***')
        return text

    def scrub(self, value):
        if isinstance(value, str):
            return self.redact(value)
        if isinstance(value, list):
            return [self.scrub(item) for item in value]
        if isinstance(value, dict):
            return {self.redact(name): self.scrub(item) for name, item in value.items()}
        return value


def settings(config):
    """(model, region) from Configuration, each checked; credentials are never accepted there."""
    if not isinstance(config, dict):
        raise ProxyError('Configuration must be a JSON object')
    if any(isinstance(name, str) and name.upper().startswith('AWS_') for name in config):
        raise ProxyError('AWS credentials belong in the record\'s Secret, never in Configuration')
    if set(config) - set(CONFIG_KEYS):
        raise ProxyError('Configuration accepts only model and region')
    model = config.get('model', DEFAULT_MODEL)
    if not isinstance(model, str) or not re.fullmatch(MODEL_ID, model):
        raise ProxyError('Configuration model must be a Bedrock model ID')
    region = config.get('region', DEFAULT_REGION)
    if not isinstance(region, str) or not re.fullmatch(REGION, region):
        raise ProxyError('Configuration region must be an AWS region such as us-east-2')
    return model, region


def refusal(status, message):
    """A provider error answer, as #ai words it: a refused credential is named, since no retry helps."""
    if status in (401, 403):
        output = f'error: the provider refused the configured key ({status}: {message})'
        if len(output.encode()) > MAX_BYTES:
            output = f'error: the provider refused the configured key ({status}: provider error exceeds 1048576 bytes)'
        return output
    return provider_error(status, message)


def usage_line(usage):
    """#ai's line: tokens in and out."""
    if not any(k in usage for k in ('inputTokens', 'outputTokens')):
        return ''
    return f"\n\n[tokens {usage.get('inputTokens', '?')} in, {usage.get('outputTokens', '?')} out]"


def models_options(words):
    """models [--json] [<word>], or None: anything else after models is a prompt, not the method."""
    options = {'json': False, 'filter': None}
    for word in words:
        if word == '--json' and not options['json']:
            options['json'] = True
        elif not word.startswith('-') and options['filter'] is None and re.fullmatch(FILTER_WORD, word):
            options['filter'] = word
        else:
            return None
    return options


def method_call(body):
    """(method, argument) for models, or None for an ask."""
    words = body.split()
    if words[:1] == ['models']:
        options = models_options(words[1:])
        if options is not None:
            return 'models', options
    if not body.lstrip().startswith('{'):
        return None
    try:
        request = json.loads(body)
    except ValueError:
        return None
    name = request.get('method') if isinstance(request, dict) else None
    if name == 'models':
        if not set(request) <= {'method', 'json', 'filter'} or type(request.get('json', False)) is not bool:
            raise ProxyError('models takes json as a boolean and an optional filter word')
        word = request.get('filter')
        if word is not None and not (isinstance(word, str) and re.fullmatch(FILTER_WORD, word)):
            raise ProxyError('models filter is one word')
        return name, {'json': request.get('json', False), 'filter': word}
    return None


def ask_request(body, model):
    """(model, Converse body, is_json) for an ask: text becomes one user message; a JSON object is a Converse request,
    with an optional model; {"method":"ask","prompt":…} takes either."""
    if body.startswith('ask '):
        body = body[4:]
    if not body.lstrip().startswith('{'):
        return model, {'messages': [{'role': 'user', 'content': [{'text': body}]}]}, False
    request = json.loads(body)
    if not isinstance(request, dict):
        raise ProxyError('expected a Converse request object')
    if request.get('method') == 'ask':
        if set(request) == {'method', 'prompt'} and isinstance(request['prompt'], str):
            return model, {'messages': [{'role': 'user', 'content': [{'text': request['prompt']}]}]}, False
        if set(request) == {'method', 'prompt'} and isinstance(request['prompt'], dict):
            request = request['prompt']
        else:
            raise ProxyError('ask takes prompt text or a Converse request object')
    request = dict(request)
    chosen = request.pop('model', model)
    if not isinstance(chosen, str) or not re.fullmatch(MODEL_ID, chosen):
        raise ProxyError('model must be a Bedrock model ID')
    if 'modelId' in request or 'stream' in request:
        raise ProxyError('name the model with model; streaming is not supported')
    return chosen, request, True


def document_name(name):
    """Whether Bedrock takes this document name: letters, digits, single whitespace, hyphens, parentheses and brackets."""
    return (isinstance(name, str) and 1 <= len(name) <= 200 and not re.search(r'\s\s', name)
            and all(c.isalnum() or c.isspace() or c in '-()[]' for c in name))


def file_blocks(request):
    """Each (block body, block type) of a message's content whose source names a bigfile. What Bedrock would refuse
    after the download is refused before it: a document or image outside a user message, a document without a text
    block beside it, or with a name Bedrock does not take."""
    found = []
    messages = request.get('messages')
    for message in messages if isinstance(messages, list) else []:
        content = message.get('content') if isinstance(message, dict) else None
        named = []
        for block in content if isinstance(content, list) else []:
            if not isinstance(block, dict):
                continue
            for kind, body in block.items():
                source = body.get('source') if isinstance(body, dict) else None
                names = isinstance(source, dict) and 'bigfile' in source
                # Only message content is read: a tool schema's own field named bigfile goes to Bedrock unchanged.
                if kind == 'bigfile' or (isinstance(body, dict) and 'bigfile' in body) or (names and kind not in FILE_BLOCKS):
                    raise ProxyError('a bigfile is named only as the source of a document, image or audio block of a message')
                if names:
                    if len(source) != 1:
                        raise ProxyError(f'{FILE_BLOCKS[kind][2]} names a bigfile as its whole source, with nothing beside it')
                    named.append((body, kind))
        for body, kind in named:
            if kind != 'audio' and message.get('role') != 'user':
                raise ProxyError(f'{FILE_BLOCKS[kind][2]} goes only in a user message')
            if kind == 'document' and not any(isinstance(b, dict) and 'text' in b for b in content):
                raise ProxyError('a document block needs a text block in the same message')
            if kind == 'document' and 'name' in body and not document_name(body['name']):
                raise ProxyError('a document name is 1 to 200 letters, digits, single spaces, hyphens, parentheses or square brackets')
        found += named
    return found


def attach_files(request, envelope, bus):
    """Read each file the request names by bigfile reference and put its bytes in place, as Converse takes them.

    Answers the bytes added, which the 1 MiB request cap does not count."""
    blocks = file_blocks(request)
    if not blocks:
        return 0
    # Nothing in the body names the caller.
    files = Files(bus, file_caller(envelope))
    for body, kind in blocks:
        kinds, cap, where = FILE_BLOCKS[kind]
        files.add(body['source']['bigfile'], cap, kinds, where)
    files.check(envelope)
    timer, _ = arm_deadline(envelope)
    try:
        read = files.read()
    finally:
        signal.setitimer(signal.ITIMER_REAL, 0)
        signal.signal(signal.SIGALRM, timer)
    added = 0
    for number, ((body, kind), (file_kind, _, data)) in enumerate(zip(blocks, read), 1):
        text = base64.b64encode(data).decode('ascii')
        # The format is the file's, never the caller's word.
        body['source'], body['format'] = {'bytes': text}, file_kind
        if kind == 'document':
            body.setdefault('name', f'file-{number}')
        added += len(text)
    return added


def exchange(envelope, credentials, region, host, verb, path, query='', payload=b''):
    """One signed request under the caller's deadline: (status, raw body). No redirect, no retry."""
    origin = urllib.parse.urlsplit(ENDPOINT.format(host=host, region=region))
    timer, remaining = arm_deadline(envelope, ceiling=85)
    connection = None
    try:
        transport = http.client.HTTPSConnection if origin.scheme == 'https' else http.client.HTTPConnection
        connection = transport(origin.hostname, origin.port, timeout=remaining)
        amz_date = time.strftime('%Y%m%dT%H%M%SZ', NOW())
        headers = {'host': origin.netloc, 'x-amz-date': amz_date}
        if verb == 'POST':
            headers['content-type'] = 'application/json'
        if credentials.token:
            headers['x-amz-security-token'] = credentials.token
        headers['authorization'] = sigv4.authorization(
            verb, path, query, headers, sigv4.sha256(payload), access_key=credentials.access,
            secret_key=credentials.secret, region=region, service=SERVICE, amz_date=amz_date)
        headers['accept'] = 'application/json'
        connection.request(verb, path + ('?' + query if query else ''), payload if verb == 'POST' else None, headers)
        response = connection.getresponse()
        raw = response.read(MAX_BYTES + 1)
        if len(raw) > MAX_BYTES:
            raise ProxyError('provider answer exceeds 1048576 bytes')
        return response.status, raw
    finally:
        signal.setitimer(signal.ITIMER_REAL, 0)
        signal.signal(signal.SIGALRM, timer)
        if connection is not None:
            connection.close()


def provider_json(credentials, status, raw):
    """The provider's scrubbed JSON, or its error as #ai's error answer."""
    try:
        result = credentials.scrub(json.loads(raw))
    except (ValueError, UnicodeError):
        if status >= 300:
            return refusal(status, credentials.redact(raw.decode('utf-8', errors='replace')))
        raise ProxyError('provider did not return JSON') from None
    if status >= 300:
        message = result.get('message', result.get('Message', result)) if isinstance(result, dict) else result
        return refusal(status, message if isinstance(message, str) else json.dumps(message, ensure_ascii=False))
    return result


def cell(value):
    return re.sub(r'[\x00-\x1f\x7f]', lambda m: f'\\x{ord(m.group()):02x}', str(value))


def models_answer(rows, options, default):
    """#ai's table, the configured default marked."""
    word = (options['filter'] or '').lower()
    rows = [r for r in rows if isinstance(r, dict) and isinstance(r.get('modelId'), str)]
    if word:
        rows = [r for r in rows if word in r['modelId'].lower() or word in str(r.get('modelName', '')).lower()]
    if options['json']:
        return json.dumps(rows, ensure_ascii=False, separators=(',', ':'))
    table = [('id', 'provider', 'input', 'inference')]
    for row in rows:
        table.append((cell(row['modelId']), cell(row.get('providerName') or '-'), cell(','.join(row.get('inputModalities') or []) or '-'),
                      cell(','.join(row.get('inferenceTypesSupported') or []) or '-')))
    widths = [max(len(line[i]) for line in table) for i in range(len(table[0]))]
    listed = any(row['modelId'] == default for row in rows)
    lines = [('* ' if n and line[0] == cell(default) else '  ') + '  '.join(c.ljust(w) for c, w in zip(line, widths)).rstrip()
             for n, line in enumerate(table)]
    lines.append('default: ' + cell(default) + ('' if listed else ' (not listed)'))
    return '\n'.join(lines)


def answer(envelope, config, credentials, bus):
    """(output, exit code) for one message. Never logs a prompt, an answer, a URL, provider text or a credential."""
    status, model, sent, received = 'invalid', '', 0, 0
    try:
        body = envelope['body']
        if not isinstance(body, str) or len(body.encode()) > MAX_BYTES:
            raise ProxyError('request exceeds 1048576 bytes or is not text')
        model, region = settings(config)
        call = method_call(body)
        if call is not None:
            code, raw = exchange(envelope, credentials, region, 'bedrock', 'GET', '/foundation-models', 'byOutputModality=TEXT')
            status, received = code, len(raw)
            result = provider_json(credentials, code, raw)
            if isinstance(result, str):
                return result, 0
            rows = result.get('modelSummaries') if isinstance(result, dict) else None
            if not isinstance(rows, list):
                raise ProxyError('provider answer has no model list')
            output = credentials.redact(models_answer(rows, call[1], model))
            if len(output.encode()) > MAX_BYTES:
                raise ProxyError('provider answer exceeds 1048576 bytes')
            return output, 0
        model, request, is_json = ask_request(body, model)
        attached = attach_files(request, envelope, bus)
        payload = json.dumps(request, ensure_ascii=False).encode()
        request = None
        sent = len(payload)
        # The cap is the message's own: the files' bytes came from the caller's bigfiles, past it.
        if sent - attached > MAX_BYTES:
            raise ProxyError('request exceeds 1048576 bytes')
        code, raw = exchange(envelope, credentials, region, 'bedrock-runtime', 'POST',
                             '/model/' + urllib.parse.quote(model, safe='') + '/converse', '', payload)
        status, received = code, len(raw)
        result = provider_json(credentials, code, raw)
        if isinstance(result, str):
            return result, 0
        usage = result.get('usage') if isinstance(result, dict) and isinstance(result.get('usage'), dict) else {}
        if is_json:
            output = json.dumps(result, ensure_ascii=False)
        else:
            try:
                blocks = result['output']['message']['content']
                texts = [b['text'] for b in blocks if isinstance(b, dict) and isinstance(b.get('text'), str)]
            except (KeyError, TypeError):
                raise ProxyError('provider answer has no assistant text') from None
            if not texts:
                raise ProxyError('provider answer has no assistant text')
            output = ''.join(texts) + usage_line(usage)
        if len(output.encode()) > MAX_BYTES:
            raise ProxyError('provider answer exceeds 1048576 bytes')
        return output, 0
    except TimeoutError:
        status = 'timeout'
        return 'error: provider request timed out', 0
    except ProxyError as error:
        return 'error: ' + credentials.redact(str(error)), 0
    except (ValueError, TypeError, KeyError, AttributeError, RecursionError):
        # Only our own validation messages are emitted; decoder exceptions can contain input.
        return 'error: invalid request, Configuration or provider response', 0
    except (OSError, http.client.HTTPException):
        status = 'unavailable'
        return 'error: provider connection failed', 0
    finally:
        print(json.dumps({'caller': credentials.redact(str(envelope.get('from', 'unknown')))[:512],
                          'model': model if isinstance(model, str) and re.fullmatch(MODEL_ID, model) else 'invalid',
                          'request_bytes': sent, 'answer_bytes': received, 'status': status}), file=sys.stderr)


def own_credentials(bus):
    """(credentials, '') from the record's own Secret, read as itself and parsed as the runner parses an env file,
    a repeated name's last entry winning; or (None, why) when it holds none to sign with. Never a host env file."""
    try:
        raw = bus.secret.reveal()
    except Refusal as error:
        if error.status != 404:
            return None, f'its Secret cannot be read ({error.status})'
        raw = b''
    try:
        entries = parse_env(raw.decode('utf-8'))
    except (ValueError, UnicodeError):
        # A fixed line: the parser's own text could quote the Secret.
        return None, "the record's Secret is not an env file"
    credentials = Credentials({entry['Key']: entry['Value'] for entry in entries})
    missing = credentials.missing()
    if len(missing) == 1:
        return None, f"{missing[0]} is not set; put it in the record's Secret"
    if missing:
        return None, ' and '.join(missing) + " are not set; put them in the record's Secret"
    return credentials, ''


def handle(message, config, credentials, bus):
    """One message's answer text: a help ask, or the provider's answer."""
    asked = dispatch(HERE, message.ask)
    if asked is not None:
        return asked
    return answer(dict(message.envelope), config, credentials, bus)[0]


def serve(bus, config, credentials):
    """Read #bedrock's inbox in the main thread, so SIGALRM deadlines keep working, until SIGTERM or SIGHUP."""
    stopping = []
    # SIGHUP means the Configuration changed: finish, exit, and the runner starts a process with the new one.
    for number in (signal.SIGTERM, signal.SIGINT, signal.SIGHUP):
        signal.signal(number, lambda *_: stopping.append(True))
    # On demand: end after this long without work; the runner starts the agent when a message waits.
    idle, used = float(os.environ.get('AGENT_BUS_IDLE') or 'inf'), time.monotonic()
    while not stopping:
        message = bus.consume(wait=5, share=True)
        if message is None and time.monotonic() - used >= idle:
            return 0
        if message is None or message.receipt or message.re:
            continue
        try:
            reply = handle(message, config, credentials, bus).rstrip('\n')
        except Exception:
            # A MemoryError or a malformed envelope must not kill the kept reader. Never log the exception:
            # it may hold the payload or a key, and nothing masks this agent's stderr.
            print('bedrock: message handling failed', file=sys.stderr)
            reply = 'error: message handling failed'
        try:
            if reply:
                message.reply(reply)
            else:
                message.done()
        except BusError:
            print('bedrock: answer delivery failed', file=sys.stderr)
        used = time.monotonic()
    return 0


def main():
    result = dispatch(HERE, os.environ.get('AGENT_BUS_ASK'))
    if result is not None:
        print(result)
        return 0
    try:
        config = json.loads(os.environ.get('AGENT_BUS_CONFIG', '{}'))
    except ValueError:
        print('bedrock: Configuration is not JSON', file=sys.stderr)
        return 78
    try:
        with Bus(timeout=5) as bus:
            credentials, why = own_credentials(bus)
            if why:
                # The runner checks no keys for an agent that serves itself, so the process says what is missing,
                # and it waits, unconfigured, for a reload.
                print('bedrock: ' + why, file=sys.stderr)
                return 78
            return serve(bus, config, credentials)
    except BusError:
        print('bedrock: bus unavailable', file=sys.stderr)
        return 1


if __name__ == '__main__':
    sys.exit(main())
