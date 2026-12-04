import { spawnSync } from "node:child_process";
import { accessSync, constants, realpathSync, statSync } from "node:fs";
import { isAbsolute, join, normalize } from "node:path";
import { Refusal, type Controls } from "../mcp/ask-ai-bridge.ts";
import { record, type CodexTurns, type OpenCodeTurns } from "../mcp/ask-ai-native-turns.ts";
import { ASK_AI_ADMIN_SERVER, ASK_AI_PERSON_CLI, askAITurnText } from "../mcp/ask-ai-instructions.ts";
import { aiOffered, capabilities } from "../web/capability-list.ts";
import { CLAUDE_TOOL_PREFIX } from "../mcp/tool-access.ts";

// An Ask AI start (Plans/R1.1/TODO.md T-78): the person's runner hands the
// launcher its private bridge socket and the session id it chose, and the
// session's channel serves the bridge instead of the bus face. Codex and
// OpenCode have no channel: there the launcher serves the bridge itself, on
// its own connection to the runtime's server.

/** How long an Ask AI start waits for the runtime's own session. */
export const ASK_AI_BIND_MS = 20_000;
export const CODEX_UNBOUND = "Ask AI found no Codex session within 20 seconds.";
export const OPENCODE_UNBOUND = "Ask AI could not follow the OpenCode session within 20 seconds.";

/** The runtime's session once bound; a miss is refused with `refusal`, never a hang. */
export async function askAIBound<T>(bound: () => T | undefined, ms: number, refusal: string): Promise<T> {
  const until = Date.now() + ms;
  for (;;) {
    const value = bound();
    if (value) return value;
    if (Date.now() >= until) throw new Refusal(refusal);
    await new Promise(r => setTimeout(r, 100));
  }
}

/** The bridge of an Ask AI start, or undefined for an ordinary start; refuses a start it cannot serve. */
export function askAIStart(runtime: string, bridge: string | undefined, sessionID: string | undefined): string | undefined {
  if (bridge === undefined) return undefined;
  if (!bridge.startsWith("/")) throw new Error("AGENT_BUS_ASK_AI_BRIDGE must be an absolute socket path");
  if (runtime === "opencode1") throw new Error("an Ask AI start runs ab-claude, ab-codex or ab-opencode; ab-opencode1 does not take AGENT_BUS_ASK_AI_BRIDGE");
  // Claude's session id is the runner's; Codex and OpenCode name their own and say it with ready.
  if (runtime === "claude" && !sessionID) throw new Error("an Ask AI start needs --session-id <uuid>");
  return bridge;
}

/**
 * The runtime of an Ask AI start, as the runner names it by canonical paths:
 * <RUNTIME>_BIN, and for a script <RUNTIME>_INTERPRETER, which runs it. They
 * are used as given, never looked up on PATH; a relative, missing or
 * non-executable value refuses the start.
 */
export function askAIRuntime(runtime: string, env: NodeJS.ProcessEnv): string[] {
  const name = runtime.toUpperCase();
  const script = askAIPath(`${name}_BIN`, env);
  return env[`${name}_INTERPRETER`] === undefined ? [script] : [askAIPath(`${name}_INTERPRETER`, env), script];
}

function askAIPath(name: string, env: NodeJS.ProcessEnv): string {
  const path = env[name];
  if (!path || !isAbsolute(path) || normalize(path) !== path) throw new Error(`an Ask AI start needs ${name} as an absolute path`);
  try {
    if (!statSync(path).isFile()) throw new Error("not a file");
    accessSync(path, constants.X_OK);
  } catch {
    throw new Error(`an Ask AI start's ${name} is not an executable file: ${path}`);
  }
  return path;
}

/**
 * What the plugin's channel process gets on top of the session's face
 * environment: the bridge, and in a checkout the bridge channel as its entry.
 * A release's channel entry switches on the variable itself (src/ts-main.ts).
 */
export function askAIFace(bridge: string, compiled: boolean, launchers: string): Record<string, string> {
  const env: Record<string, string> = { AGENT_BUS_ASK_AI_BRIDGE: bridge };
  if (!compiled) env.AGENT_BUS_MCP_ENTRY = realpathSync(join(launchers, "../mcp/ask-ai-channel.ts"));
  return env;
}

/** The bridge channel's tools: a detached session has nobody to answer a permission prompt. */
export const askAITools = ["reply", "propose"].map(n => CLAUDE_TOOL_PREFIX + n);

/** The admin MCP an Ask AI session reaches as the person (docs/admin-mcp.md). */
export const ASK_AI_ADMIN_URL = "http://127.0.0.1:6782/mcp";
/** The environment variable that carries the person's own token to the runtime, never its argv or a file. */
export const ASK_AI_ADMIN_TOKEN_ENV = "AGENT_BUS_ADMIN_TOKEN";

// The admin MCP's tools, by its own naming: a destructive one, or one that
// shows a credential, is denied in the session; every other one runs unasked.
const offered = capabilities.filter(aiOffered);
const deniedTool = (c: (typeof capabilities)[number]) => !!c.destructive || c.id === "credential.issue";
export const askAIAdminAllowed = offered.filter(c => !deniedTool(c)).map(c => c.id.replace(/\./g, "_"));
export const askAIAdminDenied = offered.filter(deniedTool).map(c => c.id.replace(/\./g, "_"));

/** CLI verbs that only read, run as the person without a prompt. */
export const ASK_AI_CLI_READS = ["ls", "status", "help", "logs", "holders"];
/** CLI verbs that can remove, stop, deactivate, transfer or rotate: denied, as the destructive tools are. */
export const ASK_AI_CLI_DENIED = ["unregister", "stop", "manage", "token", "call", "enrol"];

const claudeAdmin = (tool: string) => `mcp__${ASK_AI_ADMIN_SERVER}__${tool}`;
const personCLI = (verb: string) => `Bash(${ASK_AI_PERSON_CLI} ${verb}:*)`;

/** Claude's Ask AI rules, by flag: the channel and the safe admin tools and reads allowed, the rest denied. */
export function askAIClaudeAllowed(): string[] {
  return [...askAITools, ...askAIAdminAllowed.map(claudeAdmin), ...ASK_AI_CLI_READS.map(personCLI)];
}
export function askAIClaudeDenied(): string[] {
  return [...askAIAdminDenied.map(claudeAdmin), ...ASK_AI_CLI_DENIED.map(personCLI), "Bash(agent-bus:*)"];
}

/** Claude's inline admin MCP: the header names the variable, which Claude expands; no file holds it. */
export function askAIClaudeAdminConfig(): string {
  return JSON.stringify({ mcpServers: { [ASK_AI_ADMIN_SERVER]: {
    type: "http", url: ASK_AI_ADMIN_URL, headers: { Authorization: `Bearer \${${ASK_AI_ADMIN_TOKEN_ENV}}` },
  } } });
}

/** Codex's admin MCP, one -c override: the token by variable name, the denied tools disabled. */
export function askAICodexAdminConfig(): string {
  return `mcp_servers.${ASK_AI_ADMIN_SERVER}={url=${JSON.stringify(ASK_AI_ADMIN_URL)},bearer_token_env_var=${JSON.stringify(ASK_AI_ADMIN_TOKEN_ENV)},disabled_tools=[${askAIAdminDenied.map(t => JSON.stringify(t)).join(",")}],default_tools_approval_mode="approve"}`;
}

/** OpenCode's admin MCP entry: OpenCode expands {env:…} in the header. */
export function askAIOpenCodeAdminServer(): Record<string, unknown> {
  return { type: "remote", url: ASK_AI_ADMIN_URL, headers: { Authorization: `Bearer {env:${ASK_AI_ADMIN_TOKEN_ENV}}` } };
}
/** OpenCode names a server's tool <server>_<tool>; the denied ones are switched off. */
export function askAIOpenCodeDenied(): Record<string, false> {
  return Object.fromEntries(askAIAdminDenied.map(t => [`${ASK_AI_ADMIN_SERVER}_${t}`, false]));
}

/**
 * The person's own token, from the account socket the runner gave this
 * launcher, with no session identity in the way. It never expires; `token`
 * returns the existing one. Undefined when the bus refuses or is silent.
 */
export function askAIPersonToken(env: NodeJS.ProcessEnv, addr: string | undefined): string | undefined {
  if (!addr) return undefined;
  const clean: NodeJS.ProcessEnv = { ...env, AGENT_BUS_ADDR: addr };
  delete clean.AGENT_BUS_TOKEN; delete clean.AGENT_BUS_SESSION_FILE; delete clean.AGENT_BUS_NAME;
  const r = spawnSync("agent-bus", ["token"], { env: clean, encoding: "utf8", timeout: 6000 });
  const token = r.status === 0 ? r.stdout.trim() : "";
  return token && !/\s/.test(token) ? token : undefined;
}

/** The command that serves the proposal tool to Codex or OpenCode, from a release or a checkout. */
export function askAIProposalCommand(compiled: boolean, executable: string, launchers: string): string[] {
  return compiled ? [executable, "mcp", "ask-ai-proposal"] : [executable, realpathSync(join(launchers, "../ts-main.ts")), "mcp", "ask-ai-proposal"];
}

/** The person's own login, checked before ready: without one, the panel says how to sign in. */
export function askAILogin(runtime: "codex" | "opencode", binary: string[], env: NodeJS.ProcessEnv): void {
  const r = spawnSync(binary[0]!, [...binary.slice(1), ...(runtime === "codex" ? ["login", "status"] : ["auth", "list", "--format", "json"])], { env, encoding: "utf8", timeout: 6000 });
  if (r.status === 0 && (runtime === "codex" || hasOpenCodeAccount(r.stdout))) return;
  const login = runtime === "codex" ? "`codex login`" : "`opencode auth login`";
  throw new Refusal(`Sign in to ${runtime === "codex" ? "Codex" : "OpenCode"} with ${login} once on your runner host, then reopen Ask AI.`, "Sign-in required");
}

export function hasOpenCodeAccount(stdout: string): boolean {
  try {
    const rows: unknown = JSON.parse(stdout);
    return Array.isArray(rows) && rows.some(row => {
      const connections = record(row).connections;
      return Array.isArray(connections) && connections.some(connection => record(connection).type === "credential");
    });
  } catch {
    return false;
  }
}

/** Ask AI turns on the launcher's Codex connection, in the thread the person's TUI is in. */
export function codexControls(codex: { deliver(text: string, id: string): Promise<unknown>; compact(): Promise<void> }, turns: CodexTurns): Controls {
  return {
    id: turns.thread,
    async deliver(job, text) {
      // The adapter marks the turn's user item with the id under its own prefix.
      turns.begin({ ...job, id: "agent-bus:" + job.id }, turns.active);
      try { await codex.deliver(askAITurnText(text), job.id); }
      catch { turns.abort(); }
    },
    async compact() {
      if (turns.active) throw new Error("The Codex session is already active.");
      await codex.compact();
    },
  };
}

/** Ask AI turns on the launcher's OpenCode server, in the session the person's TUI is in. */
export function opencodeControls(opencode: { deliver(text: string, id: string): Promise<void>; compact(): Promise<void> }, turns: OpenCodeTurns, connected: () => boolean): Controls {
  return {
    id: turns.session,
    async deliver(job, text) {
      if (!connected()) {
        job.fail("OpenCode's native event stream is reconnecting. Try again when the session is ready.");
        return;
      }
      turns.begin(job);
      try { await opencode.deliver(askAITurnText(text), job.id); }
      catch { turns.abort(); }
    },
    compact: () => opencode.compact(),
  };
}
