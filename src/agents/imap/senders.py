"""A subscription's from= sender allow-list (Plans/R1.0-Release/imap-folders.md#sender-allow-list-t-60).

A pattern is `user@domain`, matching that address, or `*@domain`, matching every
address of that one domain and none of its subdomains. Both sides are folded the
same way: the whole address in lower case, the domain as IDNA A-labels. The
sender is the one addr-spec of the RFC 5322 From header, as match_text gives it.
"""
import re
import unicodedata

MAX_PATTERNS = 20
MAX_PATTERN = 254
MAX_TOTAL = 1024
LABEL = re.compile(r'[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\Z')
# A local part as a mailbox spells it unquoted: no space, control, separator,
# quote, bracket or wildcard; Unicode is allowed as RFC 6532 allows it.
LOCAL = re.compile(r'[^\s\x00-\x1f\x7f,@*"<>()\[\]\\;:]{1,64}\Z')
USAGE = 'from= takes user@domain or *@domain, comma-separated, at most 20'
EMPTY = 'from= needs at least one sender; leave it out to forward mail from anyone'


class SenderError(ValueError):
    pass


def domain(value):
    """The domain as lower-case IDNA A-labels, or SenderError."""
    try:
        folded = value.encode('idna').decode('ascii').lower()
    except (UnicodeError, ValueError):
        raise SenderError(USAGE) from None
    if not folded or len(folded) > 253 or not all(LABEL.fullmatch(label) for label in folded.split('.')):
        raise SenderError(USAGE)
    return folded


def pattern(value):
    """One pattern in its stored form, or SenderError naming the rule."""
    if not isinstance(value, str):
        raise SenderError(USAGE)
    local, at, rest = value.rpartition('@')
    if not at or not local or not rest:
        raise SenderError(USAGE)
    if local != '*':
        local = unicodedata.normalize('NFC', local).lower()
        if not LOCAL.fullmatch(local):
            raise SenderError(USAGE)
    folded = local + '@' + domain(rest)
    if len(folded.encode()) > MAX_PATTERN:
        raise SenderError(USAGE)
    return folded


def patterns(values):
    """A nonempty list of at most 20 patterns, folded and without repeats."""
    if not isinstance(values, list):
        raise SenderError(USAGE)
    if not values:
        raise SenderError(EMPTY)
    folded = list(dict.fromkeys(pattern(value) for value in values))
    if len(folded) > MAX_PATTERNS or len(','.join(folded).encode()) > MAX_TOTAL:
        raise SenderError(USAGE + ', 1024 bytes in all')
    return folded


def token(text):
    """The value of a `from=` word: senders separated by commas, none of them empty."""
    if not text.strip():
        raise SenderError(EMPTY)
    values = text.split(',')
    if any(not value.strip() or value != value.strip() for value in values):
        raise SenderError(USAGE)
    return patterns(values)


def sender(address):
    """The mail's From addr-spec folded as patterns are, or None when it cannot be."""
    local, at, rest = address.rpartition('@')
    if not at or not local:
        return None
    try:
        return unicodedata.normalize('NFC', local).lower() + '@' + domain(rest)
    except SenderError:
        return None


def matches(allowed, address):
    """Whether the From addr-spec is one the list names, exactly or by its whole domain."""
    folded = sender(address)
    if folded is None:
        return False
    host = folded.rpartition('@')[2]
    return any(entry == folded or entry == '*@' + host for entry in allowed)
