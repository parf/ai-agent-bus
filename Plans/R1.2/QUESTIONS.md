# R1.2 questions

## Open questions

Only unresolved choices. IDs retain their migration identity; missing numbers belong to another plan.

| ID | Question | Settled by | Context |
|---|---|---|---|
| Q14 | Whether `unshare` becomes a second sandbox backend, for the container where there is no systemd user manager | owner, with the image | [runner § sandboxing](../../docs/06-dedicated-runner.md#sandboxing) |
| Q25 | Whether `kv`'s hash of locks is the daemon's [shared locks](../../docs/01-identity-and-authority.md#shared-locks) under a name, or a second authority | owner | [bundled agents § data](services.md#data) |
| Q26 | Whether the bundled `kv` is still wanted, and optional, now that every record has the daemon's own [key-value store](../../docs/03-records-kv.md#key-value-store) (0.8.77): it would narrow to what that store lacks — a ttl per key, blocking lists and the atomic pull-push, hashes | owner | [bundled agents § data](services.md#data) |
| Q31 | Who may read contact routes: everyone, administrators, or a narrower agent audience | owner | [context](people.md#how-to-reach-a-person) |
| Q32 | Whether record expiry and agent credentials are allowed to change the daemon despite the former whole-stage no-change criterion | owner | [context](README.md#scope) |
| Q73 | How a service secret is stored and rotated, and whether a read is recorded | owner | [external services](records.md#external-services-and-their-secrets) |
| Q419 | How callers reach the [voice agent](voice-agent.md#voice-agent): a browser or desktop microphone only, or also a phone number through a carrier (Telnyx already sends SMS here), and whether calls are recorded | owner | [voice agent](voice-agent.md#shape) |
| Q420 | Whether [`#asana` and `#linear`](trackers.md#work-trackers) use a personal token per workspace or an OAuth app acting for each person | owner | [trackers](trackers.md#shape) |
| Q421 | Whether tracker changes reach the bus through the services' webhooks, which need a public URL, or by polling | owner | [trackers](trackers.md#service-notes) |
| Q475 | How an account signed in through an [outside provider](oauth-login.md#sign-in-with-an-outside-provider) becomes a bus User: only an administrator-created User it is mapped to, or a new User on first sign-in, limited by an allowed list such as an email domain | owner | [rules](oauth-login.md#rules-worth-keeping) |

## Agents context

Identity linkage is deferred to [R1.3 questions](../R1.3/QUESTIONS.md#open-questions).

❓ **Whether `kv` is optional.** It is not in the required minimum
([overview § principles](../../docs/00-overview.md#how-it-works)) and the bus runs without
it — but a store that holds agents' **configuration** is a hard thing to call
optional, because then the agents that keep their config there are optional
too. *Settled by:* owner.

❓ **A hash of locks.** Asked for, and the one item here that would be a
**second lock authority**: the daemon grants named locks as of R1
([messaging § shared locks](../R1.0-Release/done/locks.md#shared-locks)), and two things
granting locks is exactly what that section argues against — more so now that
the store is `kvrocks`, where such a lock would be that server's rather than
the bus's. What a set of locks is *for* is written down there now ([a set of
locks](../R2.0-Future/lock-sets.md#a-set-of-locks)), so the question left is narrower:
whether `kv` shows them at all, or callers ask the daemon. `setNX` with a ttl
is already a lock in everything but name, which is why this is worth settling
rather than leaving to whatever each caller invents. Either these *are*
the daemon's locks under a name, or the kv holds them itself and then a `kv`
that is a **pool** cannot be correct. *Settled by:* owner.

## People context

❓ **Who may read somebody else's.** Writing is settled — a maintainer, and
nobody else ([who may write a record](../../docs/01-identity-and-authority.md#users-and-profiles)). Reading is
not: a phone number is not an avatar, and the alerter needs everybody's.
*Settled by:* owner, with the ACL.

## Messaging agents

- ❓ Q244 Discord: who creates and owns the application and bot, for which server
  - Context: needed before any live test; no sign-up was made. Moved from R1 to R1.1, then to R1.2 with the Discord agent ([plan](discord.md#open-for-the-owner))
  - Proposal: the owner names the account and the server
  - Impact: none of the Discord agent can be tried live before this
  - Settled by: the owner

Google Chat ([B.27b](TODO.md#objective), [plan](google-chat.md#proposed-methods-for-approval)) moved here from R1 (owner, 2026-11-01: a corporate account is needed). No sign-up or live call was made.

- ✅ Q247 → [Google Chat needs a corporate Workspace account](DECISIONS.md#recorded-decisions)

- ✅ Q248 → [Google Chat needs a corporate Workspace account](DECISIONS.md#recorded-decisions)

[№Q244](../R1.2/QUESTIONS.md#messaging-agents) moved to R1.2 with Discord (owner, 2026-11-05).

## Runner hardening

Moved from R1.1 with M.14 (owner, 2026-11-06): 5 open questions in [runner hardening](runner-hardening.md#questions) (№Q276–Q280).

Moved to R1.2 with M.14: 5 open questions in [runner hardening](../R1.2/runner-hardening.md#questions) (№Q276–Q280).

> 💬 👤parf (in chat to #ab-ceo, 2026-11-06 ~10:45): "Runner hardening => postpone to R.1.2"

## Windows CLI

- ✅ Q268 → [№Q268](resolved.md#Q268)

## Light client

Open choices for the [light client](light-client.md#light-client). Recommendations are marked 🌟.

- ✅ Q480 → [№Q480](resolved.md#Q480)

- ❓ Q481 Whether Linux and macOS go first, or wait for the Windows launchers as settled on 2026-10-30
  - Context: [GO.1](TODO.md#go-only-client) waits for WIN.3, so the memory saving waits for Windows
  - ( ) Linux and macOS first; Windows reuses the backend and connectors 🌟
  - ( ) Keep the order: Windows first ⭐
  - Relayed answer, 2026-12-22, through #claude/parf-home: Linux and macOS first, Windows later; to be confirmed by the owner before LC.1
  - Settled by: the owner
  > 💡👾 Linux and macOS first: the users are there and we can test it on our own sessions.

- ❓ Q482 How a session reaches the light client backend, since the [backend rules](light-client.md#rules-for-the-backend) say no network port by default while the [direct connections](light-client.md#direct-connection-trials) use loopback HTTP
  - Context: a loopback port can be reached by every account on the machine, with only the per-session token in the way; the Unix socket is guarded by its owner-only mode and the peer's user ID
  - ( ) A loopback port with a per-session token: no extra process per session for Codex and OpenCode; the token is the only guard against other local accounts
  - ( ) A stdio connector for every runtime: one small Go process per session per runtime, talking to the backend over the Unix socket; its memory is unmeasured (the trial backend used about 1.6 MB private), against today's 30 MB of bun per session
  - ( ) The Unix socket wherever a runtime accepts one, stdio connectors elsewhere: no port; which runtimes accept a socket is unchecked, so the process count is unknown until LC.1 checks it
  - Settled by: the owner

## MCP agents

- ✅ Q178 → [№Q178](resolved.md#Q178)

## Registry context

[№Q5](../R1.3/QUESTIONS.md#Q5) moved to R1.3 (owner, 2026-11-06), with [№Q367](../R1.3/QUESTIONS.md#Q367), which asks whether the whole peer registry follows it.

## Access context

[№Q16](../R2.0-Future/QUESTIONS.md#Q16) moved with the new auth work (owner, 2026-11-05).

[№Q6](../R2.0-Future/QUESTIONS.md#Q6) moved with the new auth work (owner, 2026-11-05).

- ✅ Q323 → [№Q323](resolved.md#Q323)

- ✅ Q326 → [№Q326](resolved.md#Q326)

- ✅ Q339 → [№Q339](resolved.md#Q339)

- ✅ Q328 → [№Q328](resolved.md#Q328)

## Auth context

[№Q4](../R2.0-Future/QUESTIONS.md#Q4) moved with the new auth work (owner, 2026-11-05).

## Authorization refresh

[№Q35](../R2.0-Future/QUESTIONS.md#Q35) moved with the new auth work (owner, 2026-11-05).

## Front door

- 🚫 Q72 → [№Q72](resolved.md#Q72)

## Agent capabilities

None open: [№Q191](DECISIONS.md#recorded-decisions) is [settled](DECISIONS.md#recorded-decisions); [RT23](TODO.md#agent-capabilities) follows the [capabilities plan](agent-capabilities.md#proposal).

## Runner extensions

- ❓ Q335 M.7: which named-host filtering mechanism, and its format
  - Context: chosen and approved before implementation ([proposal](runner.md#named-hosts))
  - Settled by: the owner
- ✅ Q336 → [№Q336](resolved.md#Q336)

## Root runner

5 open questions (№Q361–№Q365) in the [root runner plan](root-runner.md#questions), the combined README, TODO and questions for RT19 (owner, 2026-11-06).

## Filescan

- ✅ Q334 → [№Q334](resolved.md#Q334)


Open choices for [filescan](../R1.0-Release/filescan.md#questions).

- ✅ Q305 → [№Q305](resolved.md#Q305)

- ✅ Q306 → [№Q306](resolved.md#Q306)

- ✅ Q307 → [№Q307](resolved.md#Q307)

- ✅ Q308 → [№Q308](resolved.md#Q308)

- ✅ Q309 → [№Q309](resolved.md#Q309)

- ✅ Q310 → [№Q310](resolved.md#Q310)

## Filescan on-demand sync

Four open questions for the [on-demand sync](../R1.0-Release/filescan.md#on-demand-sync) (T-48).

<a id="Q372"></a>

- ✅ Q372 → [№Q372](resolved.md#Q372)

<a id="Q373"></a>

- ✅ Q373 → [№Q373](resolved.md#Q373)

<a id="Q374"></a>

- ✅ Q374 → [№Q374](resolved.md#Q374)

<a id="Q375"></a>

- ✅ Q375 → [№Q375](resolved.md#Q375)

## DBSync

Open choices for [dbsync](../R1.0-Release/dbsync.md#questions).

- ✅ Q314 → [№Q314](resolved.md#Q314)

- ✅ Q315 → [№Q315](resolved.md#Q315)

- ✅ Q316 → [№Q316](resolved.md#Q316)

- ✅ Q317 → [№Q317](resolved.md#Q317)

- ✅ Q318 → [№Q318](resolved.md#Q318)

### Live acceptance on this node

DBSync is proven on fixtures and a fake #db. A live run needs these four; no database server runs here today and #db is disabled. The test plan is in `local/ab-w1a/T-38-S3-live-spec.local.md`.

- ❓ Q344 Which engine the live DBSync test runs on
  - Context: both dialects pass the fixture engines; PostgreSQL's `timestamptz` exercises the time-zone guard and mixed-case names, which the fake #db only imitates
  - ( ) PostgreSQL, a local instance on this node, loopback only 🌟
  - ( ) MySQL/MariaDB, a local instance on this node ⭐
  - ( ) An existing database the owner names (host, engine, schema)
  > 💡👾 PostgreSQL: the zoned `updated` path is the riskiest one, and a loopback-only instance keeps the test off shared data.

- ❓ Q345 The database accounts for the live test
  - Context: #db reads as `dbsync_ro` (SELECT on the probe table only, read-only by default); its password lives in the #db instance's Configuration secret, never in the repo
  - ( ) Two accounts: `dbsync_ro` for #db, `dbsync_rw` for the hand-made test changes 🌟
  - ( ) One read-only account; the owner makes the row changes as a superuser ⭐
  > 💡👾 Two accounts: #db never holds a credential that can write, and the test needs no superuser.

- ❓ Q346 Where the probe table lives
  - Context: one table `dbsync_probe` with a primary key, an `updated_at` set on every update, a note column and a `gone` flag
  - ( ) Its own `probe` schema 🌟
  - ( ) The default schema ⭐
  > 💡👾 Its own schema: the grant covers one table and dropping the schema removes the whole test.

- ❓ Q347 Which #db instance the test uses
  - Context: registering an instance, handing its token to the runner and the reload are owner steps (or #ab-ceo's under the standing deploy OK)
  - ( ) A new `#db/probe` instance for this test only, removed after 🌟
  - ( ) Point the main `#db` instance at the probe database ⭐
  > 💡👾 A separate instance: removing it leaves the main #db untouched.

- ✅ Q319 → [№Q319](resolved.md#Q319)

- ✅ Q320 → [№Q320](resolved.md#Q320)

## IMAP large transfer

Open choices for [B.31](TODO.md#imap-large-transfer), parked on
2026-11-01 and moved from R1 with its [plan](imap-large-transfer.md#parked-questions).
[№Q285](../R1.0-Release/DECISIONS.md#recorded-decisions) is settled.
The recommendations below are retained parked proposals.

- ✅ Q281 → [№Q281](resolved.md#Q281)

- ✅ Q282 → [№Q282](resolved.md#Q282)

- ✅ Q283 → [№Q283](resolved.md#Q283)

- ✅ Q284 → [№Q284](resolved.md#Q284)

- ✅ Q286 → [№Q286](resolved.md#Q286)

- ✅ Q287 → [№Q287](resolved.md#Q287)

## Agent pack and runner links

- ✅ Q331 → [№Q331](resolved.md#Q331)
- ✅ Q332 → [№Q332](resolved.md#Q332)

## AI agent settings

- ✅ Q337 → [№Q337](resolved.md#Q337)

## Container image tags

- ❓ Q341 Which image tag after a change to the agent pack only (T-39)
  - Context: the agent pack's version is internal deploy bookkeeping ([№Q331](resolved.md#Q331), revised by [agent versions](agent-versions.md#rules)). The standing image-push OK names "that commit's VERSION and `latest`"; a change to the agents alone does not change the bus VERSION
  - ( ) Keep today's tags: push only when the bus VERSION changes, so agent fixes ship with the next bus bump (several a day) 🌟
  - ( ) Tag `<bus>-agents.<pack>` plus `latest`; never re-push an existing tag ⭐
  - ( ) Re-push the bus tag with the new agents; a tag then no longer names one image
  > 💡👾 Keep today's tags: no new scheme, no change to the standing push OK.

## Agent versions

- ✅ Q393 → [№Q393](resolved.md#Q393)

- ✅ Q394 → [№Q394](resolved.md#Q394)

## Agent images

- ✅ Q395 → [№Q395](resolved.md#Q395)

- ✅ Q396 → [№Q396](resolved.md#Q396)

- ✅ Q397 → [№Q397](resolved.md#Q397)

- ✅ Q398 → [№Q398](resolved.md#Q398)

- ✅ Q400 → [№Q400](resolved.md#Q400)

- ✅ Q401 → [№Q401](resolved.md#Q401)

## Face tool approval

- ❓ Q342 Should OpenCode ask before the bigfile file tools, like Claude and Codex
  - Context: the OpenCode launcher pre-approves every agent-bus tool, the bigfile file tools included (accepted in R1). Claude and the Codex pusher leave the file tools to an operator prompt. The docs now state the difference
  - ( ) OpenCode prompts for the file tools too, so every face has one rule; a small launcher change 🌟
  - ( ) Keep OpenCode's allow-all ⭐
  > 💡👾 One rule for every face: file tools read and write local files, so the operator approves them.

## MCP latest revision

- ✅ Q425 → [№Q425](../R1.1/resolved.md#Q425)

## RAG for mdhouse

- ✅ Q353 → [№Q353](resolved.md#Q353)

The T-49 setup gives mdhouse its own stack on the user-account runner ([№Q353](resolved.md#Q353)): `#rag/mdhouse` with its own `#qdrant/mdhouse`, `#voyage/mdhouse` and `#ai/mdhouse`, collection `rag_mdhouse`, nothing borrowed from the root `#rag`. Three things it needs come from the owner.

- ✅ Q376 → [№Q376](resolved.md#Q376)

- ✅ Q377 → [№Q377](resolved.md#Q377)

- ✅ Q378 → [№Q378](resolved.md#Q378)

- ✅ Q391 → [№Q391](resolved.md#Q391)

## Owner items from 2026-11-06

- ✅ Q354 → [№Q354](resolved.md#Q354)

- ✅ Q355 → [№Q355](resolved.md#Q355)

- ✅ Q356 → [№Q356](resolved.md#Q356)

- ✅ Q359 → [№Q359](resolved.md#Q359)

## Deploy refresh

- ✅ Q402 → [№Q402](../R1.1/resolved.md#Q402)

## AI on Bedrock

[Plan](ai-bedrock.md#decided). Recommendations are marked 🌟.

- ✅ Q476 → [№Q476](resolved.md#Q476)

- ✅ Q477 → [№Q477](resolved.md#Q477)

- ✅ Q478 → [№Q478](resolved.md#Q478)
