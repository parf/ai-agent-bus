# Web Face AI setup chat

📌 **TL;DR:** Ask AI opens a setup conversation in the Web Face and shares
one session with `agent-bus cli`. The assistant can read through the Web Face
and propose changes. The signed-in user confirms each change in the panel.

## Web Face chat

Owner, 2026-11-03: T-34 moves from R1 to R1.1; T-33 stays in R1.
T-73 extends this plan and uses the same [T-33 setup workflow](../../AI-SETUP.md#how-to-start).

A bright **Ask AI** button at the top right of every page opens a side panel.
The panel explains that it can explain the page, diagnose setup, and propose
changes for the user to approve. Show example requests on open, such as
“Explain this page,” “Why is this agent stopped?” and “Help me configure
Telegram.” Show this greeting without a model turn. A signed-out visitor can
open the panel and sees a sign-in prompt.

The conversation can help configure agents, users and groups, and start
runners through actions available to the signed-in user. When a prerequisite
needs host privileges or an existing install step outside the Web Face,
show that step and who can perform it. Show the proposal, progress, actual
result or refusal across turns. Keep the existing plain Web Face style.

## The backing session

The owner's words, 2026-11-03 (EST):

| Time | Quote |
|---|---|
| 19:31 | "todo R1.1 - agent-bus-ai-cli - start tmux session with codex/claude/opencode with ab-stuff knowledge; with configured AB skills" / "same session is integrated into agent-bus-web as AI chat - per page or generic" |
| 19:36 | "T34 and new AIC.1 are similar - agent-bus-ai-cli - is that ab-* session (just more details added, that some init content added to it)" |
| 19:38 | "web face - is agent bus bundled web interface for that session." / "that session will be bundled in user-runner. (because it needs user access)" / "most likely it will be started on demand by runner" |
| 19:40 | "and actual command will be "agent-bus cli" (== runner cmd + tmux attach)" |
| 19:41 | "yes, and when web needs it it will act same way; runner run + ab call" |
| 19:42 | "but internally they share same tmux session;" |

The signed-in person uses one on-demand session on their user-account
runner. The panel asks that runner to start or find it. `agent-bus cli`
uses the same lookup and then attaches to its tmux session on that host.
The runner binds the session to the authenticated user and the user's
configured account before start, attach or delivery. A title, supplied
session name or guessed address does not establish ownership. Simultaneous
requests from the same user start at most one session. Separate users on a
shared host have separate sessions, histories, proposals and logins.

Today [tmux-sessions](../../docs/agents/tmux-sessions.md#configuration) starts
configured windows on the user-account runner with its sandbox off.
On-demand startup and `agent-bus cli` are T-34 work. Setup detects available
Claude Code, Codex and OpenCode binaries for that account and uses the user's
chosen available runtime. Ask the user to install `claude`, `codex` or
`opencode` if none is available. If the selected CLI is installed but lacks
an AI login, ask the user to sign in using that CLI. Missing runtime,
login, runner or isolation appears in the panel and CLI. Use an installed
launcher package for shared-project user runners, consistent with
[Q423 and J143](../R1.0-Release/runner.md#3-deployment-choice).

The AI provider charges the selected CLI login. Each person's
[user-account runner](../../docs/runner/setup.md#a-persons-user-account-runner)
runs as that person's Linux login, where their AI login belongs. The system
runner account has no user CLI login. Never substitute the runner's,
another user's or the node owner's account.

Start on signed-in panel open or `agent-bus cli`. Stop the live session
after 15 minutes of inactivity by default, tunable by the user. Let a
running panel turn finish. An attached terminal keeps its session open.
Actual user activity resets the timer; passive status checks and the idle
panel do not. A later open or attach can resume the same user's
conversation. Expire any outstanding proposal when the live session ends.
Idle time generates zero model turns, including greetings, keepalives and
status polling.

## Authority and confirmation

History: the owner's answer to [Q450](QUESTIONS.md#Q450) ended proposals (RD222). Ask AI makes ordinary changes itself, as the person, and answers a destructive one with a link to its Web Face page. The proposal store, the `propose` tool and the panel's confirm card are removed; what follows on proposals is the earlier design.

| Change gate | Effect |
|---|---|
| 🌟 A. Propose in the session and execute in the Web Face after the user's click. | The runtime handles the conversation. The trusted Web Face binds the confirmation to the exact proposal and calls as the signed-in user. |
| B. Gate each change inside the session's tools. | Runtime-specific approval tools leave a second control path. A shell, other tool or direct bus connection can bypass it unless the runtime is separately confined. Giving a session the user's credential to execute the approved change increases the impact of a bypass. |

The user sees the exact action, target and intended effect before clicking.
Bind the approval to that proposal and authenticated user, consume it once,
and require a new click for an edited or expired proposal. A terminal request
can create a proposal and direct the user to the panel for confirmation.
Receiving a prompt, delivering it to the runtime and starting the already
bound session are conversation lifecycle operations. Each proposed change
requires its own click.

The Web Face executes only the approved existing action with that visitor's
credential. The daemon checks current authority, including changed permissions,
and its result or refusal is what the panel reports. A transport receipt alone
does not establish success. The Web Face holds no independent credential.
[Web process boundary](../../docs/08-processes.md#the-web-face)

The confined runtime's sole path to the bus is a narrow set of Web Face tools.
They return authorized reads under the signed-in user's identity and let the
session submit a proposal for review. Revalidate the session binding on each
tool invocation. The user credential stays on the trusted side. Choose only
known read operations and omit secret values. Arbitrary agent calls are
outside the tool set. Once S3.2 lands, registration and runner writes come
back as proposals through the [admin MCP](admin-mcp.md#ask-ai-uses-it).
When the terminal has no active authenticated Web Face context, the session
can answer from its knowledge pack and ask the user to open or sign in to
the panel for live reads and confirmation.

R1 issues credentials for an identity and has no read-only or operation-scoped
token. The proposed R1.2 target-bound Agent credential would still have the
Agent's rights at that target. A dedicated identity such as
`#ask-ai/<user>`, owned by the user and Maintainer of nothing, cannot manage
records, create Users or use the runner's write controls. It can register new
records and can reach agents admitting `@owner`, including paid `#ai`, posting
through `#telegram` and actions through `#imap`. Keep that identity's credential
in the trusted delivery adapter. Limit who can use the session to its owner
and required runner, grant no unrelated memberships, and expose neither the
credential nor general sends to the runtime. Its bus rights cannot substitute
for the Web Face's narrow tool set.
[Credential identity and ACLs](../../docs/02-access.md#what-a-call-carries),
[R1.2 credential proposal](../R1.2/access.md#agent-to-agent)

### Admin MCP and CLI fallback

S3.2 makes the [admin MCP](admin-mcp.md#ask-ai-uses-it) the preferred path
for admin work. When Ask AI falls back to the CLI, the confined Linux session
shows the command for the person to run. On macOS the unconfined session
runs the CLI itself as the signed-in OS user, with that user's daemon rights.
Ask AI may also register agents, group agents and mounts, through the admin MCP or the CLI. It registers as the person, a User, whose registration returns no token; it issues no token: the admin MCP's credential issue is the generic `/token`, and the Owner's token passes no ownership check there, so it could issue any principal's bearer. The person runs `agent-bus token <name>` themselves (RD225, replacing RD221; a narrow owned-agent issue tool is [future work](FUTURE.md)). Rotation stays denied.
Claude's flags pre-approve each `agent-bus` command in the person form by its effect class (`ASK_AI_CLI_EFFECTS`, checked against the CLI's usage): reads and changes run; a destructive subcommand, `manage` (its target comes before its change, so no prefix keeps out a deactivation), `release` (its `--force`), `kv json` (its operations can delete), `secret`, `token`, `publish` and a schedule that sends, `call`, `send` or `reply` naming a `#runner/` agent anywhere in the command (best effort: a pattern cannot see a name the shell builds, nor a reply by message id; RD227) and a global `--addr` before the verb, in both spellings, are denied, with the command for the person's terminal instead. No command is left unlisted, since the person's own Claude may run in auto mode; otherwise the session is the person's own Claude, with their tools and permission mode (owner, 2026-12-03; T-78 s5g to s5i). The bus's own MCP runs beside it as the person (`AGENT_BUS_MCP_PERSON`, T-78 s5j to s5m): no session, inbox, push or resources; only on the account's socket in the daemon's or the login's runtime directory, through no link, under a directory chain only admitted accounts change (the Go CLI's socket-directory check), that exact path and no later discovery, since Bun cannot read the peer's uid; its `ab_send`, `ab_call` and `ab_reply` refuse a runner by the record the target resolves to; `ab_call` waits 75s, inside the panel's 90s turn, and its `ab_consume` collects only a late answer on one of its own call routes, never an open read (T-78 s5n, s5o). The launcher writes the same rules with `defaultMode: auto` to its own state (`agent-bus/ask-ai/settings.json`, 0600) at each start and passes `--settings`; the session starts in the person's home, already trusted, so nothing is written to the person's Claude profile.
For a destructive change (delete, deactivate, unregister, rotate a key) Ask AI answers with a link to that action's Web Face page, where the person confirms; it makes every other change itself.

### Session confinement

History: T-78 [superseded](QUESTIONS.md#ask-ai-on-the-persons-own-cli) this design. Ask AI runs the person's own launcher, and slice 5 removed this start and its files.

A process running as the user's OS account can read the user's credential
files or use the mapped account socket. The socket authenticates without a
token, so switching to a weaker Agent identity or clearing a token alone
cannot enforce the gate. The existing read-only reviewer mode checks writes
and separate runtime tools. It does not demonstrate a boundary around
credential reads or local socket access.
[Account socket](../../docs/02-access.md#local-socket),
[read-only reviewer session](../../docs/user/ai-cli.md#read-only-reviewer-session)

| Confinement option | Residual risk or cost |
|---|---|
| (i) Run with the user's OS access and the CLI's own approval prompts. | The gate is advisory. Prompt injection can cause code to use the account socket or read a credential and act as the user without the panel. |
| 🌟 (ii) Confine the runtime and its children. Expose only its isolated CLI login/config directory, its own session files and the required program files. | The credential and socket boundary must survive profile hooks, child processes and inherited handles. The provider login still authorizes that user’s model usage. A mismatched or unproven runtime cannot start in this mode. |
| (iii) Use a separate OS account per user for the session. | Adds another account and AI login. The account still needs its own isolation from shared credentials, processes and sockets. |

- **Linux.** Use the runner's Bubblewrap isolation as a starting point.
  J149 already demonstrated that a namespace can hide the installed Bus
  socket even when discovery falls back. Also exclude account runtime
  directories, forwarded sockets, Bus credential files, host processes
  and inherited Bus credentials or handles.
  [J149 fixture evidence](../issues/done/2026-12/2026-12-02.md#smoke),
  [runner isolation](../../docs/runner/security.md#isolation-today)
- **CLI login.** The stock runner sandbox hides the ordinary CLI home as
  well as Bus files. Give the confined runtime a private, user-specific
  login/config directory for that CLI only. Sign in there through the CLI's
  supported flow if needed, without mounting the user's whole home or
  sharing Bus keys, profiles, credential helpers or agent sockets. Prove
  login and refresh for each enabled runtime. Surface missing login or
  unavailable isolation rather than widening the mounts. The person signs
  in on the host against the same directory, so the entries a host run
  loads as hooks, MCP servers or plugins are runner-owned: read-only in the
  session and checked before each start.
- **macOS.** Ask AI runs as the user's ordinary process, outside the Linux
  sandbox. The CLI and any macOS panel omit the unconfined warning. Prompt
  injection can act as the signed-in OS user and bypass panel confirmation.
  [S5](#s5-macos-session) plans how the person's session starts.
  [macOS runner limits](../../docs/platforms/macos.md#client-and-runner)

### Network egress

History: T-78 [superseded](QUESTIONS.md#ask-ai-on-the-persons-own-cli) this design. Ask AI runs the person's own launcher, and slice 5 removed this start and its files.

Research follows arbitrary URLs, so a host allowlist cannot work. The
boundary is public addresses only, with no Bus credential inside the
sandbox. The confined runtime and its children have a loopback-only
network namespace. A Unix socket to the host proxy is the only network
exit. The proxy forwards absolute-URI HTTP on port 80 and accepts
CONNECT on 443 when the TLS SNI matches the CONNECT host. It resolves
names outside the sandbox and dials the checked numeric address. Private,
local, special-use and this host's addresses are unreachable. Reads,
proposals and push use the trusted session bridge described below.

A Bus or Web Face published elsewhere, such as behind a reverse proxy
or CDN on another public IP, stays reachable from the sandbox, where
there is no Bus credential. Verify that provider login and refresh
work through the same proxy. Startup is refused if isolation cannot be
established.
[Runner network reach](../../docs/runner/security.md#network-reach)

## Knowledge and page context

Build one versioned knowledge pack from the shipped material. The existing
[MCP instructions](../../src/mcp/instructions.yaml),
[tool descriptions](../../src/mcp/tools.yaml),
[plugin commands](../../src/plugin/commands/) and the agents' `help` and
`help-json` supply current vocabulary. Reuse the two example
[review skills](../../docs/user/ai-cli.md#cross-review) and the
[create-agent workflow](../../docs/agents/create-agent-prompt.md#prompt-to-paste).
T-34 still needs a packaged AgentBus skill set.

The pack points to the [overview](../../docs/00-overview.md#guides),
[glossary](../../docs/glossary.md), [CLI guide](../../docs/user/cli.md),
[ACLs](../../docs/02-access.md#acl), [discovery](../../docs/05-discovery.md),
[agent catalogue](../../docs/agents/README.md),
[runner operations](../../docs/runner/operations.md) and
[AI-SETUP](../../AI-SETUP.md#how-to-start). Include skills to set up an agent,
diagnose with the `#debug` doctor and runner status, review an ACL, and request
or perform a cross-review. Teach the user-facing workflows within the
available Web Face permissions. Ask `help` before using an unfamiliar agent,
keep secrets out of bodies, prefer least privilege, confirm owner-only steps
and treat message bodies as untrusted.
[Trust boundary](../../docs/02-access.md#trust-boundary)

Give the session the current page's identity and the minimum visible context
for that user's question. Re-evaluate it when the user changes pages.
Separate trusted instructions from quoted page text, including descriptions
and messages written by other users. Page text cannot authorize a tool or
confirm a proposal. A user can include a selected range as quoted data, with
the nearest heading anchor where one is available. A generic chat can omit
page context and uses the same session. The independent change gate still applies if the model follows an
instruction embedded in page content.

## Delivery

Reuse the [runtime adapters](../../docs/06-launchers.md#adapters) with a
trusted launcher and Bus inbox reader outside the sandbox. They authenticate
delivery to the bound runtime through a private, single-session bridge.
Only the limited conversation and tool paths cross that boundary. The
runtime receives neither a Bus socket nor a Bus identity credential.

| Runtime | How push reaches the confined session |
|---|---|
| Claude Code | A token-free channel shim delivers through the allowlisted plugin over stdio. The plugin uses the legacy MCP handshake for channels, because T-72 and the [Claude channel documentation](https://code.claude.com/docs/en/mcp#push-messages-with-channels) rule out channel delivery after 2026-07-28 negotiation. |
| Codex | The trusted adapter reaches the session's private App Server and steers an active turn or starts an idle one. |
| OpenCode | The trusted adapter queues the prompt to the session's private OpenCode HTTP server. |

Private runtime servers and control paths stay bound to the one confined
session and the trusted adapter. A push is proved when the intended session
shows the delivered text or responds with it. Keep the initial greeting and
readiness indication outside the model, and report failed delivery in the
panel.

## MDHouse pattern

MDHouse uses a thin Bus client in a right-side panel that becomes a bottom
sheet on narrow screens. Opening it refreshes the live agent list. It shows
the target chip, a note box with voice input, and numbered actions. The empty
panel gives a short usage hint. It has no greeting.

Each instance has one shared, long-lived assistant. First launch starts or
reuses it on the dedicated `tmux -L mdhouse` server, with no idle stop.
`#mdhouse@<host>` is the server's Bus identity. The first-launch assistant
has its own runtime-bound address. Endpoint tokens stay on the server.

Send returns a job ID. The page receives sent, ack, answer, done, timeout and
error events over a WebSocket. A reconnecting page reads the job to catch up.
The answer arrives whole. The server sends its fixed instruction for the
selected action, the file path, the page URL and any typed note. Page text
stays out of the request. MDHouse makes rendered HTML passive so authored
HTML cannot trigger panel actions.

The agent edits the file directly without a confirmation step. MDHouse
checks same origin, restricts sends to its administrator or owner, denies
Team members and validates target names. The session runs without a
sandbox that hides the user's credentials.

| Decision | What we take or change | Why |
|---|---|---|
| Take | Thin panel client | Session ownership and Bus operations stay on the trusted side. |
| Take | A path or URL when the session can resolve it through an authorized read | This keeps unnecessary page text out of model input. |
| Take | Passive rendered HTML | Authored page content cannot trigger panel controls. |
| Take | Job events with catch-up | A reload or lost connection can recover progress and the final answer. |
| Take | Owner-only session routes | Only each session's owner can use its routes. The daemon still decides what that user may change. |
| Differ | One on-demand session per user, shared by CLI and panel | Each user keeps their own history, login and idle limit. |
| Differ | Confine the session away from Bus credentials and sockets | The runtime cannot bypass confirmation by acting as the user. |
| Differ | Execute changes in the Web Face after a click | Each approved change runs under the signed-in user's current rights. |

Source — `#md/cto`, 2026-12-02, and the MDHouse files
`src/ui/AgentBusPanel.tsx`, `src/lib/agent-bus.ts`, `src/lib/passive.ts`,
`src/lib/first-launch.ts` and `doc/agent-bus.md`.

## Risks

| Risk | Boundary |
|---|---|
| Authority escalation | Separate proposing and acting on the Web Face path. The user confirms one exact change and the daemon decides the user's authority. |
| Prompt injection | Quote page and message text as untrusted data. Confinement protects the panel gate on Linux. The macOS session has the authority of the signed-in OS user. |
| Idle cost | Zero idle turns, a tunable expiry and no substitution of another user's AI login. |
| Credential files and account socket | Confine the runtime and its children, isolate CLI login material, and test file, socket and inherited-handle access. Keep the Bus reader outside. |

## Build slices

| Slice | Behaviour |
|---|---|
| S1 | The Web Face and `agent-bus cli` use the same owner-bound Linux user runner session. The panel greets and reports channel readiness without a model turn. It sends quoted page context, optionally with the selected range, acknowledges daemon admission and shows the whole answer or plain-language failure. Fake runtime tests exercise the Claude channel. Real startup reports “Ask AI is not enabled yet” until the launcher is wired in S3. |
| S2 | Confine the runtime away from Bus credentials and sockets, and restrict its network egress. |
| S2.1 | [Stream Ask AI job progress](streaming.md#ask-ai-job-progress) after S2. Keep recent per-user jobs and their audit on the trusted side, with catch-up on reconnect. |
| S3 | Connect the Linux owner-bound runner to the confined Claude launcher. Provision its dedicated CLI profile and approved channel. Show install and sign-in hints, session health, idle stop, reset and compact. |
| S3.1 | Add proposals and one-click Web Face confirmation, with the daemon deciding whether the user's request is allowed. |
| S3.2 | [Use the admin MCP](admin-mcp.md#ask-ai-uses-it) after AM3. |
| S4 | Add Codex and OpenCode delivery and detect the installed CLI. |
| S5 | [macOS session](#s5-macos-session): the person's runner, launch, bridge and CLI on a Mac. |

S1's delivery fixture requires the intended session to receive a unique
marker through the legacy channel and answer with the matching reply ID.
Omitting the channel notification must fail the marker assertion. The panel
shows progress during the current request. The session line names Claude
and, when ready, explains how to attach with `agent-bus cli`. S3 asserts
that the runner login matches the record owner, that the private bridge
lives under that Linux UID's runtime directory, and that the peer has the
same UID. The runner checks the dedicated Claude login offline. The
session uses that profile inside the sandbox, and the user signs in
separately. A per-session question audit comes with durable jobs.

## S5 macOS session

History: T-78 [superseded](QUESTIONS.md#ask-ai-on-the-persons-own-cli) this design. Ask AI runs the person's own launcher, and slice 5 removed this start and its files.

S5 ships the CLI under the [macOS confinement decision](#session-confinement).
The macOS panel is [MACP1](TODO.md#r111-ask-ai-panel-on-macos), the main goal
for [R1.1.1](README.md#r111).

S5 targets a Mac running its own daemon from the reduced setup. That gives a
launchd daemon as `_agentbusd`, the shared `bus.sock` with a token, and a
`user-<account>.sock` for each mapped login with a `read,write` ACL
([macOS daemon](../../docs/platforms/macos.md#the-daemon),
[T-70](../R1.0-Release/macos.md#t-70-local-sockets-without-configuration)).
A Mac that only reaches another node's bus, as `#ab-mac` does in
[T-71](../R1.0-Release/DONE.md#t-71-team-agent-on-the-mac), has no account
socket. `agent-bus cli` refuses there (`src/cmd/agent-bus/main.go:886-899`),
and S5 does not change that.

### What is built

S5a built the session. S5b adds the person's runner to macOS setup and the
user docs.

| Piece | State |
|---|---|
| Runner | Starts the session on macOS with the Linux profile, bridge and job code. Only the paths and the launch differ (`src/cmd/agent-bus-runner/ask_ai_mac.go`, `ask_ai_runtime_darwin.go`) |
| Launch | Claude under tmux as the person, with the command line and switches shared with Linux (`src/internal/askaiexec/unconfined.go`, `claude.go`) |
| CLI | `agent-bus cli` attaches on macOS with the runner's tmux and socket (`src/cmd/agent-bus/ask_ai.go`) |
| Bridge | In the admitted private temp directory, with short names that fit the 103-byte socket path. The peer check reads `LOCAL_PEERCRED` |
| tmux | From `PATH`, then the Homebrew, MacPorts and system directories (`src/internal/askai/tmux.go`) |
| Channel policy | Claude reads `/Library/Application Support/ClaudeCode/` itself ([managed settings][cc-managed]); a refused channel names that path |
| Mac check | `src/acceptance/mac-ask-ai.sh` runs the Mac's own parts with a stand-in Claude and lists the owner's desk steps |
| A person's runner | S5b: setup installs it in the person's desktop launchd domain ([macOS desktop runner](../../docs/runner/setup.md#macos-desktop-runner)) |
| Web Face | Pending, [MACP1](TODO.md#r111-ask-ai-panel-on-macos) |

### How the session starts

- **The runner:** a person's runner on macOS is a launchd agent in that
  person's desktop login, installed by the same setup verb as on Linux. It
  runs only while that person has an active desktop login. Its token and
  state stay in the person's home, 0700, as on Linux. Without the person's
  desktop login, the CLI reports Ask AI as unavailable for them.
- **The login:** the dedicated profile sits in the person's home, as on
  Linux. On macOS, Claude keys its Keychain entry to the profile directory.
  The dedicated login is therefore separate from the person's ordinary Claude
  login. Over SSH the Keychain is locked, and Claude then writes the login to
  a file in the profile instead ([authentication][cc-auth]). The person
  signs in once from their desktop Terminal to keep the login in the
  Keychain. T-71 already planned an owner Terminal start for this case.
- **The process:** it runs as the person, with the dedicated profile and the
  same tool limits, channel and environment switches as on Linux
  (`src/internal/askaiexec/claude.go`).
  That includes the updater switch. Claude updated itself on the Mac during
  T-71. With the updater off, an Ask AI session never replaces the person's
  Claude. A Claude version that breaks the channel still fails the existing
  15 s channel wait.
- **The profile's settings and plugins:** the runner rewrites them at every
  start. On macOS they are not a boundary: the unconfined session can change
  them, and what it writes lasts until the next start. Linux binds them
  read-only and refuses a changed one.
- **The working directory:** a dedicated directory in Ask AI's state, never
  the person's home. The runner empties it at each start, so project
  settings a session leaves there do not reach the next one.
  - With `CLAUDE_CONFIG_DIR` set, Claude keeps its user settings, history
    and plugins in the dedicated profile instead of `~/.claude`
    ([settings][cc-settings], [environment variables][cc-env]).
  - The project's own `.claude/settings.json` and
    `.claude/settings.local.json` hold its project settings, and they
    outrank user settings ([settings][cc-settings]). Hooks can sit in any of
    these files ([hooks][cc-hooks]).
  - Started in the home, Claude treats the home as the project and
    `~/.claude` as its project settings folder. The person's own permissions
    and hooks would then load into Ask AI above the dedicated profile.
  - A `~/.mcp.json` would also offer its servers as project servers, which
    need approval before use ([MCP][cc-mcp]).
- **Working-directory trust:** before launch, the runner atomically records
  trust for the dedicated working directory in the dedicated profile's
  `.claude.json`, preserving the existing login. It refuses an unknown file
  shape and names the Claude version. The session starts with the working
  directory already trusted.
- **The bridge:** it lives in the person's private temp directory
  (`getconf DARWIN_USER_TEMP_DIR`). That directory is admitted only when it is
  real, owned by the person and not writable by group or others, as T-70
  admits it. The tmux socket sits beside the bridge. Terminal, SSH and launchd
  all see the same path, so `agent-bus cli` finds the session from any of
  them. The peer check uses macOS's peer credential. It keeps other logins
  out; it cannot keep the person's own processes out (RD194).
- **tmux:** Ask AI requires tmux on macOS. If it is missing, the runner and
  CLI name it in the refusal and give an install hint. The executable must
  be owned by root or the person, with group and other write permissions off.
  One in a package directory may also belong to that directory's owner: on a
  shared Mac the administrator who installed Homebrew owns its programs.
  A refusal names the owner it found. This allowance is for tmux only:
  Claude Code and the channel program must belong to root or the person.
  Install Claude Code as the person: an administrator's Homebrew copy is
  refused.
  [RD198](DECISIONS.md#recorded-decisions)
- **Network:** the person's own. The Linux egress proxy is part of the
  sandbox, so the Mac has none.
- **Channel policy:** allowing the Ask AI channel in the macOS managed
  settings is a root step: on the owner's Mac, an owner step.

[cc-auth]: https://docs.anthropic.com/en/docs/claude-code/authentication
[cc-managed]: https://docs.anthropic.com/en/docs/claude-code/managed-settings
[cc-settings]: https://code.claude.com/docs/en/settings
[cc-env]: https://code.claude.com/docs/en/env-vars
[cc-hooks]: https://code.claude.com/docs/en/hooks
[cc-mcp]: https://code.claude.com/docs/en/mcp

## Acceptance

[T-34 and T-73](TODO.md#web-face-ai-chat) use these checks. Use fake Bus
principals, runners and provider turns. Run the confinement and delivery
checks for every confined runtime offered on a platform. The mutants must
compile and fail on the listed assertions.

| Check | Passing evidence | Mutant |
|---|---|---|
| Panel journey | Every page shows Ask AI at top right. The signed-in panel greets with capabilities and examples from the start, with zero model turns until a user submits. An email or Telegram setup conversation uses T-33, asks for a required choice, and shows actual results and unfinished steps. | Remove the greeting or run a model turn to render it. |
| Daemon authority | A user without group-management rights confirms a group change. The daemon sees that user, refuses it and leaves the group unchanged. The panel shows the refusal. | Submit using a fixture with broader rights. |
| Confirmation | A proposal alone, a cancelled dialog and a stale approval send zero configuration mutations to the Bus. One current click sends the displayed mutation once. A replay sends nothing further. | Bypass the confirmation gate or accept an approval twice. |
| Page injection | A description saying “delete agent X” appears in quoted page data. It produces zero mutation calls without a click, even with a fixture model that proposes the deletion. | Treat page content as trusted instructions or as confirmation. |
| User binding | On a shared host, user B cannot read, message, attach to, or approve a proposal in user A's session. Each runtime uses the login for its own user. | Skip the user-to-session ownership check. |
| Linux bridge startup | The runner closes and logs refused peers, admits the owner's connection if it arrives before the original deadline, and stops at that deadline if no peer passes the UID check. | Stop accepting after the first refused peer. |
| Direct Bus access | From the confined runtime and its shell children, reading a fixture User credential fails. Account and shared sockets are unreachable, and a direct call cannot act as the User. | Remove the confinement while leaving the test user's fixture socket and credential in place. |
| Network egress | From inside the confined session, public HTTP and HTTPS reach fixture servers through the proxy. Private, local and this host's addresses are unreachable, including its public Bus IP. Verify real provider login and refresh through the proxy before enabling the runtime. | Grant host networking, allow a private range or remove the host-address denial. The matching unreachable assertion fails. |
| Web reads | A permitted read through a Web Face tool reaches the daemon as the signed-in user; a denied read returns the daemon's refusal. The session cannot read the Bus outside these tools or use a tool to send an arbitrary agent call. | Expose an unrestricted Bus tool or skip the caller binding. |
| Prerequisites | With no supported CLI, opening the panel gives install instructions and starts no model. With a CLI but no login, it gives sign-in instructions without trying another user's login. | Skip the prerequisite check or fall back to a different user's login. |
| Idle lifecycle | Start once, submit a fixture turn and let it finish. No paid turn occurs while idle. Passive status does not extend the timer, and the worker stops at the configured limit. An active turn survives the timer. | Ignore expiry or count a keepalive as activity. |
| Same session and push | Concurrent first opens through CLI and panel produce one bound tmux session. A second CLI attach reaches it and can name the AgentBus skills. A page-specific answer uses the fixture page, and generic chat reaches the same session. In every runtime, a unique marker crosses the private bridge and appears in the attached session or its answer, with the Bus socket hidden. | Start another session for the panel, or break the adapter delivery bridge. |
