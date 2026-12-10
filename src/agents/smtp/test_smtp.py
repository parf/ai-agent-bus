import base64
import contextlib
import datetime
from email import policy
from email.parser import BytesParser
import importlib.util
import io
import json
import os
from pathlib import Path
import re
import signal
import socket
import socketserver
import ssl
import subprocess
import sys
import tempfile
import threading
import time
import unittest
from unittest.mock import patch

HERE = Path(__file__).resolve().parent
spec = importlib.util.spec_from_file_location('mail_smtp', os.environ.get('SMTP_SOURCE', str(HERE / 'smtp.py')))
smtp = importlib.util.module_from_spec(spec)
spec.loader.exec_module(smtp)
USER, PASSWORD = 'fixture-account', 'fixture-password-012345'


class Handler(socketserver.BaseRequestHandler):
    def handle(self):
        sock = self.request
        sock.settimeout(2)
        secured = self.server.mode == 'tls'
        try:
            if secured:
                sock = self.server.context.wrap_socket(sock, server_side=True)
            reader = sock.makefile('rb')
            def send(line):
                sock.sendall(line + b'\r\n')
            send(b'220 fixture ESMTP')
            while True:
                line = reader.readline(4097)
                if not line:
                    break
                self.server.commands.append((secured, line))
                verb = line.split(b' ', 1)[0].strip().upper()
                if verb == b'EHLO':
                    send(b'250-fixture')
                    if self.server.starttls and not secured:
                        send(b'250-STARTTLS')
                    send(b'250 AUTH ' + (getattr(self.server, 'auth_names', b'PLAIN') if self.server.auth else b'OTHER'))
                elif verb == b'STARTTLS':
                    if self.server.fail_tls:
                        send(b'454 TLS unavailable')
                    else:
                        send(b'220 upgrade')
                        reader.close()
                        sock = self.server.context.wrap_socket(sock, server_side=True)
                        reader = sock.makefile('rb')
                        secured = True
                elif verb == b'AUTH':
                    self.server.auths.append(line)
                    if line.split()[1] == b'XOAUTH2':
                        if self.server.password_ok:
                            send(b'235 authenticated')
                        else:
                            send(b'334 ' + base64.b64encode(b'{"error":"' + getattr(self.server, 'oauth_error', PASSWORD.encode()) + b'"}'))
                            self.server.oauth_empty = reader.readline(4097)
                            send(b'535 XOAUTH2 refused ' + getattr(self.server, 'oauth_error', PASSWORD.encode()))
                    elif not self.server.password_ok:
                        send(b'535 ' + PASSWORD.encode())
                    elif base64.b64decode(line.split()[2]) != b'\x00' + USER.encode() + b'\x00' + PASSWORD.encode():
                        send(b'535 bad credentials')
                    else:
                        send(b'235 authenticated')
                elif verb == b'MAIL':
                    self.server.senders.append(line)
                    send(b'250 sender ok')
                elif verb == b'RCPT':
                    self.server.recipients.append(line)
                    send(b'550 refused ' + PASSWORD.encode() if b'blocked@' in line else b'250 recipient ok')
                elif verb == b'DATA':
                    send(b'354 send data')
                    raw = bytearray()
                    while True:
                        chunk = reader.readline(2 * smtp.MAX_BYTES)
                        if not chunk:
                            return
                        if chunk == b'.\r\n':
                            break
                        raw.extend(chunk[1:] if chunk.startswith(b'..') else chunk)
                    self.server.messages.append(bytes(raw))
                    if self.server.cut:
                        break
                    if self.server.before_data_reply is not None:
                        self.server.before_data_reply()
                    send(str(self.server.data_code).encode() + b' ' + getattr(self.server, 'acceptance', b'fixture-queue-id'))
                elif verb == b'RSET':
                    send(b'250 reset')
                else:
                    send(b'221 bye')
                    break
            reader.close()
        except (ssl.SSLError, OSError):
            pass
        finally:
            sock.close()


class Server(socketserver.ThreadingTCPServer):
    allow_reuse_address = True
    daemon_threads = True


class SMTPTests(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        scratch = HERE.parents[2] / 'tmp'
        scratch.mkdir(exist_ok=True)
        cls.temp = tempfile.TemporaryDirectory(dir=scratch, prefix='smtp-fixture-')
        cls.addClassCleanup(cls.temp.cleanup)
        cls.cert, cls.key = [str(Path(cls.temp.name) / name) for name in ('cert.pem', 'key.pem')]
        subprocess.run(['openssl', 'req', '-x509', '-newkey', 'rsa:2048', '-nodes', '-keyout', cls.key,
                        '-out', cls.cert, '-days', '1', '-subj', '/CN=fixture', '-addext', 'subjectAltName=IP:127.0.0.1'],
                       check=True, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)

    def setUp(self):
        self.server = Server(('127.0.0.1', 0), Handler)
        self.server.context = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
        self.server.context.load_cert_chain(self.cert, self.key)
        self.server.mode = 'starttls'
        self.server.starttls = self.server.auth = self.server.password_ok = True
        self.server.fail_tls = self.server.cut = False
        self.server.before_data_reply = None
        self.server.data_code = 250
        self.server.commands, self.server.messages = [], []
        self.server.auths, self.server.senders, self.server.recipients = [], [], []
        thread = threading.Thread(target=self.server.serve_forever, kwargs={'poll_interval': .01}, daemon=True)
        thread.start()
        self.addCleanup(self.server.server_close)
        self.addCleanup(thread.join)
        self.addCleanup(self.server.shutdown)
        actual = socket.create_connection
        def only_fixture(address, *args, **kwargs):
            if address != ('127.0.0.1', self.server.server_address[1]):
                raise AssertionError('external connection forbidden')
            return actual(address, *args, **kwargs)
        self.addCleanup(patch.stopall)
        patch('socket.create_connection', side_effect=only_fixture).start()
        self.config = {'host': '127.0.0.1', 'port': self.server.server_address[1], 'mode': 'starttls',
                       'sender': 'sender@example.com', 'cafile': self.cert}
        self.env = {'SMTP_USERNAME': USER, 'SMTP_PASSWORD': PASSWORD}
        self.body = {'method': 'send', 'to': ['Bob@Example.COM'], 'subject': 'Fixture', 'text': 'first\n.\nlast'}
        self.envelope = {'message_id': 'daemon-delivered-id', 'body': json.dumps(self.body)}

    def call(self, **kwargs):
        if 'body' in kwargs:
            self.envelope['body'] = json.dumps(kwargs['body'])
        return json.loads(smtp.answer(self.envelope, self.config, self.env)[0])

    def test_starttls_once_recipient_bcc_and_crlf(self):
        self.body.update(cc=['copy@example.com'], bcc=['blind@example.com'])
        result = self.call(body=self.body)
        self.assertEqual(result['outcome'], 'accepted')
        self.assertEqual(len(self.server.messages), 1)
        self.assertEqual(len(self.server.auths), 1)
        self.assertEqual(self.server.senders, [b'mail from:<sender@example.com>\r\n'])
        self.assertEqual(self.server.recipients, [b'rcpt to:<Bob@example.com>\r\n', b'rcpt to:<copy@example.com>\r\n', b'rcpt to:<blind@example.com>\r\n'])
        raw = self.server.messages[0]
        self.assertIsNone(re.search(rb'(?<!\r)\n|\r(?!\n)', raw))
        parsed = BytesParser(policy=policy.default).parsebytes(raw)
        self.assertIsNone(parsed['Bcc'])
        self.assertIsNotNone(parsed['Date'])
        self.assertEqual([line for _, line in self.server.commands if line.startswith(b'ehlo')], [b'ehlo example.com\r\n', b'ehlo example.com\r\n'])
        self.assertEqual(str(parsed['From']), 'sender@example.com')
        self.assertEqual(parsed.get_content(), 'first\r\n.\r\nlast\r\n')
        commands = self.server.commands
        auth_at = next(i for i, (_, line) in enumerate(commands) if line.startswith(b'AUTH'))
        self.assertTrue(commands[auth_at][0])
        self.assertEqual([secure for secure, line in commands[:auth_at] if line.startswith(b'ehlo')], [False, True])

    def test_russian_body_is_seven_bit_and_decodes(self):
        text = 'Отчёт: всё готово.\n.\nПроверка'
        self.assertEqual(self.call(body={**self.body, 'text': text, 'html': '<p>Готово</p>'})['outcome'], 'accepted')
        raw = self.server.messages[0]
        self.assertTrue(raw.isascii())
        parsed = BytesParser(policy=policy.default).parsebytes(raw)
        self.assertEqual(parsed.get_body(preferencelist=('plain',)).get_content().replace('\r\n', '\n').rstrip(), text)
        self.assertIn('Готово', parsed.get_body(preferencelist=('html',)).get_content())

    def test_self_recipient_is_not_redacted(self):
        self.env['SMTP_USERNAME'] = 'sender@example.com'
        # This check concerns output shaping, not a fixture account's auth policy.
        with patch.object(smtp.SMTP, 'auth', return_value=(235, b'ok')):
            result = self.call(body={**self.body, 'to': ['sender@example.com']})
        self.assertEqual(result['accepted'], ['sender@example.com'])

    def test_duplicate_keys_controls_and_unique_envelope(self):
        self.envelope['body'] = json.dumps(self.body)[:-1] + ',"method":"send"}'
        self.assertEqual(self.call()['outcome'], 'not_sent')
        for field in ('text', 'html'):
            self.assertEqual(self.call(body={**self.body, field: 'a\x00b'})['outcome'], 'not_sent')
        for target in ('a%b@example.com', 'a|b@example.com', 'a`b@example.com'):
            self.assertEqual(self.call(body={**self.body, 'to': [target]})['outcome'], 'not_sent')
        self.assertEqual(smtp.address('user@example.xn--p1ai'), 'user@example.xn--p1ai')
        self.assertEqual(self.server.commands, [])
        self.assertEqual(self.call(body={**self.body, 'bcc': self.body['to']})['outcome'], 'accepted')
        self.assertEqual(len(self.server.recipients), 1)

    def test_bad_credentials_and_ca_file_have_clear_errors(self):
        self.env['SMTP_PASSWORD'] = 'пароль'
        result = self.call()
        self.assertEqual(result['outcome'], 'not_sent')
        self.assertIn('ASCII', result['error'])
        self.assertNotIn('пароль', json.dumps(result, ensure_ascii=False))
        self.config['cafile'] = str(HERE / 'no-such-ca.pem')
        self.assertIn('existing public CA', self.call()['error'])
        self.assertEqual(self.server.commands, [])

    def test_implicit_tls(self):
        self.server.mode = self.config['mode'] = 'tls'
        self.assertEqual(self.call()['outcome'], 'accepted')
        self.assertTrue(all(secure for secure, _ in self.server.commands))
        self.assertFalse(any(line.startswith(b'STARTTLS') for _, line in self.server.commands))

    def test_missing_starttls_and_failed_upgrade_never_auth(self):
        self.server.starttls = False
        self.assertEqual(self.call()['outcome'], 'not_sent')
        self.server.starttls = True
        self.server.fail_tls = True
        self.assertEqual(self.call()['outcome'], 'refused')
        self.assertEqual(self.server.auths, [])
        self.assertEqual(self.server.messages, [])

    def test_certificate_verification_and_hostname(self):
        self.config.pop('cafile')
        self.assertEqual(self.call()['outcome'], 'not_sent')
        self.assertEqual(self.server.auths, [])
        context = smtp.tls_context(self.cert)
        self.assertTrue(context.check_hostname)
        self.assertEqual(context.verify_mode, ssl.CERT_REQUIRED)
        self.assertGreaterEqual(context.minimum_version, ssl.TLSVersion.TLSv1_2)
        # Same trusted CA but wrong name, on a local socket, never DNS/provider I/O.
        self.server.mode = 'tls'
        with socket.create_connection(('127.0.0.1', self.server.server_address[1])) as conn:
            with self.assertRaises(ssl.SSLCertVerificationError):
                context.wrap_socket(conn, server_hostname='wrong.example')

    def test_recipient_allowlist_exact_domain_and_local_case(self):
        self.config['recipients'] = ['example.com']
        self.assertEqual(self.call()['outcome'], 'accepted')
        count = len(self.server.commands)
        self.assertEqual(self.call(body={**self.body, 'to': ['Bob@example.com.evil.test']})['outcome'], 'not_sent')
        self.assertEqual(len(self.server.commands), count)
        self.config['recipients'] = ['Bob@example.com']
        self.envelope['body'] = json.dumps(self.body)
        self.assertEqual(self.call()['outcome'], 'accepted')
        count = len(self.server.commands)
        for target in ['Bob@example.com.evil.test', 'bob@example.com']:
            self.body['to'] = [target]
            self.assertEqual(self.call(body=self.body)['outcome'], 'not_sent')
        self.assertEqual(len(self.server.commands), count)

    def test_invalid_headers_sender_and_recipients_never_connect(self):
        for delta in [{'subject': 'hi\r\nBcc: other@example.com'}, {'from': 'other@example.com'},
                      {'to': ['Name <bob@example.com>']}, {'to': ['a@example.com,b@example.com']},
                      {'to': ['a\r\n@example.com']}, {'to': ['a@éxample.com']},
                      {'to': [f'a{i}@example.com' for i in range(21)]}, {'subject': 'x' * 999}]:
            self.assertEqual(self.call(body={**self.body, **delta})['outcome'], 'not_sent')
        self.assertEqual(self.server.commands, [])

    def test_message_id_from_envelope_only(self):
        cfg = smtp.configuration(self.config)
        _, a = smtp.build(self.envelope, cfg)
        _, b = smtp.build(self.envelope, cfg)
        parse = lambda raw: BytesParser(policy=policy.default).parsebytes(raw)['Message-ID']
        self.assertEqual(parse(a), parse(b))
        self.assertTrue(str(parse(a)).endswith('@example.com>'))
        self.envelope['message_id'] = 'different-daemon-id'
        self.assertNotEqual(parse(a), parse(smtp.build(self.envelope, cfg)[1]))
        self.assertEqual(self.call(body={**self.body, 'message_id': 'forged'})['outcome'], 'not_sent')

    def test_caller_headers_go_out_byte_for_byte_and_the_answer_names_the_message_id(self):
        references = ' '.join(f'<id{i}@example.org>' for i in range(30))
        headers = {'In-Reply-To': '<req@example.org>', 'References': references,
                   'Reply-To': 'Removals <removals@example.com>', 'Auto-Submitted': 'auto-replied'}
        result = self.call(body={**self.body, 'headers': headers})
        self.assertEqual(result['outcome'], 'accepted')
        raw = self.server.messages[0]
        head = raw.split(b'\r\n\r\n', 1)[0].split(b'\r\n')
        for name, value in headers.items():
            self.assertIn(f'{name}: {value}'.encode(), head)
        parsed = BytesParser(policy=policy.default).parsebytes(raw)
        self.assertEqual(result['message_id'], str(parsed['Message-ID']))
        self.assertEqual(str(parsed['From']), 'sender@example.com')
        self.assertEqual(parsed.get_content(), 'first\r\n.\r\nlast\r\n')

    def test_refused_caller_headers_never_connect(self):
        refused = [{'bcc': 'x@example.com'}, {'BCC': 'x@example.com'}, {'To': 'x@example.com'}, {'cc': 'x'},
                   {'Subject': 'x'}, {'date': 'x'}, {'Message-Id': '<x@y>'}, {'Return-Path': '<x@y>'},
                   {'received': 'x'}, {'DKIM-Signature': 'x'}, {'Arc-Seal': 'x'}, {'Authentication-Results': 'x'},
                   {'Resent-From': 'other@example.com'}, {'resent-sender': 'x@example.com'}, {'Resent-Bcc': 'x@example.com'},
                   {'MIME-Version': '1.0'}, {'Content-Type': 'text/html'}, {'content-transfer-encoding': 'x'},
                   {'From': 'other@example.com'}, {'sender': 'other@example.com'},
                   {'X-A': 'a\r\nBcc: other@example.com'}, {'X-A': 'a\nb'}, {'X-A': 'a\rb'}, {'X-A': 'a\x00b'},
                   {'X-A': 'é'}, {'X A': 'x'}, {'X:A': 'x'}, {'': 'x'}, {'X-A': 1},
                   {'X-A': 'x' * 995}, {f'X-{i}': 'x' for i in range(21)},
                   {'X-Dup': 'a', 'x-dup': 'b'}]
        for headers in refused:
            result = self.call(body={**self.body, 'headers': headers})
            self.assertEqual(result['outcome'], 'not_sent', headers)
            self.assertIn('header', result['error'], headers)
        self.assertEqual(self.call(body={**self.body, 'headers': ['X-A: x']})['outcome'], 'not_sent')
        self.assertEqual(self.server.commands, [])
        # The longest line taken is 998 bytes; twenty headers are taken.
        self.assertEqual(self.call(body={**self.body, 'headers': {'X-A': 'x' * 993}})['outcome'], 'accepted')
        self.assertEqual(self.call(body={**self.body, 'headers': {f'X-{i}': 'x' for i in range(20)}})['outcome'], 'accepted')

    def test_from_and_sender_need_allow_from(self):
        self.config['allow_from'] = True
        result = self.call(body={**self.body, 'headers': {'From': 'Site <site@example.com>', 'Sender': 'sender@example.com'}})
        self.assertEqual(result['outcome'], 'accepted')
        raw = self.server.messages[0]
        head = raw.split(b'\r\n\r\n', 1)[0].split(b'\r\n')
        self.assertEqual([line for line in head if line.lower().startswith(b'from:')], [b'From: Site <site@example.com>'])
        self.assertEqual(self.server.senders, [b'mail from:<sender@example.com>\r\n'])
        # A resend's originator fields stay refused even with allow_from.
        self.assertEqual(self.call(body={**self.body, 'headers': {'Resent-From': 'site@example.com'}})['outcome'], 'not_sent')
        self.config['allow_from'] = 'yes'
        self.assertEqual(self.call()['outcome'], 'not_sent')

    def test_refusals_and_secret_redaction(self):
        self.server.password_ok = False
        stream = io.StringIO()
        with contextlib.redirect_stderr(stream):
            result = self.call()
        self.assertEqual(result['outcome'], 'refused')
        self.assertNotIn(PASSWORD, json.dumps(result) + stream.getvalue())
        self.assertEqual(self.server.messages, [])
        self.server.password_ok = True
        self.server.data_code = 451
        self.assertEqual(self.call()['outcome'], 'refused')
        self.assertEqual(len(self.server.messages), 1)

    def test_partial_and_all_recipient_refusal(self):
        result = self.call(body={**self.body, 'cc': ['blocked@example.com']})
        self.assertEqual(result['outcome'], 'partial')
        self.assertEqual(result['accepted'], ['Bob@example.com'])
        self.assertEqual(set(result['refused']), {'blocked@example.com'})
        self.assertNotIn(PASSWORD, json.dumps(result))
        self.assertEqual(len(self.server.messages), 1)
        self.assertEqual(result['message_id'], str(BytesParser(policy=policy.default).parsebytes(self.server.messages[0])['Message-ID']))
        self.assertEqual(self.call(body={**self.body, 'to': ['blocked@example.com']})['outcome'], 'refused')
        self.assertEqual(len(self.server.messages), 1)

    def test_unknown_disconnect_no_retry_and_overall_deadline(self):
        self.server.cut = True
        result = self.call()
        self.assertEqual(result['outcome'], 'unknown')
        self.assertEqual(len(self.server.messages), 1)
        # The mail may have gone: its Message-ID lets the caller find it.
        self.assertEqual(result['message_id'], str(BytesParser(policy=policy.default).parsebytes(self.server.messages[0])['Message-ID']))
        self.server.cut = False
        data_received, release_reply = threading.Event(), threading.Event()
        self.addCleanup(release_reply.set)

        def hold_reply():
            data_received.set()
            release_reply.wait()

        self.server.before_data_reply = hold_reply
        self.envelope['deadline'] = (datetime.datetime.now(datetime.timezone.utc) + datetime.timedelta(seconds=10)).isoformat()
        send = smtp.SMTP.send

        def expire_after_data(client, payload):
            send(client, payload)
            if isinstance(payload, bytes) and payload.endswith(b'\r\n.\r\n'):
                self.assertTrue(data_received.wait(5), 'the fixture did not receive the DATA terminator')
                self.assertTrue(client.data_started)
                self.expire_deadline()

        with patch.object(smtp.SMTP, 'send', expire_after_data):
            self.assertEqual(self.call()['outcome'], 'unknown')
        self.assertEqual(len(self.server.messages), 2)

    def test_overall_deadline_before_starttls_is_not_sent(self):
        self.envelope['deadline'] = (datetime.datetime.now(datetime.timezone.utc) + datetime.timedelta(seconds=10)).isoformat()

        def expire_before_starttls(client, **_):
            self.assertFalse(client.data_started)
            self.expire_deadline()

        with patch.object(smtp.SMTP, 'starttls', expire_before_starttls):
            self.assertEqual(self.call()['outcome'], 'not_sent')
        self.assertEqual([line.split()[0].upper() for _, line in self.server.commands], [b'EHLO'])
        self.assertEqual(self.server.messages, [])

    def expire_deadline(self):
        # Deliver the active caller alarm at the chosen SMTP phase.
        self.assertGreater(signal.getitimer(signal.ITIMER_REAL)[0], 0)
        signal.raise_signal(signal.SIGALRM)
        self.fail('the SMTP deadline alarm did not interrupt the transport')

    def test_dns_uses_overall_deadline(self):
        actual = socket.getaddrinfo
        def delayed(*args, **kwargs):
            time.sleep(.4)
            return actual(*args, **kwargs)
        self.envelope['deadline'] = (datetime.datetime.now(datetime.timezone.utc) + datetime.timedelta(seconds=.3)).isoformat()
        with patch('socket.getaddrinfo', side_effect=delayed):
            result = self.call()
        self.assertEqual(result['outcome'], 'not_sent')
        self.assertEqual(self.server.messages, [])
        self.assertEqual(self.server.auths, [])

    def test_bounds_credentials_and_plaintext_optout(self):
        self.body['text'] = 'a' * smtp.MAX_BYTES
        self.assertEqual(self.call(body=self.body)['outcome'], 'not_sent')
        self.assertEqual(self.call(body={**self.body, 'text': 'a' * 1020000})['outcome'], 'not_sent')
        self.env = {}
        self.assertEqual(self.call(body={**self.body, 'text': 'ok'})['outcome'], 'not_sent')
        self.assertEqual(self.server.commands, [])
        self.env = {'SMTP_USERNAME': USER, 'SMTP_PASSWORD': PASSWORD}
        self.config['mode'] = 'plain'
        self.assertEqual(self.call(body={**self.body, 'text': 'ok'})['outcome'], 'not_sent')
        self.config['allow_plaintext'] = True
        self.assertEqual(self.call()['outcome'], 'accepted')
        self.assertFalse(any(secure for secure, _ in self.server.commands))

    def test_unsupported_auth_and_bounded_multiline_reply(self):
        self.server.auth = False
        self.assertEqual(self.call()['outcome'], 'not_sent')
        self.assertEqual(self.server.auths, [])
        client = smtp.SMTP()
        client.file = io.BytesIO(b'250-' + b'x' * 4000 + b'\r\n' + (b'250-' + b'x' * 4000 + b'\r\n') * 20 + b'250 done\r\n')
        with self.assertRaises(smtp.MailError):
            client.getreply()
        client.file = io.BytesIO(b'250 ' + b'x' * 4100 + b'\r\n')
        with self.assertRaises(smtp.MailError):
            client.getreply()
        client.file = None

    def test_metadata_without_credentials(self):
        env = {key: value for key, value in os.environ.items() if not key.startswith(('SMTP_', 'AGENT_BUS_'))}
        env['AGENT_BUS_ASK'] = 'help'
        result = subprocess.run([sys.executable, '-B', str(HERE / 'smtp.py')], env=env, capture_output=True, timeout=5, text=True)
        self.assertEqual(result.returncode, 0)
        self.assertIn('send', result.stdout)
        self.assertNotIn(PASSWORD, result.stdout + result.stderr)


class HelpContract(unittest.TestCase):
    def test_json_help_precedes_configuration_and_transport(self):
        envelope={'body':'{"method":"help"}'}
        with patch.object(smtp,'configuration',side_effect=AssertionError('Configuration during help')), patch.object(smtp,'SMTP',side_effect=AssertionError('SMTP during help')):
            output,code=smtp.answer(envelope,{}, {})
        self.assertEqual(code,0)
        self.assertEqual(output,smtp.dispatch(HERE,'help'))


if __name__ == '__main__':
    unittest.main()
