"""A loopback stand-in for Deepgram, shared by the say and transcribe tests; no test reaches the provider."""
import contextlib
import datetime
import http.server
import io
import socket
import threading
import time
from unittest.mock import patch

KEY = 'fixture-private-deepgram-key'


class Fake(http.server.BaseHTTPRequestHandler):
    def log_message(self, *_):
        pass

    def do_POST(self):
        self.server.requests.append((self.path, self.headers.get('Authorization'), self.headers.get('Content-Type'),
                                     self.rfile.read(int(self.headers['Content-Length']))))
        if self.server.delay:
            time.sleep(self.server.delay)
        self.send_response(self.server.status)
        self.send_header('Content-Type', self.server.content_type)
        self.send_header('Location', self.server.url + '/stolen')
        self.end_headers()
        try:
            self.wfile.write(self.server.payload)
        except (BrokenPipeError, ConnectionResetError):
            pass


def start(case, module, payload, content_type):
    """Serve payload on loopback, point module's deepgram at it, and refuse any other connection."""
    server = http.server.ThreadingHTTPServer(('127.0.0.1', 0), Fake)
    server.url = f'http://127.0.0.1:{server.server_port}'
    server.requests, server.status, server.delay = [], 200, 0
    server.payload, server.content_type = payload, content_type
    thread = threading.Thread(target=server.serve_forever, kwargs={'poll_interval': .01}, daemon=True)
    thread.start()
    case.addCleanup(server.server_close)
    case.addCleanup(thread.join)
    case.addCleanup(server.shutdown)
    origin = patch.object(module.deepgram, 'ORIGIN', server.url)
    origin.start()
    case.addCleanup(origin.stop)
    create_connection = socket.create_connection

    def local_only(address, *args, **kwargs):
        if address[0] != '127.0.0.1':
            raise AssertionError('non-loopback test connection refused')
        return create_connection(address, *args, **kwargs)
    guard = patch('socket.create_connection', local_only)
    guard.start()
    case.addCleanup(guard.stop)
    return server


def call(module, body, config=None, deadline=None, key=KEY):
    log = io.StringIO()
    with contextlib.redirect_stderr(log):
        try:
            answer = module.answer({'body': body, 'deadline': deadline}, config or {}, key)
        except module.ProxyError as error:
            answer = 'error: ' + str(error)
    return answer, log.getvalue()


def soon(seconds):
    return (datetime.datetime.now(datetime.timezone.utc) + datetime.timedelta(seconds=seconds)).isoformat()
