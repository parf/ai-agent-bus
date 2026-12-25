# R1.2 decisions

## Recorded decisions

Migrated 2026-09-13. Related historical rows are consolidated by their owning decision topic; original dates were not recorded consistently. An indexed target may still be pending implementation. The linked substance wins.

| Decision topic | Substance | Earlier rows |
|---|---|---|
| M.6b a runner is an agent: the same registration, ACL and ownership; any person can run runners, the Owner may register one for another person, and a runner serves only its Owner's agents | [edge runners](runner.md#edge-runners) | Owner, 2026-12-09, through #ab-ceo: "any person can run runners", "runner is just an agent" |
| M.6b an edge runner is `#runner@<host>`, the `@` part naming its box; `/` is for instances; its sandboxed agents reach the remote bus through a runner-owned relay socket, never their own network | [edge runners](runner.md#edge-runners), [task](TODO.md#runner-extensions) | Owner, 2026-12-09, through #ab-dir; replaces RD34 |
| RW15 runner logs: a managing `logs <agent>` runner call answers the agent's last 200 lines or 64 KiB of stderr, whichever is smaller, masked by the runner's existing secret filter; the Web Face shows it on the agent page | [task](TODO.md#runner-web-additions), [runner call](../../docs/runner/operations.md#one-agents-recent-stderr-over-the-bus) | Owner, 2026-12-09, through #ab-dir |
| Runner hardening (M.14) and Q276–Q280 move from R1.1 to R1.2, keeping their IDs | [Runner hardening proposal](runner-hardening.md#runner-hardening-proposal), [task](TODO.md#runner-hardening), [questions](runner-hardening.md#questions) | Owner, in chat to #ab-ceo, 2026-11-06 ~10:45: "Runner hardening => postpone to R.1.2" ([quoted](QUESTIONS.md#runner-hardening)) |
| Discord (B.27a) moves from R1.1 to R1.2; its code stays on main and releases leave it out | [Discord plan](discord.md#discord-agent-b27a), [task](TODO.md#discord) | Owner, 2026-11-05: "discord => 1.2" |
| Google Chat needs a corporate Google Workspace account; a personal account cannot host it, and the Cloud project, app and service account are created in that organisation when it exists (Q247, Q248) | [Google Chat plan](google-chat.md#proposed-methods-for-approval) | Owner, 2026-11-06: "we need corp acct. cant use personal"; Q248: "see q247" |
| TTS (an audio file) and Transcribe are built ahead of the stage on Deepgram; Say speaks on the host's speakers | [catalogue](services.md#the-desk-screen-sound-and-speech) | Owner, 2026-11-24: Deepgram key given; "say + transcribe on Deepgram"; "rename say to tts … say should do real say - like from my sound card" |
| SSR1 read-only secrets are granted as an ACL role, `user(secrets)` or `@group(secrets)`, on the record's own ACL; groups may hold it | [service secrets](service-secrets.md#direction), [task](TODO.md#read-only-service-secrets) | Owner, 2026-12-14, to #ab-dir: "granted as our usual ACL role: user(role) ; group(role)" |
| How to reach a person | [definition](people.md#how-to-reach-a-person) | D23, D159 |
| Agent to agent | [definition](access.md#agent-to-agent) | D62 |
| How long a record lives | [definition](records.md#how-long-a-record-lives) | D130, D131, D132 |
| External services and their secrets | [promoted to MVP](records.md#external-services-and-their-secrets) | 2026-09-18 owner decision: an external record is inert and holds secrets. Moved into current scope the same day as the `service` kind; R1.2 keeps only the storage mechanics of Q73 |
| Slack is one agent, both ways; a subscription is added, edited and deleted only by whoever controls its destination (Q176), or by `#slack`'s own Owner and Maintainers (Q177) | [Slack agent](done/slack/README.md#subscriptions-authority-errors) | 2026-10-17 owner decisions; revises two catalogue rules for Slack. Superseded the same day, in turn: only `#slack`'s `owner` or `maintainer` changed subscriptions; then the creator or those roles |
| Rules they all obey | [definition](services.md#rules-they-all-obey) | D145, D146, D147, D154 |
| For the agents themselves | [definition](services.md#for-the-agents-themselves) | D148, D149, D150 |
| Agent runtimes | [definition](services.md#agent-runtimes) | |
| The first tools built are Declared record state, then Nobody is reading | [Declared record state](records.md#down-and-retired), [Nobody is reading](records.md#coming-back-in-a-moment-is-not-one-of-them), [next step](TODO.md#next-step) | Owner, 2026-12-09: "decide yourself"; chosen 2026-12-09 |
| Reader-less calls have a grace period (U1) | [call wait](records.md#coming-back-in-a-moment-is-not-one-of-them) | Owner, 2026-12-09 |
| Send results include the reader count (U2) | [send result](records.md#coming-back-in-a-moment-is-not-one-of-them) | Owner, 2026-12-09 |
| Reader notices describe the instant and exclude mounts (U3) | [reader notice](records.md#coming-back-in-a-moment-is-not-one-of-them) | Owner, 2026-12-09 |
| `down` is today's inactive record status, renamed in the store; it answers `409` and is listed with its state, replacing the hidden, no-such-entity answer | [down and retired](records.md#down-and-retired) | Owner, 2026-12-09, through #ab-ceo |
| The daemon Owner keeps its management override over a declared state, as for reactivating today | [down and retired](records.md#down-and-retired) | Owner, 2026-12-09, through #ab-ceo |
| The declared state is set by the existing status edit: `active`, `down` or `retired` | [down and retired](records.md#down-and-retired) | Owner, 2026-12-09, through #ab-ceo |
| A retired record is listed with its state and refuses with `410` | [down and retired](records.md#down-and-retired) | Owner, 2026-12-09, through #ab-ceo |
| One contract for the set | [definition](services.md#one-contract-for-the-set) | D151, D152, D153 |
| The bus watching itself | [definition](services.md#the-bus-watching-itself) | D155, D156 |
| People and the world outside | [definition](services.md#people-and-the-world-outside) | D157, D158, D167 |
| Data | [definition](services.md#data) | D160, D161, D162 |
| Scope | [definition](README.md#scope) | D163, D164 |
| Reading the box | [definition](services.md#reading-the-box) | D165 |
| Other buses | [definition](services.md#other-buses) | D166 |
| R1.1 narrowed to four items; the rest moved here | [Retained scope](../R1.1/README.md#scope); [R1.2 scope](README.md#scope), [tasks](TODO.md#objective) and [questions](QUESTIONS.md#open-questions) | Owner 2026-12-02 |
| Q268, Q178 MCP: hand-write the Go face's small JSON-RPC part; the runner adds the `mcp` tag | [resolved](resolved.md#Q268) | Owner, 2026-11-05 |
| Windows CLI client: a client-only `agent-bus` build for Windows in R1.1; reverses the 2026-10-19 "no windows" for that build alone | [windows CLI](windows-cli.md#windows-cli-client), [WIN.1](TODO.md#windows-cli-client) | 2026-10-30 owner instruction; reverses 2026-10-19 "no windows, mac/linux" ([R1 platforms](../R1.0-Release/TODO.md#objective))
| Windows client state: the CLI writes only its reply-context cache under the user's cache directory and needs no state directory or lock file; the keeper's file-name encoding is dropped | [files the client writes](windows-cli.md#files-the-client-writes-and-reads) | 2026-10-30 owner answer (was Q261: "what files? it is a simple client") |
| Windows `agent` (keeper) and `run` left out of the build, with a refusal | [what stays out](windows-cli.md#what-stays-out) | 2026-10-30 owner answer (was Q262) |
| Windows real-daemon run (WIN.1b): the owner provides a Windows server when it is due; the team then asks `#ab-ceo` through the lead | [testing](windows-cli.md#testing-without-a-windows-box) | 2026-10-30 owner answer (was Q263) |
| Windows launchers `ab-claude` and `ab-codex` ship in R1.1 with the CLI, with reduced features | [launchers on Windows](windows-cli.md#launchers-on-windows) | 2026-10-30 owner answer (was Q264, changed from "MCP face later") |
| Windows launchers are in Go with no bun on Windows, as one module meant for every OS so the later Linux and macOS move reuses it (replaces the bun-launchers option) | [launchers on Windows](windows-cli.md#launchers-on-windows) | 2026-10-30 owner answer (was Q267) |
| Windows `--take-over` is refused with a message | [the Go module](windows-cli.md#the-go-module) | 2026-10-30 owner answer (was Q265) |
| Windows launchers: `ab-claude`, `ab-codex`, and `ab-opencode` because OpenCode runs on Windows | [which runtimes](windows-cli.md#which-runtimes) | 2026-10-30 owner answer (was Q266) |
| The Linux and macOS switch to the Go client is R1.2 work; Linux keeps bun until then | [R1.2 item](TODO.md#go-only-client) | 2026-10-30 owner instruction |
| Light client: one backend per user, started on demand, for the `ab-*` commands, with very small connectors for channels and apps | [the shape](light-client.md#the-shape), [tasks](TODO.md#light-client) | Owner, in chat to #ab-ceo, 2026-12-22: "one on-demand started backend service for ab-* commands + super lightweight connectors to it for channels/apps/..." |
| Q480 The light client is in Go, backend and connectors, for now | [language](light-client.md#language), [resolved](resolved.md#Q480) | Owner, 2026-12-22 |
| Q481 The light client comes to Linux and macOS first, Windows later; revises the 2026-10-30 order | [stages](light-client.md#stages), [resolved](resolved.md#Q481) | Owner, 2026-12-22, relayed by #claude/parf-home |
| One sign-in layer is R1.2 work, all parts in parallel, sign-in through the bus by OIDC first in importance; mdhouse, memex and TaskTrail drop their own users and groups | [plan](sign-in/README.md#one-sign-in-for-everything), [order](sign-in/README.md#order-of-work) | Owner, 2026-12-25 |
| A person who leaves gets a closed sign-in, not a ban: everything they set up keeps working | [closed sign-in](sign-in/leaving.md#closed-sign-in) | Owner, 2026-12-25 |
| An LDAP group and its bus mirror are one group, created by itself, with bus-only additions | [groups](sign-in/ldap.md#groups) | Owner, 2026-12-25 |
| A program learns only the groups an administrator marked for it | [what it learns](sign-in/through-the-bus.md#what-the-program-learns) | Owner, 2026-12-25 |
| Q475 An outside account gets in by an administrator's rule or by mapping to a User created by hand; LDAP people appear by themselves | [who gets in](sign-in/outside.md#who-gets-in), [resolved](resolved.md#Q475) | Owner, 2026-12-25 |
| Q482 Every session reaches the light client backend through a local connector over the Unix socket, no network port | [backend rules](light-client.md#rules-for-the-backend), [resolved](resolved.md#Q482) | Owner, 2026-12-22 |
| Additional storage backends assigned to R1.1 | [storage](storage.md#backends) | 2026-09-20 owner instruction; implement SQLite first in 0.7 |
| Registry sync | [definition](registry.md#registry-sync) | D79 |
| Dashboard extensions | [definition](discovery.md#dashboard-extensions) | D243 |
| Cron and at become bus core: any agent keeps its own crons and ats, the web gets Crons and Ats pages with tag filtering and counts (also on KV), agent pages show schedules like KV, and all existing functionality is supported; the approach and open choices are Q379–Q388 | [cron and at in the core](../R1.0-Release/cron-in-core.md#cron-and-at-in-the-core) | Owner, 2026-11-06 ~14:00: "#cron and #at must be converted from agents to bus core functionality; any agent can setup own crons/at at will. Create separate doc, come with ideas and questions. Our web interfaces should have new items - crons / ats (left) - show all / filter - similar as we do for KV (please add tag filtering/counting for all 3), and show on agent pages - again - same way as we do for KV. Create README TODO Questions doc (maybe combined doc, because its mostly internal re-structure). All our existing functionality will be supported." |
| Cron and at: a firing is a queued message, so only the daemon's own downtime needs a missed-run rule; the rate floor is one second; the entry cap is about 10k | [cron and at in the core](../R1.0-Release/cron-in-core.md#cron-and-at-in-the-core) | Owner, 2026-11-06 14:05: "yes, but we have queues, which makes this much easier"; "no more than once/second looks reasonable; if you need more often, you surely don't need cron / at, write it yourself"; "setup reasonable limit of entries, like 10k" |
| Cron and at: one schedule object (an at is a one-shot schedule; Crons and Ats are two web views of it); the `#cron` and `#at` agents are removed when the core ships, with no data to migrate and no proxy period | [cron and at in the core](../R1.0-Release/cron-in-core.md#cron-and-at-in-the-core) | Owner, 2026-11-06 14:08: "good idea"; then: "we have no crons / at now" |
| Cron and at: built now in R1.1; schedules on agents, queues and pubsubs; caps per record of 100 recurring and 10 000 one-shots; the owning record's tags on KV, Crons and Ats; a schedule goes with a short-lived name, with a warning | [questions](../R1.0-Release/cron-in-core.md#questions) | Owner, 2026-11-06 19:20: Q379 "now"; Q382 "agent, queue, pubsub; only ones who can receive message"; Q384 "100 for cron / per record; 10k for AT / per record"; Q387 and Q389 the recommended options |
| Cron and at: the alerts and warnings a schedule raises, with the web's problem states | [Q390](../R1.0-Release/cron-in-core.md#q390) | Owner, 2026-11-06 19:12: every item ticked, the recommended rows agreed: "agree" |
| Q353 mdhouse gets its own `#rag/mdhouse` on its runner (here the user-account runner), owned and used by mdhouse as an external user would; on this one-account node parf stays Owner and mdhouse is Maintainer | [resolved](resolved.md#Q353) | Owner, 2026-11-06 |
| Q377, Q378 mdhouse's `#rag/mdhouse` uses the shared `#voyage` and `#ai`, admitted on their allow lists; no own keys | [resolved](resolved.md#Q377) | Owner, 2026-11-06 |
| Q376 mdhouse's RAG stores through a `#qdrant/mdhouse` proxy to the existing Qdrant server, collection `rag_mdhouse` | [resolved](resolved.md#Q376) | Owner, 2026-11-06 |
| Q391 `#ai` stays open to every caller (`*`) for now | [resolved](resolved.md#Q391) | Owner, 2026-11-06 |
| Q354 `#ai`'s default image model is `google/gemini-3.1-flash-image` | [resolved](resolved.md#Q354) | Owner, 2026-11-06 |
| Q359 `#rag` rerank stays off until mdhouse asks for it | [resolved](resolved.md#Q359) | Owner, 2026-11-06 |
| Q356 New keys from the owner replace the dead ones; old key backups deleted | [resolved](resolved.md#Q356) | Owner, 2026-11-06 |
| Q395–Q398, Q401 Each agent ships its own image; the web reads it from disk, else asks the agent, which the runner answers from the package like `help`; nothing on the bus generates one | [agent images](agent-images.md#how-the-web-gets-it), [resolved](resolved.md#Q395) | Owner, 2026-11-11 |
| Q400 The bundled pictures share one house style, made with the best image model `#ai` offers; the owner OKs the cost | [agent images](agent-images.md#rules), [resolved](resolved.md#Q400) | Owner, 2026-11-11 |
| Q393 Every bundled agent starts its own version at 1.0.0, with a changelog note; `#rag` keeps its app line | [resolved](resolved.md#Q393) | Owner, 2026-11-07 |
| Q394 An outside agent with no `version` shows none: the field is absent from help and the web | [resolved](resolved.md#Q394) | Owner, 2026-11-07 |
| Q5 moved to R1.3 | [R1.3 decisions](../R1.3/DECISIONS.md#recorded-decisions) | |
| FileScan and DBSync decisions moved to R1 with their plans, 2026-11-11 | [R1 decisions](../R1.0-Release/DECISIONS.md#recorded-decisions) | |
| Q339 `#imap` keeps the per-delivery subscription check; only `#eventlog` and `#logwatch` check at creation | [resolved](resolved.md#Q339) | Owner, 2026-11-06 |
| Q336 The root runner (RT19) replaces the standalone starter; a default policy that protects other agents' data is wanted for it and for a user's runner | [resolved](resolved.md#Q336), [root runner](root-runner.md#what-the-starter-is-today) | Owner, 2026-11-06: "replaced it" |
| Q72 The single front door (one port, a public homepage, sign-in under `/admin/`, an on-demand Bun admin) is rejected | [resolved](resolved.md#Q72), [archive](../done/decisions-archive.md#web-cli-mcp-and-launchers) | Owner, 2026-11-06: "NO - reject this idea; lots of troubles for no gain" |
| Q337 `#ai` defaults to `anthropic/claude-haiku-5.5` (its Configuration `model`) | [resolved](resolved.md#Q337) | Owner, 2026-11-05 |
| Q326, Q328 Subscriptions: one rule everywhere (source checked at creation); a Personal agent may list `#bus` in its Allow | [resolved](resolved.md#Q326) | Owner, 2026-11-05 |
| Q281–Q284, Q286, Q287 IMAP large transfer: chunked calls, bounded staging, caller-built mail, optional hash, base64 windows | [resolved](resolved.md#Q281) | Owner, 2026-11-05 |
| Q332 An `agent.d` package may be a link to its checkout | [resolved](resolved.md#Q332) | Owner, 2026-11-05: "i place symlink; i do git pull there" |
| Every agent has its own SemVer and a `released` in its `agent.json`; the pack version is only deploy bookkeeping (revises Q331) | [agent versions](agent-versions.md#rules), [AV.1](TODO.md#agent-versions) | Owner, 2026-11-06 |
| Q333 AI agent images: only `#ai`'s Owner and Maintainers may generate them, stored in `#ai`'s own bigfile record with a 24-hour expiry; reference images by URL or inline | [T-36](TODO.md#ai-agent-methods) | Owner, 2026-11-05: "OK for #ai bigfile" |
| A calendar agent (CAL.1: add, edit, delete, subscribe, smart queries from a cache) is an R1.1 placeholder; no plan or code until the owner approves one | [CAL.1](TODO.md#calendar) | Owner, 2026-11-03 11:04 |
| Q191: agent status only on its own page, no mass polling or `ab_ls` status; web restart on `failed` only | [RT23 proposal](agent-capabilities.md#proposal) | Owner, 2026-11-01; [decision](../R1.0-Release/DECISIONS.md#recorded-decisions) |
| RT23 Q-a: packaged agents declare extra asks | [Agent capabilities](agent-capabilities.md#proposal) | Owner, 2026-12-09 |
| RT23 Q-b: help declares extra asks without a package | [Agent capabilities](agent-capabilities.md#proposal) | Owner, 2026-12-09 |
| RT23 Q-c: no declaration means help only | [Agent capabilities](agent-capabilities.md#proposal) | Owner, 2026-12-09 |
| M.14 and Q276–Q280 moved from R1.1 to R1.2 (they moved from R1 to R1.1 on 2026-11-01), keeping their IDs | [Runner hardening proposal](runner-hardening.md#runner-hardening-proposal), [task](TODO.md#runner-hardening), [Q276–Q280](runner-hardening.md#questions) | Owner, in chat to #ab-ceo, 2026-11-06 ~10:45: "Runner hardening => postpone to R.1.2" ([quoted](QUESTIONS.md#runner-hardening)) |
| Discord (B.27a) moved from R1 to R1.1; its code stays on main and the R1 bundle and archives leave it out | [plan](discord.md#discord-agent-b27a), [task](TODO.md#discord) | 2026-10-30 owner instruction: "move discord to 1.1" |
| Discord uses the gateway with the message-content intent on, and has no `users` or `user` methods (RD172, settles Q241, Q242 and Q243) | [plan](discord.md#decided) | #ab-dir, 2026-10-30 |
| Startup seeding is a stated, linked exception to the audit rule (Q479) | [resolved](resolved.md#Q479) | Owner, 2026-12-18 |
| `#ai` on Bedrock: cost from a Configuration price table, AWS keys in the record Secret or the runner env file, Bedrock's own model IDs (Q476–Q478) | [decided](ai-bedrock.md#decided) | Owner, 2026-12-18 |
| The MCP latest-only switch (K.37) postponed to R1.1, waiting for Codex and OpenCode | [K.37](TODO.md#mcp-latest-revision) | 2026-10-16 owner instruction |

## Dashboard scope revision

| Date | Decision | Why | Substance |
|---|---|---|---|
| 2026-09-13 | Optional dashboard additions in R1.1 | Owner confirms required/optional split | [dashboard extensions](discovery.md#dashboard-extensions) |

## Federation

Chaining was retired on 2026-11-12 and replaced by the [upstream mount](../R1.0-Release/federation.md#upstream-mount) ([RD179](../R1.0-Release/DECISIONS.md#recorded-decisions)); history is in the [decision archive](../done/decisions-archive.md#federation).

## Declared record state

| Date | Decision | Why | Substance |
|---|---|---|---|
| 2026-09-15 | Two declared states: down and retired | *Not today* and *not ever* are different instructions to a caller | [down and retired](records.md#down-and-retired) |
| 2026-09-15 | A full inbox answers `429`, leaving `503` to the service alone | *The reader is behind* and *the service is restarting* are different problems with different owners; the counted reason `full` is unchanged | built in MVP: [overflow](../../docs/04-messaging.md#overflow) |
| 2026-09-15 | Briefly unavailable is not settable; a service returns it over the protocol | Only the thing restarting knows it is, and a record marked so is stale the moment nobody updates it | [coming back in a moment](records.md#coming-back-in-a-moment-is-not-one-of-them) |
| 2026-09-15 | `down` is the record already called disabled, not a state beside it | One behaviour with two names would be two truths about one thing | [down and retired](records.md#down-and-retired) |
| 2026-09-15 | No declared state answers `500` | Down is deliberate and a 500 is the daemon saying it broke; the two are opposite claims, and a 500 is uncounted as a refusal | [down and retired](records.md#down-and-retired) |
| 2026-09-15 | Down answers `409` and retired `410`; briefly unavailable is the service's own `503` | A code a caller acts on without parsing a header; `409` is what a disabled record already answers, and *gone* says a name was real, is not coming back, and is worth caching | [down and retired](records.md#down-and-retired) |
| 2026-09-15 | `retired` is terminal and holds the name | *Not now* and *not ever* are different answers, and a caller can act on the difference | [down and retired](records.md#down-and-retired) |
| 2026-09-15 | Declared state is what the health checker ignores | A record turned off on purpose is not one that failed | [down and retired](records.md#down-and-retired) |
| 2026-09-15 | A declared state keeps the backlog and refuses what is new | Work somebody already accepted is not thrown away because a name was given up; TTL empties what is left | [down and retired](records.md#down-and-retired) |
| 2026-09-15 | A retired name keeps no credential | A credential per given-up name is the cost MVP measured and dropped; the record holds the name without one | [down and retired](records.md#down-and-retired) |
| 2026-09-15 | Down and retired are declared by the owner or the assigned maintainers | The authority that already disables and deletes a record; no new authority and no new group | [down and retired](records.md#down-and-retired) |
| 2026-09-15 | Declaring and undoing are the same authority, in both directions | Nobody should be able to make a change they cannot reverse; the agent has nothing left to ask with, so it is a person's act, made with their own credential | [down and retired](records.md#down-and-retired) |
| 2026-09-15 | Each declared state answers with its own code and words, and never *no such name* | A caller cannot tell *no such name* from a typo, and a refusal it cannot act on is not an answer | [down and retired](records.md#down-and-retired) |
| 2026-09-15 | Retirement is where a name is protected, and R1.3's removed-names topic is retired with it | A name deliberately kept costs one record; reserving every removed one is what MVP paid for and dropped | [down and retired](records.md#down-and-retired) |
| 2026-09-15 | A caller waiting on an inbox is told by the daemon that nobody is reading, not by the agent | The agent is the one thing that cannot answer while it is restarting; `reading` is the readers actually blocked on that inbox, so the daemon knows at the instant of the send | [coming back in a moment](records.md#coming-back-in-a-moment-is-not-one-of-them) |
| 2026-09-15 | A missing `ack` is the second half, and is already true | An agent acks the moment it picks a message up, so silence where an ack belongs already says nobody did; this one wants writing down rather than building | [coming back in a moment](records.md#coming-back-in-a-moment-is-not-one-of-them) |
| 2026-09-15 | Neither refuses the send | The name owns a queue whether or not anything reads it, which is what a queue is for; the caller is told, and the message still waits | [coming back in a moment](records.md#coming-back-in-a-moment-is-not-one-of-them) |

## Runtime integration scope revision

| Date | Decision | Why | Substance |
|---|---|---|---|
| 2026-09-13 | Runtime integrations promoted to MVP | Owner requires usable integrations in the current stage | [MVP delivery](../../docs/06-launchers.md#adapters) |

## Superseded

| Earlier design | Replacement |
|---|---|
| A retirement is undone only by the record's owner or the daemon owner, so a maintainer who retired a name could not take it back | [down and retired](records.md#down-and-retired): declaring and undoing are the same authority |
| Basic groups, maintainers and activity graphs deferred to R1 | [MVP groups](../../docs/01-identity-and-authority.md#groups), [required dashboard](../../docs/05-discovery.md#required-tabs) |

## Open

Unresolved choices live in [questions](QUESTIONS.md#open-questions).

## History

Original wording and superseded choices are preserved in [decision history](../done/R0.8-MVP/done/decisions-before-rewrite.md#decision-history-before-the-documentation-rewrite). Original row identifiers are mapped in [migration evidence](../done/R0.8-MVP/done/document-migration.md#decision-mapping).
