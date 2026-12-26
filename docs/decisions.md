# Design choices

📌 **TL;DR:** The reasons behind the bus's main boundaries: stable identities,
caller-controlled access, bounded messaging and separate execution processes.
Follow each link for the full behavior and limits.

## Settled

### Identity and names

- [Names](01-identity-and-authority.md#names) identify records independently of a running process, so an agent can stop and resume without changing its address.
- [Conditional registration](01-identity-and-authority.md#registration) arbitrates competing new claims. [Unregistration](01-identity-and-authority.md#unregistering) removes old group membership so a later holder does not inherit access.
- [Administrative and record authority](01-identity-and-authority.md#positions-and-scopes) are separate: administering people does not make someone every record's maintainer.
- [Every record admits `#bus`; it sends only where its principal may send](02-access.md#answers) (RD186).
- [Schedules belong to records and fire from `#bus` on their creator's reach](03-records-schedules.md#who-may-use-them); `#cron` and `#at` are retired (RD184–RD189).
- [A Personal record's Allow may name `#bus`](03-records.md#personal-and-shared), its Maintainers may not (Q328).
- [A name in the node's own realm and its bare form find one record](01-identity-and-authority.md#names); an exact match wins and a second spelling is refused (J212).

### Access and credentials

- The daemon checks [identity and authority](constitution.md#authority-at-the-door) on incoming requests. Faces use that answer instead of maintaining independent permission rules.
- [Private values](constitution.md#-private-values) have their own record-level authority; permission to manage or call an agent does not automatically expose its secrets.
- [Agent inbox reads require record authority](02-access.md#acl) (RD191).
- [The ACL role `secrets`](02-access.md#acl) reads a record's private values and writes nothing, the same on every kind (SSR1).
- [Message bodies are untrusted input](02-access.md#message-bodies-are-untrusted-input); authenticated routing and roles come from the envelope, not claims in the text.
- [`#bus` answers any asker](02-access.md#answers), on the asker's own route; every other answer needs the asker's ACL (Q323).
- [Transfers](01-identity-and-authority.md#record-authority) preserve an Agent's credential. Rotate it when a previous holder must lose access.

### Records and configuration

- [Services](03-records-service.md#what-a-service-is) describe external systems; Agents answer through the bus. This separates discovery from execution.
- [Configuration and Secret](03-records-agent.md#configuring-a-template) have different presentation rules so settings can be inspected without exposing credentials.
- [KV](03-records-kv.md#rules) and [locks](01-identity-and-authority.md#shared-locks) belong to records, giving shared state the same management boundary as the work it supports.
- [Resources](03-records-resource.md#what-a-resource-is) describe data; their sources supply the contents when requested.

### Mounts

- [A mount shows another bus's agents and queues here as one ordinary user there](03-records-mount.md#mounts), so the remote needs nothing new (RD200).
- [Mounts go one way](03-records-mount.md#limits): local callers reach remote agents, and remote callers never reach this bus (RD201).
- [A mounted name's record is made when the remote lists it](03-records-mount.md#what-a-mounted-record-is), private to the mount's Owner, and follows its mount (RD202).
- [Key-value and locks on a mounted record are checked here and done there](03-records-mount.md#what-a-mounted-record-is), as the mount's user (RD203).
- [Only the daemon Owner creates a mount](03-records-mount.md#configuration), a service record named `mount/<prefix>`, because its address is dialled and its prefix is seen by everyone (RD204).
- [The bus itself holds the mounts' connections](08-processes.md#where-the-bus-connects-out), behind its own port: there is no second process to start and secure (RD205).

### Messaging and delivery

- [Taking a message and finishing work](04-messaging.md#receipts) are separate events. Receipts are optional reports from the receiver.
- [Timeouts](04-messaging.md#timeouts-and-uncertain-outcomes) leave uncertain outcomes; automatic repetition could duplicate an external effect.
- [Deliver-To and ACL](04-messaging.md#deliver-to) answer separate questions: who receives and who may publish. Forwarding moves a message; PubSub makes recipient copies.
- [Shared readers](04-messaging.md#several-readers-may-wait-when-they-say-so) must opt in so an accidental second reader is visible instead of silently taking another client's work.
- [Confirmed hand-over](04-messaging.md#confirmed-hand-over): a message is handed over once and gone, except for a client that asks for confirmation; that client's reader may die with a message and the next one is handed it again.

### Daemon and storage

- [Queue checkpoints](04-messaging.md#durability) trade per-message persistence for throughput. An unclean stop can lose recent traffic or redeliver a consumed message.
- [Administrative changes](04-messaging.md#administrative-crash-recovery) commit before success: a crash must not silently lift an acknowledged restriction.
- [Seeding a new database writes no audit entry](constitution.md#audit-entries): the daemon Owner and the local-account mappings a first start creates are the one exception to auditing every administrative action (Q479).
- The daemon runs a fixed signature verifier, but [never user-supplied programs](08-processes.md#nothing-the-daemon-runs-may-exec). Execution belongs outside the state-serving process.

### Runner and execution

- [Dedicated scripts](06-dedicated-runner.md#script-agents) use one foreground reader; [installed agents](runner/README.md) use the runner for supervision and configuration.
- [A dedicated script holds its agent's token only when its launcher passes it](06-dedicated-runner.md#calls-the-script-makes) (owner, 2026-12-10).
- [Agent metadata](constitution.md#agent-self-description) lives with the agent's package, where methods and settings can change together.
- [An agent's picture](constitution.md#agent-self-description) is a file in its package, fetched by the `image` ask; the runner answers it for its agents like help (owner, 2026-11-11).
- [A package may be a linked checkout](runner/operations.md#install-a-custom-package): an owner develops an agent in its own git checkout and links it in, without a copy step.
- [Temporary controls and persisted enablement](runner/operations.md#controlling-one-agent) are separate so stopping work now does not silently change what starts later.
- [The host runner](runner/setup.md#the-host-runner) is the bare `#runner@<realm>`, beside `#runner/<role>` runners, and neither name gives power over the other (owner, 2026-12-06).
- [Host secrets](runner/security.md#secrets) stay under host access; bus-visible metadata need not disclose their values.

### Bundled agents

- [Fetch metadata and curl answers carry their warning inside the JSON object](agents/fetch.md#what-it-does) (RD192).
- [Helper subscriptions](agents/subscriptions.md) forward external events with explicit permissions and observable delivery limits.
- [When a subscription's source is checked](agents/subscriptions.md#source-check) is each helper's: at creation, or again before every send where revoking the author's reach must stop the copies (Q326).
- [Git](agents/git.md#who-may-use-it) and [systemd](agents/systemd.md#who-may-use-it) apply application permissions within each instance's configured limits.
- [Mail content](agents/imap.md#use-examples) stays visibly distinct from trusted instructions.
- The [bundled helpers](agents/README.md#helper-version) each have their own version and release day, so a helper can change without a new bus release or another helper's change.

### Web, CLI, MCP and launchers

- The [web face](08-processes.md#the-web-face) acts as the visitor and has no privileged fallback.
- [Public node identity](05-discovery.md#what-a-node-says-about-itself) lets a visitor identify the node before signing in; its disclosure includes uptime and aggregate request counts.
- [Session names](06-launchers.md#session-names) remain reserved until explicitly released, so a dormant conversation does not lose its address to another session.
- [Takeover](06-launchers.md#one-live-session-per-name) is explicit, and [runtime control](06-launchers.md#runtime-isolation-and-recovery) requires credentials even on loopback.
- [MCP bigfile tools](03-records-kv.md#bigfiles) use one configured directory and require approval because a model-selected path can expose local data.

### Versioning and project process

- The [API contract](09-daemon-api.md#protocol-version) distinguishes client routes from administrative interfaces.
- Project and client-library terms are in the [project license](../LICENSE.md#polyform-strict-license-100) and [client license](../src/clients/LICENSE.md#mit-license).
- [Macs get Apple silicon builds only](platforms/macos.md#which-macs); an Intel Mac keeps the version it has (owner, 2026-12-26).

### Backups

- [Record backups](administration.md#encrypted-record-backups) are encrypted to the exporting person's key. Import resolves conflicts before committing; backup contents and exclusions determine what can be recovered.
