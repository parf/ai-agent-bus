# R1.1 questions

<!-- AB: #ab-ceo -->

## Open questions

Only unresolved choices, in [agent markup](http://localhost:7777/mdhouse/doc/agent-markup.md). IDs keep their migration identity; missing numbers belong to another plan.

## Batch AI operations

Postponed to [post-1.1](README.md#post-11), after the R1.1 release ([RD208](DECISIONS.md#recorded-decisions)). These choices for [BAT1](TODO.md#post-11-batch-ai-operations) and its [plan](batch.md#batch-ai-operations) wait until then.

<a id="Q427"></a>

- ⏸️ Q427 Where batch jobs live
  - Context: no agent can keep a job across hours today ([how it fits](batch.md#how-it-fits-today)). `#ai` holds the OpenRouter key and `#voyage` the Voyage key; RAG never holds a provider key ([how RAG is built](../../docs/agents/rag.md#how-it-is-built))
  - Settled by: the owner
  - ( ) In the agent that holds the key: `#ai` for prompts over OpenRouter's batch API, `#voyage` for RAG embeddings over Voyage's, sharing one job helper 🌟
  - ( ) One new batch agent that holds its own provider keys and runs every job ⭐
  > 💡👾 In the key holder: no new place holds a key, and each proxy already masks its provider's errors and reports the cost.

<a id="Q428"></a>

- ⏸️ Q428 What the first build covers
  - Context: a prompt over many items needs only `#ai` and OpenRouter. Bulk RAG also changes RAG's upsert from "answered when stored" to "accepted now, stored later", and it saves only on embeddings, since Jev has no batch path ([how it fits](batch.md#how-it-fits-today))
  - Settled by: the owner
  - ( ) Prompts over many items first, then bulk RAG on the same job pattern 🌟
  - ( ) Both in one build ⭐
  - ( ) Bulk RAG only
  > 💡👾 Prompts first: they prove the job, progress and expiry handling on one agent before RAG's storage contract changes.

<a id="Q429"></a>

- ⏸️ Q429 What happens to unfinished items after expiry or cancel
  - Context: a missing result does not prove the request never ran, and a resend can pay twice ([expiry](batch.md#when-a-batch-expires-or-partly-fails))
  - Settled by: the owner
  - ( ) The job ends naming them; the caller starts a new job for them 🌟
  - ( ) The job resubmits expired items once, by itself ⭐
  > 💡👾 The caller resubmits: the bus never repeats an uncertain write by itself ([uncertain outcomes](../../docs/04-messaging.md#timeouts-and-uncertain-outcomes)).

<a id="Q430"></a>

- ⏸️ Q430 Who may start a batch job, and how much it may spend
  - Context: the spend is committed at submit, and through OpenRouter only OpenAI and Google Vertex batches can be cancelled. At OpenRouter and OpenAI the texts stay at the provider for up to 30 days ([cost and limits](batch.md#cost-and-limits))
  - Settled by: the owner
  - ( ) The Owner and Maintainers, with a per-job cap on items and estimated cost in Configuration, checked before submit 🌟
  - ( ) Anyone `#ai`'s ACL admits, with the same cap ⭐
  - ( ) The Owner and Maintainers, with no cap
  > 💡👾 Owner and Maintainers with a cap: `image`, the other paid bulk method, is already theirs only ([images](../../docs/agents/ai.md#images)), and the cap is the only stop that works before the money is spent.

<a id="Q431"></a>

- ⏸️ Q431 Whether batch runs before the owner accepts its data retention
  - Context: an OpenRouter batch keeps the requests and results for 30 days, cannot run where privacy settings require Zero Data Retention, and runs on US infrastructure; OpenAI keeps batch files 30 days by default ([what providers offer](batch.md#what-providers-offer)). OpenRouter's guide sends Zero Data Retention use to its sync API, which `#ai` uses today
  - Settled by: the owner
  - ( ) Off until the owner turns it on in `#ai`'s Configuration; the setting names the 30-day retention 🌟
  - ( ) On for whoever may start a job ([Q430](#Q430)); `#ai`'s user doc names the retention ⭐
  > 💡👾 Off until turned on: a batch keeps every text at the provider for a month, which a sync call need not, so the owner accepts that once, knowingly.

## Antigravity CLI launcher

Open choices for [№AGY1](TODO.md#post-11-antigravity-cli-launcher) and its [plan](ab-agy.md#antigravity-cli-launcher-ab-agy).

<a id="Q473"></a>

- ✅ Q473 `ab-agy` is the interactive launcher only; no Web Face Ask AI runtime for `agy` in this build
  - Context: interactive `ab-agy` uses the TUI plus `SessionStart` handoff and `agentapi send-message`; Web Face Ask AI would instead need a headless bridge over `agy acp` or `--input-format stream-json` ([native primitives](ab-agy.md#native-agy-primitives))
  - Settled by: the owner
  - (x) Interactive `ab-agy` launcher first; defer Web Face Ask AI support for `agy` to a follow-up 🌟
  - ( ) Ship both interactive `ab-agy` and Web Face Ask AI (`agy acp`) in one build ⭐
  > 💡👾 Interactive launcher first: it proves the plugin, hook handoff and push delivery with no Web Face or runner changes, and Ask AI already supports Claude, Codex and OpenCode.
  > 💬 Parf (2026-12-07): no Web Face Ask AI on `agy` in this build.

<a id="Q474"></a>

- ❓ Q474 Terminal glyph and tab palette for `ab-agy`
  - Context: each launcher has a distinct glyph and palette ([terminal appearance](../../docs/06-launchers.md#terminal-appearance)): ✴️ blue/cyan for Claude, ❇️ green for Codex, 👾 violet for OpenCode; red stays reserved for production
  - Settled by: the owner
  - ( ) 🪐 (or 🚀) with an amber/gold palette 🌟
  - ( ) ✦ with a teal/indigo palette ⭐
  > 💡👾 🪐 with amber/gold: clearly distinct from Claude's blue/cyan, Codex's green, OpenCode's violet and production red, and reads cleanly in narrow tabs.
  > 💬 Parf (2026-12-07): keep 🪐 amber/gold in the plan as the recommendation for now; not final.
