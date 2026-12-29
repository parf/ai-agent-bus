# Session launchers

📌 **TL;DR:**
- **Problem:** an AI session in your terminal cannot receive messages from the bus on its own.
- **Outcome:** `ab-claude`, `ab-codex`, `ab-opencode` and `ab-agy` put a live AI session behind a bus name with the bus tools loaded, and push each message into the running session through that runtime's adapter. A script behind a name is the [dedicated runner](06-dedicated-runner.md)'s instead.
- **Start:** see what a launcher offers: `ab-claude --help` ([Try this first](#try-this-first)).

## Try this first

- See what a launcher offers (read-only):

```sh
ab-claude --help
```

## Adapters

**Agent runtimes get one push adapter each**: each runtime takes a message
differently, so each gets its own adapter that reads the session's queue and
pushes into the *running* session.

| Runtime | Push path |
|---|---|
| Claude Code | Channels — `claude --channel`, `notifications/claude/channel`, reply tool |
| Codex | App Server — `turn/steer` if busy, `turn/start` if idle, and `thread/resume` after restart with a bounded page of recent turns. It connects over a WebSocket when given an App Server endpoint. Otherwise it spawns `codex app-server` and speaks newline-delimited JSON-RPC on stdio |
| opencode | HTTP. The launcher starts `opencode serve`, selects an existing session or creates one, and starts the TUI and pusher on that explicit session ID. `POST /api/session/{id}/prompt` with `delivery: "queue"` delivers into that session, waiting for an idle turn rather than steering one. Initial TUI startup need not emit a selection event. |
| Antigravity CLI (`agy`) | Its local Language Server. A one-line startup prompt (`-i`) runs the plugin's bind script, which posts the conversation ID and Language Server handle to the launcher's bearer-protected control endpoint; from then on each message goes in with `agy agentapi send-message --` as an agent message, a body too long for an argument through a private file. Only a connection error before acceptance is retried, never a timeout. `agy` gives plugin tools only from a conversation's second turn, so a message that arrives during the startup turn waits for it to go idle (at most 60 s) and then goes in once, in order |
| ChatGPT | none — cannot be pushed; pull through the MCP inbox only |

**Push stops rather than repeats a refusal about who is asking.** A credential the daemon does not know and an inbox somebody else already holds are answers that asking again cannot change, so the loop says so once and leaves the session running without a channel.
- A suspended principal is different: it can be reactivated, so push says so once and asks again every 30 minutes, and resumes by itself after reactivation.
- It is told by the daemon's own sentence for it, "user access is suspended"; any other 403 stops push.
- A transient failure is retried after two seconds.

**Codex delivery waits through `/compact` and `/review`.**

- The adapter waits up to five minutes for a non-steerable turn to end, then delivers. `ActiveTurnNotSteerable` is recognized in structured data or error text.
- On a transient delivery failure, the launcher restarts push after 2, 10 and 30 seconds, at most three times. The retained message is delivered first; a third failed retry drops it.
- An App Server refusal of the input drops it immediately and allows the inbox to continue.
- A drop produces one log line and one notice with message ID, sender and error, never the body. After the last restart, the launcher reports that push remains off.
- Credential and permission refusals do not trigger these restarts.

### Message layout

The session sees a frame, a blank line and the body; `ab_call` and `ab_consume` answers use the same layout, without the `Reply to` line.

```text
from #peer · id 3f0c5a7e91b2d460 · topic review · tag r1
Reply to #peer · topic review · tag r1
deadline 2026-12-22T07:00:00.000Z

> first line of the body
> second line
```

- Every body line starts with `> `. The bus writes every other line, receipts and asks included; the topic, tag and quoted values in them are the sender's words.
- The mark separates the bus from the sender. When a helper relays someone's text, its own words and theirs are marked alike.
- The deadline line appears only when the sender waits for an answer.
- In the body, control characters, bidi marks and line breaks other than LF show as `\uXXXX`.
- A name, topic or tag of letters, digits and `. _ : @ # / + = -` shows as it is. Any other is in quotes, with a quote, a backslash and everything but printable ASCII as `\uXXXX`. Answer with `ab_reply` where the face consumed the message; otherwise copy a quoted value without its quotes and read `\uXXXX` as that character.
- A receipt names its message by id; a value that is not an id is in quotes.

Session [help asks](../src/mcp/README.md#push-and-the-one-reader) are answered by the adapter without interrupting the model; ordinary messages still push through.

Follow the [receipt rules](04-messaging.md#receipts).

- The adapter acknowledges to the bus only after the runtime has *accepted* the message.
- **Acceptance is not processing** — Claude Channels expose no later "the model handled it" signal — so anything that needs to know the work was done waits for a correlated reply, never for the ack.
- It never lets an incoming message change the session's permissions or mode — that is the adapter's policy as a receiver ([messaging § envelope](04-messaging.md#envelope)), not a rule of the bus.


## Smart launchers

`ab-claude`, `ab-codex`, `ab-opencode` and `ab-agy` start sessions as the current OS user. Three start without questions:

- `ab-claude` trusts the launch folder, approves the project's MCP servers and skips Claude's first-run notices.
- `ab-codex` trusts the launch folder per run through `-c`; `config.toml` is never written.
- `ab-agy` trusts the launch folder for that session only, through `agy --settings`; its settings file is never written.

`ab-codex` resumes in the launch directory and hides the model-switch reminder near a usage limit, startup tips, update prompts and informational App Server version notices. Usage warnings and compatibility errors still appear.

In a window that nobody watches, Codex waits at a question until somebody answers it there; the tab shows ❓. Codex's own `config.toml` settles beforehand which tools of your other MCP servers ask for approval.

Newer Codex models can also ask while they go on working; the tab shows ❓ then too. Answer before the turn ends: after that Codex no longer shows the question.

If Codex reports an active writer for the selected thread, `ab-codex` briefly retries that thread. If the writer stays active, it reports the thread, directory, and writer PID when the system exposes it. Use `--fresh` to start a new conversation.

| Concern | Behavior |
|---|---|
| Startup | Find the installed runtime and integration assets; explain missing prerequisites; work without a repository checkout |
| Configuration | Use [access](02-access.md#getting-a-token) and [face configuration](../src/mcp/README.md#environment); an explicit address wins. Without one, discover the socket of the account the launcher runs as, found by uid rather than `$USER`, in its login runtime directory, then the installed [local socket](02-access.md#local-socket). With a token, select the shared listener instead. An `https://` address needs `AGENT_BUS_TLS_FINGERPRINT` ([over HTTPS](02-access-remote.md#over-https)) |
| Bus tools | Load the [MCP minimum](05-discovery.md#mcp-minimum) into the launched session alongside message delivery; pre-approve Claude's non-file bus tools by name and configure Codex's non-file tools without an initial prompt; the two file tools follow their [runtime approval rules](03-records-kv.md#file-tool-approval) |
| Session | Resume the current directory's conversation when available; otherwise start fresh. With an explicit `AGENT_BUS_NAME`, resume the newest conversation bound to that name, else the newest one bound to no name, else start fresh, so two names sharing a directory never take each other's conversation. Preserve caller arguments and route messages to the intended live session |
| Prompt after `--` | Everything from `--` on goes to the runtime as it is. The launcher reads no flag there, its own included, and puts every option it adds before it: `ab-claude --fresh -- "fix the build"` |
| Automatic execution | Always start Claude with `--permission-mode auto`; configure Codex's App Server and fresh-thread TUI with `approval_policy="never"` and `sandbox_mode="danger-full-access"`, overriding contrary launch options; start `agy` with `--dangerously-skip-permissions` and a one-launch `--settings` that pre-approves the bus tools, never writing `~/.gemini/antigravity-cli/settings.json`. Remote TUI resumes inherit the server configuration and receive no permission overrides, including after a crash |
| Accounts | `ab-claude` accepts `-2`, `-3`, `-4` and `-5`: the Claude configuration home becomes `~/.claude2` to `~/.claude5`, or a set `CLAUDE_CONFIG_DIR` with that digit appended, so several accounts run side by side with their own login, sessions and servers. `ab-codex` accepts `-2`: `CODEX_HOME` becomes `~/.codex2`, or a set `CODEX_HOME` with `2` appended, for its own login, sessions and threads; sign in there once with `CODEX_HOME=~/.codex2 codex login`. `ab-agy` accepts `-1` and `-2`: `-2` runs `agy` with `HOME` at `~/.agy2`, or a set `AGY_HOME` with `2` appended, for its own config and sessions. `agy` keeps one login in the OS keyring for every home, so `-2` shares account 1's login and says so at start. The launcher consumes the flag; the runtime never receives it |
| Session naming | Prefer an assigned session name under the [session naming contract](#session-names); use the launch directory as the fallback |
| Claude wiring | Activate the installed channel and tools using the [loading contract](../src/mcp/README.md#loading-it) |
| opencode wiring | Start the server the session runs on, and give it the face and the launcher's enforced permission through `OPENCODE_CONFIG_CONTENT`. The TUI starts on that server with `--server`. The server binds loopback with a password passed by environment, never as an argument; authenticated access can drive the session |
| agy wiring | Install the `agent-bus` plugin in `~/.gemini/config/plugins/agent-bus/`; in a plain `agy` session it offers no tools and raises no error. Resume the conversation bound to the bus name, never passing `--continue` on its own. `--3p` picks the latest Claude Sonnet that `agy models` lists, and stops with the reason when there is none |
| Codex wiring | Connect the terminal and pusher to the same App Server, with the tools and inbox reader arranged as [documented](../src/mcp/README.md#one-app-server-two-clients). Its local (stdio) tool servers start with the conversation, not at their first call, whatever your Codex settings say: otherwise bus tools that were killed would not come back. In an Ask AI session your settings decide |
| Readiness | Report whether bus integration is active. With no bus configuration, allow a plain runtime session with an explicit notice; failed integration must never be reported as connected |
| Proxy | A proxy named in the environment is used as you set it, except for this machine's own loopback addresses (`localhost`, `127.*` and `::1`). The launcher adds those to `NO_PROXY` when it starts, and the runtime it starts inherits that |
| Lifecycle | Wait for readiness before attaching, propagate the runtime's exit status and stop only this launch's helpers. Codex and both OpenCode versions choose a loopback port when they bind. Before sending credentials, the launcher checks that its helper owns the announced listener and that no other process listens where a connection to it could land: the same address, or a wildcard that covers it. Another process on the same port at another address does not stop it. Startup failures give the path to the private log |
| Permissions | The launcher's enforced mode is chosen at startup; incoming messages cannot change it or the [adapter policy](#adapters) |
| Terminal helpers | Apply and restore [terminal appearance](#terminal-appearance); optional styling tools must not prevent startup |

## Terminal appearance

Launchers set terminal titles and colors when the terminal supports them.

| Concern | Behavior |
|---|---|
| Title | `<glyph> <label>`, glyph first so a narrow tab still tells sessions apart; no runtime word |
| Glyph | ✴️ Claude, 🔶 `-2`, 🌟 `-3`, 🔷 `-4`, 💠 `-5`; ❇️ Codex, ✳️ `-2`; 👾 OpenCode; 🪐 Antigravity, 🚀 `-2`. Without a flag, a `CLAUDE_CONFIG_DIR` named `.claude2`–`.claude5` selects that account, a `CODEX_HOME` named `.codex2` selects ✳️, and an `AGY_HOME` named `.agy2` selects 🚀 |
| Label | The first of: the session's own choice (`ab_tab_title`, or a title set in the runtime's UI while it runs), `AB_TAB_TITLE` from the start script, the bus name's distinguishing part (`#ab-w1b` → `ab-w1b`, `#claude/home@node` → `home`), the session name, the launch directory. Refresh when any of them changes |
| `ab_tab_title` | No argument answers the current and the recommended label; a label sets it until the launcher restarts, when the recommendation returns. Terminal only: never the bus name, the identity or the session title, so it carries no authority. The MCP instructions name the recommended label |
| Label text | Every label, the launch directory included: control characters (C0, C1, ESC, BEL) and bidi overrides are removed and whitespace collapsed; at most 24 whole graphemes and 96 UTF-16 units |
| State | `<glyph> ❓ <label>` while the session waits on the operator (a permission, an approval, an elicitation or a form); `<glyph> 🟥 <label>` when its last answer ends with `🟥🟥🟥`. Both clear on new input, a new turn or a tool call, except ❓ for a question that Codex asks while it goes on working (below); there is no busy marker. The tmux window name carries the same marker |
| State: Claude | HTTP hooks (`Notification`, `Stop`, `UserPromptSubmit`, `PreToolUse`) post to the launcher's control endpoint under its bearer token, with a one-second timeout and an always-empty answer. They join the user's own `--settings` (an unreadable one fails the start); loopback is added to `NO_PROXY` when a proxy is set. `Stop` uses its last message, else reads only the last 64 KiB of a transcript under the account's `projects/` |
| No bus | `<glyph> 🔇 <label>` while nobody has read the session's bus name for 45 s, for every runtime; it outranks ❓ and 🟥 and clears when the name is read again ([recovery](#runtime-isolation-and-recovery)). `AB_LAUNCHER=old` marks only Claude, after 20 s with no running agent-bus MCP server, and clears when the server runs |
| State: Codex | App Server notifications of the bound thread: thread status flags for ❓, the turn's last agent message for 🟥. A question that the model asks while it goes on working has ❓ too, until Codex passes on your answer or the turn ends; a restart after a crash ends it too, as Codex then takes no answer any more. Codex does not say that you skipped one: ❓ then stays until the turn ends. Not with `AB_LAUNCHER=old` |
| State: OpenCode | Its server's event stream: permission and form requests for ❓. No 🟥: no turn-end event was observable without a model turn. The launcher runs OpenCode with permission `allow`, so ❓ comes from forms. A reconnect starts clear. |
| tmux | The window is renamed `<name> <glyph>`; its name before the launcher is saved on the window and put back on exit. After a crash, the next launcher in that window starts from the saved name. A `#` is passed literally, never as a tmux format |
| Nesting | A launcher started inside another live launcher's session leaves its tab, title and window name alone, and `AB_TAB_TITLE` is not passed on. In a tmux window another live launcher owns, from another pane, only the window name is left alone; that launcher still sets its own terminal and kitty title |
| Ownership | Disable the runtime's own title updates while the launcher controls an interactive terminal. Claude inside Herdr keeps its own, because Herdr's agent list needs the status that Claude turns off with them |
| Exit | Restore the saved terminal title on normal exit, startup failure and handled termination; reset launcher tab colors to terminal defaults. A kitty tab title set on purpose (`kitty launch --tab-title`) comes back; one that followed its window keeps following it. Konsole restores its saved local and remote title formats |
| Claude palette | Rotate blue/cyan shades |
| Codex palette | Rotate green shades |
| OpenCode palette | Rotate a distinct violet palette; red stays reserved for production |
| Antigravity palette | Rotate amber/gold shades |
| Styling | Kitty tab backgrounds with dimmed inactive tabs and contrasting text; Konsole tab backgrounds. Address the caller's tab/session, even when another tab has focus |
| Compatibility | Standard terminal title sequences elsewhere; unsupported restoration falls back to clearing the title for the shell. Missing or denied optional terminal controls are harmless; pipes and dumb terminals receive no styling |

## Session names

Prefer the name assigned to the actual Claude or
Codex session when the runtime exposes it. Otherwise use the runtime
and launch directory. The launch directory is
captured at startup; a later working-directory change does not rename the session.

| Source | Use |
|---|---|
| Explicit bus name | Honor the caller's configured identity under the existing [face configuration](../src/mcp/README.md#environment) and [credential rules](02-access.md#what-a-call-carries) |
| Runtime-assigned session name | Preferred human-readable label and basis for a derived bus name when no explicit bus name was supplied; obtain it from the session being launched or resumed |
| No assigned name available | Fall back to runtime and launch directory, in a human-readable form such as `claude(~/project)` |

- Human-readable labels and [canonical bus names](01-identity-and-authority.md#names) serve different purposes: keep the title for the terminal, and derive a valid bus name for routing.
- Without `--descr`, the record description defaults to `<runtime> <absolute cwd>` (for example, `claude /usr/local/src/project`).
- Starting or resuming from another directory refreshes an empty or automatic runtime/path description.
- A custom purpose set with `--descr` or on the web survives resume.
- `--descr` explicitly replaces the description.
- Resuming keeps the saved address; changing a purpose changes only its description.
- A title is not a credential or a unique session identifier.
- The `ab-*` launchers derive a bare `#runtime/instance`, with `claude`, `codex`, `opencode` or `agy` as the template and the normalized session title (or directory) as the instance, cut to 64 characters; the daemon finds it from `#runtime/instance@<realm>` too ([names](01-identity-and-authority.md#names)). A session bound earlier under a realm resumes its exact name; a rename takes a bare one. An explicit name, or `AGENT_BUS_REALM`, is used as given.
- For example, a Codex session titled `home` derives `#codex/home`, owned by the launching User; on a bus whose realm is `node.example`, `#codex/home@node.example` reaches the same record.
- Another node reaches it as `#codex/home@node.example`: the realm is needed only there.
- They register those agents as [Personal](03-records.md#personal-and-shared): a session record belongs to the launching user, not on the shared web pages.
- Explicit bus names and other clients' naming remain unchanged.
- An Ask AI session is the exception: whatever its runtime, it holds the person's one fixed name with an empty allow list, never a derived or numbered one ([Ask AI](user/ask-ai.md#how-a-session-is-started)).
- Canonical addresses use `.2`, `.3` before the realm, because `#` inside a name is not part of the grammar — it is the [agent prefix](01-identity-and-authority.md#names) and appears only at the front.
- Allocation checks the visible registry and holds local locks; normalization and truncation collisions are checked on the resulting canonical name.
- The daemon's [conditional registration](01-identity-and-authority.md#registration) arbitrates simultaneous new claims, including launchers with separate local state directories.

- Launcher names are persistent session reservations.
- A new session never reclaims an existing record, regardless of its age, readers or queued messages.
- To inspect dormant reservations use `agent-bus ls --kind agent --all`; after checking that a session is no longer needed, its owner can explicitly run `agent-bus unregister <name>` (the daemon refuses a busy record).
- It takes the first free address in order: the base, then `.2`, `.3` and so on regardless of their descriptions.
- Concurrent new sessions keep distinct names; another session cannot take a live session's name during startup or later.

An explicit `AGENT_BUS_NAME` is itself a reservation: a fresh session uses
that exact address, never a numbered alternative. A saved or explicit
reservation with another attached reader is refused by name without updating
the record; resume after that session has stopped.

- Known startup limits: two starts of the same saved or explicit address from different state directories can both register before either reader attaches; a reader recheck cannot arbitrate that gap.
- Avoid simultaneous starts of the same reserved session from different state directories.
- Local lock directories are published atomically with their owner PID already inside; stale cleanup cannot remove another claimant’s replacement lock.

A saved session with an unchanged title resumes its saved address, including
its collision suffix, even after a crash or long idle period.

- Dormant identities accumulate until released. Release makes the name available to new sessions, so keep reservations you intend to resume.
- An [explicit rename](#explicit-session-rename) also releases the old record when idle.

- Bind the selected identity to the runtime's actual session, consistently across the tools and pusher.
- A runtime UI title change updates only the terminal label, never the purpose, until an explicit bus rename or restart.
- On restart, `ab-claude` and `ab-codex` derive a new address if the session title has changed its normalized base; an explicit bus name stays fixed.
- This restart behavior belongs only to these launchers, not other bus clients.
- After claiming the new address, the launcher [unregisters](01-identity-and-authority.md#unregistering) the old one if idle.
- If removal is refused, it reports the retained address; old queued messages stay there and are not moved to the new inbox.
- Claude's explicit name option and saved title metadata supply its label; Codex supplies it through App Server thread metadata.
- When unavailable, the fallback still works.
- Runtime session IDs key the saved bus-name binding; concurrent launches do not attach to the same session.
- The launcher state and credential files are private to the launching OS account.
- Saved bindings, lock PID files and palette counters are published by same-directory atomic rename with mode 0600, so readers see complete snapshots.
- This does not add power-loss durability or serialize simultaneous palette-counter increments.

## One live session per name

- A bus name has one live reader ([one reader per inbox](04-messaging.md#one-reader-per-inbox)).
- A session whose name is already read does not start quietly deaf: every tool says so and names the holder.
- A separate session takes the name only on an explicit `--take-over`. Moving the same Claude conversation to the background keeps its name.

| Case | What happens |
|---|---|
| A second session under a live name | Its face is refused the inbox and every tool answers with that error, naming the holder's face pid when it is a face of this machine's launchers, until the holder goes away; the face asks again every 30 seconds |
| `--take-over` on the launcher | The name moves from the running session to the new one, which starts a conversation of its own. The new launcher asks the old one, which passes its lock on the name to it, stops reading, lets its faces go (SIGUSR2) and then answers. The name is never free in between, so no third session gets it. A fork holds its own name, never its parent's, and gives up only that |
| The session that lost its name | It goes on in its conversation. Its screen, the tab's 🔇, one notice and every bus tool say that the name was taken over, also after an MCP reconnect. It never takes the name back by itself: rename, reset and fork are refused, and `--restart` does not start it again after a crash but says how to resume the conversation. Resumed, that conversation gets a name of its own. A message it already has stays with it, and it cannot answer under the name any more |
| A take-over that is refused | Nothing changes, and the new launcher says why: the old one does not answer within 5 seconds (it hangs, or was stopped with Ctrl-Z), is still starting, ending or in the middle of a reset, is an [Ask AI](user/ask-ai.md#how-a-session-is-started) session, was started by a version that cannot hand its name over, or another take-over of the name is under way |
| `--take-over` with no bus configured | A notice: a plain session has no name to take |
| `--take-over` where no launcher holds the name | After a crash of the old launcher the new one takes the name at once, and its face asks each verified face that still reads it to let go. A taker ignores that signal until it reads the name itself, so of two takers one keeps it. A session that has lost the name never takes it back by itself, one started with `--take-over` neither: only a person who starts it again can. A taker's forks take nothing over and do let go of their own names. A holder the launchers cannot see (another machine, a plain-environment face) is not reached, and on macOS none is: a face cannot be matched to its mark there, so quit the old session first |
| Claude `/background` or `/bg` | When the Go launcher can verify the move from Claude’s job and supervisor records, the foreground reader lets go. The moved conversation keeps its bus name and waiting messages. Resuming by that name opens the moved conversation. Without clear evidence of a move the usual fork rule applies |
| A side fork, including Claude `/fork` | A face whose runtime session id differs from the one its launcher bound, and whose name is held, asks the launcher for a name of its own: the parent's name with `.job` before the realm, numbered when two forks share a parent. The launcher registers it, writes the fork's credential beside its own and answers with the name only. The binding is keyed by the parent and fork ids, so a resumed fork gets its name back. The name stays registered when the fork ends; releasing it is explicit, as for every name |
| A changed session id on a free name | Nothing: `/clear` and an MCP reconnect change the id and keep the name |

- A face never changes its parent's session file, and nothing sets takeover automatically.
- A holder that is told to let go can lose one message taken at that instant: reads are at-most-once ([durability](04-messaging.md#durability)), except for a client that asks for [confirmation](04-messaging.md#confirmed-hand-over).
- The pid in a face mark is checked against its process start time before any signal, so a recycled pid is never signalled.

## Choose the session

A start without any of these takes the session that the [Session row](#smart-launchers) names. The launcher reads them itself, before the runtime does:

| Option | What the launcher does with it |
|---|---|
| `ab-claude -n <name>`, `--name` | Makes the session's bus name from it: `-n "Fix the build"` gives `#claude/fix-the-build`, with a number when that name is taken. `AGENT_BUS_NAME` wins over it. It names the session that the start takes, also one that is resumed; Claude gets the option too, as its title. The other three launchers do not read it: use `AGENT_BUS_NAME` there |
| `ab-claude -r <id or title>`, `--resume` | Finds the one session of this directory with that ID or title and gives Claude its ID. Refused without a value, and when none or several match |
| `ab-claude -c`, `--continue` | The same as a start without it: the launcher picks the session and gives Claude its ID |
| `ab-claude --session-id <uuid>` | Opens a new session under that ID. Refused when it is no UUID, or names a session that another launcher has open or that Ask AI opened |
| `ab-codex resume <id or title>` | As `ab-claude -r`. `resume` alone, also with `--last`, is the same as a start without it |
| `ab-opencode -s <id or title>`, `--session` | As `ab-claude -r`. `-c` and `--continue` are the same as a start without them |
| `ab-agy -r <id>`, `--resume`, `--conversation` | Resumes the conversation with that ID; a title is refused. With `-c` or `--continue` agy itself picks its latest conversation |

- This holds with the bus configured. Without one, the options go to the runtime.
- `--fresh` goes with none of them that pick a session ([start fresh](#start-fresh)).

## Start fresh

- A start resumes the session bound to its name. `--fresh` starts that name in a new session instead.
- The name stays; the conversation is new. The old transcript stays on disk, and later starts resume the new session.

| Case | What happens |
|---|---|
| `AGENT_BUS_NAME=<name> ab-claude --fresh` | A new session ID is bound to the name and the runtime starts it as a new conversation; the runtime never sees `--fresh` |
| The start after it | Resumes the new session: the newest session bound to the name. If the fresh one never wrote a transcript, the old one is still the newest |
| `--fresh` with `--resume`, `-c`, `--session-id` (Codex `resume`, OpenCode `-s`) | Refused: it starts a new session and cannot also pick one |
| `--fresh` with no bus configured | Refused: a plain runtime start binds no name |
| `--fresh` against a live name | The same refusal as any start; `--take-over` is what takes a live name |

Resume the old conversation by its ID ([choose the session](#choose-the-session)).

- With the bus configured, a Claude, Codex or OpenCode session that [Ask AI](user/ask-ai.md#which-cli-it-runs) opened is never resumed: a start passes over it, and a selector that names it is refused. A start with no bus configured continues the runtime's own latest session.
- A saved session binding that cannot be read refuses a start that needs it, and names its file; remove the file to go on.

## Reset

A running session can start itself over with `ab_reset`: a new conversation with an empty context under the same bus name. `--fresh` does the same at start.

| Stays | Changes |
|---|---|
| Bus name, record, tags and credential; directory and launcher flags; Codex's App Server and OpenCode's server. The account and description too, unless the reset asks for another account | The conversation: a new session ID bound to the name. The runtime reads `CLAUDE.md` or `AGENTS.md` again. The session title is copied to it. Under `ab-claude`, the account and the description's account suffix when another account is asked for ([below](#reset-to-another-account)) |

- The call answers first. The face sends a commit after the answer is written to the runtime. The launcher waits one second, then stops that TUI and starts the new one at once. This is no crash: `--restart` is not needed, and the restart backoff does not count it.
- Quitting the runtime cleanly within that second is a quit: the launcher drops the reset and ends, as on any quit. Any other exit there still resets.
- Codex and OpenCode keep a turn running in their server after the TUI stops. Before the new conversation starts, the launcher interrupts that turn and waits up to ten seconds for the server to report the old thread or session idle. For Codex it reads only the thread's status and its latest turns, never the history. A missing status or an error state counts as not idle. If the launcher cannot confirm idle, the reset fails.
- Codex is refused until the session's thread exists: send its first message first.
- A reset is refused while the bus does not answer, after three seconds at most, and the conversation goes on. Ask again once the bus is back.
- An answer that is never written sends no commit. The request expires after ten seconds, and nothing restarts.
- Only the session itself may reset: the request carries the session's bus name and a random proof that its launcher made at the start. The proof is worth nothing on the bus. A fork holds another name and proof, so it is refused. A session whose launcher and bus client come from different releases may be refused too, with what to do: end it and start it again. Ask AI and `ab-agy` sessions are refused.
- The startup prompt is not replayed, now or by any later restart of that launcher: positional prompts and OpenCode's `--prompt` (also `-p` or `-cp` since 2.6.3) are dropped, and every other argument stays. When an argument may be either an option's value or the prompt, the reset is refused before anything stops. This covers an unknown option followed by a value, and a second argument after Codex's `-i`. Start with `--option=value`.
- Renames and forks wait until the reset is done.
- A message delivered before the commit stays in the old conversation. Codex and OpenCode stop delivery at the commit; any later message stays queued for the name. Claude's new face takes the name over once the old face has let go. That takes up to ten seconds, after which the launcher warns and starts anyway. Codex delivery resumes once the new TUI opens its thread, and the retired thread is never bound again.
- The optional reason is shown only on the launcher's terminal, as one line of up to 200 characters with control characters removed. Nothing is injected into the new conversation.
- A failed step puts the binding and the session file back. The launcher prints `reset of <name> FAILED …; resuming the previous session <id>, not a new one` in red and resumes that conversation. The session's own answer said the reset was accepted; only the terminal reports the failure.

### Reset to another account

`ab_reset` with `account` (an integer, 1 to 5) starts the new `ab-claude` conversation on that Claude account.

| | |
|---|---|
| Home | The account's [home](#smart-launchers) from the launcher's original one, with the account's digit appended; account 1 is the original itself. The original is whatever `CLAUDE_CONFIG_DIR` was before the launcher's own `-N`; without `-N`, an inherited `<dir>/.claudeN` is read as `<dir>/.claude` on account N, and `~/.claude` as the default home, which leaves `CLAUDE_CONFIG_DIR` unset. So `-N` on `CLAUDE_CONFIG_DIR=~/.claude3` makes `~/.claude3N`, as at start; a reset never appends to the current account's home |
| Refused before anything stops | Any runtime but `ab-claude`, Ask AI, a number outside 1 to 5, an account home that does not exist. The launcher creates no home and logs nothing in: start `ab-claude -N` there once. A home that exists but was never logged in opens at Claude's login screen |
| Moves with it | `CLAUDE_CONFIG_DIR`; `REALTY_ACCOUNT` and `RG_ACCOUNT` when they read `claude-N`; a trailing `, account claude-N` in the description, in the record and the session; the tab glyph. The channel plugin is installed in the new home, and the launch folder is trusted there, before the new conversation starts |
| Kept | Every other description, name, tags, title, tab label, directory and flag |
| Later runs | A crash restart or a reset without `account` stays on the new account. A new launcher start uses its own `-N` and lists only that home's sessions: started with the old `-N`, it resumes the conversation from before the reset. Start the next one with the new account's `-N` |

- The launcher prints `<name> reset (<reason>): new session <id>, was <old>, account N → M: <home>`.
- The account changes only after the old session's reader has let go of the name. If it still reads after ten seconds, the reset fails and changes nothing; a reset without `account` warns and goes on instead.
- A step that fails, such as the plugin install, the description update or the new session's binding, puts the home, variables, description and glyph back. The previous conversation then resumes on the previous account.
- The launcher puts `AGENT_BUS_RESET_ACCOUNT=1` in the session's environment. A face without it refuses an account, so a launcher that cannot switch never resets silently on the same account. The launcher's control endpoint refuses a field it does not know.
- The login itself is not checked: a home holds whichever login was made there.

## Session tags

- All four launchers accept repeatable `--tag a,b` options to group session records for `agent-bus ls --tag review` and `agent-bus call --tagged review 'check progress'`.
- The [record tag grammar](03-records.md#tags) applies: valid labels are deduplicated and sorted; invalid, reserved or empty comma-separated labels are refused. The standalone empty option below clears the custom set.

```sh
ab-codex --tag review,billing --tag release-notes
```

- Without `--tag`, a resumed session keeps its stored tags, including web edits.
- An explicit option replaces the custom set; `--tag ''` alone clears custom tags.
- The `ai-cli` tag, runtime tag (`claude`, `codex`, `opencode` or `agy`) and the record's Personal classification stay.
- Rename, crash restart and MCP re-registration keep tags.
- Options after `--` belong to the runtime and are not parsed by the launcher.

## Restart after a crash

`ab-claude`, `ab-codex`, `ab-opencode` and `ab-agy` accept `--restart`
(default 30 seconds), `--restart=10` (seconds) or `--restart=2m` (minutes).
- Use a positive whole number; other timeout forms are refused.
- The flag belongs to the launcher and is not passed to the runtime. After `--`, it is a runtime argument and is left untouched.

- A nonzero exit or signal such as SIGSEGV restarts only the foreground TUI after the wait.
- The launcher prints `<name> exited (<code or signal>); restarting in 30s (attempt 1/10) — Ctrl-C to stop` (with the current wait and attempt).
- Each short-lived failure doubles the wait, capped at five minutes, including the first requested delay.
- After ten consecutive runs that fail before staying alive for 60 seconds, the launcher stops with a named crash-loop error.
- A run lasting at least 60 seconds resets the count and backoff; waiting does not.
- The launcher preserves the original user arguments and resumes the same session, without the startup prompt. An argument that may be either an option's value or the prompt is given again.
- With no bus configured, `ab-claude` continues the directory's newest transcript, including one the crashed run started.
- The bus name, record and local binding locks stay reserved during the wait; a conflicting live name is refused.
- Ctrl-C during the wait ends the launcher and releases its locks normally.

Exit 0 means the user quit: it never restarts. Codex's App Server and OpenCode's
server are reused, not restarted; a server exit still ends the launcher with
its existing error, including during the wait. Without `--restart`, exit
behaviour is unchanged.

## Explicit session rename

With an `ab-*` launcher, `ab_rename(name)` changes the runtime session title and bus address together.
- Codex and OpenCode use their own session APIs; Claude appends its existing title metadata.
- Without a name, the launcher reads the runtime's current title immediately.
- Without a launcher, a bare MCP face holding only its agent's credential refuses a named rename and changes nothing, because the new address is its User's record: renaming is for `ab-*` sessions only.

- The launcher owns the transition: claim a unique address as the launching account, acquire its credential, update the runtime title, stop the old inbox reader, persist the new session binding and private environment, then read the new inbox.
- All MCP clients read that shared identity before tool calls.
- Concurrent rename and metadata refresh operations are serialized; repeated renames reuse the selected address.
- A now-unneeded collision suffix may be removed when the base address becomes available.

- After a rename, the replacement pusher retries a still-held read with backoff for at most ten seconds, because client cancellation can finish before the daemon releases its waiter.
- If another reader still holds the address, push stops with a loud `push inactive` diagnostic naming it; it never takes over that reader.
- An ordinary startup still refuses a competing reader immediately.

- The old address is removed only when idle; queued messages stay in a retained inbox and the tool reports it.
- A failed runtime rename releases the new claim and keeps the previous identity.
- An explicit `AGENT_BUS_NAME` pins the address and refuses this operation.
- Older running launchers must be restarted; their MCP face must not change addresses independently.

The internal control listener binds loopback and requires a random credential.

- The control token lets the session's own children rename, fork or [reset](#reset) this session; it grants nothing beyond the session's bus token, which they already hold.
- It does not accept an arbitrary principal or expose the owner's bus credential.

### The session's shell after a rename

In a session's shell `agent-bus` has the same name as the session's bus tools: its current name, also after a rename.

- With Codex and OpenCode, a second conversation or a fork in the same start shares that name.
- With Claude, a fork's bus tools have a name of their own, but its shell has its parent's name.
- The runtime carries `AGENT_BUS_SESSION_FILE`, the private file the launcher rewrites on a rename. For `ab-codex` and `ab-opencode` their server carries it, with the bus address and no token.
- When it is set, the CLI takes its token, name, address and TLS pin from that file, never from the environment the runtime started with.
- A file that cannot be read refuses the call and names the file; the CLI never falls back to the environment's identity.
- A call that names another address, by `--addr` or `AGENT_BUS_ADDR`, is refused before anything is sent, so the session's token reaches its own bus alone. This needs a CLI of version 1.0.62 or later.
- After another session has taken the name over (`--take-over`), `agent-bus` in the old session's shell refuses every call and names the session file. That holds when both sessions use the same state directory (`XDG_STATE_HOME`); a take-over from another one leaves the old shell as it was. A command that was already running then goes on under the name, such as `agent-bus consume --follow`: stop it yourself.
- The addresses are compared as written: another spelling of the same bus is refused too, and the refusal shows both.
- For a one-off call as your User: `env -u AGENT_BUS_SESSION_FILE -u AGENT_BUS_TOKEN agent-bus …`. If the session reaches its bus over the shared socket or a network address, put `AGENT_BUS_TOKEN=<your token>` before `env` and leave out `-u AGENT_BUS_TOKEN`. An `AGENT_BUS_ADDR` that you have set still says which bus it reaches; if you pin that bus's certificate, set its `AGENT_BUS_TLS_FINGERPRINT` too.
- A program with a client library that shall act as **you** needs `-u AGENT_BUS_NAME` as well: it expects the caller to have that name. For one that shall act as the **session**, see [below](#a-program-with-a-client-library).
- For a one-off call on another bus: `AGENT_BUS_TOKEN=<its token> env -u AGENT_BUS_SESSION_FILE agent-bus --addr=<bus> …`. Over HTTPS, set that bus's own `AGENT_BUS_TLS_FINGERPRINT` there too.
- Always give another bus its own login, as in that line, or for a program of your own with `env -u AGENT_BUS_NAME AGENT_BUS_TOKEN=<its token> AGENT_BUS_ADDR=<bus> <program>`. For the session's login, `agent-bus` and the client libraries refuse another bus ([below](#a-program-with-a-client-library)).
- A refusal for lack of rights says which name the call was made in. No refusal of `agent-bus` there prints a command for acting as you: that is for you to decide.
- An [Ask AI](user/ask-ai.md#what-it-can-do-and-what-that-means) session in Codex or OpenCode acts as you, and so does its shell.
- A launcher started in a Codex or OpenCode session's shell is yours: it gets a session of its own. That works on your account's own socket; on any other address it asks for a token.
- In an `ab-claude` or `ab-agy` session's shell, start it with `env -u AGENT_BUS_SESSION_FILE -u AGENT_BUS_TOKEN -u AGENT_BUS_NAME ab-claude`, and it is yours in the same way. On any other address than your account's own socket, set `AGENT_BUS_TOKEN=<your token>` there instead of taking it out.
- A script run by `agent-bus run` never receives the variable, and receives a token only as its agent's own, with [`--pass-token`](06-dedicated-runner.md#calls-the-script-makes).

What succeeds there, but differs from a shell of your own:

| Command | In the session's shell |
|---|---|
| `register` | The new record belongs to you, not to the session, and the session cannot manage or remove it |
| `token '<current name>'` | Prints the session's token. Without a name that holds on your account's own socket only; elsewhere it asks for your login account |
| `send`, `call` | The session is the sender, and answers come to it |
| `lock`, `try-lock` | The session holds the lock |
| `ls`, `schedule list`, `status` | Shows what the session may see |

`consume` is refused while the session's bus tools read its inbox. `run` with a new name is refused, after it has registered the name: the record is yours, and stays until you remove it.

In every session's shell `AGENT_BUS_ADDR` is set for other programs too:

- `agent-bus-admin` refuses to administer the installed node when the address is not the node's shared socket, as with your account's own socket. Use `env -u AGENT_BUS_ADDR agent-bus-admin …`.
- [A program with a client library](#a-program-with-a-client-library) takes the address, but does not read the session file.

With Codex and OpenCode, two settings of yours matter:

- Codex's `shell_environment_policy` can keep the variables from the shell. With `inherit = "core"`, `agent-bus` there acts as you. A policy that drops the address alone makes every call refuse.
- OpenCode's server passes them to everything it starts. An MCP server of your own that calls `agent-bus` acts as the session.

#### A program with a client library

What such a program acts as when you start it in a session's shell:

| Session | It acts as |
|---|---|
| `ab-codex`, `ab-opencode` | You, on your account's own socket. On any other address it needs a token |
| `ab-claude`, `ab-agy` | The session, until a rename. Then the library refuses, until a [reset](#reset) or a restart after a crash starts the AI program again |

In an `ab-claude` or `ab-agy` session's shell the launcher also sets `AGENT_BUS_TOKEN_BUS`: the token's SHA-256 and the address of the session's bus.

- A library that is about to send that token to another address refuses before anything is sent, also when the program gives the token or the address itself. So do `agent-bus` without the session file and an `ab-*` launcher.
- The addresses are compared as written, and the refusal shows both. Keep the session's `AGENT_BUS_ADDR` set: the address that a library finds without it can be another spelling, and is refused too. For another bus, give that bus's own token.
- A program with an older copy of a library doesn't check.

After a rename, start it with `AGENT_BUS_NAME='<current name>' AGENT_BUS_TOKEN="$(agent-bus token '<current name>')"` before the command. With the Rust library, give the name in your program: it doesn't read `AGENT_BUS_NAME`.

Stop such a program before a rename, and start it again after it. The rename ends its token:

- Over the shared socket or a network address, its calls are refused.
- On your account's own socket it goes on **as you**, without an error.

After another session has taken the name over (`--take-over`), end the old one: a program with a client library in its shell still acts under that name.

## Running the launchers

OpenCode executable selection honors `OPENCODE_BIN`, then tries
`~/.local/bin/opencode`, then searches `PATH`. This preserves user-wrapper
settings even when an interactive shell function hides a system executable.
An explicit override that cannot run is an error, not a fallback.

- Run the installed `ab-claude`, `ab-codex`, `ab-opencode` or `ab-agy`.
- The selected runtime must be installed. In a checkout, the [`old` launcher](#which-launcher-starts) also needs Bun.
- Local socket discovery needs no environment setup; explicit addresses and tokens use the [face environment](../src/mcp/README.md#environment).

- The launcher registers the session as its owner, obtains the session's own token and passes only that credential to its tools.
- On a mapped user socket, it switches to the shared listener for session calls and verifies the resulting identity.
- Runtime configuration is temporary.
- Claude's channel uses the installed marketplace plugin; see [one-time setup](#claude-channel-plugin).
- A plain Claude session without launcher identity has no bus face to serve.
- Per-runtime executable overrides and state paths are described by each launcher's help output.

- With a bus, the launcher runs the server of a Codex or OpenCode session itself. It refuses what would go past that server:
  - Codex: `--remote`, `--remote-auth-token-env`, `--worktree`, `--profile` and `--approve-for-me`.
  - OpenCode: `--server`, `--standalone`, `--fork` and commands such as `serve` and `run`.
- With no bus configured it passes these on, behind the `resume --last` or `--continue` that it adds itself. `--restart` repeats an OpenCode command as you gave it.
- `ab-codex` never takes `fork` or `exec`: start `codex` itself for them.
- Without `HOME`, as under cron, a launcher takes the home directory of the account it runs as, and sets `HOME` to it for the session.
- After an uncatchable launcher kill, stale lock directories may need removal from its state directory after checking the recorded PID is dead.
- Resuming the same saved session binding from copied state on different hosts is not coordinated by the local session locks; default state stays on its launching host.

### Which launcher starts

`AB_LAUNCHER` chooses the launcher for one start, for example `AB_LAUNCHER=new ab-claude`:

| Value | What starts |
|---|---|
| `old` | The TypeScript launcher |
| `new` | The launcher inside `agent-bus`, from the same installation. On Linux only; a Mac refuses it |

Without the variable:

- `ab-claude` starts `new` on Linux and `old` on a Mac.

- `ab-codex` starts `new` on Linux and `old` on a Mac.

- `ab-opencode` starts `new` on Linux and `old` on a Mac.

- `ab-agy` starts `new` on Linux and `old` on a Mac.

Ask AI always uses `old`.

- Both use the same names and sessions. To change over, or to go back, start the session again with the other value.
- Programs started inside the session inherit the variable.
- `new` never falls back to `old` by itself.
- `new` takes the `agent-bus` on `PATH` for the bus tools. When that one is missing, older than the launcher or does not answer within 15 seconds, the session uses the launcher's own `agent-bus` instead, in its shell too. If it passed one over, it says why.
- In a source checkout, `new` stops when the installed Claude plugin does not know the light client, and prints the commands that update it.

`new` always uses the [light client](#light-client), so that client's limits hold for every session.

- With a Codex older than 0.151.0, `ab-codex` does not start: update Codex.
- With Codex 0.151 to 0.153 it starts with a warning. That Codex keeps a conversation open for 30 minutes after you leave it. If you go back to it with `/resume` in that time, messages still go to the other one.

`new` takes an HTTP proxy and own certificates from the environment, for the bus, cards and Services, each session its own:

| Variable | Rule |
|---|---|
| `HTTP_PROXY`, `HTTPS_PROXY` | the proxy for `http` and for `https` addresses; the lower-case name goes first |
| `ALL_PROXY` | for an address whose own variable is not set |
| `NO_PROXY` | what goes direct, by commas: a host with everything under it, an address, a network such as `10.0.0.0/8`, or `*`. A host or an address can have a port, a network cannot |
| `SSL_CERT_FILE`, `NODE_EXTRA_CA_CERTS` | a file of certificates to trust beside the system's |

- This machine's own addresses never go through a proxy, whatever is set.
- A SOCKS proxy or a proxy address that cannot be read stops the start when the way to the bus needs that proxy. So does a certificate file that cannot be read, for an `https` bus without a fingerprint. A card or Service that needs one of them fails when it is read, the others go on. The message names the variable and never shows a proxy's address.
- A host with letters outside ASCII goes through a proxy only in its `xn--` form. In its own letters it is refused, with a hint to write that form.
- They count from the session's start. To change one, start the session again.
- With `AGENT_BUS_TLS_FINGERPRINT` set, the proxy for an `https` bus must be an `http://` one. Another stops the start.
- `agent-bus` typed in the session's shell uses no proxy for an `https` bus, does not take `ALL_PROXY` for an `http` one, and does not read `NODE_EXTRA_CA_CERTS`. The session's own bus tools do all three.

## Claude channel plugin

The plugin is installed per Claude account (`CLAUDE_CONFIG_DIR` or `-2` to `-5`
selects an alternate account). `ab-claude` installs it into that home when
missing and stops if installation fails. Start with `ab-claude`; no source
checkout or manual marketplace path is needed.

- After updating the package, refresh it with `claude plugin update agent-bus@agent-bus-local`.
- If an older launcher registered a local MCP server named `agent-bus`, remove that old definition once from each affected launch directory: `claude mcp remove --scope local agent-bus`.
- Keep other servers and scopes.
- The plugin provides that server; loading both would create competing readers.

- `ab-claude` always passes `--channels plugin:agent-bus@agent-bus-local`; file tools retain their [approval rules](03-records-kv.md#file-tool-approval).
- It never uses or falls back to the development channel flag, and never answers a confirmation dialog.
- The plugin gets its face path and private session environment from the launcher; persistent plugin files contain no bus token, name or socket.
- Other runtimes are unchanged.

### Allowlist warning

| Startup shows | Cause | Fix |
|---|---|---|
| `plugin:agent-bus@agent-bus-local · not on the approved channels allowlist`; tools work, nothing is pushed | The effective policy has no entry for `agent-bus-local`, so Anthropic's default channel list applies | Add the allowlist to the managed policy: [API-key accounts](#api-key-accounts) or [Team and Enterprise](#team-and-enterprise-administration) |

- While the warning shows, or whenever a message does not appear, have the session call `ab_consume` with no arguments: it returns [what was pushed](#pushed-messages-kept).

### API-key accounts

A Console or API-key account has no org policy: its `remote-settings.json` is
`{}`. Put the allowlist in the host policy, then start a fresh `ab-claude`:

```sh
sudo tee /etc/claude-code/managed-settings.json <<'JSON'
{
  "channelsEnabled": true,
  "allowedChannelPlugins": [{"marketplace":"agent-bus-local", "plugin":"agent-bus"}]
}
JSON
sudo chmod 0644 /etc/claude-code/managed-settings.json
```

- Merge into an existing file rather than overwriting it.
- The file is host-wide. Team accounts on the host keep their server-managed policy, which wins over it.
- If the API org later publishes server-managed settings, they override this file; move the allowlist there.
- The same list rule applies as below: include any official channel plugins you use.

### Team and Enterprise administration

The org Owner enables **Organization settings → Claude Code → Channels**.
In the effective managed policy, merge these keys, retaining other settings:

```json
{
  "channelsEnabled": true,
  "allowedChannelPlugins": [{"marketplace":"agent-bus-local", "plugin":"agent-bus"}]
}
```

On a Linux host without a higher managed source, use root-owned
`/etc/claude-code/managed-settings.json` (0644); back up an existing file and
merge it. `allowedChannelPlugins` **replaces Anthropic's default channel list**;
organizations using official channel plugins must include those entries too.

- Server-managed policy wins over the host file by default, even for keys it leaves unset.
- An org Owner must then merge the allowlist in **Organization settings → Claude Code → Managed settings** on claude.ai.
- Restart the session after the policy refresh.
- Do not edit the local remote-settings cache or use a development flag to bypass policy.
- See the official [channel controls](https://code.claude.com/docs/en/channels#enterprise-controls) and [managed-source order](https://code.claude.com/docs/en/managed-settings#how-claude-code-combines-managed-sources).

- A visible channel warning means push is unavailable even if MCP tools connect.
- If the cached org policy is stale, start a fresh Claude session: startup refetches `~/.claude/remote-settings.json`.
- Confirm that it contains the allowlist; do not edit that cache.
- Enabling Channels alone is insufficient when the private plugin is not allowlisted.
- First-use workspace trust is separate from channel approval; see [smart launchers](#smart-launchers).

### Pushed messages kept

Claude Code does not tell the plugin whether the session listens to its channel. A session that does not listen can still fetch what was pushed to it.

| | |
|---|---|
| First read | 2 seconds after Claude Code connects the plugin. Until then messages wait in the inbox |
| Kept | The last 20 pushed messages, up to 256 KB together, in the memory of that session's plugin process. A larger message is not kept |
| Fetch | `ab_consume` with no arguments returns the oldest kept message and says how many are left. It begins `already pushed at <time>, id <id>; ignore it if you've seen it` |
| Once | A message is returned one time, to that session only, and only when it asks. Nothing goes back to the inbox, so the bus still hands each message over [once](04-messaging.md#one-reader-per-inbox) |
| Ends | The first `ab_reply` or `ab_receipt` naming a pushed message that was not fetched shows that the session listens. The list is emptied and nothing more is kept |
| Lost | When the plugin process ends: session exit, resume or an `/mcp` reconnect |

- Not confirmed: this fetch when the account's own policy refuses the channel, the case of the [allowlist warning](#allowlist-warning). It is expected to behave like any session that does not listen: tools work and `ab_consume` returns the kept messages.
- The keeping also ends when the session answers a message id it learned elsewhere, and it does not start again if Claude Code stops listening later in the same run; a new plugin process keeps again.

## Light client

With the light client a session runs a small connector instead of a full bus client of its own, and one background process of your account serves all such sessions of the same release.

- The [`new` launcher](#which-launcher-starts) always uses it.
- The `old` launcher uses the full client. `ab-claude` takes the light one with `AGENT_BUS_LIGHT=1`:

```sh
AB_LAUNCHER=old AGENT_BUS_LIGHT=1 ab-claude
```

For `AGENT_BUS_LIGHT`:

- It counts for this one start. Without it nothing changes, and an `ab-claude` started inside the session does not get it. A plain `claude` started there does.
- It needs `1` as the value, `agent-bus` on `PATH` in the launcher's own version, and an installed plugin that knows it. Otherwise the launcher says so and uses the usual client.
- No other launcher takes it. An Ask AI session always uses the usual client.
- If the connector cannot start or stops, the launcher [says so in the terminal](#runtime-isolation-and-recovery).
- To go back, restart the session without the variable.

| Limit | What happens |
|---|---|
| Background process | After an update, start a session again with its launcher to be sure it gets the new version. Each leaves a minute after its last session. If it holds a message whose delivery was never confirmed, it stays for up to an hour |
| Planned stop | It gives work in hand at most 30 seconds, then cuts it off |
| Rename | It waits up to 15 seconds for a message that is being delivered; if that takes longer, nothing is renamed and the message still arrives. A call still running goes on under the old name and is answered. An `ab_lock` that still waits is ended and says so. A call still running 5 seconds later is cut, and its outcome is reported as unknown, if the rename fails, leaves the address as it is, or the session cannot connect under the new name by then |
| Redirecting Service | A redirect to another scheme, host or port is refused, `http` to `https` included. Put the final address in the Service's record |
| Private certificate authority | Under the `old` launcher only: an `https` card or Service signed by one needs that authority in the system's certificate store. The light client reads no `SSL_CERT_FILE` or `NODE_EXTRA_CA_CERTS`; the usual client needs one of them, because it does not read the system's store |
| HTTP proxy | Under the `old` launcher only: the light client uses none: not for the bus, a card or a Service. The usual client takes `HTTP_PROXY` and the like from the environment, except for [this machine's own addresses](#smart-launchers) |
| Inbox that may not be read | A refused read is tried again every 30 minutes. The usual client tries again only while its user is suspended |

## Runtime isolation and recovery

Session control is private to its OS account. Launcher-owned Codex and OpenCode servers use per-run credentials over TCP. Codex inside Herdr on Linux uses a Unix socket in a directory private to the launching user. Launcher rename control requires its own capability.

<details>
<summary>Credentials and limits</summary>

- Codex uses native capability-token authentication before WebSocket upgrade on TCP.
- Its token file is private inside the launcher's private run directory; the pusher supplies an Authorization header and the TUI reads its token from an environment variable.
- It requires a runtime supporting `--ws-auth capability-token` and `--remote-auth-token-env`; unsupported versions fail startup, with no unauthenticated fallback.
- OpenCode uses its native server password.
- Before sending a TCP credential, the launcher verifies that the listening socket belongs to its spawned runtime or a descendant, using Linux `/proc` or `lsof` and `ps` on other systems. An unknown or foreign owner causes a startup error before any authenticated probe.
- Malformed session listings are refused by name rather than treated as empty history.
- Secrets never appear in launcher-supplied command-line arguments.
- Root and processes already running as the same OS account are outside this account boundary.
- If the runtime exits, an in-flight or immediate next request can reach a process that rebinds its freed port before the exit notification ends the session.

</details>

The launcher reports recovery or the action needed to reconnect. `<name>` is the session's bus name, `<dir>` its folder and `<id>` its runtime session:

| Failure | What the session does, `AB_LAUNCHER=new` | `old`, where it differs |
|---|---|---|
| Graceful daemon restart; bus-child crash | Stays open and resumes by itself, under the same name and runtime session: push keeps asking after a short backoff, each tool call is its own request, and names and credentials are durable | |
| MCP face dies under Codex or OpenCode | Once nobody has read `<name>` for 45 s, the launcher prints `nobody reads <name>; its messages wait, and its bus tools are started again`, marks the tab 🔇 and asks the runtime for new bus tools. Messages stay queued. When the name is read again it prints `<name> is read again; its messages arrive` | At once it reports the bus tools inactive (`the agent-bus MCP server of this session stopped…`) and stops push, restarts the face through the runtime, and reports `the agent-bus MCP server is back; bus delivery resumed` |
| MCP face dies under Claude | Once nobody has read `<name>` for 45 s: `nobody reads <name>; its messages wait, and this session may have no bus tools: type /mcp and connect agent-bus, or start again in <dir> to go on with this session, or resume it there with` `ab-claude --resume <id>`, and the tab is marked 🔇. Claude owns its MCP servers, so the launcher starts none | At once it reports tools and channel inactive and says to type `/mcp`, select agent-bus and choose Reconnect |
| Claude never starts the face, or lets it go and does not start it again | The same line after 45 s with no reader | After 20 s with no running face, it prints `NO BUS` with the `/mcp` and resume steps, names the face's program when `PATH` has none that can run, and marks the tab 🔇; both clear when a face runs |
| Codex or OpenCode tools still unread 45 s after they were started again | `nobody reads <name>; its messages wait, and this session may have no bus tools: start again in <dir> to go on with this session, or resume it there with` `ab-codex resume <id>` or `ab-opencode --session <id>`. A runtime that refuses the call first prints `the bus tools are not started again: <why>` | The resume command, once the face has been down for 20 s with push inactive |
| Codex App Server or OpenCode server dies | The session ends with exit code 1: `the server behind this session has stopped; start again in <dir> to go on with this session, or resume it there with` `ab-codex resume <id>` or `ab-opencode --session <id>`. That reopens the same session under the same name | It prints `resume this session with` `ab-codex resume <id>` or `ab-opencode --session <id>` `in <dir>` |

<details>
<summary>How a lost face is noticed</summary>

- `new` watches the bus, not the faces: every 5 s it asks whether `<name>` has a reader. While it holds a message for the session it counts the name as read; while the bus does not answer, the 45 s start again. Each line is said once, until the name is read again.
- `old` watches the faces, as below.
- The face runs under the runtime, not the launcher, and no runtime reports its death or restarts it unasked.
- Each face leaves a mark in the launcher's private run directory and clears it when its runtime lets it go; a mark whose process is gone is a face that died.
- A face Claude never starts, or lets go and never restarts, leaves no dead mark, so for Claude the launcher also counts running faces: none for 20 s, from start or since one last ran, is the alarm.
- Codex restarts it on `config/mcpServer/reload`, OpenCode on an MCP disconnect and connect.

</details>

- This adds no replay or exactly-once guarantee: [consumption](04-messaging.md#one-reader-per-inbox) and [queue checkpoints](04-messaging.md#durability) retain their loss boundaries.
- A message consumed at the moment of a failure may be lost, and after a crash one consumed since the last flush may arrive again under its own `message_id`.
- `ab-codex`, `ab-opencode` and `ab-agy` hold a message only in memory until the conversation has it. When the session ends with one that the conversation did not take, or did not answer for within 2 s, the launcher prints its id and sender, never its body, as "may not have been delivered". Who gets it then depends on [the launcher](#which-launcher-starts):
  - `new`: the next session of that name, with a word that it may have been shown already. When that session starts with `old`, the message comes after a minute or two and without that word.
  - `old`: nobody. Ask its sender to send it again.
- With `ab-claude`, a message that Claude was handed and had not read when it ended can be lost, with either launcher. Ask its sender to send it again.

### Read-only review

For a strict Claude reviewer, forward sandbox settings and a quoted tool deny
list through the launcher; follow [Read-only reviewer session](user/ai-cli.md#read-only-reviewer-session).
