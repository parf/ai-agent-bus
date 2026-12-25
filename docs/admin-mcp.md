# Admin MCP: your AI administers the bus, with exactly your rights

📌 **TL;DR:**
- **Problem:** adding an agent, rotating a secret or finding out why an agent is offline means knowing the commands.
- **Outcome:** ask your AI client in plain words; it does the work as you, and the bus applies your rights and nobody else's.
- **Start:** tell your AI agent "connect the agent-bus admin MCP" ([Try this first](#try-this-first)). Ask AI in the web face already has it.

## What it does

- 🧰 **Every admin task:** a tool for every administrative read and change the [capability list](../src/internal/capabilities/capabilities.json) offers an AI; the web face offers the same changes, with the same rules.
- ⚠️ **Asks before destroying:** a destructive tool, such as deactivating a user or replacing their SSH key, changes nothing unless the call repeats its target's name in `confirm`.
- 📋 **Guided prompts:** add an agent, create a mount, diagnose an offline agent, rotate a secret and set up a bundled agent.
- 🔐 **Only as you:** it holds no credential of its own; a request without your token is refused, and so is a token in the URL.

## Try this first

Ask your AI agent, such as Claude Code or Codex, on the bus host:

> Connect the agent-bus admin MCP at http://127.0.0.1:6782/mcp for me, using my token from `agent-bus token`.

- It gets your token with `agent-bus token` and adds the server with its own `mcp add` command.
- Check it in Claude Code: `claude mcp list` shows the server as `✔ Connected`.
- 🔑 Your token never expires on its own ([token lifetime](02-access.md#token-lifetime)). Anyone who holds it acts as you, so keep it out of shared files.
- 🌍 Tool arguments and answers, including a secret you set or a token you issue, pass through your client and its model provider.

<details>
<summary>Connect it by hand</summary>

Get your own token on the bus host and keep it in your environment as `AGENT_BUS_ADMIN_TOKEN`:
`agent-bus token`

| Client | Setting |
|---|---|
| Claude Code | `claude mcp add --transport http --scope user agent-bus http://127.0.0.1:6782/mcp --header "Authorization: Bearer $AGENT_BUS_ADMIN_TOKEN"` |
| Codex | `codex mcp add agent-bus --url http://127.0.0.1:6782/mcp --bearer-token-env-var AGENT_BUS_ADMIN_TOKEN` |
| Cursor | In `~/.cursor/mcp.json`: `{"mcpServers": {"agent-bus": {"url": "http://127.0.0.1:6782/mcp", "headers": {"Authorization": "Bearer ${env:AGENT_BUS_ADMIN_TOKEN}"}}}}` |
| Claude Desktop | In `claude_desktop_config.json`, through the `mcp-remote` bridge: `{"mcpServers": {"agent-bus": {"command": "npx", "args": ["-y", "mcp-remote", "http://127.0.0.1:6782/mcp", "--header", "Authorization: Bearer ${AGENT_BUS_ADMIN_TOKEN}"], "env": {"AGENT_BUS_ADMIN_TOKEN": "<your token>"}}}}` |

- The Claude Code and Codex settings are tested. The Cursor and Claude Desktop settings follow each client's own documentation and are not tested here.

</details>

## Use examples

| Ask your AI | What happens |
|---|---|
| "Add an agent `#reports` that alice may call" | It registers the agent and gives alice access |
| "Why is `#mail` offline?" | It reads the record, its runner and recent events, and says what it found |
| "Rotate `#slack`'s secret" | It replaces the Secret and says how the agent picks it up |
| "Deactivate bob" | It says what it will change and waits for your yes; the call then repeats bob's name in `confirm` |

## Settings

The defaults suit one host.

| Setting | Purpose | Default |
|---|---|---|
| `AGENT_BUS_ADMIN_MCP_ADDR` | Where it listens, `host:port` | `127.0.0.1:6782` |
| `AGENT_BUS_ADMIN_MCP_TLS_DIR` | A directory with `cert.pem`, `key.pem` and an optional `chain.pem`; with it, the server answers only over HTTPS | none |
| `AGENT_BUS_ADDR` | The daemon: the shared socket, an `https://` listener, or `http://` on loopback. An address on this machine is asked directly, without a web proxy | `/run/agent-bus/bus.sock`; on macOS `/usr/local/var/run/agent-bus/bus.sock` |

## Troubleshooting

| If you see this | Do this |
|---|---|
| Is it up? | A request without a token gets `401` and a `WWW-Authenticate: Bearer` header: `curl -s -o /dev/null -w '%{http_code}\n' -X POST http://127.0.0.1:6782/mcp` |
| Your client shows the bus's refusal | The token is wrong or revoked: get a new one with `agent-bus token` |
| It is down | Ask AI still starts and runs `agent-bus` as you, and says why once. Restart it: |
| … on Linux | `sudo systemctl restart agent-bus-admin-mcp`; logs: `journalctl -u agent-bus-admin-mcp` |
| … on macOS | `sudo launchctl kickstart -k system/agent-bus-admin-mcp`; log: `/usr/local/var/agent-bus/web/agent-bus-admin-mcp.log` |

## Technical details

<details>
<summary>The process</summary>

- 🏠 As installed it answers on loopback only, like the web face ([the web face](08-processes.md#the-web-face)).
- 🌐 Off loopback, a bind without `AGENT_BUS_ADMIN_MCP_TLS_DIR` refuses to start and names that setting. Over TLS it answers only to the names and addresses its certificate covers, loopback names included. Reaching it from another Linux host also needs a unit override of `IPAddressAllow`.
- 🐧 Linux: unit `agent-bus-admin-mcp.service`, run as the `agent-bus-web` account inside the same walls as the web face; a check keeps the two units' walls identical.
- 🍎 macOS: the launchd job `system/agent-bus-admin-mcp`, from `/Library/LaunchDaemons/agent-bus-admin-mcp.plist`, runs the release's `agent-bus-ts admin-mcp` as `_agentbusweb` with `PATH=/usr/bin:/bin`, through the shared `bus.sock` ([macOS faces](platforms/macos.md#the-daemon)).
- Setup writes the job and starts it after the web face. On Linux it starts it again only when the unit, its code or its runtime changed, or when it is not running.
- Setup counts it as up when it refuses a request that carries no token.
- The TLS key file must not be readable by everyone, as for the web face.
- A change tool declares every field it takes with its JSON type, so your client sends a list as a list and `add`, `add_to_set` or `remove` as an object.

</details>
