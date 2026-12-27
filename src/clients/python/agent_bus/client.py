"""One authenticated caller whose calls and serving loop wait at the daemon."""
from concurrent.futures import ThreadPoolExecutor
from dataclasses import dataclass, field
from datetime import datetime, timezone
import hashlib
import logging
import os
import threading
import time
import uuid
from urllib.parse import urlencode

from .errors import (BusClosed, BusError, BusTimeout, DrainTimeout, IdentityMismatch,
                     InvalidArgument, ReaderInUse, UnexpectedAnswer, Refusal)
from .protocol import check_identity
from .message import CallDone, CallReply, Message
from .storage import Record
from .transport import Cancel, Cancelled, Transport, discover_socket, duration, no_wait, seconds

_log = logging.getLogger("agent_bus")

# How long one read waits at the daemon: a pending call or a serving loop holds one long read, never a poll.
LONG_WAIT = 25


def _relayed(options):
    """What the request says of `relayed`. False says nothing: a daemon older than the field refuses it, whatever its value."""
    relayed = options.pop("relayed", False)
    if not isinstance(relayed, bool):
        raise InvalidArgument("relayed is True or False")
    return {"relayed": True} if relayed else {}


def _check_token_bus(token, addr):
    """Refuse a session's token at another address than its bus's (docs/06-launchers.md#a-program-with-a-client-library)."""
    digest, _, bus = os.environ.get("AGENT_BUS_TOKEN_BUS", "").partition(" ")
    if bus and bus != addr and digest == hashlib.sha256(token.encode()).hexdigest():
        raise InvalidArgument(f'this token is for the session\'s bus "{bus}", not for "{addr}"; nothing was sent. '
                              "Use the session's address exactly as shown, or give the other bus's own token")


@dataclass
class Pending:
    key: tuple
    on_receipt: object
    # The call's own held read; cancelled when another reader hands this call something.
    reading: object = None
    receipts: list = field(default_factory=list)
    queued_receipts: list = field(default_factory=list)
    result: object = None
    error: object = None
    sent_id: str = ""
    early: list = field(default_factory=list)
    request: object = None


@dataclass
class Serving:
    handler: object
    inbox: str
    topic: object
    share: bool
    workers: int
    executor: object
    stop: threading.Event = field(default_factory=threading.Event)
    futures: set = field(default_factory=set)
    error: object = None
    accepting: bool = True
    polling: int = 0
    # The serving loop's held read; stop cancels it.
    reading: object = None
    # Work the serving read took while a self request held the free worker.
    taken: list = field(default_factory=list)
    on_reply: object = None


class Bus:
    def __init__(self, name=None, *, addr=None, token=None, timeout=30, fingerprint=None):
        self.timeout = seconds(timeout, positive=True)
        self._expected = (name if name is not None else os.environ.get("AGENT_BUS_NAME", "")).strip().lower()
        token = os.environ.get("AGENT_BUS_TOKEN", "") if token is None else token
        addr = addr or os.environ.get("AGENT_BUS_ADDR") or discover_socket(token)
        _check_token_bus(token, addr)
        self._transport = Transport(addr, token, timeout,
            fingerprint if fingerprint is not None else os.environ.get("AGENT_BUS_TLS_FINGERPRINT"))
        self._pid = os.getpid()
        self._name = None
        self._identity_lock = threading.Lock()
        self._condition = threading.Condition()
        self._closed = False
        self._records = {}
        self._pending = {}
        self._serving = None
        self._raw = False
        self._call_prefix = "call-" + uuid.uuid4().hex + "-"

    def _check(self):
        # Check PID before touching inherited locks, which can be permanently held after fork.
        if os.getpid() != self._pid:
            raise BusError("construct a new Bus after fork")
        if self._closed:
            raise BusClosed("client is closed")

    def _ensure_identity(self, deadline):
        self._check()
        if self._name is not None:
            return
        left = deadline - time.monotonic()
        if left <= 0 or not self._identity_lock.acquire(timeout=left):
            raise BusTimeout("identity check timed out")
        try:
            if self._name is None:
                left = deadline - time.monotonic()
                if left <= 0:
                    raise BusTimeout("identity check timed out")
                self._check_protocol(self._transport.request("GET", "/identity", timeout=left))
                left = deadline - time.monotonic()
                if left <= 0:
                    raise BusTimeout("identity check timed out")
                status = self._transport.request("GET", "/status", timeout=left)
                actual = status["you"]
                if self._expected and actual != self._expected and not self._same_record(self._expected, actual, deadline):
                    raise IdentityMismatch(f"expected {self._expected}, credential acts as {actual}")
                self._name = actual
        finally:
            self._identity_lock.release()

    def _same_record(self, expected, you, deadline):
        """Whether expected names the caller's own record you, as the daemon
        resolves it with this credential: a name and its other spelling in the
        bus's own realm are one record only where the daemon pairs them
        (src/internal/core/spelling.go). Anything but that record's name is no."""
        left = deadline - time.monotonic()
        if left <= 0:
            raise BusTimeout("identity check timed out")
        try:
            rec = self._transport.request("GET", "/lookup?" + urlencode({"name": expected}), timeout=left)
        except Refusal as e:
            # Malformed, forbidden, or absent or invisible: not this caller's
            # record. Any other refusal is the daemon's failure, raised as is.
            if e.status in (400, 403, 404):
                return False
            raise
        return isinstance(rec, dict) and rec.get("name") == you

    def _request(self, method, path, body=None, *, query=None, timeout=None, raw=False,
                 headers=None, destructive=False, wait=0, upload=None, big_response=False, max_size=32*1024*1024,
                 total=None, cancel=None):
        self._check()
        # A bigfile transfer passes its own total (storage.big_budget) instead of the Bus timeout.
        budget = total if total is not None else self.timeout if timeout is None else min(self.timeout, seconds(timeout, positive=True))
        # A request the daemon holds open (consume, lock) gets its wait on top of the budget.
        budget += min(seconds(wait), 60)
        deadline = time.monotonic() + budget
        if path != "/identity":
            self._ensure_identity(deadline)
        left = deadline - time.monotonic()
        if left <= 0:
            raise BusTimeout()
        if query:
            path += "?" + urlencode({key: value for key, value in query.items() if value is not None})
        return self._transport.request(method, path, body, timeout=left, raw=raw,
                                       headers=headers, destructive=destructive, upload=upload, big_response=big_response, max_size=max_size,
                                       cancel=cancel)

    @property
    def name(self):
        self._ensure_identity(time.monotonic() + self.timeout)
        return self._name

    def _check_protocol(self, identity):
        check_identity(identity)
        return identity

    def identity(self):
        return self._check_protocol(self._request("GET", "/identity"))

    def status(self):
        return self._request("GET", "/status")

    def may_send(self, who, name):
        """Whether the daemon's Send rule admits `who` sending to `name` right now.

        Asked as this caller, about a target this caller can see. True or False
        is the daemon's answer and nothing else: a target the caller cannot see
        raises Refusal (404), and anything that is not a well-formed answer for
        exactly this `who` (including a transport failure, timeout or mismatched
        identity) raises, never returns False.
        `who` and `name` are trimmed and lower-cased, as the daemon reads them,
        and the daemon must echo exactly that `who` (a name without a realm stays
        without one). A refusal (404) is `Refusal`, a foreign answer is
        `UnexpectedAnswer`: agents distinguish an unseen destination from an
        invalid answer. It is a check that goes stale at once; ask again before each send.
        """
        if not isinstance(who, str) or not who.strip() or not isinstance(name, str) or not name.strip():
            raise InvalidArgument("may_send wants who and a target name")
        who = who.strip().lower()
        got = self._request("GET", "/may-send", query={"who": who, "name": name.strip()})
        echoed = got.get("who") if isinstance(got, dict) else None
        if not isinstance(echoed, str) or not isinstance(got.get("may_send"), bool) or echoed != who:
            raise UnexpectedAnswer("may-send answered for another name or in an unknown shape")
        return got["may_send"]

    def manages(self, who, name):
        """Whether the daemon's record-authority rule lets `who` manage record `name`.

        Asked as this caller, about a record this caller can see: a record it
        cannot see raises Refusal (404). True or False is the daemon's answer;
        any other answer raises UnexpectedAnswer, never returns False. Pass only
        an authenticated sender (an envelope's `from`), never a name from a body.
        """
        if not isinstance(who, str) or not who.strip() or not isinstance(name, str) or not name.strip():
            raise InvalidArgument("manages wants who and a record name")
        got = self._request("GET", "/manages", query={"who": who.strip().lower(), "name": name.strip()})
        if not isinstance(got, dict) or not isinstance(got.get("manages"), bool):
            raise UnexpectedAnswer("manages answered in an unknown shape")
        return got["manages"]

    def records(self, **filters):
        # /ls accepts kind; other daemon listing views are deliberately separate.
        if set(filters) - {"kind"}:
            raise InvalidArgument("registry listing supports kind")
        return self._request("GET", "/ls", query=filters)

    def schedules(self):
        """Every schedule on a record the caller manages."""
        return self._request("GET", "/schedule/list")["schedules"]

    def record(self, name):
        self._check()
        if not isinstance(name, str) or not name.strip():
            raise InvalidArgument("record name is required")
        name = name.strip().lower()
        with self._condition:
            if name not in self._records:
                self._records[name] = Record(self, name)
            return self._records[name]

    @property
    def config(self):
        return self.record(self.name).config

    @property
    def secret(self):
        return self.record(self.name).secret

    @property
    def kv(self):
        return self.record(self.name).kv

    @property
    def locks(self):
        return self.record(self.name).locks

    def refresh(self, *names):
        return self.record(self.name).refresh(*names)

    def send(self, to, body, **options):
        return self.send_result(to, body, **options)["message_id"]

    def send_result(self, to, body, **options):
        """Return the accepted message ID and the reader count, when observed."""
        relayed = _relayed(options)
        allowed = {"topic", "tag", "ttl", "wait", "reply_to", "ask"}
        if set(options) - allowed:
            raise InvalidArgument("unsupported send option")
        if not isinstance(body, str):
            raise InvalidArgument("message body must be text")
        if "wait" in options and no_wait(options["wait"]):
            del options["wait"]
        for key in ("ttl", "wait"):
            if key in options and isinstance(options[key], (int, float)):
                options[key] = duration(options[key])
        accepted = self._request("POST", "/send", {"to": to, "body": body, **options, **relayed})
        result = {"message_id": accepted["message_id"]}
        if "readers" in accepted:
            result["readers"] = accepted["readers"]
        return result

    def publish(self, channel, body, **options):
        return self.send(channel, body, **options)

    def unsubscribe(self, channel):
        return self._request("POST", "/subscribe", {"channel": channel, "off": True})

    def _respond(self, message, body, receipt=None):
        if not isinstance(message, Message) or message._bus is not self:
            raise InvalidArgument("response needs a message received by this Bus")
        if message.receipt:
            raise InvalidArgument("do not acknowledge or reply to receipts")
        if not isinstance(body, str):
            raise InvalidArgument("reply body must be text")
        route = message.reply_to or {}
        to = route.get("name", message.envelope["from"])
        payload = {"to": to, "body": body}
        for key in ("topic", "tag"):
            value = route.get(key, message.envelope.get(key))
            if value is not None:
                payload[key] = value
        if receipt:
            payload["receipt"] = receipt
        payload["re"] = message.id
        with message._completion.lock:
            if receipt != "ack":
                if message._completion.terminal:
                    raise InvalidArgument("message already has a terminal response")
                message._completion.terminal = True
            return self._request("POST", "/send", payload)["message_id"]

    def reply(self, message, body):
        return self._respond(message, body)

    def ack(self, message):
        return self._respond(message, "", "ack")

    def done(self, message):
        return self._respond(message, "", "done")

    def _consume(self, *, inbox, topic=None, tag=None, wait=LONG_WAIT, share=False, timeout=None, cancel=None):
        query = {"inbox": inbox, "topic": topic, "tag": tag, "wait": duration(wait)}
        if share:
            query["share"] = "1"  # daemon tests presence, not a Boolean value
        data = self._request("GET", "/consume", query=query,
                             timeout=timeout, wait=wait, destructive=True, cancel=cancel)
        return Message.received(data, self) if data is not None else None

    def consume(self, *, inbox=None, topic=None, tag=None, wait=30, share=False):
        self._check()
        if seconds(wait) > 60:
            raise InvalidArgument("consume wait <= 60s")
        with self._condition:
            if self._raw or self._serving or self._pending:
                raise ReaderInUse("raw consume conflicts with another reader mode")
            self._raw = True
        try:
            return self._consume(inbox=inbox or self.name, topic=topic, tag=tag, wait=wait, share=share)
        finally:
            with self._condition:
                self._raw = False
                self._condition.notify_all()

    def call(self, to, body, *, timeout, on_receipt=None, **options):
        if "wait" in options:
            raise InvalidArgument("call takes no wait option: its timeout is the wait, sent as the envelope wait")
        relayed = _relayed(options)
        deadline = time.monotonic() + seconds(timeout, positive=True)
        self._ensure_identity(min(deadline, time.monotonic() + self.timeout))
        if "tag" in options:
            raise InvalidArgument("call generates its own unique tag")
        topic = options.get("topic", "")
        tag = self._call_prefix + uuid.uuid4().hex
        route = options.get("reply_to") or {}
        inbox = route.get("name", self.name)
        reply_topic, reply_tag = route.get("topic", topic) or "", tag
        if route:
            # Unique reply correlation is preserved even on an alternate inbox; the
            # topic is sent too, since a replier reads an omitted one as none.
            options["reply_to"] = {**route, "topic": reply_topic, "tag": tag}
        pending = Pending((inbox, reply_topic, reply_tag), on_receipt)
        with self._condition:
            self._check()
            if self._raw:
                raise ReaderInUse("call conflicts with raw consume")
            self._pending[pending.key] = pending
            self._condition.notify_all()
        try:
            # The outgoing duration is bounded by the original call deadline.
            options["wait"] = duration(max(0, deadline - time.monotonic()))
            options["tag"] = tag
            send_timeout = deadline - time.monotonic()
            if send_timeout <= 0:
                raise BusTimeout()
            payload = {"to": to, "body": body, **options, **relayed}
            if not isinstance(body, str) or set(options) - {"topic", "tag", "ttl", "wait", "reply_to", "ask"}:
                raise InvalidArgument("invalid call body or options")
            if isinstance(payload.get("ttl"), (int, float)):
                payload["ttl"] = duration(payload["ttl"])
            sent = self._request("POST", "/send", payload, timeout=send_timeout)
            with self._condition:
                pending.sent_id = sent["message_id"]
                for message in pending.early:
                    self._deliver(pending, message)
                pending.early.clear()
                if pending.request is not None and self._serving:
                    self._take_retained(self._serving)
                self._condition.notify_all()
            while True:
                with self._condition:
                    receipts = pending.queued_receipts[:]
                    pending.queued_receipts.clear()
                    error, result = pending.error, pending.result
                    reading = None
                    if not (receipts or error or result):
                        # Created under the lock: a delivery after this point cancels it.
                        reading = pending.reading = Cancel()
                # Callbacks run on the calling thread, never under the lock.
                for receipt in receipts:
                    if on_receipt:
                        on_receipt(receipt)
                left = deadline - time.monotonic()
                if error:
                    raise error
                if left <= 0:
                    raise BusTimeout(receipts=pending.receipts)
                if result:
                    return result
                if reading is None:
                    continue
                # One filtered read held at the daemon, renewed until the call settles.
                message = None
                try:
                    message = self._consume(inbox=inbox, topic=reply_topic, tag=reply_tag,
                                            wait=max(0.001, min(LONG_WAIT, left)), timeout=5, cancel=reading)
                except Cancelled:
                    pass
                except BusTimeout:
                    with self._condition:
                        settled = pending.error or pending.result
                    if not settled:
                        raise BusTimeout(receipts=pending.receipts) from None
                with self._condition:
                    if pending.reading is reading:
                        pending.reading = None
                    if message is not None:
                        self._route(message, inbox)
        finally:
            with self._condition:
                if pending.reading is not None:
                    pending.reading.cancel()
                self._pending.pop(pending.key, None)
                self._condition.notify_all()

    def _deliver(self, pending, message):
        # condition is held. The serving read can see the response before send() returns its ID.
        if not pending.sent_id:
            pending.early.append(message)
            return
        if not message.receipt and not message.re and message.id == pending.sent_id:
            # The accepted self request can arrive before send() returns, too.
            # Classify it here so both early and ordinary delivery retain it.
            pending.request = message
            return
        if message.receipt and message.re != pending.sent_id:
            return
        if message.receipt == "ack":
            pending.receipts.append(message)
            pending.queued_receipts.append(message)
        elif message.receipt == "done":
            pending.result = CallDone(message, tuple(pending.receipts))
        elif not message.receipt:
            pending.result = CallReply(message, tuple(pending.receipts))
        # Wake the calling thread: its own held read is cancelled and takes nothing.
        if pending.reading is not None:
            pending.reading.cancel()

    def _route(self, message, inbox):
        """Hands a message to the pending call it answers; False when it belongs to none. Condition is held."""
        routed = self._pending.get((inbox, message.topic or "", message.tag or ""))
        if (routed is None and not message.receipt and not message.re
                and message.envelope.get("from") == self._name):
            # An alternate reply inbox/topic changes the reply key,
            # not the request's unique call tag on our serving inbox.
            routed = next((p for p in self._pending.values() if p.key[2] == message.tag), None)
        if routed is None:
            return False
        self._deliver(routed, message)
        # A call to our own name: its request is work for a free serving worker.
        if routed.request is not None and self._serving:
            self._take_retained(self._serving)
        return True

    def _submit(self, serving, work, message):
        # condition is held
        future = serving.executor.submit(work, serving, message)
        serving.futures.add(future)
        future.add_done_callback(lambda done, owner=serving: self._finished(owner, done))

    def _take_retained(self, serving):
        # condition is held. A call's own read can take its self request; it is
        # retained and handed to a free serving worker, just like ordinary work.
        # The serving read is not counted: it holds no message yet.
        while serving is self._serving and len(serving.futures) < serving.workers:
            if serving.taken:
                self._submit(serving, *serving.taken.pop(0))
                continue
            deferred = next((p for p in self._pending.values()
                             if p.request is not None and p.request.envelope.get("to") == serving.inbox), None)
            if deferred is None:
                return
            message, deferred.request = deferred.request, None
            self._submit(serving, self._handle, message)

    def _halt(self, serving):
        # condition is held. Stopping cancels the waiting serving read; the daemon hands
        # a cancelled read nothing and keeps the message queued (docs/04-messaging.md#one-reader-per-inbox).
        serving.accepting = False
        serving.stop.set()
        if serving.reading is not None:
            serving.reading.cancel()
        self._condition.notify_all()

    def _serve_loop(self, serving):
        """One read held at the daemon while a worker is free; none while every worker is busy."""
        while True:
            with self._condition:
                while True:
                    self._take_retained(serving)
                    if not serving.accepting or self._closed:
                        return
                    if len(serving.futures) < serving.workers:
                        break
                    self._condition.wait()
                reading = serving.reading = Cancel()
                serving.polling += 1
            message = None
            try:
                try:
                    message = self._consume(inbox=serving.inbox, topic=serving.topic, share=serving.share,
                                            wait=LONG_WAIT, timeout=5, cancel=reading)
                except Cancelled:
                    pass
                except Exception as exc:
                    with self._condition:
                        if not self._closed:
                            serving.error = exc
                            self._halt(serving)
                with self._condition:
                    if message is not None:
                        self._take(serving, message)
            finally:
                with self._condition:
                    if serving.reading is reading:
                        serving.reading = None
                    serving.polling -= 1
                    self._condition.notify_all()

    def _take(self, serving, message):
        # condition is held. A reply arriving in the unfiltered serving read still belongs to its call.
        if self._route(message, serving.inbox):
            return
        if message.receipt or (message.tag or "").startswith(self._call_prefix):
            # A receipt or late answer to this client's own call is never work.
            return
        if not message.re:
            work = self._handle
        elif serving.on_reply is not None:
            # An answer no pending call claims, to a send this client made: the opted-in reply
            # handler gets it on a serving worker.
            work = self._reply
        else:
            return
        # A self request may have taken the free worker meanwhile, so it waits for one.
        # Read completion can race a stop, too: the taken message must still be handled.
        serving.taken.append((work, message))
        self._take_retained(serving)

    def _finished(self, serving, future):
        with self._condition:
            serving.futures.discard(future)
            self._take_retained(serving)
            self._condition.notify_all()

    def _reply(self, serving, message):
        # Already an answer: no ack, reply or done is sent for it, exactly as when it is dropped.
        try:
            serving.on_reply(message)
        except Exception:
            _log.error("agent-bus reply handler failed for message %s", message.id)

    def _handle(self, serving, message):
        try:
            if message.deadline and not message.deadline.startswith("0001-01-01T00:00:00") and datetime.fromisoformat(message.deadline.replace("Z", "+00:00")) <= datetime.now(timezone.utc):
                _log.info("agent-bus skipped expired message %s", message.id)
                return
            self._told("ack", message, message.ack)
            answer = serving.handler(message)
        except Exception:
            # Avoid logging envelope/secret values or exception messages containing them.
            _log.error("agent-bus handler failed for message %s", message.id)
            return
        if not message._completion.terminal:
            if answer is None:
                self._told("done", message, message.done)
            else:
                self._told("answer", message, lambda: message.reply(answer))

    def _told(self, what, message, send):
        """Sends one of serve's own responses. The message is already taken, so one that fails is logged, never raised."""
        try:
            send()
        except Exception as exc:
            why = type(exc).__name__
            if isinstance(exc, Refusal) and exc.status == 403 and exc.kind == "acl":
                to = (message.reply_to or {}).get("name", message.envelope["from"])
                why = f"refused; to allow it, add {self._name} to the Allow of {to}"
            # Names and the type only: a message may carry the request or a private value.
            _log.error("agent-bus could not send the %s for message %s: %s", what, message.id, why)

    def serve(self, handler, *, inbox=None, topic=None, share=False, workers=1,
              stop=None, drain_timeout=30, on_reply=None):
        self._check()
        if not callable(handler) or isinstance(workers, bool) or not isinstance(workers, int) or workers < 1:
            raise InvalidArgument("serve requires a handler and positive worker count")
        if on_reply is not None and not callable(on_reply):
            raise InvalidArgument("serve on_reply must be callable")
        seconds(drain_timeout)
        serving = Serving(handler, inbox or self.name, topic, share, workers,
                          ThreadPoolExecutor(max_workers=workers, thread_name_prefix="agent-bus-handler"),
                          on_reply=on_reply)
        with self._condition:
            if self._raw or self._serving:
                serving.executor.shutdown(wait=False)
                raise ReaderInUse("another inbox reader is active")
            self._serving = serving
            if stop is not None and stop.is_set():
                self._halt(serving)
            self._condition.notify_all()
        if stop is not None:
            # The caller's stop event cancels the waiting serving read the moment it is set.
            # Python events have no callback, so a daemon watcher blocks on it; it also
            # wakes twice a second to notice that serve ended some other way and exit.
            def watch():
                while not serving.stop.is_set():
                    if stop.wait(0.5):
                        with self._condition:
                            self._halt(serving)
                        return
            threading.Thread(target=watch, name="agent-bus-serve-stop", daemon=True).start()
        try:
            # The serving loop runs on this thread and returns once serve stops.
            self._serve_loop(serving)
            end = time.monotonic() + drain_timeout
            with self._condition:
                serving.accepting = False
                while True:
                    self._take_retained(serving)
                    if not (serving.futures or serving.polling or serving.taken or
                            any(p.request is not None and p.request.envelope.get("to") == serving.inbox
                                for p in self._pending.values())):
                        break
                    left = end - time.monotonic()
                    if left <= 0:
                        raise DrainTimeout(len(serving.futures) + len(serving.taken))
                    self._condition.wait(left)
            if serving.error:
                raise serving.error
        finally:
            with self._condition:
                serving.accepting = False
                serving.stop.set()
                if self._serving is serving:
                    self._serving = None
                self._condition.notify_all()
            serving.executor.shutdown(wait=False, cancel_futures=True)

    def stop(self):
        self._check()
        with self._condition:
            if self._serving:
                self._halt(self._serving)

    def close(self):
        if os.getpid() == self._pid and self._closed:
            return
        self._check()
        with self._condition:
            self._closed = True
            if self._serving:
                self._halt(self._serving)
            for pending in self._pending.values():
                pending.error = BusClosed("client closed while waiting")
                if pending.reading is not None:
                    pending.reading.cancel()
            self._condition.notify_all()
        self._transport.close()

    def __enter__(self):
        self._check()
        return self

    def __exit__(self, *_):
        self.close()
