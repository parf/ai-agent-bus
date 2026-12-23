"""Files a request names by bigfile reference instead of carrying their bytes: read under the caller's rights, typed by their bytes.

The agent downloads as itself, so every read names the caller, and the daemon admits both or neither
(docs/09-daemon-api.md#bigfiles). The caller is file_caller's, from what the daemon set, never a field of the
body. No read goes out without one, and a refusal is final: a daemon that cannot check the caller answers 400.
"""
import datetime
import hashlib
import re
import time

from agent_bus.errors import BusError, InvalidArgument, Refusal
from agent_bus.storage import BigfileHashMismatch
from file_caller import why_no_file
from provider_http import ProxyError

FILES_MAX = 5
# One file: the #imap part cap, the largest file the app hands on.
FILE_MAX = 25 * 1024 * 1024
# One request's files together. Raw, base64 and the encoded request are about 3.7 copies of them, which must fit
# one of two kept processes sharing the runner's 512 MiB, as #ai's image budget is derived.
FILES_TOTAL = 32 * 1024 * 1024
# Seconds of the deadline a request with files needs before its first download, as an image call does.
FLOOR = 30
FIELDS = {'record', 'name', 'size', 'sha256'}
MEDIA = {'pdf': 'application/pdf', 'png': 'image/png', 'jpeg': 'image/jpeg', 'wav': 'audio/wav'}


def kind_of(data):
    """The file's type as its own bytes show it: pdf, png, jpeg or wav; None for anything else."""
    if data.startswith(b'%PDF-'):
        return 'pdf'
    if data.startswith(b'\x89PNG\r\n\x1a\n'):
        return 'png'
    if data.startswith(b'\xff\xd8\xff'):
        return 'jpeg'
    if data[:4] == b'RIFF' and data[8:12] == b'WAVE':
        return 'wav'
    return None


def reference(value):
    """A bigfile reference as rag takes one: exactly record, name, size and sha256, as the put answered them."""
    if not isinstance(value, dict) or set(value) != FIELDS:
        raise ProxyError('a bigfile reference has exactly record, name, size and sha256')
    for field in ('record', 'name'):
        if not isinstance(value[field], str) or not value[field].strip() or len(value[field].encode()) > 256:
            raise ProxyError(f'bigfile {field} is 1 to 256 bytes of text')
    if type(value['size']) is not int or value['size'] < 1:
        raise ProxyError("bigfile size is the file's byte count")
    if not isinstance(value['sha256'], str) or not re.fullmatch('[0-9a-f]{64}', value['sha256']):
        raise ProxyError("bigfile sha256 is the file's lower-case SHA-256")
    return dict(value)


def seconds_left(envelope):
    """Seconds until the delivered deadline, or None without one."""
    deadline = envelope.get('deadline')
    if not isinstance(deadline, str) or not deadline or deadline.startswith('0001-'):
        return None
    return datetime.datetime.fromisoformat(deadline.replace('Z', '+00:00')).timestamp() - time.time()


class Files:
    """One request's referenced files. Every count and declared size is checked before the first download; the daemon checks the caller's right at each."""

    def __init__(self, bus, caller):
        self.bus, self.caller, self.wanted = bus, caller, []

    def add(self, ref, cap, kinds, where):
        """Note a reference found where the request would carry bytes: cap is that place's per-file limit, kinds the types it takes."""
        self.wanted.append((reference(ref), cap, kinds, where))

    @staticmethod
    def label(ref):
        return f"{ref['record']}/{ref['name']}"

    def check(self, envelope):
        """Refuse, before any download, a short deadline, too many or too large files, and a request with no authenticated caller."""
        left = seconds_left(envelope)
        if left is not None and left < FLOOR:
            raise ProxyError(f'deadline_too_short: a request with files needs {FLOOR} s of deadline; less remains')
        if len(self.wanted) > FILES_MAX:
            raise ProxyError(f'too_many_files: {len(self.wanted)} files; at most {FILES_MAX} per request')
        for ref, cap, _, where in self.wanted:
            if ref['size'] > cap:
                raise ProxyError(f"file_too_large: {self.label(ref)} is {ref['size']} bytes; {where} takes at most {cap}")
        total = sum(ref['size'] for ref, *_ in self.wanted)
        if total > FILES_TOTAL:
            raise ProxyError(f'files_too_large: {total} bytes together; at most {FILES_TOTAL} per request')
        if self.wanted and (not isinstance(self.caller, str) or not self.caller.strip()):
            raise ProxyError('bigfile_forbidden: ' + why_no_file(envelope))

    def read(self):
        """Each file's (kind, media type, bytes) in order: the referenced version, of a type its place takes."""
        files = []
        for ref, _, kinds, where in self.wanted:
            label = self.label(ref)
            try:
                data, _ = self.bus.record(ref['record']).bigfile.get(ref['name'], max_size=ref['size'], who=self.caller)
            except Refusal as error:
                if error.status == 404:
                    raise ProxyError(f'bigfile_unavailable: {label} is absent or expired; put it again') from None
                if error.status == 403:
                    raise ProxyError(f"bigfile_forbidden: the caller and this agent must both be able to read {label}; {ref['record']}'s allow list must admit both") from None
                if error.status == 400:
                    raise ProxyError('bigfile read refused (400); the daemon may need an upgrade') from None
                raise ProxyError(f'bigfile read refused ({error.status})') from None
            except (InvalidArgument, BigfileHashMismatch):
                # A stored file larger than its reference is refused by its length, before its body is read.
                raise ProxyError(f'bigfile_mismatch: {label} is not the referenced version; send the size and sha256 its put answered') from None
            except (BusError, TimeoutError):
                raise ProxyError('bigfile read failed') from None
            if len(data) != ref['size'] or hashlib.sha256(data).hexdigest() != ref['sha256']:
                raise ProxyError(f'bigfile_mismatch: {label} is not the referenced version; send the size and sha256 its put answered')
            kind = kind_of(data)
            if kind not in kinds:
                shown = kind.upper() if kind else 'not PDF, PNG, JPEG or WAV'
                raise ProxyError(f"file_type: {label} is {shown}; {where} takes {' or '.join(k.upper() for k in kinds)}")
            files.append((kind, MEDIA[kind], data))
        return files
