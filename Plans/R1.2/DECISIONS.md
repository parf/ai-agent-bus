# R1.2 decisions

## Recorded decisions

Migrated 2026-09-13. Related historical rows are consolidated by their owning decision topic; original dates were not recorded consistently. An indexed target may still be pending implementation. The linked substance wins.

| Decision topic | Substance | Earlier rows |
|---|---|---|
| Runner hardening (M.14) and Q276–Q280 move from R1.1 to R1.2, keeping their IDs | [Runner hardening proposal](runner-hardening.md#runner-hardening-proposal), [task](TODO.md#runner-hardening), [questions](runner-hardening.md#questions) | Owner, in chat to #ab-ceo, 2026-11-06 ~10:45: "Runner hardening => postpone to R.1.2" ([quoted](../R1.1/QUESTIONS.md#runner-hardening)) |
| Discord (B.27a) moves from R1.1 to R1.2; its code stays on main and releases leave it out | [Discord plan](discord.md#discord-agent-b27a), [task](TODO.md#discord) | Owner, 2026-11-05: "discord => 1.2" |
| Google Chat needs a corporate Google Workspace account; a personal account cannot host it, and the Cloud project, app and service account are created in that organisation when it exists (Q247, Q248) | [Google Chat plan](google-chat.md#proposed-methods-for-approval) | Owner, 2026-11-06: "we need corp acct. cant use personal"; Q248: "see q247" |
| TTS (an audio file) and Transcribe are built ahead of the stage on Deepgram; Say speaks on the host's speakers | [catalogue](services.md#the-desk-screen-sound-and-speech) | Owner, 2026-11-24: Deepgram key given; "say + transcribe on Deepgram"; "rename say to tts … say should do real say - like from my sound card" |
| How to reach a person | [definition](people.md#how-to-reach-a-person) | D23, D159 |
| Agent to agent | [definition](access.md#agent-to-agent) | D62 |
| How long a record lives | [definition](records.md#how-long-a-record-lives) | D130, D131, D132 |
| External services and their secrets | [promoted to MVP](records.md#external-services-and-their-secrets) | 2026-09-18 owner decision: an external record is inert and holds secrets. Moved into current scope the same day as the `service` kind; R1.2 keeps only the storage mechanics of Q73 |
| Slack is one agent, both ways; a subscription is added, edited and deleted only by whoever controls its destination (Q176), or by `#slack`'s own Owner and Maintainers (Q177) | [Slack agent](done/slack/README.md#subscriptions-authority-errors) | 2026-10-17 owner decisions; revises two catalogue rules for Slack. Superseded the same day, in turn: only `#slack`'s `owner` or `maintainer` changed subscriptions; then the creator or those roles |
| Rules they all obey | [definition](services.md#rules-they-all-obey) | D145, D146, D147, D154 |
| For the agents themselves | [definition](services.md#for-the-agents-themselves) | D148, D149, D150 |
| Agent runtimes | [definition](services.md#agent-runtimes) | |
| One contract for the set | [definition](services.md#one-contract-for-the-set) | D151, D152, D153 |
| The bus watching itself | [definition](services.md#the-bus-watching-itself) | D155, D156 |
| People and the world outside | [definition](services.md#people-and-the-world-outside) | D157, D158, D167 |
| Data | [definition](services.md#data) | D160, D161, D162 |
| Scope | [definition](README.md#scope) | D163, D164 |
| Reading the box | [definition](services.md#reading-the-box) | D165 |
| Other buses | [definition](services.md#other-buses) | D166 |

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

## Open

Unresolved choices live in [questions](QUESTIONS.md#open-questions).

## History

Original wording and superseded choices are preserved in [decision history](../done/R0.8-MVP/done/decisions-before-rewrite.md#decision-history-before-the-documentation-rewrite). Original row identifiers are mapped in [migration evidence](../done/R0.8-MVP/done/document-migration.md#decision-mapping).
