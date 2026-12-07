# Version comparison

Release stages, in order. Each section describes the major change from the preceding stage; the linked plans own scope and status. Program release numbers follow [shared versioning](../CLAUDE.md#versioning), and individual shipped changes belong in the changelog for their release line: the current stable [1.1](../CHANGELOG.1.1.md#changelog-11), the closed [1.0](changelogs/CHANGELOG.1.0.md#changelog-10), and the closed development [0.9](changelogs/CHANGELOG.0.9.md#changelog-09), [0.8](changelogs/CHANGELOG.0.8.md#changelog-08), [0.7](changelogs/CHANGELOG.0.7.md#changelog-07), [0.6](changelogs/CHANGELOG.0.6.md#changelog-06) and [0.5](changelogs/CHANGELOG.0.5.md#changelog-05) kept here.

Credential lifetime follows the same [manual-change policy](../docs/02-access.md#token-lifetime) throughout these stages; future encryption does not introduce scheduled token retirement.

## MVP

**A bus other people can install and share.** Released on the 0.8 line, complete 2026-09-23: independent caller identity with enforced access, write-through storage, a web face and a process split, packaged for a fresh host ([MVP scope](done/R0.8-MVP/README.md#scope), [completion](done/R0.8-MVP/DONE.md#done--mvp)). Follow-up is [constitution conformance](done/R0.8-MVP/TODO.md#constitution-conformance).

| Major change | What it gives users and operators | Status and detail |
|---|---|---|
| **Shared-host identity and access** | Users become distinct callers; the daemon limits both discovery and use to their authority | Built: [credentials](../docs/02-access.md#what-a-call-carries), [ACL](../docs/02-access.md#acl) |
| More reliable work handling | Callers receive clearer completion signals, stale work can be skipped, and reader pools can share an inbox | Built: [messaging](../docs/04-messaging.md#durability) |
| Publish to recipients | 📣 delivery expands from competing consumers to fan-out into recipient inboxes | Built: [Deliver-To](../docs/04-messaging.md#deliver-to) |
| **Recovery across restarts** | Registry and waiting work can return after a restart, within the documented loss window | Built: [durability](../docs/04-messaging.md#durability) |
| Operational visibility | Operators can inspect permitted records, backlog, losses and message activity through a signed-in dashboard | Built, as the TypeScript web face under its own unit from 0.8.50: [dashboard views](../docs/05-discovery.md#what-it-shows) |
| **Installation and privilege separation** | The daemon gains a managed installation; separate processes and optional script confinement narrow responsibilities | Built and accepted on fresh hosts: [setup](R1.0-Release/done/rc-linux-installation.md), [stage gate](done/R0.8-MVP/TODO.md#installed-stage-gate) |
| Usable runtime integrations | Packaged integrations and smart launchers make the existing adapters usable from a fresh installation | Built and accepted on fresh hosts: [integration delivery](../docs/06-launchers.md#adapters), [launchers](../docs/06-launchers.md#smart-launchers) |
| Trusted people and record descriptions | Maintainer-controlled profiles and a description on every record make the registry more useful to people and agents | Built: [person records](../docs/01-identity-and-authority.md#users-and-profiles), [agent description](../docs/03-records-agent.md#agent-templates); generated method information moved to [R1](R1.0-Release/done/method-metadata.md#method-metadata) |
| Encrypted transport between hosts | The daemon's port answers TLS beside plain HTTP when setup turns it on; clients pin a self-signed certificate by fingerprint | Built 0.8.60: [TLS](../docs/02-access-remote.md#over-https) |
| Release identification | Programs report a consistent release identity, and running processes expose operational context | Built: [build information](../.claude/docs/deployment.md#build-information), [process titles](../docs/08-processes.md#process-titles) |

The trust boundary: the daemon can read message bodies and stored configuration ([current trust boundary](../docs/02-access.md#trust-boundary)).

## R1

**An installable bus with managed agents and shared extensions.** The stable 1.0 line is published; [publication evidence](R1.0-Release/done/release-1.0-publication.md#published-release) records the artifacts and installation checks. Roles, locks, key-value storage, Resource records, method metadata, clients and the runner are delivered. Remaining work stays in the [R1 TODO](R1.0-Release/TODO.md#objective); shipped updates are in the [1.0 changelog](changelogs/CHANGELOG.1.0.md#changelog-10). New identity and encryption remain [R2.0](#r20).

| Major change from MVP | Result | Owning design |
|---|---|---|
| Record-defined roles | Built: a record states what its caller may do, and the daemon resolves but never interprets it | [Roles](../docs/03-records-agent.md#roles) |
| **Managed agent lifecycle** | Built: agents are managed deployments with installation, status, restart and kept-process behavior | [Runner](R1.0-Release/runner-implementation.md#what-the-runner-does), [long-lived agents](R1.0-Release/runner-implementation.md#long-lived-agents) |
| Distributed work and coordination | Pending: workers serving a shared name across hosts; built: shared locks coordinate work through the bus | [Pools](R1.0-Release/runner-implementation.md#one-name-on-many-hosts), [locks](R1.0-Release/done/locks.md#shared-locks) |
| **Installable distributions** | Published npm packages, release archives and a container image | [Release artifacts](R1.0-Release/distribution.md#release-artifacts), [publication](R1.0-Release/done/release-1.0-publication.md#published-release) |
| Broader clients | Built: client libraries in six languages, sharing one protocol contract | [Clients](../src/clients/README.md#what-you-get) |
| Resource records | Built: an MCP Resource becomes a registry record kind the bus connects to rather than stores | [Resource records](R1.0-Release/done/resources.md#resource-records) |
| Shared state | Built: per-record key-value storage and shared locks coordinate work through the bus | [Key-value store](R1.0-Release/done/kv.md#per-record-storage), [shared locks](R1.0-Release/done/locks.md#shared-locks) |

Bundled integrations and the composed RAG app have their own [scope](R1.0-Release/agents.md#what-moved-and-what-r1-adds) and [RAG plan](R1.0-Release/rag/README.md#rag-service). Their remaining acceptance is separate from publication of the bus.

## R1.1

**Web Face AI assistant, streaming, macOS and runner backups.** See the [R1.1 scope](R1.1/README.md#scope).

| Major change from R1 | Proposed result | Owning design |
|---|---|---|
| Web Face AI assistant | Use an AI session from the dashboard | [Web Face chat](R1.1/ai-setup.md#web-face-chat) |
| Streamed answers | Long answers can stream once their protocol contract is agreed | [Streaming](R1.1/streaming.md#streaming) |
| macOS support | Use the bus on macOS | [macOS plan](R1.0-Release/macos.md#macos) |
| Deployment recovery | Recover deployment configuration from an encrypted backup | [Backup contract](R1.1/backups.md#backing-it-up) |

## R1.2

**Make the platform useful out of the box with a catalogue of ordinary agents.** R1.2 proposes tools that use the operating mechanisms, adds the catalogue to the image and improves agent-to-agent and person-facing workflows. Stage extensions are not started; catalogue entries already built are marked in the catalogue. Entries use the ordinary agent interface, while other extensions may require daemon work ([R1.2 scope](R1.2/README.md#scope), [prerequisites](R1.2/TODO.md#objective)).

| Major change from R1.1 | Proposed result | Owning design |
|---|---|---|
| Windows CLI client | Run the Go client and its launchers on Windows | [Windows CLI](R1.2/windows-cli.md#windows-cli-client) |
| MCP agents | Discover agents that answer with an MCP tools list | [MCP agents](R1.2/mcp-agents.md#mcp-agents) |
| Additional storage backends | Select MySQL or PostgreSQL as an alternative to SQLite | [Backends](R1.2/storage.md#backends) |
| Richer operations | Health, load history, deployment controls and record origin extend the MVP's current-state view | [Dashboard extensions](R1.2/discovery.md#dashboard-extensions), [reload](R1.2/operations.md#reload) |
| Peer registry | Peer nodes can exchange registry records | [Peer registry](R1.2/registry.md#registry-sync) |
| Runner hardening | Deferred runner safety and isolation work | [Hardening proposal](R1.2/runner-hardening.md#runner-hardening-proposal), moved from R1.1 |
| Additional chat integrations | Discord and Google Chat; Google Chat requires a corporate Workspace account | [Discord](R1.2/discord.md#discord-agent-b27a), [Google Chat](R1.2/google-chat.md#google-chat-agent-b27b) |
| **Bundled useful agents** | Teams can deploy existing tools instead of first writing every integration themselves | [Catalogue](R1.2/services.md#the-catalogue) |
| An ordinary extension path | Bundled tools exercise the same interface available to independently written agents | [Catalogue contract](R1.2/services.md#rules-they-all-obey) |
| **Catalogue distribution** | The image gains useful agents already installed | [Image](R1.2/image.md#the-image) |
| Agent-to-agent credentials | A running agent can obtain a destination-scoped credential without a person at a keyboard | [Agent credentials](R1.2/access.md#agent-to-agent) |
| Registry housekeeping | Incidental records can expire while deliberately retained and actively served records remain | [Record lifetime](R1.2/records.md#how-long-a-record-lives) |
| Reaching people | Contact preferences and ordinary delivery agents can route messages and operational alerts to humans | [Contact routes](R1.2/people.md#how-to-reach-a-person), [alerting](R1.2/services.md#the-bus-watching-itself) |

Peer authenticity and clocks are open in [R1.3](R1.3/QUESTIONS.md#peer-registry). Catalogue selection, shared-state authority and contact visibility still have [open choices](R1.2/QUESTIONS.md#open-questions). The separate upstream integration request remains an [external dependency](R1.2/README.md#external-dependency).

## R1.3

**Use experience with real tools to decide where shared state, agent identity and daemon responsibilities should live.** R1.3 is exploratory and unscheduled. Its potential changes are architectural choices to evaluate after the catalogue exists, not a committed feature bundle ([R1.3 scope](R1.3/README.md#scope), [research objective](R1.3/TODO.md#objective)).

| Potential major change after R1.2 | What is being evaluated | Owning question |
|---|---|---|
| **Independent agent identity and shared state** | How agents obtain their own key and share secrets or mutable state, including whether the storage provider must be unable to read it | [Agent identity and state](R1.3/exploration.md#shared-secrets-and-a-kv-with-locks) |
| **Daemon components as ordinary agents** | Whether some built-in responsibilities should move behind the same agent interface as the catalogue | [Component placement](R1.3/exploration.md#whether-the-daemons-own-parts-become-agents) |
| Peer registry trust | Record authenticity and clock authority; the location of the whole registry plan is still undecided | [Peer registry questions](R1.3/QUESTIONS.md#peer-registry) |
| Cross-provider person linkage | How separately authenticated principals can be established as the same person | [Identity linkage](R1.3/QUESTIONS.md#identity-linkage) |

## R2.0

**Keep useful ideas visible without assigning them a release.** R2.0 holds unassigned ideas; it is not a scheduled version. Its proposals become release work only after an owner chooses scope and dependencies ([R2.0 topics](R2.0-Future/README.md#topics)).

| Direction | Potential change | Owning proposal |
|---|---|---|
| **Distributed identity and policy** | Identity administration can span deployments, with richer organizational access decisions | [AUTH](R2.0-Future/auth.md#bundle) |
| **A stronger trust boundary** | Credentials can be limited to their destination, and endpoint encryption can keep bodies unreadable to the bus | [Scoped credentials](R2.0-Future/access.md#token-scope), [encryption](R2.0-Future/access.md#encrypted-sessions) |
| Paid agents | Add charging and balance enforcement around routed use | [Billing](R2.0-Future/billing.md#billing-role--future) |
| Additional identity and public lookup | Broaden identity sources or expose a public directory, subject to their distinct access decisions | [Directory integration](R2.0-Future/ldap-ad.md#one-source-not-two), [public directory](R2.0-Future/public-directory.md#a-public-directory-of-people-and-their-keys) |
| Storage alternatives | Reconsider persistence, encryption at rest and replication after evaluating the actual engine properties | [Storage](R2.0-Future/storage.md#storage) |
| Additional adapters and diagnostics | Extend host/runtime support and troubleshooting as concrete needs arise | [Candidates](R2.0-Future/FUTURE.md#candidates), [debug tracing](R2.0-Future/debug.md#debug-mode) |
