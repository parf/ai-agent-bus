# TODO R1.1

## Objective

Prepare the [scope](README.md#scope). Started: items marked ⏳ are in progress; there are no implementation waves committed yet.

## Next step

Proposed work needs scope confirmation and resolution of
[questions](QUESTIONS.md#open-questions). Existing decisions describe targets, not completed code.

## T-74 Desktop and headless setup

- ☐ T-74 Choose the layout, check prerequisites and install mdhouse according to the [install guide](../../src/INSTALL.md#from-a-release-archive).
  - Linux selects desktop for an active X11 or Wayland session of the installing login and headless otherwise. Explicit `--layout=desktop` and `--layout=headless` override detection. An unavailable logind reports the reason and the headless fallback.
  - Linux setup offers missing tmux and optional age on release, checkout and upgrade paths. With a redirected stream or a declined prompt, missing age prints the install command and setup continues if the required tools are present. Desktop release setup adds kitty and the dependencies for mdhouse. A missing system Bun is installed from the pinned archive for desktop releases and checkouts. A headless release needs neither kitty nor Bun and leaves mdhouse absent on a clean host. A non-interactive run prints the required steps and makes no install attempt. The release must be unpacked with tar before setup runs.
  - Linux desktop installs mdhouse with npm as the installing login. On a clean desktop, `mdhouse --help` succeeds. A sudo fixture checks that detection and npm run as the installing login.
  - macOS always uses the desktop layout. Setup refuses a missing Homebrew with an install hint, then uses Homebrew as the installing login for missing tmux, age, kitty and mdhouse's Node/npm and Bun prerequisites. Existing tools are kept. Kitty is present if found on PATH or as `/Applications/kitty.app`. The npm install runs as the installing login and `mdhouse --help` succeeds.
  - macOS runner backup and restore find age in PATH, then in Apple Silicon and Intel Homebrew's bin directories. The resolved file must be regular, executable, writable only by its owner, and owned by root, the calling login or the owner of its Homebrew bin directory. Missing age names the Homebrew command and install guide before writing anything. Focused fixtures cover lookup and refusal in backup and restore.

## Backups

Owner-moved from R1 on 2026-10-30; task IDs and acceptance are preserved.

- ✅ RT13 [Backups](backups.md#backing-it-up): [done](DONE.md#runner-backups)
  - Details: decided: the runner's `backup` verb

## Backup acceptance

- ✅ RBK1 Backup acceptance: [done](DONE.md#runner-backups)
  - Acceptance: The [backup contract](backups.md#backing-it-up) is settled, invoked as the runner's `backup` verb. Implementation must restore an archive with the intended user's key and refuse an unrelated key. Replace encryption with plaintext output and the format/decryption check must fail; encrypt to the wrong recipient and the intended-user restore must fail. Confirm backup creation works with only the public key available.
  - Mutant: Replace encryption with plaintext output and the format/decryption check must fail; encrypt to the wrong recipient and the intended-user restore must fail.

## macOS sandbox

- ☐ MAC.3 Sandbox: [proposal](macos.md#mac3-sandbox); deferred, built only if the owner asks.
  - Acceptance: mirrors the Linux profiles; a mutant that lets a denied access through fails the owning assertion.

## R1.1.1 Ask AI panel on macOS

- ☐ MACP1 [The Ask AI Web Face panel on macOS](macos.md#macp1-web-panel), the main R1.1.1 goal (owner, 2026-12-03). R1.1's S5 ships the CLI only. [Slices and acceptance](macos.md#slices-and-acceptance) follow S5.

## R1.1.1 Batch AI operations

Postponed to R1.1.1, after the R1.1 release ([RD208](DECISIONS.md#recorded-decisions)).

- ☐ BAT1 Batch AI operations: [plan](batch.md#batch-ai-operations), owner 2026-12-02; waits on [Q427–Q431](QUESTIONS.md#batch-ai-operations).
  - Acceptance, against a fixture provider with no paid call:
    - A job over N items gets its name at once and submits exactly one fixture batch. The fixture returns the results shuffled, and the final result still lists every item in the caller's order.
    - Updates follow [Ask AI jobs](streaming.md#ask-ai-jobs): each names the job with an increasing sequence and carries the whole state. A reconnect gets the latest state without a second submit. A second user cannot read the job.
    - Restarting the agent while the fixture batch runs resumes polling it: the fixture still counts one submit.
    - The fixture expires the batch with part done. The final state lists the done items' results and names the unfinished ones, and nothing is resubmitted.
    - A job over the configured cap is refused before any provider call: the fixture counts none.
    - Bulk RAG, when built: a record whose vectors expired keeps its prior record, and `get` with `check:true` still shows the old head.
  - Mutants: matching by position fails the order check. Dropping the owner check fails the second-user check. Resubmitting on restart or on expiry fails the submit count.

## Services, secrets and configs

- ☐ SSC1 Rename the Web Face Services section to "Services, Secrets and Configs": a company-wide place for shared secrets and configuration, used by people and services as well as agents. Owner, 2026-12-02; discuss before building.
  - Scope: the wording and an agreement on what such a record holds. A [service record](../../docs/03-records-service.md#what-a-service-is) already carries Configuration and Secret.
  - Web Face: the register page accepts Configuration, as the settings page already does.
  - Acceptance: set after the discussion.

## Slack subscription selectors

- ☐ T-87 Two Slack subscription selectors, owner 2026-12-04 (ready on `ab-w2b/T-87`). [mentions=](../../docs/agents/slack.md#forward-only-useful-errors) forwards a message that @mentions a user or bot (its `<@U…>` tokens; works for a foreign app's bot); [thread-reply=](../../docs/agents/subscriptions.md#what-each-helper-does-today) forwards a reply whose thread parent one of the named authors posted. They OR with each other, AND with `from=` and the filter, one copy per subscription. Names resolve and are checked at save like `from=`; a bot resolves to both its user id and bot id. Every forwarded copy gains a `permalink` built locally from the workspace URL.
  - Event-driven only: the parent author comes from the event's `parent_user_id`, else a bounded LRU cache filled from root messages seen (roots only, so busy replies cannot evict their own root; a known parent kept the ~7-day thread-link lifetime), else one `conversations.replies` lookup per unseen thread. The lookup is one attempt — no retry, a 429 or 5xx is a failure — and a failure is cached negatively for ~10 minutes so the thread is not re-queried every reply, then one new try. No history or replies polling, no timers.
  - Any other agent offering subscriptions refuses `mentions=`/`thread-reply=` by name at save (Telegram's text form named; others a generic `invalid_selector`).
  - Acceptance: mention forwards with channel/ts/permalink and thread_ts for a reply; a foreign-bot-parent reply forwards by `thread-reply=`; OR/AND and one copy; a lookup failure gives no forward plus a counted reason; the cache is bounded; a non-supporting agent names both selectors. Mutants break each match, the `from=` AND, the both-ids resolution, the one-copy rule and the cache's call count.
  - T-87b [catch-up](../../docs/agents/slack.md#catching-up-after-a-disconnect) on start and on every Socket Mode connection (ready on `ab-w2a/T-87b`): history and watched-root replies since each subscribed channel's mark, through the live intake and its `channel:ts` dedupe; the mark saved after delivery in its own record key. Acceptance: a message missed while down is forwarded once after reconnect, end to end; caps and gaps; no reads without a mark or after a 429. Mutants: no dedupe, mark before delivery, each cap, no replies window, roots not remembered, no reconnect trigger.

## Telegram buttons

- ✅ TGB1 [Telegram inline buttons](../../docs/agents/telegram.md#buttons), owner 2026-12-02, for memex's note, task, junk and research choices. Landed at `791d17ea`. [Done](DONE.md#telegram-inline-buttons).

## Linear

- ✅ LIN1 Bundle [Linear](../../docs/agents/linear.md#what-it-does) for issue reads and writes, owner 2026-12-02 ([RD199](DECISIONS.md#recorded-decisions)). [Done](DONE.md#linear).
  - Acceptance uses a GraphQL fixture with a fake key. Get and fetch return the same issue and comments. List, search, teams, statuses, labels, projects and users page within configured caps. Search text stays in GraphQL variables. A wrong URL host or mismatched workspace never reaches an issue operation.
  - Help and status name the configured workspace even when the key is absent. A provider echo never puts the key in an answer, log, error or help.
  - A caller with the write role and a listed team can create, update and comment once, with the issue identifier and URL in each answer. A read-only caller, an empty team list or an unlisted target sends zero mutations. Dropping the write response yields an unknown outcome and a mutation count of one.
  - The package works outside the checkout and matches setup's file contract. Mutants break URL host validation, workspace binding, variables, redaction, count and byte caps, role and team checks, one-attempt writes and inclusion of a required runtime file.

## Web Face AI chat

- ✅ T-77 Ask AI visibility and anonymous-route permissions → [done](DONE.md#ask-ai).

- ☐ T-83 Rebuild the Ask AI panel as a Q&A chat thread (owner, 2026-12-03). The runner stays the transport and keeps the durable questions (`#ab-dir`, 2026-12-03).
  - ✅ Slice 1: one thread with the question box under it, help as the first message, **(i)**, the `a` key, Start again only after a failure, Ctrl or Cmd+Enter. [Verified](DONE.md#ask-ai)
  - ✅ Whole answers only, with the preview stream removed ([Q452](QUESTIONS.md#Q452), RD220).
    - ✅ Slice A: the Web Face panel shows only the whole answer and drops the runner's preview. [Verified](DONE.md#ask-ai)
    - ✅ Slice B: the runner and the launchers produce no preview and no progress; the retired state, field and packet are refused. [Verified](DONE.md#ask-ai)
  - ✅ The runner's journal keeps recent jobs only (six); the 20-exchange history lives in the browser, per signed-in person (T-85). [Done](DONE.md#ask-ai)
  - ✅ The proposal card, the runner's proposal store and the session's `propose` tool are removed, per [Q450](QUESTIONS.md#Q450). [Verified](DONE.md#ask-ai)
  - ✅ Answers render as markdown from elements and text nodes; face-relative links and `http` and `https` addresses are clickable, an outside one in a new tab with its host shown, and quotes render (T-84, RD230, [Q454](QUESTIONS.md#Q454)).

- ☐ T-78 Run Ask AI through the person's bundled launcher and existing login. [Owner choices](QUESTIONS.md#ask-ai-on-the-persons-own-cli)
  - ✅ Slice 1 pins the request guard. [Verified](DONE.md#ask-ai)
  - ✅ Slice 2 requires TLS or a loopback Web Face bind for Ask AI. [Verified](DONE.md#ask-ai)
  - ✅ Slice 3 wires the bundled launcher and its channel: `ab-claude` serves the runner's bridge. [Verified](DONE.md#ask-ai)
  - ✅ Slice 3b: `ab-codex` and `ab-opencode` serve the bridge from the launcher. [Verified](DONE.md#ask-ai)
  - ✅ Slice 4 starts the launcher on the person's runner (4a), on a lease with a stop action and a sign-out stop (4b). [Verified](DONE.md#ask-ai)
  - ✅ Slice 5a refuses a signed-out Claude before its launch. [Verified](DONE.md#ask-ai)
  - ✅ Slice 5 makes the launcher the only path and removes the confined start (5b). [Verified](DONE.md#ask-ai)
  - ✅ Slice 5c: Ask AI acts as the person. [Verified](DONE.md#ask-ai)
  - ✅ Slice 6 applies [Q450](QUESTIONS.md#Q450): Ask AI builds no proposals. [Verified](DONE.md#ask-ai)
  - ✅ Slice 7 writes the [Ask AI guide](../../docs/user/ask-ai.md#start); the CLI reference and the macOS note point at it. [Done](DONE.md#ask-ai)
    - ☐ When [Q449](QUESTIONS.md#ask-ai-on-the-persons-own-cli) settles, update the guide's sentence on the Claude Code profile ([what it can do](../../docs/user/ask-ai.md#what-it-can-do-and-what-that-means)).
    - ✅ [Q452](QUESTIONS.md#Q452) settled: the guide's [panel](../../docs/user/ask-ai.md#the-panel) says the thread shows Working until the whole answer.

- ✅ T-34 Web Face AI chat and its T-73 extension (the Ask AI panel, page context, confinement and confirmation) closed, superseded by T-78, T-83 and T-85. [Done](DONE.md#ask-ai), [plan history](done/t34-ai-chat.md).
