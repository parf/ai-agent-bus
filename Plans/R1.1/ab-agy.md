# Antigravity CLI launcher (`ab-agy`)

📌 **TL;DR:** Add `ab-agy` beside `ab-claude`, `ab-codex` and `ab-opencode` so a live Antigravity CLI (`agy`) session holds a bus name, loads the bus MCP tools and receives pushed messages without polling. Push runs in the launcher via Antigravity's local Language Server (`agentapi send-message` and `ConversationService`), bound by a one-line `-i` bootstrap prompt that posts the session's Language Server handle to the launcher's bearer-protected `/bind` endpoint ([RD245](DECISIONS.md#recorded-decisions)). Tracked in [AGY1](TODO.md#post-11-antigravity-cli-launcher); [Q473](resolved.md#Q473) is settled (launcher only, no Ask AI; [RD244](DECISIONS.md#recorded-decisions)); The glyph is 🪐 (`-1`) / 🚀 (`-2`) with an amber/gold palette ([RD251](DECISIONS.md#recorded-decisions)).

## Why `ab-agy`

`ab-claude`, `ab-codex` and `ab-opencode` each push incoming bus messages through their runtime's native adapter ([adapters](../../docs/06-launchers.md#adapters)). Without `ab-agy`, an Antigravity CLI session can only pull via MCP and cannot wake on an incoming bus message.

## Native `agy` primitives

| Capability | Native `agy` mechanism |
|---|---|
| Message injection | `agy agentapi send-message` targets a conversation ID against the session's local Language Server, waking an idle session or queuing into an active turn |
| Session metadata and rename | Local `ConversationService` (`GetConversation`, `UpdateConversation`) on the same Language Server |
| MCP tools | Plugin bundle under `~/.gemini/config/plugins/` |
| Session-only policy | `agy --settings` applies settings for one launch without writing `~/.gemini/antigravity-cli/settings.json`; `--dangerously-skip-permissions` enforces automatic execution |
| Resume | `agy --conversation <id>` (`-r`, `--resume`), `agy conversations list` |
| Accounts | `-1` default home, `-2` sibling `~/.agy2` or `AGY_HOME` + `2`, set as `HOME`: separate config and sessions only. The login is shared: `agy` keeps its OAuth token in the OS keyring as one fixed item (service `gemini`, user `antigravity`), so every home signs in as the same account and `-2` warns about it |
| Third-party models | `agy models` lists available models; `--3p` selects the latest available Claude Sonnet model: the highest version wins first (parts compared as numbers), then effort medium > high > low, medium first as the balanced default for an unattended session; when `agy models` fails or lists no Claude Sonnet, it stops with the reason and asks for `--model`, never a fixed fallback id |
| Headless / Ask AI | `agy acp` or `agy -p` stream-json; deferred ([RD244](DECISIONS.md#recorded-decisions)) |

## Architecture

Mirror the launcher-owned push model used by `ab-codex` and `ab-opencode` ([smart launchers](../../docs/06-launchers.md#smart-launchers)):

| Component | Role |
|---|---|
| `ab-agy` wrapper + `launcher.ts` (`runtime === "agy"`) | Resolves bus identity, resumes the conversation bound to the bus name when no `-r`/`--fresh` is given (never auto-passing `--continue`), handles `-1`/`-2` accounts and `--3p` model selection, starts the local control endpoint, installs the `agent-bus` plugin, and launches `agy` in automatic mode with ephemeral `--settings` pre-approving the bus MCP tools |
| `agent-bus` plugin | Runs the existing MCP face in tools-only mode (`AGENT_BUS_PUSH=off`) inside `ab-agy` (and answers an empty-tool MCP handshake in plain `agy` sessions so they see no error); ships a bind helper script run once by the bootstrap `-i` prompt |
| Bootstrap `-i` + `/bind` handoff | The one-line startup prompt runs the plugin's bind script to POST the session's conversation ID and loopback Language Server handle to the launcher's bearer-protected `/bind` endpoint; the launcher validates and locks the conversation ID before swapping push |
| First-turn limit | `agy` gives plugin MCP tools only from a conversation's second turn, for every model, so the bootstrap turn has no bus tools. A push that arrives before that turn goes idle waits (polling `ConversationService` `GetConversation` `runState`, 0.5 s rising to 2 s, at most 60 s) and then goes in as a turn of its own, in order and once; later pushes go straight in. Only `RUN_STATE_IDLE` opens it: a missing or unknown state counts as running, with one warning. A failed state read or the cap warns once and delivers. A message held then is lost if the session quits during the hold; the launcher names it on exit, and persisting it is in [FUTURE](FUTURE.md#post-11) |
| Push adapter (in launcher) | Once bound, runs `startPush()` and delivers each bus envelope via `agy agentapi send-message --` (as an agent message, never `--as-user`), spilling bodies over the CLI argument ceiling to a private file; retries only pre-dial connection errors (never timeouts or post-acceptance failures); polls `ConversationService` for title sync and handles `ab_rename` via `UpdateConversation` |

### Why launcher-owned push with bootstrap handoff over alternatives

- 🚫 `SessionStart` command hook — in `agy` `cli-1.5.25`, hooks do not inherit the Language Server address or CSRF token; only `run_command` tool calls do
- 🚫 Push inside the MCP server (like `ab-claude`) — MCP subprocesses also do not receive the Language Server handle, and it keeps `ConversationService` out of the launcher
- 🚫 Antigravity sidecars — interactive `agy` CLI does not launch global sidecars, and sidecars are not 1:1 per terminal launcher invocation
- 🚫 `agy acp` / `stream-json` for interactive `ab-agy` — non-interactive (no TUI); deferred to a future Ask AI / headless follow-up ([RD244](DECISIONS.md#recorded-decisions))

## Spike results (2026-12-07, `agy` `cli-1.5.25`)

Verified against the installed `agy` binary in a clean environment:

1. **Hook environment:** a `SessionStart` command hook inherits launcher control variables, but does **not** receive the Language Server address or CSRF token. Interactive `agy` CLI also does not launch global sidecars. Only `run_command` tool calls receive the Language Server environment.
2. **MCP environment inheritance:** a plugin-launched MCP server inherits the launcher's session and control environment.
3. **Tool approval and automatic mode:** `--mode auto` is not available on all accounts; `--dangerously-skip-permissions` works universally. Ephemeral `--settings` pre-approves the namespaced plugin MCP tools (`agent-bus_agent-bus`) without modifying `~/.gemini/antigravity-cli/settings.json`.
4. **Bootstrap handoff:** launching with `-i` running the plugin's bind script costs one small startup turn, after which push delivery and `ConversationService` title sync/rename work for the rest of the session.
