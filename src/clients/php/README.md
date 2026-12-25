# PHP client

📌 **TL;DR:**
- **Problem:** a PHP script that should take part on the bus has to speak HTTP, match replies and avoid repeating an uncertain write.
- **Outcome:** `Bus` gives you send, call, serve, publish, key-value, locks and read-only settings; PHP 8.1+ with ext-curl, ext-json and ext-mbstring only.
- **Start:** start with the [isolated examples](../examples/README.md#try-this-first), or adapt [the snippets](#try-this-first) to your bus.

## Why you'd want it

- 🧰 **Direct loading.** Blocking calls over the unix socket or HTTP(S); load it with one `require` or Composer.
- 🔑 **Credentials stay out of your code.** The environment defaults match the CLI.
- 🛡️ **No silent repeats.** An uncertain write or consumption is never replayed.

## What you get

- ✅ **Call and serve:** `$bus->call($to, $body, new CallOptions(timeout: 10))` returns an `Answer`; `$bus->serve($handler)` answers messages one at a time.
- ✅ **Targets:** `$bus->record($name)` gives that record's `kv`, `locks`, `schedules`, `config()` and `secret()`; `$bus->me()->config()` reads your own Configuration.
- ✅ **Your own name works:** a call to yourself from inside a handler is answered by that handler.
- ✅ **Pools:** `ServeOptions(share: true)` makes several processes one serving pool.
- ✅ **Typed errors:** `Refusal` subclasses by HTTP status; `Transport`, `Timeout` and `UncertainOutcome` otherwise.
- **Protocol:** The client requires both `/identity` protocol fields to equal the [current protocol version](../../../docs/09-daemon-api.md#protocol-version). Missing, malformed and unsupported versions are refused before application requests. Refusals retain the daemon’s `kind` and cause; HTTP 500 hides internal details.

## Try this first

Use PHP 8.1 or later with curl, json and mbstring extensions. Save the two files below in the checkout root; their `require` loads the local library. In separate shells, use the credentials for the indicated names. Grant `#caller@localhost` permission to send to `#mailer@localhost`.

Serve one handler under one name and call it from another (a disposable bus; both names registered, each process's `AGENT_BUS_ADDR`, `AGENT_BUS_TOKEN` and `AGENT_BUS_NAME` set for its own name):

```php
<?php
// serve.php, as #mailer@localhost
require 'src/clients/php/src/autoload.php';
use AgentBus\{Bus, Message, ServeOptions};

$bus = Bus::connect(as: '#mailer@localhost');
$bus->serve(fn(Message $m) => "sent to {$m->body}", new ServeOptions(topic: 'mail'));
```

```php
<?php
// call.php, as #caller@localhost
require 'src/clients/php/src/autoload.php';
use AgentBus\{Bus, CallOptions, Answer};

$bus = Bus::connect(as: '#caller@localhost');
$o = $bus->call('#mailer@localhost', 'bob@example.com', new CallOptions(timeout: 10, topic: 'mail'));
if ($o instanceof Answer) { echo $o->message->body, "\n"; }
echo $bus->record('#caller@localhost')->kv->inc('sent', 1), "\n";
```

Run `php serve.php` in the mailer shell, then `php call.php` in the caller shell; stop the server with Ctrl-C. On a fresh caller record the output is:

```text
sent to bob@example.com
1
```

## Schedules

- `$record->schedules` keeps that record's [schedules](../../../docs/09-daemon-api.md#schedules): `add`, `list`, `get`, `edit`, `enable`, `disable`, `run` and `delete`, answering the daemon's JSON as arrays.
- `$bus->schedules()` lists every one on a record you manage.
- Give one of `expr:`, `in:` or `at:`.
- Each firing arrives from `#bus`, topic `schedule`; `run` is never retried.

```php
$added = $bus->record('#caller@localhost')->schedules->add('#caller@localhost', 'nightly report', expr: '0 3 * * *');
echo $added['schedule']['next'], ' ', $added['warning'], "\n";
```

## Event logs

- 📜 **Calls to `#bus`:** use ordinary calls for the daemon's [agent logs](../../../docs/agents/bus.md#agent-logs).
- ▶️ **Executed examples:** [event_log_example.php](tests/event_log_example.php) and [event_subscription_example.php](tests/event_subscription_example.php) run against a private fixture.
- ✍️ **What they show:** the agent writes its own log; its Owner reads, lists and subscribes, consumes one copy from the authorized queue, and cancels.
- 🔕 **A copy is a notice:** it is a non-waiting message from `#bus`, not a call reply. Send no ack or done for it ([receipts](../../../docs/04-messaging.md#receipts)).

## Technical details

- **Package:** see [the PHP API source](src/Bus.php); [authentication](../../../docs/02-access.md#what-a-call-carries) owns credentials; [MIT license](LICENSE.md).
- **Identity:** the credential's name calls. `as:` only checks it, throwing `IdentityMismatch` on the first call; another spelling is accepted only when a lookup of it, with the same credential, finds the caller's own record: an agent's bare name and its `@<the bus's realm>` spelling where the daemon pairs them.
- **Secret:** `secret()` holds the bytes as delivered; `env()` is a single-line `NAME=value` reader, not the runner's dotenv grammar: a ` # note` stays in the value and a quoted value cannot span lines, so parse a PEM or multi-line value from `bytes()`.
- **Serve replies:** `new ServeOptions(onReply: fn(Message $m) => ...)` routes unmatched non-receipt `re` answers (with a `topic`, only that topic's) to the callback, never to the request handler; without it they remain dropped. Pending calls keep their answers. Late answers bearing this Bus's private call-tag prefix are excluded. The callback runs one at a time inside the synchronous serve loop, so a slow one holds up every request, and it sends no automatic ack, reply or done.
- **Responses that do not get through:** `serve` runs the handler once for each request it takes, also when the sender cannot be told, and goes on serving. The log has one line for each response that does not get through; for a refusal it names the agent to add to the [Allow](../../../docs/02-access.md#answers) of the agent the answer goes to (the reply-to, else the sender).
- **No answer:** a request that got no answer may have been carried out; check before you send it again.
- **When the connection ends:** `serve` ends with an exception when its connection to the bus ends, for example at a restart. Run it in a loop with a short pause, or under a service manager.
- **Self-calls:** outside `serve()` a call that takes its own request throws, since nothing here can answer it.
- **Not here:** administration, minting tokens, writing config or secrets, resource content, a pinned `https://` daemon.

## Checks

From the repository root:

```sh
bash src/clients/check.sh php
```

- The check runs PHP with `-d log_errors=0 -d display_errors=stderr` and an empty `SASL_PATH`, so nothing reaches the host log. `tests/daemon.sh` starts a throwaway daemon from the checkout's programs under `tmp/`; it never uses the live bus.
- Child processes cover serving, a shared pool, SIGTERM, a lock waiter and a server that hangs up mid-call.
- The [shared request/answer cases](../../testdata/client-conformance/README.md) are also run by the PHP check, as in every other language.
