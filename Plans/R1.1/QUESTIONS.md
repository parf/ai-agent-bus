# R1.1 questions

<!-- AB: #ab-ceo -->

## Open questions

Only unresolved choices, in [agent markup](http://localhost:7777/mdhouse/doc/agent-markup.md). IDs keep their migration identity; missing numbers belong to another plan.

## Owner items, 2026-12-06

Everything that waits on the owner, gathered here by #ab-ceo. Check an option, or answer in Telegram with the ID and the option.

### Team and host

<a id="Q470"></a>

- ❓ Q470 What restarts the AB-DVP team windows after a host reboot?
  - Context: after the 11-03 power-off nothing relaunched the team for about 2.6 days, and nothing said it was down ([J107](../issues/2026-11/2026-11-05.md)). The team starts only when someone asks `#tmux-sessions/ab-dvp`; the watchdog lives inside a launcher, so it cannot see a session that does not exist
  - ( ) A parf user systemd unit with linger that runs `start-agents.sh` at boot, after the daemon 🌟
  - ( ) A boot schedule on the user runner that asks `#tmux-sessions/ab-dvp` to start every window ⭐
  - ( ) Keep it manual; `#ab-ceo` starts the team when the owner returns
  > 💡👾 The user unit: it is the one start that does not depend on the bus already being healthy, and it is a single host change.

<a id="Q471"></a>

- ❓ Q471 Should `#ab-dir` and the two leads become maintainers of `smoke-gate@parf.us`?
  - Context: the record is parf's, so only parf and `#ab-gate` (which runs as parf) can clear a stuck gate lock today. A stuck lock stops every landing until the owner is back
  - ( ) Add `#ab-dir`, `#ab-lead1` and `#ab-lead2` as maintainers; `#ab-ceo` runs the config change 🌟
  - ( ) Add `#ab-dir` only ⭐
  - ( ) Keep parf only
  > 💡👾 Director and leads: a lock released by a maintainer is visible on the record, and the lock rule (wait on a hold you did not take) stays as it is.

<a id="Q472"></a>

- ❓ Q472 Should the team windows run as their own OS user instead of parf?
  - Context: every team window runs as parf, with parf's files, keys and owner CLI within reach. A separate user would confine them, but each Claude account login, the checkout and the gate would need to move with it
  - ( ) Not now; revisit after the R1.1 release 🌟
  - ( ) Plan it now as an R1.2 task ⭐
  > 💡👾 Not now: it is a large move during a release, and nothing has gone wrong that it would have stopped.

<a id="Q402"></a>

- ❓ Q402 Should `git-install.sh` refresh the bundled agents a person's user runner runs (J128)
  - Context: a deploy restarts each person's user runner, but its package copies in `~/.local/share/agent-bus/agent.d` stay as installed, so `tmux-sessions` ran the 2026-10-29 code after the 1.0.54 deploy ([J128](../issues/2026-11/2026-11-07.md#deploy)). Refreshing them writes code into another account's home
  - ( ) Re-install only the pack packages it can identify (they carry `support/agents/VERSION`), from the same build, as that person through `setpriv` like the runner refresh, with an opt-out flag; a person's own agents are never touched 🌟
  - ( ) Warn only: name each stale pack package and print the command that refreshes it ⭐
  > 💡👾 Re-install the pack packages: the runner is already restarted on new code, so a pack agent left on old code is the worse surprise.

### Agents and faces

<a id="Q465"></a>

- ❓ Q465 What happens to an Agent's credentials when its Owner changes?
  - Context: Q129 kept the Agent online by retaining its tokens. A former Owner who has a live token can still act as the transferred Agent under the new Owner's ACLs. [J192 design note](../issues/2026-12/2026-12-04.md#j192) · [Q129 decision archive](../done/decisions-register-before-doc-cleanup.md#access-and-credentials)
  - ( ) Revoke the Agent's tokens and sessions when the transfer commits. The new Owner issues a replacement and provisions their runner. If the record is the runner itself, its bus control and inbox go offline until a correctly owned runner starts with a new token. 🌟
  - ( ) Hard-rotate at transfer. Invalidate the old tokens and sessions and create a replacement immediately, available only through the normal credential authority after transfer. The running process still needs re-provisioning, so service pauses until it picks up the replacement. ⭐
  - ( ) Require the recipient's consent and keep the tokens. No credential needs to be re-provisioned and authentication continues. Runner ownership checks can still stop service on restart or reload. After consent, existing holders can still act as the transferred Agent.
  > 💡👾 Revoke on transfer and plan a short service interruption. The recipient can issue when ready, and the handoff has a clear point after which old credentials stop working.

<a id="Q425"></a>

- ❓ Q425 What should the MCP face do about revision 2026-07-28 after the T-72 client test
  - T-72 (2026-12-02) tested the clients our windows run against a 2026-07-28-only server. Claude Code 2.1.334 does not register a channel that negotiates 2026-07-28, so bus push to Claude stops. Codex 0.172.0 sends only a 2025 `initialize` and gets no tools. OpenCode 2.2.7 works only with the revision pinned in its config. The v2 SDK serves both eras from one server, choosing per connection. Owning task: [K.37](../R1.2/TODO.md#mcp-latest-revision).
  - ( ) Stay on the current SDK and revisions, and recheck the clients on each release. 🌟
  - ( ) Move the face to the v2 SDK in dual-era mode now, so new-era clients get 2026-07-28 and Claude and Codex keep the 2025 handshake. ⭐
  - ( ) Serve only 2026-07-28, as K.37 says. Claude push and Codex tools break.
  > 💡👾 Stay until Claude delivers channels on 2026-07-28 and Codex speaks it; nothing a user does today needs the new revision.

### T-76 server install

The fixed-release install on the `agent-bus` server (AlmaLinux 10.3), with the web face and mdhouse `2.3.4`.

<a id="Q444"></a>

- ❓ Q444 What realm should the new node use?
  - ( ) Use `agent-bus`, the server's hostname. Keep `parf` as the local Owner. 🌟
  - ( ) Use a DNS-qualified realm. Supply its exact name before setup. ⭐
  > 💡👾 Use `agent-bus` for this fresh, local node. The realm can name the bus while SSH provides access.

<a id="Q445"></a>

- ❓ Q445 How should people reach the Web Face?
  - ( ) Bind to `127.0.0.1:6780` and use SSH local forwarding. Keep public DNS and TLS changes for a later decision. 🌟
  - ( ) Publish it over HTTPS. Supply the DNS name, certificate or TLS-termination plan, and allowed client networks before setup. ⭐
  > 💡👾 Use the authenticated SSH connection for now. The host already listens on TCP 80, and this choice requires no changes to that listener.

<a id="Q446"></a>

- ❓ Q446 Which new ports may this install expose?
  - ( ) Keep daemon TCP `6767` and web TCP `6780` on IPv4 loopback. Add no inbound firewall openings. Bind mdhouse to `127.0.0.1:7777`. 🌟
  - ( ) Open a specific service to a specific network. Name the service, allowed source range and port before any listener or firewall change. ⭐
  > 💡👾 Open no new inbound ports. TCP 22 and 80 are already listening. The probe found no listeners on 6767, 6780 or 7777.

<a id="Q447"></a>

- ❓ Q447 Which directory should mdhouse serve?
  - ( ) Create `$HOME/notes` as parf for this install. 🌟
  - ( ) Serve an existing directory. Supply its exact path and confirm that parf should be able to edit it. ⭐
  > 💡👾 Start with `$HOME/notes`, a dedicated directory with permissions limited to parf.

<a id="Q448"></a>

- ❓ Q448 Who may use mdhouse on this multi-account host?
  - ( ) Keep Personal mode with no mdhouse logins only if parf is the sole interactive account. Recheck before starting the service and stop if that condition is false.
  - ( ) Configure mdhouse logins before starting its listener or service, following mdhouse's access guide. 🌟
  > 💡👾 Configure logins first. The probe found root, hb, dev, parf and gitapi with interactive shells. wheel contains parf and dev. The sudoers.d directory was inaccessible to the login, so the probe cannot enumerate its grants.

## Ask AI on the person's own CLI

T-78, owner 2026-12-03: Ask AI runs the person's own Claude or Codex through `ab-claude` or `ab-codex`, with their existing login and full user access; the dedicated profile and sandbox are removed.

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
