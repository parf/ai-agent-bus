#!/usr/bin/env python3
"""Speech to text through Deepgram: one bounded request per call, the key never on the bus."""
import base64
import binascii
import json
from pathlib import Path
import re
import sys

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE / 'support/agents/shared' if (HERE / 'support').exists() else HERE.parent / 'shared'))
import deepgram
from provider_http import ProxyError

MODEL = re.compile(r'[a-z0-9][a-z0-9.-]{0,63}')
LANGUAGE = re.compile(r'[a-z]{2,3}(-[A-Za-z0-9]{2,8})?|multi')
CONTENT_TYPE = re.compile(r'(audio|video)/[a-z0-9.+-]{1,40}')
KEYS = {'method', 'url', 'audio_base64', 'content_type', 'model', 'language', 'diarize'}


def request(body, config):
    if not isinstance(config, dict) or set(config) - {'model', 'language'}:
        raise ProxyError('Configuration accepts only model and language')
    if isinstance(body, str) and body.lstrip().startswith('{'):
        value = json.loads(body)
        if not isinstance(value, dict) or value.get('method') != 'transcribe' or set(value) - KEYS:
            raise ProxyError('expected {"method":"transcribe"} with url or audio_base64; optional content_type, model, language, diarize')
    else:
        value = {'url': body.removeprefix('transcribe ').strip() if isinstance(body, str) else None}
    model = value.get('model', config.get('model', 'nova-3'))
    language = value.get('language', config.get('language'))
    diarize = value.get('diarize', False)
    if not isinstance(model, str) or not MODEL.fullmatch(model):
        raise ProxyError('model is a Deepgram model ID such as nova-3')
    if language is not None and (not isinstance(language, str) or not LANGUAGE.fullmatch(language)):
        raise ProxyError('language is a code such as en or en-US, or multi')
    if not isinstance(diarize, bool):
        raise ProxyError('diarize is true or false')
    query = {'model': model, 'smart_format': 'true'}
    if language:
        query['language'] = language
    else:
        query['detect_language'] = 'true'
    if diarize:
        query.update({'diarize': 'true', 'paragraphs': 'true'})
    if ('url' in value) == ('audio_base64' in value):
        raise ProxyError('send exactly one of url and audio_base64')
    if 'url' in value:
        url = value['url']
        if not isinstance(url, str) or not re.fullmatch(r'https://\S{1,2000}', url):
            raise ProxyError('url is one https:// address Deepgram can fetch')
        return query, json.dumps({'url': url}).encode(), 'application/json', model
    content_type = value.get('content_type', 'audio/*')
    if not isinstance(content_type, str) or not (content_type == 'audio/*' or CONTENT_TYPE.fullmatch(content_type)):
        raise ProxyError('content_type is an audio/... or video/... type')
    try:
        audio = base64.b64decode(value['audio_base64'], validate=True)
    except (binascii.Error, TypeError, ValueError):
        raise ProxyError('audio_base64 is not base64') from None
    if not audio:
        raise ProxyError('audio_base64 is empty')
    return query, audio, content_type, model


def answer(envelope, config, key):
    query, payload, content_type, model = request(envelope['body'], config)

    def shape(_type, raw):
        result = json.loads(raw)
        channel = result['results']['channels'][0]
        best = channel['alternatives'][0]
        reply = {'transcript': best['transcript'], 'confidence': best.get('confidence'),
                 'duration': result.get('metadata', {}).get('duration'), 'model': model}
        if channel.get('detected_language'):
            reply['language'] = channel['detected_language']
        if query.get('diarize'):
            reply['paragraphs'] = best.get('paragraphs', {}).get('transcript', '').strip()
        return json.dumps(reply, ensure_ascii=False)

    return deepgram.call(envelope, key, '/v1/listen', query, payload, content_type, shape, {'model': model})


if __name__ == '__main__':
    sys.exit(deepgram.main(HERE, answer))
