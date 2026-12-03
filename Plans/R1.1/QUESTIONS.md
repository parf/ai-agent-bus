# R1.1 questions

<!-- AB: #ab-ceo -->

## Open questions

Only unresolved choices, in [agent markup](http://localhost:7777/mdhouse/doc/agent-markup.md). IDs keep their migration identity; missing numbers belong to another plan.

## Scope

- ⏸️ Q136 Final R1.1 scope
  - Context: [R1.1 scope](README.md#scope)
  - Settled by: the owner
  > 💬 👤parf (in chat, 2026-11-05) no open scope for R1.1 yet, maybe later; so far taking missing parts and fixing bugs/issues
  >
  > 💬👾 Deferred. Until it opens, work is 1.0.x: missing parts and fixes. The owner-approved T-35 (tab titles) and T-36 (`#ai` methods) continue; FileScan and DBSync wait on №Q334.

## Batch AI operations

Open choices for [BAT1](TODO.md#batch-ai-operations) and its [plan](batch.md#batch-ai-operations).

<a id="Q427"></a>

- ❓ Q427 Where batch jobs live
  - Context: no agent can keep a job across hours today ([how it fits](batch.md#how-it-fits-today)). `#ai` holds the OpenRouter key and `#voyage` the Voyage key; RAG never holds a provider key ([how RAG is built](../../docs/agents/rag.md#how-it-is-built))
  - Settled by: the owner
  - ( ) In the agent that holds the key: `#ai` for prompts over OpenRouter's batch API, `#voyage` for RAG embeddings over Voyage's, sharing one job helper 🌟
  - ( ) One new batch agent that holds its own provider keys and runs every job ⭐
  > 💡👾 In the key holder: no new place holds a key, and each proxy already masks its provider's errors and reports the cost.

<a id="Q428"></a>

- ❓ Q428 What the first build covers
  - Context: a prompt over many items needs only `#ai` and OpenRouter. Bulk RAG also changes RAG's upsert from "answered when stored" to "accepted now, stored later", and it saves only on embeddings, since Jev has no batch path ([how it fits](batch.md#how-it-fits-today))
  - Settled by: the owner
  - ( ) Prompts over many items first, then bulk RAG on the same job pattern 🌟
  - ( ) Both in one build ⭐
  - ( ) Bulk RAG only
  > 💡👾 Prompts first: they prove the job, progress and expiry handling on one agent before RAG's storage contract changes.

<a id="Q429"></a>

- ❓ Q429 What happens to unfinished items after expiry or cancel
  - Context: a missing result does not prove the request never ran, and a resend can pay twice ([expiry](batch.md#when-a-batch-expires-or-partly-fails))
  - Settled by: the owner
  - ( ) The job ends naming them; the caller starts a new job for them 🌟
  - ( ) The job resubmits expired items once, by itself ⭐
  > 💡👾 The caller resubmits: the bus never repeats an uncertain write by itself ([uncertain outcomes](../../docs/04-messaging.md#timeouts-and-uncertain-outcomes)).

<a id="Q430"></a>

- ❓ Q430 Who may start a batch job, and how much it may spend
  - Context: the spend is committed at submit, and through OpenRouter only OpenAI and Google Vertex batches can be cancelled. At OpenRouter and OpenAI the texts stay at the provider for up to 30 days ([cost and limits](batch.md#cost-and-limits))
  - Settled by: the owner
  - ( ) The Owner and Maintainers, with a per-job cap on items and estimated cost in Configuration, checked before submit 🌟
  - ( ) Anyone `#ai`'s ACL admits, with the same cap ⭐
  - ( ) The Owner and Maintainers, with no cap
  > 💡👾 Owner and Maintainers with a cap: `image`, the other paid bulk method, is already theirs only ([images](../../docs/agents/ai.md#images)), and the cap is the only stop that works before the money is spent.

<a id="Q431"></a>

- ❓ Q431 Whether batch runs before the owner accepts its data retention
  - Context: an OpenRouter batch keeps the requests and results for 30 days, cannot run where privacy settings require Zero Data Retention, and runs on US infrastructure; OpenAI keeps batch files 30 days by default ([what providers offer](batch.md#what-providers-offer)). OpenRouter's guide sends Zero Data Retention use to its sync API, which `#ai` uses today
  - Settled by: the owner
  - ( ) Off until the owner turns it on in `#ai`'s Configuration; the setting names the 30-day retention 🌟
  - ( ) On for whoever may start a job ([Q430](#Q430)); `#ai`'s user doc names the retention ⭐
  > 💡👾 Off until turned on: a batch keeps every text at the provider for a month, which a sync call need not, so the owner accepts that once, knowingly.

## Ask AI on macOS

Open choices for [T-73 S5](TODO.md#web-face-ai-chat) and its [plan](ai-setup.md#s5-macos-session). RD194 settled the unconfined session and its warning.

<a id="Q432"></a>

- ❓ Q432 How a Mac person's runner starts
  - Context: setup has no person's runner on macOS. On Linux it is a systemd user unit with linger. On macOS, Claude keeps its login in the Keychain, which is locked in an SSH session; Claude then writes the login to a file in the profile ([the login](ai-setup.md#how-the-session-starts))
  - Settled by: the owner
  - ( ) A launchd agent in the person's desktop login: it runs only while they are logged in to the Mac, and the login stays in the Keychain 🌟
  - ( ) A launchd job running as the person from boot, as linger does on Linux: the dedicated login is a 0600 file in the profile ⭐
  > 💡👾 The desktop login: Ask AI is used at the desk, and the Keychain keeps the login encrypted instead of in a file.

<a id="Q433"></a>

- ❓ Q433 Which terminal the Mac session runs in
  - Context: the session and `agent-bus cli` use tmux, taken only from `/usr/bin` or `/bin`, and macOS ships none. It ships screen 4.00.03, which T-71 drove: it needs `-p 0` for a session never attached, and a hardcopy keeps one byte per cell
  - Settled by: the owner
  - ( ) Require tmux: without it, the runner and CLI refuse by name with an install hint, as a runner backup on macOS refuses without `age`. A tmux not owned by root or the person, or writable by group or others, is refused 🌟
  - ( ) Use the system's screen: nothing to install, but a second terminal path for attach, compact and the attached check ⭐
  > 💡👾 Require tmux: one terminal path on both systems, and T-71 showed what screen 4.00.03 costs.

<a id="Q434"></a>

- ❓ Q434 How the Mac session gets past Claude's folder trust prompt
  - Context: the Mac session starts in a real directory on the person's disk. T-71 found that the dialog lists "No, exit" first and focused, so a blind Enter exits. The runner sends it no key
  - Settled by: the owner
  - ( ) The person answers it once, attached through `agent-bus cli`; until then the panel and CLI say so 🌟
  - ( ) The runner records trust for the dedicated working directory in the dedicated profile before launch ⭐
  > 💡👾 The person answers: the runner never edits Claude's own state file, which also holds the login account.

<a id="Q435"></a>

- ❓ Q435 Where the Mac's Ask AI panel comes from
  - Context: the reduced macOS setup has no web job ([macOS daemon](../../docs/platforms/macos.md#the-daemon)). RD194 asks for the warning in the panel and in the CLI
  - Settled by: the owner
  - ( ) S5 ships `agent-bus cli` with the warning; the panel follows when the web job comes to macOS, as its own item 🌟
  - ( ) S5 also adds the web job to the reduced macOS setup ⭐
  > 💡👾 CLI first: S5 stays about the session. The web job needs its own account and launchd job, which the reduced setup left out until asked.
