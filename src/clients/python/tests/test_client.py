import concurrent.futures
import hashlib
import http.server
import json
import os
from pathlib import Path
import select
import socket
import ssl
import subprocess
import tempfile
import threading
import time
import unittest
from unittest.mock import patch
from urllib.parse import parse_qs, urlsplit

from agent_bus import (Bus, BusClosed, BusError, BusTimeout, CallDone, CallReply,
                       IdentityMismatch, InvalidArgument, ReaderInUse, Refusal, UnexpectedAnswer, UncertainOutcome)

ROOT = Path(__file__).resolve().parents[4]
FIXTURE = Path(os.environ.get("AB_CLIENT_FIXTURE", ROOT / "tmp/client-fixture"))


class LiveClient(unittest.TestCase):
    def setUp(self):
        if not FIXTURE.exists():
            self.fail("build src/clients/fixture first (see README)")
        self.scratch = tempfile.TemporaryDirectory(dir=ROOT / "tmp")
        self.unix = str(Path(self.scratch.name) / "user-fixture.sock")
        self.process = subprocess.Popen([str(FIXTURE), self.unix], stdin=subprocess.PIPE,
            stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True)
        ready, _, _ = select.select([self.process.stdout], [], [], 5)
        if not ready:
            self.process.kill()
            self.fail("fixture startup timed out")
        self.info = json.loads(self.process.stdout.readline())
        self.buses = []
        self.servers = []
        self.owner = self.bus("owner@fixture")
        self.caller = self.bus("#caller@fixture")
        self.worker = self.bus("#worker@fixture")

    def bus(self, name):
        bus = Bus(name, addr=self.info["addr"], token=self.info["tokens"][name], timeout=3)
        self.buses.append(bus)
        return bus

    def serve(self, bus, handler, **options):
        stop = threading.Event()
        result = concurrent.futures.Future()
        def run():
            try:
                bus.serve(handler, stop=stop, drain_timeout=2, **options)
                result.set_result(None)
            except BaseException as exc:
                result.set_exception(exc)
        thread = threading.Thread(target=run, daemon=True)
        self.servers.append((stop, thread, result))
        thread.start()
        end = time.monotonic() + 1
        while not bus._serving and time.monotonic() < end:
            time.sleep(0.005)
        return stop, thread, result

    def tearDown(self):
        for stop, _, _ in self.servers:
            stop.set()
        for _, thread, _ in self.servers:
            thread.join(3)
        for bus in self.buses:
            bus.close()
        for _, thread, _ in self.servers:
            self.assertFalse(thread.is_alive(), "serving thread leaked")
        self.process.stdin.close()
        self.process.wait(timeout=5)
        self.process.stdout.close()
        self.process.stderr.close()
        self.scratch.cleanup()

    # SN1, the clients' shared case: the daemon decides whether the expected name
    # is the caller's own record. #worker and #worker@fixture are one record;
    # #twin and #twin@fixture are two, registered before the realm paired them;
    # another realm, another agent and a user's realm spelling never match.
    def test_sn1_expected_name_matches_only_the_record_the_daemon_resolves(self):
        def as_(name, expected):
            bus = Bus(expected, addr=self.info["addr"], token=self.info["tokens"][name], timeout=3)
            self.buses.append(bus)
            return bus
        for expected in ["#worker", "#WORKER@Fixture"]:
            try:
                you = as_("#worker@fixture", expected).status()["you"]
            except IdentityMismatch as e:
                self.fail(f"#worker@fixture expected as {expected}: {e}")
            self.assertEqual(you, "#worker@fixture")
        for name, expected in [("#twin@fixture", "#twin"), ("#twin", "#twin@fixture"), ("#worker@fixture", "#worker@other"),
                               ("#worker@fixture", "#caller"), ("owner@fixture", "owner")]:
            with self.subTest(name=name, expected=expected), self.assertRaises(IdentityMismatch):
                as_(name, expected).status()

    def test_identity_checked_before_write_and_roles_are_received(self):
        bad = Bus("#worker@fixture", addr=self.info["addr"], token=self.info["tokens"]["#caller@fixture"])
        self.buses.append(bad)
        with self.assertRaises(IdentityMismatch):
            bad.send("#worker@fixture", "must not send")
        self.assertIsNone(self.worker.consume(wait=0))
        self.assertIn("version", self.owner.identity())
        with self.assertRaises(InvalidArgument):
            self.owner.send("#worker@fixture", "x", roles=["owner"])
        sent = self.owner.send("#worker@fixture", "work", topic="build", tag="one")
        message = self.worker.consume(wait=0)
        self.assertEqual(message.id, sent)
        self.assertEqual(message.roles, ("owner",))
        with self.assertRaises(TypeError):
            message.envelope["body"] = "forged"
        message.ack()
        ack = self.owner.consume(wait=0)
        self.assertEqual((ack.receipt, ack.re, ack.topic, ack.tag), ("ack", sent, "build", "one"))
        with self.assertRaises(InvalidArgument):
            ack.ack()

    def test_private_authority_copy_and_single_fetch(self):
        original = self.worker._request
        count = 0
        count_lock = threading.Lock()
        def slow(method, path, *args, **kwargs):
            nonlocal count
            if path == "/config":
                with count_lock:
                    count += 1
                time.sleep(0.04)
            return original(method, path, *args, **kwargs)
        with patch.object(self.worker, "_request", slow):
            with concurrent.futures.ThreadPoolExecutor(max_workers=8) as pool:
                values = list(pool.map(lambda _: self.worker.config, range(8)))
        self.assertEqual(count, 1)
        values[0]["label"] = "changed"
        self.assertEqual(self.worker.config["label"], "fixture")
        secret = self.worker.secret
        self.assertEqual(secret.reveal(), b"TOKEN=dummy-fixture-only\n")
        self.assertNotIn("dummy", str(secret))
        self.assertNotIn("dummy", repr(secret))
        self.assertEqual(self.owner.record("#worker@fixture").secret.reveal(), secret.reveal())
        with self.assertRaises(Refusal) as denied:
            _ = self.caller.record("#worker@fixture").config
        self.assertEqual(denied.exception.status, 403)
        self.assertIsNone(self.caller.config)
        with self.assertRaises(Refusal) as missing:
            _ = self.caller.secret
        self.assertEqual(missing.exception.status, 404)

    def test_refresh_during_fetch_and_failed_read_not_cached(self):
        ready, finish = threading.Event(), threading.Event()
        original = self.worker._request
        first = True
        def slow(method, path, *args, **kwargs):
            nonlocal first
            answer = original(method, path, *args, **kwargs)
            if path == "/config" and first:
                first = False
                ready.set()
                self.assertTrue(finish.wait(2))
            return answer
        with patch.object(self.worker, "_request", slow), concurrent.futures.ThreadPoolExecutor() as pool:
            old = pool.submit(lambda: self.worker.config)
            self.assertTrue(ready.wait(1))
            self.worker.refresh("config")
            self.owner._request("POST", "/configure", {"name": "#worker@fixture", "config": {"label": "new"}})
            self.assertEqual(self.worker.config["label"], "new")
            finish.set()
            self.assertEqual(old.result(timeout=2)["label"], "fixture")
            self.assertEqual(self.worker.config["label"], "new")
        self.worker.refresh("config")
        with patch.object(self.worker, "_request", side_effect=Refusal(403, "denied")):
            with self.assertRaises(Refusal):
                _ = self.worker.config
        self.assertEqual(self.worker.config["label"], "new")

    def test_typed_kv_atomic_ops_modes_and_namespaces(self):
        kv = self.worker.kv
        for value in ("", "hello", b"", b"\xff\x00"):
            kv.set("bytes", value)
            expected = "" if value == b"" else value
            self.assertEqual(kv.get("bytes"), expected)
        kv.set("same", (1 << 63) - 1, kind="int")
        self.assertEqual(kv.get("same", kind="int"), (1 << 63) - 1)
        kv.set("same", "separate")
        self.assertEqual(kv.get("same"), "separate")
        with self.assertRaises(InvalidArgument):
            kv.set("overflow", 1 << 63, kind="int")
        self.assertEqual(kv.inc("counter", by=3), 3)
        kv.set("state", {"n": 1, "items": []}, kind="json")
        result = kv.json("state", {"op": "inc", "key": "n", "value": 2},
                         {"op": "push", "key": "items", "value": "x"})
        self.assertEqual(len(result), 2)
        self.assertEqual(kv.get("state", kind="json"), {"n": 3, "items": ["x"]})
        with self.assertRaises(Refusal):
            kv.json("state", {"op": "set", "key": "n", "value": 99}, {"op": "invalid", "key": "n"})
        self.assertEqual(kv.get("state", kind="json")["n"], 3)
        with self.assertRaises(Refusal) as exists:
            kv.set("state", {}, kind="json", mode="add")
        self.assertEqual(exists.exception.status, 412)
        self.assertEqual(set(kv.list()), {"string", "int", "json"})
        self.assertTrue(kv.delete("same"))
        with self.assertRaises(Refusal) as missing:
            kv.get("same")
        self.assertEqual(missing.exception.status, 404)

    def test_schedule_limits_travel_and_a_stranger_reads_it_as_missing(self):
        sched = self.worker.record("#worker@fixture").schedules
        added = sched.add("#caller@fixture", "tick", expr="*/5 * * * *", until="2099-01-01T00:00:00Z",
                          max_runs=3, max_late="5m", disabled=True)
        got = added["schedule"]
        self.assertEqual((got["kind"], got["enabled"], got["max_runs"], got["max_late"], got["until"]),
                         ("recurring", False, 3, "5m", "2099-01-01T00:00:00Z"))
        self.assertNotIn("warning", added)
        with self.assertRaises(Refusal) as stranger:
            self.caller.record("#worker@fixture").schedules.get(got["id"])
        self.assertEqual(stranger.exception.status, 404)
        edited = sched.edit(got["id"], "#caller@fixture", "once", in_="90s")
        self.assertEqual((edited["kind"], edited.get("max_runs"), edited["enabled"]), ("once", None, True))
        self.assertIn(got["id"], [x["id"] for x in self.worker.schedules()])

    def test_registry_locks_and_force_release(self):
        record = self.owner.record("#temp@fixture")
        record.register(kind="agent", descr="first", allow=["*"])
        with self.assertRaises(Refusal):
            record.register(kind="agent")
        self.assertEqual(record.manage(descr="second")["descr"], "second")
        self.assertEqual(record.lookup()["descr"], "second")
        self.assertIn("#temp@fixture", [r["name"] for r in self.owner.records(kind="agent")])
        locks = self.owner.record("jobs@fixture").locks
        self.owner.record("jobs@fixture").manage(maintainers=["#worker@fixture"])
        lease = locks.acquire("build", ttl=1)
        self.assertEqual(locks.holders()["build"]["holder"], "owner@fixture")
        with self.assertRaises(Refusal) as busy:
            locks.try_acquire("build", ttl=1)
        self.assertEqual(busy.exception.status, 409)
        lease.extend(2)
        self.assertEqual(self.worker.record("jobs@fixture").locks.force_release("build"), "owner@fixture")
        # The stale helper cannot know force-release happened: no fencing is promised.
        newer = locks.acquire("build", ttl=1)
        newer.release()
        with locks.acquire("scoped", ttl=1):
            self.assertIn("scoped", locks.holders())
        self.assertNotIn("scoped", locks.holders())
        record.unregister()
        with self.assertRaises(Refusal):
            record.lookup()

    def test_calls_parallel_full_capacity_and_alternate_reply_inbox(self):
        helper = self.bus("#helper@fixture")
        self.serve(helper, lambda m: "helper:" + m.body)
        def work(message):
            self.assertEqual(self.worker.config["workers"], 1)
            result = self.worker.call("#helper@fixture", message.body, timeout=2)
            return result.message.body
        self.serve(self.worker, work, workers=1)
        with self.assertRaises(ReaderInUse):
            self.worker.consume(wait=0)
        receipts = []
        with concurrent.futures.ThreadPoolExecutor(max_workers=4) as pool:
            futures = [pool.submit(self.caller.call, "#worker@fixture", str(i), timeout=3,
                on_receipt=lambda m: receipts.append((m.receipt, self.caller.status()["you"]))) for i in range(4)]
            results = [future.result(timeout=4) for future in futures]
        self.assertEqual([r.message.body for r in results], [f"helper:{i}" for i in range(4)])
        self.assertEqual(len(receipts), 4)
        result = self.caller.call("#worker@fixture", "alt", timeout=2,
            reply_to={"name": "jobs@fixture", "topic": "return"})
        self.assertEqual(result.message.body, "helper:alt")
        self.assertEqual(result.message.topic, "return")

    def test_alternate_reply_inbox_carries_the_call_topic(self):
        # A replier answers on reply_to's own topic (Go, Rust, PHP, Java, the CLI):
        # one omitted from reply_to would be none, and the call would never see it.
        with concurrent.futures.ThreadPoolExecutor(max_workers=1) as pool:
            future = pool.submit(self.caller.call, "#worker@fixture", "q", timeout=3,
                topic="build", reply_to={"name": "jobs@fixture"})
            request = self.worker.consume(wait=2)
            self.assertEqual(request.reply_to.get("topic"), "build")
            route = request.reply_to
            self.worker.send(route["name"], "a", topic=route.get("topic", ""), tag=route["tag"])
            result = future.result(timeout=4)
        self.assertEqual((result.message.body, result.message.topic), ("a", "build"))

    def test_send_result_reports_readers_and_send_still_returns_the_id(self):
        accepted = self.owner.send_result(self.worker.name, "first")
        self.assertEqual(accepted["readers"], 0)
        self.assertEqual(self.worker.consume(wait=0).id, accepted["message_id"])
        message_id = self.owner.send(self.worker.name, "second")
        self.assertIsInstance(message_id, str)
        self.assertEqual(self.worker.consume(wait=0).id, message_id)

    def test_relayed_goes_out_only_as_true_and_reaches_the_receiver(self):
        heard = []
        self.serve(self.worker, lambda m: heard.append(m.envelope.get("relayed")) or "done")
        def ways(bus, seen):
            original = bus._transport.request
            def recording(method, path, body=None, **options):
                seen.append((path, body))
                return original(method, path, body, **options)
            bus._transport.request = recording
            return {"send": bus.send, "send_result": bus.send_result, "publish": bus.publish,
                    "call": lambda *given, **options: bus.call(*given, timeout=3, **options)}
        for stated, sent, received in (({"relayed": True}, True, True), ({"relayed": False}, None, None), ({}, None, None)):
            for way in ("send", "send_result", "publish", "call"):
                with self.subTest(way=way, stated=stated):
                    seen, count = [], len(heard)
                    ways(self.bus("#caller@fixture"), seen)[way]("#worker@fixture", "work", **stated)
                    self.assertEqual([body.get("relayed") for path, body in seen if path == "/send"], [sent])
                    self.assertEqual("relayed" in dict(seen)["/send"], bool(sent), "a daemon older than the field refuses it as false too")
                    end = time.monotonic() + 3
                    while len(heard) == count and time.monotonic() < end:
                        time.sleep(0.005)
                    self.assertEqual(heard[count:], [received])
        for odd in (None, 0, 1, "true", "", []):
            for way in ("send", "send_result", "publish", "call"):
                with self.subTest(way=way, odd=odd):
                    seen, refused = [], None
                    try:
                        ways(self.bus("#caller@fixture"), seen)[way]("#worker@fixture", "work", relayed=odd)
                    except Exception as exc:  # any other outcome must fail on the assertion, not error out
                        refused = exc
                    self.assertIsInstance(refused, InvalidArgument)
                    self.assertEqual(seen, [], "refused before any request")

    def test_send_with_a_zero_wait_is_a_send_without_one(self):
        # The daemon refuses a zero wait, so a client never sends it.
        for wait in (0, 0.0, "0s", "0", "0ms"):
            with self.subTest(wait=wait):
                try:
                    sent = self.owner.send("#worker@fixture", "zero", wait=wait)
                except BusError as exc:
                    self.fail(f"send(wait={wait!r}) was refused: {exc}")
                self.assertEqual(self.worker.consume(wait=0).id, sent)
        self.assertEqual(self.worker.consume(wait=0), None)

    def test_consume_and_lock_waits_are_added_to_the_request_budget(self):
        short = Bus("owner@fixture", addr=self.info["addr"], token=self.info["tokens"]["owner@fixture"], timeout=0.5)
        self.buses.append(short)
        started = time.monotonic()
        self.assertIsNone(short.consume(wait=1))
        self.assertGreaterEqual(time.monotonic() - started, 0.9)
        self.owner.record("jobs@fixture").manage(maintainers=["#worker@fixture"])
        waiter = Bus("#worker@fixture", addr=self.info["addr"], token=self.info["tokens"]["#worker@fixture"], timeout=0.5)
        self.buses.append(waiter)
        lease = self.owner.record("jobs@fixture").locks.acquire("budget", ttl=5)
        threading.Timer(0.8, lease.release).start()
        waiter.record("jobs@fixture").locks.acquire("budget", ttl=1, wait=2).release()

    def test_done_empty_answer_failure_and_no_duplicate_terminal(self):
        def work(message):
            if message.body == "done":
                return None
            if message.body == "fail":
                raise RuntimeError("test failure")
            if message.body == "explicit":
                message.reply("once")
                return "twice"
            return ""
        self.serve(self.worker, work)
        self.assertIsInstance(self.caller.call("#worker@fixture", "done", timeout=2), CallDone)
        empty = self.caller.call("#worker@fixture", "empty", timeout=2)
        self.assertIsInstance(empty, CallReply)
        self.assertEqual(empty.message.body, "")
        self.assertEqual(self.caller.call("#worker@fixture", "explicit", timeout=2).message.body, "once")
        with self.assertRaises(BusTimeout) as timed:
            self.caller.call("#worker@fixture", "fail", timeout=0.25)
        self.assertEqual([m.receipt for m in timed.exception.receipts], ["ack"])
        self.assertIsNone(self.caller.consume(wait=0))

    def test_may_send_asks_for_another_name_and_never_reads_an_error_as_no(self):
        closed = {"name": "#closed@fixture", "kind": "agent", "allow": ["#caller@fixture"]}
        self.owner._request("POST", "/register", closed)
        self.assertIs(self.owner.may_send("#caller@fixture", "#closed@fixture"), True)
        self.assertIs(self.owner.may_send("#worker@fixture", "#closed@fixture"), False)
        self.assertIs(self.owner.may_send("#nobody@fixture", "#closed@fixture"), False)
        with self.assertRaises(Refusal) as hidden:
            self.worker.may_send("#caller@fixture", "#closed@fixture")
        self.assertEqual(hidden.exception.status, 404)
        with self.assertRaises(Refusal) as absent:
            self.owner.may_send("#caller@fixture", "#absent@fixture")
        self.assertEqual(absent.exception.status, 404)
        with self.assertRaises(InvalidArgument):
            self.owner.may_send("", "#closed@fixture")
        # Another case is the same name; a name without a realm stays without one,
        # and its echo is accepted.
        self.assertIs(self.owner.may_send("#CALLER@Fixture", "#closed@fixture"), True)
        self.assertIsInstance(self.owner.may_send("#caller", "#closed@fixture"), bool)

    def test_manages_asks_for_another_name_and_never_reads_an_error_as_no(self):
        closed = {"name": "#closed@fixture", "kind": "agent", "allow": ["#caller@fixture"]}
        self.owner._request("POST", "/register", closed)
        self.assertIs(self.owner.manages("owner@fixture", "#closed@fixture"), True)
        self.assertIs(self.owner.manages("#caller@fixture", "#closed@fixture"), False)
        self.assertIs(self.caller.manages("#caller@fixture", "#closed@fixture"), False)
        with self.assertRaises(Refusal) as hidden:
            self.worker.manages("#worker@fixture", "#closed@fixture")
        self.assertEqual(hidden.exception.status, 404)
        with self.assertRaises(InvalidArgument):
            self.owner.manages("", "#closed@fixture")

    def test_ask_travels_as_the_field_with_no_body(self):
        self.serve(self.worker, lambda m: f"ask={m.ask or ''} body={m.body}")
        self.assertEqual(self.caller.call("#worker@fixture", "", timeout=2, ask="help").message.body, "ask=help body=")
        self.assertEqual(self.caller.call("#worker@fixture", "work", timeout=2).message.body, "ask= body=work")
        with self.assertRaises(Refusal) as refused:
            self.caller.send("#worker@fixture", "text", ask="help")
        self.assertEqual(refused.exception.status, 400)

    def test_expired_request_is_neither_run_nor_acknowledged(self):
        handled = []
        self.caller.send("#worker@fixture", "expired", tag="expired", wait="1ms")
        time.sleep(0.03)
        self.serve(self.worker, lambda m: handled.append(m.body))
        self.caller.send("#worker@fixture", "barrier")
        end = time.monotonic() + 2
        while not handled and time.monotonic() < end:
            time.sleep(0.01)
        self.assertEqual(handled, ["barrier"])
        receipts = []
        while (message := self.caller.consume(wait=0)) is not None:
            receipts.append(message)
        self.assertTrue(receipts)
        self.assertTrue(all(message.tag != "expired" for message in receipts))

    def served_with_log(self, returned, count):
        """Serves count requests on #worker; answers the bodies handled and the lines logged."""
        handled = []
        with self.assertLogs("agent_bus", "ERROR") as logs:
            stop, thread, result = self.serve(self.worker, lambda m: handled.append(m.body) or returned)
            end = time.monotonic() + 3
            while len(handled) < count and time.monotonic() < end:
                time.sleep(0.01)
            stop.set()
            thread.join(3)
            result.result(timeout=1)
        return handled, [line.getMessage() for line in logs.records]

    def test_a_response_that_is_refused_is_logged_and_the_handler_runs_once(self):
        self.owner._request("POST", "/manage", {"name": "#outsider@fixture", "allow": ["#caller@fixture"]})
        outsider = self.bus("#outsider@fixture")
        # The answer goes to the sender, or to the reply-to when there is one: that agent's Allow counts.
        redirected = lambda: self.caller.send("#worker@fixture", "quiet", reply_to={"name": "#outsider@fixture"})
        for what, returned, send in (("answer", "text", lambda: outsider.send("#worker@fixture", "quiet")),
                                     ("done", None, lambda: outsider.send("#worker@fixture", "quiet")), ("answer", "text", redirected)):
            with self.subTest(what, redirected=send is redirected):
                sent = send()
                self.caller.send("#worker@fixture", "next", topic="next", tag=what)
                handled, lines = self.served_with_log(returned, 2)
                self.assertEqual(handled, ["quiet", "next"])
                self.assertEqual(lines, [f"agent-bus could not send the {w} for message {sent}: refused; "
                                         "to allow it, add #worker@fixture to the Allow of #outsider@fixture" for w in ("ack", what)])
                self.assertEqual(self.caller.consume(topic="next", tag=what, wait=1).receipt, "ack")
                last = self.caller.consume(topic="next", tag=what, wait=1)
                self.assertEqual((last.receipt, last.body), (None, "text") if returned else ("done", ""))

    def test_an_ack_that_breaks_is_logged_and_the_handler_runs_once(self):
        for error in (UncertainOutcome("private words"), Refusal(503, "private words", "unavailable"), Refusal(403, "private words", "other"),
                      BusTimeout("private words")):
            with self.subTest(repr(error)):
                sent = self.caller.send("#worker@fixture", "work", topic="broken", tag="t")
                with patch.object(self.worker, "ack", side_effect=error):
                    handled, lines = self.served_with_log("ok", 1)
                self.assertEqual(handled, ["work"])
                self.assertEqual(lines, [f"agent-bus could not send the ack for message {sent}: {type(error).__name__}"])
                self.assertEqual(self.caller.consume(topic="broken", tag="t", wait=1).body, "ok")

    def test_no_prefetch_and_stop_waits_for_taken_poll(self):
        entered, release = threading.Event(), threading.Event()
        original = self.worker._consume
        def delayed(**options):
            result = original(**options)
            if result:
                entered.set()
                self.assertTrue(release.wait(2))
            return result
        self.caller.send("#worker@fixture", "first")
        handled = []
        with patch.object(self.worker, "_consume", delayed):
            stop, thread, result = self.serve(self.worker, lambda m: handled.append(m.body))
            self.assertTrue(entered.wait(1))
            self.caller.send("#worker@fixture", "second")
            stop.set()
            time.sleep(0.08)
            self.assertTrue(thread.is_alive(), "stop dropped a message already taken by the poll")
            release.set()
            thread.join(2)
            result.result(timeout=1)
        self.assertEqual(handled, ["first"])
        self.assertEqual(self.worker.consume(wait=0).body, "second")

    def test_full_workers_do_not_take_extra_work(self):
        entered, release = threading.Event(), threading.Event()
        def handle(message):
            entered.set()
            self.assertTrue(release.wait(2))
            return "done"
        self.serve(self.worker, handle, workers=1)
        self.caller.send("#worker@fixture", "first")
        self.assertTrue(entered.wait(1))
        self.caller.send("#worker@fixture", "queued")
        try:
            time.sleep(0.12)
            self.assertEqual(self.worker.record(self.worker.name).lookup()["queued"], 1,
                             "dispatcher consumed work without a free worker")
        finally:
            release.set()

    def test_wrong_receipt_cannot_complete_call(self):
        original = self.caller._request
        def forged(method, path, body=None, **options):
            result = original(method, path, body, **options)
            if path == "/send" and body.get("to") == self.worker.name:
                self.worker._request("POST", "/send", {"to": self.caller.name, "body": "",
                    "topic": body.get("topic", ""), "tag": body["tag"], "receipt": "done",
                    "re": "ffffffffffffffff"})
            return result
        self.serve(self.worker, lambda message: "real answer")
        with patch.object(self.caller, "_request", forged):
            result = self.caller.call(self.worker.name, "question", timeout=2)
        self.assertIsInstance(result, CallReply)
        self.assertEqual(result.message.body, "real answer")
        # The answer to a call is routed to it by topic and tag, also when it names its request.
        self.assertTrue(result.message.re)

    def test_late_answer_is_never_handler_work(self):
        original = self.caller._request
        def timeout_after_send(method, path, *args, **options):
            result = original(method, path, *args, **options)
            if path == "/send":
                # Establish the request before ending the call. A tiny cold-call
                # budget may expire in identity lookup, before any send exists.
                raise BusTimeout()
            return result
        with patch.object(self.caller, "_request", timeout_after_send):
            with self.assertRaises(BusTimeout):
                self.caller.call(self.worker.name, "timed out", timeout=2, topic="old-call")
        expired = self.worker.consume(wait=1)
        self.assertIsNotNone(expired, "the timed-out call's send was accepted")
        # No filtered poll starts: the send result never reached the pending call.
        bodies = []
        handled = threading.Event()
        def handler(message):
            bodies.append(message.body)
            handled.set()
        self.serve(self.caller, handler)
        self.owner._request("POST", "/send", {"to": self.caller.name, "body": "late answer",
            "re": "ffffffffffffffff", "topic": "old", "tag": "old"})
        self.worker.send(self.caller.name, "route-correlated late answer", topic=expired.topic, tag=expired.tag)
        self.owner.send(self.caller.name, "work")
        self.assertTrue(handled.wait(2))
        self.assertEqual(bodies, ["work"])
        request_id = self.owner.send(self.worker.name, "question", topic="reply-re", tag="one")
        request = self.worker.consume(wait=1)
        request.reply("answer")
        answer = self.owner.consume(topic="reply-re", tag="one", wait=1)
        self.assertEqual(answer.re, request_id)

    def record_answers(self, bus):
        """Every response this Bus sends, as (to, re): a POST /send that carries `re`."""
        answered = []
        original = bus._request
        def recording(method, path, *args, **options):
            if method == "POST" and path == "/send" and args and isinstance(args[0], dict) and "re" in args[0]:
                answered.append((args[0]["to"], args[0]["re"]))
            return original(method, path, *args, **options)
        patcher = patch.object(bus, "_request", recording)
        patcher.start()
        self.addCleanup(patcher.stop)
        return answered

    def deferred_answer(self, body, tag):
        """A plain send with a long envelope wait, answered by the worker: the answer carries `re`."""
        sent = self.caller.send(self.worker.name, "long question " + tag, wait=60, topic="long", tag=tag)
        request = self.worker.consume(topic="long", tag=tag, wait=1)
        self.assertEqual(request.id, sent)
        request.reply(body)
        return sent

    def settled_by_work(self, handled):
        """Work sent after the answers is handled only once the dispatcher has read past them."""
        self.owner.send(self.caller.name, "work")
        end = time.monotonic() + 2
        while "work" not in handled and time.monotonic() < end:
            time.sleep(0.01)
        self.assertEqual(handled, ["work"], "the request handler gets the work and nothing else")

    def test_on_reply_gets_an_unclaimed_answer_exactly_once_and_answers_nothing(self):
        replies, handled = [], []
        answered = self.record_answers(self.caller)
        self.serve(self.caller, lambda m: handled.append(m.body), on_reply=replies.append)
        sent = self.deferred_answer("deferred answer", "one")
        self.settled_by_work(handled)
        time.sleep(0.1)
        self.assertEqual([(m.body, m.re) for m in replies], [("deferred answer", sent)])
        # The same as a dropped answer: no ack, reply or done goes out for it, and it is not marked answered.
        self.assertEqual([a for a in answered if a[0] == self.worker.name], [])
        self.assertNotIn(replies[0].id, [re for _, re in answered])
        self.assertFalse(replies[0]._completion.terminal)

    def test_without_on_reply_an_answer_is_dropped_as_before(self):
        handled = []
        answered = self.record_answers(self.caller)
        self.serve(self.caller, lambda m: handled.append(m.body))
        self.deferred_answer("dropped answer", "two")
        self.settled_by_work(handled)
        self.assertEqual([a for a in answered if a[0] == self.worker.name], [], "nothing is answered for a dropped answer")
        self.assertEqual(len(answered), 2, "only the work is acknowledged and done")

    def test_a_pending_call_claims_its_own_answer_and_on_reply_sees_none(self):
        replies = []
        self.serve(self.worker, lambda m: "pong")
        self.serve(self.caller, lambda m: None, on_reply=replies.append)
        try:
            answer = self.caller.call(self.worker.name, "ping", timeout=2)
        except BusTimeout:
            answer = None
        self.assertEqual(getattr(getattr(answer, "message", None), "body", None), "pong")
        self.assertEqual(replies, [])

    def test_a_late_answer_to_a_timed_out_call_never_reaches_on_reply(self):
        original = self.caller._request
        def timeout_after_send(method, path, *args, **options):
            result = original(method, path, *args, **options)
            if path == "/send":
                raise BusTimeout()
            return result
        with patch.object(self.caller, "_request", timeout_after_send):
            with self.assertRaises(BusTimeout):
                self.caller.call(self.worker.name, "timed out", timeout=2, topic="old-call")
        expired = self.worker.consume(topic="old-call", wait=1)
        replies, handled = [], []
        self.serve(self.caller, lambda m: handled.append(m.body), on_reply=replies.append)
        expired.reply("late answer")
        sent = self.deferred_answer("marker", "three")
        self.settled_by_work(handled)
        time.sleep(0.1)
        self.assertEqual([(m.body, m.re) for m in replies], [("marker", sent)], "the late call answer is not a deferred answer")

    def test_call_refuses_a_wait_option(self):
        sends = []
        original = self.caller._request
        def recording(method, path, *args, **options):
            if path == "/send":
                sends.append(path)
            return original(method, path, *args, **options)
        with patch.object(self.caller, "_request", recording):
            try:
                self.caller.call(self.worker.name, "x", timeout=1, wait=30)
                refused = None
            except Exception as exc:  # any other outcome must fail on the assertion, not error out
                refused = exc
        self.assertIsInstance(refused, InvalidArgument)
        self.assertIn("timeout is the wait", str(refused))
        self.assertEqual(sends, [], "nothing was sent")
        with self.assertRaises(InvalidArgument):
            self.caller.serve(lambda m: None, on_reply="not callable")

    def test_expired_lease_does_not_release_new_hold(self):
        locks = self.worker.locks
        old = locks.acquire("reused", ttl=0.04)
        time.sleep(0.08)
        newer = locks.acquire("reused", ttl=1)
        with self.assertRaises(InvalidArgument):
            old.release()
        self.assertIn("reused", locks.holders())
        newer.release()

    def test_unix_identity_override_and_fork_guard(self):
        local = Bus("owner@fixture", addr=self.unix, token="")
        agent = Bus("#worker@fixture", addr=self.unix, token=self.info["tokens"]["#worker@fixture"])
        self.buses.extend((local, agent))
        self.assertEqual(local.name, "owner@fixture")
        self.assertEqual(agent.name, "#worker@fixture")
        read, write = os.pipe()
        self.worker._identity_lock.acquire()
        child = os.fork()
        if child == 0:
            os.close(read)
            try:
                self.worker.status()
            except BusError:
                os.write(write, b"guarded")
            os._exit(0)
        os.close(write)
        try:
            ready, _, _ = select.select([read], [], [], 1)
            if not ready:
                os.kill(child, 9)
            self.assertTrue(ready, "fork guard reached an inherited held mutex")
            self.assertEqual(os.read(read, 20), b"guarded")
        finally:
            self.worker._identity_lock.release()
            os.waitpid(child, 0)
            os.close(read)


class TransportChecks(unittest.TestCase):
    def test_sn1_lookup_refusal_is_a_mismatch_and_a_daemon_failure_is_not(self):
        for code, mismatch in [(404, True), (403, True), (500, False), (503, False)]:
            class Handler(http.server.BaseHTTPRequestHandler):
                def log_message(self, *_): pass
                def do_GET(self):
                    status, body = 200, b'{"you":"#w@x","realm":"x"}'
                    if self.path == '/identity':
                        body = b'{"protocol":1,"protocol_min":1}'
                    elif self.path.startswith('/lookup?'):
                        status, body = code, b'{"error":"cause"}'
                    self.send_response(status); self.send_header("Content-Length", str(len(body))); self.end_headers(); self.wfile.write(body)
            server = http.server.ThreadingHTTPServer(('127.0.0.1', 0), Handler)
            thread = threading.Thread(target=server.serve_forever, kwargs={"poll_interval": 0.01}, daemon=True)
            thread.start()
            bus = Bus("#w", addr='http://127.0.0.1:' + str(server.server_port), token='fixture', timeout=2)
            try:
                with self.subTest(code=code):
                    try:
                        bus.status()
                        caught = None
                    except Exception as e:
                        caught = e
                    self.assertEqual(isinstance(caught, IdentityMismatch), mismatch, f"lookup {code}: {caught!r}")
                    if not mismatch:
                        self.assertIsInstance(caught, Refusal)
                        self.assertEqual(caught.status, code)
            finally:
                bus.close(); server.shutdown(); server.server_close(); thread.join(2)

    def test_streamed_response_has_absolute_deadline(self):
        class Handler(http.server.BaseHTTPRequestHandler):
            def log_message(self, *_): pass
            def do_GET(self):
                if self.path == '/identity':
                    self.send_response(200); self.end_headers(); self.wfile.write(b'{"protocol":1,"protocol_min":1}'); return
                payload = b'{"you":"#worker@fixture"}'
                self.send_response(200); self.send_header("Content-Length", str(len(payload))); self.end_headers()
                for byte in payload:
                    self.wfile.write(bytes([byte])); self.wfile.flush()
                    time.sleep(0.015)
        server = self.server(Handler)
        bus = Bus("#worker@fixture", addr=f"http://127.0.0.1:{server.server_port}", token="dummy", timeout=0.08)
        self.addCleanup(bus.close)
        started = time.monotonic()
        with self.assertRaises(BusTimeout):
            bus.status()
        self.assertLess(time.monotonic() - started, 0.25)

    def server(self, handler, tls=None):
        class QuietServer(http.server.ThreadingHTTPServer):
            def handle_error(self, request, client_address):
                pass  # deliberately rejected TLS and hung-up connections are asserted by the caller
        server = QuietServer(("127.0.0.1", 0), handler)
        if tls:
            server.socket = tls.wrap_socket(server.socket, server_side=True)
        thread = threading.Thread(target=server.serve_forever, daemon=True)
        thread.start()
        self.addCleanup(server.server_close)
        self.addCleanup(server.shutdown)
        return server

    def test_may_send_refuses_an_answer_that_is_not_for_the_asked_name(self):
        answers = [b'{"may_send":true}', b'{"may_send":true,"who":"#other@fixture"}', b'{"who":"#worker@fixture"}',
                   b'{"may_send":"yes","who":"#worker@fixture"}', b'not json']
        class Handler(http.server.BaseHTTPRequestHandler):
            def log_message(self, *_): pass
            def do_GET(self):
                if self.path == '/identity':
                    self.send_response(200); self.end_headers(); self.wfile.write(b'{"protocol":1,"protocol_min":1}'); return
                payload = b'{"you":"#worker@fixture"}' if self.path in ("/identity", "/status") else answers.pop(0)
                self.send_response(200); self.send_header("Content-Length", str(len(payload))); self.end_headers()
                self.wfile.write(payload)
        server = self.server(Handler)
        bus = Bus("#worker@fixture", addr=f"http://127.0.0.1:{server.server_port}", token="dummy", timeout=1)
        self.addCleanup(bus.close)
        for _ in range(4):
            with self.assertRaises(UnexpectedAnswer) as raised:
                bus.may_send("#worker@fixture", "#t@fixture")
            self.assertNotIsInstance(raised.exception, Refusal)
        with self.assertRaises(BusError):  # not JSON at all: a transport failure
            bus.may_send("#worker@fixture", "#t@fixture")

    def test_uncertain_send_is_not_replayed(self):
        posts = []
        class Handler(http.server.BaseHTTPRequestHandler):
            def log_message(self, *_): pass
            def do_GET(self):
                if self.path == '/identity':
                    self.send_response(200); self.end_headers(); self.wfile.write(b'{"protocol":1,"protocol_min":1}'); return
                payload = b'{"you":"#worker@fixture"}'
                self.send_response(200); self.send_header("Content-Length", str(len(payload))); self.end_headers()
                self.wfile.write(payload)
            def do_POST(self):
                posts.append(self.rfile.read(int(self.headers["Content-Length"])))
                self.connection.shutdown(socket.SHUT_RDWR)
                self.connection.close()
        server = self.server(Handler)
        bus = Bus("#worker@fixture", addr=f"http://127.0.0.1:{server.server_port}", token="dummy")
        self.addCleanup(bus.close)
        with self.assertRaises(UncertainOutcome):
            bus.send("#other@fixture", "once")
        self.assertEqual(len(posts), 1)

    def holding_daemon(self, you, reads, closed):
        """A daemon whose /consume holds for its requested wait, or until the client closes the read."""
        class Handler(http.server.BaseHTTPRequestHandler):
            def log_message(self, *_): pass
            def answer(self, payload):
                self.send_response(200); self.send_header("Content-Length", str(len(payload))); self.end_headers()
                self.wfile.write(payload)
            def do_GET(self):
                if self.path == '/identity':
                    self.answer(b'{"protocol":1,"protocol_min":1}'); return
                if self.path == '/status':
                    self.answer(b'{"you":"%s"}' % you.encode()); return
                wait = float(parse_qs(urlsplit(self.path).query)["wait"][0].removesuffix("s"))
                reads.append(wait)
                ready, _, _ = select.select([self.connection], [], [], wait)
                if ready and not self.connection.recv(1):
                    closed.set()
                    return
                self.send_response(204); self.end_headers()
            def do_POST(self):
                self.rfile.read(int(self.headers["Content-Length"]))
                self.answer(b'{"message_id":"m1"}')
        server = self.server(Handler)
        return f"http://127.0.0.1:{server.server_port}"

    def test_stopping_cancels_the_waiting_serving_read_which_takes_nothing(self):
        reads, closed, handled = [], threading.Event(), []
        bus = Bus("#worker@fixture", addr=self.holding_daemon("#worker@fixture", reads, closed), token="dummy", timeout=1)
        self.addCleanup(bus.close)
        stop = threading.Event()
        done = threading.Event()
        thread = threading.Thread(target=lambda: (bus.serve(handled.append, stop=stop, drain_timeout=1), done.set()), daemon=True)
        thread.start()
        end = time.monotonic() + 2
        while not reads and time.monotonic() < end:
            time.sleep(0.005)
        stop.set()
        self.assertTrue(done.wait(0.5), "serve did not stop at once: its read was not cancelled")
        self.assertTrue(closed.wait(0.5), "the waiting serving read was not cancelled")
        self.assertEqual(reads, [25.0], "serve holds one long read")
        self.assertEqual(handled, [])

    def test_a_pending_call_holds_one_long_read_instead_of_polling(self):
        reads = []
        bus = Bus("#caller@fixture", addr=self.holding_daemon("#caller@fixture", reads, threading.Event()), token="dummy", timeout=1)
        self.addCleanup(bus.close)
        started = time.monotonic()
        with self.assertRaises(BusTimeout):
            bus.call("#worker@fixture", "x", timeout=1.5)
        self.assertGreaterEqual(time.monotonic() - started, 1.4)
        self.assertEqual(len(reads), 1, f"the call polled: {len(reads)} reads")
        self.assertGreater(reads[0], 1.2)

    def test_tls_pin_checked_before_credentials(self):
        scratch = tempfile.TemporaryDirectory(dir=ROOT / "tmp")
        self.addCleanup(scratch.cleanup)
        key, cert = Path(scratch.name) / "key.pem", Path(scratch.name) / "cert.pem"
        subprocess.run(["openssl", "req", "-x509", "-newkey", "rsa:2048", "-nodes", "-days", "1",
            "-subj", "/CN=localhost", "-keyout", str(key), "-out", str(cert)],
            check=True, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
        context = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
        context.load_cert_chain(cert, key)
        requests = []
        class Handler(http.server.BaseHTTPRequestHandler):
            def log_message(self, *_): pass
            def do_GET(self):
                if self.path == '/identity':
                    self.send_response(200); self.end_headers(); self.wfile.write(b'{"protocol":1,"protocol_min":1}'); return
                requests.append(self.headers.get("X-Agent-Bus-Token"))
                payload = b'{"you":"#worker@fixture"}'
                self.send_response(200); self.send_header("Content-Length", str(len(payload))); self.end_headers()
                self.wfile.write(payload)
        server = self.server(Handler, context)
        address = f"https://127.0.0.1:{server.server_port}"
        wrong = Bus("#worker@fixture", addr=address, token="dummy-sensitive", fingerprint="0" * 64)
        self.addCleanup(wrong.close)
        with self.assertRaises(BusError):
            wrong.status()
        self.assertEqual(requests, [], "pin mismatch transmitted an HTTP credential")
        pin = hashlib.sha256(ssl.PEM_cert_to_DER_cert(cert.read_text())).hexdigest()
        right = Bus("#worker@fixture", addr=address, token="dummy-sensitive", fingerprint="sha256:" + pin)
        self.addCleanup(right.close)
        self.assertEqual(right.name, "#worker@fixture")
        self.assertEqual(requests, ["dummy-sensitive"])


class TokenBus(unittest.TestCase):
    def setUp(self):
        self.asked = asked = []

        class Handler(http.server.BaseHTTPRequestHandler):
            def do_GET(self):
                asked.append(self.path)
                body = b'{"protocol":1,"protocol_min":1}' if self.path == "/identity" else b'{"you":"#me"}'
                self.send_response(200)
                self.send_header("Content-Length", str(len(body)))
                self.end_headers()
                self.wfile.write(body)

            def log_message(self, *args):
                pass

        server = http.server.ThreadingHTTPServer(("127.0.0.1", 0), Handler)
        threading.Thread(target=server.serve_forever, daemon=True).start()
        self.addCleanup(server.server_close)
        self.addCleanup(server.shutdown)
        self.other = f"http://127.0.0.1:{server.server_port}"

    def environment(self, token):
        digest = hashlib.sha256(b"session-token").hexdigest()
        return patch.dict(os.environ, {"AGENT_BUS_ADDR": self.other, "AGENT_BUS_TOKEN": token, "AGENT_BUS_NAME": "",
                                       "AGENT_BUS_TOKEN_BUS": digest + " /run/session.sock"})

    def test_a_sessions_token_is_not_sent_to_another_bus(self):
        with self.environment("session-token"):
            for given in ({}, {"addr": self.other, "token": "session-token"}):
                with self.assertRaises(InvalidArgument) as refused:
                    Bus(**given).status()
                self.assertIn("/run/session.sock", str(refused.exception))
                self.assertIn(self.other, str(refused.exception))
                self.assertNotIn("session-token", str(refused.exception))
        self.assertEqual(self.asked, [])

    def test_another_buss_own_token_is_sent(self):
        with self.environment("other-token"):
            self.assertEqual(Bus().status()["you"], "#me")


if __name__ == "__main__":
    unittest.main()
