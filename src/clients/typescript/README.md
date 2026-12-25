# TypeScript client

📌 **TL;DR:**
- **Problem:** an async service that should take part on the bus has to handle HTTP, call correlation and uncertain writes itself.
- **Outcome:** `Bus` gives you send, call, serve, key-value, locks and read-only settings with bounded async handlers.
- **Start:** start with the [isolated examples](../examples/README.md#try-this-first), or adapt [the snippet](#try-this-first) to your bus.

## Why you'd want it

- ⚡ **Async and typed.** Promises for every call, with type declarations in the package.
- 🔑 **Credentials stay out of your code.** Addresses, tokens and certificate pins default from the same `AGENT_BUS_*` variables as the CLI.
- 🛡️ **No silent repeats.** An uncertain write or consumption is never retried.

## What you get

- **Send:** `send()` returns the message ID. Use `sendResult()` for `{message_id, readers?}`. A count of zero means no read was waiting when the daemon accepted the send. See [send results](../../../docs/04-messaging.md#verbs).
- ✅ **Call and serve:** `call()` returns `answer`, `done` or `timeout` (with `acked`); `serve(handler, { workers })` answers with a bounded pool.
- ✅ **Targets:** `bus.record(name)` selects a record and exposes `kv`, `locks` and `schedules`.
- ✅ **Your own name works:** a call to yourself is answered by your own handler.
- ✅ **Safe secrets:** secret wrappers redact string, JSON and inspect output.

## Try this first

Use Node 22+ or Bun 1.3+.

- **Checkout example:** install this directory's dependencies with `bun install --frozen-lockfile`, save the snippet as a `.ts` file here, replace its package import with `./src/index.ts`, and run it with Bun.
- **Application package:** install `ai-agent-bus-sdk` from npm, or the [local package build](#build-and-checks) from its `dist/` directory.

1. Register `#worker@localhost` as an Agent using an authorized CLI account. Construction alone does not register the identity.
2. Obtain its token with `agent-bus token '#worker@localhost'` and set `AGENT_BUS_TOKEN` to that token.
3. Set `AGENT_BUS_ADDR` to the same daemon socket or URL; HTTPS also needs the appropriate trust configuration.

Serve one handler and call it from the same process:

```ts
import { Bus } from 'ai-agent-bus-sdk';

const bus = Bus.connect({ expectName: '#worker@localhost' });
const server = bus.serve(async message => `pong ${message.body}`, { workers: 2 });
const outcome = await bus.call('#worker@localhost', 'hello', { timeout: 5000 });
if (outcome.kind === 'answer') console.log(outcome.message.body);
console.log(await bus.record('#worker@localhost').kv.increment('attempts'));
bus.stop();
await server;
await bus.close();
```

On a fresh record (the counter increments on later runs):

```text
pong hello
1n
```

## Private agent-log example

The [executed native example](tests/client.test.ts) (`exampleEventLog / native event example`) uses ordinary calls to `#bus` on a disposable daemon.

- Three separate handles: the agent writes, its Owner reads and lists, and an unmanaged identity receives a private refusal.
- The writing agent cannot read its own log just because it wrote it.
- Each call has a bounded wait; no event-specific SDK helper is involved.
- See [agent logs](../../../docs/agents/bus.md#agent-logs) for authority and reply behavior.

## Event subscriptions

The [executed subscription example](tests/client.test.ts)
(`exampleEventSubscription / native event subscription example`) uses ordinary calls to `#bus` and consumes the authorized queue.

- It lists the subscription, checks exactly one copy and deletes the subscription.
- It checks that cancellation stops further copies.
- Copies are non-waiting notices: send no ack or done for them.

See [agent logs](../../../docs/agents/bus.md#agent-logs) and
[receipts](../../../docs/04-messaging.md#receipts). No subscription helper is needed.

## Technical details

- **Protocol:** both HTTP `/identity` fields must match [the current protocol version](../../../docs/09-daemon-api.md#protocol-version) before application requests. Missing, malformed and unsupported versions are refused.
- **Refusals:** errors expose the daemon's `kind` alongside its status and message.
- **Waiting, not polling:** each pending `call` holds one filtered read open at the daemon, for up to 25 s at a time, and `serve` holds one unfiltered read while a worker is free. `stop()` cancels that waiting read; the daemon hands a cancelled read nothing ([one reader per inbox](../../../docs/04-messaging.md#one-reader-per-inbox)).

- **Runtime:** an ESM client for Node 22+ and Bun 1.3+. All network I/O uses Node's built-in HTTP and HTTPS interfaces, including Unix sockets. Browsers are unsupported.
- **Connecting:** `Bus.connect()` does no I/O. The first authenticated operation verifies `/status.you` against `expectName` when supplied (another spelling is accepted only when a lookup of it, with the same credential, finds the caller's own record: an agent's bare name and its `@<the bus's realm>` spelling where the daemon pairs them), and `record(name)` selects a target, never a different caller.
- **TLS:** an HTTPS pin is the SHA256 of the actual peer certificate, checked before any HTTP credential is sent. Without a pin, HTTPS uses normal certificate validation.
- **Calls:** cancellation throws `AbortError`, and empty text is an answer. Calls use one demand-driven reader with unique tags and filtered reply polls, even when handlers fill worker capacity. Raw `consume()` refuses while calls or serving are active.
- **Uncertainty:** at-most-once consumes and uncertain writes are never retried. A network failure after a destructive request leaves raises `UncertainOutcome`, distinct from the daemon's `BusError(status)`.
- **Serve:** it skips a request whose caller deadline is already past before the ack (the Go zero timestamp means no deadline) and sends the ack before handling. A string return replies, `null` sends done, and a throw logs only the message ID and error type and sends no terminal response. A manual reply or done prevents an automatic duplicate.
- **Responses that do not get through:** `serve` runs the handler once for each request it takes, also when the sender cannot be told, and goes on serving. The log has one line for each response that does not get through; for a refusal it names the agent to add to the [Allow](../../../docs/02-access.md#answers) of the agent the answer goes to (the reply-to, else the sender). With `onError`, that text is its third argument.
- **No answer:** a request that got no answer may have been carried out; check before you send it again.
- **When the connection ends:** the promise of `serve` rejects when its connection to the bus ends, for example at a restart. Run it in a loop with a short pause, or under a service manager.
- **Stop:** `stop()` ends intake and `serve()` drains to `drainTimeout` (milliseconds), raising `DrainTimeout` for unfinished work. JavaScript cannot forcibly stop a handler, so its promise may continue after the drain. `close()` closes connections and refuses all later operations; it does not unregister the record.
- **Private values:** config and secrets are uncached async methods. `reveal()` explicitly returns a copy of the bytes, and bearer credentials are also omitted from client JSON and diagnostic inspection. A caller can log revealed bytes, so redaction is not a security boundary.
- **Messages:** received envelopes, roles and nested metadata are frozen. Late answers carrying `re` or this Bus's private call-tag prefix do not become handler requests.
- **Asks-only read:** `consume({ asks: 'only' })` takes only a message that carries an ask, leaves ordinary messages queued, and may wait beside the unfiltered reader of the same inbox; an agent uses it to answer `status` before it is ready.
- **Answers to a send:** `serve(handler, { onReply })` opts into unmatched non-receipt `re` messages, with `topic` only those on that topic; a late answer to this client's own call never reaches it. Its callback shares worker and drain limits and sends no automatic ack or answer, and it should match `re` against the IDs `send` returned, since any sender can write `re`.
- **TypeScript-only options:** `matchesReply(message)` also selects non-`re` answers by an application's stored correlation, and false leaves ordinary request handling unchanged. Classification runs within the serving worker budget, a slow classifier does not block pending call answers, and a thrown one is reported through `onError`. These options are covered by the [MIT license](LICENSE.md#mit-license) like the rest of the client.
- **Key-value:** `record.kv` has typed string, int and JSON operations. Int64 reads return `bigint`, including values beyond the safe integer range. Static JSON operations are sent atomically, and the modes are set, add and replace. A 404 `KVNotFound` can mean a missing value or an unseen record.
- **Locks:** `record.locks` exposes acquire, tryAcquire, extend, release, forceRelease and holders. There is no fencing token, so a stale same-caller release can release a newer acquisition, and cancelling a waiting acquire may race a grant; check holders or let its TTL expire.
- **Self-calls:** they use the same serving handler and return its answer, never the unmarked request. Already-taken self requests wait for free worker capacity and join graceful drain, including an early send response and alternate reply inboxes. A handler awaiting a call to itself needs another free worker. Route-correlated answers without `re` are accepted when their message ID differs from the request.

## Build and checks

- Build an installable local package with `node build.mjs` (Bun and TypeScript are build dependencies). `dist/package.json` takes its version from the repository's canonical VERSION; the source package's private 0.0.0 is not a release version.
- The bundle includes lossless-json under its supplied license, so runtime users need no separate dependency. The package includes ESM and TypeScript declarations.
- Tests: build `src/clients/fixture` first, then run `tests/check.sh`. It runs strict TypeScript checks, Bun's real-daemon and network suite, builds the package and runs a Node HTTP, Unix and HTTPS integration smoke.
- `AB_CLIENT_FIXTURE` selects the isolated fixture, and `AB_TYPESCRIPT_CLIENT_PATH` selects scratch sources for mutation runs.
- The [shared protocol examples](../../testdata/client-conformance/README.md) run in the native TypeScript adapter as well. `AB_CLIENT_CONFORMANCE_CASES` selects another case directory; the default is `src/testdata/client-conformance` in this checkout.

## Schedules

- `record.schedules` keeps that record's [schedules](../../../docs/09-daemon-api.md#schedules): `add`, `list`, `get`, `edit`, `enable`, `disable`, `run` and `delete`.
- `bus.schedules()` lists every one on a record you manage.
- A spec gives one of `expr`, `in` or `at`.
- Each firing arrives from `#bus`, topic `schedule`; `run` is never retried.

```ts
const { schedule, warning } = await bus.record('#worker@localhost').schedules.add({ expr: '0 3 * * *', target: '#worker@localhost', body: 'nightly report' });
console.log(schedule.next, warning);
```

## Bigfiles

`record.bigfile` uses the same authenticated transport as KV. Upload a `Uint8Array`, or an `AsyncIterable<Uint8Array>` with an explicit `size`. Empty input and invalid size/ttl refuse before any request; an upload is streamed once and never retried.

```ts
const big = bus.record('#worker@localhost').bigfile;
const info = await big.put('mail', bytes, { ttl: '24h' });
const { data, info: downloaded } = await big.get('mail');
const keys = await big.list();
const removed = await big.delete('mail');
```

- TTL accepts whole `s/m/h/d`; numeric values are milliseconds, as elsewhere in this client. It defaults to 24h, at most 30d.
- Options `memory` and `sha256` request volatile storage and an expected upload hash.
- Get returns verified bytes and metadata; `BigfileHashMismatch` means discard the download.
- `get(name, { who: sender })` reads for someone else: the daemon must admit [both](../../../docs/09-daemon-api.md#bigfiles). An empty or undefined `who` is a `TypeError`, never a read without it.
- Daemon refusals retain their status and cause, including 503.
- See [bigfiles](../../../docs/03-records-kv.md#bigfiles) for authority and expiry.
