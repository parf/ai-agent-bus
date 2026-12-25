# Go client

📌 **TL;DR:**
- **Problem:** a Go service that should take part on the bus has to handle HTTP, call correlation and uncertain writes itself.
- **Outcome:** `Dial` gives you send, call, serve, key-value, locks and read-only settings with contexts and bounded goroutines.
- **Start:** start with the [isolated examples](../examples/README.md#try-this-first), or adapt [the snippet](#try-this-first) to your bus.

## Why you'd want it

- 🧭 **Contexts everywhere.** Every call takes a context first, so deadlines and cancellation work as usual.
- 🔑 **Credentials stay out of your code.** The address, token and TLS fingerprint default from the CLI's environment.
- 🛡️ **No silent repeats.** An uncertain request is never retried.

## What you get

- **Send:** `Send` returns the accepted envelope. `Readers` is a pointer to the observed count for a single local inbox, including zero, and `nil` when there is no local observation. See [send results](../../../docs/04-messaging.md#verbs).
- ✅ **Call and serve:** `Call(ctx, to, body, opts...)` returns an outcome; `Serve(ctx, handler, opts...)` answers with a bounded pool of goroutines, and `WithOnReply` reads the answers to your own sends.
- ✅ **Targets:** `Record(name)` selects a record and exposes `KV`, `Bigfile`, `Locks` and `Schedules`.
- ✅ **Bigfile values:** `Record(name).Bigfile` has `Put`, `Get`, `List` and `Delete` for values up to 32 MiB that expire; `Put` and `Get` stream and check the SHA-256, and a mismatch is `*BigfileHashMismatch`. `Get` with `BigfileWho(sender)` reads for someone else: the daemon must admit [both](../../../docs/09-daemon-api.md#bigfiles), and an empty name is an error, never a read without it.
- ✅ **Your own name works:** a call to yourself is answered by your own handler.
- ✅ **Safe secrets:** formatting and JSON are redacted; `Bytes()` explicitly returns a copy.

## Try this first

Use Go 1.24 or later. In your application module, require `github.com/parf/ai-agent-bus/src/clients/go` and add a local `replace` pointing to this directory; the module is not published. The import below uses that module path.

1. Register `#worker@localhost` as an Agent using an authorized CLI account. Construction alone does not register the identity.
2. Obtain its token with `agent-bus token '#worker@localhost'` and set `AGENT_BUS_TOKEN` to that token.
3. Set `AGENT_BUS_ADDR` to the same daemon socket or URL; HTTPS also needs the appropriate trust configuration.

Serve one handler and call it from the same process:

```go
package main

import (
	"context"
	"fmt"
	"time"

	bus "github.com/parf/ai-agent-bus/src/clients/go"
)

func main() {
	ctx, stop := context.WithCancel(context.Background())
	b, err := bus.Dial(bus.Options{ExpectedName: "#worker@localhost"})
	if err != nil {
		panic(err)
	}
	defer b.Close()
	served := make(chan error, 1)
	go func() {
		served <- b.Serve(ctx, func(_ context.Context, m bus.Envelope) (*string, error) {
			answer := "pong " + m.Body
			return &answer, nil
		}, bus.WithWorkers(2))
	}()
	outcome, err := b.Call(ctx, "#worker@localhost", "hello", bus.WithTimeout(5*time.Second))
	if err != nil {
		panic(err)
	}
	if outcome.Answered {
		fmt.Println(outcome.Message.Body)
	}
	n, err := b.Record("#worker@localhost").KV.Increment(ctx, "attempts", 1)
	if err != nil {
		panic(err)
	}
	fmt.Println(n)
	stop()
	<-served
}
```

On a fresh record (the counter increments on later runs):

```text
pong hello
1
```

## Schedules

`Record(name).Schedules` keeps that record's [schedules](../../../docs/09-daemon-api.md#schedules): `Add`, `List`, `Get`, `Edit`, `Enable`, `Disable`, `Run` and `Delete`; `Bus.Schedules` lists every one on a record you manage. Each firing arrives from `#bus`, topic `schedule`.

```go
s, warning, err := b.Record("#worker@localhost").Schedules.Add(ctx, bus.ScheduleSpec{
	Expr: "0 3 * * *", Target: "#worker@localhost", Body: "nightly report",
})
if err != nil {
	panic(err)
}
fmt.Println(s.ID, s.Next, warning)
```

## Event logs

Use ordinary `Call` operations for the daemon's
[agent logs](../../../docs/agents/bus.md#agent-logs). The executed
[event-log and subscription examples](example_events_test.go) use a private fixture:

- The agent writes; its Owner reads and subscribes.
- The Owner consumes one copy from the authorized queue and cancels the subscription.

A subscription copy is a non-waiting notice from `#bus`, not a call reply.
Do not send ack or done for it; see [receipts](../../../docs/04-messaging.md#receipts).
No event-specific helper is needed for this example.

## Technical details

- **Protocol:** both HTTP `/identity` fields must match [the current protocol version](../../../docs/09-daemon-api.md#protocol-version) before application requests. Missing, malformed and unsupported versions are refused.
- **Refusals:** errors expose the daemon's `kind` alongside its status and message.
- **Waiting, not polling:** each pending `Call` holds one filtered read open at the daemon, for up to 25 s at a time, and `Serve` holds one read while a worker is free. Ending `Serve`'s context cancels that waiting read; the daemon hands a cancelled read nothing ([one reader per inbox](../../../docs/04-messaging.md#one-reader-per-inbox)).

- **Module:** see [the Go API source](bus.go).
- **Connecting:** `Dial(Options{})` makes a caller handle without network I/O. The first operation checks `/status.you`, and `ExpectedName` requires a match (another spelling is accepted only when a lookup of it, with the same credential, finds the caller's own record: an agent's bare name and its `@<the bus's realm>` spelling where the daemon pairs them). Without `ExpectedName`, a name in `AGENT_BUS_NAME` is required the same way. An empty `ExpectedName` means that none is given, so it does not switch this check off: a client with a `Token` for another caller also needs that caller's name as `ExpectedName`, or a process without `AGENT_BUS_NAME`. The CLI's address, token and TLS fingerprint defaults apply; unix sockets, HTTP and HTTPS work.
- **TLS and transport:** HTTPS validates normal certificates or an explicit SHA256 DER pin before sending credentials. HTTP/1 connections disable keep-alive and replay, and redirects are refused.
- **Private values:** config and secrets are read on every call.
- **Calls:** each registers a fresh client-specific tag before sending. Each pending call reads its own exact filter even at full worker capacity, and serving takes new work only while a worker is free. Raw consume excludes calls and serving.
- **Receipts and replies:** receipts must name the accepted request ID, and replies honor `reply_to`. Serving ignores receipts, explicit replies unless `WithOnReply` is set, and late answers carrying its own call prefix. `Done` is nil; a pointer to an empty string sends an empty answer.
- **Answers to a send:** `Serve(ctx, handler, WithOnReply(fn))` hands `fn` each message carrying `Re` that no pending call claims, within the workers and drain, and with `WithTopic` only those on that topic; a late answer to this client's own call never reaches it. `fn` gets no automatic ack, reply or done, as when the answer is dropped without it, and its error counts as a failure. Match `Re` against the IDs `Send` returned and ignore any other, since any sender can write `Re`. This mirrors the TypeScript client's `onReply`.
- **Call waits:** a call's timeout is its wait, sent as the envelope wait; `Call` refuses `WithWait`. For a longer bus deadline, `Send` with `WithWait` and read the answer with `WithOnReply`.
- **Self-calls:** a call to the client's own name is answered by its own serving handler. The request it took back is work for a free slot, never the answer, and is drained like other taken work; a handler waiting on such a call needs another slot.
- **Timeouts:** calls default to the connection timeout (30 seconds), bounded further by their context or `WithTimeout`. Individual requests share the caller's deadline and a 30-second default transport timeout. Raw consumes default to 100 milliseconds, and `WithWait` ranges from zero to the daemon's 60-second cap. Lock waits default to zero, and the transport budget adds the requested lock or consume wait; a caller context can shorten the total.
- **Uncertainty:** an unconfirmed mutation or destructive consume is `UncertainOutcome`, with the underlying error retained. A confirmed call timeout is `ErrCallTimeout`, including the observed ack. No uncertain request is retried, and closing wakes waiters without unregistering records.
- **Responses that do not get through:** `Serve` runs the handler once for each request it takes, also when the sender cannot be told, and goes on serving. The log has one line for each response that does not get through; for a refusal it names the agent to add to the [Allow](../../../docs/02-access.md#answers) of the agent the answer goes to (the reply-to, else the sender). It goes to the standard `log` package, and a failed answer or done counts as a failed request in `ServeError`; a failed ack alone is only logged. A request whose deadline is past before the ack is skipped.
- **No answer:** a request that got no answer may have been carried out; check before you send it again.
- **When the connection ends:** `Serve` returns with an error when its connection to the bus ends, for example at a restart. Run it in a loop with a short pause, or under a service manager.
- **Serving stop:** cancellation stops intake and drains handlers up to `WithDrainTimeout` (default 30 seconds); each handler's context stays live until then. Failures send no success receipt, `ServeError` reports failed and unfinished work, and Go cannot terminate handlers that ignore cancellation.
- **Leases:** helpers are not fences. They use conservative local expiry and retire before release or extension, keeping a live helper only after a confirmed extension. A stale same-principal helper may still affect a newer hold, because there is no fencing token.

## Checks

- Use `bash src/clients/check.sh go` from the checkout root. It builds the real daemon fixture and sets an isolated temporary directory.
- To use a copied module, set `AB_GO_CLIENT_PATH` to its directory. Equivalent commands, with `AB_CLIENT_FIXTURE` and `TMPDIR` set, are `go test -race -count=1 ./...` and `go vet ./...`.
- Tests cover the real daemon, protocol refusals, uncertainty, correlation, binary and int64 KV, atomic JSON, locks, full-capacity nested calls, shutdown, secrets and TLS.
