"""Whose rights count when a request names a bigfile (docs/03-records-kv.md#bigfiles)."""
from collections.abc import Mapping


def file_caller(envelope):
    """The principal a file is read for, or None when no file may be read.

    A scheduled message comes from #bus on behalf of its creator, whom the daemon names in a stamp only it can set.
    #bus itself is nobody's right to a file. Any other message is read for its sender."""
    envelope = envelope or {}
    sender = envelope.get('from')
    if not isinstance(sender, str) or not sender.strip():
        return None
    if sender.strip().lower().partition('@')[0] != '#bus':
        return sender
    stamp = envelope.get('schedule')
    creator = stamp.get('by') if isinstance(stamp, Mapping) else None
    return creator if isinstance(creator, str) and creator.strip() else None
