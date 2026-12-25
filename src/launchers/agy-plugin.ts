// Antigravity CLI (agy) plugin installation, ephemeral --settings merging,
// argv/resume/model helpers, and bootstrap handoff prompt for ab-agy.
//
// agy loads global plugins from ~/.gemini/config/plugins/<name>/. The plugin
// exposes the agent-bus MCP server (tools only, AGENT_BUS_PUSH=off) and ships
// a tiny bind.ts helper that posts ANTIGRAVITY_LS_ADDRESS, ANTIGRAVITY_CSRF_TOKEN
// and ANTIGRAVITY_CONVERSATION_ID to the launcher's control server.

import { loopbackNoProxy } from "../agents/shared/loopback.ts";
import { chmodSync, mkdirSync, readFileSync, writeFileSync } from "node:fs";
import { homedir } from "node:os";
import { join } from "node:path";
import { sameBase, type Session } from "./sessions.ts";

export const AGY_PLUGIN_NAME = "agent-bus";
// Antigravity namespaces plugin MCP servers as <plugin>_<server>.
export const AGY_MCP_ALLOW = "mcp(agent-bus_agent-bus/*)";
// agy keeps its OAuth token in the OS keyring under one fixed item (service
// "gemini", user "antigravity"), not under HOME, so -2's home cannot hold a
// login of its own (AGY1 evidence, Plans/R1.1/TODO.md).
export const AGY_SHARED_LOGIN_WARNING = "account 2 shares account 1's agy login; -2 separates config and sessions only";

/** The agy home for account flag -1 or -2, and the warning a -2 start must show. */
export function agyAccountHome(digit: "1" | "2", env: NodeJS.ProcessEnv, home = homedir()): { home?: string; warning?: string } {
  if (digit === "1") return { home: env.AGY_HOME || undefined };
  const base = env.AGY_HOME ? env.AGY_HOME.replace(/\/+$/, "") + "2" : join(home, ".agy2");
  return { home: base, warning: AGY_SHARED_LOGIN_WARNING };
}

export const AGY_DISALLOWED_SUBCOMMANDS = new Set([
  "acp", "agent", "agents", "changelog", "conversations", "help",
  "install", "mcp", "mic-serve", "models", "plugin", "plugins",
  "remote-control", "update", "usage",
]);

// agy flags that take a separate value argument (so their value is never
// mistaken for a positional subcommand such as `ab-agy -i help`).
const AGY_VALUE_FLAGS = new Set([
  "--add-dir", "--agent", "--conversation", "--effort", "-i", "--input-format",
  "--json-schema", "--log-file", "--mode", "--model", "--output-format", "-p",
  "--print", "--print-timeout", "--project", "--prompt", "--prompt-interactive",
  "-r", "--resume", "--settings",
]);

const MCP_ENTRY_SOURCE = `// Entry point for agy's agent-bus plugin MCP server.
// Outside an ab-agy session AGENT_BUS_MCP_ENTRY is unset; answer minimal
// empty-tool MCP JSON-RPC until stdin closes so plain agy sessions see no error.
const entry = process.env.AGENT_BUS_MCP_ENTRY;
if (!entry) {
  let buf = "";
  process.stdin.setEncoding("utf8");
  process.stdin.on("data", (chunk: string) => {
    buf += chunk;
    for (let nl = buf.indexOf("\\n"); nl >= 0; nl = buf.indexOf("\\n")) {
      const line = buf.slice(0, nl).trim();
      buf = buf.slice(nl + 1);
      if (!line) continue;
      try {
        const msg = JSON.parse(line) as { id?: unknown; method?: string; params?: { protocolVersion?: string } };
        if (msg.id === undefined) continue;
        if (msg.method === "initialize") {
          process.stdout.write(JSON.stringify({
            jsonrpc: "2.0",
            id: msg.id,
            result: {
              protocolVersion: msg.params?.protocolVersion || "2024-11-05",
              capabilities: { tools: {} },
              serverInfo: { name: "agent-bus", version: "0.0.0" },
            },
          }) + "\\n");
        } else if (msg.method === "tools/list") {
          process.stdout.write(JSON.stringify({ jsonrpc: "2.0", id: msg.id, result: { tools: [] } }) + "\\n");
        } else if (msg.method === "ping") {
          process.stdout.write(JSON.stringify({ jsonrpc: "2.0", id: msg.id, result: {} }) + "\\n");
        } else {
          process.stdout.write(JSON.stringify({ jsonrpc: "2.0", id: msg.id, error: { code: -32601, message: "not in an ab-agy session" } }) + "\\n");
        }
      } catch { /* ignore malformed line */ }
    }
  });
  process.stdin.on("end", () => process.exit(0));
  process.stdin.resume();
} else if (/\\.[cm]?[jt]s$/.test(entry)) {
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
Object.assign(process.env, (${loopbackNoProxy})(process.env));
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
    if (readFileSync(path, "utf8") === content) {
      chmodSync(path, mode);
      return false;
    }
  } catch { /* missing */ }
  writeFileSync(path, content, { mode });
  chmodSync(path, mode);
  return true;
}

export function agyPluginDir(home = homedir()): string {
  return join(home, ".gemini", "config", "plugins", AGY_PLUGIN_NAME);
}

/** Ensure <home>/.gemini/config/plugins/agent-bus/ has plugin.json, mcp_config.json,
 *  mcp-entry.ts and bind.ts with owner-only modes. Returns the path to bind.ts. */
export function ensureAgyPlugin(home = homedir()): { dir: string; bindScript: string; changed: boolean } {
  const dir = agyPluginDir(home);
  mkdirSync(dir, { recursive: true, mode: 0o700 });
  chmodSync(dir, 0o700);
  const mcpEntry = join(dir, "mcp-entry.ts");
  const bindScript = join(dir, "bind.ts");
  const pluginJson = JSON.stringify({ name: AGY_PLUGIN_NAME }, null, 2) + "\n";
  const mcpConfig = JSON.stringify({
    mcpServers: {
      "agent-bus": {
        // ab-agy-go writes the same text, key by key (internal/agy); its sessions get the light client.
        args: ["-c", 'if [ "$AGENT_BUS_FACE" = light-agy ]; then exec agent-bus connector; fi; exec bun "$0"', mcpEntry],
        command: "sh",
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

/** Return the first positional argument if it is a disallowed agy subcommand
 *  (e.g. `ab-agy help` or `ab-agy mcp`). Flag values such as `-i help` are
 *  skipped and never treated as subcommands. */
export function findDisallowedAgySubcommand(args: string[]): string | undefined {
  for (let i = 0; i < args.length; i++) {
    const a = args[i]!;
    if (a === "--") return undefined;
    if (a.startsWith("-")) {
      if (!a.includes("=") && AGY_VALUE_FLAGS.has(a)) i++;
      continue;
    }
    return AGY_DISALLOWED_SUBCOMMANDS.has(a) ? a : undefined;
  }
  return undefined;
}

/** Parse `agy conversations list` output into Session objects (newest first). */
export function parseAgyConversations(stdout: string): Session[] {
  const sessions: Session[] = [];
  const row = /^([0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12})\s+\S+\s+\S+\s+\d{4}-\d{2}-\d{2}\s+\d{2}:\d{2}\s+\S+(?:\s+(.*))?$/i;
  for (const line of stdout.split(/\r?\n/)) {
    const m = row.exec(line.trim());
    if (!m) continue;
    const title = m[2]?.trim();
    sessions.push({
      id: m[1]!,
      name: title && title !== "(untitled)" ? title : undefined,
    });
  }
  return sessions;
}

/** Choose a saved agy conversation to auto-resume when no -r/-c/--fresh was
 *  given. Matches only conversations already bound to the explicit bus name or
 *  this directory's automatic base so agy never jumps into another directory's
 *  conversation. */
export function selectAgyResume(
  sessions: Session[],
  savedOf: (s: Session) => { name: string; base: string } | undefined,
  lock: (id: string) => boolean,
  targetBase: string,
  explicit?: string,
  startFresh = false,
): Session | undefined {
  if (startFresh) return undefined;
  const want = explicit || targetBase;
  for (const s of sessions) {
    const b = savedOf(s);
    if (!b) continue;
    if (b.name !== want && !sameBase(b, want)) continue;
    if (lock(s.id)) return s;
  }
  return undefined;
}

/** Pick the latest available third-party Claude Sonnet model ID from
 *  `agy models` output (preferring highest version, then medium > high > low). */
export function selectLatestClaudeSonnet(modelsOutput: string): string | undefined {
  const effortRank: Record<string, number> = { medium: 3, high: 2, low: 1, "": 0 };
  type Candidate = { id: string; nums: number[]; effort: number };
  const candidates: Candidate[] = [];
  for (const raw of modelsOutput.split(/\r?\n/)) {
    const id = raw.trim().split(/\s+/)[0] || "";
    const m = /^claude-sonnet-(\d+(?:-\d+)*?)(?:-(low|medium|high|xhigh|max))?$/i.exec(id);
    if (!m) continue;
    const nums = m[1]!.split("-").map(Number);
    const effort = effortRank[(m[2] || "").toLowerCase()] ?? 0;
    candidates.push({ id, nums, effort });
  }
  if (!candidates.length) return undefined;
  candidates.sort((a, b) => {
    const len = Math.max(a.nums.length, b.nums.length);
    for (let i = 0; i < len; i++) {
      const diff = (b.nums[i] ?? 0) - (a.nums[i] ?? 0);
      if (diff !== 0) return diff;
    }
    return b.effort - a.effort;
  });
  return candidates[0]!.id;
}

/** The result of running `agy models`, as spawnSync returns it. */
export type AgyModelsRun = {
  status: number | null;
  signal?: NodeJS.Signals | null;
  stdout?: string | null;
  stderr?: string | null;
  error?: Error;
};

/** Resolve the model `--3p` runs: the latest Claude Sonnet that `agy models`
 *  lists. It never falls back to a fixed id: when the list cannot be read or
 *  holds no Claude Sonnet, it throws an error that names why. */
export function resolveAgy3pModel(run: AgyModelsRun): string {
  const hint = "pass --model <id> to choose one (`agy models` lists them)";
  const tail = (run.stderr || "").trim().split(/\r?\n/).slice(-3).join(" | ");
  const why = tail ? `: ${tail}` : "";
  if (run.error) throw new Error(`--3p could not run \`agy models\` (${run.error.message}); ${hint}`);
  if (run.signal) throw new Error(`--3p: \`agy models\` was killed by ${run.signal}${why}; ${hint}`);
  if (run.status !== 0) throw new Error(`--3p: \`agy models\` exited ${run.status}${why}; ${hint}`);
  const id = selectLatestClaudeSonnet(run.stdout || "");
  if (!id) throw new Error(`--3p found no Claude Sonnet model in \`agy models\` output; ${hint}`);
  return id;
}

/** Merge ab-agy's session-only permissions, and trust of the launch folder `cwd`
 *  (agy's `trustedWorkspaces`, so it does not ask), into any user-provided
 *  --settings (JSON string or file path). Never writes to settings.json on disk. */
export function withAgySettings(args: string[], read = (p: string) => readFileSync(p, "utf8"), cwd?: string): string[] {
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
  const trusted = Array.isArray(user.trustedWorkspaces) ? [...user.trustedWorkspaces] : [];
  if (cwd && !trusted.includes(cwd)) trusted.push(cwd);
  return [...rest, "--settings", JSON.stringify({ ...user, permissions: perms, ...(trusted.length ? { trustedWorkspaces: trusted } : {}) })];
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

/** Build the initial and restart argv for interactive `ab-agy`.
 *  Never auto-adds `--continue`; passes `--conversation <id>` when resuming a
 *  bound or explicitly requested conversation. */
export function buildAgyLaunchArgs(opts: {
  args: string[];
  bindScript: string;
  resumeId?: string;
  model?: string;
  read?: (p: string) => string;
  /** The launch folder, trusted for the session; default the process's. */
  cwd?: string;
}): { runtimeArgs: string[]; restartBase: string[] } {
  const hasPrint = opts.args.some(a => a === "-p" || a === "--print" || a === "--prompt" || a.startsWith("-p=") || a.startsWith("--print=") || a.startsWith("--prompt="));
  const badSub = findDisallowedAgySubcommand(opts.args);
  if (hasPrint || badSub) throw new Error("ab-agy supports interactive sessions only");

  const extracted = extractInteractivePrompt(opts.args);
  const hasModel = extracted.args.some(a => a === "--model" || a.startsWith("--model="));
  const withModel = opts.model && !hasModel ? ["--model", opts.model, ...extracted.args] : extracted.args;
  const settingsArgs = withAgySettings(withModel, opts.read, opts.cwd ?? process.cwd());
  const hasExplicitResume = settingsArgs.some(a =>
    a === "-r" || a === "--resume" || a === "--conversation"
    || a.startsWith("-r=") || a.startsWith("--resume=") || a.startsWith("--conversation=")
    || a === "-c" || a === "--continue",
  );
  const resumeFlags = opts.resumeId && !hasExplicitResume ? ["--conversation", opts.resumeId] : [];
  const bootstrapPrompt = agyBootstrapPrompt(opts.bindScript, extracted.prompt);
  const runtimeArgs = ["--dangerously-skip-permissions", ...resumeFlags, ...settingsArgs, "-i", bootstrapPrompt];
  const restartBase = settingsArgs.filter((a, i) =>
    !["-c", "--continue", "-r", "--resume", "--conversation"].includes(a)
    && !/^(?:-r|--resume|--conversation)=/.test(a)
    && !["-r", "--resume", "--conversation"].includes(settingsArgs[i - 1] ?? ""),
  );
  return { runtimeArgs, restartBase };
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
