"""#ai's Amazon Bedrock backend: its Configuration, its AWS keys, signed calls, and Converse in OpenAI's shapes.

An #ai instance whose Configuration has region serves Bedrock; ai.py parses every call the same way for both
backends and hands the Bedrock ones here. Nothing here logs or answers a key.
"""
import http.client
import json
import math
import re
import signal
import time
import urllib.parse

import sigv4
from envfile import parse as parse_env
from provider_http import MAX_BYTES, ProxyError, provider_error, arm_deadline

ENDPOINT = 'https://{host}.{region}.amazonaws.com'
SERVICE = 'bedrock'
# A foundation model ID (anthropic.claude-…:0) or a system inference profile (us.anthropic.…); never a slash.
MODEL_ID = r'[A-Za-z0-9][A-Za-z0-9._:-]{0,127}'
REGION = r'[a-z]{2}(?:-gov)?-[a-z]+-[0-9]{1,2}'
CONFIG_KEYS = ('region', 'model', 'embed_model', 'image_model', 'prices')
BATCH_KEYS = ('batch_max_items', 'batch_max_usd', 'batch_poll')
KEY_NAMES = ('AWS_ACCESS_KEY_ID', 'AWS_SECRET_ACCESS_KEY', 'AWS_SESSION_TOKEN')
LIST_PAGES = 10
NOW = time.gmtime
# Converse stop reasons in OpenAI's finish_reason words.
FINISH = {'end_turn': 'stop', 'stop_sequence': 'stop', 'max_tokens': 'length', 'tool_use': 'tool_calls',
          'guardrail_intervened': 'content_filter', 'content_filtered': 'content_filter'}
# Bedrock's own per-file limits, in its decimal megabytes; audio has none published, so the shared cap holds.
FILE_CAPS = {'image_url': 3_750_000, 'file': 4_500_000}
DATA_URL = r'data:([a-z]+/[a-z0-9.+-]+);base64,([A-Za-z0-9+/]*={0,2})'
IMAGE_FORMATS = {'image/png': 'png', 'image/jpeg': 'jpeg', 'image/gif': 'gif', 'image/webp': 'webp'}
# OpenAI chat fields a Bedrock ask translates; any other field is refused by name, never dropped.
CHAT_FIELDS = {'model', 'messages', 'max_tokens', 'max_completion_tokens', 'temperature', 'top_p', 'stop'}


def is_bedrock(config):
    return isinstance(config, dict) and 'region' in config


class Credentials:
    """The instance's AWS keys, from exactly one home, and the one place that masks them in text or JSON going out."""

    def __init__(self, values, home):
        self.access = values.get('AWS_ACCESS_KEY_ID', '')
        self.secret = values.get('AWS_SECRET_ACCESS_KEY', '')
        self.token = values.get('AWS_SESSION_TOKEN', '')
        self.home = home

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


def credentials(env, secret):
    """(Credentials, '') from the runner env file (env) or the record's Secret (its raw bytes, or None when it has
    none), or (None, why). Keys in both homes are refused: one instance signs with one account."""
    if secret:
        try:
            entries = parse_env(secret.decode('utf-8'))
        except (ValueError, UnicodeError):
            # A fixed line: the parser's own text could quote the Secret.
            return None, "the record's Secret is not an env file"
        stored = {entry['Key']: entry['Value'] for entry in entries if entry['Key'] in KEY_NAMES}
    else:
        stored = {}
    given = {name: env[name] for name in KEY_NAMES if env.get(name)}
    stored = {name: value for name, value in stored.items() if value}
    if given and stored:
        return None, "AWS keys are set in both the record's Secret and the runner env file; keep them in one"
    values, home = (given, 'the runner env file') if given else (stored, "the record's Secret")
    missing = [name for name in KEY_NAMES[:2] if not values.get(name)]
    if missing:
        return None, ' and '.join(missing) + (' is' if len(missing) == 1 else ' are') + \
            " not set; put the AWS keys in the record's Secret or the runner env file"
    return Credentials(values, home), ''


def number(value):
    return isinstance(value, (int, float)) and not isinstance(value, bool) and math.isfinite(value) and value >= 0


def settings(config):
    """The checked Configuration of a Bedrock instance: region, model, embed_model, image_model and prices."""
    if any(isinstance(name, str) and name.upper().startswith('AWS_') for name in config):
        raise ProxyError("AWS keys belong in the record's Secret or the runner env file, never in Configuration")
    if 'base_url' in config:
        raise ProxyError('region (Bedrock) and base_url (an OpenAI-compatible API) cannot both be set')
    if set(config) & set(BATCH_KEYS):
        raise ProxyError('batch is not available on Bedrock: remove batch_max_items, batch_max_usd and batch_poll')
    if set(config) - set(CONFIG_KEYS):
        raise ProxyError('Configuration on Bedrock accepts only region, model, embed_model, image_model and prices')
    if not isinstance(config['region'], str) or not re.fullmatch(REGION, config['region']):
        raise ProxyError('Configuration region must be an AWS region such as us-east-2')
    for name in ('model', 'embed_model', 'image_model'):
        if name in config and not (isinstance(config[name], str) and re.fullmatch(MODEL_ID, config[name])):
            raise ProxyError(f'Configuration {name} must be a Bedrock model ID')
    prices = config.get('prices', {})
    if not isinstance(prices, dict) or not all(
            isinstance(model, str) and re.fullmatch(MODEL_ID, model) and isinstance(row, dict)
            and set(row) == {'input', 'output'} and number(row['input']) and number(row['output'])
            for model, row in prices.items()):
        raise ProxyError('Configuration prices maps Bedrock model IDs to {"input":USD,"output":USD} per million tokens')
    return config


def refusal(status, message):
    """A provider error answer, as #ai words it: a refused credential is named, since no retry helps."""
    if status in (401, 403):
        output = f'error: the provider refused the configured key ({status}: {message})'
        if len(output.encode()) > MAX_BYTES:
            output = f'error: the provider refused the configured key ({status}: provider error exceeds 1048576 bytes)'
        return output
    return provider_error(status, message)


def exchange(envelope, keys, region, host, verb, path, query='', payload=b'', limit=MAX_BYTES):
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
        if keys.token:
            headers['x-amz-security-token'] = keys.token
        headers['authorization'] = sigv4.authorization(
            verb, path, query, headers, sigv4.sha256(payload), access_key=keys.access,
            secret_key=keys.secret, region=region, service=SERVICE, amz_date=amz_date)
        headers['accept'] = 'application/json'
        connection.request(verb, path + ('?' + query if query else ''), payload if verb == 'POST' else None, headers)
        response = connection.getresponse()
        raw = response.read(limit + 1)
        if len(raw) > limit:
            raise ProxyError(f'provider answer exceeds {limit} bytes')
        return response.status, raw
    finally:
        signal.setitimer(signal.ITIMER_REAL, 0)
        signal.signal(signal.SIGALRM, timer)
        if connection is not None:
            connection.close()


def provider_json(keys, status, raw):
    """The provider's scrubbed JSON, or its error as #ai's error answer (a string)."""
    try:
        result = keys.scrub(json.loads(raw))
    except (ValueError, UnicodeError):
        if status >= 300:
            return refusal(status, keys.redact(raw.decode('utf-8', errors='replace')))
        raise ProxyError('provider did not return JSON') from None
    if status >= 300:
        message = result.get('message', result.get('Message', result)) if isinstance(result, dict) else result
        return refusal(status, message if isinstance(message, str) else json.dumps(message, ensure_ascii=False))
    return result


def call(envelope, keys, config, host, verb, path, query='', payload=b'', limit=MAX_BYTES):
    status, raw = exchange(envelope, keys, config['region'], host, verb, path, query, payload, limit)
    return status, provider_json(keys, status, raw)


def converse_request(request):
    """The Converse body for an OpenAI chat request without its model; what does not translate is refused by name."""
    extra = sorted(set(request) - CHAT_FIELDS)
    if extra:
        raise ProxyError('on Bedrock, a chat request takes only ' + ', '.join(sorted(CHAT_FIELDS)) + '; not ' + ', '.join(extra))
    messages = request.get('messages')
    if not isinstance(messages, list) or not messages:
        raise ProxyError('a chat request needs a non-empty messages list')
    system, turns, documents = [], [], 0
    for message in messages:
        if not isinstance(message, dict) or set(message) - {'role', 'content'}:
            raise ProxyError('on Bedrock, each message is a role and its content')
        role = message.get('role')
        if role not in ('system', 'developer', 'user', 'assistant'):
            raise ProxyError('on Bedrock, a message role is system, user or assistant')
        content = message.get('content')
        if isinstance(content, str):
            blocks = [{'text': content}]
        elif isinstance(content, list) and content:
            blocks = []
            for part in content:
                block, documents = content_block(part, documents)
                blocks.append(block)
        else:
            raise ProxyError('a message content is text or a list of parts')
        if role in ('system', 'developer'):
            if any('text' not in block for block in blocks):
                raise ProxyError('on Bedrock, a system message holds only text')
            system += blocks
        else:
            if role == 'assistant' and any('text' not in block for block in blocks):
                raise ProxyError('on Bedrock, files go only in a user message')
            turns.append({'role': role, 'content': blocks})
    body = {'messages': turns}
    if system:
        body['system'] = system
    inference = {}
    for name, field in (('max_tokens', 'maxTokens'), ('max_completion_tokens', 'maxTokens'), ('temperature', 'temperature'),
                        ('top_p', 'topP')):
        if name in request:
            if not number(request[name]):
                raise ProxyError(name + ' must be a non-negative number')
            inference[field] = request[name]
    if 'stop' in request:
        stop = [request['stop']] if isinstance(request['stop'], str) else request['stop']
        if not isinstance(stop, list) or not all(isinstance(s, str) and s for s in stop):
            raise ProxyError('stop is a text or a list of texts')
        inference['stopSequences'] = stop
    if inference:
        body['inferenceConfig'] = inference
    return body


def data_url(value, where):
    """(media type, base64 bytes) of a data URL; Bedrock takes bytes, never a link to fetch."""
    match = re.fullmatch(DATA_URL, value) if isinstance(value, str) else None
    if not match:
        raise ProxyError(f'on Bedrock, {where} carries a base64 data URL or names a bigfile, never a link')
    return match.group(1), match.group(2)


def content_block(part, documents):
    """(Converse block, documents so far) for one OpenAI content part: text, image_url, file (PDF) or input_audio."""
    kind = part.get('type') if isinstance(part, dict) else None
    if kind == 'text' and isinstance(part.get('text'), str) and set(part) == {'type', 'text'}:
        return {'text': part['text']}, documents
    body = part.get(kind) if isinstance(part, dict) and isinstance(kind, str) else None
    if kind == 'image_url' and isinstance(body, dict) and set(body) <= {'url', 'detail'}:
        media, data = data_url(body.get('url'), 'an image_url part')
        if media not in IMAGE_FORMATS:
            raise ProxyError('on Bedrock, an image is PNG, JPEG, GIF or WebP')
        return {'image': {'format': IMAGE_FORMATS[media], 'source': {'bytes': data}}}, documents
    if kind == 'file' and isinstance(body, dict) and set(body) <= {'file_data', 'filename'}:
        media, data = data_url(body.get('file_data'), 'a file part')
        if media != 'application/pdf':
            raise ProxyError('on Bedrock, a file part is a PDF')
        # Bedrock takes letters, digits, single spaces, hyphens, parentheses and brackets in a document name.
        documents += 1
        return {'document': {'format': 'pdf', 'name': f'file-{documents}', 'source': {'bytes': data}}}, documents
    if kind == 'input_audio' and isinstance(body, dict) and set(body) == {'data', 'format'} and body['format'] == 'wav' \
            and isinstance(body['data'], str):
        return {'audio': {'format': 'wav', 'source': {'bytes': body['data']}}}, documents
    raise ProxyError('on Bedrock, a content part is text, image_url, file (PDF) or input_audio (WAV)')


def cost(usage, model, config):
    """USD for one answer from the Configuration price table, or None when the model is not priced there."""
    row = config.get('prices', {}).get(model)
    if row is None or not number(usage.get('prompt_tokens')) or not number(usage.get('completion_tokens')):
        return None
    return (usage['prompt_tokens'] * row['input'] + usage['completion_tokens'] * row['output']) / 1e6


def chat_answer(result, model, config):
    """A Converse answer in the OpenAI chat-completions shape #ai's callers already read."""
    try:
        blocks = result['output']['message']['content']
        text = ''.join(b['text'] for b in blocks if isinstance(b, dict) and isinstance(b.get('text'), str))
    except (KeyError, TypeError):
        raise ProxyError('provider answer has no assistant text') from None
    raw = result.get('usage') if isinstance(result.get('usage'), dict) else {}
    usage = {'prompt_tokens': raw.get('inputTokens'), 'completion_tokens': raw.get('outputTokens'),
             'total_tokens': raw.get('totalTokens')}
    usage = {k: v for k, v in usage.items() if number(v)}
    price = cost(usage, model, config)
    if price is not None:
        usage['cost'] = price
    return {'object': 'chat.completion', 'model': model,
            'choices': [{'index': 0, 'message': {'role': 'assistant', 'content': text},
                         'finish_reason': FINISH.get(result.get('stopReason'), result.get('stopReason'))}],
            'usage': usage}


def listing(envelope, keys, config, path, query, field):
    """Every row of a paged Bedrock listing, at most LIST_PAGES pages; the answer string on a provider refusal."""
    rows, token = [], None
    for _ in range(LIST_PAGES):
        page = query + ('&nextToken=' + urllib.parse.quote(token, safe='') if token else '')
        status, result = call(envelope, keys, config, 'bedrock', 'GET', path, page)
        if isinstance(result, str):
            return result
        if not isinstance(result, dict) or not isinstance(result.get(field), list):
            raise ProxyError('provider answer has no model list')
        rows += [row for row in result[field] if isinstance(row, dict)]
        token = result.get('nextToken')
        if not isinstance(token, str) or not token:
            return rows
    raise ProxyError(f'the model listing is longer than {LIST_PAGES} pages')


def cell(value):
    return re.sub(r'[\x00-\x1f\x7f]', lambda m: f'\\x{ord(m.group()):02x}', str(value))


def per_million(row, name):
    return f"{row[name]:g}" if row else '-'


def models(envelope, keys, config, options):
    """models [--images] [--json] [<word>] on Bedrock: foundation models, and for text the system inference
    profiles, with prices from the Configuration table; the configured default is marked."""
    word = (options['filter'] or '').lower()
    if word == 'free':
        raise ProxyError('Bedrock has no free models; filter by another word')
    modality = 'IMAGE' if options['images'] else 'TEXT'
    found = listing(envelope, keys, config, '/foundation-models', 'byOutputModality=' + modality, 'modelSummaries')
    if isinstance(found, str):
        return found
    rows = [{'id': r.get('modelId'), 'kind': 'model', 'provider': r.get('providerName'), 'input': r.get('inputModalities'),
             'raw': r} for r in found if isinstance(r.get('modelId'), str)]
    if not options['images']:
        profiles = listing(envelope, keys, config, '/inference-profiles', 'maxResults=1000&type=SYSTEM_DEFINED',
                           'inferenceProfileSummaries')
        if isinstance(profiles, str):
            return profiles
        rows += [{'id': r.get('inferenceProfileId'), 'kind': 'profile', 'provider': '-', 'input': None, 'raw': r}
                 for r in profiles if isinstance(r.get('inferenceProfileId'), str)]
    if word:
        rows = [r for r in rows if word in r['id'].lower() or word in str(r['raw'].get('modelName') or r['raw'].get('inferenceProfileName') or '').lower()]
    if options['json']:
        return json.dumps([r['raw'] for r in rows], ensure_ascii=False, separators=(',', ':'))
    default = config.get('image_model' if options['images'] else 'model', '')
    prices = config.get('prices', {})
    table = [('id', 'kind', 'provider', 'input', '$/M in', '$/M out')]
    for r in rows:
        row = prices.get(r['id'])
        table.append((cell(r['id']), r['kind'], cell(r['provider'] or '-'), cell(','.join(r['input'] or []) or '-'),
                      per_million(row, 'input'), per_million(row, 'output')))
    widths = [max(len(line[i]) for line in table) for i in range(len(table[0]))]
    lines = [('* ' if n and line[0] == cell(default) else '  ') + '  '.join(c.ljust(w) for c, w in zip(line, widths)).rstrip()
             for n, line in enumerate(table)]
    listed = any(r['id'] == default for r in rows)
    lines.append('default: ' + (cell(default) + ('' if listed else ' (not listed)') if default else 'none'))
    return '\n'.join(lines)


def model(envelope, keys, config, model_id):
    """model <id> on Bedrock: a foundation model's details, or else a system inference profile's."""
    path = '/foundation-models/' + urllib.parse.quote(model_id, safe='')
    status, result = call(envelope, keys, config, 'bedrock', 'GET', path)
    kind = 'model'
    if status in (400, 404):
        kind = 'profile'
        status, result = call(envelope, keys, config, 'bedrock', 'GET', '/inference-profiles/' + urllib.parse.quote(model_id, safe=''))
    if isinstance(result, str):
        return result
    price = config.get('prices', {}).get(model_id)
    if kind == 'model':
        details = result.get('modelDetails') if isinstance(result, dict) else None
        if not isinstance(details, dict):
            raise ProxyError('provider answer has no model details')
        detail = {'id': details.get('modelId'), 'name': details.get('modelName'), 'kind': kind,
                  'provider': details.get('providerName'), 'input': details.get('inputModalities'),
                  'output': details.get('outputModalities'), 'inference': details.get('inferenceTypesSupported'),
                  'lifecycle': (details.get('modelLifecycle') or {}).get('status')}
    else:
        if not isinstance(result, dict):
            raise ProxyError('provider answer has no inference profile')
        detail = {'id': result.get('inferenceProfileId'), 'name': result.get('inferenceProfileName'), 'kind': kind,
                  'status': result.get('status'),
                  'models': [m.get('modelArn') for m in result.get('models') or [] if isinstance(m, dict)]}
    detail['price'] = price
    return json.dumps(detail, ensure_ascii=False)


def ask(envelope, keys, config, request, attached=0):
    """One Converse call for an OpenAI chat request whose model is set: the answer in the chat-completions shape,
    or the provider's refusal as a string."""
    chosen = request.pop('model')
    payload = json.dumps(converse_request(request), ensure_ascii=False).encode()
    # The cap is the message's own: the files' bytes came from the caller's bigfiles, past it.
    if len(payload) - attached > MAX_BYTES:
        raise ProxyError('request exceeds 1048576 bytes')
    status, result = call(envelope, keys, config, 'bedrock-runtime', 'POST',
                          '/model/' + urllib.parse.quote(chosen, safe='') + '/converse', '', payload)
    if isinstance(result, str):
        return result, len(payload)
    if not isinstance(result, dict):
        raise ProxyError('provider answer has no assistant text')
    return chat_answer(result, chosen, config), len(payload)


TITAN_TEXTS_MAX = 32
COHERE_TEXTS_MAX = 96


def vector(value):
    return isinstance(value, list) and value and all(
        isinstance(x, (int, float)) and not isinstance(x, bool) and math.isfinite(x) for x in value)


def embed(envelope, keys, config, argument):
    """embed on Bedrock, answered as on OpenRouter: {"model", "vectors"}, one vector per text in order. Titan text
    models take one text a call; Cohere models up to 96 in one call, embedded as documents."""
    chosen = argument.get('model', config.get('embed_model'))
    if not isinstance(chosen, str) or not re.fullmatch(MODEL_ID, chosen):
        raise ProxyError('set Configuration embed_model or provide a request model')
    texts = argument['input']
    items = [texts] if isinstance(texts, str) else texts
    if not isinstance(items, list) or not items or not all(isinstance(t, str) and t for t in items):
        raise ProxyError('embed takes a text or a list of texts')
    family = chosen.split(".")[0]
    path = '/model/' + urllib.parse.quote(chosen, safe='') + '/invoke'
    if 'titan-embed-text' in chosen:
        if len(items) > TITAN_TEXTS_MAX:
            raise ProxyError(f'{len(items)} texts; a Titan model takes at most {TITAN_TEXTS_MAX} per embed')
        vectors = []
        for text in items:
            payload = json.dumps({'inputText': text}, ensure_ascii=False).encode()
            if len(payload) > MAX_BYTES:
                raise ProxyError('request exceeds 1048576 bytes')
            _, result = call(envelope, keys, config, 'bedrock-runtime', 'POST', path, '', payload)
            if isinstance(result, str):
                return result
            vectors.append(result.get('embedding') if isinstance(result, dict) else None)
    elif 'cohere.embed' in chosen:
        if len(items) > COHERE_TEXTS_MAX:
            raise ProxyError(f'{len(items)} texts; a Cohere model takes at most {COHERE_TEXTS_MAX} per embed')
        payload = json.dumps({'texts': items, 'input_type': 'search_document'}, ensure_ascii=False).encode()
        if len(payload) > MAX_BYTES:
            raise ProxyError('request exceeds 1048576 bytes')
        _, result = call(envelope, keys, config, 'bedrock-runtime', 'POST', path, '', payload)
        if isinstance(result, str):
            return result
        found = result.get('embeddings') if isinstance(result, dict) else None
        vectors = found.get('float') if isinstance(found, dict) else found
    else:
        raise ProxyError(f'embed on Bedrock takes a Titan text or Cohere embedding model, not {family}')
    if not isinstance(vectors, list) or len(vectors) != len(items) or not all(vector(v) for v in vectors):
        raise ProxyError('provider answer has no vectors')
    output = json.dumps({'model': chosen, 'vectors': vectors}, ensure_ascii=False, separators=(',', ':'))
    if len(output.encode()) > MAX_BYTES:
        raise ProxyError(f'{len(items)} vectors exceed the 1048576-byte answer; send fewer texts')
    return output


IMAGE_N_MAX = 4
IMAGE_READ = 48 * 1024 * 1024
IMAGE_OPTIONS = {'prompt', 'model', 'n', 'seed', 'aspect_ratio', 'output_format'}
ASPECT_RATIOS = {'16:9', '1:1', '21:9', '2:3', '3:2', '4:5', '5:4', '9:16', '9:21'}


def image(envelope, keys, config, argument):
    """(n, produce) for image on Bedrock: Amazon Nova Canvas or Titan Image models make up to four images in one call,
    Stability models one; produce() makes the paid call and answers the images in the shape #ai already stores."""
    extra = sorted(set(argument) - IMAGE_OPTIONS)
    if extra:
        raise ProxyError('on Bedrock, image takes only ' + ', '.join(sorted(IMAGE_OPTIONS)) + '; not ' + ', '.join(extra))
    prompt = argument.get('prompt')
    if not isinstance(prompt, str) or not prompt.strip():
        raise ProxyError('image needs a prompt')
    chosen = argument.get('model', config.get('image_model'))
    if not isinstance(chosen, str) or not re.fullmatch(MODEL_ID, chosen):
        raise ProxyError('set Configuration image_model or provide a request model')
    n = argument.get('n', 1)
    if type(n) is not int or not 1 <= n <= IMAGE_N_MAX:
        raise ProxyError(f'n is 1 to {IMAGE_N_MAX}')
    seed = argument.get('seed')
    if seed is not None and (type(seed) is not int or not 0 <= seed <= 2147483646):
        raise ProxyError('seed is a whole number from 0 to 2147483646')
    if chosen.startswith(('amazon.nova-canvas', 'amazon.titan-image')):
        for name in ('aspect_ratio', 'output_format'):
            if name in argument:
                raise ProxyError(f'{name} is for Stability models; {chosen} does not take it')
        settings = {'numberOfImages': n, **({'seed': seed} if seed is not None else {})}
        body = {'taskType': 'TEXT_IMAGE', 'textToImageParams': {'text': prompt}, 'imageGenerationConfig': settings}
    elif chosen.startswith('stability.'):
        if n != 1:
            raise ProxyError('a Stability model makes one image a call: set n to 1')
        if 'aspect_ratio' in argument and argument['aspect_ratio'] not in ASPECT_RATIOS:
            raise ProxyError('aspect_ratio is one of ' + ', '.join(sorted(ASPECT_RATIOS)))
        if 'output_format' in argument and argument['output_format'] not in ('png', 'jpeg', 'webp'):
            raise ProxyError('output_format is png, jpeg or webp')
        body = {'prompt': prompt, **{k: argument[k] for k in ('aspect_ratio', 'output_format', 'seed') if k in argument}}
    else:
        raise ProxyError(f'image on Bedrock takes an Amazon Nova Canvas, Titan Image or Stability model, not {chosen}')
    payload = json.dumps(body, ensure_ascii=False).encode()
    path = '/model/' + urllib.parse.quote(chosen, safe='') + '/invoke'

    def produce():
        status, result = call(envelope, keys, config, 'bedrock-runtime', 'POST', path, '', payload, IMAGE_READ)
        if isinstance(result, str):
            return status, result
        reasons = [r for r in result.get('finish_reasons') or [] if r] if isinstance(result, dict) else []
        if reasons or (isinstance(result, dict) and result.get('error')):
            return status, 'error: the provider made no image (' + str(reasons[0] if reasons else result['error'])[:200] + ')'
        images = result.get('images') if isinstance(result, dict) else None
        if not isinstance(images, list):
            return status, 'error: provider returned no image'
        return status, {'data': [{'b64_json': text} for text in images]}

    return n, produce
