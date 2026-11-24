#!/usr/bin/env python3
"""Speak text aloud on this host's speakers: a Deepgram voice when the key is set, else a local engine."""
import datetime
import json
import os
from pathlib import Path
import re
import shutil
import subprocess
import sys
import tempfile
import time

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE / 'support/agents/shared' if (HERE / 'support').exists() else HERE.parent / 'shared'))
import deepgram
from metadata import dispatch
from provider_http import ProxyError, redact

MAX_TEXT = 2000
# A WAV of the longest text: 2000 characters is about three minutes at 24 kHz, 16 bits, mono.
MAX_AUDIO = 16 << 20
CEILING = 300.0
PLAYERS = (['pw-play'], ['paplay'], ['aplay', '-q'])
# Local engines speak through the host's audio themselves; each waits until it has finished.
ENGINES = {'spd-say': ['spd-say', '-w'], 'espeak-ng': ['espeak-ng']}
MODEL = re.compile(r'[a-z0-9][a-z0-9.-]{0,63}')


def request(body, config):
    if not isinstance(config, dict) or set(config) - {'engine', 'model'}:
        raise ProxyError('Configuration accepts only engine and model')
    if isinstance(body, str) and body.lstrip().startswith('{'):
        value = json.loads(body)
        if not isinstance(value, dict) or value.get('method') != 'say' or set(value) - {'method', 'text', 'model', 'engine'}:
            raise ProxyError('expected {"method":"say","text":...} with optional model and engine')
    else:
        value = {'text': body.removeprefix('say ') if isinstance(body, str) else None}
    text, engine = value.get('text'), value.get('engine', config.get('engine', 'auto'))
    model = value.get('model', config.get('model', 'aura-2-thalia-en'))
    if not isinstance(text, str) or not text.strip():
        raise ProxyError('say needs text')
    if len(text) > MAX_TEXT:
        raise ProxyError(f'text is {len(text)} characters; at most {MAX_TEXT} per call, so split it')
    if engine not in ('auto', 'deepgram', *ENGINES):
        raise ProxyError('engine is auto, deepgram, ' + ' or '.join(ENGINES))
    if not isinstance(model, str) or not MODEL.fullmatch(model):
        raise ProxyError('model is a Deepgram voice ID such as aura-2-thalia-en')
    return text, engine, model


def remaining(envelope):
    left = CEILING
    if envelope.get('deadline') and not envelope['deadline'].startswith('0001-'):
        deadline = datetime.datetime.fromisoformat(envelope['deadline'].replace('Z', '+00:00'))
        left = min(left, deadline.timestamp() - time.time() - 0.5)
    if left <= 0:
        raise TimeoutError()
    return left


def run(argv, envelope, **kwargs):
    """Run one speaking or playing command to its end, inside the message deadline."""
    try:
        result = subprocess.run(argv, capture_output=True, timeout=remaining(envelope), **kwargs)
    except subprocess.TimeoutExpired:
        raise TimeoutError() from None
    if result.returncode:
        reason = (result.stderr or b'').decode(errors='replace').strip().splitlines()
        raise ProxyError(f'{argv[0]} failed ({result.returncode}): ' + (reason[-1][:200] if reason else 'no message'))


def answer(envelope, config, key):
    text, engine, model = request(envelope['body'], config)
    if not os.environ.get('XDG_RUNTIME_DIR'):
        raise ProxyError('no desktop audio session: run say in the user-account runner of the person at this machine, with its sandbox off')
    if engine == 'auto':
        engine = 'deepgram' if key else next((name for name, argv in ENGINES.items() if shutil.which(argv[0])), None)
        if engine is None:
            raise ProxyError('nothing can speak here: set DEEPGRAM_API_KEY, or install speech-dispatcher (spd-say) or espeak-ng')
    started = time.monotonic()
    if engine == 'deepgram':
        if not key:
            raise ProxyError('engine deepgram needs DEEPGRAM_API_KEY in this agent\'s private host env file')
        player = next((argv for argv in PLAYERS if shutil.which(argv[0])), None)
        if player is None:
            raise ProxyError('no audio player here: install pipewire-utils (pw-play), pulseaudio-utils (paplay) or alsa-utils (aplay)')
        audio = {}

        def keep(_type, raw):
            audio['wav'] = raw
            return ''
        refused = deepgram.call(envelope, key, '/v1/speak', {'model': model, 'encoding': 'linear16', 'container': 'wav'},
                                json.dumps({'text': text}, ensure_ascii=False).encode(), 'application/json', keep,
                                {'model': model, 'characters': len(text)}, limit=MAX_AUDIO, ceiling=CEILING)
        if 'wav' not in audio:
            return refused
        with tempfile.NamedTemporaryFile(suffix='.wav', dir=os.environ.get('AGENT_BUS_WORK') or None) as file:
            file.write(audio['wav'])
            file.flush()
            run([*player, file.name], envelope)
        used = player[0]
    else:
        argv = ENGINES[engine]
        if not shutil.which(argv[0]):
            raise ProxyError(f'engine {engine} is not installed here')
        run([*argv, '--', text] if engine == 'spd-say' else [*argv, text], envelope)
        used = engine
    return json.dumps({'spoken': True, 'engine': engine, 'player': used, 'characters': len(text),
                       'seconds': round(time.monotonic() - started, 1)})


def main():
    result = dispatch(HERE, os.environ.get('AGENT_BUS_ASK'))
    if result is not None:
        print(result)
        return 0
    key = os.environ.get(deepgram.KEY_NAME, '')
    try:
        raw = sys.stdin.buffer.read(8 << 20)
        output = answer(json.loads(raw), json.loads(os.environ.get('AGENT_BUS_CONFIG', '{}')), key)
    except TimeoutError:
        output = 'error: speaking did not finish before the deadline'
    except ProxyError as error:
        output = 'error: ' + redact(str(error), key)
    except (ValueError, TypeError, KeyError):
        output = 'error: invalid message or Configuration'
    print(output)
    return 0


if __name__ == '__main__':
    sys.exit(main())
