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

- ☐ MACP1 The Ask AI Web Face panel on macOS, the main R1.1.1 goal (owner, 2026-12-03). R1.1's S5 ships the CLI only; this adds the web job to the macOS setup so the panel works there. Plan and acceptance follow S5.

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
  - ☐ The thread keeps 20 questions in the runner's journal.
  - ✅ The proposal card, the runner's proposal store and the session's `propose` tool are removed, per [Q450](QUESTIONS.md#Q450). [Verified](DONE.md#ask-ai)
  - ✅ Answers render as markdown from elements and text nodes; face-relative links and `http` and `https` addresses are clickable, an outside one in a new tab with its host shown, and quotes render (T-84, RD230, [Q454](QUESTIONS.md#Q454)).

- ☐ T-78 Run Ask AI through the person's bundled launcher and existing login. [Owner choices](QUESTIONS.md#ask-ai-on-the-persons-own-cli)
  - ✅ Slice 1 pins the request guard. [Verified](DONE.md#ask-ai)
  - ✅ Slice 2 requires TLS or a loopback Web Face bind for Ask AI. [Verified](DONE.md#ask-ai)
  - ☐ Slice 3 wires the bundled launcher and its channel. Claude Code 2.1.335 loaded AgentBus and completed the fixture channel handshake in the offline scratch control. With the same selector and `--safe-mode`, Claude disabled the installed plugin and never started the channel.
    - `ab-claude` takes `AGENT_BUS_ASK_AI_BRIDGE` with `--session-id`. Its plugin channel connects to the bridge and sends `ready`, from a checkout and from a release's channel entry. It allows only `reply` and `propose`, and does not alarm on the absent bus face. Without a bus, another runtime, or no session id, it refuses. Dropping the bridge variable fails on no connection.
  - ☐ Slice 3b: `ab-codex` and `ab-opencode` serve the bridge from the launcher, with `ask-ai-native.ts`'s bridge loop and turn tracking on the launcher's own server connection. The launcher reports the server's thread id to the runner. No new packet kinds.
    - The bridge loop is shared with the native adapter, and `ready` carries the runtime's session id. The launcher checks the person's login first: without one, it answers `unavailable` with the sign-in mark. It configures the `propose` tool on the runtime's server, with its credential passed by environment. `ab-opencode1` refuses. On the scratch bus, `ab-codex` and `ab-opencode`, each with a stand-in server, answered a panel question from the session the TUI opened; an ordinary start configures no proposal tool.
  - ☐ Slice 4 starts the launcher on the person's runner. Keep the bridge listener for the session's lifetime. Check the peer on every connection and admit only one live connection at a time.
    - Codex 0.173.0 looked for `$CODEX_HOME/auth.json` under a blank scratch profile, usually `~/.codex/auth.json` for file-backed credentials. OpenCode 2.2.7 opened `~/.local/share/opencode/opencode.db` under the scratch home and looked for the legacy `auth.json` on first start. `XDG_DATA_HOME` redirects the database. [Codex credential storage](https://learn.chatgpt.com/docs/auth#credential-storage), [OpenCode credential storage](https://opencode.ai/docs/cli/providers/#storage)
    - With the bus environment cleared, `ab-claude --restart=1` restarted a stand-in that exited 17 in the same detached tmux pane on a private socket. The second run exited 0 and ended the session. The launcher inherits the pane's terminal and handles hangup and termination.
    - Slice 4a: with `AGENT_BUS_ASK_AI_LAUNCHER=1` exactly, the person's runner starts the launcher (a release's `agent-bus-ts launcher`, a checkout's bun and `launcher.ts`, never an `ab-*` script) in tmux in the person's home, never as root. The launcher, the runtime and tmux run by canonical paths the runner checked: files and directory chains no other login can change, and a refusal names the first unsafe one; a script runtime runs under the interpreter its first line names (`#!/absolute/path` or `#!/usr/bin/env NAME`, found on the runner's PATH), checked the same way, and on macOS a Homebrew tmux may belong to Homebrew's admin owner. The launch's PATH is the fixed system one, the launcher takes the runtime only from an absolute `<RUNTIME>_BIN` (and `<RUNTIME>_INTERPRETER`), and desktop styling is off. Its environment travels as its own tmux server's, never on a command line, without the runner's bus credential; it gets the person's own account socket as a tokenless client finds it, the Mac layout included. Each start runs its own tmux server on its own socket, which the fixed name links to; the link is followed only to a start's own socket, by the runner and `agent-bus cli` alike; a start that cannot record its socket stops its server; a live server the link records is refused, Reset (offered by the panel after a failed start) alone retires it, and a session's end stops only its own server. The bridge stays bound for the session: every connection is peer-checked, a restarted channel reconnects, even before its old end is read, and a second live one is refused. A refusal, or no ready channel back within 30 seconds, fails the session. Without the switch, Open takes the old path. The session has no end of its own until slice 4b.
    - ☐ Slice 4b: the lease, the stop-only action and the sign-out stop. The switch stays. The session lives on a lease of the web session's idle life (`AGENT_BUS_ASK_AI_IDLE` goes), renewed by panel requests and held by a connected watch stream or an attached terminal, running again from their end. A lapse, the runner's `stop` action, and Web Face sign-out (sent before the sign-in ends) stop the session and mark a question in flight interrupted. A stop that fails is said, and the tmux server keeps its socket and record until it stops, so a later start refuses it and New conversation retires it. A bare `#!/usr/bin/env` runtime is refused.
  - ☐ Slice 5a: before a Claude launch, the runner asks the runtime the launch names (`auth status --json`, as the person, with the launch's environment) and refuses a signed-out Claude with the sign-in text, as Codex and OpenCode refuse over their bridge.
  - ☐ Slice 5 makes the launcher the only path and removes the confined start with its docs. It removes `AGENT_BUS_ASK_AI_LAUNCHER`; acceptance: the name is gone from `src/` and `docs/`.
    - Slice 5b: Open always starts the launcher, on Linux and macOS. The Linux sandbox, its native adapter and Codex relay, the dedicated profiles, their provisioning, trust record and guide, and the macOS dedicated-profile start are gone, with their tests and docs. `mac-ask-ai.sh` runs the launcher session's tests. A grep for every removed name, file and test has no hit in `src/`, `docs/`, `.claude/` or `README.md`.
  - ☐ Slice 5c: Ask AI acts as the person. The channel's instructions answer from the person's own view, through the admin MCP or the CLI stripped of the session identity. Only Claude's session gets the admin MCP: under its own server name, with the person's token in Claude's environment alone, and only while the unit's own account holds its port. Every admin tool and verb is allowed by flag, only `--addr` denied, and a destructive step waits for the person's yes in the chat (RD228). Codex and OpenCode start too, holding no bus identity ([J178](../issues/done/2026-12/2026-12-03.md#launchers), RD229). Acceptance: on this node, a branch launcher answered "list active agents" as parf from the admin MCP.
  - ✅ Slice 6 applies [Q450](QUESTIONS.md#Q450): Ask AI builds no proposals. [Verified](DONE.md#ask-ai)
  - ✅ Slice 7 writes the [Ask AI guide](../../docs/user/ask-ai.md#start); the CLI reference and the macOS note point at it. [Done](DONE.md#ask-ai)
    - ☐ When [Q449](QUESTIONS.md#ask-ai-on-the-persons-own-cli) settles, update the guide's sentence on the Claude Code profile ([what it can do](../../docs/user/ask-ai.md#what-it-can-do-and-what-that-means)).
    - ✅ [Q452](QUESTIONS.md#Q452) settled: the guide's [panel](../../docs/user/ask-ai.md#the-panel) says the thread shows Working until the whole answer.

- ☐ T-34 Web Face AI chat backed by an `ab-*` session; moved from R1 by the owner, 2026-11-03.
  - Home: [Web Face chat](ai-setup.md#web-face-chat), [the backing session](ai-setup.md#the-backing-session).
  - Depends: [T-33's Markdown workflow](../../AI-SETUP.md#how-to-start) and the [MDHouse integration read](ai-setup.md#mdhouse-pattern).
  - ☐ T-73 Extend T-34 with the Ask AI panel, page context, session confinement and Web Face confirmation. Follow the [authority plan](ai-setup.md#authority-and-confirmation).
  - [Build slices](ai-setup.md#build-slices) stage the shared session, confinement, Linux activation, jobs, confirmation and runtime adapters.
  - S2.1 acceptance exercises the [whole-answer job contract](streaming.md#ask-ai-jobs) with durable owner-only jobs and reconnect without resubmission.
  - S3.1 verifies dedicated panel and terminal proposals, one-click approval, one mutation per proposal and a real daemon refusal under the visitor's credential. The [authority checks](ai-setup.md#acceptance) include replay, cross-user and stale approval mutants.
  - S3.2 is superseded by RD222 ([Q450](QUESTIONS.md#Q450)): there are no proposals to draw from the list. The earlier plan: After AM3, [Ask AI uses the admin MCP](admin-mcp.md#ask-ai-uses-it). AM1a's shared capability list is the sole source of proposal actions. Proposals draw only from capabilities `aiOffered` (Go `Capability.AIOffered`, TS `aiOffered`): a Web-Face-only one, such as reading the host's files, is never proposed, even though the Web Face executes proposals. Use the acceptance and mutants in the [Ask AI (T-73 S3.2) row](admin-mcp.md#acceptance).
  - S4 qualifies the detected Linux CLI, binds each native delivery to the attached terminal, and runs Codex and OpenCode through the same [whole-answer job contract](streaming.md#ask-ai-jobs) and [proposal confirmation](ai-setup.md#authority-and-confirmation). The confined fixtures check native tool policy, session attribution and refusal of an unqualified build.
  - V1 requires the [network egress build part](ai-setup.md#network-egress).
  - [Acceptance and mutants](ai-setup.md#acceptance) cover the shared session, actual delivery, setup flow and authority boundary.
  - S5 macOS unconfined Ask AI, CLI only, is superseded by T-78: slice 5 removed the dedicated-profile start this acceptance targets. The [session plan](ai-setup.md#s5-macos-session) is history.
    - Acceptance on this node: the Darwin cross-build of the runner and CLI succeeds, and the Linux checks are unchanged. With an injected temp directory, the bridge and tmux socket land in the person's private directory. A link there, a directory owned by another login, or one writable by group or others is refused.
    - Acceptance on the owner's Mac, with the person logged in at the desktop:
      - `agent-bus cli` starts one session that runs as the person with the dedicated profile, the updater off and the dedicated working directory.
      - A unique marker crosses the bridge and comes back in the answer.
      - A connection to the bridge from an existing other login, such as `nobody`, is refused.
      - A fixture hook in the person's `~/.claude/settings.json` does not run.
      - Before launch, the runner atomically records trust for the dedicated working directory in the dedicated profile. The session starts with no trust prompt. An unknown `.claude.json` shape is refused before launch and the refusal names the Claude version.
      - Without the dedicated login, or without tmux, the CLI names what is missing and starts no model.
      - Without that person's desktop login, their runner is inactive and Ask AI is unavailable.
    - Mutants: dropping directory admission fails the refusal check. Skipping the peer check fails the other-login check. Starting in the home runs the fixture hook. Skipping the trust record makes the trust prompt appear or the session fail to start.
  - ✅ S5 follow-up: a Mac short name with dots (`john.smith`) owns a user-account runner and gets Ask AI. A dot is legal in a bus name, so the login passes through unmapped; Linux keeps its rule (`be99147bd`).
