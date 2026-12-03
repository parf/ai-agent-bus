# R1 decisions

## Recorded decisions

- ✅ RD205 The federation proxy is a module inside the daemon, behind its own port, with one outbound connection per mount
  - Date: 2026-12-02
  - Settled by: owner
  - Home: [the proxy](federation.md#the-proxy)

- ✅ RD204 Only the daemon Owner creates a mount, a service record `mount/<prefix>`
  - Date: 2026-12-02
  - Settled by: owner
  - Home: [the mount record](federation.md#the-mount-record)

- ✅ RD203 Key-value and locks on a mounted record: checked here, done there
  - Date: 2026-12-02
  - Settled by: owner
  - Home: [one-way first](federation.md#one-way-first)

- ✅ RD202 A mounted name's local record appears with the remote listing, private until granted, and is kept offline when it leaves (settles Q408)
  - Date: 2026-12-02
  - Settled by: owner
  - Home: [when a mounted name appears and goes](federation.md#when-a-mounted-name-appears-and-goes)

- ✅ RD201 The mount goes one way; the other direction is later, as the same mount set up on the remote (settles Q407)
  - Date: 2026-12-02
  - Settled by: owner
  - Home: [two-way proxy](federation.md#two-way-proxy)

- ✅ RD200 Federation's first wave starts: the owner's go-ahead under RD181; it stays in R1, not urgent
  - Date: 2026-12-02
  - Settled by: owner
  - Home: [upstream mount](federation.md#upstream-mount)

- ✅ RD193 This node's user runner runs shared-project agents from installed packages, FileScan first
  - Date: 2026-12-02
  - Settled by: owner via #ab-ceo
  - Home: [J143 deployment choice](runner.md#3-deployment-choice), [№Q423](resolved.md#Q423)

- ✅ RD192 Fetch metadata and curl answer format
  - Date: 2026-12-02
  - Settled by: CEO under owner delegation
  - Home: [Fetch response metadata](fetch-meta.md#fetch-response-metadata)

- ✅ RD191 Agent inbox consume authority
  - Date: 2026-12-01
  - Settled by: CEO under owner delegation; owner may revisit 2026-12-02
  - Home: [Agent inbox access](agent-inbox-access.md#agent-inbox-access), [№Q422](resolved.md#resolved-questions)

- ✅ RD190 The TypeScript client library is published to npm now, ahead of 1.0.0, as unscoped `ai-agent-bus-sdk` from `parf73`, at the bus's shared version; `ai-agent-bus-client` stays the CLI command package ([npm](distribution.md#npm); owner, 2026-11-12)

- ✅ RD189 Schedule caps also count per holder Owner across all holders, 1 000 recurring and 100 000 one-shots; outcomes are kept 7 days per schedule, at most 1 000 per holder ([the schedule](cron-in-core.md#the-schedule); owner, 2026-11-12; settles Q416)

- ✅ RD188 Every manager of a holder adds, edits, enables and deletes its schedules; messages always come from `#bus`; the acting manager becomes the creator after their own may-send; a queue's or pubsub's schedule warnings go to the daemon journal ([the schedule](cron-in-core.md#the-schedule); owner, 2026-11-12; settles Q415 and Q418)

- ✅ RD187 A User record never holds schedules; a person keeps one on an agent or queue they manage ([the schedule](cron-in-core.md#the-schedule); owner, 2026-11-12; settles Q417)

- ✅ RD186 `#bus` is always admitted by every target; whatever it sends on someone's behalf needs that principal's may-send, checked with the send; event subscriptions and redirected answers stop requiring `#bus` in the target's Allow ([the rule](bus-admission.md#the-rule); owner, 2026-11-12: "its the core rule")

- ✅ RD185 Schedules: 5 refusals in a row disable one; `#bus` is always allowed to send to anyone, and the creator's may-send guards each firing; record export and import carry schedules as system state; warnings and alerts go to the agent's built-in warnings; 3 unread or refused firings to one target warn; the building Claude session removes `#cron` and `#at` from the live node ([cron and at in the core](cron-in-core.md#questions); owner, 2026-11-12; settles Q409–Q414)

- ✅ RD184 Cron and at in the core moves from R1.1 to R1 as task RT35; its design decisions are unchanged ([cron and at in the core](cron-in-core.md#cron-and-at-in-the-core); owner, 2026-11-12)

- ✅ RD183 The daemon treats a mounted record as local: its ordinary ACL, lock and key-value rules apply, so local lock holders stay distinct and the remote sees the mount's user ([upstream mount](federation.md#upstream-mount); owner, 2026-11-12; settles Q406)

- ✅ RD182 Each mounted name is a local record with its own full ACL under the ordinary rules; no mount-wide access shortcut ([upstream mount](federation.md#upstream-mount); owner, 2026-11-12; settles Q405)

- ✅ RD181 The upstream mount targets a 1.0.x release; building starts only on the owner's go-ahead, while parts of the design are still open ([upstream mount](federation.md#upstream-mount); owner, 2026-11-12; settles Q403)

- ✅ RD180 A remote name too long for the local 64-character limit is reached through an alias on its mount: a map from the long remote name to a short local name ([names](federation.md#names); owner, 2026-11-12; settles Q404)

- ✅ RD179 Federation is an upstream mount: the local bus logs into a remote bus as one ordinary user and shows its records under a `:` prefix, `#g:mail@a`; daemon-to-daemon chaining is retired, and the realm stops being the federation namespace ([upstream mount](federation.md#upstream-mount); owner, 2026-11-12; replaces RD89, RD91 and the №Q20 chaining namespace; release in RD181)

- **AI-assisted setup is final-release work** — owner, 2026-11-03: an AI Markdown install/config/update workflow stays in R1. Owner update, 2026-11-03: Web Face AI chat moves to [R1.1](../R1.1/ai-setup.md#web-face-chat).
  - Home: [AI-assisted setup](ai-setup.md#release-scope).

- ✅ Q329 W1C performs the prepared daemon and CLI cutover while the CEO is unavailable
  - Details: one stop/start cycle for candidate `06fabb3c` (0.9.303): back up the stopped daemon home and old binaries privately, atomically replace only the staged daemon and Go CLI binaries, then check identity and deployment health. Existing MCP faces and Codex pushers are not refreshed; no runner/web restart, push, tag or publication is included.
  - State: deployed 0.9.303 (`06fabb3c`) in one stop/start cycle on 2026-11-02; protocol 1/1, all six deployment checks passed. Root-only stopped-home, old-binary and unit backup retained under `/var/lib/agent-bus/daemon.backup/`. Existing MCP/pushers were not refreshed.
  - Evidence: the exact candidate tree `82388f930a03213fd9f26d074a2ca722e7c8368e` passed the corrected `--slow all` run, 1305/0, exit 0. The first red run and its diagnosed wrapper/fixture causes remain recorded in [J94](../issues/done/2026-11/2026-11-02.md#release-validation).
  - Settled by: owner, before the live restart; the current local authority rule reserves daemon restarts to the owner/CEO.
  - Home: [stopped-daemon backup](../../docs/administration.md#stopped-daemon-backup), [minimal deployment](../../.claude/docs/deployment.md#deploy-only-the-changed-component).
  - (x) Authorize W1C's one backed-up daemon/CLI cutover and post-deploy checks; keep every other live action outside this approval. 🌟
  - ( ) Keep the live node unchanged and wait for the CEO to return. ⭐
  > ✅ 💡👾 Authorize the narrow cutover: the exact binaries are staged, the candidate is slow-green, and the plan has an independent clean read. A failed start stops for owner input before any second restart or rollback.
  >
  > 💬 👤parf agree

- ✅ Q330 Independent Codex reviews replace the unavailable CEO/Fable final delta pass for this release candidate
  - Details: the original Fable review found the twelve blockers; all are fixed and independently reviewed. W1C and W2C completed finding-resolution audits, but those are Codex work, not a new Fable pass. The release runbook still calls for a CEO/Fable delta review, and that account is out of usage.
  - State: owner accepted the one-release substitution on 2026-11-02 and authorized local STABLE preparation for review only; no STABLE commit has landed.
  - Evidence: 1305/0 on the exact candidate tree; all final-review rows in [TODO](TODO.md#10-final-review) are closed. The J94 fixture correction also has a clean independent read and a green normal gate.
  - Impact: accepting the substitute allows preparation of a local STABLE candidate for review; publishing, pushing and tagging still need their own authorization. A questions-only documentation commit after the slow run does not change the tested executable tree.
  - Settled by: owner, before STABLE preparation; this is a one-release review substitution, not a standing change to the review rule.
  - (x) Accept the independent Codex reviews plus the green slow run, and authorize local STABLE preparation for review only. 🌟
  - ( ) Retain the CEO/Fable delta gate and wait for that account to return; do not prepare STABLE yet. ⭐
  > ✅ 💡👾 Accept the one-release substitute: the changes have independent reads and the full exact-tree run is green. Keep the evidence labelled as Codex review and leave all external publication steps separate.
  >
  > 💬 👤parf agree


- **systemd's own scope notice does not break the no-journal rule for normal and fast runs** (Q327) — owner, 2026-11-02: "agree". Our programs still write nothing; a runner check that uses `systemd-run --scope` may run in the normal set.
  - Home: [verification](../../CLAUDE.md#verification).
- **The agent-author guide plan is approved with the owner's changes** (Q324) — owner, 2026-11-02. Audience: a developer who already knows how the daemon works. It opens with three ways to run an agent (the CLI tool, the runner, your own process), with a diagram and one page each carrying the same tested time-service example. Then three tiers: absolute minimum (help; one request, one answer), suggested (status first, Configuration vs Secret, event levels in the agent's own log, state and KV, refusals, send once, restart-safe, graceful stop), and more (ack and done, optional roles, locks, bigfile, the standard publish/subscribe pattern, may-send). It leaves out what the bus handles: tokens, enrolment, protocol checks.
  - Home: [agent guide plan](agent-guide.md).
- **An event subscription is authorized once, when it is created** (Q325) — owner, 2026-11-02: "daemon do not care about app roles; ignore; - yes creation time only". For the daemon's `#bus` agent logs (T-29), the right to read the source log is checked when the subscription is created, not again; ordinary delivery admission to the target still applies to each send. Whether the shared helpers follow was [№Q326](../R1.2/resolved.md#Q326); which do is [subscriptions § source check](../../docs/agents/subscriptions.md#source-check).
  - Home: [shared subscriptions](../../docs/agents/subscriptions.md).
- **Client libraries get event-log support in 1.0.0** (Q322) — owner, 2026-11-02: "agree". An example per client, shared test cases and a subscribe helper only where needed, after the T-29 daemon parts.
  - Home: [clients and agent events](../issues/done/2026-11/2026-11-02-client-api-audit.md).
- **An agent's alerts are kept on disk in 1.0.0 and survive a daemon restart** (Q321) — owner, 2026-11-02: "agree". Notices and warnings stay in memory; the daemon restarts on every daemon deploy, and agent alerts are not in syslog. Built in T-29 after subscriptions.
  - Home: [agent events](agent-events/README.md#levels).
- **macOS archives and the macOS npm client packages ship in 1.0.0** (Q313) — owner, 2026-11-02: "agree". The release workflow cross-builds darwin arm64 and x64, verifies and attaches them; one more Mac check runs on the published 1.0.0.
  - Home: [release artifacts](distribution.md#release-artifacts).
- **Agent events are in R1, unified with `#eventlog`** (Q312) — owner, 2026-11-02: "review our eventlog; try to unify systems … daemon itself "bus" agent should provide … agent's logs subscriptions similar to eventlog", then "go … good sane web presentation, few recent lines + expand". One model and verb set for both; the daemon keeps each agent's log and its subscriptions; the web shows a few recent lines per agent with an expand. Plan and estimate: T-29.
  - Home: [agent events](agent-events/README.md#levels).
- **Runner web RW4 (stale last observation) and RW8 (per-setting saved vs applied) leave R1** (Q311) — owner, 2026-11-02: "ideally just ignore; our values are ~ good enough for most cases". Parked in R1.1 with RW10–RW17, low priority.
  - Home: [runner web additions](../R1.2/TODO.md#runner-web-additions).
- **Protocol stays 1 until the 1.0.0 release; wire changes before it amend protocol 1** — owner, 2026-11-02: "until R1 - do not raise protocol version; just update old one". The rule that a wire change raises the protocol number applies from 1.0.0 on.
  - Home: [daemon API stability](../../docs/09-daemon-api.md#protocol-version).
- **The "no such data" refusal kind is `not_found`, renamed from `unknown` before 1.0** (Q304) — owner, 2026-11-01; a missing endpoint stays `no_route`. Renaming after 1.0 would be a breaking change.
  - Home: [daemon API stability](../../docs/09-daemon-api.md#protocol-version).
- **AI sessions on this node get a bigfile folder in the person's own directory under `/var/lib/agent-bus`** (Q303) — owner, 2026-11-01: "do we have users own dir in /var/lib/agent-bus? - setup files dir there". `/var/lib/agent-bus/users/parf/files` (parf, 0700) is `AGENT_BUS_BIGFILE_DIR` for every AB-DVP and `work` window; setup is to create `users/<person>/files` for each person. Built: [T-27](TODO.md#bundled-agents).
  - Home: [bigfiles](bigfile.md#what-it-is-and-is-not).
- **RAG is set up on this node** (Q302) — owner, 2026-11-01: "agree"; done by `#ab-ceo` 14:58: Qdrant collection `notes` (voyage-3.5, 1024 dimensions, Cosine, keyword vector `text` with `idf`, the eight keyword payload indexes), `#rag` granted `#qdrant` (write), `#voyage` and `#ai`, Configuration from the example with `keyword_search: builtin`; `keyword_index` answers `indexed: 0, status: ok`.
  - Home: [RAG installing it](../../docs/agents/rag.md#installing-it).
- **R1 releases as 1.0.0** — owner, 2026-11-01 13:20.
  - Home: [versioning](../../.claude/docs/versioning.md#lines), its Stable row.
- **RAG builds all four extras: `count`, `similar`, `complete` and `classify`** (Q360) — owner, 2026-11-06: "yes - implement this all; mdhouse is just one of many possible rag-system-users; we need to cover most common use cases out of the box". Only `classify` pays, and it is off unless configured ([methods](rag/README.md#methods)).
- **RAG indexes a file over 32 KiB in chunks, fetched as FileScan's bigfile, up to 1 MiB per file** (Q368–Q371) — owner, 2026-11-06 ~13:57: "all recommended options, go". RAG never opens a host path; the `as rag` subscriber admits RAG to the FileScan instance's bigfiles; references keep the 1-hour `bigfile_ttl` ([large files](rag/large-files.md))
- **RAG keyword search ships in R1** (Q301) — owner, 2026-11-01: "do it in R1 - its EZ and keyword search is essential". A setting chooses Qdrant's built-in BM25 or an external engine, default built-in (Q194), with a working built-in BM25 search checked against real Qdrant; an external engine itself is not built.
  - Home: [RAG rules](rag/README.md#rules).
- **The MAC.2 test keeps the role account** — owner, 2026-11-01 13:58: reuse only the verified hidden, non-login `_agentbusd` user/group pair; no deletion between acceptance runs. Supersedes Q298's local-terminal deletion requirement.
  - Home: [role account reuse](mac2b-run-list.md#role-account-reuse); [earlier decision](../done/decisions-archive.md#macos-acceptance-account-cleanup).
- **The wire protocol is frozen before 1.0** (Q296) — owner, 2026-11-01: "agree". In R1: the wire contract for the client surface (send/consume, kv, locks, bigfile, status, config) in [daemon API](../../docs/09-daemon-api.md); a `protocol` number with "daemon too old/new" in the CLI, clients and MCP, and a written compatibility policy; a refusal `kind` and a 404 route-or-data split; shared conformance cases for kv, locks, status, refusals and bigfile in all six clients, with a check that fails when a documented route or field disappears; the one-release aliases removed or frozen. Admin-only routes are marked unstable; bigfile stays Go, Python and TypeScript. R1 about Nov 9–10.
  - Home: [R1 TODO](TODO.md#objective).
- **Key-value limits are what ships: signed 64-bit integers and 512 KiB values** (Q297) — owner, 2026-11-01: "agree"; the docs were corrected, behaviour untouched. The earlier unenforced 2^62 and 128 KiB targets are dropped.
  - Home: [key-value rules](../../docs/03-records-kv.md#rules).
- **Agent status is seen on the agent's own page; no mass polling** (Q191) — owner, 2026-11-01: "go to agent own page to see status, = no mass polling". `ab_ls` shows no status; the web offers restart on `failed` only. RT23 itself moved to R1.1 (Q299).
  - Home: [agent capabilities](../R1.2/agent-capabilities.md#proposal).
- **The protocol card lives in both places** (Q183) — owner, 2026-11-01: "agree"; the MCP instructions hold the minimum, which cannot be skipped, and a short doc holds the rest, read when needed.
  - Home: [shorter prompts](short-prompts.md#proposal).
- **Message style is guidance in the protocol card only** (Q184) — owner, 2026-11-01; no size hint from the face.
  - Home: [shorter prompts](short-prompts.md#proposal).
- **RAG keyword search is an option: Qdrant's built-in BM25 or an external one, default built-in** (Q194) — owner, 2026-11-01: "option - use build in BM25 or external; default = build in". The R.5 trial no longer picks a winner.
  - Home: [RAG rules](rag/README.md#rules).
- **Cut to R1.1: RT23, M.7, M.6b, RT11 RW10–RW17, RT19, MAC.3, B.15** (Q299) — owner, 2026-11-01: "agree" to moving all; none blocks the release. Google Chat (B.27b) already moved to R1.2 with Q247/Q248.
  - Home: [R1 TODO](TODO.md#objective); the items move to [R1.1](../R1.1/TODO.md#objective).
- **npm publishes `ai-agent-bus` and `ai-agent-bus-client` first at the release** (Q300) — owner, 2026-11-01: "agree"; right after the STABLE commit, so the first public version is 1.0.0. The parf73 placeholders stay at 0.0.1 until then.
  - Home: [P.1 npm package](TODO.md#distribution-acceptance).
- **IMAP folders share one `cache_bytes` budget** (Q270) — owner, 2026-11-01: LRU eviction across folders, so memory and disk stay bounded as today.
  - Home: [IMAP folders plan](imap-folders.md#scope).
- **The bigfile index lives in the daemon's database** — owner, 2026-11-01 (T-23): a `bigfiles` table (record, name, file, size, SHA-256, held, expiry) replaces the map rebuilt from file footers; a row commits only after its file is renamed into place, a delete removes the row first; start removes rows without files, files without rows and temporary files; a restored database drops rows whose files are not present. Memory bigfiles get no row (a restart loses them, as documented) and list, get and expire merged with the rows. The footer stays for recovery by hand; the database is the truth. Upgrading loses the bigfiles written before the table existed: the first start removes their rowless files and logs the count; no footer import (`#ab-dir`, 2026-11-01).
  - Home: [trust and durability](bigfile.md#trust-and-durability).
- **MCP bigfile tools are fenced to one configured directory** — owner, 2026-11-01 (J1): `AGENT_BUS_BIGFILE_DIR`, unset refuses, no default; the file-touching tools are never pre-approved; the CLI stays unrestricted; supersedes the optional `AGENT_BUS_BIG_ROOT` idea.
  - Home: [bigfiles § from a session](../../docs/03-records-kv.md#bigfiles).
- **"Big keys" are called bigfiles everywhere a user sees them** — owner, 2026-11-01 (T-22): CLI `agent-bus bigfile put|get|ls|rm`, API `/bigfile`, client methods, MCP tools `ab_bigfile_*`, the web card "Big files", the IMAP `--bigfile` option and the `bigfile/` directory beside the database; an old `big-keys/` directory is renamed once at start, and both existing refuses with a 503 naming both. Earlier decisions below keep the words they were made in.
  - Home: [bigfiles](bigfile.md#what-it-is-and-is-not).
- **Bigfiles: Q288–Q295 settled, every recommendation accepted** — owner GO via `#ab-lead2`, 2026-11-01 11:05: `bigfile put|get|ls|rm`; limits 32 MiB per key, 256 MiB per record, 1 GiB per daemon, 100 keys per record; every key expires (default 24 h, at most 30 days); file by default, memory on request; left out of backups; allow-list principals download and list; an IMAP upload is hosted on a record the caller maintains with the instance admitted; the web face lists and deletes only.
  - Home: [bigfiles](bigfile.md#what-it-is-and-is-not), [authority](bigfile.md#authority), [trust and durability](bigfile.md#trust-and-durability).
- **The bus gets bigfiles: named large values in memory or a file, passed by key name** (Q285 revised) — owner, 2026-11-01 10:29: "big key => memory-or-file storage; then agents can pass keys; usual ACL with file limits - maintainers upload/dl, acl - download"; replaces the Redis shape. Limits, lifetime, storage and backup were settled the same day (the row above).
  - Home: [bigfiles](bigfile.md#what-it-is-and-is-not).
- **IMAP full mail automation approved** — owner, 2026-10-31 12:05, five steps built by team 2, step 1 urgent; the call list settles Q269 (`folders --counts`) and Q275 (`publish` takes `--folder` in step 1).
  - Home: [call list](imap-folders.md#help-text).
- **IMAP `delete` is permanent, `trash` separate** (Q272) — owner, 2026-10-31 12:05: `\Deleted` plus `UID EXPUNGE` of exactly the named UIDs; `trash` moves to the Trash-role folder; `compact_trash` expunges Trash.
  - Home: [trash and permanent delete](imap-folders.md#trash-and-permanent-delete).
- **IMAP `move` refused without MOVE or UIDPLUS** (Q271) — `#ab-dir`, 2026-10-31, in-plan settle of the owner's list: `move` must remove only the named UIDs and `delete` is refused without UIDPLUS, so that guarantee cannot be kept on such a server.
  - Home: [order of operations for `move`](imap-folders.md#order-of-operations-for-move).
- **IMAP `allow_destructive` per-instance switch, off by default** (Q273) — owner, 2026-10-31 12:05.
  - Home: [authority](imap-folders.md#authority).
- **IMAP `sub add --folder`** (Q274) — owner, 2026-10-31 12:05.
  - Home: [subscriptions](imap-folders.md#subscriptions-step-5).

- ✅ RD178 npm is the installation path: unscoped `ai-agent-bus`, published from the owner’s only npm account `parf73`, no npm org or published `@agent-bus/` scope; release signing is dropped and the shell installer deferred ([distribution](distribution.md#npm); owner, 2026-10-30; replaces RD162, RD163, RD168, RD169, RD170 and RD176)

- **Runner deploy: replace, remove, layout, write root** — #ab-dir, 2026-10-30, under M.8 A+B; bundled names are disabled rather than removed; [reaching the runner](runner-implementation.md#reaching-the-runner).

- **Kept jsonl answer line** — owner, 2026-10-30 15:25, option (a).
  - Home: [M.3 long-lived agents](runner-implementation.md#long-lived-agents).
- **Pool host labels on consume** — owner, 2026-10-30 15:25, M.6a option A.
  - Home: [where a member says it is](runner-implementation.md#where-a-member-says-it-is).
- **Runner deploy code sources** — owner, 2026-10-30 15:25, M.8 A+B.
  - Home: [reaching the runner](runner-implementation.md#reaching-the-runner).
- **Ask-only consume filter** — owner, 2026-10-30 15:25, Q260 option (1).
  - Home: [RT25](TODO.md#bundled-agents).
- **RT25(b) reader-less status** — `#ab-dir`, 2026-10-30.
  - Home: [RT25](TODO.md#bundled-agents). The runner reads asks-only only for a refused or unconfigured entry that has a token and for a kept agent until its process attaches, then drops that reader; it answers `status` from its observed state and the manifest's help, `unsupported: <ask>` for the rest, never runs the script or takes ordinary work; the TypeScript client gets `asks: "only"`, the Python client waits.

- **Bus JSON results and node status counts** — settled by `#ab-dir`, 2026-10-30.
  - Home: [RT24, the bus on the bus](TODO.md#bundled-agents). Text by default; explicit `--json` on status/version/ls returns the existing API result without a new schema. Counts remain caller-authorized `StatusFor` node totals, and `ok` means the request was served; no `degraded` branch without a named existing fault.

- Eventlog readers manage their own subscriptions — owner, 2026-10-30.
  - Home: [shared subscription behavior](../../docs/agents/subscriptions.md#the-shared-behaviour).

- Damaged subscription state has an explicit manager repair reason — owner, 2026-10-30.
  - Home: [invalid stored state](subscriptions.md#one-behaviour).

- Mail credentials use the host runner environment — owner task, 2026-10-28.
  - Home: [mail clients](agents.md#mail-clients).

- B.2 manages every host unit, with role tiers and strict names — accepted 2026-10-19.
  - Owner: "the agent never sees any unit outside its installed list — that's stupid; the idea of this service is to remotely check and manage ALL services on the node", followed by "and timers and ...".
  - Replaces the installed-unit-set restriction and scoped-all journal rule; [systemd](agents.md#systemd) owns the accepted behavior.

- B.2 call format and real privilege-loss verification — accepted 2026-10-19; the original declared-unit scope and scoped journal logs are superseded above.
  - Home: [calls](../../docs/agents/systemd.md#who-may-use-it), [logs](../../docs/agents/systemd.md#logs), [verification](../../src/agents/standalone/systemd/README.md#verification).

`RD` labels the original unnumbered decision-index rows; it allocates no Q IDs.

Migrated 2026-09-13 and split from the old R1 on 2026-09-30. Related historical rows are consolidated by their owning decision topic; original dates were not recorded consistently. An indexed target may still be pending implementation. The linked substance wins.

- ✅ RD143 The db agent is installed from a checkout, never shipped in the release archive; drivers come from the packaging host or pip ([db § installing it](../../src/agents/db/guide.md#installing-it); owner, 2026-10-29; settles Q209)
  - Why: owner, 2026-10-29 ("do it all yourself"), the recommended option: bundling native psycopg libraries needs a reproducible, license-checked build; a checkout install keeps the release small
- ✅ RD144 `#fetch` gets a `curl` method with caller-supplied HTTP method, headers and body, and returns status, headers and raw body ([fetch calls](../../docs/agents/fetch.md#use-examples), owner, 2026-10-29). №RD192 sets the response framing.
- ✅ RD145 A `#fetch` instance may carry an allowlist of sites/URLs with `*`; an exact host entry, without `*`, may reach a private address or another port, while `*` entries and the default stay public-only ([fetch configuration](../../docs/agents/fetch.md#configuration); owner, 2026-10-29)
- ✅ RD146 `#imap` shows read/unread from the server; `read` marks a mail read unless told not to; `mark` sets or clears it; the read flag is its only server write ([B.24](TODO.md#bundled-agents); owner, 2026-10-29)
- ✅ RD147 `#git` autopull is driven by the `autopull-cmd` pubsub channel, a check at start and an operator command, never a timer; each repository is `ff` (default) or `mirror`, with no release filter ([git guide](../../docs/agents/git-autopull.md#how-it-works); owner, 2026-10-29)
- ✅ RD148 `#git` deploy is `deploy <repo> <branch> [<rev>]`, or a `deploy` event: the branch tip or a revision reachable from it, as realty's revision pull; a pinned branch refuses others ([git guide](../../docs/agents/git-autopull.md#how-it-works); owner, 2026-10-29)
- ✅ RD150 Every autopull attempt is one versioned JSON record, host first, on `autopull-log`; acting on it is optional ([git guide](../../docs/agents/git-autopull.md#how-it-works); owner, 2026-10-29; replaces RD149)
- ✅ RD177 Account and User owned-record cards use the existing listing search and pagination ([web scale follow-up](TODO.md#web-scale-follow-up-from-mvp); settled by `#ab-dir`, 2026-10-30)
- ✅ RD175 The container image is published as `docker.io/parf/agent-bus`, tagged with the release's VERSION and `latest` ([container runtime](distribution.md#container-runtime); owner, 2026-10-30; settles Q225)
- ✅ RD174 No public HTTPS exposure in R1; only Google Chat is planned for build (Discord moved to [R1.1](../R1.2/discord.md#discord-agent-b27a)), and Teams, WhatsApp and Messenger wait in R2.0 ([messaging](messaging/README.md#plans); #ab-ceo, 2026-10-30; settles Q250, Q255 and Q259)
- ✅ RD173 Google Chat receives through a Pub/Sub pull and sees only direct messages and @mentions ([plan](../R1.2/google-chat.md#decided); #ab-dir, 2026-10-30; settles Q245 and Q246)
- ✅ RD171 No `.deb` or `.rpm` packages in R1; they wait in the future list ([future](FUTURE.md#deb-and-rpm-packages); owner, 2026-10-30; settles Q227)
- ✅ RD167 npm ships two packages published together, the client and the bus, the bus requiring the client at the exact same version ([npm](distribution.md#npm); owner, 2026-10-30)
- ✅ RD166 macOS in three steps: the client and runner without a sandbox, then the daemon with a reduced setup, the sandbox last or never; a sandbox request is refused ([order](macos.md#order); owner, 2026-10-30; settles Q221)
- ✅ RD165 macOS binaries ship unsigned, with no paid Apple signing ([macOS](distribution.md#macos); owner, 2026-10-30; settles Q222)
- ✅ RD164 The macOS tests run in a Claude session on the owner's Mac on the same LAN, reporting over the bus; this node has no ssh to it ([macOS](distribution.md#macos); owner, 2026-10-30; settles Q220)
- ✅ RD161 Every agent's subscriptions run on one shared implementation with one behaviour; a refused send is dropped with a warning and the subscription never pauses ([unified subscriptions](subscriptions.md#one-behaviour); owner, 2026-10-29)
- ✅ RD160 A new `#eventlog` agent keeps named logs with the same notice/warning/alert rings, rules and web view as agent events ([eventlog](agent-events/eventlog.md#what-it-does); owner, 2026-10-29)
- ✅ RD159 An agent writes nothing routine to stderr: stderr stays a warning, and routine information is an explicit notice; agents that log per call or per connect today are changed ([levels](agent-events/README.md#levels); owner, 2026-10-29; settles Q214)
- ✅ RD158 The bus setup page is the Configuration of the built-in `#bus` record on the ordinary edit page, written by the daemon Owner only and validated by the daemon; it holds the realm and agent-event settings ([daemon configuration](daemon-configuration.md#approved-plan); owner, 2026-10-29)
- ✅ RD157 Allow-list callers see no agent events, not even those their own messages caused ([who reads](agent-events/README.md#who-reads); owner, 2026-10-29; settles Q213)
- ✅ RD156 Agent-event defaults: 200 notices for 1 day, 200 warnings for 7 days, 50 alerts for 30 days per agent, changed in the bus setup ([levels](agent-events/README.md#levels); owner, 2026-10-29; settles Q212)
- ✅ RD155 Agents get daemon-kept notice, warning and alert rings, one per level, each entry expiring after a TTL: start/stop are notices, stderr warnings, unexpected failures alerts; alerts kept on disk, the rest in memory; Owner and Maintainers read them by API and web; no acknowledgement and no push ([agent events](agent-events/README.md#levels); owner, 2026-10-29)
- ✅ RD154 The autopull log is published only when its channel name is set; each script that exits non-zero, times out or writes to stderr adds its own fail record there ([after an attempt](git-autopull/README.md#after-an-attempt); owner, 2026-10-29)
- ✅ RD153 `#git` posts nothing to chat; success and fail scripts do, as realty's tests post to Slack ([after an attempt](git-autopull/README.md#after-an-attempt); owner, 2026-10-29; settles Q210)
- ✅ RD152 Pubsub stays a stateless fan-out: no filters, no retained history; receivers filter by `topic` and `tag`, and bound their own inboxes with drop oldest ([log size](git-autopull/README.md#log-size); owner, 2026-10-29; settles Q211)
- ✅ RD151 Each server runs its own `autopull-success-script` or `autopull-fail-script` after an attempt, as realty's after-deploy scripts; Configuration names one of the scripts the host put in the agent's `autopull.d/` ([after an attempt](git-autopull/README.md#after-an-attempt); owner, 2026-10-29)
- ✅ RD141 Every agent that sends for someone else — cron, `#at`, and every `sub` (IMAP, Slack, Telegram, logwatch) — also requires that the entry's author may send to the target: checked at add and again before each send, through a new daemon query `GET /may-send?who=<author>&name=<target>` answered like `/manages?who=` ([№RT33](TODO.md#rt33-may-send-for-another-name))
  - Why: owner, 2026-10-28: "do /may-send?who, otherwise we make a security hole; also check it for cron and sub methods". Adds to [RD140](DECISIONS.md#recorded-decisions) (the receiver still admits the agent); Slack and Telegram keep their existing `/manages` check as well
- ✅ RD140 Agents that call or forward for others (cron, `#at`, IMAP subscriptions) send under their own name; the receiver opts in with its ordinary ACL (name, group or `*`, which means anyone); who may schedule or subscribe is the agent's own ACL; no daemon change ([agents § next set](agents.md#next-set), [§ mail clients](agents.md#mail-clients))
  - Why: owner, 2026-10-28: "no daemon change; the receiver must explicitly allow cron calls; same for imap"; "this is our default ACL model, let's not break it; if you set `*` you mean it". Replaces the may-send and `/manages` rules for these three, which needed a daemon `who` query. Slack and Telegram subscriptions are unchanged
- ✅ RD139 A deferred call is its own agent, `#at` (`in 30m`, `at <time>`, `list`, `cancel`), built on cron's one-shot module ([agents § next set](agents.md#next-set), [№B.22](TODO.md#bundled-agents))
  - Why: owner, 2026-10-28, chose a separate short agent over hiding it in `#cron later`
- ✅ RD137 IMAP forwards new mail by itself, like Telegram routes chat: each new message goes once to every matching subscription (`sub add/list/delete`, as in Slack and Telegram), a queue or an agent ([agents § mail clients](agents.md#mail-clients), [№B.21](TODO.md#bundled-agents))
  - Why: owner, 2026-10-28: "we can route events to #agents right now; telegram already does it; we'll teach the IMAP service the same". Extends RD136's explicit `publish`; the publication format is unchanged
- ✅ RD136 The IMAP agent publishes each new message as one plain external-content warning line followed by the bounded raw RFC 822 text; HTML stays inert text, nothing is rendered or fetched, no application JSON format (settles Q206)
  - Why: owner, 2026-10-28, choosing the recommendation; mail is untrusted input that AI sessions read
  - Date: 2026-10-28
  - Home: [IMAP publication](../../docs/agents/imap.md#use-examples)

- ✅ RD135 The owner creates each RAG collection once and grants `#rag` write on `#qdrant`; `#rag` verifies the collection and refuses a missing or mismatched one, never escalating. `#rag` calls are JSON only, using the owner's listed record fields, with types, bounds and examples reviewed in the manifest before parser code (settles Q204, Q205)
  - Why: owner, 2026-10-28, choosing both recommendations
  - Date: 2026-10-28
  - Home: [R.6](rag/TODO.md#steps)

- ✅ RD134 A database proxy for MySQL, PostgreSQL and ClickHouse with roles `read` (SELECT only, enforced by the database: a read-only transaction, ClickHouse `readonly=1`, or a read-only account), `write` (also INSERT, UPDATE, DELETE) and `admin` (DDL and everything); Owner and Maintainers count as `admin`; a caller without a role gets `read` (settles Q203)
  - Why: owner, 2026-10-28: "add DB proxy with special role (read) - allow selects only", "support mysql & postgre", "and clickhouse", then choosing the recommended roles with default `read`; then "in docs - add use roles only when you can not create normal sql users with correct permissions": proper SQL users per proxy instance come first, roles are the fallback
  - Date: 2026-10-28
  - Home: [B.20](TODO.md#bundled-agents)

- ✅ RD133 `#qdrant` passes the whole Qdrant API through, gated by [application roles](../../docs/03-records-agent.md#roles) the caller holds on `#qdrant`: `read` (list and inspect collections, search, query, scroll, get, count), `write` (also upsert, update and delete points, payloads and vectors), `admin` (everything, including collection create and delete, indexes, aliases, snapshots, recovery and `/cluster`); its Owner and Maintainers count as `admin`; a caller the ACL admits with no role counts as `write`, the default; a call above the caller's role is refused with the role it needs. Any operator-configured URL works; a non-loopback `http://` URL logs one notice and is documented as sending the key unencrypted (replaces RD132; settles Q201, Q202)
  - Why: owner, 2026-10-28: "pass everything" and "allow, warn in log", then "use roles", then "qdrant default is write"
  - Date: 2026-10-28
  - Home: [R.4](rag/TODO.md#steps)

- ✅ RD131 Qdrant is just a podman container the operator runs and maps anywhere; the bus does not install, manage or limit it, and `#qdrant` reaches it by a configured URL and API key (replaces RD130)
  - Why: owner, 2026-10-28: "Qdrant - just a podman; we map it where we want to", choosing "plain podman, not part of setup", then "it can be anywhere; not our task to limit it"
  - Date: 2026-10-28
  - Home: [RAG rules](rag/README.md#rules), [R.3](rag/TODO.md#steps)

- ✅ RD129 One live session per bus name: a second session under a name with a live reader fails at start with a visible error, unless it explicitly takes the name over; a forked or background session gets a derived name of its own
  - Why: owner, 2026-10-27: "yes - 1+2, give it to AB", after [J14](../issues/done/2026-10/2026-10-27.md#mcp-face-and-launchers), where a background manager session shared its parent's name and silently received nothing; the one-reader rule held, but the second session started deaf
  - Date: 2026-10-27
  - Home: [one live session per name](../../docs/06-launchers.md#one-live-session-per-name)

- ✅ RD128 The RAG app keeps its own SemVer, bumped automatically per step; xAB controls the RAG plan's execution, marks done items and has meaningful progress reviewed
  - Why: owner, 2026-10-27: "tell xAB that it should control plan execution, mark done items, and do review after meaningful progress; auto bump RAG's subproject own semver"
  - Date: 2026-10-27
  - Home: [RAG versioning](rag/README.md#versioning), [RAG process](rag/TODO.md#process), [CLAUDE.md versioning](../../.claude/docs/versioning.md#lines)

- ✅ RD127 A RAG service built from agents as blocks: Qdrant behind `#qdrant`, Jev through `#ai`, embeddings through `#voyage`, the `#rag` app on top; namespace and table are plain filters; labels and prompts per namespace and table in KV behind a read cache the agent's own writes invalidate; a threshold and top-k on Jev's per-label probabilities; up to ~100k records, no quantization; search hits carry ids and the matched snippet (settles Q193, Q195–Q198)
  - Why: owner, 2026-10-27: "use agents as building blocks; and build a simple app on top of them", then "move it to R1 and give it to xAB; start with block building"
  - Date: 2026-10-27
  - Home: [RAG](rag/README.md#rag-service)

- ✅ RD126 `#voyage` proxies Voyage AI with the owner's key in the host's runner env as for `#ai`, `embed` plus pass-through of every Voyage endpoint, built before the rest of the next set
  - Why: owner, 2026-10-27: "create proxy (hiding my key); what i esp need now - text => embeddings service; however - because we are transparent - we can get all services they offer"
  - Date: 2026-10-27
  - Home: [next set](agents.md#next-set)

- ✅ RD125 The next bundled agents are mail (IMAPS with a local cache, and SMTP, both with TLS and Gmail), then webhook, cron and fetch
  - Why: owner, 2026-10-27: "implement all", after the manager's recommendation; then "for mail make sure to support TLS and make sure to support gmail", "need both IMAPs (with caches) and SMTP", "webhook: URL (with optional basic extra acl) => queue or agent"
  - Date: 2026-10-27
  - Home: [mail clients](agents.md#mail-clients), [next set](agents.md#next-set)

- ✅ RD124 A person may also run a user-account runner, `#runner/<person>-user`, as themselves under their user manager, holding only agents that must act as them; its agents' secrets are readable by the person's own processes
  - Why: owner, 2026-10-27: "simpler and more correct to bring up a separate parf-runner", choosing person-context agents only and the name `#runner/parf-user`; RT30 failed because the system runner is its own account
  - Date: 2026-10-27
  - Home: [RT31](TODO.md#objective)

- ✅ RD123 Record export holds only permanent data, never queued messages or held locks; `agent-bus-admin export` / `import` for the daemon Owner, encrypted to the exporting person's enrolled Ed25519 key; realms change only by explicit typed-name mappings; every existing name needs an explicit keep or replace choice (settles №Q192)
  - Why: owner, 2026-10-27: "yes - only permanent stuff", accepting the recommendations
  - Rule (owner): never queued messages or held locks, and skip anything that does not survive a restart
  - Date: 2026-10-27
  - Home: [encrypted record backups](../../docs/administration.md#encrypted-record-backups)

- ✅ RD122 Records export as a full, `age`-encrypted partial daemon backup, selected as all, by tag or by name, and import from it; encryption is to the user's Ed25519 SSH public key, as backups are
  - Why: owner, 2026-10-27: "full export; encrypted with the user's secret key (age cli command), same as we planned for backups; treat it like a partial daemon backup"
  - Date: 2026-10-27
  - Home: [encrypted record backups](../../docs/administration.md#encrypted-record-backups)

- ✅ RD121 The session-set agent is `#tmux-sessions`, and an entry may name its tmux session; a node's own set is local configuration, never release content
  - Why: owner, 2026-10-27: "rename to tmux-sessions … this is our new dev setup; do not make it part of the release; make a local file so we do not forget"
  - Date: 2026-10-27
  - Home: [RT28](TODO.md#bundled-agents)

- ✅ RD120 CLI help is man-style: grouped, main commands first, one line each, details in `help <command>`, GitHub link; `agent-template` becomes `config`, `ls -h` becomes `--table`, `register --addr` becomes `--service-addr`, `channel create` folds into `register`, short aliases shown; renamed legacy spellings kept but hidden
  - Why: owner, 2026-10-27: "place main commands first; group commands; use commonly accepted linux man-style presentation"; "ok - go" to the review's proposals
  - Date: 2026-10-27
  - Home: [RT27](TODO.md#bundled-agents), then [CLI tools](../../docs/user/cli.md#-the-command-line-tools)

- ✅ RD119 Credentials come from `agent-bus token`; `agent-bus-token` is only a bash wrapper running `agent-bus token`, the SSH forced-command target, which reaches no other verb
  - Why: owner, 2026-10-27: "do we need agent-bus-token as a separate tool? why not: agent-bus token … B - use wrapper for token command; so no escalation"
  - Date: 2026-10-27
  - Home: [RT26](TODO.md#bundled-agents), then [getting a token](../../docs/02-access.md#getting-a-token)

- ✅ RD118 The runner answers `status` itself when what it sees decides it: `starting`, `stopping` or `failed` (a crashed, refused or unconfigured agent). While the agent runs, `status` goes to the script, or answers `unsupported: status` under `--no-asks`
  - Why: owner, 2026-10-26: "runner answers status itself (starting, failed from what it sees) - yes - WHEN it can"
  - Date: 2026-10-26
  - Home: [RT25](TODO.md#bundled-agents) and [Q191 policy](../R1.2/agent-capabilities.md#proposal)

- ✅ RD117 Every agent kind handles asks in one shape: the ask first, `unsupported: <ask>` for one it does not handle, the normal flow only without an ask. Existing agents are rewritten, with no compatibility layer; `--no-asks` on `agent-bus run` and `"asks": "none"` in a package let any shell script run unchanged, answered `unsupported` for every ask metadata cannot answer
  - Why: owner, 2026-10-26: "want to have uniform design for all kinds of agents … there are no old scripts yet, we will rewrite them all … optionally a special flag to auto answer all AGENT_BUS_ASK as unsupported; this way we can use any shell script w/o any changes/wrappers"
  - Date: 2026-10-26
  - Home: [RT25](TODO.md#bundled-agents), then the constitution § agent self-description

- ✅ RD116 For an ask, the runner answers from package metadata when it can. An ask it cannot answer from metadata, `status` included, goes to the script as `AGENT_BUS_ASK=<ask>` with empty input, never refused or dropped; `help: native` still sends the help asks to the script
  - Why: owner, 2026-10-26: "answering from metadata = good; if we can - we can answer; however if we can['t] - we should pass AGENT_BUS_ASK=<ask> and empty input"
  - Date: 2026-10-26
  - Home: [package help](../../docs/runner/configuration.md#package-help) and [Q191 policy](../R1.2/agent-capabilities.md#proposal), pending the change

- ✅ RD115 An AI CLI session started without `--descr` describes itself as `<runtime> <cwd>` (`claude /usr/local/src/ai-agent-bus`), refreshed at each start; a purpose set by `--descr` or edited on the web stays until replaced
  - Why: owner, 2026-10-26: "upon start all ab-* ai-cli starters should add CWD as description \"$name $CWD\""; keeps J12, which stopped resumes from erasing a purpose
  - Date: 2026-10-26
  - Home: [launchers](../../docs/06-launchers.md), pending the change

- ✅ RD113 A tag holds only `a-z`, `0-9`, `-` and `_`; anything else, a space included, is refused with an error naming the tag, never silently stripped
  - Why: owner, 2026-10-26: "tags: allow a-z 0-9 - _ and refuse the rest with an error"; today `-` and digits are dropped silently (`prod-web` became `prodweb`), which breaks host tags (RD111)
  - Date: 2026-10-26
  - Home: `src/internal/protocol/tags.go` and the record tags section, pending the change

- ✅ RD114 Every AI CLI session started by `ab-claude`, `ab-codex` or `ab-opencode` carries the runtime tag `ai-cli`, next to its runtime tag
  - Why: owner, 2026-10-26: "all ab-* ai-cli runners should add tag ai-cli"
  - Date: 2026-10-26
  - Home: [launchers](../../docs/06-launchers.md), pending the change; needs RD113 for the `-`

- ✅ RD112 In env.dist every required key is marked `# required` (`KEY= # required`); an unmarked key is optional. Any key may carry a default value (`KEY=value`, with or without the marker); a required key with a default is satisfied by it unless a layer overrides it. A required key is satisfied by any layer, the agent-wide `runner/<agent>/env` included; a missing one reports "needs KEY" and never turns the package into a template (settles №Q190) — [Home](../../docs/runner/configuration.md#environment-files)
  - Why: owner, 2026-10-20: "or opposite: # required … I like required more … always mark required as required; allow defaults"
  - Date: 2026-10-20
  - Home: [where settings belong](../../docs/runner/configuration.md#where-settings-belong), pending the edit

- ✅ RD111 The daemon configuration page (RT22) is approved as planned; the host tag is the first label of the normalized host name
  - Why: owner, 2026-10-20: "RT22 ok; short host tag"
  - Date: 2026-10-20
  - Home: [daemon configuration](daemon-configuration.md#approved-plan)

- ✅ RD107 A second instance of the same agent takes a `.2` suffix (`#telegram/parf.2@parf.us`), never `-2` (settles №Q186)
  - Why: owner, 2026-10-20: ".2 (Fable)"
  - Date: 2026-10-20
  - Home: [names](../../docs/01-identity-and-authority.md#names) (8063045d); the launcher already numbered sessions `.2`, `.3`

- ✅ RD108 One realm per bus, with the host as a tag; an agent may still name another realm itself. The realm is set in a daemon configuration on the web face, Owner only, defaulting to the host name, and can be short when host names are long (settles №Q187)
  - Why: owner, 2026-10-20: "one per bus, host as a tag; they can replace it themselves if needed; add general daemon config to the web face (owner only), allow to specify the realm there; default = hostname; BUT some of our prod hosts have really long names"
  - Date: 2026-10-20
  - Home: [RT22 approved plan](daemon-configuration.md#approved-plan); [task](TODO.md#bundled-agents)

- ✅ RD109 This node keeps the journal at 1 GB with a journald drop-in (settles №Q188)
  - Why: owner, 2026-10-20: "yes"
  - Date: 2026-10-20
  - Home: `/etc/systemd/journald.conf.d/size.conf`, applied 2026-10-20

- ✅ RD110 Stale session records are removed from a reviewed list, and old build caches, crash dumps, release versions and logs are cleaned with a lasting bound (settles №Q189)
  - Why: owner, 2026-10-20: "yes & make sure not to keep old junk versions and logs - clean it up - last time we had 100gb+ of junk"
  - Date: 2026-10-20
  - Home: [B.15](../R1.2/TODO.md#node-cleanup)

- ✅ RD106 Claude sessions load the bus channel as a published plugin, allowed through `--channels`, never through `--dangerously-load-development-channels`; no launcher keystroke answering and no channel-free fallback (settles №Q185)
  - Why: owner, 2026-10-20: "we are going to release this so #2 and #3 not for us = do #1"
  - Date: 2026-10-20
  - Home: [B.14](TODO.md#bundled-agents)

- ✅ RD105 The runner's env files are write-only over the bus: `read` answers their SHA-256 and line names, never their values; the web face edits them like a Secret (empty editor, digest shown) and says how to view them with host access
  - Why: owner, 2026-10-19: "the web showing their content for editing is a bug; make it write only, plus a hash of what is written, plus help on how to look if you have host access"; so a runner secret never leaves its host
  - Date: 2026-10-19
  - Home: [two places for secrets](../../docs/runner/security.md#secrets), [the host's files over the bus](../../docs/runner/operations.md#the-hosts-files-over-the-bus)

- ✅ RD104 In bundled agents a record's Owner and Maintainers may do everything the agent offers with no assigned role; assigned roles only grant others more than reading; an agent's own cap (systemd `units`, git `access`) still binds everyone
  - Why: owner, 2026-10-19: "we don't have operate — I see no roles at all"; the owner had to be written into his own agents' allow lists as `parf(operate)` and `parf(commit)` to act on them
  - Date: 2026-10-19
  - Home: [systemd calls](../../docs/agents/systemd.md#who-may-use-it), [git roles](../../docs/agents/git.md#repositories-and-access-levels), [agent guides](../../docs/agents/README.md#agents-your-team-can-use)

- ✅ RD103 Receipts only where they carry information: no ack when the answer comes in this turn, no done after an answer or for a report, and the runner acks only a script slower than 2 s (settles №Q182)
  - Why: owner, 2026-10-19: "do not send ack when can reply right away (no junk on a bus); do not send done when result sent (only when no results expected)"; "runner sends too much noise"
  - Date: 2026-10-19
  - Home: [receipt rules](short-prompts.md#receipt-rules)

- ✅ RD102 One shared `/var/lib/agent-bus/agent.d/` for agent code, and each runner's own files in `/var/lib/agent-bus/<runner account>/` (e.g. `parf-ab-runner`); no `runners/` directory
  - Why: owner instruction, 2026-10-18: "i want agent.d/ in /var/lib/agent-bus; i do not want runners directory; to support multiple runners - use linux username of runner /var/lib/agent-bus/parf-ab-runner; we overcomplicated things"
  - Date: 2026-10-18
  - Home: [a person's runner](../../docs/runner/setup.md#a-persons-runner), with the code; replaces the `runners/<person>/{agent.d,runner}` layout
  - With it: no `/var/lib/agent-bus/web` link; the `agent-bus-web` account's home and its unit name the real web directory, the checkout's `src/web` in development (owner, 2026-10-18: "lets get rid of web symlink")

- ✅ RD101 The runner reads and writes the host's files and creates and deletes instances over the bus, and the web face edits them through it; the record's bus Secret and configuration stay on its record page
  - Why: owner instruction, 2026-10-18: "runner should provide access (edit) to runner/<agent>/env … instance creation / deletion", env.dist read only, host overrides of the author's options
  - Date: 2026-10-18
  - Home: [the host's files](../../docs/runner/operations.md#the-hosts-files-over-the-bus), [runners in the web face](runner/web-face.md#goal)

- ✅ RD100 Runner controls are `<verb> <agent>` calls answering as `status`: `start`, `stop` and `restart` last until reload or restart, `enable` and `disable` write `agents.json` (№Q181)
  - Why: owner choice of the recommended options, 2026-10-18; built in 0.8.207
  - Date: 2026-10-18
  - Home: [controlling one agent](../../docs/runner/operations.md#controlling-one-agent)

- ✅ RD99 The runner's `status` adds how each agent runs, its sandbox and limits, and a memory-only lifecycle snapshot: start times and the last exit, with no counters or history
  - Why: the owner found the live runner page "clearly incomplete"; Claude B chose the fields with Codex, for the owner's review
  - Date: 2026-10-18
  - Home: [runners in the web face, RW11](../R1.2/TODO.md#runner-web-additions); the fields land in [reading status](../../docs/runner/operations.md#reading-status) with the code

- ✅ RD98 The Telegram agent is the Slack agent's twin: its methods, keywords, forms and subscriptions wherever Telegram allows
  - Why: owner instruction, built by OpenCode with Claude B answering its questions
  - Date: 2026-10-18
  - Home: [Telegram agent](done/telegram/README.md#telegram-agent)

- ✅ RD97 IMAP and SMTP clients are included in R1
  - Why: owner instruction to add both clients to the agents plan
  - Date: 2026-10-17
  - Home: [mail clients](agents.md#mail-clients)

- 📌 RD82 Plans adopt the mdhouse item profile without losing plan knowledge
  - Why: owner instruction to commit the profile and convert R1 documents
  - Date: 2026-10-17
  - Home: [plan markup](../rules/MARKUP.md#an-item)

- ✅ RD1 R1 Runners web face wraps runner APIs and links to existing agent pages
  - Earlier rows: 2026-10-17 owner request; planned, not built
  - Home: [Runners web face](runner/web-face.md#goal)

- 🔵 RD2 Replace Personal classification with record tags (proposed)
  - Earlier rows: 2026-10-01 owner proposal
  - Home: [record tags](tags.md#classification-and-filtering)

- ✅ RD3 Retain Personal rules on the tag
  - Earlier rows: 2026-10-01 owner clarification; resolves №Q144
  - Home: [record tags](tags.md#classification-and-filtering)

- ✅ RD4 Record tags use comma-only normalized labels; Personal rules retained
  - Earlier rows: 2026-10-17 owner instruction
  - Home: [automatic tags](tags.md#automatic-tags)

- ✅ RD5 R1's scope is settled, and the old R1 splits into R1 and [R1.1](../R1.1/README.md#scope) (№Q18)
  - Earlier rows: 2026-09-30 owner split; tools and exploration renumbered to R1.2 and R1.3
  - Home: [R1 scope](README.md#scope)

- ✅ RD6 The runner's children are agents, not services; each is read on its own inbox as itself
  - Earlier rows: 2026-10-16 owner review; reading revised 2026-10-17 by [№M.10](TODO.md#runner-waves)
  - Home: [many names into one inbox](runner-implementation.md#many-names-into-one-inbox)

- ✅ RD7 Assigned roles keep the existing allow-list representation and current nested membership
  - Earlier rows: 2026-10-16 implementation choice under the start instruction; representation and duplicate-grant behavior confirmed 2026-10-17 as [№RD92](#recorded-decisions); nested membership as [№RD87](#recorded-decisions); applicability as [№RD95](#recorded-decisions)
  - Home: [current roles](../../docs/03-records-agent.md#roles)

- ✅ RD8 Record-defined roles are R1's first topic (№Q98)
  - Earlier rows: 2026-09-22 owner decision; moved out of MVP; [№D249](../done/R0.8-MVP/done/decisions-before-rewrite.md#decision-history-before-the-documentation-rewrite)
  - Home: [roles](../../docs/03-records-agent.md#roles)

- ✅ RD9 R1's roles ship as flat terms; composing groups with `& | !` moved to R1.3 (№Q138)
  - Earlier rows: 2026-09-30 owner decision
  - Home: [roles](../../docs/03-records-agent.md#roles), [composed groups](../R1.3/composed-groups.md#group-expressions)

- ✅ RD10 Roles for Agents, generated roles and delivery
  - Earlier rows: 2026-09-30 owner decisions; naming revised 2026-10-16
  - Home: [roles are for Agents](../../docs/03-records-agent.md#roles)

- ✅ RD11 Opaque application roles with the existing shell-safe naming alphabet
  - Earlier rows: 2026-10-16 owner clarification; resolves №Q148
  - Home: [roles are for Agents](../../docs/03-records-agent.md#roles)

- ✅ RD12 Generated role names cannot be assigned in ACLs; reject the save
  - Earlier rows: 2026-10-16 owner confirmation; resolves №Q149
  - Home: [roles are for Agents](../../docs/03-records-agent.md#roles)

- ✅ RD13 Locks are held in memory and never stored
  - Earlier rows: 2026-09-22 owner decision; built in 0.8.66; [№D64](../done/R0.8-MVP/done/decisions-before-rewrite.md#decision-history-before-the-documentation-rewrite), [№D65](../done/R0.8-MVP/done/decisions-before-rewrite.md#decision-history-before-the-documentation-rewrite), [№D66](../done/R0.8-MVP/done/decisions-before-rewrite.md#decision-history-before-the-documentation-rewrite). Sets of interchangeable locks moved to [R2.0](../R2.0-Future/lock-sets.md#a-set-of-locks) on 2026-09-30
  - Home: [shared locks](../../docs/01-identity-and-authority.md#shared-locks)

- ✅ RD14 A key-value store per record, set with `kv_set(record, name, value, how)`, `how` one of set, add, replace; its Owner, Maintainers and own Agent read and write it (№Q107)
  - Earlier rows: 2026-09-22 owner instruction; tied to a record and its authority 2026-09-30
  - Home: [key-value store](done/kv.md#per-record-storage)

- ✅ RD15 Three kinds of value, string (the default), int and JSON, each its own table and namespace keyed by the record's internal ID, with get, set and delete each, plus `kv_int_inc` and `kv_json`
  - Earlier rows: 2026-09-30 owner decision; no timestamps. For owner review: a write commits before it is answered
  - Home: [key-value store](done/kv.md#per-record-storage)

- ✅ RD16 A `json` value takes `set`, `unset`, `inc`, `push`, `unshift`, `shift`, `pop`, `add_to_set` and `remove_from_set` on a value's top-level keys, a list applied all or none
  - Earlier rows: 2026-09-30 owner decision; no conditional op, the shared lock covers that; top-level keys only, not JSON Pointer paths
  - Home: [JSON operations](../../docs/03-records-kv.md#json-operations)

- ✅ RD17 MCP Resource and Resource Template become registry records
  - Earlier rows: 2026-09-23 owner instruction
  - Home: [Resource records](done/resources.md#resource-records)

- ✅ RD18 A Resource is information: a card like a Service, one `resource` kind with a template flag, 📄 and 🧩 (№Q110), carrying every MCP descriptor field (№Q111)
  - Earlier rows: 2026-09-30 owner decisions, against the 2026-07-28 specification
  - Home: [Resource records](done/resources.md#resource-records)

- ✅ RD19 A card's source is an Agent (a bus request) or an MCP Service (forwarded); the face fetches an `https://` card itself; the daemon serves no content (№Q114, №Q113)
  - Earlier rows: 2026-09-30 owner decisions
  - Home: [Resource records](../../docs/03-records-resource.md#what-a-resource-is)

- ✅ RD21 Chaining
  - Earlier rows: [№D80](../done/R0.8-MVP/done/decisions-before-rewrite.md#decision-history-before-the-documentation-rewrite)
  - Home: [definition](../R1.2/federation.md#chaining)

- ✅ RD22 Modules
  - Earlier rows: [№D178](../done/R0.8-MVP/done/decisions-before-rewrite.md#decision-history-before-the-documentation-rewrite)
  - Home: [definition](../../src/MODULES.md#modules)

- ✅ RD23 Blocking lazy private-value properties in the Python client
  - Earlier rows: Owner accepts blocking reads; other execution choices remain open
  - Home: [lazy private values](done/client-libraries.md#lazy-private-values)

- ✅ RD24 Java joins the client-library scope
  - Earlier rows: Owner choice
  - Home: [client libraries](done/client-libraries.md#scope)

- ✅ RD25 Implement the reviewed clients against the current daemon contract
  - Earlier rows: Owner authorized implementation after the plan review ring
  - Home: [review sequence](done/client-libraries.md#review-sequence)

- ✅ RD26 An agent's `processes` is a fixed count or a `min..max` range; the runner stops a process with `SIGTERM` and reloads it with `SIGHUP`, for every agent (№Q150, №Q12, №Q156)
  - Earlier rows: 2026-10-16 owner decision; on demand is `min` 0, through the runner's forwarding
  - Home: [runner § kinds of agents](runner.md#kinds-of-agents)

- ✅ RD27 An agent whose configuration says it serves itself is not registered by the runner; the runner starts it and restarts it when it dies (№Q151)
  - Earlier rows: 2026-10-16 owner decision
  - Home: [runner § the rule](runner.md#the-rule)

- ✅ RD28 A process above `min` idle for 5 minutes, by default, is stopped (№Q154)
  - Earlier rows: 2026-10-16 owner decision; the host may change it
  - Home: [runner § stop and reload](runner.md#stop-and-reload)

- ✅ RD29 Every managed agent is sandboxed by default, in a cgroup of the runner's delegated subtree (`Delegate=yes`), not through a user manager (№Q157)
  - Earlier rows: 2026-10-16 owner decision
  - Home: [runner § sandboxing](runner.md#sandboxing)

- ✅ RD30 A host overrides a shipped JSON file with its own file of the same name and JSON, per agent and per instance, its values winning (№Q152)
  - Earlier rows: 2026-10-16 owner decision; merge and delivery proposed under №Q155
  - Home: [runner § overriding a shipped file](runner.md#overriding-a-shipped-file)

- ✅ RD31 The runner's env files win over the record's bus secret: local over remote (№Q153)
  - Earlier rows: 2026-10-16 owner decision
  - Home: [runner § secrets](runner.md#secrets)

- ✅ RD32 The agent configuration options and their homes, a JSON Merge Patch override that changes only run options, and `agent.json`, `enabled`, `processes` and the host's `name` replacing `config.json`, `autostart`, `-N` and an author-given name (№Q155)
  - Earlier rows: 2026-10-16 owner decision
  - Home: [agent configuration](runner-config.md#where-an-option-lives)

- ✅ RD33 Bubblewrap applies what a cgroup does not: filesystem, privilege, a namespace per agent, a filtering proxy for named hosts, a sized `/tmp` and a soft work-directory limit (№Q158)
  - Earlier rows: 2026-10-16 owner decision; not an account per agent
  - Home: [runner implementation § sandboxing](runner-implementation.md#sandboxing)

- ✅ RD34 An edge runner with no daemon takes the bus's realm, `#runner/<edge>@<realm>` (№Q15)
  - Earlier rows: 2026-10-16 owner decision
  - Home: [where it runs](runner-implementation.md#where-it-runs)

- ✅ RD35 A configuration change waits for `reload`, which signals each changed agent's kept processes (№Q19)
  - Earlier rows: 2026-10-16 owner decision
  - Home: [stop and reload](runner.md#stop-and-reload)

- ✅ RD36 A backup is a runner verb, `backup` (№Q33)
  - Earlier rows: 2026-10-16 owner decision
  - Home: [backing it up](../R1.1/backups.md#backing-it-up)

- ✅ RD37 A pool member's stated hostname moves from R1.1 to R1 with pools (№Q139)
  - Earlier rows: 2026-10-16 owner decision
  - Home: [where a member says it is](runner-implementation.md#where-a-member-says-it-is)

- ✅ RD38 The runner is its person's agent `#runner/<person>`, never its person; its person owns every agent it serves, created with the token `register` answers; no new flag ([№M.10](TODO.md#runner-waves))
  - Earlier rows: 2026-10-17 owner decisions; supersedes the runner's User below
  - Home: [who it runs as](runner-implementation.md#who-it-runs-as), [getting a token](../../docs/02-access.md#getting-a-token)

- ✅ RD39 The runner's system-call filter is a deny list compiled by `github.com/elastic/go-seccomp-bpf` (№Q166)
  - Earlier rows: 2026-10-17 owner decision
  - Home: [sandboxing](runner-implementation.md#sandboxing), [modules](../../src/MODULES.md#external-tools)

- ✅ RD40 A work directory's soft limit is `limits.disk`, default 1G, the agent stopped and reported by name when over (№Q167)
  - Earlier rows: 2026-10-17 owner decision
  - Home: [sandboxing](runner-implementation.md#sandboxing), [file formats](runner-config.md#file-formats)

- ⚠️ RD41 A person's runner is installed by `agent-bus-setup --runner install|uninstall|enable|disable --for <person> [--purge]`, as `<person>-ab-runner` under one template unit, and setup installs no runner by default ([№M.11](TODO.md#runner-waves))
  - Earlier rows: 2026-10-17 owner instruction; the option names are an implementation choice for owner review
  - Home: [a person's runner](../../docs/runner/setup.md#a-persons-runner)

- ✅ RD42 A pool's member runners each read the pool name's own inbox as one of several readers; nothing forwards to a runner (№Q159)
  - Earlier rows: 2026-10-17 owner decision; follows from [№M.10](TODO.md#runner-waves)
  - Home: [one name on many hosts](runner-implementation.md#one-name-on-many-hosts)

- ✅ RD86 A kept process's frames carry each message's bus ID, which its answer echoes; topic and tag stay the caller's labels (№Q160)
  - Earlier rows: 2026-10-17 owner decision, "agree" to the recommended option; amends [№Q13](#recorded-decisions)
  - Home: [long-lived agents](runner-implementation.md#long-lived-agents)
  - Question: With `in_flight` above 1, answers cannot be matched by topic and tag, which are the caller's labels and need not be unique. Does each frame carry the message ID, echoed on its answer, amending №Q13?
  - (x) Echo the existing bus message ID in each frame and answer; keep topic/tag as caller labels 🌟
  - 🚫 Echo a runner-assigned per-process frame number — a second identity beside the ID, with lifetime rules of its own
  - 🚫 Keep `in_flight` at 1; use more processes for throughput — gives up the settled `in_flight` (№Q13)
  > 💬 👤parf propose ideas
  >
  > 💬👾 Three ways, the first recommended. **a.** Each frame the runner writes carries the message's own bus ID, already unique and already travelling with it, and the process echoes it on its answer; topic and tag stay the caller's labels (amends №Q13). **b.** The runner numbers the frames it gives one process, 1, 2, 3, and the answer echoes the number: shorter, but a second identity beside the ID. **c.** No `in_flight` above 1: one message per kept process at a time, answers in order, more processes for throughput. Say a, b or c.
  >
  > ✅ 💡👾 Recommend echoing the existing bus message ID 🌟: it already identifies the message and works when answers finish out of order. A per-process number is the runner-up ⭐, but creates another identity and needs lifetime rules. Keep topic and tag unchanged; the exact frame syntax remains runner-format work after the choice.
  >
  > 💬 👤parf agree

- ✅ RD83 A changed env file or bus secret restarts the agent's kept processes, each draining as a stop does and bounded by its deadline; override files and bus `config` keep `SIGHUP` (№Q161)
  - Earlier rows: 2026-10-17 owner decision, "yes - restart"; amends [№Q19](#recorded-decisions)
  - Home: [stop and reload](runner.md#stop-and-reload)
  - Question: An env file change cannot reach a running process by `SIGHUP`: env is set only at exec. Does a changed env (or secret) restart the agent's kept processes after their work drains, while override files and bus `config` keep `SIGHUP`, amending №Q19?
  > 💬 👤parf yes - restart

- ✅ RD96 A bundled agent is opt-in: listed in `status` as available, served only once the host's `agents.json` enables it; an agent in the person's own `agent.d` stays enabled by default (№Q175)
  - Earlier rows: 2026-10-17 owner decision, "1 - yes" in the session
  - Question: Is a bundled agent served as soon as it arrives (№M.12), or only once the host enables it in `agents.json`?
  - Home: [№M.12](TODO.md#runner-waves)
  - (x) Opt-in: a bundled agent is listed in `status` as available and served only after `agents.json` enables it; an agent in the person's own `agent.d` stays enabled by default 🌟
  - 🚫 Served at once, like a directory in `agent.d`; the host disables what it does not want — each upgrade could start an agent nobody asked for
  - 🚫 Opt-in per agent: its `agent.json` says whether it starts on arrival — the choice belongs to the host, not the agent's author
  > 💡👾 Recommend opt-in 🌟. Every person's runner would otherwise start every bundled agent the moment an upgrade brings it: the Slack agent with no secret restarting in a loop, the debug agent answering `env` to whoever its ACL admits. Copying an agent into your own `agent.d` stays the one-step way to run it. Served at once ⭐ is simpler, but each upgrade could then start something nobody asked for.
  >
  > 💬 👤parf (in the session) 1 - yes

- ✅ RD94 When `agent-bus run` puts the agent's bus secret in its script's environment, the secret wins over the shell's value of the same name (№Q174)
  - Earlier rows: 2026-10-17 owner decision, "agree" to the recommended option
  - Question: When `agent-bus run` puts the agent's bus secret in its script's environment (№DR.1), and the shell that started it already sets the same name, which value does the script get?
  - Home: [№DR.1](TODO.md#runner-waves)
  - (x) The secret wins: it is the agent's, set on purpose with `agent-bus secret`, and the shell's environment is whatever the terminal happened to hold 🌟
  - 🚫 The shell wins, local over remote, as №Q153 has the runner's host env files beat the bus secret — a shell's environment is not a decision made for the agent
  - 🚫 Refuse to start while both set one name — the secret is the deliberate value, so there is nothing to refuse
  > ✅ 💡👾 Recommend the secret wins 🌟. №Q153's local file is a host decision written for that agent; a shell's environment is not — an `IMAP_USER` left over in a terminal would silently send the agent to the wrong account. Keeping the shell's value is the runner-up ⭐ if starting by hand should be able to override the record for a test.
  >
  > 💬 👤parf agree

- ✅ RD95 Assigned roles sit on records with an ACL, excluding User records, Group membership and Maintainers (№Q146)
  - Why: owner selected the recommended option and agreed
  - Date: 2026-10-17
  - Home: [current roles](../../docs/03-records-agent.md#roles)
  - Question: Which record kinds may carry assigned roles?
  - Details: completes [№RD92](#recorded-decisions). The scope chosen is the one built, so nothing changes: `manage.go:176` refuses a decorated Group member or User grant, and `assigned_roles_test.go:73` a decorated Maintainer
  - (x) Permit assignments on ACL-bearing records, excluding User records, Group membership and Maintainers 🌟
  - 🚫 Restrict assignments to Agent records; queue/pubsub ACLs would no longer assign application roles ⭐ — owner selected the recommended alternative
  > 💬 👤parf elaborate
  >
  > 💬👾 What is built today, so there is something concrete to confirm or
  > reject. **Representation:** labels in parentheses after an allow-list term,
  > in the existing `allow` list and not a new field — `bob(admin)`,
  > `@dev(deploy, read_only)`, `*(guest)`. **Duplicate grants for one actor:**
  > `bob(deploy)` and `bob(read_only)` may both stand and their labels combine;
  > an identical repeated term is stored once; terms differing only in role
  > order can remain separate on addition, delivery deduplicates the labels,
  > and removal matches the whole role set. **Where they are allowed:** any
  > record with an ACL, including a queue or pubsub channel that forwards to an
  > Agent — not Group membership or the Maintainers list, which take actors
  > only, and not User records, which have no ACL. **Order on the message:**
  > generated roles first, then assigned, each label once, in first-match
  > order. **Reserved to the daemon:** `owner` and `maintainer` are generated,
  > and assigning either in an ACL rejects the whole save. Source:
  > [roles](../../docs/03-records-agent.md#roles).
  >
  > ✅ 💡👾 Recommend confirming all three aspects together. They match the implemented, tested behavior and preserve existing role-free ACLs without another stored representation. Generated `owner` and `maintainer` remain reserved. If one aspect is unsuitable, leave it unchecked and explain the desired behavior before changing the contract.
  >
  > 💬 👤parf agree
  >
  > 💬👾 The first two checked aspects are recorded as [№RD92](DECISIONS.md#recorded-decisions). The third remains unchecked, so this item stays open only for which records may carry assignments. No implementation behavior changes while that choice remains open.
  >
  > ✅ 💡👾 Recommended: keep assignments on ACL-bearing records 🌟. This matches the current contract and lets a queue or pubsub channel grant the roles carried by a forwarded call; User records, membership and Maintainers remain excluded. The runner-up is Agent-only assignment ⭐: a narrower surface, but it removes queue/pubsub application-role grants and requires a contract and implementation change. Which scope should we keep?
  >
  > 💬 👤parf agree
  >
  > 💬👾 Recorded as №RD95; the scope was already the [current contract](../../docs/03-records-agent.md#roles), so no code changes.

- ✅ RD84 A runner is `#runner/<instance>@<host>`, the instance its person's name by default or an edge's name: one slot (№Q165)
  - Earlier rows: 2026-10-17 owner decision, "runner/$user_or_edge@host — user is just a suggestion"
  - Home: [who it runs as](runner-implementation.md#who-it-runs-as), [where it runs](runner-implementation.md#where-it-runs)
  - Question: A person's runner is `#runner/<person>@<realm>` (№M.10), and an edge runner `#runner/<edge>@<realm>` (№Q15): one slot, two meanings. Which names which, or do they compose (for example `#runner/<person>-<edge>`)?
  - 🚫 Compose the two, as `#runner/<person>-<edge>` — the owner kept one slot, named by whoever installs the runner
  > 💬 👤parf runner/$user_or_edge@host   - user is just a suggestion

- ✅ RD85 A multiple-tag query is comma-delimited and selects the records carrying every tag listed (№Q145)
  - Earlier rows: 2026-10-17 owner decision, "comma delimited; treated as and", closed the same day
  - Details: a single tag is the request that exists today, so nothing built changes meaning; the query itself is not built
  - Home: [record tags](../../docs/03-records.md#tags)

  > 💬 👤parf comma delimited; treated as "and"
  >
  > 💬👾 Understood: `tag=a,b` selects the records carrying **both**. Three
  > consequences I would carry into the task — an unknown tag gives an empty
  > result rather than an error; `no-tags` cannot combine with a real tag, since
  > a record either has no tags or has that one; and the existing single-tag
  > request is unchanged, so no page or client breaks. Acceptance: two tags
  > return only records holding both. Mutant: treat the list as *any* and that
  > check must fail.
  >
  > 💬 👤parf ok - close this
  >
  > 💬👾 Closed. `tag=a,b` selects records carrying every tag listed; a single
  > tag is the same request it is today, so nothing built changes meaning. The
  > query itself is not built — the current interface selects one label — so
  > the work is an R1 task carrying the acceptance above, and the contract
  > stays [record tags](../../docs/03-records.md#tags).

- ✅ RD87 Roles keep nested group membership, resolved iteratively with each group processed once (№Q147)
  - Earlier rows: 2026-10-17 owner decision, "groups should be resolved with algo (avoid recursion, mark processed groups)", then "agree"
  - Details: nested membership and processed-group marking are built in every walk; only role assignment walks iteratively, the rest is pending ([№RGW1](TODO.md#group-walk-acceptance)). [№RD9](#recorded-decisions)'s flat terms concern group expressions, not membership
  - Home: [groups](../../docs/01-identity-and-authority.md#groups), current decision [nested group resolution](../../docs/decisions.md#settled)

  > 💬 👤parf elaborate
  >
  > 💬 👤parf groups should be resolved with algo (avoid recursion, mark processed groups)
  >
  > 💬👾 Confirmed, and the requirement is already met in code rather than
  > only intended. `internal/core/assigned_roles.go:71-91` expands membership
  > with an explicit `todo` stack and a `visited` map — not recursion — and a
  > group already processed is skipped, which is what makes the documented
  > "including cycles" true instead of hopeful. The walk also stops at
  > `AdministratorsGroup`, so the protected group stays direct-only. So nested
  > membership is retained, the older flat-groups wording is retired, and
  > group expressions stay [R1.3](../R1.3/composed-groups.md#group-expressions).
  > Nothing changes in code; the plan wording is what moves.
  >
  > ✅ 💡👾 Recommend confirming the existing nested-membership behavior 🌟 while retaining the explicit non-recursive traversal and processed-group tracking already requested. That handles cycles without changing who receives roles. The runner-up ⭐ is to leave membership policy open while keeping the algorithm requirement; it needs a concrete access example showing what should differ.
  >
  > 💬 👤parf agree
  >
  > 💬👾 Closed as [№RD87](DECISIONS.md#recorded-decisions), with a
  > correction to my turn above: "already met in code" holds for role
  > assignment only. All four group walks mark processed groups, but the ACL
  > check (`memberThrough`, `manage.go:287`), the directory index
  > (`reachThrough`, `users.go:829`) and publication expansion (`deliverTo`,
  > `deliverto.go:114`) still recurse. Who receives what is unchanged; making
  > those three iterative is now [№RGW1](TODO.md#group-walk-acceptance).

- ✅ RD43 No serve-only grant: the runner serves what it created and what an Owner hands over (№Q164)
  - Earlier rows: 2026-10-17 owner decision; [№M.10](TODO.md#runner-waves) made it unneeded
  - Home: [who it runs as](runner-implementation.md#who-it-runs-as)

- ✅ RD44 The formats of `agent.json`, `agents.json` and the `status` answer
  - Earlier rows: 2026-10-16 owner approval, for [№M.1](TODO.md#runner-waves)
  - Home: [file formats](runner-config.md#file-formats)

- ✅ RD88 The runner's env files are in the bus's one env-file syntax, the official dotenv format, read by the parser the daemon checks a secret with (№Q171–№Q173)
  - Earlier rows: 2026-10-17 owner decisions, "basic shell syntax as all env files do", "universal", no `$` expansion and no command substitution, then "lets implement official dotenv spec"; no legacy form until release
  - Home: [env-file syntax](../../docs/03-records-service.md#env-file-syntax), [file formats](runner-config.md#file-formats)

- ✅ RD46 What the runner does
  - Earlier rows: [№D211](../done/R0.8-MVP/done/decisions-before-rewrite.md#decision-history-before-the-documentation-rewrite), [№D212](../done/R0.8-MVP/done/decisions-before-rewrite.md#decision-history-before-the-documentation-rewrite)
  - Home: [definition](runner-implementation.md#what-the-runner-does)

- ✅ RD47 Who it runs as
  - Earlier rows: [№D213](../done/R0.8-MVP/done/decisions-before-rewrite.md#decision-history-before-the-documentation-rewrite)
  - Home: [definition](runner-implementation.md#who-it-runs-as)

- ✅ RD48 Runner unit
  - Earlier rows: [№D199](../done/R0.8-MVP/done/decisions-before-rewrite.md#decision-history-before-the-documentation-rewrite), [№D200](../done/R0.8-MVP/done/decisions-before-rewrite.md#decision-history-before-the-documentation-rewrite), [№D201](../done/R0.8-MVP/done/decisions-before-rewrite.md#decision-history-before-the-documentation-rewrite)
  - Home: [definition](runner-implementation.md#runner-unit)

- ✅ RD49 Where it runs
  - Earlier rows: [№D209](../done/R0.8-MVP/done/decisions-before-rewrite.md#decision-history-before-the-documentation-rewrite)
  - Home: [definition](runner-implementation.md#where-it-runs)

- ✅ RD50 Reaching the runner
  - Earlier rows: [№D197](../done/R0.8-MVP/done/decisions-before-rewrite.md#decision-history-before-the-documentation-rewrite), [№D198](../done/R0.8-MVP/done/decisions-before-rewrite.md#decision-history-before-the-documentation-rewrite), [№D208](../done/R0.8-MVP/done/decisions-before-rewrite.md#decision-history-before-the-documentation-rewrite)
  - Home: [definition](runner-implementation.md#reaching-the-runner)

- ✅ RD51 What an instance is
  - Earlier rows: [№D129](../done/R0.8-MVP/done/decisions-before-rewrite.md#decision-history-before-the-documentation-rewrite), [№D202](../done/R0.8-MVP/done/decisions-before-rewrite.md#decision-history-before-the-documentation-rewrite), [№D207](../done/R0.8-MVP/done/decisions-before-rewrite.md#decision-history-before-the-documentation-rewrite), [№D210](../done/R0.8-MVP/done/decisions-before-rewrite.md#decision-history-before-the-documentation-rewrite)
  - Home: [definition](runner-implementation.md#what-an-instance-is)

- ✅ RD52 The three env layers
  - Earlier rows: [№D203](../done/R0.8-MVP/done/decisions-before-rewrite.md#decision-history-before-the-documentation-rewrite), [№D204](../done/R0.8-MVP/done/decisions-before-rewrite.md#decision-history-before-the-documentation-rewrite)
  - Home: [definition](runner-implementation.md#the-three-env-layers)

- ✅ RD53 What the child is told
  - Earlier rows: [№D205](../done/R0.8-MVP/done/decisions-before-rewrite.md#decision-history-before-the-documentation-rewrite), [№D206](../done/R0.8-MVP/done/decisions-before-rewrite.md#decision-history-before-the-documentation-rewrite)
  - Home: [definition](runner-implementation.md#what-the-child-is-told)

- ✅ RD54 Long-lived agents
  - Earlier rows: [№D120](../done/R0.8-MVP/done/decisions-before-rewrite.md#decision-history-before-the-documentation-rewrite), [№D122](../done/R0.8-MVP/done/decisions-before-rewrite.md#decision-history-before-the-documentation-rewrite)
  - Home: [definition](runner-implementation.md#long-lived-agents)

- ✅ RD55 A kept child may hold several messages in flight, opt-in with `--in-flight K`; answers match on topic and tag (№Q13)
  - Earlier rows: 2026-09-30 owner decision; for owner review: one at a time stays the default
  - Home: [long-lived agents](runner-implementation.md#long-lived-agents)

- ✅ RD56 One name on many hosts
  - Earlier rows: [№D123](../done/R0.8-MVP/done/decisions-before-rewrite.md#decision-history-before-the-documentation-rewrite), [№D124](../done/R0.8-MVP/done/decisions-before-rewrite.md#decision-history-before-the-documentation-rewrite), [№D125](../done/R0.8-MVP/done/decisions-before-rewrite.md#decision-history-before-the-documentation-rewrite), [№D128](../done/R0.8-MVP/done/decisions-before-rewrite.md#decision-history-before-the-documentation-rewrite)
  - Home: [definition](runner-implementation.md#one-name-on-many-hosts)

- ✅ RD57 On demand
  - Home: [definition](runner-implementation.md#on-demand)

- ✅ RD58 Message routing
  - Home: [definition](runner-implementation.md#many-names-into-one-inbox)

- ✅ RD59 Additional script forms
  - Earlier rows: [№D61](../done/R0.8-MVP/done/decisions-before-rewrite.md#decision-history-before-the-documentation-rewrite), [№D118](../done/R0.8-MVP/done/decisions-before-rewrite.md#decision-history-before-the-documentation-rewrite), [№D119](../done/R0.8-MVP/done/decisions-before-rewrite.md#decision-history-before-the-documentation-rewrite), [№D121](../done/R0.8-MVP/done/decisions-before-rewrite.md#decision-history-before-the-documentation-rewrite)
  - Home: [definition](runner-implementation.md#additional-script-forms)

- ✅ RD60 The list of what is installed
  - Earlier rows: [№D138](../done/R0.8-MVP/done/decisions-before-rewrite.md#decision-history-before-the-documentation-rewrite), [№D139](../done/R0.8-MVP/done/decisions-before-rewrite.md#decision-history-before-the-documentation-rewrite), [№D140](../done/R0.8-MVP/done/decisions-before-rewrite.md#decision-history-before-the-documentation-rewrite)
  - Home: [definition](runner-implementation.md#the-list-of-what-is-installed)

- ✅ RD61 What it comes after
  - Earlier rows: [№D141](../done/R0.8-MVP/done/decisions-before-rewrite.md#decision-history-before-the-documentation-rewrite), [№D142](../done/R0.8-MVP/done/decisions-before-rewrite.md#decision-history-before-the-documentation-rewrite), [№D143](../done/R0.8-MVP/done/decisions-before-rewrite.md#decision-history-before-the-documentation-rewrite)
  - Home: [definition](runner-implementation.md#what-it-comes-after)

- ✅ RD62 Backing it up
  - Earlier rows: [№D136](../done/R0.8-MVP/done/decisions-before-rewrite.md#decision-history-before-the-documentation-rewrite), [№D137](../done/R0.8-MVP/done/decisions-before-rewrite.md#decision-history-before-the-documentation-rewrite), [№D144](../done/R0.8-MVP/done/decisions-before-rewrite.md#decision-history-before-the-documentation-rewrite)
  - Home: [definition](../R1.1/backups.md#backing-it-up)

- ✅ RD89 Chaining uses the realm as its namespace; template identity keeps `/` (№Q20)
  - Why: owner selected option 1 and confirmed it
  - Date: 2026-10-17
  - Home: [chaining](../R1.2/federation.md#chaining)
  - Question: A chaining namespace and an agent template both want the `/`
  - (x) The realm already is the namespace — `#ci@team`, `#mail@company.upstream`; no grammar change, and `team/ci` is deleted from the plan 🌟
  - 🚫 Keep `team/ci` and give chaining its own separator from `.`, `_`, `-` ⭐ — owner selected the recommended alternative
  - 🚫 Drop namespaced ids entirely; resolution order decides which node answers — owner selected the recommended alternative
  > 💬 👤parf elaborate
  >
  > 💬 👤parf come with ideas
  >
  > 💬👾 Three ways out, and the first costs nothing. **1. The realm already is
  > the namespace.** [Names](../../docs/01-identity-and-authority.md#names) says
  > the realm "identifies a namespace, not the process's physical location", it
  > excludes `/` and `@`, and it allows `.` — so `#ci@team` and
  > `#mail@company.upstream` need no new separator and no grammar change. The
  > same section says the template is "part of the identity, not a lookup", and
  > a chaining namespace is a lookup concern by definition, so `team/ci` is in
  > the wrong slot by the document's own rule. **2.** Keep `team/ci` and give
  > chaining a separator from the free set (`.`, `_`, `-`): a grammar change,
  > and every written name migrates. **3.** Drop namespaced ids altogether —
  > resolution order already decides which node answers, so the name needs no
  > prefix. I would take 1 and delete the `team/ci` notation from the plan.
  >
  > 💬 👤parf 1
  >
  > ✅ 💡👾 Recommend the realm-as-namespace option 🌟. It uses the existing name grammar and keeps template identity distinct from lookup. A separate chaining separator is the runner-up ⭐ if realm naming cannot express the required scope; it would need a separately approved grammar change.
  >
  > 💬 👤parf agree
  >
  > 💬👾 Recorded as №RD89; the accepted substance is in [chaining](../R1.2/federation.md#chaining).

- ✅ RD90 Shared executable conformance cases specify the protocol supported by client libraries (№Q17)
  - Why: owner agreed to the recommended conformance-first specification; no new wire schema
  - Date: 2026-10-17
  - Home: [protocol conformance](../../src/clients/README.md#protocol-conformance)
  - Question: How `protocol` is specified across client languages
  - (x) A conformance suite as the specification — one shared fixture of request and answer pairs every client must reproduce 🌟
  - 🚫 A prose contract in `docs/`, one section per call ⭐ — owner selected the recommended alternative
  - 🚫 A schema and a generator (JSON Schema or an IDL) — owner selected the recommended alternative
  > 💬 👤parf come with ideas.
  > for now we support what we know
  >
  > 💬👾 Taking "support what we know" as the constraint, three forms, cheapest
  > first. **1. A conformance suite as the specification.** The six clients
  > exist; one shared fixture of request and answer pairs that every client must
  > reproduce defines the protocol by example, fails loudly the moment a client
  > drifts, and introduces no new language. **2. A prose contract** in `docs/`,
  > one section per call: it reads well, it cannot be executed, and it rots
  > without anyone noticing. **3. A schema and a generator** — JSON Schema or an
  > IDL — the only form that removes hand-written parsing, and also the most
  > work, and it fixes a wire format before one has been asked for. I would
  > start at 1, because it costs a fixture and a check and it is what makes 3
  > safe later: a generator is only trustworthy once something independent says
  > what its output must do.
  >
  > ✅ 💡👾 Recommend the conformance suite as the first authority 🌟, starting with the calls the six clients already support. It makes disagreement executable. A prose contract is the runner-up ⭐ for explaining those calls; it can accompany the tests without becoming a second wire authority. Defer a generator until its output can be checked against independent examples.
  >
  > 💬 👤parf agree
  >
  > 💬👾 Recorded as №RD90; the accepted substance is in [protocol conformance](../../src/clients/README.md#protocol-conformance).

- ✅ RD91 Federation moves from R1 to R1.2 (№Q137)
  - Why: owner moved the topic; R1 no longer carries chaining or its later-stage prerequisites
  - Date: 2026-10-17
  - Home: [R1.2 federation](../R1.2/federation.md#chaining)
  - Question: Whether R1's chaining is a lookup-only fallthrough without AUTH, signed generations and peer sync, or waits for R1.1
  > 💬 👤parf move federation for R1.2
  >
  > 💬👾 Understood: federation leaves R1 for R1.2, which answers the question
  > by removing it — R1 has no chaining, so it needs nothing from R1.1. What
  > moves with it: the topic file, its Dependencies item, the acceptance line
  > that federation must be exercised across distinct nodes, and №Q20, since
  > the `/` conflict only bites once chaining exists. R1's scope row and the
  > Next step paragraph lose their federation clause. The R1 plan keeps one
  > line saying where it went, so the history stays followable.
  >
  > 💬👾 Recorded as №RD91; the accepted substance is in [R1.2 federation](../R1.2/federation.md#chaining).

- ✅ RD93 The systemd start/restart/reload application-role tier is named `operate` (№RQ1)
  - Why: owner accepted the proposed name
  - Date: 2026-10-17
  - Home: [systemd](agents.md#systemd)
  - Question: What should the systemd start/restart/reload role tier be named?
  > 💬 👤parf ok
  >
  > 💬👾 Reading that as yes to the proposal: the tier is named `operate`, so
  > systemd's three tiers are no role (`list`, `status`), `operate` (adding
  > `start`, `restart`, `reload`) and `admin` (adding `stop`, `enable`,
  > `disable`). It is a legal role name — lowercase ASCII letters only, within
  > [the alphabet](../../docs/03-records-agent.md#roles) — and it reaches a
  > caller as `AB_ROLE_OPERATE=1`. Say otherwise and I will change it; the
  > follow-up is to write the name into [agents](agents.md#systemd) and record
  > the decision, which I will do as its own commit rather than inside this
  > answering pass.
  >
  > 💬👾 Recorded as №RD93; the accepted substance is in [systemd](agents.md#systemd).

- ✅ RD92 The assigned-role representation and duplicate-grant behavior are owner-confirmed (№Q146)
  - Details: the first two checkboxes were selected; applicable record kinds remained unselected and are not treated as approval
  - Question: Confirm the implemented assigned-role representation, duplicate actor grants and applicable record kinds
  - [x] Keep role assignments in existing `allow` terms such as `bob(deploy)` and `@dev(deploy, read_only)`
  - [x] Keep separate same-actor grants and union their matching roles; remove a bare actor across its grants, or a decorated grant by its role set
  - Date: 2026-10-17
  - Home: [current roles](../../docs/03-records-agent.md#roles)
  - Completed by: [№RD95](#recorded-decisions), applicability to ACL-bearing records

- FileScan and DBSync decisions, moved from [R1.1 decisions](../R1.1/DECISIONS.md#recorded-decisions) on 2026-11-11 with their plans; questions keep their R1.1 records.

- **Q355 FileScan's first root is `/home/parf/src/mdhouse` for `#filescan/mdhouse` on the user-account runner, controlled by mdhouse as Maintainer** — Owner, 2026-11-06.
  - Home: [resolved](../R1.2/resolved.md#Q355).
- **Q372–Q375 FileScan gets a finite `sync` on on-demand instances only: a bounded call that resumes, removal of files gone from the folder, `max_per_scan` as the run bound** — Owner, 2026-11-06.
  - Home: [resolved](../R1.2/resolved.md#Q372), [on-demand sync](filescan.md#on-demand-sync).
- **Q334, Q305–Q310, Q314–Q320 Build FileScan and DBSync: shared core, replay the existing base by default, system paths allowed, MySQL and PostgreSQL first** — Owner, 2026-11-05.
  - Home: [resolved](../R1.2/resolved.md#Q334).
- **FileScan host boundary** — Owner, 2026-11-05 (Q308).
  - Home: [host and sandbox](filescan.md#host-and-sandbox).
- **FileScan watch roots are the node owner's** — #ab-dir, 2026-11-05 (replaces the record Owner setting `dir`).
  - Home: [host and sandbox](filescan.md#host-and-sandbox).
- **FileScan content** — Owner, 2026-11-01 and 2026-11-05.
  - Home: [what a message carries](filescan.md#what-a-message-carries).
- **Kept-process deployment** — Owner, 2026-11-05.
  - Home: [host and sandbox](filescan.md#host-and-sandbox), [DBSync decisions](dbsync.md#decisions).
- **DBSync credential boundary** — Owner, 2026-11-05.
  - Home: [DBSync decisions](dbsync.md#decisions), [who may use it](dbsync.md#who-may-use-it).
- **Filescan: file contents go inline, bigfile only as the fallback** — Owner, 2026-11-01.
  - Home: [what a message carries](filescan.md#what-a-message-carries).
- **Filescan: state is one atomically written file in the work directory** — Owner, 2026-11-01.
  - Home: [state](filescan.md#state).
- **Filescan: one scan at a time** — Owner, 2026-11-01.
  - Home: [how it works](filescan.md#how-it-works).
- **Filescan: change notification** — Owner, 2026-11-01.
  - Home: [finding changes](filescan.md#finding-changes).
- **Filescan: the `mode` setting** — Owner, 2026-11-01.
  - Home: [modes](filescan.md#modes).
- **Filescan: host, authority and the mass-delete guard** — Owner, 2026-11-01.
  - Home: [host](filescan.md#host-and-sandbox), [who may use it](filescan.md#who-may-use-it), [guard](filescan.md#the-mass-delete-guard).

## Assigned roles implementation planning

- ✅ RD63 Prepare a checkbox plan and peer review, with efficient handling when no roles are assigned
  - Date: 2026-10-16
  - Home: [implementation checklist](done/roles-implementation.md#assigned-roles-implementation)

- ✅ RD64 Include role descriptions and usage in agent-edit mouseover help
  - Date: 2026-10-16
  - Home: [face checklist](done/roles-implementation.md#faces-and-persistence)

## Backup encryption choice

- ✅ RD65 User-key backup encryption
  - Why: Reuse the user's existing key and an established tool; owner instruction
  - Date: 2026-09-13
  - Home: [runner § backing it up](../R1.1/backups.md#backing-it-up)

## Distribution choice

- ✅ RD66 Published release distributions
  - Why: Owner requests installation and container startup without a source build
  - Date: 2026-09-13
  - Home: [Release artifacts](distribution.md#release-artifacts), [container runtime](distribution.md#container-runtime)

## Open

Unresolved choices live in [questions](QUESTIONS.md#open-questions).

## Superseded

- 🚫 RD45 The env files are dotenv, read by the runner's own parser, `\n` and `\t` decoded in double quotes and spaces allowed in an unquoted value (2026-10-16)
  - Replaced by: [the bus's env-file syntax](../../docs/03-records-service.md#env-file-syntax) (RD88, №Q171), 2026-10-17

- 🚫 RD67 Wider role alphabet proposed earlier on 2026-10-16
  - Replaced by: [Existing shell-safe naming alphabet](../../docs/03-records-agent.md#roles), owner clarification on the same day

- 🚫 RD68 The implementation's role-specific length cap
  - Replaced by: [Revised naming policy](../../docs/03-records-agent.md#roles), 2026-10-16

- 🚫 RD69 A Resource is an Agent in disguise, and the bus switches the read (№Q112, 2026-09-23)
  - Replaced by: [Resource records](done/resources.md#resource-records): a card; its source, an Agent or an MCP Service, answers, 2026-09-30

- 🚫 RD70 A kept process is sent `STOP` and `RELOAD` as messages it must understand, and a range needs `STOP` (№Q150, 2026-10-16)
  - Replaced by: [Stop and reload](runner.md#stop-and-reload): `SIGTERM` and `SIGHUP` for every agent, the same day (№Q156)

- 🚫 RD71 Locks in a Group, its members their ACL (2026-09-30, built 0.8.66)
  - Replaced by: [Locks on a record](../../docs/01-identity-and-authority.md#shared-locks), the same day

- 🚫 RD72 Global lock names in one default set, a set granted by its own ACL, and only the holder releasing
  - Replaced by: [Locks in a Group](done/locks.md#shared-locks), 2026-09-30

- 🚫 RD73 On the bus the runner is a User, `agent-bus-runner`, owning `#runner@<host>` and every agent it registers, the deployer its Maintainer, an existing name transferred to it (2026-10-16)
  - Replaced by: [The runner as its person's agent](runner-implementation.md#who-it-runs-as) ([№M.10](TODO.md#runner-waves)), 2026-10-17

- 🚫 RD74 The runner reads one inbox: each agent forwards to it with `deliver_to`, read by `original_to` (№Q162), serving only names its User owns (№Q163) (2026-10-16)
  - Replaced by: [Each agent on its own inbox](runner-implementation.md#many-names-into-one-inbox) ([№M.10](TODO.md#runner-waves)), 2026-10-17; the daemon's `original_to` filter stays built

- 🚫 RD75 Telegram, systemd and logwatch are built in R1, with the runner that keeps them; the rest of the catalogue stays R1.2
  - Replaced by: [What moved, and what R1 adds](agents.md#what-moved-and-what-r1-adds)
  - Earlier rows: 2026-10-17 owner instruction; the design stays the [catalogue](../R1.2/services.md#the-catalogue)'s

- 🚫 RD76 The telegram agent starts from `/rd/bin/telegram-post`, and its instance declares a default channel
  - Replaced by: [Telegram](agents.md#telegram)
  - Earlier rows: 2026-10-17 owner instruction; the script's implicit first-chat default does not survive

- 🚫 RD77 The telegram token is the record's bus secret, and nothing reads `~/.codex/telegram.toml`
  - Replaced by: [Telegram](agents.md#telegram)
  - Earlier rows: 2026-10-17 owner decision; the TOML is where a person copies the working token from once, and no part of the agent depends on it (№Q169)

- 🚫 RD78 The systemd agent is one name with three role tiers, read-only without a role
  - Replaced by: [Systemd](agents.md#systemd)
  - Earlier rows: 2026-10-17 owner instruction; it revises the catalogue's per-name rule, and the tier check sits inside the privileged process (№Q168)

- 🚫 RD79 A privileged agent is standalone: its own root unit and install script, served by `agent-bus run`, never by the runner
  - Replaced by: [Systemd](agents.md#systemd)
  - Earlier rows: 2026-10-17 owner decision; the runner's `NoNewPrivileges` and sandbox make it unable to keep one, so this is a second keeping model rather than a systemd exception (№Q170)

- 🚫 RD80 `agent.json` may ask for less, never more
  - Replaced by: [Systemd](agents.md#systemd)
  - Earlier rows: 2026-10-17 owner decision; the file ships inside the agent's own checkout, so a widening key would be a package granting itself privilege

- 🚫 RD81 Logwatch takes syslog beside files and journald, and forwards keyword matches to an agent
  - Replaced by: [Logwatch](agents.md#logwatch)
  - Earlier rows: 2026-10-17 owner instruction; the ring and the verbatim default stay the [catalogue](../R1.2/services.md#reading-the-box)'s

- 🚫 RD20 Federation stays R1 scope, on hold
  - Earlier rows: 2026-09-30 owner decision
  - Replaced by: owner move to R1.2 on 2026-10-17, [№RD91](#recorded-decisions)
  - Home: [federation](../R1.2/federation.md#chaining)


## History

Original wording and superseded choices are preserved in [decision history](../done/R0.8-MVP/done/decisions-before-rewrite.md#decision-history-before-the-documentation-rewrite). Original row identifiers are mapped in [migration evidence](../done/R0.8-MVP/done/document-migration.md#decision-mapping).
