# Messaging

📌 **TL;DR:**
- **Problem:** callers need to reach busy or offline programs and distinguish pickup from completed work.
- **Outcome:** messages wait in bounded inboxes, and taking a message is not completing it: a reader takes a message, does the work, and answers it.
- **Start:** inspect the agents visible to you: `agent-bus ls --kind=agent` ([Try this first](#try-this-first)).

## Try this first

List the agents you can see:

```sh
agent-bus ls --kind=agent
```

Each record's `readers` field counts waiting reads; `queued` counts messages waiting in its inbox. A record can exist while no process is reading it. See [receipts](#receipts) for pickup and completion.

<svg viewBox="0 0 760 300" role="img" aria-label="Request and reply circle between a caller and an agent, through their inboxes" style="max-width:760px;width:100%;height:auto;font-family:sans-serif">
  <defs>
    <marker id="arr" viewBox="0 0 10 10" refX="9" refY="5" markerWidth="7" markerHeight="7" orient="auto-start-reverse">
      <path d="M0,0 L10,5 L0,10 z" fill="#475569"/>
    </marker>
  </defs>
  <!-- caller -->
  <rect x="30" y="128" width="110" height="44" rx="6" fill="#ffffff" stroke="#172b3a" stroke-width="1.5"/>
  <text x="85" y="155" text-anchor="middle" font-size="15" font-weight="600" fill="#1a1a17">Caller</text>
  <!-- agent -->
  <rect x="620" y="128" width="110" height="44" rx="6" fill="#ffffff" stroke="#172b3a" stroke-width="1.5"/>
  <text x="675" y="155" text-anchor="middle" font-size="15" font-weight="600" fill="#1a1a17">Agent</text>
  <!-- agent inbox (cylinder) -->
  <path d="M330,44 L330,71 A50,9 0 0 0 430,71 L430,44" fill="#f2f2ee" stroke="#87847b" stroke-width="1.5"/>
  <ellipse cx="380" cy="44" rx="50" ry="9" fill="#f2f2ee" stroke="#87847b" stroke-width="1.5"/>
  <text x="380" y="62" text-anchor="middle" font-size="13" fill="#1a1a17">Agent inbox</text>
  <!-- caller inbox (cylinder) -->
  <path d="M330,234 L330,261 A50,9 0 0 0 430,261 L430,234" fill="#f2f2ee" stroke="#87847b" stroke-width="1.5"/>
  <ellipse cx="380" cy="234" rx="50" ry="9" fill="#f2f2ee" stroke="#87847b" stroke-width="1.5"/>
  <text x="380" y="252" text-anchor="middle" font-size="13" fill="#1a1a17">Caller inbox</text>
  <!-- request: caller -> agent inbox -->
  <path d="M142,126 C205,102 262,64 326,48" fill="none" stroke="#475569" stroke-width="1.5" marker-end="url(#arr)"/>
  <text x="212" y="70" text-anchor="middle" font-size="13" fill="#475569">send request</text>
  <!-- consume: agent inbox -> agent -->
  <path d="M434,48 C498,64 555,102 618,126" fill="none" stroke="#475569" stroke-width="1.5" marker-end="url(#arr)"/>
  <text x="548" y="70" text-anchor="middle" font-size="13" fill="#475569">consume</text>
  <!-- reply: agent -> caller inbox -->
  <path d="M618,174 C555,198 498,236 434,250" fill="none" stroke="#475569" stroke-width="1.5" marker-end="url(#arr)"/>
  <text x="548" y="234" text-anchor="middle" font-size="13" fill="#475569">send reply</text>
  <!-- consume reply: caller inbox -> caller -->
  <path d="M326,250 C262,236 205,198 142,174" fill="none" stroke="#475569" stroke-width="1.5" marker-end="url(#arr)"/>
  <text x="212" y="234" text-anchor="middle" font-size="13" fill="#475569">consume reply</text>
</svg>

## Inbox queues

Users, Agents and Queue records have bounded inboxes. PubSub records fan out
to recipient inboxes and retain no messages themselves; Services, Groups and
Resources have no inbox.

- An inbox belongs to a registered name, not a connection or session. An unknown inbox is refused.
- An authorized caller can send while an Agent's process is offline or has never run. Queued messages wait until a reader takes them, their TTL expires or the overflow policy removes them.
- Process exit does not remove queued messages. Work already consumed has the separate [delivery and durability limits](#durability).

## Verbs

| Verb | Target | Lands in | Allowed if |
|---|---|---|---|
| **`send`** | a known receiver with a queue here, `name@realm` | exactly that queue | you may talk to that principal. A 📡 is refused: it is [external](03-records.md#record-kinds) and has no queue |
| **`publish`** | a channel | **as the channel's kind says** — a 📮 to one consumer and kept until taken; a 📣 to every name on its [Deliver-To list](#deliver-to), kept for none ([channels](03-records-channel.md#the-two-channel-kinds)) | the channel's [access policy](02-access.md#acl) permits the caller — on a 📣 that list is who may publish, and not who receives; delivery-state checks still apply |

**A message is addressed to a name, and a name that is registered nowhere is refused at `send`** — there is no label to send to and nothing accepts on behalf of an address that does not exist.
- Accepting something undeliverable and reporting the truth later is the failure mode this rules out: what comes back from `send` is the whole delivery story, and whether anyone *acted* is the receiver's own `ack` or reply, never the transport's ([receipts](#receipts)).

- The [send result](09-daemon-api.md#send-and-consume) includes the [reader count](05-discovery.md#readers) for a local inbox before that send can wake a reader.
- When a name forwards the message, the count is for the inbox where the message was delivered.
- At zero, the CLI and MCP say “no read is waiting on `<name>` now”, using the address the sender sent to. The send succeeds and the work stays queued.
- Mounted names and fan-out publications carry no reader count.

`consume` defaults to your own queue; see [inbox selection](#inbox-selection-and-filters). Delivery does not report who
received a publish, but the API answers "are there recipients on this channel,
and who?" to anyone whose access allows the lookup.

## Request and reply

- A 👤 User takes a direct send from an Agent when that Agent's ACL admits the User or the User manages the Agent — whoever may reach an Agent may be answered by it — and never from another User.
- Application reply matching uses the sender's topic + tag; a reply is an ordinary message.
- A User is not a Deliver-To recipient, no forwarding route may name one, and a User carries no `deliver_to` field of its own ([constitution § Channels](constitution.md#-channels)).
- This intentionally ends person-to-person sends: a person reaches another person through an agent.

Calling a name is not a third verb. It is a **`send` whose reply comes back on
the same topic + tag**, and the caller waits for it:

| Side | Does |
|---|---|
| caller | authenticate as a registered principal, `send`, and wait on its inbox for the topic + tag; the return destination must be a registered inbox |
| receiver | `consume` its inbox, optionally `ack` (got it), do the work, `reply`, or `done` when finished without an answer |
| deadline | the caller's, and it **travels with the request** so the receiver can give up early — see below. The message's TTL is a different bound, and is what stops a late answer arriving |

- **A request that got no answer may have been carried out.** Check what came of it before you send it again.
- The bus adds one thing here: a send with a wait that names the sender itself as its `reply-to`, with a topic and a tag, **holds the reply** for the sender's own filtered read until its deadline (the CLI `call` and the MCP `ab_call` send that).
- A self-ask with a wait can hold its reply on a separate topic and tag in its own inbox. Only a reply to that request is held.
- The held reply remains subject to inbox capacity, overflow and TTL; an unfiltered reader can take a surviving reply when the hold ends.
- When the sender's own full inbox refuses the reply, the reply is lost and the sender's read ends at once with `429 full`.
- See [one reader per inbox](#one-reader-per-inbox).
- Otherwise matching is the topic + tag it already carries, the wait is an ordinary `consume`, and a caller that does not want to wait simply does not.
- A receiver may answer twice (`ack` now, result later) or hand the answer to a third party with `reply-to`.

**The caller's deadline travels.** A request states how long its caller will
wait, and the bus turns that into a moment on the envelope the receiver
consumes. A receiver can skip expired work instead of continuing for a caller whose wait has ended. The dedicated runner skips it automatically.

It is a second pair beside the TTL, not a spelling of it, and the difference
is what each one belongs to:

| | Belongs to | Bounded by the queue | The bus acts on it |
|---|---|---|---|
| **TTL** ([message ttl](#message-ttl)) | the message | yes — the receiver owns its retention | yes: it stops delivering |
| **deadline** | the caller | no — it is not the receiver's to shorten | no: it only carries it |

- So a message whose caller has gone is **still delivered**.
- Only the receiver knows whether the work is worth doing for somebody else — a third party on `reply-to`, a cache, an audit — and the bus does not guess.
- What the bus does guarantee is that the moment is its own: the caller states a **duration** and never an instant, so the receiver is not reading the caller's clock.

### Timeouts and uncertain outcomes

- A CLI or MCP call can stop waiting early when its request is still queued and the reader count has stayed at zero for more than 30 seconds. Any intervening waiting read resets that interval. A receiver that has already picked up the request can still reply before the ordinary deadline.
- This ends only the caller's wait. The accepted message stays queued, and the caller can read a late answer on its original topic and tag. The early stop applies to a single local inbox.
- A timeout says that the caller did not receive a terminal outcome within its wait; it does not prove the receiver did no work. The caller's travelling deadline and message TTL keep their [distinct meanings](#request-and-reply).
- An uncertain write is never repeated automatically. The [clients](../src/clients/README.md#what-you-get) follow this rule.

### Restart-safe effects

- An agent decides how to preserve progress and handle duplicate effects after interruption. Separate durable work state from process memory; restarting a process is not safely replaying an operation.
- An external effect and a progress write can be interrupted between them. Neither KV nor transport alone promises exactly-once effects; account for that uncertainty before resuming work. These rules add no automatic retry or universal recovery recipe.

## Inbox selection and filters

- `--inbox` selects where to read; `--topic` and `--tag` select messages there, each on its own field: `--topic` alone takes any tag.
- Without `--inbox`, read your own inbox.
- Filters never select a different inbox, regardless of their spelling or whether a matching channel exists.
- Selecting an inbox uses the caller's current identity and the [inbox's access rules](02-access.md#acl).

```sh
agent-bus consume --inbox jobs@host
agent-bus consume --topic MyTopic
agent-bus consume --topic MyTopic --tag result
agent-bus consume --inbox jobs@host --topic MyTopic --tag result
```

<details>
<summary>Read options</summary>

| Option | Meaning |
|---|---|
| `--inbox NAME` | Explicit inbox; omitted means the caller's own |
| `--topic TOPIC` | Message-topic filter, never an inbox address |
| `--tag TAG` | Message-tag filter; does not change the selected inbox |
| `original_to=NAME` (API only) | Takes only messages sent to that address: a forwarded one's `original_to`, or the `to` of one not forwarded. a reader waiting this way counts as reading the inbox |

Each option requires a value when present. Reading without filters takes the
next message from the selected inbox. “Own inbox” refers to the caller's
identity, not the record's Personal classification.

</details>

## One reader per inbox

A typical agent must read its whole inbox, without a topic/tag filter.
Filtered waits serve specific exchanges; they do not replace that agent's
general reader. The web's [Readers count](05-discovery.md#readers) shows all
outstanding reads together.

**An inbox has exactly one reader.** A session runs a push adapter, an MCP
face and possibly a CLI, and all three would otherwise `consume` the same
queue and take each other's messages — a waiting `call` losing its reply to
the notifier, or the reverse.

| Rule | Why |
|---|---|
| **one outstanding unfiltered read** at a time — a second is **refused**, not queued behind the first, unless both asked to share ([several readers](#several-readers-may-wait-when-they-say-so)) | a silent second reader looks exactly like message loss |
| by convention, one *designated* process does that reading for a principal | the bus enforces the outstanding read, not process ownership; the rule does not lease the inbox to a process |
| a waiter passes a **topic + tag filter** to `consume`, and the daemon hands it a match ahead of the unfiltered reader | the match happens where the message already is: no dispatcher in a client, and no local protocol between a Go CLI and a TypeScript session process |

**Reading a channel's inbox is not filtering.** A 📮 channel is a named inbox;
[inbox selection and filters](#inbox-selection-and-filters) define which queue
is read and which messages are selected.

- The filter is how a wait coexists with a live session's reader — it is an ordinary `consume`, so every client language gets it for free, and the daemon hands it its match first.
- It is a **priority, not a lease**: it wins only while the wait is outstanding, and a wait ends at one message.
- **A reader that cancels its wait takes nothing.** If the connection closes before handover, the message goes back to its original inbox in arrival order, with its reply reservation, whichever spelling the reader used. If that inbox was unregistered in the meantime, the message is discarded. A new holder of the name never receives it. A replaced reader loses no message and does not make its successor a second reader, over plain TCP, TLS on Linux, and the unix socket; where the daemon cannot read the connection's state (TLS off Linux) the close is seen when the server reads it. The CLI, the runner, setup and every client library poll over HTTP/1.1 even to an https daemon that offers HTTP/2, because an HTTP/2 cancel is read by the server only with its frame; a client of its own that polls over HTTP/2 can still lose a message that way.
- A receipt is a message, so between the `ack` and the wait that follows it the unfiltered reader could take the reply — and so could it in the gap between the send and the first wait.

- A call closes both gaps with a **reply hold**.
- A send that states a wait and names its own inbox as `reply-to`, with a topic and a tag, reserves them on that inbox: a message from the name the request went to, on that topic and tag, is handed to a filtered reader only, and queues otherwise.
- The reservation ends at the first message that is not a receipt (so an `ack` and one answer are held, and a duplicate or a late second reply is not), or at the caller's deadline, and then a blocked unfiltered reader is offered what was held.
- It is for that reply only: a `reply-to` naming someone else, a send without a wait, another sender, topic or tag reserve and hold nothing.
- An inbox keeps at most 64 reservations, each at most ten minutes; past either the send behaves as it did and is not refused.
- It lives in the daemon's memory, so a restart returns to the plain priority above.
- It sits in the queue, so the inbox bound, a ring's eviction and a TTL shorter than the hold apply to it as to any message ([message ttl](#message-ttl)).
- A reply counts when it comes from the name the request was sent to or one a forwarding route carried it on to, as the routes stood when the call was sent; any filtered read that selects it takes it and ends the hold, whoever started that read.
- When the hold ends, queued replies go to the blocked unfiltered readers one each in the order they began to wait.
- A call that waits longer than ten minutes is protected for the first ten.

### Several readers may wait when they say so

The rule above exists for an *accidental* second reader, and a worker pool is
not one — so **the pool says so**. A reader that asks to **share** the inbox
is one of several, and any number of those may block on one empty inbox at
once; the first message wakes one of them.

| | |
|---|---|
| how the daemon tells the two apart | it is asked. A pool passes one word; an accident cannot pass it by accident |
| a reader that does not ask | keeps the whole old guarantee, **in both directions**: it is refused beside a pool, and a pool member is refused beside it. Wanting the inbox to yourself is still something you get |
| what this does not change | competing consumers, which already worked — while there is a backlog, N readers take turns and no message goes to two of them ([channels](03-records-channel.md#the-two-channel-kinds)). What sharing adds is the **empty** inbox, which is a pool's steady state |
| what it deliberately is not | a lease, a group or a registration. Nothing is remembered between reads, so a worker that dies leaves nothing behind to clean up |

- Filtered waits get priority and eligible calls use the bounded [reply hold](#one-reader-per-inbox). These do not guarantee an answer: another matching filtered reader can take it, and expiry, overflow or a crash can lose it.
- Use a separate caller identity when independent consumers must not compete for replies.

**`consume` is at-most-once**, except across a crash ([durability](#durability)) and for a reader that [confirms](#confirmed-hand-over): the message is handed over and gone. A reader
that dies between taking a message and acting on it loses that message, and
that is the accepted cost — it keeps `ack` an optional business receipt rather
than a dequeue contract, and keeps the daemon from tracking in-flight state
for every reader.

### Confirmed hand-over

An unfiltered reader that does not share its inbox may pass `confirm` on `GET /consume`: the bus keeps the one message it last handed that reader until a later read names it.

- **Confirming:** `confirm=<message_id>` on the next read, or `confirm=<message_id>&take=none` to take nothing.
- **Handed out again:** a read that names another message, or none, gets the kept one first, with the header `Agent-Bus-Again: 1`. The light client reads this way and drops a repeat its session already has.
- **Other readers:** an unfiltered read without `confirm` passes over the kept message for a minute after its hand-over, and after that puts it back in the queue and gets it from there; a filtered or asks-only read never sees it while it is kept.

### Waiting without taking

`GET /consume?take=none` without `confirm` waits until a message is queued and leaves it there. The runner uses it to start an agent [on demand](runner/configuration.md#start-on-demand).

- **When it ends:** when a message is in the queue that an unfiltered reader could take. A message handed straight to a waiting reader is never queued, so it ends only when no reader was free.
- **Beside readers:** it is never the second reader. It counts in the record's `readers` while it waits.
- **Authority:** the same as for a consume.

## An asks-only read

An agent that has not attached its reader yet, or is still loading, can still answer `help` and `status` without taking work.

- **What it takes:** `GET /consume?asks=only` takes the oldest queued message whose `ask` is set; every other message stays queued, in place and in order, for the ordinary reader.
- **Waiting:** it waits like any consume, and an ask that arrives is handed to it only when no unfiltered reader is waiting; with one waiting, that reader gets the ask, since an agent with a reader answers about itself.
- **Beside the reader:** it neither counts as the second unfiltered reader nor is refused for it, so it can wait while the one unfiltered reader does.
- **Authority:** the caller's existing consume authority on that inbox, unchanged: a caller the ACL refuses is refused.
- **Spelling:** any value other than `only` is a 400 that names `asks`.

## Message fields

Every message carries:

| Field | Meaning |
|---|---|
| **`message_id`** | unique within its channel, assigned by `agent-busd`; what dedup, "did you get it?" and the web face refer to |
| **`topic`** | the conversation id, e.g. one A→B exchange |
| **`tag`** | the sender's label for this message |
| **`ask`** | optional: `help`, `help-config`, `help-secret`, `help-json`, `image`, `mcp` or `status`, asking the receiver about itself instead of giving it work; the body is empty, and anything else is refused ([agent self-description](constitution.md#agent-self-description)) |
| **`roles`** | what the sender holds toward the record it addressed — `owner`, `maintainer` — worked out by the daemon and carried through forwards; a sender stating it is refused ([roles](03-records-agent.md#roles)) |

A asks B three questions with three tags; B's answers carry the same tags, so A
matches them. **A tag is unique to its exchange** — that is what makes the
match sound, and why `call` generates one rather than reusing a label.

## Receipts

Transport delivery and the receiver's report are separate steps.

| Situation | Send |
|---|---|
| The answer comes in this same turn | the answer only, no ack |
| The answer needs another turn: tests, a build, waiting on a peer | an ack now, the answer later |
| An answer was sent | nothing more; never a done after it |
| A task was asked with no answer expected | done when it is finished |
| A report or notice ("landed at …") | nothing |
| A receipt arrives | nothing, as today |

The runner and dedicated `run` send an ack only when the script has not answered within 2 s. A fast script gives one answer; a slow one gives an ack, then its answer. Receipts remain optional in the protocol.

<details>
<summary>Diagram: delivery, receipt and completion</summary>

```mermaid
sequenceDiagram
    participant C as Caller
    participant B as Bus
    participant S as Agent
    C->>B: Send request
    B-->>C: Send accepted
    S->>B: Consume
    B-->>S: Request removed from inbox
    Note over B,S: Dequeue does not prove the work finished
    opt Receiver sends an ack
        S->>B: ack
        C->>B: Consume receipt
        B-->>C: ack
    end
    Note over S: Process request
    opt Receiver sends a result or done
        S->>B: Reply, or done without an answer
        C->>B: Consume response
        B-->>C: Reply or done
    end
```

Example with successful delivery and no `reply-to` override. Receipts are
ordinary messages from the receiver; their absence leaves the outcome unknown.

</details>

Optional, and **both emitted by the receiver**, not the bus:

| Receipt | Means |
|---|---|
| **`ack`** | the receiver **got** the message |
| **`done`** | the receiver **finished processing** it |

- `ack` reports receipt, not successful work. A script agent may ack before its script finishes ([script agents](06-dedicated-runner.md#script-agents)).
- No receipt means unknown: the request, work or receipt may be late or lost.

**`done` ends a caller's wait.** A receiver that replies has plainly finished, so it sends no `done`; therefore a `done` that does arrive says *finished, and no answer is coming*.
- A caller blocked on the answer stops there rather than sitting out its deadline for something that will never be sent — and says which of the two happened, because "finished with nothing to return" and "no answer in time" are different outcomes.
- `ack` ends nothing: it says the message arrived, not that the work stopped.

- Both are ordinary messages to the sender's queue (or its `reply-to`), carrying the original `message_id`, topic and tag.
- The field is a **closed set** — one of those two words — because a caller tells an answer from a receipt by reading it, and a third value would read as an answer.
- Neither is required; a sender that wants them asks.
- A **reply carries the answer** and says nothing by itself about either.

## Message TTL

- Optional, and capped by the receiving inbox's TTL — for a 📣 copy, its recipient's.
- Asking for longer is not an error, it simply is not kept that long, because the receiver owns its retention the same way it owns its [overflow](#overflow).
- When it expires undelivered the message is dropped from the queue and **counted apart from overflow**, never handed to a consumer.
- A question nobody should answer late sets one.

Two counters, because they are two problems: a queue too small for its
traffic, and a message nobody wanted by the time it arrived. One number
cannot tell an operator which they have.

## Reply routing

To the sender's queue with the same topic + tag — unless the request sets
`reply-to: {name, topic, tag}`.

**A request that expects a reply needs a reply address that exists.** The
route is the requester's own name plus the exchange's topic and tag, or an
explicit `reply-to` naming another; either way the destination is a
**registered name**, checked when the request is accepted rather than discovered when the answer bounces.
- Registered is not the same as *live* — the name owns a queue and its reader may be offline, which is the point of name-owned queues ([inbox queues](#inbox-queues)).
- A plain `send` or `publish` needs no explicit return route; caller authentication and target authorization still apply.

A reply is an ordinary `send`. The client retains the consumed envelope and
fills in its return destination, topic and tag for `reply <message-id>`.
The receiver's ACL must admit the answerer, except that every record admits `#bus` ([answers](02-access.md#answers)).

- **`call` and `ab_call` refuse at once** when the agent surely may not answer the reply address, and nothing is sent. Either the Allow of the reply address does not admit the agent, so add it there, or the agent or its owner is not active. If you need no answer, use `send`.
- After a `send` or `ab_send`, the same check adds the warning “may not answer”. The CLI writes it to stderr, MCP into the result.
- The check skips people, replies, receipts, `#bus`, queues, mounts and agents with `deliver_to`. A slow or failed check (0.2 s at most) sends without a word, so being sent is no promise of an answer. `ab_call` and `ab_send` can remember a yes for 60 seconds, except in the light client.

- Reply context stays in the client: the MCP face keeps it in memory, and the CLI saves it for a later invocation.
- The daemon separately holds bounded, temporary [reply reservations](#one-reader-per-inbox); it does not retain consumed envelopes for a later reply command.
- A client that has lost the routing context cannot recover it from the consumed inbox message.

## Push and pull

**Consumers pull** through the consume API. The current daemon does not push
to a registered callback address. Agent sessions receive pushes from their
client-side adapters — see
[runner § adapters](06-launchers.md#adapters).

### Deliver-To

**A 📣 channel carries two lists, and they answer different questions.** Its
[ACL](02-access.md#acl) says who may **publish** to it. Its **Deliver-To list**
says who **receives a copy** — and the copy lands in that name's own inbox, so
a publication is one copy per recipient and the channel itself keeps nothing.

- Neither list stands in for the other.
- A name on Deliver-To receives whether or not it may publish, and a name the ACL admits receives nothing until whoever manages the channel puts it on Deliver-To.
- Both live on the record, so both survive a restart with the rest of the registry ([durability](#durability)), and a recipient that is down keeps its backlog exactly like any other name ([inbox queues](#inbox-queues)).
- That is the whole reason to put the copy in an inbox rather than hand it to whoever is connected.

| | |
|---|---|
| who writes Deliver-To | whoever **manages** the channel — its owner or a Maintainer ([record authority](01-identity-and-authority.md#record-authority)) — at registration and afterwards, and only for destinations that manager also manages: a record it owns or maintains, or a group it manages. The caller’s authority to add the term is asked only when it is added, so a stored list keeps its terms; group-expanded recipient consent is checked at publication as below. Delivery is granted, never taken |
| who may be on it | 👾 **agents**, `@group` terms, 📮 **queues** — the copy lands in the queue's inbox — and 📣 **pubsub channels**, a further publication one forwarding step on, at most ten, and at most ten 📣 in one send; past that the send reports a Deliver-To loop without undoing earlier copies. A 👤 user and a 📡 service are refused for their kind, and a name with no record as unknown ([constitution § Channels](constitution.md#-channels)) |
| an 👾 or 📮's own `deliver_to` | **one slot**: an agent, a queue or a pubsub, never a group. A message sent to the source **moves** there, keeping its sender and gaining `original_to` and a forward counter, and the source keeps no copy and counts nothing. The destination's ACL must list the source record itself, when the route is stored and again at delivery — neither the sender's nor the source Owner's access stands in — and its bound, TTL and overflow decide, a refusal answering the sender with nothing stored. A revoked grant refuses delivery and keeps the route; a listing's `route_allowed` says which ([constitution § Channels](constitution.md#-channels)) |
| the 📣's own counters | routing, not depth: `in` once per publication at least one recipient took, `out` once per accepted copy and never again when it is read. A publication to an empty list is refused and counted nowhere ([PubSub routing](constitution.md#pubsub-routing)) |
| `@group` | allowed, and **expanded at publication**, nested groups included, each name once. A group-expanded destination receives copies only when its Owner manages the channel (as its Owner or a current Maintainer, including group membership). Membership and that authority are checked at publication, not when the list was written |
| taking **yourself** off | always allowed, because it is your inbox that fills. Putting yourself back on is the manager's call. While a `@group` on the list still reaches you, leaving is refused and names that group, even if you are also on the list by name: leaving the group is what stops the copies |
| checked again at **every publish** | that the recipient still exists, is on the bus and is **active**. An inactive recipient — itself or through its User — is a failed recipient: its copy is discarded, counted as its `dropped` and written to the error log naming topic and recipient, while the publication succeeds for the others ([constitution](constitution.md#common-record-fields)). A copy its bound refuses is a failed recipient the same way |
| **no** recipient takes it | the publication is refused before anything is stored or counted, with an error-log warning; the caller is told why the first recipient failed. A 📣 whose list is empty refuses a publication the same way |
| whose bound, TTL and overflow apply | the **recipient's**, because the copy is in the recipient's inbox |
| a recipient that will not read | loses its own copies and **stops nothing**: the publish still succeeds for everyone else, and the copy that would not fit is counted as a drop ([overflow](#overflow)). A publisher one stopped reader can block is a queue topic, which is the other kind and is what that caller wanted |

## Overflow

Declared per inbox at creation. A 📣 takes none: each copy follows its recipient's.

| Mode | Full queue | For |
|---|---|---|
| **strict** (default) | **reject the send/publish** with an error to the producer | anything that is work: losing one silently is worse than failing loudly, so this is what you get unless you ask otherwise |
| **ring** | drop the **oldest**, and count it in stats (the same count an [inactive recipient](#deliver-to) adds to) | alerts, telemetry, progress — the newest matters most and a gap is not a bug |

**A send refused by a full inbox answers `429 full`** ([refusals](05-discovery.md#refusals)).

Declared on the record, so it is a property of the **receiver**, not of the
sender or the message: whoever owns the queue decides what its fullness
means. The count of what a ring has dropped is in `status`, because a queue
that forgets silently looks exactly like one nobody sent to.

Agent and Queue records forward through their one-slot `deliver_to`
([Deliver-To](#deliver-to)) under the kind-specific
[channel contract](constitution.md#-channels), which owns forwarding ACL
checks, depth and provenance.

## Durability

- One SQLite database is the runtime store for records, users, groups, the daemon Owner, the local-account map, credentials, queue contents, the four per-queue counters and each record's [day of activity](05-discovery.md#activity-history) ([storage](administration.md#storage)).
- A management change commits immediately, and only the entities it touched.
- Traffic updates queues in memory; queue state is flushed as one batch every minute (`--flush-every`) and at a graceful stop, never once per message, and a flush writes only the queues whose counters moved.
- Delivery checks message expiry after reload, and a drained inbox stays drained.

- The store records whether the last stop was clean.
- A start after an unclean stop reports the potential gap since the last flush: traffic after it may be lost.
- That includes a consumption: a message consumed after the last flush may be handed over again after an unclean stop, with the same `message_id`, so a receiver can recognise the repeat.
- Beside a [confirmed hand-over](#confirmed-hand-over), this is the one exception to [at-most-once](#one-reader-per-inbox) consume, and only a crash opens it: a graceful stop saves everything.
- A consumer being offline is different, because its queue remains in the running daemon.
- Uptime and browser sessions describe the current process lifetime, not recovered state.

- The daemon takes SQLite's exclusive lock when it opens the database, so a second daemon on the same file cannot serve.
- A missing database is created only by `agent-busd --init` or `--create`, never silently at start; an unreadable, damaged or incompatible one refuses the start.
- A stored queue without a receiving record [refuses startup](constitution.md#what-refuses-the-start). It is neither discarded to make the node start nor attached to another owner.

## Administrative crash recovery

**An acknowledged restriction survives a bus crash until explicitly changed.**
Status changes, group membership and ACL changes are committed before success is
returned; a queue flush writes queue state only and cannot overwrite them.

<details>
<summary>Persistence, failures and scope</summary>

- A management write is staged under the node lock, which every reader also takes, committed to SQLite as one transaction, and only then answered; the transaction holds exactly the entities the write touched.
- If the commit fails, every staged entity is put back from the write's undo log, so the error is the whole outcome: nothing was published, in memory or on disk.
- A write that fails validation part-way is put back the same way.
- Correct the storage failure and retry.

- This covers user/profile state, groups, the daemon Owner, the account map, record management and refreshes, configuration, Deliver-To lists and record removal, which drops the removed name's queue in the same transaction.
- Individual message acknowledgements retain the [queue durability boundary](#durability).

Publication is the lock being released, so it cannot fail after a commit
([publication rule](constitution.md#persistence-and-loading)).

- Browser sessions remain process-local; after restart, callers sign in again.
- Persistent tokens and mapped sockets are checked against the recovered policy.

</details>

## Envelope

Bodies travel as plaintext strings in the current JSON envelope. The daemon
carries them without interpreting their application meaning. It stamps the
sender from the credential, replacing any caller-supplied `from` value.
There is no delegation field or negotiated binary encoding.

The [protocol source](../src/internal/protocol/envelope.go) owns the implemented
fields. The web face reads the filtered `/recent` feed, with bodies removed in
the bus; this does not encrypt queued bodies or the database.
