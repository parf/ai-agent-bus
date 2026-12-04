# R1.1 questions

<!-- AB: #ab-ceo -->

## Open questions

Only unresolved choices, in [agent markup](http://localhost:7777/mdhouse/doc/agent-markup.md). IDs keep their migration identity; missing numbers belong to another plan.

## Ask AI on the person's own CLI

T-78, owner 2026-12-03: Ask AI runs the person's own Claude or Codex through `ab-claude` or `ab-codex`, with their existing login and full user access; the dedicated profile and sandbox are removed.

- ❓ Q449 What protects the person's Claude or Codex profile in an Ask AI session
  - Context: the session is the person's own CLI with their full access. Their hooks, plugins, MCP servers and settings load into it, and it can write to them. Flags were read from `claude --help` (2.1.335) and `codex --help` (0.173.0) on this host
  - Settled by: the owner
  - ( ) Full user access as is: the person's profile loads and is writable. Cost to "configure stuff": none. Nothing protects the profile 🌟
  - ( ) Launch flags that skip the person's customizations: Claude `--safe-mode`. It also disables the agent-bus channel plugin that Ask AI's bridge rides on (Claude 2.1.335, tested in a scratch profile), so it breaks Ask AI unless the channel can be passed another way (unverified). Codex has no such flag
  - ( ) The person's profile read-only with a throwaway overlay, login still shared. Cost: keeps Bubblewrap for the profile on Linux, the session cannot change Claude's own settings, and macOS has no equivalent
  > 💡👾 As is. The session has the person's uid, so it can also write `~/.bashrc` or a crontab; guarding only the Claude profile buys little, and each guard costs some of the access the owner asked for. Caveats on the flag option: `--safe-mode` also disables installed plugins, and the bus channel is one, so it needs a check that the channel still loads; `--bare` is ruled out because it never reads OAuth or the Keychain, which breaks the existing-login rule; `--restricted` removes Bash; Codex offers only `-c key=value` overrides and `--profile`, with no switch for hooks or plugins in its help.

<a id="Q450"></a>

- ✅ Q450 Whether a change still needs the person's click in the Web Face
  - Context: today a session can only propose; the Web Face executes after one click. With full access the session can run `agent-bus manage` itself, so the click cannot be enforced, only offered
  - Settled by: the owner
  - ( ) Keep the confirm for destructive changes made through the admin tools: the session proposes, the person clicks. Cost to "configure stuff": one click per destructive change; the session can still bypass it through the CLI 🌟
  - ( ) Keep the confirm for every change, as S3.1 does today. Cost: a click per change, same bypass ⭐
  - ( ) Drop it: the session makes changes directly. Cost: none; nothing shows the person a destructive change before it happens
  > 💡👾 Keep it for destructive changes (`#ab-dir` leans to keep). It is a seat belt against a mistaken or steered deactivate or remove, not a boundary, and the plan should say so in the docs.
  >
  > 💬 👤parf (in chat, 2026-12-03) "ok - show url - click here - and do it yourself"
  >
  > 💬👾 → a destructive change gets a clickable link to its Web Face page, where the person confirms; Ask AI does every other change itself. The proposal card goes.
  >
  > Revised 2026-12-03 by RD228: Ask AI makes a destructive change itself, after the person's explicit yes in the chat.

<a id="Q451"></a>

- ✅ Q451 Whether Ask AI may register agents, whose answer carries a new agent token
  - Context: register, group register and mount create return a new agent token in their answer. Through Ask AI, that token would pass through the model and its provider. Until this is settled, those three are refused in the Ask AI session; editing existing agents works
  - Settled by: the owner
  - ( ) Allow registration, but hide the new token from the Ask AI answer; the person fetches it in the Web Face 🌟
  - ( ) Allow it as is, as the admin MCP docs already accept for any MCP client ⭐
  - ( ) Keep registration in the Web Face only
  > 💡👾 Hide the token: "add my agent" works, and a fresh bearer token never enters the model's context.
  >
  > 💬 👤parf (in chat, 2026-12-03) "create admin mcp and connect it; or just use cli - you can register there"
  >
  > 💬👾 → allow registration from Ask AI now, through the admin MCP or the CLI, with the token returned as is; hiding it can follow later.

## Ask AI as a Q&A chat

T-83, owner 2026-12-03: rebuild the Ask AI chat the way mdhouse built its chat.

<a id="Q452"></a>

- ✅ Q452 Ask AI shows the whole answer only, with no live preview
  - Context: RD195 settled that progress sends whole previews. Owner, 2026-12-03, on T-83: rebuild the chat mdhouse's way. mdhouse shows sent, read, answer.
  - Settled by: the owner
  - ( ) Whole answer only; the thread shows "working" until it arrives. Deletes the transcript tail and the progress path 🌟
  - ( ) Keep previews as RD195 says ⭐
  > 💡👾 Whole answer only. A turn ends within 90 s, and the preview code is the most fragile we have. The cost: a long turn shows only "working", and an interrupted question keeps no partial text. If chosen, RD195's row moves to the archive and RD220 replaces it.
  >
  > 💬 👤parf (2026-12-03, asked by #ab-ceo) "Whole answer only"
  >
  > 💬👾 → Whole answer only; RD195 moves to the archive, RD220 replaces it.

<a id="Q454"></a>

- ✅ Q454 Ask AI answers as plain text or as rendered markdown
  - Context: both panels print plain text today, with no HTML sink. The Web Face has no markdown renderer; adding one is a new dependency ([external tools](../../src/MODULES.md#external-tools)) plus a sanitizer, for text a model wrote from page content it does not control.
  - Settled by: the owner
  - ( ) Plain text, as mdhouse does 🌟
  - ( ) Plain text, with code blocks and links only, built by hand from text nodes ⭐
  - ( ) Sanitized markdown through a library
  > 💡👾 Plain text now. The lead's brief says markdown answers; the middle option gets most of the look with no HTML sink and no dependency, as a later slice.
  >
  > 💬 👤parf (in chat, 2026-12-03, on a raw-markdown answer) "add md visualiser"
  >
  > 💬👾 → Ask AI answers render as sanitized markdown.

<a id="Q456"></a>

- ✅ Q456 Whether Ask AI may issue a token for an agent the person owns
  - Context: a person's registration returns no token; only an agent registering an agent gets one. So "add my agent" from Ask AI needs a separate token issue, which passes through the model, as №Q451 accepted
  - ( ) Allow Ask AI to issue a token for an agent the person owns; rotation stays denied 🌟
  - ( ) Keep it out: the person fetches it in the Web Face or the CLI
  > 💡👾 Allow: "add my agent" completes in one conversation.
  >
  > 💬 👤parf (2026-12-03) Allow issue
  >
  > Revised 2026-12-03 by RD225: denied again, since credential issue is the Owner's unchecked `/token`.
  >
  > Widened 2026-12-03 by RD228: Ask AI issues and rotates any token the person may, with their full admin rights.

## Scope

- ⏸️ Q136 Final R1.1 scope
  - Context: [R1.1 scope](README.md#scope)
  - Settled by: the owner
  > 💬 👤parf (in chat, 2026-11-05) no open scope for R1.1 yet, maybe later; so far taking missing parts and fixing bugs/issues
  >
  > 💬👾 Deferred. Until it opens, work is 1.0.x: missing parts and fixes. The owner-approved T-35 (tab titles) and T-36 (`#ai` methods) continue; FileScan and DBSync wait on №Q334.

## Batch AI operations

Postponed to [R1.1.1](README.md#r111), after the R1.1 release ([RD208](DECISIONS.md#recorded-decisions)). These choices for [BAT1](TODO.md#r111-batch-ai-operations) and its [plan](batch.md#batch-ai-operations) wait until then.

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

## Mac rerun of S5 Part B

<a id="Q460"></a>

- ✅ Q460 How the Mac moves from bundle f3bd43747 to 49e9f2de for the S5 Part B rerun
  - Context: the Mac is pinned to f3bd43747 as its immutable release; setup refuses another bundle while `current` points at it, and darwin refuses `--upgrade`. J186 (MCP face on the account socket) and the TLS carry-forward are only in 49e9f2de
  - Settled by: the owner
  - ( ) Remove and reinstall at 49e9f2de, then Part B in full. Part A proved this path and TLS now carries forward; about 10 minutes at the Mac 🌟
  - ( ) A darwin `--upgrade` task first (setup code, two readers, about 1 h of agent time, new scope), then Part B as an upgrade
  - ( ) Part B on f3bd43747, skipping step 3; J186 stays unproven on the Mac
  > 💡👾 Reinstall now; file the darwin upgrade as an R1.1 follow-up, since a Mac cannot upgrade without it.
  > 💬 👤parf (2026-12-04, asked by #ab-ceo on TG) "yes you have full control of AgentBus on mac; do whats need to be done; reinstall if needed"
  > 💬👾 → Remove and reinstall at 49e9f2de; the team runs it over ssh.

## Mac setup upgrade

<a id="Q464"></a>

- ✅ Q464 Whether `setup --upgrade` refuses a bundle older than the installed one
  - Context: Linux `--upgrade` refuses only the same release today, so an older bundle is selected like a newer one. The older daemon then opens a database the newer one has written; the design read found no daemon check that refuses such a database. The [Mac upgrade design](macos.md#mac-setup-upgrade) needs the rule before its refusal table is final
  - Settled by: the owner
  - (x) Refuse an older version on macOS and Linux alike; the way back is the rollback, which restores the state that release wrote 🌟
  - ( ) Refuse it on macOS only, and leave Linux as it is
  - ( ) Accept it on both, as Linux does today
  > 💡👾 Refuse on both: one rule for one flag, and an older daemon on newer state is the case the rollback snapshot exists to avoid. It changes Linux behaviour, which is why the owner settles it.
  > 💬 👤parf (2026-12-04, in this file) checked: refuse an older version on macOS and Linux alike

### MACP1 web panel

<a id="Q461"></a>

- ✅ Q461 Which accounts run the Mac's Web Face and admin MCP?
  - Context: both are system LaunchDaemons. Each serves the caller's bus identity, and the person's runtime stays in the [desktop runner](macos.md#risks-and-boundaries).
  - (x) Give the two jobs one dedicated non-login account, as on Linux 🌟
  - ( ) Give the jobs distinct non-login accounts so each has a separate UID ⭐
  > 💡👾 Use one service account with separate launchd jobs and checked endpoints. Both access only the shared daemon socket and their own runtime files.
  > 💬 👤parf (2026-12-04, in this file) checked: one dedicated non-login account, as on Linux

<a id="Q462"></a>

- ✅ Q462 What does a local browser use to reach the Mac's Web Face?
  - Context: MACP1 binds only loopback in either case. This choice is for the browser. The admin MCP bearer has its own [listener check](macos.md#risks-and-boundaries).
  - (x) Use local HTTP by default and offer HTTPS through setup 🌟
  - ( ) Require HTTPS, with certificate trust established before setup reports the panel ready ⭐
  > 💡👾 Start with local HTTP. The existing panel accepts loopback and a fresh install works without browser certificate enrollment.
  > 💬 👤parf (2026-12-04, in this file) checked: local HTTP by default, HTTPS offered through setup

<a id="Q463"></a>

- ✅ Q463 How does Ask AI trust the Mac's admin MCP before sending a bearer?
  - Context: Darwin has no Linux listener table. A one-time port check cannot authenticate a connection made after that check. See [Wrong local listener](macos.md#risks-and-boundaries).
  - ( ) Require a verified local job and a setup-pinned TLS identity on the admin connection. Keep CLI fallback until both checks pass 🌟
  - ( ) Use a credential-checked local transport instead, if all supported runtimes can use it through the existing admin MCP entry point ⭐
  > 💡👾 Verify the managed job and authenticate the endpoint at connection time. This keeps the existing HTTP MCP clients and prevents a replacement listener from receiving the bearer. Prove pinning in each runtime before enabling its Mac admin MCP.
  >
  > 💬 👤parf (2026-12-04, in this file) "its all local - we do trust"
  > 💬👾 → No connection-time verification: Ask AI trusts the loopback admin MCP as it does on Linux; no pinned TLS identity or job check.
