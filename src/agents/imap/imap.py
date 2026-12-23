#!/usr/bin/env python3
"""One main-thread reader: alarm-bounded IMAP calls and a serialized private cache."""
from email import policy
from email.parser import BytesHeaderParser
import unicodedata
import base64
import hashlib
import imaplib
import json
import os
from pathlib import Path
import re
import signal
import shlex
import sys
import time

HERE = Path(__file__).resolve().parent
SUPPORT = HERE / 'support' if (HERE / 'support').is_dir() else HERE.parents[1]
sys.path.insert(0, str(SUPPORT / 'clients/python'))
sys.path.insert(0, str(SUPPORT / 'agents/shared'))
sys.path.insert(0, str(HERE))
from agent_bus import Bus
from agent_bus.errors import InvalidArgument, BusError, BusTimeout, Refusal, TransportError, UncertainOutcome
from cache import Cache, CacheError, MiB, uid
from file_caller import file_caller
from mail import MailError, deadline, tls_context
from mail_oauth import google_access_token
from metadata import dispatch
import wire
import folders
import operations
import mime_parts
import destructive
import folder_admin
import progress
import senders
from publication import MAX_OUTPUT, WARNING, PublicationError, render
from forwarding import message as subscription_message, shared
from outbox import PreviousGeneration
from mailbox_session import SessionError

# The answer to a refused bigfile read, by status. 403 is one text for a record that is hidden, absent or does not
# admit both, so it never says which. A daemon that cannot check the caller refuses the unknown query key with 400.
BIGFILE_REFUSED = {
    403: "bigfile access refused: the caller and this #imap instance must both be able to read that record's bigfiles; its allow list must admit both; do not retry before it does",
    404: 'bigfile is absent or expired; put it again',
    400: 'bigfile read refused (400); the daemon may need an upgrade',
}


class BigfileRefused(MailError):
    pass


def config(value):
    allowed = {'host', 'port', 'mode', 'auth', 'mailbox', 'target', 'cache_bytes', 'cafile', 'allow_plaintext', 'allow_destructive'}
    if not isinstance(value, dict) or set(value) - allowed:
        raise MailError('unknown IMAP Configuration key')
    result = {'host': 'imap.gmail.com', 'port': 993, 'mode': 'tls', 'auth': 'password',
              'mailbox': 'INBOX', 'cache_bytes': 64 * MiB, **value}
    if not isinstance(result['host'], str) or not result['host'] or len(result['host']) > 253 or any(ord(c) <= 32 or ord(c) >= 127 for c in result['host']):
        raise MailError('invalid IMAP host')
    if type(result['port']) is not int or not 1 <= result['port'] <= 65535:
        raise MailError('IMAP port must be in 1..65535')
    if result['mode'] not in {'tls', 'plain'} or result['auth'] not in {'password', 'xoauth2'}:
        raise MailError('mode must be tls/plain; auth must be password/xoauth2')
    if 'allow_destructive' in result and type(result['allow_destructive']) is not bool:
        raise MailError('allow_destructive must be boolean')
    result.setdefault('allow_destructive', False)
    if 'allow_plaintext' in result and type(result['allow_plaintext']) is not bool:
        raise MailError('allow_plaintext must be boolean')
    if result['mode'] == 'plain' and not result.get('allow_plaintext', False):
        raise MailError('plain IMAP requires the explicit loopback opt-out')
    wire.mailbox(result['mailbox'])  # Validate before a connection or credentials leave.
    if type(result['cache_bytes']) is not int or not 4 * MiB <= result['cache_bytes'] <= 512 * MiB:
        raise MailError('cache_bytes must be in 4194304..536870912')
    if 'cafile' in result and (not isinstance(result['cafile'], str) or not Path(result['cafile']).is_file()):
        raise MailError('cafile must name an existing public CA file')
    target = result.get('target')
    if target is not None and (not isinstance(target, str) or not target or len(target.encode()) > 512 or any(ord(c) <= 32 or ord(c) == 127 for c in target)):
        raise MailError('target must be one fixed bus destination without whitespace')
    return result


def object_pairs(pairs):
    result = {}
    for key, value in pairs:
        if key in result:
            raise MailError('duplicate request key')
        result[key] = value
    return result


def summary(raw, masks):
    """Only bounded decoded presentation headers; never transport metadata."""
    header = raw.partition(b'\r\n\r\n')[0].partition(b'\n\n')[0][:65536]
    try:
        message = BytesHeaderParser(policy=policy.default).parsebytes(header + b'\r\n\r\n')
    except Exception:
        message = {}
    rows = []
    for name, limit in (('Date', 80), ('From', 200), ('Subject', 240)):
        try:
            text = ('(multiple)' if hasattr(message, 'get_all') and len(message.get_all(name, [])) > 1
                    else unicodedata.normalize('NFC', str(message.get(name, '(unknown)'))))
            text = ''.join(' ' if unicodedata.category(c).startswith('C') else c for c in text)
            text = ' '.join(text.split())
        except Exception:
            text = '(malformed)'
        rows.append(name + ': ' + text[:limit] + ('…' if len(text) > limit else ''))
    return render('\n'.join(rows).encode('utf-8'), masks)


def parse(body):
    admin = folder_admin.parse(body)
    if admin is not None:
        return admin
    if not isinstance(body, str) or len(body.encode()) > 32768:
        raise MailError('call must be text or JSON of at most 32768 bytes')
    extended = operations.parse_call(body)
    if extended is not None:
        return extended
    if len(body.encode()) > 8192:
        raise MailError('call must be text or JSON of at most 8192 bytes')
    folder = None
    if not body.startswith('{') and re.match(r'^(sync|list|search|read|mark|publish)(?: |$)', body) and '--folder' in body:
        if any(ord(c) < 32 or ord(c) == 127 for c in body):
            raise MailError('call must not contain controls')
        words = shlex.split(body)
        positions = [i for i, word in enumerate(words) if word == '--folder' or word.startswith('--folder=')]
        if len(positions) != 1:
            raise MailError('use one --folder <name>')
        i = positions[0]
        if words[i] == '--folder':
            if i + 1 == len(words) or words[i + 1].startswith('--'):
                raise MailError('--folder requires a name')
            folder = words[i + 1]
            del words[i:i + 2]
        else:
            folder = words.pop(i).split('=', 1)[1]
        body = ' '.join(words)
    if body == 'folders' or body == 'folders --counts':
        value = {'method': 'folders', 'counts': body.endswith(' --counts')}
    elif body.startswith('{'):
        value = json.loads(body, object_pairs_hook=object_pairs)
    elif body.startswith('read '):
        words = body.split(' ')
        if len(words) not in (2, 3) or (len(words) == 3 and words[2] != '--no-mark'):
            raise MailError('use read <uid> [--no-mark]')
        value = {'method': 'read', 'uid': words[1]}
        if len(words) == 3:
            value['mark_read'] = False
    elif body.startswith('mark '):
        words = body.split(' ')
        if len(words) != 3:
            raise MailError('use mark <uid> read|unread')
        value = {'method': 'mark', 'uid': words[1], 'state': words[2]}
    elif body == 'list' or body.startswith('list '):
        words = body.split(' ')
        value = {'method': 'list'}
        if '--unread' in words:
            words.remove('--unread')
            value['unread'] = True
        if len(words) == 2:
            value['limit'] = words[1]
        elif len(words) != 1:
            raise MailError('use list [limit] [--unread]')
    elif body.startswith('sub add '):
        value = operations.subscription(body)
    elif body.rstrip() == 'sub list':
        value = {'method': 'sub.list'}
    elif body.startswith('sub delete '):
        value = {'method': 'sub.delete', 'id': body[len('sub delete '):].strip()}
    else:
        method, _, rest = body.partition(' ')
        value = {'method': method}
        if rest:
            value['text' if method == 'search' else 'uid' if method in {'read', 'publish'} else 'limit'] = rest
    if folder is not None:
        value['folder'] = folder
    if not isinstance(value, dict):
        raise MailError('expected an IMAP call')
    method = value.get('method')
    if not isinstance(method, str):
        raise MailError('method must be text')
    method = {'sub add': 'sub.add', 'sub list': 'sub.list', 'sub delete': 'sub.delete'}.get(method, method)
    value['method'] = method
    fields = {'sync': {'limit'}, 'list': {'limit', 'unread'}, 'search': {'text'}, 'read': {'uid', 'mark_read'}, 'publish': {'uid'}, 'mark': {'uid', 'state'},
              'sub.add': {'target', 'filter', 'folder', 'from'}, 'sub.list': set(), 'sub.delete': {'id'}, 'status': set(), 'help': set()}
    fields['folders'] = {'counts'}
    for name in ('sync', 'list', 'search', 'read', 'publish', 'mark'):
        fields[name].add('folder')
    if 'folder' in value:
        wire.mailbox(value['folder'])
    if method not in fields or set(value) - {'method'} - fields[method]:
        raise MailError('use help, status, folders, sync, list, search, read, mark, publish or sub add/list/delete')
    if method == 'folders':
        if type(value.get('counts', False)) is not bool:
            raise MailError('counts must be a boolean')
        return value
    if method in {'help', 'status', 'sub.list'}:
        return value
    if method == 'sub.add':
        value['target'] = shared.target_text(value.get('target'))
        value.setdefault('filter', '')
        if not isinstance(value['filter'], str):
            raise MailError('subscription filter must be text')
        if 'from' in value:
            try: value['from'] = senders.patterns(value['from'])
            except senders.SenderError as error: raise MailError(str(error)) from None
        return value
    if method == 'sub.delete':
        shared.validate_id(value.get('id'))
        return value
    if 'unread' in value and type(value['unread']) is not bool:
        raise MailError('unread must be a boolean')
    if 'mark_read' in value and type(value['mark_read']) is not bool:
        raise MailError('mark_read must be a boolean')
    if method in {'read', 'publish', 'mark'}:
        value['uid'] = uid(value.get('uid'))
        if method == 'mark' and value.get('state') not in ('read', 'unread'):
            raise MailError('mark state must be read or unread')
    elif method in {'sync', 'list'}:
        limit = value.get('limit', 100 if method == 'sync' else 20)
        if isinstance(limit, str) and re.fullmatch(r'[1-9][0-9]{0,2}', limit):
            limit = int(limit)
        if type(limit) is not int or not 1 <= limit <= 100:
            raise MailError('limit must be in 1..100')
        value['limit'] = limit
    else:
        text = value.get('text')
        if not isinstance(text, str) or not text or len(text.encode()) > 4096 or any(ord(c) < 32 or ord(c) == 127 for c in text):
            raise MailError('search requires 1..4096 UTF-8 bytes of local text without controls')
    return value


class Agent:
    def __init__(self, bus, configuration, environment, work):
        self.bus, self.configuration, self.environment, self.work = bus, configuration, environment, work
        self.forwarder = None
        self.waiting_previous, self.retry_construct, self.start_error = False, 0, None

    def forwarding(self):
        if self.forwarder is None:
            if time.monotonic() < self.retry_construct:
                raise PreviousGeneration('waiting for the previous IMAP generation')
            from folder_watch import FolderForwarder as Forwarder
            from mailbox_session import Session
            source = Session(lambda: config(self.configuration), self.environment, self.work)
            try:
                self.forwarder = Forwarder(self.bus, self.bus.name, self.work, source)
            except PreviousGeneration:
                source.close()
                self.waiting_previous = True
                self.retry_construct = time.monotonic() + 1
                raise
            self.waiting_previous, self.start_error = False, None
        return self.forwarder

    def poll(self):
        try:
            forwarder = self.forwarding()
            forwarder.tick()
            return forwarder.wait()
        except PreviousGeneration:
            return 1
        except (BusError, OSError, ValueError):
            self.start_error = 'forwarding state unavailable'
            return 10

    def status(self):
        if self.forwarder is not None:
            return self.forwarder.status()
        if self.waiting_previous:
            return 'starting: waiting for the previous IMAP generation'
        return ('failed: ' + self.start_error) if self.start_error else 'starting: forwarding not initialized'

    def close(self):
        if self.forwarder is not None:
            self.forwarder.close()

    def handle(self, message):
        result = dispatch(HERE, message.ask, handlers={'status': self.status})
        if result is not None:
            return result
        connection = timer = None
        big_operation = False
        method, status, error_class, phase = 'invalid', 'error', 'invalid', 'validation'
        try:
            call = parse(message.body)
            method = call['method']
            big_operation = method in {'part', 'append'} and 'bigfile' in call
            if method in {'help', 'status'}:
                status = 'ok'
                return dispatch(HERE, 'help') if method == 'help' else self.status()
            if method.startswith('sub.'):
                phase = 'deadline'
                timer, remaining = deadline(message.envelope)
                phase = 'operation'
                forwarder = self.forwarding()
                if method == 'sub.add':
                    options = {key: call[name] for name, key in (('folder', 'folder'), ('from', 'senders')) if name in call}
                    sub = forwarder.add(message, call['target'], call['filter'], **options)
                    result = f"added {sub['id']} -> {sub['target']}; by {sub['created_by']}; from UID {sub['selector']['from_uid']}; receiver must admit this instance"
                    if 'from' in sub['selector']:
                        result += '; only mail from ' + ','.join(sub['selector']['from'])
                    elif not sub.get('filter', call['filter']):
                        result += '; matches ALL mail from this folder' if 'folder' in sub['selector'] else '; matches ALL mail from this account'
                    if 'folder' in sub['selector']:
                        result += '; folder=' + json.dumps(sub['selector']['folder'], ensure_ascii=False)
                elif method == 'sub.delete':
                    forwarder.delete(message, call['id'])
                    result = 'deleted'
                elif message.body.startswith('{'):
                    result = json.dumps({'subscriptions': forwarder.subs.list(message)})
                else:
                    result = forwarder.text(message) + '\n\n' + forwarder.status()
                status = 'ok'
                return result
            if self.waiting_previous:
                self.forwarding()  # No cache mutation while the old reader owns its state.
            cfg = config(self.configuration)
            destructive.require_enabled(cfg, method)
            if method in folder_admin.GATED and not cfg['allow_destructive']:
                raise MailError(method + ' requires Configuration allow_destructive=true')
            if method == 'publish' and not cfg.get('target'):
                raise MailError('publish requires Configuration target')
            user, password = self.environment.get('IMAP_USERNAME', ''), self.environment.get('IMAP_PASSWORD', '')
            if not user or not user.isascii() or any(ord(c) < 32 or ord(c) == 127 for c in user):
                raise MailError('IMAP_USERNAME must be a nonempty ASCII account name without controls')
            if cfg['auth'] == 'password' and (not password or not password.isascii() or any(ord(c) < 32 or ord(c) == 127 for c in password)):
                raise MailError('IMAP_PASSWORD must be a nonempty ASCII app password without controls')
            secrets = [self.environment.get(name, '') for name in ('IMAP_PASSWORD', 'IMAP_CLIENT_SECRET', 'IMAP_REFRESH_TOKEN')]
            phase = 'deadline'
            timer, remaining = deadline(message.envelope)
            expires = time.monotonic() + remaining
            phase = 'operation'
            token = google_access_token(self.environment, remaining, prefix='IMAP') if cfg['auth'] == 'xoauth2' else None
            if token:
                secrets.extend([token, base64.b64encode(token.encode()).decode()])
            def open_connection():
                nonlocal connection
                if cfg['mode'] == 'tls':
                    connection = wire.TLS(cfg['host'], cfg['port'], ssl_context=tls_context(cfg.get('cafile')), timeout=max(.001, expires - time.monotonic()))
                else:
                    connection = wire.Plain(wire.local_host(cfg['host'], cfg['port']), cfg['port'], timeout=max(.001, expires - time.monotonic()))
                if token:
                    if 'AUTH=XOAUTH2' not in connection.capabilities:
                        raise MailError('IMAP server does not offer selected XOAUTH2')
                    initial = ('user=' + user + '\x01auth=Bearer ' + token + '\x01\x01').encode()
                    secrets.append(base64.b64encode(initial).decode())
                    sent = False
                    def authenticate(_challenge):
                        nonlocal sent
                        if sent:
                            return b''
                        sent = True
                        return initial
                    connection.authenticate('XOAUTH2', authenticate)
                else:
                    connection.login('"' + user.replace('\\', '\\\\').replace('"', '\\"') + '"', password)
                wire.authenticated(connection)
                if method == 'search':
                    wire.prepare_search(connection, operations.search_args(call))
                return connection
            raw = None
            if method == 'append' and 'bigfile' in call:
                record, name = call['bigfile']
                # Read under the caller's rights and this instance's: the caller, from what the daemon set on the
                # message, is named on every read, and the daemon admits both or neither. A refusal is final.
                caller = file_caller(message.envelope)
                if caller is None:
                    raise BigfileRefused('bigfile access refused: a bigfile is read only for an authenticated caller')
                try:
                    raw, _ = self.bus.record(record).bigfile.get(name, max_size=folder_admin.MAIL_CAP, who=caller)
                except Refusal as error:
                    raise BigfileRefused(BIGFILE_REFUSED.get(error.status, 'bigfile access refused by the bus; no retry')) from None
                except InvalidArgument:
                    raise MailError('bigfile download refused: append requires 1..26214400 bytes (25 MB), a valid record and key') from None
                except ValueError:
                    raise MailError('bigfile download failed integrity verification; APPEND not attempted') from None
                if not raw or len(raw) > folder_admin.MAIL_CAP:
                    raise MailError('append bigfile mail must be nonempty and at most 25 MB (26214400 bytes)')
            connection = open_connection()
            if method in folder_admin.METHODS:
                watched = self.forwarding().watched() if method in {'folder.rename', 'folder.delete'} else ()
                result = folder_admin.perform(connection, call, cfg, watched=watched, raw=raw)
                status = 'ok'
                return result
            if method == 'folders':
                result = folders.describe(connection, call.get('counts', False))
                if len(result.encode()) > MAX_OUTPUT:
                    raise MailError('folder listing exceeds the answer limit')
                status = 'ok'
                return result
            destructive.capabilities(connection, method)
            destination = None
            if method in {'copy', 'move'}:
                destination = folders.choose(connection, call['dest'])
            elif method == 'trash':
                destination = destructive.trash_folder(connection)
            selected = call.get('folder', cfg['mailbox'])
            if method == 'compact_trash':
                trash = destructive.trash_folder(connection)
                if 'folder' in call and not folders.same(call['folder'], trash):
                    raise MailError('compact_trash is restricted to the Trash role folder')
                selected = trash
            selected = folders.choose(connection, selected)
            is_default = folders.same(selected, cfg['mailbox'])
            # The configured default folder determines its cache identity, including INBOX casing.
            cache_folder = cfg['mailbox'] if is_default else ('INBOX' if selected.casefold() == 'inbox' else selected)
            writable = method in destructive.METHODS or method in {'mark', 'flag'} or (method == 'read' and call.get('mark_read', True))
            validity, next_uid = wire.selected(connection, selected, readonly=not writable, flag_write=method == 'flag' or method in destructive.METHODS)
            identity = hashlib.sha256(json.dumps([cfg['host'], cfg['port'], user, cache_folder], ensure_ascii=False).encode()).hexdigest()
            with Cache(self.work, identity, validity, cfg['cache_bytes'], require_same=writable, folder=not is_default) as cache:
                if method == 'sync':
                    kv = self.bus.record(self.bus.name).kv
                    progress_key = 'imap.progress' if is_default else 'imap.progress.' + identity
                    try:
                        block = kv.get('imap.progress_error', kind='json') if is_default else None
                    except Refusal as error:
                        if error.status != 404:
                            raise
                        block = None
                    if block is not None:
                        raise progress.ProgressError('forwarding state invalid; delete all subscriptions then add to rebaseline')
                    try:
                        previous = kv.get(progress_key, kind='json')
                    except Refusal as error:
                        if error.status != 404:
                            raise
                        listing = kv.list() if is_default else {'json': []}
                        if not isinstance(listing, dict) or not isinstance(listing.get('json', []), list):
                            raise progress.ProgressError('invalid subscription listing')
                        if any(isinstance(row, dict) and str(row.get('name', '')).startswith('sub.')
                               for row in listing.get('json', [])):
                            raise progress.ProgressError('forwarding progress is missing; explicit rebaseline required')
                        previous = None
                    state, _reset = progress.load(previous, identity, validity, next_uid)
                    if state['history'] == 0 and next_uid - 1 > state['history_ceiling']:
                        state = progress.renew_history(state, next_uid)
                    fetched, attempted, pages, skipped = 0, 0, 0, 0
                    details, tainted, retry = [], False, None
                    while state['history'] > 0 and attempted < call['limit'] and pages < 10 and not tainted and retry is None:
                        end = state['history']
                        start = max(1, end - wire.WINDOW + 1)
                        numbers = set(wire.search(connection, start, end))
                        pages += 1
                        for number in range(end, start - 1, -1):
                            if number in numbers and not cache.has(number):
                                attempted += 1
                                try:
                                    body, note = wire.fetch(connection, number)
                                    cache.put(number, body)
                                    fetched += 1
                                    if note and len(details) < 100:
                                        details.append(f'UID {number}: ' + note)
                                except wire.Refused:
                                    pending = state['retry']
                                    count = pending['count'] + 1 if pending and pending['uid'] == number else 1
                                    if count <= 3:
                                        state['retry'] = {'uid': number, 'count': count}
                                        retry = number
                                        break
                                    skipped += 1
                                    if len(details) < 100:
                                        details.append(f'UID {number}: server refused FETCH repeatedly; use read <uid> to retry')
                                except wire.WireError as error:
                                    skipped += 1
                                    if len(details) < 100:
                                        details.append(f'UID {number}: ' + str(error))
                                    tainted = isinstance(error, wire.Tainted)
                            state = progress.backfill_step(state, number)
                            if attempted >= call['limit'] or tainted:
                                break
                        # Bodies commit first. A failed progress commit may repeat SEARCH,
                        # but the durable cache prevents another body FETCH after restart.
                        kv.set(progress_key, state, kind='json', mode='set')
                    # Even an empty mailbox persists the progress baseline.
                    kv.set(progress_key, state, kind='json', mode='set')
                    result = f"fetched {fetched}; history {state['history']}; UIDNEXT {next_uid}; more {'yes' if state['history'] else 'no'}; skipped {skipped}"
                    if details:
                        result += '\n' + '\n'.join(details)
                    if retry is not None:
                        result += f"\nretry UID {retry} on the next sync (server refused FETCH, retry {state['retry']['count']}/3)"
                    if skipped:
                        result += '\nuse read <uid> to retry a skipped UID'
                elif method in {'list', 'search'}:
                    limit, rows, used, omitted, full = call.get('limit', 100), [], 0, 0, False
                    files = sorted(cache.files(), key=lambda item: int(item[0][:-4]), reverse=True)
                    live_flags = wire.flags(connection, [int(item[0][:-4]) for item in files])
                    live = {n: any(f.lower() == '\\seen' for f in fs) for n, fs in live_flags.items()}
                    criteria = operations.search_args(call) if method == 'search' else []
                    matched = wire.criteria_search(connection, criteria) if criteria else None
                    files = [item for item in files if (matched is None or int(item[0][:-4]) in matched)
                             and ('flag' not in call or method != 'list' or call['flag'].lower() in {f.lower() for f in live_flags.get(int(item[0][:-4]), set())})]
                    files = [item for item in files if int(item[0][:-4]) in live and (not call.get('unread', False) or not live[int(item[0][:-4])])]
                    for index, (name, _, _) in enumerate(files):
                        if method == 'list' and (full or len(rows) >= limit):
                            omitted += len(files) - index
                            break
                        number = int(name[:-4])
                        raw = cache.get(number, touch=False)
                        if method == 'search' and call['text'].casefold() not in raw.decode('utf-8', 'backslashreplace').casefold():
                            continue
                        if full or len(rows) >= limit:
                            omitted += 1
                            continue  # Search counts matches without rendering or touching them.
                        row = 'UID ' + str(number) + ' (cached; ' + ('read' if live[number] else 'unread') + ')\nFlags: ' + (' '.join(sorted(live_flags[number])) or '-') + '\n' + summary(raw, secrets)
                        size = len(row.encode()) + 2
                        if used + size <= MAX_OUTPUT - 128:
                            rows.append(row)
                            used += size
                            cache.touch(number)
                        else:
                            full = True
                            omitted += 1
                    result = '\n\n'.join(rows) if rows else 'no cached matches; sync to discover mail'
                    if omitted and not rows:
                        result = 'cached matches exceed the answer limit'
                    if omitted:
                        result += f'\ntruncated; {omitted} more cached matches'
                elif method in {'mark', 'flag', 'headers'} | destructive.METHODS:
                    if method == 'compact_trash':
                        call['uids'] = destructive.compact_numbers(connection, call.get('older'))
                    rows, used, reconnect = [], 0, False
                    for index, number in enumerate(call['uids']):
                        if time.monotonic() >= expires:
                            rows.append(f'UID {number}: error: deadline elapsed; not attempted')
                            continue
                        try:
                            if reconnect:
                                try: connection.shutdown()
                                except (OSError, imaplib.IMAP4.error): pass
                                connection = open_connection()
                                if method == 'compact_trash' and not folders.same(destructive.trash_folder(connection), selected):
                                    raise wire.WireError('Trash role changed; UID not attempted')
                                if method == 'trash' and not folders.same(destructive.trash_folder(connection), destination):
                                    raise wire.WireError('Trash role changed; UID not attempted')
                                folders.choose(connection, selected)
                                current, _ = wire.selected(connection, selected, readonly=not writable, flag_write=method == 'flag' or method in destructive.METHODS)
                                if current != validity:
                                    raise wire.WireError('UIDVALIDITY changed; UID not attempted')
                                reconnect = False
                            if method in destructive.METHODS:
                                text, removed = destructive.apply(connection, 'delete' if method == 'compact_trash' else method, number, destination)
                                if removed: cache.remove(number)
                                row = f'UID {number} ' + text
                            elif method == 'mark':
                                observed = wire.mark_seen(connection, number, call['state'] == 'read')
                                row = f"UID {number} observed {'read' if observed else 'unread'}"
                            elif method == 'flag':
                                observed = wire.change_flags(connection, number, call['flags'], call['action'] == 'add')
                                row = f"UID {number} observed flags " + (' '.join(sorted(observed)) or '-')
                            else:
                                raw = wire.peek(connection, number, 'HEADER', MAX_OUTPUT)
                                row = f'UID {number} headers (not marked)\n' + render(raw, secrets)
                            size = len(row.encode()) + 1
                            if used + size > MAX_OUTPUT - 128 * (len(call['uids']) - index) - 512:
                                row = f'UID {number}: result exceeds remaining 262144-byte answer cap'
                            used += len(row.encode()) + 1
                            rows.append(row)
                        except (wire.WireError, PublicationError, OSError, imaplib.IMAP4.error):
                            error = sys.exc_info()[1]
                            reconnect = reconnect or isinstance(error, (wire.Tainted, wire.FlagOutcomeUnknown, OSError, imaplib.IMAP4.error))
                            safe = str(error) if isinstance(error, (wire.WireError, PublicationError)) else 'connection failed; not retried'
                            row = f'UID {number}: error: ' + safe
                            rows.append(row)
                            used += len(row.encode()) + 1
                    result = '\n'.join(rows) if rows else 'no matching UIDs in the Trash role folder'
                elif method == 'parts':
                    rows = [{k: v for k, v in row.items() if k not in {'encoding', 'charset'}}
                            for row in mime_parts.tree(connection, call['uid'])]
                    result = render(json.dumps(rows, ensure_ascii=False).encode(), secrets)
                elif method == 'part':
                    if 'bigfile' in call:
                        row, body = mime_parts.decoded(connection, call['uid'], call['part_id'])
                        if not body: raise MailError('decoded part is empty; bigfiles require at least one byte')
                        info = self.bus.record(self.bus.name).bigfile.put(call['bigfile'], body)
                        result = f"stored bigfile {json.dumps(call['bigfile'], ensure_ascii=False)}; size {info['size']}; SHA-256 {info['sha256']}; not marked"
                        status = 'ok'
                        return result
                    row, text, binary = mime_parts.payload(connection, call['uid'], call['part_id'])
                    prefix = f"UID {call['uid']} part {call['part_id']} {row['type']}; {'base64' if binary else 'text'}; not marked\n"
                    # Keep the bus answer limit unchanged. Binary truncation keeps complete base64 quanta.
                    available = MAX_OUTPUT - len(WARNING.encode()) - len(prefix.encode()) - 512
                    for secret in secrets:
                        if secret: text = text.replace(secret, '***')
                    encoded = text.encode('utf-8')
                    truncated = len(encoded) > available
                    if binary: available -= available % 4
                    text = encoded[:available].decode('utf-8', 'ignore')
                    result = prefix + WARNING + text
                    if truncated: result += '\ntruncated at the 262144-byte answer cap'
                else:
                    number = call['uid']
                    if not wire.exists(connection, number):
                        cache.remove(number)
                        raise MailError('UID is no longer present in the mailbox')
                    cached = cache.has(number)
                    note = None
                    if not cached:
                        body, note = wire.fetch(connection, number)
                        cache.put(number, body)
                    result = render(cache.get(number), secrets)
                    if method == 'publish':
                        self.bus.send(cfg['target'], result)
                        result = f'published UID {number} to the configured destination'
                    else:
                        if len(result.encode()) + 256 > MAX_OUTPUT:
                            raise MailError('answer exceeds the 262144-byte limit; mail was not marked read')
                        observed = wire.mark_seen(connection, number, True) if call.get('mark_read', True) else None
                        result = f"UID {number} ({'cached' if cached else 'fetched'})" + ('; observed ' + ('read' if observed else 'unread') if observed is not None else '; not marked') + ('; ' + note if note else '') + '\n' + result
                if cache.repaired:
                    result = f'cache repairs: {cache.repaired}\n' + result
                if len(result.encode()) > MAX_OUTPUT:
                    raise MailError('answer exceeds the 262144-byte limit; narrow the result')
                if method == 'sync':
                    from folder_watch import remember
                    remember(self.bus, self.bus.name, selected, identity)
                status = 'ok'
                return result
        except PreviousGeneration:
            error_class = 'waiting'
            return 'error: waiting for the previous IMAP generation; try again'
        except wire.FlagOutcomeUnknown as error:
            error_class = 'flag_unconfirmed'
            return 'error: ' + str(error)
        except shared.SubscriptionError as error:
            error_class = 'invalid'
            return 'error: ' + subscription_message(error)
        except BigfileRefused as error:
            error_class = 'bus_refused'
            return 'error: ' + str(error)
        except (MailError, PublicationError, CacheError, wire.WireError) as error:
            error_class = 'cache' if isinstance(error, CacheError) else 'protocol' if isinstance(error, wire.WireError) else 'invalid'
            return 'error: ' + str(error)
        except progress.ProgressError as error:
            error_class = 'progress'
            return 'error: forwarding state invalid (' + error.code + '); delete all subscriptions then add to rebaseline'
        except SessionError as error:
            error_class = 'connection'
            return 'error: IMAP ' + error.code + '; nothing was stored'
        except imaplib.IMAP4.error:
            error_class = 'server_refused'
            return 'error: IMAP server refused the operation'
        except Refusal:
            error_class = 'bus_refused'
            if big_operation: return 'error: bigfile access refused by the bus; no retry'
            return ('error: the bus could not store this; check sub list before repeating'
                    if method.startswith('sub.') else 'error: publication refused by the bus')
        except UncertainOutcome:
            error_class = 'unconfirmed'
            if big_operation: return 'error: bigfile outcome unknown; inspect the key before repeating'
            return ('error: outcome unknown; check sub list before repeating'
                    if method.startswith('sub.') else 'error: publication outcome unknown; inspect the destination before repeating')
        except (BusTimeout, TransportError):
            error_class = 'bus_unavailable'
            if big_operation: return 'error: bigfile bus unavailable; no retry'
            return ('error: the bus could not store this; check sub list before repeating'
                    if method.startswith('sub.') else 'error: bus unavailable; publication not sent')
        except BusError:
            error_class = 'unconfirmed'
            return ('error: the bus could not store this; check sub list before repeating'
                    if method.startswith('sub.') else 'error: publication outcome unknown; inspect the destination before repeating')
        except TimeoutError:
            error_class = 'expired' if phase == 'deadline' else 'timeout'
            if error_class == 'expired':
                return 'error: request deadline expired before IMAP execution'
            return 'error: IMAP operation timed out'
        except OSError:
            error_class = 'connection'
            return 'error: IMAP connection, TLS or private cache operation failed'
        except (ValueError, KeyError, TypeError, AttributeError, UnicodeError):
            error_class = 'invalid_response'
            return 'error: invalid call, Configuration or IMAP response'
        finally:
            if connection is not None:
                try:
                    connection.shutdown()
                except OSError:
                    pass
            if timer is not None:
                signal.setitimer(signal.ITIMER_REAL, 0)
                signal.signal(signal.SIGALRM, timer)
            print(json.dumps({'method': method, 'status': status,
                              **({'error_class': error_class} if status != 'ok' else {})}), file=sys.stderr)


class Shutdown(Exception):
    pass


def main():
    result = dispatch(HERE, os.environ.get('AGENT_BUS_ASK'))
    if result is not None:
        print(result)
        return 0
    def stop(*_):
        raise Shutdown()
    signal.signal(signal.SIGTERM, stop)
    signal.signal(signal.SIGINT, stop)
    agent = None
    try:
        cfg = json.loads(os.environ.get('AGENT_BUS_CONFIG', '{}'))
        with Bus(timeout=5) as bus:
            agent = Agent(bus, cfg, os.environ, os.environ.get('AGENT_BUS_WORK', '.'))
            # A raw main-thread reader keeps SIGALRM effective during DNS/TLS/flock.
            while True:
                message = bus.consume(wait=agent.poll())
                if message is None or message.receipt or message.re:
                    continue
                answer = agent.handle(message)
                try:
                    message.reply(answer)
                except BusError:
                    print('imap: answer delivery failed', file=sys.stderr)
    except Shutdown:
        return 0
    except (BusError, ValueError):
        print('imap: bus or Configuration unavailable', file=sys.stderr)
        return 1
    finally:
        if agent is not None:
            agent.close()


if __name__ == '__main__':
    sys.exit(main())
