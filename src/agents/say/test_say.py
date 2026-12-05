import base64
import importlib.util
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest
from unittest.mock import patch

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE.parent / 'shared'))
import deepgram_fake as fake

spec = importlib.util.spec_from_file_location('say', HERE / 'say.py')
say = importlib.util.module_from_spec(spec)
spec.loader.exec_module(say)
WAV = b'RIFFfixture-wav'


class Say(unittest.TestCase):
    """No sound: players and engines are stubs on a private PATH that record what they were asked."""

    def setUp(self):
        self.server = fake.start(self, say, WAV, 'audio/wav')
        directory = tempfile.TemporaryDirectory()
        self.addCleanup(directory.cleanup)
        self.dir = Path(directory.name)
        self.bin, self.log = self.dir / 'bin', self.dir / 'ran.log'
        self.bin.mkdir()
        self.theme = self.dir / 'theme'
        self.theme.mkdir()
        for name in ('bell', 'message'):
            (self.theme / f'{name}.oga').write_bytes(b'OggS' + name.encode())
        theme = patch.object(say, 'THEME', self.theme)
        theme.start()
        self.addCleanup(theme.stop)
        env = patch.dict(os.environ, {'PATH': str(self.bin), 'XDG_RUNTIME_DIR': directory.name,
                                      'AGENT_BUS_WORK': directory.name, 'STUB_LOG': str(self.log)})
        env.start()
        self.addCleanup(env.stop)
        # The outputs this machine has: a configured device must be one of them.
        self.sinks('hdmi.lg', 'bose.analog-5.1', 'alsa_output.usb-Bose_Corporation_Bose_USB_Audio-00.analog-surround-51')

    def sinks(self, *names):
        rows = ''.join(f'{i}\\t{name}\\tPipeWire\\ts32le 2ch 48000Hz\\tSUSPENDED\\n' for i, name in enumerate(names))
        (self.bin / 'pactl').write_text(f'#!/bin/sh\ncase "$*" in\n"list short sinks") printf \'{rows}\' ;;\n'
                                        f'"get-default-sink") echo {names[0]} ;;\nesac\n')
        (self.bin / 'pactl').chmod(0o755)

    def stub(self, name, rc=0, copy=False):
        # A player stub copies the file it was given (its last argument), so a test can check the bytes that
        # would have been heard; the espeak-ng stub writes a WAV where -w names it.
        keep = 'for last; do :; done; /bin/cp "$last" "$STUB_LOG.audio"; ' if copy else ''
        if name == 'espeak-ng':
            keep = 'printf RIFFespeak >"$2"; '
        (self.bin / name).write_text(f'#!/bin/sh\necho "{name} $*" >>"$STUB_LOG"\n{keep}echo stub failure >&2\nexit {rc}\n')
        (self.bin / name).chmod(0o755)

    def ran(self):
        return self.log.read_text().splitlines() if self.log.exists() else []

    def reply(self, body, config=None, key=''):
        answer = fake.call(say, body, config, key=key)[0]
        self.assertFalse(answer.startswith('error:'), answer)
        return json.loads(answer)

    def heard(self):
        return Path(str(self.log) + '.audio').read_bytes()

    def test_a_sound_name_plays_its_theme_file(self):
        self.stub('pw-play', copy=True)
        for body in ['message', 'play message', json.dumps({'method': 'play', 'sound': 'message'})]:
            reply = self.reply(body, key=fake.KEY)
            self.assertEqual((reply.get('played'), reply['player']), ('message', 'pw-play'))
            self.assertEqual(self.ran()[-1], f'pw-play {self.theme}/message.oga')
            self.assertEqual(self.heard(), b'OggSmessage')
        self.assertEqual(self.server.requests, [])

    def test_a_configured_sound_wins_over_the_theme_and_sounds_lists_both(self):
        self.stub('pw-play', copy=True)
        own = self.dir / 'mine.wav'
        own.write_bytes(b'RIFFmine')
        config = {'sounds': {'bell': str(own), 'deploy': str(own)}}
        self.assertEqual(self.reply('bell', config)['played'], 'bell')
        self.assertEqual(self.heard(), b'RIFFmine')
        self.assertEqual(self.reply('sounds', config), {'sounds': ['bell', 'deploy', 'message']})
        self.assertIn('not a file here', fake.call(say, 'play gone', {'sounds': {'gone': '/no/such.wav'}}, key='')[0])

    def test_sent_audio_is_played_as_sent(self):
        self.stub('paplay', copy=True)
        audio = b'\x00\x01any audio file'
        reply = json.loads(fake.call(say, json.dumps({'method': 'play', 'audio_base64': base64.b64encode(audio).decode()}), key='')[0])
        self.assertEqual((reply['played'], reply['player']), (f'{len(audio)} bytes', 'paplay'))
        self.assertEqual(self.heard(), audio)

    def test_text_that_is_not_a_sound_name_is_spoken_in_a_deepgram_voice(self):
        self.stub('pw-play', copy=True)
        self.stub('paplay')
        answer, log = fake.call(say, 'Hello there', key=fake.KEY)
        reply = json.loads(answer)
        self.assertEqual((reply['spoken'], reply['engine'], reply['player']), (11, 'deepgram', 'pw-play'))
        path, auth, _, payload = self.server.requests[-1]
        self.assertTrue(path.startswith('/v1/speak?'), path)
        self.assertIn('encoding=linear16', path)
        self.assertEqual((auth, json.loads(payload)), ('Token ' + fake.KEY, {'text': 'Hello there'}))
        self.assertEqual(len(self.ran()), 1)
        self.assertEqual(self.heard(), WAV)
        self.assertNotIn('Hello', log)
        fake.call(say, 'say message', key=fake.KEY)
        self.assertEqual(json.loads(self.server.requests[-1][3]), {'text': 'message'})

    def test_without_the_key_a_local_engine_speaks_and_deepgram_is_not_called(self):
        self.stub('spd-say')
        self.assertEqual(self.reply('Hi')['engine'], 'spd-say')
        self.assertEqual(self.ran(), ['spd-say -w -- Hi'])
        # espeak-ng is preferred: it renders a WAV that the player sends to the chosen device.
        self.stub('espeak-ng')
        self.stub('pw-play', copy=True)
        reply = self.reply('say Hello there', {'device': 'bose.analog-5.1'})
        self.assertEqual((reply['engine'], reply['player']), ('espeak-ng', 'pw-play'))
        spoke, played = self.ran()[-2:]
        self.assertRegex(spoke, r'^espeak-ng -w \S+\.wav -- Hello there$')
        self.assertEqual(played, f'pw-play --target=bose.analog-5.1 {spoke.split()[2]}')
        self.assertEqual(self.heard(), b'RIFFespeak')
        self.reply(json.dumps({'method': 'say', 'text': 'Hi', 'engine': 'spd-say'}), key=fake.KEY)
        self.assertEqual(self.ran()[-1], 'spd-say -w -- Hi')
        self.assertEqual(self.server.requests, [])

    def test_a_configured_device_is_where_every_player_plays(self):
        device = 'alsa_output.usb-Bose_Corporation_Bose_USB_Audio-00.analog-surround-51'
        self.stub('pw-play', copy=True)
        self.reply('bell', {'device': device})
        self.assertEqual(self.ran()[-1], f'pw-play --target={device} {self.theme}/bell.oga')
        self.reply('Hello', {'device': device}, key=fake.KEY)
        self.assertTrue(self.ran()[-1].startswith(f'pw-play --target={device} '), self.ran()[-1])
        self.assertEqual(self.heard(), WAV)
        (self.bin / 'pw-play').unlink()
        self.stub('paplay', copy=True)
        self.reply('bell', {'device': device})
        self.assertEqual(self.ran()[-1], f'paplay --device={device} {self.theme}/bell.oga')
        # aplay cannot name a desktop output: with a device set it is refused, not used on the default.
        (self.bin / 'paplay').unlink()
        self.stub('aplay')
        self.assertIn('chosen device needs', fake.call(say, 'bell', {'device': device}, key='')[0])
        self.assertEqual(self.reply('bell', {'device': ''})['player'], 'aplay')
        self.assertEqual(self.ran()[-1], f'aplay -q {self.theme}/bell.oga')

    def test_devices_lists_the_outputs_and_the_default(self):
        (self.bin / 'pactl').write_text('#!/bin/sh\ncase "$*" in\n'
                                        '"list short sinks") printf \'65\\thdmi.lg\\tPipeWire\\ts32le 2ch 48000Hz\\tRUNNING\\n'
                                        '139\\tbose.analog-5.1\\tPipeWire\\ts32le 6ch 48000Hz\\tSUSPENDED\\n\' ;;\n'
                                        '"get-default-sink") echo hdmi.lg ;;\nesac\n')
        (self.bin / 'pactl').chmod(0o755)
        for body in ['devices', json.dumps({'method': 'devices'})]:
            self.assertEqual(self.reply(body), {'default': 'hdmi.lg', 'devices': [
                {'name': 'hdmi.lg', 'state': 'RUNNING'}, {'name': 'bose.analog-5.1', 'state': 'SUSPENDED'}]})
        (self.bin / 'pactl').unlink()
        self.assertIn('needs pactl', fake.call(say, 'devices', key='')[0])

    def test_an_unknown_device_is_refused_with_the_outputs_there_are(self):
        self.stub('pw-play')
        answer = fake.call(say, 'bell', {'device': 'usb.gone'}, key='')[0]
        self.assertIn("no output named 'usb.gone' here; outputs: hdmi.lg, bose.analog-5.1", answer)
        self.assertEqual(self.ran(), [])

    def mac(self):
        """This test runs as on macOS: its players, voice, sound theme and device names."""
        mac = patch.multiple(say, MAC=True, PLAYERS=say.MAC_PLAYERS, ENGINES=say.MAC_ENGINES, THEME_FILES='*.aiff')
        mac.start()
        self.addCleanup(mac.stop)
        (self.theme / 'Glass.aiff').write_bytes(b'FORMglass')
        (self.bin / 'say').write_text('#!/bin/sh\necho "say $*" >>"$STUB_LOG"\n'
                                      '[ "$*" = "-a ?" ] && printf \'   71 MacBook Pro Speakers\\n  112 Ann\\047s AirPods\\n\'\nexit 0\n')
        (self.bin / 'say').chmod(0o755)

    def test_on_macos_say_speaks_and_plays_on_the_chosen_output(self):
        self.mac()
        self.assertEqual(self.reply('Hi')['engine'], 'say')
        self.assertEqual(self.ran()[-1], 'say -- Hi')
        self.reply('Hi', {'device': "Ann's AirPods"})
        self.assertEqual(self.ran()[-1], "say -a Ann's AirPods -- Hi")
        self.assertEqual(self.reply('devices')['devices'], [{'name': 'MacBook Pro Speakers', 'id': '71'}, {'name': "Ann's AirPods", 'id': '112'}])
        # afplay plays the theme on the default output; a chosen output goes through sox's coreaudio output.
        self.stub('afplay')
        self.assertEqual(self.reply('glass')['player'], 'afplay')
        self.assertEqual(self.ran()[-1], f'afplay {self.theme}/Glass.aiff')
        self.assertIn('needs sox', fake.call(say, 'glass', {'device': 'MacBook Pro Speakers'}, key='')[0])
        self.stub('sox')
        self.reply('glass', {'device': 'MacBook Pro Speakers'})
        self.assertEqual(self.ran()[-1], f'sox -q {self.theme}/Glass.aiff -t coreaudio MacBook Pro Speakers')
        self.assertIn("no output named 'HDMI' here; outputs: MacBook Pro Speakers, Ann's AirPods",
                      fake.call(say, 'Hi', {'device': 'HDMI'}, key='')[0])

    def test_missing_pieces_are_refused_by_name(self):
        self.assertIn('no audio player here', fake.call(say, 'bell', key='')[0])
        self.assertIn('nothing can speak here', fake.call(say, 'Hi', key='')[0])
        self.assertIn('no audio player here', fake.call(say, 'Hi', key=fake.KEY)[0])
        self.assertIn('needs DEEPGRAM_API_KEY', fake.call(say, json.dumps({'method': 'say', 'text': 'Hi', 'engine': 'deepgram'}), key='')[0])
        self.assertIn('is not installed here', fake.call(say, json.dumps({'method': 'say', 'text': 'Hi', 'engine': 'spd-say'}), key='')[0])
        self.assertIn("no sound named 'nope'", fake.call(say, 'play nope', key='')[0])
        with patch.dict(os.environ, {'XDG_RUNTIME_DIR': ''}):
            self.assertIn('no desktop audio session', fake.call(say, 'bell', key=fake.KEY)[0])
        self.assertEqual(self.server.requests, [])

    def test_a_failing_player_or_refusing_provider_is_an_error_answer(self):
        self.stub('pw-play', rc=3)
        self.assertEqual(fake.call(say, 'bell', key='')[0], 'error: pw-play failed (3): stub failure')
        self.server.status, self.server.payload = 401, b'Invalid credentials.'
        self.assertEqual(fake.call(say, 'Hi', key=fake.KEY)[0], 'error: 401 Invalid credentials.')
        self.assertEqual(len(self.ran()), 1)

    def test_bad_requests_are_refused_before_anything_runs(self):
        self.stub('pw-play')
        self.stub('espeak-ng')
        for body, config, reason in [
            ('say ', None, 'say needs text'),
            ('x' * 2001, None, 'at most 2000'),
            (json.dumps({'method': 'say', 'text': 'hi', 'engine': 'festival'}), None, 'engine is'),
            (json.dumps({'method': 'say', 'text': 'hi', 'model': 'Bad Model'}), None, 'voice ID'),
            (json.dumps({'method': 'play', 'sound': 'bell', 'audio_base64': 'AA=='}), None, 'exactly one of'),
            (json.dumps({'method': 'play'}), None, 'exactly one of'),
            (json.dumps({'method': 'play', 'audio_base64': 'not base64!'}), None, 'not base64'),
            (json.dumps({'method': 'play', 'audio_base64': ''}), None, 'empty'),
            (json.dumps({'method': 'play', 'file': '/etc/passwd'}), None, 'expected'),
            (json.dumps({'method': 'say', 'text': 'hi', 'volume': 3}), None, 'expected'),
            ('hi', {'player': 'x'}, 'Configuration accepts only'),
            ('hi', {'sounds': {'Bad Name': '/a.wav'}}, 'absolute file path'),
            ('hi', {'sounds': {'deploy': 'relative.wav'}}, 'absolute file path'),
            ('hi', {'device': '--volume=9'}, 'output name from devices'),
            ('hi', {'device': 'a b'}, 'output name from devices'),
        ]:
            self.assertIn(reason, fake.call(say, body, config, key=fake.KEY)[0])
        self.assertEqual((self.ran(), self.server.requests), ([], []))

    def test_package_answers_help_without_a_key(self):
        with tempfile.TemporaryDirectory() as directory:
            package = Path(directory) / 'say'
            subprocess.run([str(HERE / 'package.sh'), str(package)], check=True, capture_output=True,
                           env={**os.environ, 'PATH': '/usr/bin:/bin'})
            result = subprocess.run([str(package / 'say.py')], text=True, capture_output=True, cwd=directory,
                                    env={'PATH': '/usr/bin:/bin', 'AGENT_BUS_ASK': 'help-json'}, timeout=5)
            self.assertEqual(set(json.loads(result.stdout)['methods']), {'play', 'say', 'sounds', 'devices'})


if __name__ == '__main__':
    unittest.main()
