# Admin MCP

📌 **TL;DR:** Your AI client administers the bus for you, with exactly your rights. Setup installs the admin MCP beside the web face. It answers on `http://127.0.0.1:6782/mcp`, and your client sends your own bus token with every request.

## Why you'd want it

- 🧑‍💼 Ask your AI to add an agent, rotate a secret or find out why an agent is offline, instead of looking up commands.
- 🔐 Each request is made as you. The bus applies your rights and nobody else's, so your AI can do what you can do and nothing more.

## What you get

- 🧰 A tool for every administrative read and change the [capability list](../src/internal/capabilities/capabilities.json) offers an AI. The web face offers the same changes, with the same rules.
- ⚠️ A destructive tool, such as deactivating a user or replacing their SSH key, changes nothing unless the call repeats its target's name in `confirm`.
- A change tool declares every field it takes with its JSON type, so your client sends a list as a list and `add`, `add_to_set` or `remove` as an object.
- 📋 Five guided prompts: add an agent, create a mount, diagnose an offline agent, rotate a secret and set up a bundled agent.
- 🚫 It holds no credential of its own. A request without your token is refused, and so is a token in the URL.

## Connect your client

Ask AI in the web face connects Claude Code, Codex or OpenCode to it for you; nothing to set up. For your own client:

Get your own token on the bus host:
`agent-bus token`

Keep it in your environment as `AGENT_BUS_ADMIN_TOKEN`, then add the server to your client.

| Client | Setting |
|---|---|
| Claude Code | `claude mcp add --transport http --scope user agent-bus http://127.0.0.1:6782/mcp --header "Authorization: Bearer $AGENT_BUS_ADMIN_TOKEN"` |
| Codex | `codex mcp add agent-bus --url http://127.0.0.1:6782/mcp --bearer-token-env-var AGENT_BUS_ADMIN_TOKEN` |
| Cursor | In `~/.cursor/mcp.json`: `{"mcpServers": {"agent-bus": {"url": "http://127.0.0.1:6782/mcp", "headers": {"Authorization": "Bearer ${env:AGENT_BUS_ADMIN_TOKEN}"}}}}` |
| Claude Desktop | In `claude_desktop_config.json`, through the `mcp-remote` bridge: `{"mcpServers": {"agent-bus": {"command": "npx", "args": ["-y", "mcp-remote", "http://127.0.0.1:6782/mcp", "--header", "Authorization: Bearer ${AGENT_BUS_ADMIN_TOKEN}"], "env": {"AGENT_BUS_ADMIN_TOKEN": "<your token>"}}}}` |

- The Claude Code and Codex settings are tested. The Cursor and Claude Desktop settings follow each client's own documentation and are not tested here.
- Check the connection: `claude mcp list` shows `agent-bus: … ✔ Connected`. A wrong token shows the bus's refusal instead.
- A token never expires on its own ([token lifetime](02-access.md#token-lifetime)). Anyone who holds it acts as you, so keep it out of shared files.
- Tool arguments and answers, including a secret you set or a token you issue, pass through your client and its model provider.

## Settings

| Setting | Purpose | Default |
|---|---|---|
| `AGENT_BUS_ADMIN_MCP_ADDR` | Where it listens, `host:port` | `127.0.0.1:6782` |
| `AGENT_BUS_ADMIN_MCP_TLS_DIR` | A directory with `cert.pem`, `key.pem` and an optional `chain.pem`; with it, the server answers only over HTTPS | none |
| `AGENT_BUS_ADDR` | The daemon: the shared socket, an `https://` listener, or `http://` on loopback | `/run/agent-bus/bus.sock`; on macOS `/usr/local/var/run/agent-bus/bus.sock` |

- 🏠 As installed it answers on loopback only, like the web face: the unit allows loopback addresses and nothing else ([the web face](08-processes.md#the-web-face)).
- 🌐 Off loopback, a bind without `AGENT_BUS_ADMIN_MCP_TLS_DIR` refuses to start and names that setting. Over TLS it answers only to the names and addresses its certificate covers, loopback names included. Reaching it from another host also needs a unit override of `IPAddressAllow`, which the web face does not document either.

<details>
<summary>The process</summary>

- Unit `agent-bus-admin-mcp.service`, run as the `agent-bus-web` account inside the same walls as the web face; a check keeps the two units' walls identical.
- Setup writes the unit and starts it after the web face. It starts it again only when the unit, its code or its runtime changed, or when it is not running.
- Setup counts it as up when it refuses a request that carries no token.
- The key file must not be readable by everyone, as for the web face.

</details>
