#!/usr/bin/env python3
"""Sound on this host's speakers: play a sound file, or speak text in a Deepgram voice or a local engine."""
import base64
import binascii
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
MAC = sys.platform == 'darwin'
# Each player with how it names an output device; aplay cannot reach a PipeWire or PulseAudio output by name.
# On macOS afplay plays on the default output only, so a chosen device plays through sox's coreaudio output.
MAC_PLAYERS = ((['sox', '-q'], ['-t', 'coreaudio', '{}']), (['afplay'], None))
PLAYERS = MAC_PLAYERS if MAC else ((['pw-play'], ['--target={}']), (['paplay'], ['--device={}']), (['aplay', '-q'], None))
# espeak-ng writes a WAV that a player plays, so it reaches the chosen device; spd-say speaks through
# speech-dispatcher's own output and waits until it has finished; macOS say speaks on the chosen device itself.
MAC_ENGINES = {'say': ['say']}
ENGINES = MAC_ENGINES if MAC else {'espeak-ng': ['espeak-ng', '-w'], 'spd-say': ['spd-say', '-w']}
# The sound theme the system ships: freedesktop's bell, complete, message and the rest; macOS's glass, ping and the rest.
THEME = Path('/System/Library/Sounds') if MAC else Path('/usr/share/sounds/freedesktop/stereo')
THEME_FILES = '*.aiff' if MAC else '*.og[ag]'
MODEL = re.compile(r'[a-z0-9][a-z0-9.-]{0,63}')
NAME = re.compile(r'[a-z0-9][a-z0-9_-]{0,63}')
DEVICE = re.compile(r'[A-Za-z0-9][A-Za-z0-9._:@-]{0,199}')
# A macOS output name has spaces and apostrophes, such as "Ann's AirPods"; it is never given to a shell.
MAC_DEVICE = re.compile(r"[A-Za-z0-9][A-Za-z0-9 '._:@()-]{0,199}")
METHODS = {'play': {'sound', 'audio_base64'}, 'say': {'text', 'model', 'engine'}, 'sounds': set(), 'devices': set()}


def sounds(config):
    """Every name play accepts, mapped to its file: the theme's, then the Configuration's, which win."""
    found = {path.name.split('.')[0].lower(): path for path in sorted(THEME.glob(THEME_FILES))} if THEME.is_dir() else {}
    for name, path in config.get('sounds', {}).items():
        found[name] = Path(path)
    return found


def check(config):
    if not isinstance(config, dict) or set(config) - {'engine', 'model', 'sounds', 'device'}:
        raise ProxyError('Configuration accepts only engine, model, sounds and device')
    if config.get('device', '') != '' and not (isinstance(config['device'], str) and (MAC_DEVICE if MAC else DEVICE).fullmatch(config['device'])):
        raise ProxyError('Configuration device is an output name from devices')
    named = config.get('sounds', {})
    if not isinstance(named, dict) or not all(isinstance(k, str) and NAME.fullmatch(k) and isinstance(v, str) and v.startswith('/')
                                              for k, v in named.items()):
        raise ProxyError('Configuration sounds maps a name (a-z, 0-9, _ and -) to an absolute file path')


def request(body, config):
    """The call as (method, value): play a sound, say text, or list the sounds."""
    check(config)
    if isinstance(body, str) and body.lstrip().startswith('{'):
        value = json.loads(body)
        method = value.get('method') if isinstance(value, dict) else None
        if method not in METHODS or set(value) - METHODS[method] - {'method'}:
            raise ProxyError('expected {"method":"play","sound":...} or audio_base64, {"method":"say","text":...}, {"method":"sounds"} or {"method":"devices"}')
        return method, value
    if not isinstance(body, str):
        raise ProxyError('expected a sound name, text, or JSON')
    word, _, rest = body.strip().partition(' ')
    if word in ('sounds', 'devices') and not rest:
        return word, {}
    if word == 'play':
        return 'play', {'sound': rest.strip()}
    if word == 'say':
        return 'say', {'text': rest}
    # A bare known sound name plays it; any other text is spoken.
    if body.strip() in sounds(config):
        return 'play', {'sound': body.strip()}
    return 'say', {'text': body}


def remaining(envelope):
    left = CEILING
    if envelope.get('deadline') and not envelope['deadline'].startswith('0001-'):
        deadline = datetime.datetime.fromisoformat(envelope['deadline'].replace('Z', '+00:00'))
        left = min(left, deadline.timestamp() - time.time() - 0.5)
    if left <= 0:
        raise TimeoutError()
    return left


def run(argv, envelope):
    """Run one speaking or playing command to its end, inside the message deadline."""
    try:
        result = subprocess.run(argv, capture_output=True, timeout=remaining(envelope))
    except subprocess.TimeoutExpired:
        raise TimeoutError() from None
    if result.returncode:
        reason = (result.stderr or b'').decode(errors='replace').strip().splitlines()
        raise ProxyError(f'{argv[0]} failed ({result.returncode}): ' + (reason[-1][:200] if reason else 'no message'))


def player(config):
    """The first player installed, and a function giving its command for a file on the configured device."""
    device = config.get('device')
    if device:
        known(device)
    for argv, target in PLAYERS:
        if shutil.which(argv[0]) and (target or not device):
            if not device:
                return argv[0], lambda file, argv=argv: [*argv, file]
            # sox reads the file first and writes to the device after it; pw-play and paplay take the device first.
            if MAC:
                return argv[0], lambda file, argv=argv: [*argv, file, *[t.format(device) for t in target]]
            return argv[0], lambda file, argv=argv: [*argv, *[t.format(device) for t in target], file]
    if MAC:
        raise ProxyError('playing on a chosen device needs sox (brew install sox); afplay plays only on the default output')
    if device:
        raise ProxyError('playing on a chosen device needs pipewire-utils (pw-play) or pulseaudio-utils (paplay)')
    raise ProxyError('no audio player here: install pipewire-utils (pw-play), pulseaudio-utils (paplay) or alsa-utils (aplay)')


def known(device):
    """Refuse a configured device this machine does not have, naming the ones it has."""
    names = [d['name'] for d in devices()['devices']]
    if device not in names:
        raise ProxyError(f'no output named {device!r} here; outputs: ' + (', '.join(names) or 'none'))


def devices():
    """The outputs a device setting may name, with the system default."""
    if MAC:
        return mac_devices()
    if not shutil.which('pactl'):
        raise ProxyError('listing devices needs pactl (pulseaudio-utils, or pipewire-pulseaudio)')
    try:
        listed = subprocess.run(['pactl', 'list', 'short', 'sinks'], capture_output=True, text=True, timeout=10)
        default = subprocess.run(['pactl', 'get-default-sink'], capture_output=True, text=True, timeout=10)
    except subprocess.TimeoutExpired:
        raise TimeoutError() from None
    if listed.returncode:
        raise ProxyError('pactl failed: ' + (listed.stderr.strip().splitlines() or ['no message'])[-1][:200])
    rows = [line.split('\t') for line in listed.stdout.splitlines() if line.count('\t') >= 1]
    return {'devices': [{'name': row[1], 'state': row[-1]} for row in rows], 'default': default.stdout.strip()}


def mac_devices():
    """macOS outputs as say lists them, each line an ID and a name; the default is the system's choice."""
    try:
        listed = subprocess.run(['say', '-a', '?'], capture_output=True, text=True, timeout=10)
    except subprocess.TimeoutExpired:
        raise TimeoutError() from None
    if listed.returncode:
        raise ProxyError('say -a ? failed: ' + (listed.stderr.strip().splitlines() or ['no message'])[-1][:200])
    rows = [line.strip().split(None, 1) for line in listed.stdout.splitlines()]
    return {'devices': [{'name': row[1], 'id': row[0]} for row in rows if len(row) == 2 and row[0].isdigit()], 'default': ''}


def play_bytes(audio, envelope, config):
    name, command = player(config)
    # sox and afplay pick the format from the suffix; Deepgram and espeak-ng give WAV.
    with tempfile.NamedTemporaryFile(suffix='.wav' if MAC else '.audio', dir=os.environ.get('AGENT_BUS_WORK') or None) as file:
        file.write(audio)
        file.flush()
        run(command(file.name), envelope)
    return name


def play(value, config, envelope):
    if ('sound' in value) == ('audio_base64' in value):
        raise ProxyError('play takes exactly one of sound (a name) and audio_base64')
    if 'sound' in value:
        name = value['sound']
        known = sounds(config)
        if not isinstance(name, str) or name not in known:
            raise ProxyError(f'no sound named {str(name)[:64]!r}; ask for sounds to list them')
        if not known[name].is_file():
            raise ProxyError(f'sound {name!r} names {known[name]}, which is not a file here')
        player_name, command = player(config)
        run(command(str(known[name])), envelope)
        return {'played': name, 'player': player_name}
    try:
        audio = base64.b64decode(value['audio_base64'], validate=True)
    except (binascii.Error, TypeError, ValueError):
        raise ProxyError('audio_base64 is not base64') from None
    if not audio:
        raise ProxyError('audio_base64 is empty')
    return {'played': f'{len(audio)} bytes', 'player': play_bytes(audio, envelope, config)}


def speak(value, config, envelope, key):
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
    if engine == 'auto':
        engine = 'deepgram' if key else next((name for name, argv in ENGINES.items() if shutil.which(argv[0])), None)
        if engine is None:
            raise ProxyError('nothing can speak here: set DEEPGRAM_API_KEY, or install speech-dispatcher (spd-say) or espeak-ng')
    if engine == 'say':
        # macOS say speaks on the chosen output itself (-a), so no player is involved.
        device = config.get('device')
        if device:
            known(device)
        run(['say', *(['-a', device] if device else []), '--', text], envelope)
        return {'spoken': len(text), 'engine': engine, 'player': engine}
    if engine != 'deepgram':
        argv = ENGINES[engine]
        if not shutil.which(argv[0]):
            raise ProxyError(f'engine {engine} is not installed here')
        if engine == 'spd-say':
            run([*argv, '--', text], envelope)
            return {'spoken': len(text), 'engine': engine, 'player': engine}
        player_name, command = player(config)
        with tempfile.NamedTemporaryFile(suffix='.wav', dir=os.environ.get('AGENT_BUS_WORK') or None) as file:
            run([*argv, file.name, '--', text], envelope)
            run(command(file.name), envelope)
        return {'spoken': len(text), 'engine': engine, 'player': player_name}
    if not key:
        raise ProxyError('engine deepgram needs DEEPGRAM_API_KEY in this agent\'s private host env file')
    player(config)
    audio = {}

    def keep(_type, raw):
        audio['wav'] = raw
        return ''
    refused = deepgram.call(envelope, key, '/v1/speak', {'model': model, 'encoding': 'linear16', 'container': 'wav'},
                            json.dumps({'text': text}, ensure_ascii=False).encode(), 'application/json', keep,
                            {'model': model, 'characters': len(text)}, limit=MAX_AUDIO, ceiling=CEILING)
    if 'wav' not in audio:
        raise ProxyError(refused.removeprefix('error: '))
    return {'spoken': len(text), 'engine': 'deepgram', 'player': play_bytes(audio['wav'], envelope, config)}


def answer(envelope, config, key):
    method, value = request(envelope['body'], config)
    if method == 'sounds':
        return json.dumps({'sounds': sorted(sounds(config))})
    if not MAC and not os.environ.get('XDG_RUNTIME_DIR'):
        raise ProxyError('no desktop audio session: run say in the user-account runner of the person at this machine, with its sandbox off')
    if method == 'devices':
        return json.dumps(devices())
    started = time.monotonic()
    reply = play(value, config, envelope) if method == 'play' else speak(value, config, envelope, key)
    return json.dumps({**reply, 'seconds': round(time.monotonic() - started, 1)})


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
        output = 'error: playing did not finish before the deadline'
    except ProxyError as error:
        output = 'error: ' + redact(str(error), key)
    except (ValueError, TypeError, KeyError, AttributeError):
        output = 'error: invalid message or Configuration'
    print(output)
    return 0


if __name__ == '__main__':
    sys.exit(main())
