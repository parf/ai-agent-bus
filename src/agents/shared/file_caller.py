"""Whose rights count when a request names a bigfile (docs/03-records-kv.md#bigfiles)."""
from collections.abc import Mapping

NO_CALLER = 'a bigfile is read only for an authenticated caller'
RELAYED = "a relayed request can't name a bigfile; send the request directly to this agent"


def relayed(envelope):
    """Whether a message is marked as passed on: `relayed` is there, and is neither null nor false."""
    mark = (envelope or {}).get('relayed')
    return mark is not None and mark is not False


def why_no_file(envelope):
    """What to tell a request that file_caller answers None for."""
    return RELAYED if relayed(envelope) else NO_CALLER


def file_caller(envelope):
    """The principal a file is read for, or None when no file may be read.

    A relayed message names no file, whoever sent it. A scheduled message comes from #bus on behalf of its creator,
    whom the daemon names in a stamp only it can set. #bus itself is nobody's right to a file. Any other message is
    read for its sender."""
    envelope = envelope or {}
    if relayed(envelope):
        return None
    sender = envelope.get('from')
    if not isinstance(sender, str) or not sender.strip():
        return None
    if sender.strip().lower().partition('@')[0] != '#bus':
        return sender
    stamp = envelope.get('schedule')
    creator = stamp.get('by') if isinstance(stamp, Mapping) else None
    return creator if isinstance(creator, str) and creator.strip() else None
