"""Files a request names by bigfile reference instead of carrying their bytes: read under the caller's rights, typed by their bytes.

The agent downloads as itself, so the caller's right is checked first, by the J226 B rule
(docs/agents/rag.md#large-markdown-files): a bigfile comes only from the caller's own record or one the caller
manages, by the daemon's /manages; the record's allow list must also admit the agent. The caller is the
envelope's `from`, which the daemon sets, never a field of the body. J226 A, the daemon's own read check for
the caller (Plans/R1.1/TODO.md#post-11-rag-bigfile-authority), replaces `may_read` here only.
"""
import datetime
import hashlib
import re
import time

from agent_bus.errors import BusError, InvalidArgument, Refusal
from agent_bus.storage import BigfileHashMismatch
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
    """One request's referenced files. Every count, declared size and the caller's right is checked before the first download."""

    def __init__(self, bus, caller):
        self.bus, self.caller, self.wanted = bus, caller, []

    def add(self, ref, cap, kinds, where):
        """Note a reference found where the request would carry bytes: cap is that place's per-file limit, kinds the types it takes."""
        self.wanted.append((reference(ref), cap, kinds, where))

    @staticmethod
    def label(ref):
        return f"{ref['record']}/{ref['name']}"

    def check(self, envelope):
        """Refuse, before any download, a short deadline, too many or too large files, and a record the caller may not read from."""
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
        for record in dict.fromkeys(ref['record'] for ref, *_ in self.wanted):
            self.may_read(record)

    def may_read(self, record):
        """The caller's own record, or one the daemon says the caller manages; an allow list that admits the caller is not enough."""
        caller = self.caller
        if not isinstance(caller, str) or not caller.strip():
            raise ProxyError('bigfile_forbidden: a bigfile is read only for an authenticated caller')
        if record.strip().lower() == caller.strip().lower():
            return
        try:
            yes = self.bus.manages(caller, record)
        except Refusal as error:
            if error.status != 404:
                raise ProxyError('bigfile authority check refused') from None
            yes = False
        except BusError:
            raise ProxyError('bigfile authority check failed') from None
        if yes is not True:
            raise ProxyError(f'bigfile_forbidden: {record} is neither the caller nor a record the caller manages; put the file on your own record')

    def read(self):
        """Each file's (kind, media type, bytes) in order: the referenced version, of a type its place takes."""
        files = []
        for ref, _, kinds, where in self.wanted:
            label = self.label(ref)
            try:
                data, _ = self.bus.record(ref['record']).bigfile.get(ref['name'], max_size=ref['size'])
            except Refusal as error:
                if error.status == 404:
                    raise ProxyError(f'bigfile_unavailable: {label} is absent or expired; put it again') from None
                if error.status == 403:
                    raise ProxyError(f"bigfile_forbidden: {ref['record']}'s allow list must admit this agent to read {label}") from None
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
