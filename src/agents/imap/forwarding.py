"""Single-process 60-second polling of one mailbox into the shared subscriptions (B.29).

One UID at a time: the forwarding frontier commits past a UID before its copies
are sent, so a stop can lose that UID's copies but never sends them twice. Each
copy is checked and sent once by the shared engine; a refused or unknown copy is
dropped, counted and warned, and the subscription stays active.
"""
import json
import sys
import time

from agent_bus.errors import BusError, Refusal
from matching import MatchError, match_text
from mailbox_session import SessionError
from outbox import Outbox
import progress
from publication import PublicationError, forwarded
import senders
import wire

import subscriptions as shared   # src/agents/shared, on the path imap.py sets

PROGRESS = 'imap.progress'
BLOCK = 'imap.progress_error'
# Per-subscription count of mail that passed the filter and failed from=: not a drop.
REJECTED = 'imap.rejected'
FETCH_TRIES = 3
MESSAGES = {
    'invalid_target': 'target must be one queue or agent name of at most 64 ASCII characters',
    'invalid_selector': 'invalid subscription selector',
    'invalid_filter': 'filter is not a supported /regex/: at most 200 characters, flags imsu',
    'invalid_id': 'subscription id must be 12 lower-case hex characters',
    'limit': 'at most 100 subscriptions, 20 per author',
    'not_found': 'no such subscription',
    'not_author': 'only its author or this IMAP Owner/Maintainers may delete it',
    'admission_refused': 'the author may not send to that target or to this IMAP agent',
    'admission_unavailable': 'author admission unavailable; nothing stored',
    'store_unknown': 'subscription store unavailable',
}


class RetryScan(ValueError):
    pass


def message(error):
    """A shared engine code as the sentence this agent answers with."""
    return MESSAGES.get(getattr(error, 'code', ''), str(error))


def selector(value):
    """IMAP watches its one mailbox; the selector is where a subscription starts in it."""
    if not isinstance(value, dict) or not {'validity', 'from_uid'} <= set(value) <= {'validity', 'from_uid', 'folder', 'from'}:
        raise ValueError('selector is the mailbox validity and first UID')
    if 'folder' in value: wire.mailbox(value['folder'])
    if 'from' in value and senders.patterns(value['from']) != value['from']:
        raise ValueError('selector from= is not in its stored form')
    progress.integer(value['validity'], 1)
    progress.integer(value['from_uid'], 1, progress.MAX_UID + 1)
    return value


def selected(value, event):
    if 'folder' in value and value['folder'] != event.get('folder'):
        return False
    # A new UIDVALIDITY is a new mailbox: its mail is all after the subscription.
    return event['validity'] != value['validity'] or event['uid'] >= value['from_uid']


class Forwarder:
    def __init__(self, bus, name, work, source, clock=time.monotonic, wall=time.time, send_one=None):
        self.bus, self.name, self.source, self.clock, self.wall = bus, name, source, clock, wall
        # Held for this kept process's lifetime: another generation cannot
        # forward the same mailbox until this process has stopped.
        self.generation = Outbox(work, lock_wait=0)
        self.subs = shared.Subscriptions(bus, name, validate_selector=selector, selector_matches=selected,
                                         warning=self.warn, clock=wall, delivery=self.send_rows)
        self.send_one = send_one or self.send_shared
        self.kv = self.subs.kv
        self.count, self.damaged = 0, 0
        self.next_run, self.next_poll = 0, 0
        self.period, self.arrivals = self.clock(), 0
        self.error, self.state_errors = None, 0
        self.sent = self.dropped = 0
        self.sender = self.uid = None
        self.warnings = {}
        self.fetch_tries = {}
        self.view_at = None
        self.backlog = 0
        try:
            self.validate_state()
        except BaseException:
            self.generation.close()   # as a stopped process would release it
            raise

    def warn(self, code):
        self.warnings[code] = self.warnings.get(code, 0) + 1
        print(json.dumps({'method': 'forward', 'warning': code}), file=sys.stderr)

    def get(self, key):
        try:
            return self.kv.get(key, kind='json')
        except Refusal as error:
            if error.status == 404:
                return None
            raise

    def set(self, key, value):
        self.kv.set(key, value, kind='json', mode='set')

    def validate_state(self):
        """Refuse unsupported storage before serving; never convert or discard it."""
        listing = self.kv.list()
        for kind, items in listing.items():
            if not isinstance(items, list):
                raise ValueError('unsupported IMAP state: listing')
            for item in items:
                name = item.get('name') if isinstance(item, dict) else None
                if kind != 'json' or not isinstance(name, str):
                    raise ValueError('unsupported IMAP state: key')
                if name.startswith('sub.'):
                    if not shared.ID.fullmatch(name[4:]):
                        raise ValueError('unsupported IMAP state: subscription id')
                    row = self.get(name)
                    if not isinstance(row, dict) or set(row) != shared.FIELDS or row.get('id') != name[4:]:
                        raise ValueError('unsupported IMAP state: subscription fields')
                elif name == PROGRESS or name.startswith(PROGRESS + '.'):
                    progress.validate(self.get(name))
                elif name == BLOCK or name.startswith(BLOCK + '.') or name.startswith('imap.folder.'):
                    continue
                elif name == REJECTED:
                    counts = self.get(name)
                    if not isinstance(counts, dict) or not all(
                            shared.ID.fullmatch(key) and type(count) is int and 0 <= count <= shared.MAX_SAFE
                            for key, count in counts.items()):
                        raise ValueError('unsupported IMAP state: rejected counts')
                else:
                    raise ValueError('unsupported IMAP state: key')

    def rows(self):
        try:
            rows, damaged = self.subs._load()
        except shared.SubscriptionError as error:
            raise ValueError(message(error)) from None
        self.count, self.damaged = len(rows), len(damaged)
        self.view_at = self.clock()
        return rows, damaged

    def current_progress(self, snapshot, *, first_add=False):
        identity, validity, uidnext = snapshot
        previous = self.get(PROGRESS)
        if self.get(BLOCK) is not None and not first_add:
            raise progress.ProgressError('forwarding state invalid; delete all subscriptions then add to rebaseline')
        existing = previous
        if previous is None and not first_add:
            raise progress.ProgressError('forwarding progress is missing; explicit rebaseline required')
        try:
            value, _reset = progress.load(previous, identity, validity, uidnext)
        except progress.ProgressError as error:
            self.set(BLOCK, {'reason': error.code})
            raise
        if first_add:
            value = progress.fast_forward(value, uidnext, [], [])
        if first_add or value != existing:
            self.set(PROGRESS, value)
        if first_add:
            self.kv.delete(BLOCK, kind='json')
        return value

    def add(self, message, target, filter_text='', senders=None):
        rows, damaged = self.rows()   # read-only add preflight
        identity, validity, uidnext = self.source.snapshot()
        state = self.current_progress((identity, validity, uidnext), first_add=not rows and not damaged)
        start = {'validity': validity, 'from_uid': progress.subscription_start(state, uidnext)}
        if senders is not None: start['from'] = senders
        try:
            value = self.subs.add(message, target, start, filter_text)
        except shared.SubscriptionError as error:
            raise shared.SubscriptionError(error.code) from None
        self.next_run = self.next_poll = 0
        return value

    def delete(self, message, sub_id):
        self.subs.delete(message, sub_id)
        self.forget_rejected(sub_id)
        rows, damaged = self.rows()
        if not rows and not damaged:
            for key in (PROGRESS, BLOCK):
                self.kv.delete(key, kind='json')
            self.source.close()
        self.next_run = 0
        return True

    def rejected_counts(self):
        counts = self.get(REJECTED)
        return counts if isinstance(counts, dict) else {}

    def reject(self, row):
        """Mail the filter passed and from= did not: counted apart, never a drop or a warning."""
        try:
            self.subs.kv.json(REJECTED, {'op': 'inc', 'key': row['id'], 'value': 1})
        except Exception:
            self.warn('store_unknown')

    def forget_rejected(self, sub_id):
        try:
            if sub_id in self.rejected_counts():
                self.subs.kv.json(REJECTED, {'op': 'unset', 'key': sub_id})
        except Exception:
            pass  # A count left for a deleted id is never shown: ids are not reused.

    def text(self, message):
        lines = []
        rows = self.subs.list(message)
        counts = self.rejected_counts() if any('from' in row.get('selector', {}) for row in rows) else {}
        for row in rows:
            if row.get('reason') == 'invalid_state':
                lines.append(f"{row['id']} invalid subscription state; only this IMAP Owner/Maintainers may delete it")
                continue
            allowed = row['selector'].get('from')
            lines.append(f"{row['id']} {row['target']} by={row['created_by']} at={row['created_at']} "
                         f"filter={row['filter']!r} " + (f"from={','.join(allowed)} " if allowed else '') +
                         f"from_uid={row['selector']['from_uid']} "
                         f"sent={row['sent']} dropped={row['dropped']}" +
                         (f" rejected={counts.get(row['id'], 0)}" if allowed else '') +
                         ('; filter no longer supported: matches nothing' if row.get('reason') == 'invalid_filter' else ''))
        return '\n'.join(lines) if lines else '(no subscriptions you may see; manual cache only if none at all)'

    def send_rows(self, rows, body, topic, tag, deadline):
        """Each row's copy names its own subscription and author, so it is sent on its own.

        The body is fetched here, once, only when a filter matched; a fetch that fails drops these copies.
        A row whose from= does not name the sender is rejected before that: it gets no outcome, so the
        engine counts it neither sent nor dropped.
        """
        allowed = []
        for row in rows:
            listed = row['selector'].get('from')
            if listed is not None and not senders.matches(listed, self.sender or ''):
                self.reject(row)
            else:
                allowed.append(row)
        rows = allowed
        if not rows:
            return {}
        raw, skip = body()
        if skip is not None:
            print(json.dumps({'method': 'forward', 'skipped': skip}), file=sys.stderr)
            return {row['id']: ('dropped', 'invalid_text') for row in rows}
        result = {}
        for row in rows:
            try:
                body = forwarded(raw, row['created_by'], row['id'], self.source.masks, self.forward_folder(), self.uid)
            except PublicationError:
                result[row['id']] = ('dropped', 'invalid_text')
                continue
            result[row['id']] = self.send_one(row, body, deadline)
        return result

    def forward_folder(self):
        return self.source.mailbox_name()

    def send_shared(self, row, body, deadline):
        # The engine's private send helper: author checks to target and to this agent, then one send.
        return self.subs._deliver([row], body, 'imap', row['id'], deadline)[row['id']]

    def fetch(self, read, number):
        """One fetch; a refusal is tried again on later polls, FETCH_TRIES times in all."""
        try:
            return read(number), None
        except wire.Refused as error:
            if error.throttled:
                raise SessionError('authentication backoff') from None
            self.fetch_tries[number] = self.fetch_tries.get(number, 0) + 1
            if self.fetch_tries[number] < FETCH_TRIES:
                raise RetryScan('mail fetch will retry on the next poll') from None
            return None, 'fetch'
        except (wire.LiteralTooLarge, wire.TooLarge):
            return None, 'oversize'
        except wire.WireError:
            return None, 'malformed'

    def discover_uid(self, state, number):
        event = {'validity': state['validity'], 'uid': number}
        text = skip = None
        if self.subs.has_candidates(event):
            self.arrivals += 1
            header, skip = self.fetch(self.source.headers, number)
            if skip is None:
                try:
                    text = match_text(header)
                except MatchError as error:
                    skip = error.code
        # Past this UID before any copy is sent: a stop now loses its copies, never repeats them.
        state = progress.advance_observation(state, number, set(), set())
        self.set(PROGRESS, state)
        self.fetch_tries.pop(number, None)
        if skip is not None:
            self.warn('invalid_text')
            print(json.dumps({'method': 'forward', 'uid': number, 'skipped': skip}), file=sys.stderr)
        elif text is not None:
            fetched = []
            def body():
                if not fetched:
                    try:
                        fetched.append((self.source.body(number), None))
                    except (wire.TooLarge, wire.LiteralTooLarge):
                        fetched.append((None, 'oversize'))
                    except (wire.WireError, SessionError, OSError):
                        fetched.append((None, 'fetch'))
                return fetched[0]
            # The one From addr-spec match_text put on the first line; from= is matched against it.
            self.sender = text.partition('\n')[0]
            self.uid = number
            outcome = self.subs.deliver(event, text, body, topic='imap', tag='', deadline=time.monotonic() + 15)
            self.sent += outcome['sent']
            self.dropped += outcome['dropped']
        return state

    def tick(self):
        now = self.clock()
        if now < self.next_run:
            return
        self.next_run = now + 60
        if now - self.period >= 60:
            self.period, self.arrivals = now, 0
        deadline = self.clock() + 2  # Soft slice; each wire op has its own alarm.
        try:
            rows, damaged = self.rows()
            self.error = 'invalid subscription state' if damaged else None
            if not rows:
                self.source.close()
                return
            if now < self.next_poll:
                return
            self.next_poll = now + 60
            snapshot = self.source.snapshot()
            state = self.current_progress(snapshot)
            uidnext, windows = snapshot[2], 0
            while state['observe'] < uidnext and self.arrivals < 100 and windows < 10 and self.clock() < deadline:
                start = state['observe']
                end = min(start + wire.WINDOW - 1, uidnext - 1)
                found = set(self.source.search(start, end))
                windows += 1
                while state['observe'] <= end and self.arrivals < 100 and self.clock() < deadline:
                    number = state['observe']
                    if number in found:
                        state = self.discover_uid(state, number)
                    else:
                        upto = min((uid for uid in found if uid > number), default=end + 1)
                        state = progress.advance_absent(state, upto, start=start, end=end, uidnext=uidnext, found=found)
                        self.set(PROGRESS, state)
            self.backlog = max(0, uidnext - state['observe'])
            if self.backlog and self.arrivals < 100:
                self.next_run = self.next_poll = self.clock() + 1
        except RetryScan:
            self.error = 'mail fetch retry pending'
            self.next_poll = 0
        except (BusError, OSError, ValueError, KeyError, TypeError, AttributeError) as error:
            self.state_errors += 1
            self.error = ('forwarding state invalid' if isinstance(error, progress.ProgressError)
                          else 'bus unavailable' if isinstance(error, BusError)
                          else 'IMAP ' + error.code if isinstance(error, SessionError)
                          else str(error) if isinstance(error, ValueError) and str(error) in MESSAGES.values()
                          else 'mailbox unavailable')
            self.source.close()

    def status(self):
        word = 'degraded' if self.error or self.damaged else 'ok'
        warned = ' '.join(f'{code}={count}' for code, count in sorted(self.warnings.items())) or 'none'
        return (f"{word}: {self.error or ('manual cache only' if not self.count else '60 s polling')}; "
                f"subscriptions={self.count} damaged={self.damaged} backlog={self.backlog} "
                f"sent={self.sent} dropped={self.dropped} warnings={warned} "
                f"view_age_s={max(0, int(self.clock() - self.view_at)) if self.view_at is not None else 'unknown'}")

    def wait(self):
        return max(.05, min(10, self.next_run - self.clock()))

    def close(self):
        try:
            self.subs.close()
        except shared.SubscriptionError:
            pass
        self.source.close()
        self.generation.close()
