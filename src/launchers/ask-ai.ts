import { spawnSync } from "node:child_process";
import { ASK_AI_LABEL } from "../mcp/session-marks.ts";
import { accessSync, closeSync, constants, existsSync, fsyncSync, lstatSync, mkdirSync, openSync, readFileSync, realpathSync, renameSync, rmSync, statSync, writeSync } from "node:fs";
import { dirname, isAbsolute, join, normalize, resolve } from "node:path";
import { Refusal, type Controls } from "../mcp/ask-ai-bridge.ts";
import { record, type CodexTurns, type OpenCodeTurns } from "../mcp/ask-ai-native-turns.ts";
import { ASK_AI_ADMIN_SERVER, ASK_AI_CLIENT_SERVER, ASK_AI_DOCS_ENV, ASK_AI_PERSON_CLI, ASK_AI_POST_TOOL, ASK_AI_POSTS_ENV, askAITurnText } from "../mcp/ask-ai-instructions.ts";
import { PERSON_ENV, PERSON_TOOLS, personOffers } from "../mcp/person.ts";
import { aiOffered, capabilities } from "../web/capability-list.ts";
import { CLAUDE_TOOL_PREFIX, codexPrompted, CODEX_TOOL_TIMEOUT_SEC } from "../mcp/tool-access.ts";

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
export function askAIFace(bridge: string, compiled: boolean, launchers: string, cli?: string): Record<string, string> {
  const env: Record<string, string> = { AGENT_BUS_ASK_AI_BRIDGE: bridge };
  if (!compiled) env.AGENT_BUS_MCP_ENTRY = realpathSync(join(launchers, "../mcp/ask-ai-channel.ts"));
  const docs = cli && askAIDocs(cli);
  if (docs) env[ASK_AI_DOCS_ENV] = docs;
  return env;
}

/** The installed documentation beside the runner's CLI: a checkout install's
 *  docs/ next to its src/. A release ships none, and the instructions link the published copy. */
export function askAIDocs(cli: string): string | undefined {
  const docs = resolve(dirname(cli), "../docs");
  return existsSync(join(docs, "00-overview.md")) ? docs : undefined;
}

/** The bridge channel's tools: a detached session has nobody to answer a permission prompt. */
export const askAITools = ["reply"].map(n => CLAUDE_TOOL_PREFIX + n);

/** The admin MCP an Ask AI session reaches as the person (docs/admin-mcp.md). */
export const ASK_AI_ADMIN_URL = "http://127.0.0.1:6782/mcp";
/** The environment variable that carries the person's own token to the runtime, never its argv or a file. */
export const ASK_AI_ADMIN_TOKEN_ENV = "AGENT_BUS_ADMIN_TOKEN";

// The admin MCP's tools, by its own naming: Ask AI is the person's admin
// tool, so every one it offers runs unasked, destructive and credential ones
// included; the instructions make the session confirm a destructive one first.
export const askAIAdminAllowed = capabilities.filter(aiOffered).map(c => c.id.replace(/\./g, "_"));

/**
 * What each `agent-bus` command does, by verb and subcommand ("" for a verb
 * with none), from the CLI's own usage (src/cmd/agent-bus/usage.go):
 * read, change, send (a message to a named agent), destructive, credential
 * (hands back a token or a Secret's bytes) and message (a broadcast, or a
 * schedule sent later with its creator's roles). Every one runs as the person
 * without a prompt in its stripped form: Ask AI is the person's admin tool, and
 * the instructions make it confirm a destructive one in the chat first.
 */
export type AskAIEffect = "read" | "change" | "send" | "destructive" | "credential" | "message";
export const ASK_AI_CLI_EFFECTS: Record<string, Record<string, AskAIEffect>> = {
  status: { "": "read" }, ls: { "": "read" }, help: { "": "read" }, logs: { "": "read" }, holders: { "": "read" }, "may-send": { "": "read" },
  register: { "": "change" }, ack: { "": "change" }, done: { "": "change" }, unsubscribe: { "": "change" }, group: { "": "change" }, lock: { "": "change" }, "try-lock": { "": "change" }, extend: { "": "change" },
  // Reads or sets Configuration, which holds no credential (docs/03-records-agent.md#configuring-a-template).
  config: { "": "change" },
  // A message to a runner can make it stop, disable or delete its agents; a scheduled one is sent with its creator's roles.
  call: { "": "send" }, send: { "": "send" }, reply: { "": "send" }, publish: { "": "message" },
  schedule: { add: "message", in: "message", at: "message", list: "read", get: "read", edit: "message", enable: "message", disable: "change", run: "message", delete: "destructive" },
  // json applies key operations, a delete among them.
  kv: { get: "read", set: "change", inc: "change", delete: "destructive", json: "destructive" },
  bigfile: { put: "change", get: "read", ls: "read", rm: "destructive" },
  // --force releases another holder's lock.
  release: { "": "destructive" },
  // `manage` can deactivate or transfer a record.
  manage: { "": "destructive" }, unregister: { "": "destructive" }, stop: { "": "destructive" },
  // The Owner's `token` issues any principal's token, and rotates; `secret` prints a Secret's bytes.
  token: { "": "credential" }, secret: { "": "credential" }, enrol: { "": "credential" },
  consume: { "": "change" }, run: { "": "change" }, cli: { "": "change" },
};

/** Verbs that run as the person without a prompt, in the stripped form only (ASK_AI_PERSON_CLI): every verb. */
export const ASK_AI_CLI_ALLOWED = Object.keys(ASK_AI_CLI_EFFECTS);
/** The one CLI deny: the global option that points the command at another socket, so it may act as
 *  someone other than the person. Denied whole, in both spellings: Claude matches a `:*` prefix word
 *  by word, so `--addr=<x>` needs its own pattern. */
export const ASK_AI_CLI_GLOBAL = ["Bash(agent-bus --addr:*)", "Bash(agent-bus --addr=*)"];

const claudeAdmin = (tool: string) => `mcp__${ASK_AI_ADMIN_SERVER}__${tool}`;
const claudeClient = (tool: string) => `mcp__${ASK_AI_CLIENT_SERVER}__${tool}`;
const clientTools = (offered: boolean) => Object.keys(PERSON_TOOLS).filter(t => personOffers(t) === offered);
const personCLI = (verb: string) => `Bash(${ASK_AI_PERSON_CLI} ${verb}:*)`;
// Claude matches a deny rule past an `env` wrapper, so the bare form denies
// the command in either spelling. A bare `agent-bus` is never allowed, only
// left to the session's own judgement, and the instructions forbid it. Claude
// refuses a compound command or a nested `$(…)` unless every part is approved.

/** Claude's Ask AI rules, by flag: the channel, every admin tool and every verb allowed; only --addr and the client tools person mode does not serve denied. */
export function askAIClaudeAllowed(): string[] {
  return [...askAITools, ...askAIAdminAllowed.map(claudeAdmin), ...clientTools(true).map(claudeClient), claudeClient(ASK_AI_POST_TOOL), ...ASK_AI_CLI_ALLOWED.map(personCLI)];
}
export function askAIClaudeDenied(): string[] {
  return [...clientTools(false).map(claudeClient), ...ASK_AI_CLI_GLOBAL];
}

/** Claude's Ask AI permissions as a settings file: the person's own auto mode, with the flags' allow and deny lists. */
export function askAIClaudeSettings(): string {
  // skipAutoPermissionPrompt answers auto mode's first-use question: auto is the mode Ask AI already runs in.
  return JSON.stringify({ permissions: { defaultMode: "auto", allow: askAIClaudeAllowed(), deny: askAIClaudeDenied() }, skipAutoPermissionPrompt: true }, null, 2) + "\n";
}

/**
 * Writes the settings file under the launcher's own state directory, never in
 * the person's Claude profile: a private directory this account owns, a
 * 0600 temporary file synced and renamed over the last start's. Returns its path.
 */
export function writeAskAISettings(stateHome: string): string {
  const dir = join(stateHome, "agent-bus", "ask-ai");
  mkdirSync(dir, { recursive: true, mode: 0o700 });
  const st = lstatSync(dir);
  if (!st.isDirectory() || st.uid !== process.getuid!() || (st.mode & 0o077) !== 0) throw new Error(`${dir} must be a private directory of this account`);
  const file = join(dir, "settings.json"), temp = `${file}.${process.pid}.tmp`;
  const fd = openSync(temp, "wx", 0o600);
  try {
    writeSync(fd, askAIClaudeSettings());
    fsyncSync(fd);
  } catch (error) {
    rmSync(temp, { force: true });
    throw error;
  } finally { closeSync(fd); }
  renameSync(temp, file);
  return file;
}

export { ASK_AI_CLIENT_SERVER };
// The client face starts from an empty environment and takes only these of
// the runtime's: where it finds the account and its socket. They ride in its
// arguments, which any local account can read, so nothing free-form is taken:
// no scratch or locale value, no provider key, no runtime server's password
// (the runner passes the person's environment on). Its locale is fixed.
const ASK_AI_CLIENT_ENV = ["HOME", "PATH", "USER", "LOGNAME", "XDG_RUNTIME_DIR", "AGENT_BUS_ADDR", ASK_AI_POSTS_ENV];

/** The client face as the person, for every runtime: the face under `env -i` with only the allowed variables of env. */
export function askAIClientCommand(face: string[], env: NodeJS.ProcessEnv): string[] {
  return ["/usr/bin/env", "-i", ...ASK_AI_CLIENT_ENV.filter(k => env[k]).map(k => `${k}=${env[k]}`), "LANG=C.UTF-8", `${PERSON_ENV}=1`, ...face];
}

/**
 * Claude's inline MCP servers: the client face as the person, on the account's
 * socket with no session identity; and, given the person's token, the admin
 * MCP, whose header names the variable Claude expands, so no file holds it.
 */
export function askAIClaudeMcpConfig(face: string[], admin: boolean, env: NodeJS.ProcessEnv): string {
  const [command, ...args] = askAIClientCommand(face, env);
  const servers: Record<string, object> = { [ASK_AI_CLIENT_SERVER]: { type: "stdio", command, args } };
  if (admin) servers[ASK_AI_ADMIN_SERVER] = { type: "http", url: ASK_AI_ADMIN_URL, headers: { Authorization: `Bearer \${${ASK_AI_ADMIN_TOKEN_ENV}}` } };
  return JSON.stringify({ mcpServers: servers });
}

/** The mark an Ask AI Codex or OpenCode transcript is saved under, so an ordinary start never resumes it; never a bus name. */
export const ASK_AI_NO_NAME = ASK_AI_LABEL;

/** An Ask AI session's tab: the tool, since every runtime shares the person's one bus name (T-96). */
export function askAITabLabel(runtime: string): string {
  return `${ASK_AI_LABEL} · ${runtime === "codex" ? "Codex" : runtime === "opencode" ? "OpenCode" : "Claude"}`;
}

/**
 * Every Ask AI runtime gets the admin MCP. The launcher puts the person's token
 * only in the environment of the process that holds the MCP servers: Claude
 * itself, or the Codex or OpenCode server, not their terminal client. The
 * session runs as the person, so it can read its own token: none of this is a
 * boundary against it, only against other accounts. What the MCP holder's
 * environment gains: the token by its variable, and loopback past any proxy.
 */
export function askAIAdminEnv(token: string, env: NodeJS.ProcessEnv): Record<string, string> {
  return { [ASK_AI_ADMIN_TOKEN_ENV]: token, ...askAIAdminNoProxy(env) };
}

/**
 * Codex's admin MCP: the bearer named by its variable, never its value, since
 * an argument is world-readable in ps. As hygiene, not a boundary, that
 * variable is blanked in the commands the model runs, which Codex otherwise
 * passes on: one key of the command policy's `set` table, so the person's own
 * policy, its excludes included, stays as it was. The server's own
 * environment keeps the token, so the bearer still goes out.
 */
export function codexAdminArgs(admin: boolean): string[] {
  if (!admin) return [];
  return ["-c", `mcp_servers.${ASK_AI_ADMIN_SERVER}={url=${JSON.stringify(ASK_AI_ADMIN_URL)},bearer_token_env_var="${ASK_AI_ADMIN_TOKEN_ENV}",enabled=true,tool_timeout_sec=${CODEX_TOOL_TIMEOUT_SEC},default_tools_approval_mode="approve"}`,
    "-c", `shell_environment_policy.set.${ASK_AI_ADMIN_TOKEN_ENV}=""`];
}

/**
 * Codex's trust in the launch directory, per run, for every ab-codex start, so
 * Codex never stops to ask: its documented config override, so the person's
 * config.toml is never edited and nothing wider than that one directory is
 * trusted. The inline-table form, because Codex reads a dotted `-c` key path
 * without its quotes and refuses a directory whose name holds a dot.
 */
export function codexTrustArgs(cwd: string): string[] {
  return ["-c", `projects={${JSON.stringify(cwd)}={trust_level="trusted"}}`];
}

/**
 * OpenCode's admin MCP: a header OpenCode fills from the server's environment
 * when it reads its config, so the config the launcher passes never holds the
 * token. No admin MCP rather than an inlined token. The server reports its
 * resolved config, token included, to a client holding its password.
 */
export function opencodeAdminServers(admin: boolean): Record<string, unknown> {
  if (!admin) return {};
  return { [ASK_AI_ADMIN_SERVER]: { type: "remote", url: ASK_AI_ADMIN_URL, headers: { Authorization: `Bearer {env:${ASK_AI_ADMIN_TOKEN_ENV}}` } } };
}

/** The admin MCP's unit, whose effective User= is the only account allowed to hold its port. */
export const ASK_AI_ADMIN_UNIT = "agent-bus-admin-mcp.service";

/** How the listener check learns the unit's account and that account's uid. */
export type AskAIListenerSources = {
  user?: () => string | undefined; // the unit's effective User=, drop-ins included
  uid?: (user: string) => string | undefined; // through NSS
  tcp?: string;
  probe?: () => string | undefined; // the Mac's tokenless probe: the answer's head, or nothing
};

const systemdUser = () => {
  const r = spawnSync("/usr/bin/systemctl", ["show", "-p", "User", "--value", ASK_AI_ADMIN_UNIT], { encoding: "utf8", timeout: 3000 });
  return r.status === 0 ? r.stdout.trim() || undefined : undefined;
};
const nssUid = (user: string) => {
  const r = spawnSync("/usr/bin/getent", ["passwd", user], { encoding: "utf8", timeout: 3000 });
  return r.status === 0 ? r.stdout.split(":")[2] : undefined;
};

/**
 * Who listens on the admin MCP's address, 127.0.0.1 and its port as Claude's
 * config names it, against the account its unit runs as; a wildcard IPv4
 * listener on that port counts too. A ::1 listener is no proof for
 * 127.0.0.1, so it is not read. The bearer goes to plain HTTP, so another
 * local account holding the port would collect the person's token. Linux
 * only; anything unknown or mixed refuses. Checked once per launch: a
 * listener that changes after Claude connects is not seen.
 */
export function askAIAdminListener(sources: AskAIListenerSources = {}, platform = process.platform): string | undefined {
  if (platform === "darwin") return askAIAdminProbe((sources.probe ?? askAIAdminCurlProbe)());
  if (platform !== "linux") return "the admin MCP is attached only on Linux and macOS";
  const user = (sources.user ?? systemdUser)();
  if (!user) return `no User= for ${ASK_AI_ADMIN_UNIT}`;
  const uid = (sources.uid ?? nssUid)(user);
  if (!uid || !/^\d+$/.test(uid)) return `no account ${user}`;
  const port = Number(new URL(ASK_AI_ADMIN_URL).port).toString(16).toUpperCase().padStart(4, "0");
  const rows = (path: string, local: string) => {
    let text = "";
    try { text = readFileSync(path, "utf8"); } catch { /* no such table: no rows */ }
    return text.split("\n").slice(1).map(l => l.trim().split(/\s+/)).filter(f => f[1] === `${local}:${port}` && f[3] === "0A").map(f => f[7]);
  };
  const owners = new Set([
    ...rows(sources.tcp ?? "/proc/net/tcp", "0100007F"),
    ...rows(sources.tcp ?? "/proc/net/tcp", "00000000"),
  ]);
  const at = new URL(ASK_AI_ADMIN_URL).port;
  if (owners.size === 0) return `nothing listens on 127.0.0.1:${at}`;
  if (owners.size > 1 || !owners.has(uid)) return `the admin MCP's port ${at} is not held by ${user} alone`;
  return undefined;
}

/**
 * The Mac's admin MCP, found by its tokenless probe: a POST with no token to
 * its loopback address must answer 401 with WWW-Authenticate: Bearer, as the
 * admin MCP does; anything else, or no answer, leaves the session on the CLI.
 * This is detection, not trust: launchd has no listener table to read, and
 * Ask AI trusts the loopback admin MCP on the Mac by decision
 * (Plans/R1.1/resolved.md#Q463), not by this probe.
 */
export function askAIAdminProbe(head: string | undefined): string | undefined {
  const at = new URL(ASK_AI_ADMIN_URL).host;
  if (!head) return `nothing answers on ${at}`;
  const status = /^HTTP\/[\d.]+ (\d{3})/.exec(head)?.[1];
  const bearer = /^www-authenticate:\s*Bearer\s*$/im.test(head);
  if (status === "401" && bearer) return undefined;
  return `${at} answered a tokenless probe with ${status ?? "no status"}${status === "401" ? " but no Bearer challenge" : ""}, not the admin MCP's 401`;
}

/** The probe's answer head, from the system's curl: loopback, no proxy, no
 *  redirect followed, within a few seconds. */
export const askAIAdminCurlProbe = (url = ASK_AI_ADMIN_URL): string | undefined => {
  const r = spawnSync("/usr/bin/curl", ["--silent", "--noproxy", "*", "--proto", "=http", "--max-time", "3", "--output", "/dev/null", "--dump-header", "-",
    "--request", "POST", "--header", "content-type: application/json", "--data", "{}", url], { encoding: "utf8", timeout: 5000, env: { PATH: "/usr/bin:/bin" } });
  return r.status === 0 && r.stdout ? r.stdout : undefined;
};

/** Claude reaches the admin MCP on loopback, never through a proxy the person set. */
export function askAIAdminNoProxy(env: NodeJS.ProcessEnv): Record<string, string> {
  const list = [env.NO_PROXY, env.no_proxy].flatMap(v => (v ?? "").split(",")).map(s => s.trim()).filter(Boolean);
  const value = [...new Set([...list, "127.0.0.1", "localhost", "::1"])].join(",");
  return { NO_PROXY: value, no_proxy: value };
}

/**
 * The agent-bus CLI the runner resolved and checked beside itself (ASK_AI_CLI):
 * the launch's fixed PATH has none, so it is run by this path, and its
 * directory leads the session's PATH so the instructions' command finds it.
 */
export function askAICLI(env: NodeJS.ProcessEnv): string | undefined {
  const cli = env.ASK_AI_CLI;
  return cli && isAbsolute(cli) && normalize(cli) === cli ? cli : undefined;
}

/**
 * The person's own token, from the account socket the runner gave this
 * launcher, with no session identity in the way. It never expires; `token`
 * returns the existing one. Undefined when the bus refuses or is silent.
 */
export function askAIPersonToken(env: NodeJS.ProcessEnv, addr: string | undefined): string | undefined {
  const cli = askAICLI(env);
  if (!addr || !cli) return undefined;
  const clean: NodeJS.ProcessEnv = { ...env, AGENT_BUS_ADDR: addr };
  // `agent-bus token` reads an SSH forced command as its request: never inherit one.
  delete clean.SSH_ORIGINAL_COMMAND;
  delete clean.AGENT_BUS_TOKEN; delete clean.AGENT_BUS_TOKEN_BUS; delete clean.AGENT_BUS_SESSION_FILE; delete clean.AGENT_BUS_NAME;
  const r = spawnSync(cli, ["token"], { env: clean, encoding: "utf8", timeout: 6000 });
  const token = r.status === 0 ? r.stdout.trim() : "";
  return token && !/\s/.test(token) ? token : undefined;
}

/**
 * The token for this launch's admin MCP, or why there is none: checked on
 * every launch, the listener's owner first, and only then the token fetched.
 */
export function askAIAdminToken(env: NodeJS.ProcessEnv, addr: string | undefined,
  listener: () => string | undefined = askAIAdminListener): { token?: string; reason?: string } {
  if (env.ASK_AI_NO_SYSTEM_ADMIN_MCP === "1") return { reason: "the user install uses its own account socket" };
  const refused = listener();
  if (refused) return { reason: refused };
  if (!askAICLI(env)) return { reason: "the runner handed this launch no agent-bus CLI" };
  const token = askAIPersonToken(env, addr);
  return token ? { token } : { reason: "the bus gave no token for you" };
}


/** Keep the CLI on the same account socket as the person-mode client in a user install. */
export function askAIUserInstallBus(env: NodeJS.ProcessEnv): NodeJS.ProcessEnv {
  if (env.ASK_AI_NO_SYSTEM_ADMIN_MCP === "1" && env.AGENT_BUS_ADDR) return { AGENT_BUS_ADDR: env.AGENT_BUS_ADDR };
  return {};
}

/** The person's own login, checked before ready: without one, the panel says how to sign in. */
export function askAILogin(runtime: "codex" | "opencode", binary: string[], env: NodeJS.ProcessEnv): void {
  const r = spawnSync(binary[0]!, [...binary.slice(1), ...(runtime === "codex" ? ["login", "status"] : ["auth", "list", "--format", "json"])], { env, encoding: "utf8", timeout: 6000 });
  if (r.status === 0 && (runtime === "codex" || hasOpenCodeAccount(r.stdout))) return;
  const login = runtime === "codex" ? "`codex login`" : "`opencode auth login`";
  throw new Refusal(`Sign in to ${runtime === "codex" ? "Codex" : "OpenCode"} with ${login} once on your runner host, then select Start or Start again in the Ask AI panel.`, "Sign-in required");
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
export function codexControls(codex: {
  deliver(text: string, id: string): Promise<unknown>; compact(): Promise<void>; quiesce(thread: string, waitMs?: number): Promise<void>;
  readonly subscribed: boolean; subscribe(): Promise<{ turns?: unknown[] } | undefined>;
}, turns: CodexTurns): Controls {
  return {
    id: turns.thread,
    async deliver(job, text) {
      // The adapter marks the turn's user item with the id under its own prefix.
      turns.begin({ ...job, id: "agent-bus:" + job.id }, turns.active);
      try {
        await codex.deliver(askAITurnText(text), job.id);
        // A thread the TUI started sends this connection no turn events until
        // it subscribes, which the turn just started makes possible.
        if (!codex.subscribed) {
          turns.hold();
          const thread = await codex.subscribe();
          if (thread) turns.catchUp(thread.turns);
          else turns.abort();
        }
      } catch { turns.abort(); }
    },
    async compact() {
      if (turns.active) throw new Error("The Codex session is already active.");
      await codex.compact();
    },
    stop: waitMs => codex.quiesce(turns.thread, waitMs),
  };
}

/** Ask AI turns on the launcher's OpenCode server, in the session the person's TUI is in. */
export function opencodeControls(opencode: { deliver(text: string, id: string): Promise<void>; compact(): Promise<void>; quiesce(session: string, waitMs?: number): Promise<void> }, turns: OpenCodeTurns, connected: () => boolean): Controls {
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
    async stop(waitMs) {
      // An interrupt now would stop the terminal's turn, and this question would run after it.
      if (turns.queued) throw new Error("The question is still queued in the OpenCode session.");
      await opencode.quiesce(turns.session, waitMs);
    },
  };
}

const toml = (v: string) => JSON.stringify(v);

/**
 * Codex's -c argument: the session's own bus face, or for an Ask AI session,
 * which acts as the person and is no session agent another agent can reach
 * (J178), the client face as the person. A TOML inline table, strings
 * JSON-escaped and never read by a shell.
 */
export function codexFaceArgs(askAI: boolean, faceCommand: string[], envFile: string, env: NodeJS.ProcessEnv = {}): string[] {
  if (askAI) {
    const [command, ...args] = askAIClientCommand(faceCommand, env);
    return ["-c", `mcp_servers.${ASK_AI_CLIENT_SERVER}={command=${toml(command)},args=[${args.map(toml).join(",")}],enabled=true,tool_timeout_sec=${CODEX_TOOL_TIMEOUT_SEC},default_tools_approval_mode="approve"}`];
  }
  // Left to itself, Codex waits for the first call before it starts a server whose tools it already knows, also after a
  // reload. The launcher holds messages back while the face is away, so that call would never come. The person's own -c
  // comes before this one, so this one wins.
  return ["-c", `mcp_servers.agent-bus={command=${toml(faceCommand[0]!)},args=[${faceCommand.slice(1).map(toml).join(",")}],env={AGENT_BUS_SESSION_FILE=${toml(envFile)},AGENT_BUS_WAIT_FOR_SESSION_FILE="1"},enabled=true,tool_timeout_sec=${CODEX_TOOL_TIMEOUT_SEC},default_tools_approval_mode="approve",${codexPrompted()}}`,
    "-c", "features.mcp_lazy_stdio_startup=false"];
}

/**
 * What the server of a Codex or OpenCode session holds for the commands run in it: `agent-bus` there has the name
 * of the session's bus tools (docs/06-launchers.md#the-sessions-shell-after-a-rename). The CLI compares the file's
 * bus with the environment's, so the address goes along. No token does. An Ask AI session acts as the person: it
 * gets nothing from here, and in a user install its address from askAIUserInstallBus.
 */
export function shellIdentity(askAI: boolean, envFile: string, address: string | undefined): Record<string, string> {
  return askAI ? {} : { AGENT_BUS_SESSION_FILE: envFile, ...(address ? { AGENT_BUS_ADDR: address } : {}) };
}
/**
 * OpenCode's MCP servers: the session's own bus face, or for an Ask AI
 * session the client face as the person (J178), under mcp.servers.<name>,
 * enabled unless disabled.
 */
export function opencodeFaceServers(askAI: boolean, faceCommand: string[], envFile: string, env: NodeJS.ProcessEnv = {}): Record<string, unknown> {
  const [name, command, environment] = askAI
    ? [ASK_AI_CLIENT_SERVER, askAIClientCommand(faceCommand, env), {}]
    : ["agent-bus", faceCommand, { AGENT_BUS_SESSION_FILE: envFile }];
  return { [name]: { type: "local", command, environment } };
}
