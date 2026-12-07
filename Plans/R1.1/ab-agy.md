# Antigravity CLI launcher (`ab-agy`)

📌 **TL;DR:** Add `ab-agy` beside `ab-claude`, `ab-codex` and `ab-opencode` so a live Antigravity CLI (`agy`) session holds a bus name, loads the bus MCP tools and receives pushed messages without polling. Push runs in the launcher via Antigravity's local Language Server (`agentapi send-message` and `ConversationService`), bound by a `SessionStart` hook handoff. Tracked in [№AGY1](TODO.md#post-11-antigravity-cli-launcher); [№Q473](QUESTIONS.md#Q473) is settled (launcher only, no Ask AI); [№Q474](QUESTIONS.md#Q474) glyph is a recommendation: 🪐 amber/gold.

## Why `ab-agy`

`ab-claude`, `ab-codex` and `ab-opencode` each push incoming bus messages through their runtime's native adapter ([adapters](../../docs/06-launchers.md#adapters)). `agy` is not yet supported, so an Antigravity CLI session can only pull via MCP and cannot wake on an incoming bus message.

## Native `agy` primitives

| Capability | Native `agy` mechanism |
|---|---|
| Message injection | `agy agentapi send-message` (wrapped as `agentapi`) targets a conversation ID against the session's local Language Server (`ANTIGRAVITY_LS_ADDRESS` + `ANTIGRAVITY_CSRF_TOKEN`), waking an idle session or queuing into an active turn |
| Session metadata and rename | Local `ConversationService` (`GetConversation`, `UpdateConversation`, `ListConversations`) on the same Language Server |
| MCP tools | Plugin bundle (`mcp_config.json`) under `~/.gemini/config/plugins/` |
| Lifecycle hooks | Plugin `hooks.json` (`SessionStart`, `PreToolUse`, `PostToolUse`, `Stop`, command hooks) receiving the session's conversation ID on stdin |
| Session-only policy | `agy --settings` applies settings for one launch without writing `~/.gemini/antigravity-cli/settings.json`; `--mode auto` / `--dangerously-skip-permissions` enforce automatic execution |
| Resume | `agy --conversation <id>` (`-r`, `--resume`), `--continue` (`-c`), `agy conversations list` |
| Headless / Ask AI | `agy acp` (Agent Client Protocol stdio server) or `agy -p --input-format stream-json --output-format stream-json` |

## Proposed architecture

Mirror the launcher-owned push model used by `ab-codex` and `ab-opencode` ([smart launchers](../../docs/06-launchers.md#smart-launchers)):

| Component | Role |
|---|---|
| `ab-agy` wrapper + `launcher.ts` (`runtime === "agy"`) | Resolves bus identity, starts the local control endpoint, ensures the `agent-bus` plugin is installed, launches `agy` in automatic mode with ephemeral `--settings` pre-approving the bus MCP tools |
| `agent-bus` plugin (`mcp_config.json`) | Runs the existing MCP face in tools-only mode (`AGENT_BUS_PUSH=off`), reading session credentials from `AGENT_BUS_SESSION_FILE` |
| `agent-bus` plugin (`hooks.json`) | `SessionStart` hook posts the session's `conversationId`, `ANTIGRAVITY_LS_ADDRESS` and `ANTIGRAVITY_CSRF_TOKEN` to the launcher's bearer-protected control endpoint; `Stop` / `PreToolUse` hooks drive terminal state markers ([terminal appearance](../../docs/06-launchers.md#terminal-appearance)) |
| Push adapter (in launcher) | Once bound by `SessionStart`, runs `startPush()` and delivers each bus envelope via `agy agentapi send-message` (as an agent message, never `--as-user`); polls `ConversationService` for title sync and handles `ab_rename` via `UpdateConversation` |

### Why launcher-owned push over alternatives

- 🚫 Push inside the MCP server (like `ab-claude`) — fails if `agy` does not expose `ANTIGRAVITY_LS_ADDRESS` / `ANTIGRAVITY_CONVERSATION_ID` to MCP subprocesses, and keeps `ConversationService` out of the launcher
- 🚫 Antigravity `sidecar.json` — sidecars are global or plugin-scoped rather than 1:1 per terminal launcher invocation, making per-tab session file binding and teardown brittle
- 🚫 `agy acp` / `stream-json` for interactive `ab-agy` — non-interactive (no TUI); reserve for a future Ask AI / headless runtime ([№Q473](QUESTIONS.md#Q473))

## Spike results (2026-12-07, `agy` `cli-1.5.25`)

Verified against the installed `agy` binary in a clean environment:

1. **Hook environment (blocker for zero-turn push):** a `SessionStart` command hook receives `conversationId` on stdin and inherits `AGENT_BUS_CONTROL_ADDR` / `AGENT_BUS_CONTROL_TOKEN`, but does **not** receive `ANTIGRAVITY_LS_ADDRESS` or `ANTIGRAVITY_CSRF_TOKEN`. Interactive `agy` CLI also does not launch `~/.gemini/config/sidecars/`. Only `run_command` tool calls receive `ANTIGRAVITY_LS_ADDRESS` and `ANTIGRAVITY_CSRF_TOKEN`.
2. **MCP environment inheritance (passed):** a plugin-launched MCP server (`mcp_config.json`) inherits `AGENT_BUS_SESSION_FILE`, `AGENT_BUS_MCP_ENTRY`, `AGENT_BUS_CONTROL_ADDR` and `AGENT_BUS_CONTROL_TOKEN`.
3. **Tool approval and automatic mode (passed with adjustment):** `--mode auto` is not available on all accounts (`warning: --mode auto is not available for this account`); `--dangerously-skip-permissions` works universally. Ephemeral `--settings '{"permissions":{"allow":["mcp(agent-bus_agent-bus/*)"]}}'` pre-approves plugin MCP tools without modifying `~/.gemini/antigravity-cli/settings.json`; plugin MCP servers are namespaced as `<plugin>_<server>` (`agent-bus_agent-bus`).
4. **Title callback (passed):** `--settings` `"title": {"type":"command", ...}` runs with live JSON on stdin (`agent_state`, `conversation_id`, `cwd`, `model`).

### Push options after the spike

Because `ANTIGRAVITY_LS_ADDRESS` and `ANTIGRAVITY_CSRF_TOKEN` are only exposed to `run_command` in `agy` `cli-1.5.25`:

- **Bootstrap handoff (`-i`):** `ab-agy` launches `agy -i` with a one-line startup prompt that runs one shell command to POST `ANTIGRAVITY_LS_ADDRESS`, `ANTIGRAVITY_CSRF_TOKEN` and `ANTIGRAVITY_CONVERSATION_ID` to `AGENT_BUS_CONTROL_ADDR`. Costs one small startup turn, then push (`agy agentapi send-message`) and `ConversationService` work for the rest of the session.
- **Pull-only until `agy` exposes LS env to hooks/sidecars:** `ab-agy` ships identity, resume, terminal title and all `ab_*` MCP tools with zero startup turn; the session polls with `ab_consume` until `agy` CLI passes LS env to hooks or enables CLI sidecars.
