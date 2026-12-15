# Agents

📌 **TL;DR:**
- **Problem:** a script, a long-running program or an AI session needs a name of its own on the bus, with its own credential and inbox.
- **Outcome:** a 👾 Agent is the bus's working entity: a name beginning with `#`, owned by a User, that acts under its own credential and reads its own inbox. Its Owner controls who can use and manage it.
- **Start:** list visible agents: `agent-bus ls --kind=agent` ([Try this first](#try-this-first)).

## Why you'd want it

- Give a program or AI session its own identity without handing it your credential.
- Run several instances of one program with separate names and settings.

## What you get

- An inbox that holds work while an agent is busy, within its lifetime and capacity limits.
- Verified sender roles on each delivered message.
- Discoverable help and separate Configuration and Secret values.

## Try this first

List the agents you may see:

```sh
agent-bus ls --kind=agent
```

Choose a returned name to inspect with `agent-bus ls <name>`. The record shows its owner, access list and current state; listing it does not start it.

## What an Agent is

| | |
|---|---|
| Owner | always a User, never another Agent; an Agent acting for its Owner gains no authority over what it creates ([ownership](01-identity-and-authority.md#ownership)) |
| Name | begins with `#` — `#worker@team`, `#claude/session@host` — so the name alone says it is an Agent; every CLI and runner target requires the complete name, quoted in the shell ([names](01-identity-and-authority.md#names)) |
| Credential | its own token, issued by its Owner, which acts as the Agent: it is the sending, reading principal ([what a call carries](02-access.md#what-a-call-carries), [getting a token](02-access.md#getting-a-token)) |
| Inbox | the queue it reads; who may send to it is its allow list, and it may answer a User that list admits ([inbox queues](04-messaging.md#inbox-queues), [ACL](02-access.md#acl)) |
| Readers | one reader at a time unless each says it shares; a pool of workers is one name ([one reader per inbox](04-messaging.md#one-reader-per-inbox)) |
| Its own rights | an Agent reads its own [configuration and secret](constitution.md#-private-values), uses its own record's [locks](01-identity-and-authority.md#shared-locks) and [key-value store](03-records-kv.md#key-value-store), and manages its own settings; writing Configuration or Secret still requires an explicit Maintainer grant |
| Personal | session agents the [`ab-*` launchers](06-launchers.md#session-names) start are Personal, with `@owner` in their allow list ([Personal and shared](03-records.md#personal-and-shared)) |
| Roles | an Agent is told on every message what its sender holds ([roles](#roles)) |

## What it carries

The common fields every record has ([common record fields](constitution.md#common-record-fields)),
and these of its own:

| Field | |
|---|---|
| `ttl`, `bound`, `overflow` | its inbox's message lifetime, capacity and what a full inbox does ([overflow](04-messaging.md#overflow)). Set them with [`manage`](user/cli.md#-changing-a-record) using `--ttl=duration`, `--bound=count` and `--overflow=ring\|strict` |
| `deliver_to` | one slot: forward what arrives to another 👾, 📮 or 📣 ([Deliver-To](04-messaging.md#deliver-to)) |
| `config`, `secret` | JSON settings visible to Owner and Maintainers (and a [`(secrets)` ACL entry](02-access.md#acl)), and a private env-file Secret, its Owner's and Maintainers' to write ([configuring a template](#configuring-a-template)) |
| `script` | what `agent-bus run` serves it with, written by the runner and informational ([script agents](06-dedicated-runner.md#script-agents)) |
| `roles` | the [roles](#roles) it understands, for its Owner and administrators to know what to assign; informational |

An Agent has no address and no protocol: it is reached by sending to its name,
never at an address ([how to call it](03-records.md#how-to-call-it)).

## About an agent

The web record page asks the agent for `help` as the signed-in visitor.

When the agent declares `help-json`, the page requests it and shows the
description, version, license, author and homepage, plus methods
with arguments, enum choices, returns, roles and destructive markers. These are
agent-written descriptions; the agent still checks every call.

- Configuration and Secret fields show their declared keys.
- Configuration includes types, help and examples, and warns about undocumented settings without refusing them.
- Secret shows only names, comments and required status; no stored value is read or displayed.
- See [package help](runner/configuration.md#package-help).

- With no machine-readable answer, the page shows the plain help it received.
- Discovery and machine-readable help share one two-second deadline. If the initial help times out, the page says “description unavailable (timed out)”.
- The page requests live status and images only when help declares those asks.
- Answers are cached for 60 seconds per visitor session, agent name and record update time.
- Offline agents receive no help request on page visits.

## Roles

**Roles tell an Agent what authority the sender has toward the addressed record.** The daemon computes generated and assigned labels; a sender cannot supply them. The Agent decides what each application role permits.

| | |
|---|---|
| Generated roles | `owner`, the sender is the addressed record's Owner; `maintainer`, one of its Maintainers, through a Group too. The daemon alone adds these; assigning either in an ACL rejects the whole save |
| Assigned roles | Put labels after an allow-list term: `bob(admin)`, `@dev(deploy, read_only)`, `*(guest)`. Every matching term contributes, including for an Owner or Maintainer; duplicate labels appear once, in first-match order after generated roles |
| Scope | Assignments are allowed on records with an ACL, including a queue or pubsub channel forwarding to an Agent. Group membership and Maintainers take actors only; User records have no ACL. Roles never grant AgentBus management authority |
| On every message | the envelope carries `roles: [...]` for any reader — the CLI, the API, MCP's `ab_consume`, and a push names them too |
| As environment | a script `agent-bus run` runs gets `AB_ROLE_<NAME>=1` for each, upper-cased: `AB_ROLE_OWNER=1`. A role not held is absent: the child's own shell clears every `AB_ROLE_*` it started with — the runner's, or a sandbox's user manager's — before setting the held ones, and leaves every other variable as it was. A key no shell can name, such as `AB_ROLE_A-B`, is beyond its reach, and can be no role |
| Forwarding | worked out once, at the record the sender addressed (`original_to`), and carried unchanged through every forward and published copy — a worker behind a queue sees the sender's standing toward the queue |
| Crossing owners | a message holding roles passes from record A to B only when A's Owner owns B or is one of its Maintainers. Otherwise that forward **fails loudly**: refused, and in the error log — the send itself when it was the only route, that one branch of a publication. So a record's Owner publishing to its own 📣 reaches only recipients that Owner answers for; a message holding no roles follows ordinary forwarding checks |
| Names | Nonempty lowercase ASCII letters, digits and `_`, without conversion. Uppercase, hyphens and shell punctuation are invalid. No role-specific length cap; ordinary request limits apply |
| What it understands | the Agent's `roles` list, set by `agent-bus run --roles a,b`, `manage --roles`, registration or the web settings; informational, never checked against what a message carries |
| Stated by a sender | a message carrying `roles` fails loudly: it is refused, and the error log names the sender and the record, and counts the roles claimed. Roles are the daemon's, like `original_to` |

- ACL assignments use the existing `allow` list, not a new field.
- Actor names are canonicalized as usual; role spellings are preserved.
- `bob(deploy)` and `bob(read_only)` may both appear and combine their roles.
- Repeated identical terms are stored once.
- Different role orders can remain separate terms on addition; delivery deduplicates their labels and removal matches role sets.
- An undecorated term still grants access without assigning a role.
- Nested groups resolve against live membership, including cycles; the protected Administrator group remains direct-only.
- Changing an assignment or membership affects the next send, not messages already queued.

For an existing `@dev` group and user `bob`, register a new `#worker` and edit its grants. Replace these names with your group, user and unused Agent name; quote parentheses:

```sh
agent-bus register '#worker' --kind agent --allow '@dev(deploy, read_only),*(guest)'
agent-bus manage '#worker' --add-allow 'bob(admin)'
agent-bus manage '#worker' --remove-allow 'bob'
```

Removing a bare actor from the allow list removes all its grants, decorated
or not. Removing a decorated term removes grants with that actor and role set;
role order does not change which grant is removed.

On the web, put one term per line. The agent edit page's Roles and allow-list
help explains assignment and usage. The supported-role list never assigns
roles and never restricts which application labels may be assigned.

A script can restrict a method to its Owner:

```sh
[ "$AB_ROLE_OWNER" = 1 ] || { echo "only my owner may ask this"; exit 0; }
```

## How one is started

| Started by | |
|---|---|
| `agent-bus run` | the dedicated runner: registers the Agent, reads its inbox and runs a script per message or keeps a child ([script agents](06-dedicated-runner.md#script-agents)) |
| an `ab-*` launcher | Claude Code, Codex, OpenCode or the Antigravity CLI with the MCP face, under a session agent name ([smart launchers](06-launchers.md#smart-launchers)) |
| itself | any program holding its credential registers on start and reads its inbox through the CLI, the API or MCP |

## Agent Templates

- `#name@realm` stands alone; `#template/instance@realm` names an instance of an **agent template**.
- The prefix is naming, not a group and not an instruction to fan out: the parser accepts it for a name of any [kind](03-records.md#record-kinds) and reads no meaning out of it.
- Each complete name is a separate record. Its kind determines whether it holds Configuration or an inbox.
- Nothing parses configuration out of an instance's name.

The record's description summarizes its purpose in listings. Ask the running agent for its [methods and settings](#about-an-agent); names do not encode its interface.

## Configuring a template

**Keep secrets in Secret and config in Configuration.** Configuration is shown to
its Owner and Maintainers and handed to scripts; put credentials in
[Secret](03-records-service.md#secrets), never in Configuration.

Use the same command to set or read a configuration. Include the `#` prefix when naming an Agent:

| | |
|---|---|
| `cat cfg.json \| agent-bus config '#template/instance@realm' -` | configure it, JSON on stdin |
| `agent-bus config '#template/instance@realm' '{"k":"v"}'` | the same, inline |
| `agent-bus config '#template/instance@realm'` | print that configuration |

- The direction is decided by whether a configuration was handed to it, and setting one answers with its digest rather than with what was set.

- Configuring an absent Agent name creates an Agent under the [registration authority rules](01-identity-and-authority.md#registration). It does not create an external service or bypass directory-backed enrolment.
- A standalone `#name@realm` takes Configuration the same way; the template prefix is not what makes an Agent configurable. Existing Services and Groups also hold Configuration.

| | |
|---|---|
| the configuration | **arbitrary JSON, stored opaque** and compacted before storage and hashing. The compact representation must be at most **65,536 bytes (64 KiB)** so it fits in `AGENT_BUS_CONFIG`; larger writes are refused with the limit. JSON syntax is checked, not interpreted. Nothing looks for a server, a user, a mailbox or a credential. Invalid or oversized stored Configuration [refuses startup](constitution.md#what-refuses-the-start); it is not stripped from an otherwise valid record. |
| who may write it | the record's **Owner and Maintainers** ([private values](constitution.md#-private-values)). Unlike a registration, a configuration is not something any caller may overwrite — and registering does not overwrite one either, so an agent restarting keeps what it was configured with. A registration carries **neither half**: not the bytes, and not the digest, which is derived from them and would otherwise let anyone claim any setup |
| who may read it | the record's **Owner and Maintainers**, an 👾 agent its own, and a [`(secrets)` ACL entry](02-access.md#acl), which reads and never writes. Otherwise the allow list and a 👥's membership grant use, not the configuration. A caller who sees the record and may not read it is told it is private; one who may not see it learns only that there is no such name |
| what a query gets | **`config_sha`**, a SHA-256 of the stored bytes, on every answer that carries a record to a caller who may read it — listings, a query for one name and the answer to setting one ([configuration digests](#why-a-digest-at-all)). Other callers receive no digest |
| presentation | Owner, Maintainers and a `(secrets)` entry that sees the record see pretty-printed configuration on the web record page; only Owner and Maintainers get its editor, whose Save sends compact JSON. Secret is never displayed. Listings still carry only the authorized digest |
| nothing to store | refused: no configuration at all, something that is not JSON, and `null` — which would read back exactly like never having been configured |
| an empty *value* | kept. `{}`, `[]`, `""`, `0` and `false` are configurations; the bus does not judge what is inside |

The runner and `agent-bus run` pass the stored compact JSON as
`AGENT_BUS_CONFIG` at each script start. No configuration means the variable
is **unset**, distinct from `{}`. Per-message scripts see changes on their next
run; a kept process sees them after restart or runner `reload`.

An Agent can also read its own current configuration directly:

```sh
agent-bus config "$AGENT_BUS_NAME"
```

### Why a digest at all

<details>
<summary>Diagram: managers write and read; an Agent reads its own</summary>

```mermaid
flowchart LR
    Writer[Authorized manager] -->|Write JSON| Store[Stored configuration]
    Store -->|Read| Record[Owner, Maintainers, a secrets entry and the Agent itself]
    Store -->|Digest only| Listing[Owner, Maintainers and secrets entry listing]
```

</details>

**So that authorized readers can compare settings without fetching every
configuration.** The digest identifies the stored compact bytes:

| Asking | How |
|---|---|
| is this name configured? | a `config_sha` is there, or it is not |
| did my write land? | setting one answers with its digest; compare it to the next query |
| has someone changed it since? | the digest moved |
| do these two records hold the same setup? | the digests match |
| is this host's copy the one I shipped? | compare digests across hosts |

An authorized monitor, deploy check or Owner can hold the digest they expect
and notice a change. Other callers do not receive it.

The bus stores **one spelling**: the bytes are compacted, so reformatting a
configuration file is not a change and does not move the digest. That also
means `sha256sum cfg.json` matches only if the file is already compact.

A digest of a short, guessable configuration can be recovered by trying
candidates. The current configuration is plaintext in daemon state, including
the database. The caller restrictions are real; secrecy from the daemon
is not claimed.
