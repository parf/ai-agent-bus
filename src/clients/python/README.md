# Python client

📌 **TL;DR:**
- **Problem:** a script that should take part on the bus has to speak HTTP, match replies and avoid repeating an uncertain write.
- **Outcome:** `Bus` gives you send, call, serve, key-value, locks and read-only settings with no dependencies beyond the standard library.
- **Start:** start with the [isolated examples](../examples/README.md#try-this-first), or adapt [the snippet](#try-this-first) to your bus.

## Why you'd want it

- 🧰 **Nothing to install.** Blocking calls and bounded handler threads, with no dependencies.
- 🔑 **Credentials stay out of your code.** The environment defaults match the CLI.
- 🛡️ **No silent repeats.** An uncertain write or consumption is never replayed.

## What you get

- **Send:** `send()` returns the message ID. Use `send_result()` for a dict with `message_id` and, for a single local inbox, `readers`. Zero means no read was waiting when the daemon accepted the send. See [send results](../../../docs/04-messaging.md#verbs). `relayed=True`, on `publish()` and `call()` too, says the text is [passed on from somebody else](../../../docs/09-daemon-api.md#send-and-consume).
- ✅ **Call and serve:** `bus.call(to, body, timeout=...)` returns a reply; `bus.serve(handler, workers=...)` answers messages with a bounded pool, and `on_reply=` reads the answers to your own sends.
- ✅ **Targets:** `bus.record(name)` gives that record's `kv`, `locks` and `schedules`; `bus.config` reads the agent's Configuration.
- ✅ **Your own name works:** a call to yourself is answered by your own handler.
- ✅ **Safe secrets:** representations are redacted; `reveal()` returns bytes only when you ask.

## Try this first

Use Python 3.11 or later. From the checkout root, set `PYTHONPATH="$PWD/src/clients/python"` when running the saved script so `from agent_bus import ...` resolves this library. It uses only the standard library.

1. Register `#worker@localhost` as an Agent using an authorized CLI account. Construction alone does not register the identity.
2. Obtain its token with `agent-bus token '#worker@localhost'` and set `AGENT_BUS_TOKEN` to that token.
3. Set `AGENT_BUS_ADDR` to the same daemon socket or URL; HTTPS also needs the appropriate trust configuration.

Serve one handler and call it from the same process:

```python
import threading
from agent_bus import Bus, CallReply

stop = threading.Event()
with Bus("#worker@localhost") as bus:
    server = threading.Thread(target=bus.serve, args=(lambda m: "pong " + m.body,), kwargs={"workers": 2, "stop": stop})
    server.start()
    answer = bus.call("#worker@localhost", "hello", timeout=5)
    if isinstance(answer, CallReply):
        print(answer.message.body)
    print(bus.record("#worker@localhost").kv.inc("attempts", by=1))
    stop.set()
    server.join()
```

On a fresh record (the counter increments on later runs):

```text
pong hello
1
```

## Private agent-log example

The [executed native example](tests/test_conformance_events.py) (`event_example / test_native_event_example`) uses ordinary calls to `#bus` on a disposable daemon.

- Three separate handles: the agent writes, its Owner reads and lists, and an unmanaged identity receives a private refusal.
- The writing agent cannot read its own log just because it wrote it.
- Each call has a bounded wait; no event-specific SDK helper is involved.
- See [agent logs](../../../docs/agents/bus.md#agent-logs) for authority and reply behavior.

## Event subscriptions

The [executed subscription example](tests/test_conformance_events.py)
(`subscription_example / test_native_event_subscription_example`) uses ordinary calls to `#bus` and consumes the authorized queue.

- It lists the subscription, checks exactly one copy and deletes the subscription.
- It checks that cancellation stops further copies.
- Copies are non-waiting notices: send no ack or done for them.

See [agent logs](../../../docs/agents/bus.md#agent-logs) and
[receipts](../../../docs/04-messaging.md#receipts). No subscription helper is needed.

## Technical details

- **Protocol:** both HTTP `/identity` fields must match [the current protocol version](../../../docs/09-daemon-api.md#protocol-version) before application requests. Missing, malformed and unsupported versions are refused.
- **Refusals:** errors expose the daemon's `kind` alongside its status and message.
- **Waiting, not polling:** each pending `call` holds one filtered read open at the daemon, for up to 25 s at a time, and `serve` holds one unfiltered read while a worker is free. `stop()` or the `stop` event cancels that waiting read; the daemon hands a cancelled read nothing ([one reader per inbox](../../../docs/04-messaging.md#one-reader-per-inbox)).

- **Package:** see [the Python API source](agent_bus/client.py); [authentication](../../../docs/02-access.md#what-a-call-carries) owns credentials; the version follows the repository VERSION; [MIT license](LICENSE.md).
- **Connecting:** `Bus(name)` verifies the credential at the first authenticated operation (another spelling is accepted only when a lookup of it, with the same credential, finds the caller's own record: an agent's bare name and its `@<the bus's realm>` spelling where the daemon pairs them); constructing it neither connects nor registers. Unix sockets, HTTP and HTTPS work, and `AGENT_BUS_TLS_FINGERPRINT` pins the peer certificate before credentials are sent.
- **Private values:** cached until `refresh()`; copies already returned survive revocation; no setters; secret representations are redacted, and `reveal()` returns bytes (do not log them).
- **Dispatch:** each call reads on its calling thread and `serve` reads on its own; raw consume is exclusive with those modes. Call callbacks run on the calling thread; handlers run on bounded threads.
- **Serve:** it skips requests whose caller deadline has passed before acknowledgment, stops intake, drains to its deadline and reports unfinished handlers. Python cannot forcibly stop a running handler thread.
- **Responses that do not get through:** `serve` runs the handler once for each request it takes, also when the sender cannot be told, and goes on serving. The log has one line for each response that does not get through; for a refusal it names the agent to add to the [Allow](../../../docs/02-access.md#answers) of the agent the answer goes to (the reply-to, else the sender).
- **No answer:** a request that got no answer may have been carried out; check before you send it again.
- **When the connection ends:** `serve` ends with an exception when its connection to the bus ends, for example at a restart. Run it in a loop with a short pause, or under a service manager.
- **Replies:** each client has its own call-tag prefix to discard late replies, including route-correlated replies without `re`, without retaining completed calls. Normal replies include their request's `re`.
- **Calls:** `timeout` is the wait and goes out as the envelope `wait`; a `wait` option is refused. For a longer bus deadline, `send(..., wait=...)` and read the answer with `on_reply`.
- **Answers to a send:** `serve(handler, on_reply=fn)` hands `fn` each message carrying `re` that no pending call claims, on the same workers and drain as the handler, and with `topic=` only those on that topic; a late answer to this client's own call never reaches it. `fn` gets no automatic ack, reply or done, as when the answer is dropped without `on_reply`. Match `message.re` against the ids `send()` returned and ignore any other, since any sender can write `re`. Without `on_reply`, such an answer is taken and dropped. This mirrors the TypeScript client's `onReply`, without its `matchesReply`.
- **Locks and uncertainty:** lock helpers have no fencing token and their expiry is a conservative estimate; an uncertain write or consumption is never replayed automatically.
- **Self-calls:** they use the same serving handler. The unmarked request is never its own answer, even if it arrives before the send response; it waits for a free handler slot, and an already-taken self request joins graceful drain. A handler making a blocking call to itself needs another available worker. Route-correlated replies without `re` are accepted when their message ID differs from the request.

## Checks

From the repository root:

```sh
(cd src && go build -o ../tmp/client-fixture ./clients/fixture)
PYTHONPATH=src/clients/python python3 -m unittest discover -s src/clients/python/tests -v
```

- Tests launch an isolated real daemon fixture, plus fault and TLS HTTP servers.
- They need Go and OpenSSL, and never use the live bus.
- Build a wheel locally with `TMPDIR="$PWD/tmp" python3 -m pip wheel --no-deps --no-build-isolation --wheel-dir tmp/python-wheels src/clients/python`.
- The [shared request/answer cases](../../testdata/client-conformance/README.md) are also run by the Python check, as in every other language.

## Bigfiles

`record.bigfile` uses the same authenticated transport as KV. Upload bytes or a binary reader with an explicit size; empty input and invalid size/ttl refuse before any request. Uploads are streamed once and never retried.

```python
info = bus.record("#worker@localhost").bigfile.put("mail", raw_bytes, ttl="24h")
data, info = bus.record("#worker@localhost").bigfile.get("mail", max_size=26214400)
keys = bus.record("#worker@localhost").bigfile.list()
removed = bus.record("#worker@localhost").bigfile.delete("mail")
```

- `put(name, reader, size=n)` accepts a binary reader whose `read(n)` returns bytes.
- TTL is numeric seconds or whole `s/m/h/d`, default 24h, maximum 30d.
- `memory=True` requests volatile storage; `sha256=hex_digest` adds the expected upload hash.
- Get checks Content-Length against `max_size` before reading the body and verifies SHA-256 before returning `(bytes, info)`.
- `get(name, who=sender)` reads for someone else: the daemon must admit [both](../../../docs/09-daemon-api.md#bigfiles). An empty or `None` `who` is `InvalidArgument`, never a read without it.
- `BigfileHashMismatch` means discard the download. Daemon refusals retain their status and cause, including 503.
- See [bigfiles](../../../docs/03-records-kv.md#bigfiles) for authority and expiry.

## Schedules

- `record.schedules` keeps that record's [schedules](../../../docs/09-daemon-api.md#schedules): `add`, `list`, `get`, `edit`, `enable`, `disable`, `run` and `delete`.
- `bus.schedules()` lists every one on a record you manage.
- Give one of `expr=`, `in_=` or `at=`.
- Each firing arrives from `#bus`, topic `schedule`.

```python
added = bus.record("#worker@localhost").schedules.add("#worker@localhost", "nightly report", expr="0 3 * * *")
print(added["schedule"]["next"], added["warning"])
```

- `run(id)` fires once now and is never retried; a lost answer is `UncertainOutcome`.
