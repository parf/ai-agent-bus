// Antigravity CLI (agy) plugin installation, ephemeral --settings merging,
// and bootstrap handoff prompt for ab-agy.
//
// agy loads global plugins from ~/.gemini/config/plugins/<name>/. The plugin
// exposes the agent-bus MCP server (tools only, AGENT_BUS_PUSH=off) and ships
// a tiny bind.ts helper that posts ANTIGRAVITY_LS_ADDRESS, ANTIGRAVITY_CSRF_TOKEN
// and ANTIGRAVITY_CONVERSATION_ID to the launcher's control server.

import { mkdirSync, readFileSync, writeFileSync } from "node:fs";
import { homedir } from "node:os";
import { join } from "node:path";

export const AGY_PLUGIN_NAME = "agent-bus";
// Antigravity namespaces plugin MCP servers as <plugin>_<server>.
export const AGY_MCP_ALLOW = "mcp(agent-bus_agent-bus/*)";

export const AGY_DISALLOWED_SUBCOMMANDS = new Set([
  "acp", "agent", "agents", "changelog", "conversations", "help",
  "install", "mcp", "mic-serve", "models", "plugin", "plugins",
  "remote-control", "update", "usage",
]);

const MCP_ENTRY_SOURCE = `// Entry point for agy's agent-bus plugin MCP server.
// Outside an ab-agy session AGENT_BUS_MCP_ENTRY is unset; exit cleanly so
// ordinary agy sessions are unaffected.
const entry = process.env.AGENT_BUS_MCP_ENTRY;
if (!entry) process.exit(0);
if (/\\.[cm]?[jt]s$/.test(entry)) {
  await import(entry);
} else {
  const face = Bun.spawn([entry, "mcp"], { stdio: ["inherit", "inherit", "inherit"] });
  for (const signal of ["SIGINT", "SIGTERM", "SIGHUP"] as const) process.on(signal, () => face.kill(signal));
  process.exit(await face.exited);
}
export {};
`;

const BIND_SOURCE = `// Posts this agy session's Language Server address, CSRF token and conversation
// ID to the enclosing ab-agy launcher's control endpoint so push delivery starts.
const addr = process.env.AGENT_BUS_CONTROL_ADDR;
const token = process.env.AGENT_BUS_CONTROL_TOKEN;
const conversationId = process.env.ANTIGRAVITY_CONVERSATION_ID;
const lsAddress = process.env.ANTIGRAVITY_LS_ADDRESS;
const csrfToken = process.env.ANTIGRAVITY_CSRF_TOKEN;
if (!addr || !token) {
  console.error("ab-agy bind: AGENT_BUS_CONTROL_ADDR/TOKEN not set");
  process.exit(1);
}
if (!conversationId || !lsAddress || !csrfToken) {
  console.error("ab-agy bind: ANTIGRAVITY_CONVERSATION_ID/LS_ADDRESS/CSRF_TOKEN not set");
  process.exit(1);
}
const res = await fetch(\`\${addr}/bind\`, {
  method: "POST",
  headers: {
    "Content-Type": "application/json",
    Authorization: \`Bearer \${token}\`,
  },
  body: JSON.stringify({ conversationId, lsAddress, csrfToken }),
});
if (!res.ok) {
  console.error(\`ab-agy bind failed (\${res.status}): \${(await res.text()).trim()}\`);
  process.exit(1);
}
console.log((await res.text()).trim() || "bound");
`;

function writeIfChanged(path: string, content: string, mode = 0o600): boolean {
  try {
    if (readFileSync(path, "utf8") === content) return false;
  } catch { /* missing */ }
  writeFileSync(path, content, { mode });
  return true;
}

export function agyPluginDir(home = homedir()): string {
  return join(home, ".gemini", "config", "plugins", AGY_PLUGIN_NAME);
}

/** Ensure ~/.gemini/config/plugins/agent-bus/ has plugin.json, mcp_config.json,
 *  mcp-entry.ts and bind.ts. Returns the path to bind.ts. */
export function ensureAgyPlugin(home = homedir(), bunBin = "bun"): { dir: string; bindScript: string; changed: boolean } {
  const dir = agyPluginDir(home);
  mkdirSync(dir, { recursive: true, mode: 0o700 });
  const mcpEntry = join(dir, "mcp-entry.ts");
  const bindScript = join(dir, "bind.ts");
  const pluginJson = JSON.stringify({ name: AGY_PLUGIN_NAME }, null, 2) + "\n";
  const mcpConfig = JSON.stringify({
    mcpServers: {
      "agent-bus": {
        command: bunBin,
        args: [mcpEntry],
        env: { AGENT_BUS_PUSH: "off", AGENT_BUS_RUNTIME: "agy" },
      },
    },
  }, null, 2) + "\n";
  let changed = false;
  changed = writeIfChanged(join(dir, "plugin.json"), pluginJson) || changed;
  changed = writeIfChanged(join(dir, "mcp_config.json"), mcpConfig) || changed;
  changed = writeIfChanged(mcpEntry, MCP_ENTRY_SOURCE) || changed;
  changed = writeIfChanged(bindScript, BIND_SOURCE) || changed;
  return { dir, bindScript, changed };
}

/** Merge ab-agy's session-only permissions into any user-provided --settings
 *  (JSON string or file path). Never writes to settings.json on disk. */
export function withAgySettings(args: string[], read = (p: string) => readFileSync(p, "utf8")): string[] {
  const rest: string[] = [];
  let user: Record<string, unknown> = {};
  for (let i = 0; i < args.length; i++) {
    const a = args[i]!;
    let value: string | undefined;
    if (a === "--settings") value = args[++i];
    else if (a.startsWith("--settings=")) value = a.slice("--settings=".length);
    else { rest.push(a); continue; }
    if (value === undefined) throw new Error("--settings needs a JSON object or a file");
    let parsed: unknown;
    try { parsed = JSON.parse(value.trimStart().startsWith("{") ? value : read(value)); }
    catch (e) { throw new Error(`--settings is not a JSON object or a readable JSON file: ${e instanceof Error ? e.message : e}`); }
    if (!parsed || typeof parsed !== "object" || Array.isArray(parsed)) throw new Error("--settings must be a JSON object");
    user = { ...user, ...(parsed as Record<string, unknown>) };
  }
  const perms = (user.permissions && typeof user.permissions === "object" && !Array.isArray(user.permissions))
    ? { ...(user.permissions as Record<string, unknown>) }
    : {};
  const allow = Array.isArray(perms.allow) ? [...perms.allow] : [];
  if (!allow.includes(AGY_MCP_ALLOW)) allow.push(AGY_MCP_ALLOW);
  perms.allow = allow;
  return [...rest, "--settings", JSON.stringify({ ...user, permissions: perms })];
}

/** Build the one-line -i startup prompt that runs bind.ts once so ab-agy
 *  receives the session's Language Server address and CSRF token. */
export function agyBootstrapPrompt(bindScript: string, userPrompt?: string): string {
  const cmd = `bun ${JSON.stringify(bindScript)}`;
  if (userPrompt?.trim()) {
    return `First run \`${cmd}\` to connect live agent-bus push, then handle this request: ${userPrompt.trim()}`;
  }
  return `Run \`${cmd}\` once to connect live agent-bus push, then reply briefly that agent-bus is connected.`;
}

/** Strip -i / --prompt-interactive from args and return the prompt (if any)
 *  plus the remaining args. */
export function extractInteractivePrompt(args: string[]): { prompt?: string; args: string[] } {
  const rest: string[] = [];
  let prompt: string | undefined;
  for (let i = 0; i < args.length; i++) {
    const a = args[i]!;
    if (a === "-i" || a === "--prompt-interactive") {
      if (i + 1 >= args.length) throw new Error(`${a} requires a prompt`);
      prompt = args[++i];
    } else if (a.startsWith("-i=")) {
      prompt = a.slice(3);
    } else if (a.startsWith("--prompt-interactive=")) {
      prompt = a.slice("--prompt-interactive=".length);
    } else {
      rest.push(a);
    }
  }
  return { prompt, args: rest };
}

/** Remove outer-session ANTIGRAVITY_* vars so a nested ab-agy never inherits
 *  its parent session's Language Server address or conversation ID. */
export function stripOuterAntigravityEnv(env: NodeJS.ProcessEnv): NodeJS.ProcessEnv {
  const out = { ...env };
  for (const key of Object.keys(out)) {
    if (key.startsWith("ANTIGRAVITY_")) delete out[key];
  }
  return out;
}
