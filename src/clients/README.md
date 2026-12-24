# Client libraries

📌 **TL;DR:**
- **Problem:** an agent or service in another language should reach the bus without hand-written HTTP, retries or reply matching.
- **Outcome:** six native client libraries (Python, Rust, PHP, Java, Go, TypeScript) share send, call, serve, key-value, locks, schedules and settings; bigfiles and may-send only in some, see the [capability matrix](../../docs/09-daemon-api.md#client-capability-matrix).
- **Start:** pick your language in [the table](#what-you-get), then run its example ([Try this first](#try-this-first)).

## Why you'd want it

- 🔌 **Your language, your idioms.** Each library uses its own types and execution model, so it feels native.
- 🧾 **No protocol code.** Calls, replies, acks and deadlines are handled for you.
- 🧪 **One behaviour everywhere.** The same request and answer cases run in all six, so a call means the same in each.

## What you get

- ✅ **Send and call:** an ack confirms pickup; an answer, done and timeout are distinct outcomes.
- ✅ **Serve:** a bounded pool of handlers answers the messages sent to your name.
- ✅ **Per-record key-value, locks, schedules and read-only settings:** records expose KV, locks and [schedules](../../docs/09-daemon-api.md#schedules); supported kinds also expose Configuration and Secret.
- ✅ **Local stays local:** a bus on this machine's own loopback address is asked directly, whatever proxy the environment names.
- ✅ **Safe by default:** an uncertain write is never repeated automatically; consumption is at most once.

| Language | Code | Execution |
|---|---|---|
| Python | [Python](python/README.md) | Blocking calls; bounded handler threads |
| Rust | [Rust](rust/README.md) | Async Tokio; bounded handler tasks |
| PHP | [PHP](php/README.md) | Blocking calls; worker processes |
| Java | [Java](java/README.md) | Blocking calls; bounded virtual threads |
| Go | [Go](go/README.md) | Contexts and bounded goroutines |
| TypeScript | [TypeScript](typescript/README.md) | Async Node/Bun; bounded handlers |

## Try this first

Follow the [example prerequisites](examples/README.md#try-this-first), then run working agents on a disposable bus:

```sh
src/clients/examples/run.sh codestats
```

- The [examples](examples/README.md) cover audits, digests, JSON validation, file fingerprints and a relay ring.
- The default run removes its daemon and records; downloaded dependencies and build caches remain.
- Packages stay local to this repository.

## Technical details

- `Bus` is the credentialed caller and a `Record` is a target; construction does not register a name.
- Keep secrets in Secret and config in Configuration ([rule](../../docs/03-records-agent.md#configuring-a-template)).
- See the [client contract](../../docs/09-daemon-api.md#the-client-contract) and each library's source for its API.
- Lock helpers have no fencing token.
- Cached private copies outlive server revocation; refresh invalidates the client's cache.

### Protocol conformance

- [Shared executable request/answer cases](../testdata/client-conformance/README.md) specify the supported protocol.
- All six libraries run the common cases while keeping native types and execution models; library-specific capabilities are in the [capability matrix](../../docs/09-daemon-api.md#client-capability-matrix).
- Cases define observable behavior, not one library API or a generated wire schema.

### A send's wait

- A send's `wait` states how long the sender will wait for an answer; the daemon turns it into the message's deadline and refuses a zero one.
- Every client therefore treats a wait of nothing (`0`, `"0s"` or `"0ms"` where it takes a string, a zero duration where it takes one) as no wait.
- It leaves the field out of the request, so `send(wait=0)` delivers like a send without one.

### Checks

- `bash src/smoke.sh --normal` runs selected normal checks with the daemon and faces; follow the [gate rules](../../CLAUDE.md#verification).
- Individual checks use `bash src/clients/check.sh python|rust|php|typescript|java|go|examples`.
- Rust checks, examples and packaging share the main checkout's `tmp/cargo-target` across worktrees; an explicit `CARGO_TARGET_DIR` overrides it.
- Fixtures use private daemons and scratch under the repository's `tmp/`, not the live bus.
