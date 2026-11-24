#!/usr/bin/env python3
"""Text to speech through Deepgram, to an audio file: one bounded request per call, the key never on the bus."""
import base64
import json
from pathlib import Path
import re
import sys

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE / 'support/agents/shared' if (HERE / 'support').exists() else HERE.parent / 'shared'))
import deepgram
from provider_http import ProxyError

MAX_TEXT = 2000
# Base64 grows audio by a third; the reply must stay under the bus's 1 MiB body.
MAX_AUDIO = 760 * 1024
# encoding name: (Deepgram query, content type)
ENCODINGS = {
    'mp3': ({'encoding': 'mp3'}, 'audio/mpeg'),
    'opus': ({'encoding': 'opus', 'container': 'ogg'}, 'audio/ogg'),
    'flac': ({'encoding': 'flac'}, 'audio/flac'),
    'aac': ({'encoding': 'aac'}, 'audio/aac'),
    'wav': ({'encoding': 'linear16', 'container': 'wav'}, 'audio/wav'),
}
MODEL = re.compile(r'[a-z0-9][a-z0-9.-]{0,63}')


def request(body, config):
    if not isinstance(config, dict) or set(config) - {'model', 'encoding'}:
        raise ProxyError('Configuration accepts only model and encoding')
    if isinstance(body, str) and body.lstrip().startswith('{'):
        value = json.loads(body)
        if not isinstance(value, dict) or value.get('method') != 'speak' or set(value) - {'method', 'text', 'model', 'encoding'}:
            raise ProxyError('expected {"method":"speak","text":...} with optional model and encoding')
    else:
        value = {'text': body.removeprefix('speak ') if isinstance(body, str) else None}
    text = value.get('text')
    model = value.get('model', config.get('model', 'aura-2-thalia-en'))
    encoding = value.get('encoding', config.get('encoding', 'mp3'))
    if not isinstance(text, str) or not text.strip():
        raise ProxyError('speak needs text')
    if len(text) > MAX_TEXT:
        raise ProxyError(f'text is {len(text)} characters; at most {MAX_TEXT} per call, so split it')
    if not isinstance(model, str) or not MODEL.fullmatch(model):
        raise ProxyError('model is a Deepgram voice ID such as aura-2-thalia-en')
    if encoding not in ENCODINGS:
        raise ProxyError('encoding is one of ' + ', '.join(ENCODINGS))
    return text, model, encoding


def answer(envelope, config, key):
    text, model, encoding = request(envelope['body'], config)
    query, content_type = ENCODINGS[encoding]

    def shape(_type, raw):
        if len(raw) > MAX_AUDIO:
            raise ProxyError(f'audio is {len(raw)} bytes, over the {MAX_AUDIO} a reply holds; send shorter text')
        return json.dumps({'content_type': content_type, 'bytes': len(raw), 'characters': len(text),
                           'model': model, 'audio_base64': base64.b64encode(raw).decode()})

    payload = json.dumps({'text': text}, ensure_ascii=False).encode()
    return deepgram.call(envelope, key, '/v1/speak', {'model': model, **query}, payload,
                         'application/json', shape, {'model': model, 'characters': len(text)})


if __name__ == '__main__':
    sys.exit(deepgram.main(HERE, answer))
