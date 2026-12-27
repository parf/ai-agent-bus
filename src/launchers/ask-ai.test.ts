import { expect, test } from "bun:test";
import { version } from "../mcp/version.ts";
import { spawnSync } from "node:child_process";
import { once } from "node:events";
import { chmodSync, existsSync, mkdirSync, mkdtempSync, readdirSync, readFileSync, rmSync, statSync, symlinkSync, writeFileSync } from "node:fs";
import { createServer, type Socket } from "node:net";
import { join, resolve } from "node:path";
import { createInterface } from "node:readline";
import { lines } from "../mcp/rpc.ts";
import { ASK_AI_CLI_ALLOWED, ASK_AI_CLI_EFFECTS, askAIClaudeSettings, askAIDocs, writeAskAISettings, askAIAdminAllowed, askAIAdminEnv, askAIAdminListener, askAIAdminNoProxy, askAIAdminProbe, askAIAdminCurlProbe, askAIAdminToken, askAIUserInstallBus, codexAdminArgs, codexTrustArgs, opencodeAdminServers, askAIClaudeMcpConfig, ASK_AI_CLIENT_SERVER, askAIClaudeAllowed, askAIClaudeDenied, askAIFace, askAIPersonToken, askAIRuntime, askAIStart, askAITools, askAITabLabel } from "./ask-ai.ts";
import { tokenBus } from "./local.ts";
import { PERSON_TOOLS, personOffers } from "../mcp/person.ts";
import { askAISession } from "../mcp/session-marks.ts";

const scratch = resolve(import.meta.dir, "../../tmp/ask-ai-launcher");
const root = resolve(import.meta.dir, "../plugin");
const session = "11111111-1111-4111-8111-111111111111";

// Within a bounded wait, or undefined: a channel that never connects fails an
// assertion, not the test's timeout, which each such test sets well above it.
const within = <T>(work: Promise<T>, ms = 5000) =>
  Promise.race([work, new Promise<undefined>(done => setTimeout(done, ms))]);

// The plugin's channel process as Claude starts it: the manifest's command,
// with the session's face environment the launcher passed to Claude. The
// person's own profile: HOME only, no CLAUDE_CONFIG_DIR.
async function channel(command: string[], faceEnv: (bridge: string) => Record<string, string>) {
  mkdirSync(scratch, { recursive: true });
  const dir = mkdtempSync(join(scratch, "run-"));
  const bridge = join(dir, "bridge.sock");
  const listener = createServer().listen(bridge);
  await once(listener, "listening");
  const connected = once(listener, "connection").then(([socket]) => socket as Socket);
  const manifest = await Bun.file(join(root, ".claude-plugin/plugin.json")).json();
  const inherited = Object.fromEntries(Object.entries(process.env).filter(([k]) => !k.startsWith("AGENT_BUS_") && k !== "CLAUDE_CONFIG_DIR"));
  const env = { ...inherited, HOME: dir, ...manifest.mcpServers["agent-bus"].env, AGENT_BUS_SESSION_FILE: join(dir, "bus-env.json"),
    AGENT_BUS_MCP_ENTRY: resolve(import.meta.dir, "../mcp/server.ts"), ...faceEnv(bridge) };
  const proc = Bun.spawn(command, { env, stdin: "pipe", stdout: "pipe", stderr: "pipe" });
  const messages = lines(proc.stdout);
  const send = (method: string, id?: number, params?: unknown) => {
    proc.stdin.write(JSON.stringify({ jsonrpc: "2.0", id, method, params }) + "\n");
    return proc.stdin.flush();
  };
  const close = () => { proc.kill("SIGKILL"); listener.close(); rmSync(dir, { recursive: true, force: true }); };
  return { dir, connected, messages, send, close, proc };
}

async function servesTheBridge(command: string[], compiled: boolean) {
  const c = await channel(command, bridge => askAIFace(bridge, compiled, import.meta.dir));
  try {
    const socket = await within(c.connected);
    if (!socket) console.log(await within(new Response(c.proc.stderr).text(), 500));
    expect(socket).toBeDefined();
    const rows = createInterface({ input: socket! })[Symbol.asyncIterator]();
    await c.send("initialize", 1, { protocolVersion: "2025-11-25", capabilities: {}, clientInfo: { name: "Claude fixture", version: "1" } });
    const initialized = JSON.parse((await c.messages.next()).value!);
    expect(initialized.result.capabilities.experimental).toEqual({ "claude/channel": {} });
    expect(initialized.result.instructions).not.toContain("guide at");
    await c.send("notifications/initialized");
    await c.send("tools/list", 2);
    const ready = await within(rows.next());
    expect(ready && JSON.parse(ready.value!)).toEqual({ kind: "ready" });
    const tools = JSON.parse((await c.messages.next()).value!);
    expect(tools.result.tools.map((t: { name: string }) => "mcp__plugin_agent-bus_agent-bus__" + t.name)).toEqual(askAITools);
  } finally { c.close(); }
}

// A checkout's plugin runs plugin/channel.ts on the entry the launcher names.
test("an Ask AI start's channel connects to the runner's bridge from a checkout", async () => {
  const manifest = await Bun.file(join(root, ".claude-plugin/plugin.json")).json();
  const server = manifest.mcpServers["agent-bus"];
  await servesTheBridge([server.command === "bun" ? process.execPath : server.command,
    ...server.args.map((a: string) => a.replaceAll("${CLAUDE_PLUGIN_ROOT}", root))], false);
}, 20_000);

// A release's plugin runs `agent-bus-mcp channel`, which switches on the variable.
test("an Ask AI start's channel connects to the runner's bridge from a release", async () => {
  await servesTheBridge([process.execPath, resolve(import.meta.dir, "../ts-main.ts"), "mcp", "channel"], true);
}, 20_000);

test("an Ask AI start is refused where it cannot be served", () => {
  expect(askAIStart("claude", undefined, undefined)).toBeUndefined();
  expect(askAIStart("claude", "/run/user/1/ask-ai/bridge.sock", session)).toBe("/run/user/1/ask-ai/bridge.sock");
  expect(() => askAIStart("claude", "bridge.sock", session)).toThrow("absolute");
  expect(() => askAIStart("claude", "/b.sock", undefined)).toThrow("--session-id");
  // Codex and OpenCode name their own session, and say it with ready.
  for (const runtime of ["codex", "opencode"]) expect(askAIStart(runtime, "/b.sock", undefined)).toBe("/b.sock");
});

// The runner names the runtime by its canonical path; nothing is looked up on PATH.
test("an Ask AI start runs only the runtime named by an absolute <RUNTIME>_BIN and <RUNTIME>_INTERPRETER", () => {
  mkdirSync(scratch, { recursive: true });
  const dir = mkdtempSync(join(scratch, "bin-"));
  try {
    const claude = join(dir, "claude"), plain = join(dir, "plain");
    writeFileSync(claude, "#!/bin/sh\n", { mode: 0o700 });
    writeFileSync(plain, "", { mode: 0o600 });
    expect(askAIRuntime("claude", { CLAUDE_BIN: claude })).toEqual([claude]);
    // A script runs under the interpreter the runner checked, named the same way.
    expect(askAIRuntime("codex", { CODEX_BIN: claude, CODEX_INTERPRETER: claude })).toEqual([claude, claude]);
    expect(() => askAIRuntime("codex", { CODEX_BIN: claude, CODEX_INTERPRETER: "node" })).toThrow("CODEX_INTERPRETER as an absolute path");
    expect(() => askAIRuntime("codex", { CODEX_BIN: claude, CODEX_INTERPRETER: plain })).toThrow("CODEX_INTERPRETER is not an executable file");
    expect(() => askAIRuntime("claude", {})).toThrow("CLAUDE_BIN as an absolute path");
    // A name or relative path would be searched for on PATH: refused instead.
    expect(() => askAIRuntime("claude", { CLAUDE_BIN: "claude", PATH: dir })).toThrow("absolute path");
    expect(() => askAIRuntime("codex", { CODEX_BIN: "./codex" })).toThrow("CODEX_BIN as an absolute path");
    expect(() => askAIRuntime("claude", { CLAUDE_BIN: `${dir}/../${dir.split("/").pop()}/claude` })).toThrow("absolute path");
    expect(() => askAIRuntime("claude", { CLAUDE_BIN: plain })).toThrow("not an executable file");
    expect(() => askAIRuntime("opencode", { OPENCODE_BIN: join(dir, "missing") })).toThrow("not an executable file");
    expect(() => askAIRuntime("claude", { CLAUDE_BIN: dir })).toThrow("not an executable file");
  } finally { rmSync(dir, { recursive: true, force: true }); }
});

test("an Ask AI start with a runtime name in <RUNTIME>_BIN never runs the one on PATH", async () => {
  mkdirSync(scratch, { recursive: true });
  const dir = mkdtempSync(join(scratch, "path-"));
  try {
    const bin = join(dir, "bin"), calls = join(dir, "calls");
    mkdirSync(bin);
    writeFileSync(join(bin, "claude"), `#!/bin/sh\necho "$@" >> '${calls}'\n`, { mode: 0o700 });
    const proc = Bun.spawn(launcherCommand("claude", "--session-id", session), {
      cwd: dir, stdout: "pipe", stderr: "pipe",
      env: { ...noBus(), AGENT_BUS_NAME: "", AB_TAB_TITLE: "", AGENT_BUS_TITLE_OWNER: "",
        AGENT_BUS_ASK_AI_BRIDGE: join(dir, "bridge.sock"), CLAUDE_BIN: "claude", HOME: dir, CLAUDE_CONFIG_DIR: "",
        XDG_STATE_HOME: join(dir, "state"), PATH: `${bin}:${process.env.PATH}` },
    });
    expect(await within(proc.exited, 15_000)).toBe(1);
    expect(await new Response(proc.stderr).text()).toContain("needs CLAUDE_BIN as an absolute path");
    expect(await Bun.file(calls).exists()).toBe(false);
  } finally { rmSync(dir, { recursive: true, force: true }); }
}, 30_000);

// Without a bus the launcher would start a plain session and drop the bridge.
test("an Ask AI start without a bus fails instead of starting a plain session", async () => {
  mkdirSync(scratch, { recursive: true });
  const dir = mkdtempSync(join(scratch, "nobus-"));
  try {
    const bin = join(dir, "bin"), calls = join(dir, "calls");
    mkdirSync(bin);
    // No bus: an `id` that names no account hides this host's own socket.
    writeFileSync(join(bin, "id"), "#!/bin/sh\nexit 1\n", { mode: 0o700 });
    writeFileSync(join(dir, "claude"), `#!/bin/sh\necho "$@" >> '${calls}'\n`, { mode: 0o700 });
    const proc = Bun.spawn(launcherCommand("claude", "--session-id", session), {
      cwd: dir, stdout: "pipe", stderr: "pipe",
      env: { ...process.env, AGENT_BUS_TOKEN: "", AGENT_BUS_ADDR: "", AGENT_BUS_NAME: "", AB_TAB_TITLE: "", AGENT_BUS_TITLE_OWNER: "",
        AGENT_BUS_ASK_AI_BRIDGE: join(dir, "bridge.sock"), CLAUDE_BIN: join(dir, "claude"), HOME: dir, CLAUDE_CONFIG_DIR: "",
        XDG_STATE_HOME: join(dir, "state"), PATH: `${bin}:${process.env.PATH}` },
    });
    expect(await within(proc.exited, 15_000)).toBe(1);
    expect(await new Response(proc.stderr).text()).toContain("an Ask AI start needs the bus");
    expect(await Bun.file(calls).exists()).toBe(false);
  } finally { rmSync(dir, { recursive: true, force: true }); }
}, 30_000);

// The real launcher, end to end: a scratch bus that knows one owner, and a
// stand-in Claude that starts the plugin's channel from the environment it
// inherited, as Claude does. What reaches the bridge, and what the session
// sees, is the launcher's own doing.
import { CLIENT_PROTOCOL } from "../mcp/protocol.ts";

const callerToken = "caller-token-must-not-reach-the-session";
// The face environment ab-claude hands a session (launcher.ts faceEnv), and nothing else of the bus's.
const sessionKeys = new Set(["AGENT_BUS_TOKEN_BUS", "AGENT_BUS_SESSION_ID", "AGENT_BUS_NAME", "AGENT_BUS_TOKEN", "AGENT_BUS_RUNTIME", "AGENT_BUS_DESCR",
  "AGENT_BUS_CWD", "AGENT_BUS_PUSH", "AGENT_BUS_ADDR", "AGENT_BUS_SESSION_FILE", "AGENT_BUS_MCP_ENTRY", "AGENT_BUS_CONTROL_ADDR",
  "AGENT_BUS_CONTROL_TOKEN", "AGENT_BUS_TAB_LABEL", "AGENT_BUS_ASK_AI_BRIDGE"]);

function scratchBus() {
  const records = new Map<string, Record<string, unknown>>();
  const tokens = new Map<string, string>([[callerToken, "owner@test"]]);
  const seen: string[] = [];
  const server = Bun.serve({ hostname: "127.0.0.1", port: 0, async fetch(req) {
    const url = new URL(req.url), you = tokens.get(req.headers.get("x-agent-bus-token") ?? "");
    seen.push(url.pathname);
    if (url.pathname === "/identity") return Response.json({ protocol: CLIENT_PROTOCOL, protocol_min: CLIENT_PROTOCOL });
    if (!you) return Response.json({ error: "unknown token" }, { status: 401 });
    const body: any = req.method === "POST" ? await req.json().catch(() => ({})) : {};
    switch (url.pathname) {
      case "/status": return Response.json({ you, realm: "test" });
      case "/ls": return Response.json([...records.values()]);
      case "/register": records.set(body.name, { ...records.get(body.name), ...body, owner: "owner@test" }); return Response.json(records.get(body.name));
      case "/unregister": records.delete(body.name); return Response.json(null);
      case "/token": { const t = "session-token-" + tokens.size; tokens.set(t, body.name); return Response.json({ token: t }); }
    }
    return Response.json({ error: `no ${url.pathname} in the scratch bus` }, { status: 404 });
  } });
  return { server, addr: `http://127.0.0.1:${server.port}`, seen, records };
}

// The person's one Ask AI name, which the runner hands every runtime (askai.SessionName, T-96).
const ASK_NAME = "#bus/ask-ai-owner@test";

// Claude as the launcher runs it: the plugin setup it answers, then the
// session, which records what it was given and, asked to, starts the channel.
const standIn = (record: string) => `#!${process.execPath}
import { appendFileSync, mkdirSync, writeFileSync } from "node:fs";
const args = process.argv.slice(2);
// Every process this session starts, for the test to reap if it hangs.
const pids = ${JSON.stringify(record)} + ".pids";
appendFileSync(pids, process.pid + "\\n");
if (args[0] === "plugin") {
  const plugins = (process.env.CLAUDE_CONFIG_DIR || process.env.HOME + "/.claude") + "/plugins";
  mkdirSync(plugins, { recursive: true });
  if (args[1] === "marketplace") writeFileSync(plugins + "/known_marketplaces.json", JSON.stringify({ "agent-bus-local": { source: { source: "directory", path: args[3] } } }));
  else writeFileSync(plugins + "/installed_plugins.json", JSON.stringify({ plugins: { "agent-bus@agent-bus-local": [{ scope: "user" }] } }));
  process.exit(0);
}
const env = Object.fromEntries(Object.entries(process.env).filter(([k]) => k.startsWith("AGENT_BUS_") || k === "CLAUDE_CONFIG_DIR" || k === "PATH"));
writeFileSync(${JSON.stringify(record)}, JSON.stringify({ args, env }));
if (!process.env.TEST_START_CHANNEL) process.exit(0);
const root = ${JSON.stringify(root)};
const server = (await Bun.file(root + "/.claude-plugin/plugin.json").json()).mcpServers["agent-bus"];
const channel = Bun.spawn([server.command === "bun" ? process.execPath : server.command, ...server.args.map(a => a.replaceAll("\${CLAUDE_PLUGIN_ROOT}", root))],
  { env: { ...process.env, ...server.env }, stdin: "pipe", stdout: "pipe", stderr: "inherit" });
appendFileSync(pids, channel.pid + "\\n");
const send = (m) => { channel.stdin.write(JSON.stringify({ jsonrpc: "2.0", ...m }) + "\\n"); channel.stdin.flush(); };
send({ id: 1, method: "initialize", params: { protocolVersion: "2025-11-25", capabilities: {}, clientInfo: { name: "stand-in", version: "1" } } });
const reader = channel.stdout.getReader();
let seen = "";
for (;;) {
  const { value, done } = await reader.read();
  if (done) break;
  seen += new TextDecoder().decode(value);
  if (seen.includes('"id":1') && !seen.includes('"id":2')) { send({ method: "notifications/initialized" }); send({ id: 2, method: "tools/list" }); seen = seen.replace('"id":1', ""); }
  if (seen.includes('"id":2')) break;
}
channel.kill();
process.exit(0);
`;

function reap(pids: string) {
  if (!existsSync(pids)) return;
  for (const pid of readFileSync(pids, "utf8").split("\n").filter(Boolean)) {
    try { process.kill(Number(pid), "SIGKILL"); } catch { /* already gone */ }
  }
}

async function launch(dir: string, bus: string, bridge: string | undefined, extra: string[] = [], more: Record<string, string> = {}) {
  const record = join(dir, "claude.json"), claude = join(dir, "claude"), work = join(dir, "work");
  mkdirSync(work, { recursive: true });
  writeFileSync(claude, standIn(record), { mode: 0o700 });
  const env: Record<string, string> = Object.fromEntries(Object.entries(process.env).filter(([k]) => !k.startsWith("AGENT_BUS_") && k !== "CLAUDE_CONFIG_DIR" && k !== "AB_TAB_TITLE")) as Record<string, string>;
  Object.assign(env, { HOME: dir, XDG_STATE_HOME: join(dir, "state"), CLAUDE_BIN: claude, AGENT_BUS_ADDR: bus, AB_TEST_BUS: bus, AGENT_BUS_TOKEN: callerToken,
    AGENT_BUS_UNRELATED: "must-not-reach-the-session", TEST_START_CHANNEL: bridge ? "1" : "" });
  // The runner passes its own choice of launcher on: it is for the ab-* scripts, and changes nothing here.
  if (bridge) Object.assign(env, { AB_LAUNCHER: "new", AGENT_BUS_ASK_AI_BRIDGE: bridge, ASK_AI_CLI: "/srv/ab/src/agent-bus", AGENT_BUS_NAME: ASK_NAME });
  Object.assign(env, more);
  const proc = Bun.spawn(launcherCommand("claude", "--session-id", session, ...extra), { cwd: work, env, stdout: "pipe", stderr: "pipe" });
  const code = await within(proc.exited, 20_000);
  if (code !== 0) {
    // A hung handshake leaves the launcher, the stand-in and its channel: reap them all.
    proc.kill("SIGKILL");
    reap(record + ".pids");
    console.log(await within(new Response(proc.stderr).text(), 1000));
  }
  expect(code).toBe(0);
  const said = await new Response(proc.stderr).text();
  return { ...await Bun.file(record).json(), said } as { args: string[]; env: Record<string, string>; said: string };
}

test("ab-claude's Ask AI start reaches the runner's bridge through the real launcher, with only the session's own bus environment", async () => {
  mkdirSync(scratch, { recursive: true });
  const dir = mkdtempSync(join(scratch, "launch-"));
  const bus = scratchBus();
  const bridge = join(dir, "bridge.sock");
  const listener = createServer().listen(bridge);
  try {
    await once(listener, "listening");
    const rows = once(listener, "connection").then(([s]) => createInterface({ input: s as Socket })[Symbol.asyncIterator]().next());
    // A stored record that admits the person's other agents: the Ask AI claim replaces its allow list (J178).
    bus.records.set(ASK_NAME, { name: ASK_NAME, kind: "agent", allow: ["@owner"], owner: "owner@test" });
    const ran = launch(join(dir, "ask"), bus.addr, bridge, ["--permission-mode", "plan", "--enable-auto-mode"]);
    const ready = await within(rows, 20_000);
    expect(ready && JSON.parse(ready.value!)).toEqual({ kind: "ready" });
    const { args, env } = await ran;
    expect(args.slice(args.indexOf("--session-id"), args.indexOf("--session-id") + 2)).toEqual(["--session-id", session]);
    // Auto mode by flag, the person's contrary mode stripped: a start without the settings file still runs in auto.
    expect(args.filter(a => a.includes("permission-mode") || a.includes("auto-mode"))).toEqual(["--permission-mode"]);
    expect(args[args.indexOf("--permission-mode") + 1]).toBe("auto");
    expect(args).not.toContain("plan");
    expect(args[args.indexOf("--allowedTools") + 1]).toBe(askAIClaudeAllowed().join(","));
    expect(args[args.indexOf("--disallowedTools") + 1]).toBe(askAIClaudeDenied().join(","));
    // The hidden terminal answers no question: browser tools are off, so Claude never asks about Chrome.
    expect(args).toContain("--no-chrome");
    // The same rules as a settings file in the launcher's own state, with the person's auto mode.
    const settings = args[args.indexOf("--settings") + 1]!;
    expect(settings).toBe(join(dir, "ask", "state", "agent-bus", "ask-ai", "settings.json"));
    expect(readFileSync(settings, "utf8")).toBe(askAIClaudeSettings());
    expect(statSync(settings).mode & 0o777).toBe(0o600);
    // The client face as the person always; the scratch bus gives no token, so no admin MCP is attached and none is inherited.
    const servers = JSON.parse(args[args.indexOf("--mcp-config") + 1]!).mcpServers;
    expect(Object.keys(servers)).toEqual([ASK_AI_CLIENT_SERVER]);
    expect(servers[ASK_AI_CLIENT_SERVER].args).toContain("AGENT_BUS_MCP_PERSON=1");
    // The runner's checked CLI leads the session's PATH, for the instructions' person form.
    expect(env.PATH).toStartWith("/srv/ab/src:");
    expect(env.AGENT_BUS_ADMIN_TOKEN).toBeUndefined();
    expect(env.AGENT_BUS_ASK_AI_BRIDGE).toBe(bridge);
    expect(env.AGENT_BUS_TOKEN).not.toBe(callerToken);
    expect(env.AGENT_BUS_TOKEN_BUS).toBe(tokenBus(env).AGENT_BUS_TOKEN_BUS!);
    expect(env.AGENT_BUS_SESSION_ID).toBe(session);
    expect(env.CLAUDE_CONFIG_DIR).toBeUndefined();
    expect(Object.keys(env).filter(k => k.startsWith("AGENT_BUS_") && !sessionKeys.has(k))).toEqual([]);
    // T-96: the session is the person's one Ask AI name, reachable only by the person.
    expect(env.AGENT_BUS_NAME).toBe(ASK_NAME);
    expect(bus.records.get(ASK_NAME)?.allow).toEqual([]);

    // Its next start finds the session's mark, which refuses only an ordinary start (J263).
    expect(askAISession(join(dir, "ask", "state", "agent-bus", "sessions"), "claude", session)).toBe(true);
    const again = await launch(join(dir, "ask"), bus.addr, bridge);
    expect([again.args[again.args.indexOf("--session-id") + 1], again.env.AGENT_BUS_NAME]).toEqual([session, ASK_NAME]);

    // An ordinary start is unchanged: the bus face, the bus tools, no bridge.
    const plain = await launch(join(dir, "plain"), bus.addr, undefined);
    expect(plain.env.AGENT_BUS_ASK_AI_BRIDGE).toBeUndefined();
    expect(plain.args.slice(plain.args.indexOf("--permission-mode"), plain.args.indexOf("--permission-mode") + 2)).toEqual(["--permission-mode", "auto"]);
    expect(plain.env.AGENT_BUS_MCP_ENTRY).toEndWith("/mcp/server.ts");
    expect(plain.args[plain.args.indexOf("--allowedTools") + 1]).toContain("mcp__plugin_agent-bus_agent-bus__ab_send");
    expect(plain.env.AGENT_BUS_TOKEN).not.toBe(callerToken);
    // A plain ab-claude may reset its session, also to another account; an Ask AI start may not (above).
    expect(Object.keys(plain.env).filter(k => k.startsWith("AGENT_BUS_") && !sessionKeys.has(k)).sort()).toEqual(["AGENT_BUS_RESET_ACCOUNT", "AGENT_BUS_RESET_PROOF"]);
    expect(plain.env.AGENT_BUS_RESET_ACCOUNT).toBe("1");
    expect(bus.records.get(plain.env.AGENT_BUS_NAME!)?.allow).toContain("@owner");
  } finally {
    for (const run of ["ask", "plain"]) reap(join(dir, run, "claude.json.pids"));
    listener.close(); bus.server.stop(true); rmSync(dir, { recursive: true, force: true });
  }
}, 60_000);

// The light client is one start's own choice (docs/06-launchers.md#light-client).
test("AGENT_BUS_LIGHT gives the light client to this ab-claude start only, and never to Ask AI", async () => {
  mkdirSync(scratch, { recursive: true });
  const dir = mkdtempSync(join(scratch, "light-"));
  const bus = scratchBus();
  const bridge = join(dir, "bridge.sock");
  const listener = createServer(s => s.resume()).listen(bridge);
  const path = (name: string, version: string) => {
    const bin = join(dir, name);
    mkdirSync(bin);
    writeFileSync(join(bin, "agent-bus"), `#!/bin/sh\necho ${version}\necho build_info: test\n`, { mode: 0o700 });
    return `${bin}:${process.env.PATH}`;
  };
  try {
    await once(listener, "listening");
    const good = path("good", readFileSync(join(import.meta.dir, "../internal/version/VERSION"), "utf8").trim()), other = path("other", "0.0.1");
    // Every refused wish is told, and nothing else is.
    const marker = async (name: string, more: Record<string, string>, told = "", over?: string) => {
      const { env, said } = await launch(join(dir, name), bus.addr, over, [], more);
      expect(env.AGENT_BUS_LIGHT).toBeUndefined();
      expect(said).toContain(told);
      expect(said.includes("light client") || said.includes("AGENT_BUS_LIGHT")).toBe(told !== "");
      return env.AGENT_BUS_LIGHT_RELEASE ? `${env.AGENT_BUS_FACE} ${env.AGENT_BUS_LIGHT_RELEASE}` : env.AGENT_BUS_FACE;
    };
    expect(await marker("on", { AGENT_BUS_LIGHT: "1", AGENT_BUS_LIGHT_RELEASE: "0.0.1", PATH: good })).toBe(`light ${version}`);
    expect(await marker("off", { PATH: good })).toBeUndefined();
    // What a session already on the light client hands to a start made inside it.
    expect(await marker("inside", { AGENT_BUS_FACE: "light", AGENT_BUS_LIGHT_RELEASE: "0.0.1", PATH: good })).toBeUndefined();
    expect(await marker("unknown", { AGENT_BUS_LIGHT: "yes", PATH: good }, "AGENT_BUS_LIGHT takes only 1")).toBeUndefined();
    expect(await marker("older", { AGENT_BUS_LIGHT: "1", PATH: other }, "found 0.0.1")).toBeUndefined();
    // Claude has the plugin from another, older installation.
    const plugins = join(dir, "plugin/.claude/plugins"), older = join(dir, "older installation");
    mkdirSync(plugins, { recursive: true });
    mkdirSync(join(older, "plugin/.claude-plugin"), { recursive: true });
    writeFileSync(join(older, "plugin/.claude-plugin/plugin.json"), '{"mcpServers":{"agent-bus":{"command":"bun"}}}');
    writeFileSync(join(plugins, "known_marketplaces.json"), JSON.stringify({ "agent-bus-local": { source: { source: "directory", path: older } } }));
    writeFileSync(join(plugins, "installed_plugins.json"), JSON.stringify({ plugins: { "agent-bus@agent-bus-local": [{ scope: "user" }] } }));
    expect(await marker("plugin", { AGENT_BUS_LIGHT: "1", PATH: good }, `(${older}/plugin/.claude-plugin/plugin.json) does not know the light client`)).toBeUndefined();
    expect(await marker("ask", { AGENT_BUS_LIGHT: "1", AGENT_BUS_FACE: "light", PATH: good }, "", bridge)).toBeUndefined();
  } finally {
    for (const run of ["on", "off", "inside", "unknown", "older", "plugin", "ask"]) reap(join(dir, run, "claude.json.pids"));
    listener.close(); bus.server.stop(true); rmSync(dir, { recursive: true, force: true });
  }
}, 90_000);

// Slice 3b: Codex and OpenCode serve the bridge from the launcher.
import { AskAIBridge } from "../mcp/ask-ai-bridge.ts";
import { CodexTurns, OpenCodeTurns, type NativeEvent } from "../mcp/ask-ai-native-turns.ts";
import { ASK_AI_CHANNEL_INSTRUCTIONS, askAIDocsText, askAITurnText } from "../mcp/ask-ai-instructions.ts";
import { CODEX_TOOL_TIMEOUT_SEC } from "../mcp/tool-access.ts";
import { CODEX_UNBOUND, askAIBound, askAIClientCommand, askAILogin, codexControls, codexFaceArgs, opencodeControls, opencodeFaceServers } from "./ask-ai.ts";
import { noBus } from "./bus-guard.ts";
import { launcherCommand } from "./launcher-under-test.ts";
import type { Controls } from "../mcp/ask-ai-bridge.ts";

const question = "Q".repeat(26);

// The runner's end of a bridge the launcher serves with `controls`.
async function bridged(controls: Controls) {
  mkdirSync(scratch, { recursive: true });
  const dir = mkdtempSync(join(scratch, "bridge-"));
  const path = join(dir, "bridge.sock");
  const listener = createServer().listen(path);
  await once(listener, "listening");
  const connected = once(listener, "connection").then(([s]) => s as Socket);
  const bridge = new AskAIBridge(path);
  const served = bridge.serve(async () => controls, "unused");
  const socket = await connected;
  const rows = createInterface({ input: socket })[Symbol.asyncIterator]();
  const next = async () => { const row = await within(rows.next()); return row && JSON.parse(row.value!); };
  const write = (packet: object) => socket.write(JSON.stringify(packet) + "\n");
  const close = async () => { socket.destroy(); listener.close(); await served; rmSync(dir, { recursive: true, force: true }); };
  return { next, write, close };
}

test("ab-codex answers a panel question from the turn its own connection started in the person's thread", async () => {
  const turns = new CodexTurns();
  turns.thread = "thread-7";
  const emit = (method: string, params: NativeEvent) => turns.observe({ method, params: { threadId: "thread-7", turnId: "turn-1", ...params } });
  const delivered: [string, string][] = [];
  // The launcher's Codex adapter: it marks the user item with its own prefix,
  // and the App Server streams the turn back on the same connection.
  const codex = {
    async deliver(text: string, id: string) {
      delivered.push([text, id]);
      emit("turn/started", { turn: { id: "turn-1" } });
      emit("item/started", { item: { type: "userMessage", clientId: "agent-bus:" + id } });
      emit("item/started", { item: { type: "agentMessage", id: "a" } });
      emit("item/completed", { item: { type: "agentMessage", id: "a", text: "the answer", phase: "final_answer" } });
      emit("turn/completed", { turn: { id: "turn-1", status: "completed" } });
    },
    async compact() {},
    quiesced: [] as string[],
    async quiesce(thread: string) {
      this.quiesced.push(thread);
      emit("turn/completed", { turn: { id: "turn-2", status: "interrupted" } });
    },
    subscribed: true,
    async subscribe() { throw new Error("a subscribed connection does not subscribe again"); },
  };
  const r = await bridged(codexControls(codex, turns));
  try {
    expect(await r.next()).toEqual({ kind: "ready", id: "thread-7" });
    r.write({ kind: "prompt", id: question, text: "how?" });
    expect(await r.next()).toEqual({ kind: "answer", id: question, text: "the answer" });
    expect(delivered).toEqual([[askAITurnText("how?"), question]]);
    expect(delivered[0]![0]).toStartWith("Ask AI instructions: You are the person's AgentBus assistant");
    // A stop interrupts this thread, and the interrupted turn ends the question.
    codex.deliver = async (_text, id) => {
      emit("turn/started", { turnId: "turn-2", turn: { id: "turn-2" } });
      emit("item/started", { turnId: "turn-2", item: { type: "userMessage", clientId: "agent-bus:" + id } });
      return undefined;
    };
    r.write({ kind: "prompt", id: question, text: "long?" });
    r.write({ kind: "stop", id: question });
    expect(await r.next()).toMatchObject({ kind: "failed", id: question });
    expect(codex.quiesced).toEqual(["thread-7"]);
  } finally { await r.close(); }
}, 20_000);

// D2: a fresh TUI starts its own thread; the launcher's connection, which only read it, gets none of its turn
// events until it subscribes, and a thread cannot be subscribed before its first turn. The answer comes from the
// turn as the subscription found it, finished or still running.
// Its events can reach the connection before the subscription's snapshot or after it: "ending" sends the rest of
// the turn first, "running" after. "finished" ends before, behind another client's turn the answer must skip.
for (const found of ["finished", "running", "ending"] as const) test(`ab-codex answers a panel question in a thread the TUI started, from a turn ${found} when it subscribes`, async () => {
  const turns = new CodexTurns();
  turns.thread = "thread-tui";
  const emit = (method: string, params: NativeEvent) => turns.observe({ method, params: { threadId: "thread-tui", turnId: "turn-1", ...params } });
  let history: NativeEvent[] = [], items: NativeEvent[] = [];
  const rest = () => {
    emit("item/started", { item: { type: "agentMessage", id: "a" } });
    emit("item/completed", { item: items[1]! });
    emit("turn/completed", { turn: { id: "turn-1", status: "completed" } });
  };
  const codex = {
    subscribed: false,
    async deliver(_text: string, id: string) {
      items = [{ type: "userMessage", id: "u", clientId: "agent-bus:" + id }, { type: "agentMessage", id: "a", text: "the answer", phase: "final_answer" }];
      const other = { id: "turn-0", status: "completed", items: [{ type: "userMessage", id: "o", clientId: "agent-bus:other" }, { type: "agentMessage", id: "w", text: "not this", phase: "final_answer" }] };
      if (found === "finished") history = [other, { id: "turn-1", status: "completed", items }];
      // Still running when it subscribes: its user item is written and the rest streams, before or after the snapshot.
      else history = [{ id: "turn-1", status: "inProgress", items: [items[0]!] }];
      if (found === "running") setTimeout(rest, 50);
    },
    async compact() {},
    async quiesce() {},
    async subscribe() {
      if (found === "ending") rest();
      this.subscribed = true;
      return { turns: history };
    },
  };
  const r = await bridged(codexControls(codex, turns));
  try {
    expect(await r.next()).toEqual({ kind: "ready", id: "thread-tui" });
    r.write({ kind: "prompt", id: question, text: "how?" });
    expect(await r.next()).toEqual({ kind: "answer", id: question, text: "the answer" });
    expect(codex.subscribed).toBe(true);
  } finally { await r.close(); }
}, 20_000);

// A held event for a turn the snapshot shows ended is stale: replayed, it would make that turn active again, and the
// next question would wait on it and miss its own.
test("ab-codex answers the next panel question after one caught up from a finished turn", async () => {
  const turns = new CodexTurns();
  turns.thread = "thread-tui";
  const emit = (turn: string, method: string, params: NativeEvent) => turns.observe({ method, params: { threadId: "thread-tui", turnId: turn, ...params } });
  const answered = (turn: string, id: string, text: string) => [{ type: "userMessage", id: "u" + turn, clientId: "agent-bus:" + id }, { type: "agentMessage", id: "a" + turn, text, phase: "final_answer" }];
  let history: NativeEvent[] = [];
  const codex = {
    subscribed: false,
    async deliver(_text: string, id: string) {
      if (!this.subscribed) { history = [{ id: "turn-A", status: "completed", items: answered("A", id, "answer A") }]; return; }
      const [user, agent] = answered("B", id, "answer B");
      setTimeout(() => {
        emit("turn-B", "turn/started", { turn: { id: "turn-B" } });
        emit("turn-B", "item/started", { item: user! });
        emit("turn-B", "item/started", { item: { type: "agentMessage", id: "aB" } });
        emit("turn-B", "item/completed", { item: agent! });
        emit("turn-B", "turn/completed", { turn: { id: "turn-B", status: "completed" } });
      }, 20);
    },
    async compact() {},
    async quiesce() {},
    async subscribe() {
      emit("turn-A", "turn/started", { turn: { id: "turn-A" } }); // held, and older than the snapshot
      this.subscribed = true;
      return { turns: history };
    },
  };
  const r = await bridged(codexControls(codex, turns));
  try {
    expect(await r.next()).toEqual({ kind: "ready", id: "thread-tui" });
    r.write({ kind: "prompt", id: question, text: "A?" });
    expect(await r.next()).toEqual({ kind: "answer", id: question, text: "answer A" });
    expect(turns.active).toBe("");
    r.write({ kind: "prompt", id: question, text: "B?" });
    expect(await r.next()).toEqual({ kind: "answer", id: question, text: "answer B" });
  } finally { await r.close(); }
}, 20_000);

test("ab-opencode answers a panel question from its own server's session events", async () => {
  const turns = new OpenCodeTurns("ses_1");
  const emit = (type: string, data: NativeEvent, seq: number) => turns.observe({ type, data: { sessionID: "ses_1", ...data }, durable: { seq } });
  const opencode = {
    async deliver(_text: string, id: string) {
      const item = { assistantMessageID: "m", ordinal: 0 };
      emit("session.inbox.enqueued", { inboxID: "in", item: { payload: { metadata: { source: "agent-bus", message_id: id } } } }, 1);
      emit("session.inbox.delivered", { inboxID: "in" }, 2);
      emit("session.text.started", item, 3);
      emit("session.text.ended", { ...item, text: "the answer" }, 4);
      emit("session.execution.succeeded", {}, 5);
    },
    async compact() {},
    interrupts: 0,
    async quiesce() { this.interrupts++; },
  };
  let connected = false;
  const r = await bridged(opencodeControls(opencode, turns, () => connected));
  try {
    expect(await r.next()).toEqual({ kind: "ready", id: "ses_1" });
    // A lost event stream refuses rather than loses the answer.
    r.write({ kind: "prompt", id: question, text: "how?" });
    expect((await r.next()).kind).toBe("failed");
    connected = true;
    r.write({ kind: "prompt", id: question, text: "how?" });
    expect(await r.next()).toEqual({ kind: "answer", id: question, text: "the answer" });
    // Queued behind the terminal's turn: a stop must not interrupt that turn, nor say the question stopped.
    opencode.deliver = async (_text, id) => {
      emit("session.inbox.enqueued", { inboxID: "in2", item: { payload: { metadata: { source: "agent-bus", message_id: id } } } }, 6);
    };
    r.write({ kind: "prompt", id: question, text: "queued?" });
    r.write({ kind: "stop", id: question });
    await Bun.sleep(20);
    expect(opencode.interrupts).toBe(0);
    emit("session.inbox.delivered", { inboxID: "in2" }, 7);
    r.write({ kind: "stop", id: question });
    expect(await r.next()).toEqual({ kind: "failed", id: question, text: "The question was stopped." });
    expect(opencode.interrupts).toBe(1);
  } finally { await r.close(); }
}, 20_000);

test("an Ask AI start without the person's login says how to sign in", () => {
  mkdirSync(scratch, { recursive: true });
  const dir = mkdtempSync(join(scratch, "login-"));
  try {
    const runtime = join(dir, "runtime");
    const set = (code: number, out = "") => writeFileSync(runtime, `#!/bin/sh\necho '${out}'\nexit ${code}\n`, { mode: 0o700 });
    set(0);
    expect(() => askAILogin("codex", [runtime], process.env)).not.toThrow();
    set(1);
    expect(() => askAILogin("codex", [runtime], process.env)).toThrow("Sign in to Codex with `codex login` once on your runner host, then select Start or Start again in the Ask AI panel.");
    set(0, '[{"connections":[{"type":"credential"}]}]');
    expect(() => askAILogin("opencode", [runtime], process.env)).not.toThrow();
    set(0, "[]");
    expect(() => askAILogin("opencode", [runtime], process.env)).toThrow("Sign in to OpenCode with `opencode auth login` once on your runner host, then select Start or Start again in the Ask AI panel.");
  } finally { rmSync(dir, { recursive: true, force: true }); }
});

// ab-codex end to end: the real launcher, the scratch bus, and a stand-in
// Codex whose App Server streams a turn's items back as Codex does and whose
// TUI opens the thread the launcher then binds.
const codexStandIn = (dir: string) => `#!${process.execPath}
import { copyFileSync, existsSync, writeFileSync } from "node:fs";
const args = process.argv.slice(2), dir = ${JSON.stringify(dir)};
if (args[0] === "login") process.exit(process.env.TEST_LOGGED_OUT ? 1 : 0);
if (args[0] === "app-server") {
  const config = args.filter((a, i) => args[i - 1] === "-c");
  writeFileSync(dir + "/app-server.json", JSON.stringify({ askAI: config.filter(c => c.startsWith("mcp_servers.ask_ai=")),
    trust: config.filter(c => c.startsWith("projects=")),
    admin: config.some(c => c.includes("agent-bus-ask-ai-admin")) || !!process.env.AGENT_BUS_ADMIN_TOKEN,
    bridge: process.env.AGENT_BUS_ASK_AI_BRIDGE ?? null, path: process.env.PATH, bus: Object.fromEntries(Object.entries(process.env).filter(([k]) => /^AGENT_BUS_(SESSION_FILE|ADDR|TOKEN|NAME)$/.test(k))) }));
  // As Codex does: turn and item events reach only a connection that started or resumed the thread, and a
  // thread the TUI started has no rollout to resume until its first turn begins.
  const thread = { id: "thread-from-codex", cwd: process.cwd(), turns: [] };
  const clients = new Set(), subscribed = new Set();
  let rollout = !!process.env.TEST_EXISTING;
  let writerConflicts = 0;
  const activeWriter = process.env.TEST_ACTIVE_WRITER;
  // With TEST_ASKS it asks the launcher the first time that this has the thread: the person's, and then one of the bus tools' own.
  let asks = !!process.env.TEST_ASKS;
  const answers = {};
  const listen = args[args.indexOf("--listen") + 1];
  const unix = listen.startsWith("unix://");
  const server = Bun.serve({ ...(unix ? { unix: listen.slice("unix://".length) } : { hostname: "127.0.0.1", port: 0 }),
    fetch: (req, s) => s.upgrade(req) ? undefined : new Response("ready"),
    websocket: { open: ws => clients.add(ws), close: ws => { clients.delete(ws); subscribed.delete(ws); }, message(ws, data) {
      const m = JSON.parse(String(data));
      if (!m.method && m.id >= 9000) {
        answers[m.id] = m.error?.code ?? m.result.action;
        const session = process.env.AGENT_BUS_SESSION_FILE;
        if (session) copyFileSync(session.replace(/[^/]*$/, "app-server.log"), dir + "/session.log");
        writeFileSync(dir + "/answers.json", JSON.stringify(answers));
        return;
      }
      const turnId = "turn-" + (thread.turns.length + 1);
      const notify = (method, params) => { for (const c of subscribed) c.send(JSON.stringify({ method, params: { threadId: thread.id, turnId, ...params } })); };
      let result = {}, error;
      if (m.method === "thread/list") result = { data: process.env.TEST_EXISTING ? [thread] : [] };
      if (m.method === "thread/loaded/list") result = { data: existsSync(dir + "/tui-ready") ? [thread.id] : [] };
      if (m.method === "thread/read") result = { thread };
      if (m.method === "thread/start") { subscribed.add(ws); result = { thread }; }
      else if (m.method === "thread/resume" && (activeWriter === "always" || writerConflicts++ < Number(activeWriter || 0))) error = { code: -32600, message: "thread " + thread.id + " already has an active writer" };
      else if (m.method === "thread/resume" && rollout) { subscribed.add(ws); result = { thread: { ...thread, turns: m.params.excludeTurns ? [] : thread.turns } }; }
      else if (m.method === "thread/resume") error = { code: -32600, message: "no rollout found for thread id " + thread.id };
      if (m.method === "thread/turns/list") result = { data: thread.turns.slice(-m.params.limit).reverse() };
      if (m.method === "turn/start") result = { turn: { id: turnId } };
      if (m.id !== undefined) ws.send(JSON.stringify(error ? { id: m.id, error } : { id: m.id, result }));
      if (asks && ["thread/resume", "turn/start"].includes(m.method)) {
        asks = false;
        ws.send(JSON.stringify({ id: 9001, method: "item/tool/requestUserInput", params: { questions: [] } }));
        ws.send(JSON.stringify({ id: 9002, method: "mcpServer/elicitation/request", params: { serverName: "agent-bus", mode: "form", _meta: { codex_approval_kind: "mcp_tool_call", tool_name: "ab_reply" } } }));
      }
      if (m.method === "turn/start") {
        rollout = true;
        const items = [{ type: "userMessage", id: "u", clientId: m.params.clientUserMessageId },
          { type: "agentMessage", id: "a", phase: "final_answer", text: "answer to: " + m.params.input[0].text }];
        notify("turn/started", { turn: { id: turnId } });
        notify("item/started", { item: items[0] });
        notify("item/started", { item: { type: "agentMessage", id: "a" } });
        notify("item/completed", { item: items[1] });
        notify("turn/completed", { turn: { id: turnId, status: "completed" } });
        thread.turns.push({ id: turnId, status: "completed", items });
      }
    } } });
  if (!unix) console.log("  listening on: ws://127.0.0.1:" + server.port);
} else {
  // The TUI: it opens the thread, and leaves when the test is done with it.
  // The bus environment each TUI run was given, and what a rename and a fork through the control endpoint answer.
  const run = (existsSync(dir + "/tui-runs") ? Number(require("node:fs").readFileSync(dir + "/tui-runs", "utf8")) : 0) + 1;
  writeFileSync(dir + "/tui-runs", String(run));
  writeFileSync(dir + "/tui-args-" + run + ".json", JSON.stringify(args));
  writeFileSync(dir + "/tui-env-" + run + ".json", JSON.stringify(Object.fromEntries(Object.entries(process.env).filter(([k]) => k.startsWith("AGENT_BUS_")))));
  writeFileSync(dir + "/tui-env.json", JSON.stringify(Object.fromEntries(Object.entries(process.env).filter(([k]) => k.startsWith("AGENT_BUS_")))));
  if (process.env.AGENT_BUS_CONTROL_ADDR) {
    const ask = async (path, body) => { const r = await fetch(process.env.AGENT_BUS_CONTROL_ADDR + path, { method: "POST", headers: { authorization: "Bearer " + process.env.AGENT_BUS_CONTROL_TOKEN }, body: JSON.stringify(body) }); return { status: r.status, text: await r.text() }; };
    writeFileSync(dir + "/tui-rename.json", JSON.stringify(await ask("/rename", { name: "renamed" })));
    writeFileSync(dir + "/tui-fork.json", JSON.stringify(await ask("/fork", { id: "0f0e0d0c-0b0a-4908-8706-050403020100" })));
    writeFileSync(dir + "/tui-take-over.json", JSON.stringify(await ask("/take-over", { name: ${JSON.stringify(ASK_NAME)} })));
  }
  // A crash on the first run, for a launcher started with --restart.
  if (process.env.TEST_CRASH_ONCE && run === 1) process.exit(3);
  writeFileSync(dir + "/tui-ready", "");
  for (let i = 0; i < 400 && !(existsSync(dir + "/done") && (!process.env.TEST_ASKS || existsSync(dir + "/answers.json"))); i++) await Bun.sleep(50);
  process.exit(0);
}
`;

// ab-opencode's counterpart: a v2 server whose event stream carries a
// prompt's inbox and text events as OpenCode's does, and its TUI.
const opencodeStandIn = (dir: string) => `#!${process.execPath}
import { existsSync, writeFileSync } from "node:fs";
const args = process.argv.slice(2), dir = ${JSON.stringify(dir)};
if (args[0] === "auth") { console.log(process.env.TEST_LOGGED_OUT ? "[]" : JSON.stringify([{ connections: [{ type: "credential" }] }])); process.exit(0); }
if (args[0] === "serve") {
  const config = JSON.parse(process.env.OPENCODE_CONFIG_CONTENT || "{}");
  writeFileSync(dir + "/server.json", JSON.stringify({ askAI: config.mcp?.servers?.["ask-ai"] ?? null,
    admin: JSON.stringify(config).includes("agent-bus-ask-ai-admin") || !!process.env.AGENT_BUS_ADMIN_TOKEN,
    bridge: process.env.AGENT_BUS_ASK_AI_BRIDGE ?? null, path: process.env.PATH, bus: Object.fromEntries(Object.entries(process.env).filter(([k]) => /^AGENT_BUS_(SESSION_FILE|ADDR|TOKEN|NAME)$/.test(k))) }));
  const session = { id: "ses_fromopencode", title: null, directory: process.cwd(), location: { directory: process.cwd() } };
  const streams = new Set(), encoder = new TextEncoder();
  let seq = 0;
  const emit = (type, data) => { const line = "data: " + JSON.stringify({ type, data: { sessionID: session.id, ...data }, durable: { seq: ++seq } }) + "\\n\\n"; for (const c of streams) c.enqueue(encoder.encode(line)); };
  const port = Number(args[args.indexOf("--port") + 1]);
  const server = Bun.serve({ hostname: "127.0.0.1", port, idleTimeout: 0, async fetch(req) {
    const url = new URL(req.url), reply = data => Response.json({ data });
    if (url.pathname === "/api/config") return reply([]);
    if (url.pathname === "/api/event") return new Response(new ReadableStream({ start: c => { streams.add(c); c.enqueue(encoder.encode(": open\\n\\n")); } }), { headers: { "content-type": "text/event-stream" } });
    if (url.pathname === "/api/session" && req.method === "GET") return reply(process.env.TEST_EXISTING ? [session] : []);
    if (url.pathname === "/api/session" && req.method === "POST") { writeFileSync(dir + "/created", ""); return reply(session); }
    if (url.pathname === "/api/session/" + session.id) return reply(session);
    if (url.pathname === "/api/session/" + session.id + "/message") return reply([]);
    if (url.pathname === "/api/session/" + session.id + "/prompt") {
      const body = await req.json();
      const item = { assistantMessageID: "m" + seq, ordinal: 0 };
      setTimeout(() => {
        emit("session.inbox.enqueued", { inboxID: "in" + seq, item: { payload: { metadata: body.metadata } } });
        emit("session.inbox.delivered", { inboxID: "in" + (seq - 1) });
        emit("session.text.started", item);
        emit("session.text.ended", { ...item, text: "answer to: " + body.text });
        emit("session.execution.succeeded", {});
      }, 10);
      return reply({ id: "msg_1", sessionID: session.id });
    }
    return new Response("not found", { status: 404 });
  } });
  console.log("server listening on http://127.0.0.1:" + server.port);
} else {
  // The bus environment each TUI run was given, and what a rename and a fork through the control endpoint answer.
  const run = (existsSync(dir + "/tui-runs") ? Number(require("node:fs").readFileSync(dir + "/tui-runs", "utf8")) : 0) + 1;
  writeFileSync(dir + "/tui-runs", String(run));
  writeFileSync(dir + "/tui-args-" + run + ".json", JSON.stringify(args));
  writeFileSync(dir + "/tui-env-" + run + ".json", JSON.stringify(Object.fromEntries(Object.entries(process.env).filter(([k]) => k.startsWith("AGENT_BUS_")))));
  writeFileSync(dir + "/tui-env.json", JSON.stringify(Object.fromEntries(Object.entries(process.env).filter(([k]) => k.startsWith("AGENT_BUS_")))));
  if (process.env.AGENT_BUS_CONTROL_ADDR) {
    const ask = async (path, body) => { const r = await fetch(process.env.AGENT_BUS_CONTROL_ADDR + path, { method: "POST", headers: { authorization: "Bearer " + process.env.AGENT_BUS_CONTROL_TOKEN }, body: JSON.stringify(body) }); return { status: r.status, text: await r.text() }; };
    writeFileSync(dir + "/tui-rename.json", JSON.stringify(await ask("/rename", { name: "renamed" })));
    writeFileSync(dir + "/tui-fork.json", JSON.stringify(await ask("/fork", { id: "0f0e0d0c-0b0a-4908-8706-050403020100" })));
    writeFileSync(dir + "/tui-take-over.json", JSON.stringify(await ask("/take-over", { name: ${JSON.stringify(ASK_NAME)} })));
  }
  // A crash on the first run, for a launcher started with --restart.
  if (process.env.TEST_CRASH_ONCE && run === 1) process.exit(3);
  for (let i = 0; i < 400 && !existsSync(dir + "/done"); i++) await Bun.sleep(50);
  process.exit(0);
}
`;


// One launcher run of a runtime with its stand-in: with a bridge, the runner's
// end of it; without, an ordinary start that ends at once.
async function runtimeRun(runtime: "codex" | "opencode", dir: string, bus: string, opts: { bridge: boolean; loggedOut?: boolean; args?: string[]; env?: Record<string, string>; work?: string }) {
  const work = join(dir, opts.work ?? "work");
  mkdirSync(work, { recursive: true });
  const bridge = join(dir, "bridge.sock");
  const listener = createServer();
  if (opts.bridge) { listener.listen(bridge); await once(listener, "listening"); }
  const socket = once(listener, "connection").then(([s]) => s as Socket);
  writeFileSync(join(dir, runtime), runtime === "codex" ? codexStandIn(dir) : opencodeStandIn(dir), { mode: 0o700 });
  const env: Record<string, string> = Object.fromEntries(Object.entries(process.env).filter(([k]) => !k.startsWith("AGENT_BUS_") && !["AB_TAB_TITLE", "HC_TERMINAL_ID", "HC_TERMINAL_SOCKET"].includes(k) && !/_proxy$/i.test(k))) as Record<string, string>;
  Object.assign(env, { HOME: dir, XDG_STATE_HOME: join(dir, "state"), XDG_DATA_HOME: join(dir, "data"), CODEX_HOME: join(dir, "codex-home"),
    CODEX_BIN: join(dir, "codex"), OPENCODE_BIN: join(dir, "opencode"), AGENT_BUS_ADDR: bus, AB_TEST_BUS: bus, AGENT_BUS_TOKEN: callerToken, TEST_LOGGED_OUT: opts.loggedOut ? "1" : "", ...opts.env });
  if (opts.bridge) Object.assign(env, { AB_LAUNCHER: "new", AGENT_BUS_ASK_AI_BRIDGE: bridge, ASK_AI_CLI: "/srv/ab/src/agent-bus", AGENT_BUS_NAME: ASK_NAME, ...opts.env });
  else writeFileSync(join(dir, "done"), "");
  const proc = Bun.spawn(launcherCommand(runtime, ...(opts.args ?? [])), { cwd: work, env, stdout: "pipe", stderr: "pipe" });
  const finish = async () => {
    writeFileSync(join(dir, "done"), "");
    const code = await within(proc.exited, 15_000);
    if (code !== 0) { proc.kill("SIGKILL"); console.log(await within(new Response(proc.stderr).text(), 1000)); }
    listener.close();
    return code;
  };
  const server = async () => Bun.file(join(dir, runtime === "codex" ? "app-server.json" : "server.json")).json();
  if (!opts.bridge) return { finish, server, next: async () => undefined, write: (_: object) => {} };
  const s = await within(socket, 20_000);
  if (!s) await finish();
  expect(s).toBeDefined(); // the launcher connected to the bridge
  const rows = createInterface({ input: s! })[Symbol.asyncIterator]();
  // A bridge that ends or stays silent yields undefined, which fails the packet assertion that expected more.
  const next = async () => { const row = await within(rows.next(), 20_000); return row && !row.done ? JSON.parse(row.value) : undefined; };
  const write = (packet: object) => { s!.write(JSON.stringify(packet) + "\n"); };
  return { next, write, finish, server };
}

test.if(process.platform === "linux")("ab-codex uses a private Unix socket inside Herdr", async () => {
  mkdirSync(scratch, { recursive: true });
  const dir = mkdtempSync(join(scratch, "codex-herdr-"));
  const bus = scratchBus();
  try {
    const launched = await runtimeRun("codex", dir, bus.addr, { bridge: false, env: {
      HC_TERMINAL_ID: "t1", HC_TERMINAL_SOCKET: "/run/herdr-fixture.sock", TEST_EXISTING: "1",
    } });
    expect(await launched.finish()).toBe(0);
    const args = await Bun.file(join(dir, "tui-args-1.json")).json() as string[];
    const remote = args[args.indexOf("--remote") + 1]!;
    expect(remote).toStartWith("unix://");
    expect(args).not.toContain("--remote-auth-token-env");
    expect(existsSync(remote.slice("unix://".length))).toBe(false);
    expect(args).toContain("thread-from-codex");
  } finally { bus.server.stop(true); rmSync(dir, { recursive: true, force: true }); }
}, 30_000);

test("ab-codex leaves Codex's questions to the person's terminal, and an Ask AI session refuses them", async () => {
  mkdirSync(scratch, { recursive: true });
  const dir = mkdtempSync(join(scratch, "codex-asks-"));
  const bus = scratchBus();
  try {
    for (const [name, bridge, want] of [["person", false, { 9002: "accept" }], ["ask-ai", true, { 9001: -32601, 9002: "accept" }]] as const) {
      const launched = await runtimeRun("codex", join(dir, name), bus.addr, { bridge, env: { TEST_ASKS: "1", TEST_EXISTING: bridge ? "" : "1" } });
      if (bridge) {
        expect(await launched.next()).toMatchObject({ kind: "ready" });
        launched.write({ kind: "prompt", id: question, text: "how?" });
        expect(await launched.next()).toMatchObject({ kind: "answer" });
      }
      expect(await launched.finish()).toBe(0);
      expect(await Bun.file(join(dir, name, "answers.json")).json()).toEqual(want);
    }
    expect(readFileSync(join(dir, "person", "session.log"), "utf8")).toContain("left to the terminal: item/tool/requestUserInput\n");
  } finally { bus.server.stop(true); rmSync(dir, { recursive: true, force: true }); }
}, 60_000);

// The trust -c is TOML read by Codex, so the launch folder must come back as exactly one key, whatever it holds.
const trusted = (arg: string) => Object.keys((Bun.TOML.parse(arg) as { projects: Record<string, { trust_level: string }> }).projects);

test("an ordinary ab-codex start trusts exactly its launch folder, in the App Server and the TUI, whatever its name holds", async () => {
  mkdirSync(scratch, { recursive: true });
  const dir = mkdtempSync(join(scratch, "codex-trust-"));
  const bus = scratchBus();
  try {
    const name = 'q"uote\\back[bracket].dot';
    const launched = await runtimeRun("codex", dir, bus.addr, { bridge: false, work: name });
    expect(await launched.finish()).toBe(0);
    const work = join(dir, name);
    const want = 'projects={' + JSON.stringify(work) + '={trust_level="trusted"}}';
    expect((await launched.server()).trust).toEqual([want]);
    const args = await Bun.file(join(dir, "tui-args-1.json")).json() as string[];
    expect(args.filter((a, i) => args[i - 1] === "-c" && a.startsWith("projects="))).toEqual([want]);
    expect(trusted(want)).toEqual([work]);
  } finally { bus.server.stop(true); rmSync(dir, { recursive: true, force: true }); }
}, 30_000);

test("ab-codex retries its directory's thread while Codex releases the writer", async () => {
  mkdirSync(scratch, { recursive: true });
  const dir = mkdtempSync(join(scratch, "codex-writer-"));
  const bus = scratchBus();
  const env = { TEST_EXISTING: "1" };
  try {
    const blocked = await runtimeRun("codex", join(dir, "blocked"), bus.addr, {
      bridge: false, env: { ...env, TEST_ACTIVE_WRITER: "always" },
    });
    expect(await blocked.finish()).toBe(1);
    expect(bus.records.size).toBe(0);
    expect(existsSync(join(dir, "blocked", "tui-ready"))).toBe(false);

    const plain = await runtimeRun("codex", join(dir, "plain"), bus.addr, {
      bridge: false, env: { ...env, TEST_ACTIVE_WRITER: "1" },
    });
    expect(await plain.finish()).toBe(0);
    const args = await Bun.file(join(dir, "plain", "tui-args-1.json")).json() as string[];
    expect(args.slice(args.indexOf("resume"), args.indexOf("resume") + 2)).toEqual(["resume", "thread-from-codex"]);
    const tui = await Bun.file(join(dir, "plain", "tui-env.json")).json();
    expect(tui.AGENT_BUS_SESSION_ID).toBe("thread-from-codex");
    expect(bus.seen).toContain("/register");
  } finally { bus.server.stop(true); rmSync(dir, { recursive: true, force: true }); }
}, 30_000);

for (const [runtime, id] of [["codex", "thread-from-codex"], ["opencode", "ses_fromopencode"]] as const) {
  test(`ab-${runtime}'s Ask AI start answers a panel question from the person's own session, and an ordinary start is unchanged`, async () => {
    mkdirSync(scratch, { recursive: true });
    const dir = mkdtempSync(join(scratch, runtime + "-"));
    const bus = scratchBus();
    try {
      const r = await runtimeRun(runtime, join(dir, "in"), bus.addr, { bridge: true });
      try {
        expect(await r.next()).toEqual({ kind: "ready", id });
        r.write({ kind: "prompt", id: question, text: "how?" });
        // The fixture echoes the turn it got: the person-mode instructions, then the question.
        const turn = "answer to: " + askAITurnText("how?");
        expect(await r.next()).toEqual({ kind: "answer", id: question, text: turn });
      } finally { expect(await r.finish()).toBe(0); }
      // Ask AI builds no proposals (RD222): the runtime gets no ask-ai MCP server. The bridge stays with the launcher.
      const server = await r.server();
      expect(server.askAI).toEqual(runtime === "codex" ? [] : null);
      // No admin MCP and no person token for a runtime whose session still takes bus delivery.
      expect(server.admin).toBe(false);
      expect(server.bridge).toBeNull();
      // Nor a session's name for the commands that run there: they are the person's.
      expect(server.bus).toEqual({});
      // The turn runs in the server: it finds the person's agent-bus CLI there, first on PATH.
      expect(server.path.split(":")[0]).toBe("/srv/ab/src");
      // J178, T-96: the session acts as the person. The launcher's one write registers the person's fixed
      // Ask AI name with an empty allow list, so the person's other agents cannot reach it; it mints no token
      // and hands the TUI no bus identity, and the name is never renamed.
      expect([...new Set(bus.seen)].filter(p => !["/identity", "/status", "/ls"].includes(p))).toEqual(["/register"]);
      expect(bus.records.get(ASK_NAME)?.allow).toEqual([]);
      const tuiEnv = await Bun.file(join(dir, "in", "tui-env.json")).json() as Record<string, string>;
      for (const key of ["AGENT_BUS_TOKEN", "AGENT_BUS_NAME", "AGENT_BUS_SESSION_FILE"]) expect(tuiEnv[key], key).toBeUndefined();
      const renamed = await Bun.file(join(dir, "in", "tui-rename.json")).json() as { status: number; text: string };
      expect(renamed).toEqual({ status: 400, text: "an Ask AI session keeps the person's fixed Ask AI name; it is not renamed" });

      const out = await runtimeRun(runtime, join(dir, "out"), bus.addr, { bridge: true, loggedOut: true });
      try { expect(await out.next()).toMatchObject({ kind: "unavailable", login: "Sign-in required" }); }
      finally { expect(await out.finish()).toBe(0); }

      // An ordinary start is the same there.
      const plain = await runtimeRun(runtime, join(dir, "plain"), bus.addr, { bridge: false });
      expect(await plain.finish()).toBe(0);
      const ordinary = await plain.server();
      expect(runtime === "codex" ? ordinary.askAI : ordinary.askAI).toEqual(runtime === "codex" ? [] : null);
      // Its shell has the session's name: the private file, and the bus that the file is for. No token.
      expect(ordinary.bus).toEqual({ AGENT_BUS_SESSION_FILE: expect.stringMatching(/\/runs\/[^/]+\/bus-env\.json$/), AGENT_BUS_ADDR: bus.addr });
    } finally { bus.server.stop(true); rmSync(dir, { recursive: true, force: true }); }
  }, 90_000);
}

// J178, J185: an Ask AI Codex or OpenCode session acts as the person. Each start opens a new session, as Claude's
// does, never one of the person's own, and an ordinary start leaves Ask AI's alone in turn. It never holds a bus
// identity: not on a start, not after its TUI crashes and is restarted, and never through a fork.
for (const [runtime, id] of [["codex", "thread-from-codex"], ["opencode", "ses_fromopencode"]] as const) {
  test(`ab-${runtime}'s Ask AI start opens a new session beside the person's own, and its restarted TUI and a fork make no bus write`, async () => {
    mkdirSync(scratch, { recursive: true });
    const dir = mkdtempSync(join(scratch, runtime + "-resume-"));
    const bus = scratchBus();
    const writes = () => [...new Set(bus.seen)].filter(p => !["/identity", "/status", "/ls"].includes(p));
    const reset = () => { for (const f of ["done", "created", "tui-runs", "tui-args-1.json", "tui-env.json", "tui-rename.json", "tui-fork.json", "tui-take-over.json", "bridge.sock"]) rmSync(join(dir, f), { force: true }); };
    // Codex resumes by the TUI's resume argument; OpenCode starts fresh by creating a session.
    const resumed = async () => runtime === "codex" ? (await Bun.file(join(dir, "tui-args-1.json")).json() as string[]).includes("resume") : !existsSync(join(dir, "created"));
    const askAI = async (env: Record<string, string>, args: string[] = []) => {
      const r = await runtimeRun(runtime, dir, bus.addr, { bridge: true, args, env: { TEST_EXISTING: "1", ...env } });
      try {
        expect(await r.next()).toEqual({ kind: "ready", id });
        for (let i = 0; i < 100 && env.TEST_CRASH_ONCE && !existsSync(join(dir, "tui-env-2.json")); i++) await Bun.sleep(50);
      } finally { expect(await r.finish()).toBe(0); }
    };
    try {
      // The person's own transcript, bound to nothing, as in their home directory: Ask AI starts fresh beside it,
      // and its TUI crashes once and is restarted.
      await askAI({ TEST_CRASH_ONCE: "1" }, ["--restart=1"]);
      expect(await resumed()).toBe(false);
      // One owner-only registration of the fixed name, even across the TUI restart.
      expect(writes()).toEqual(["/register"]);
      expect(bus.records.get(ASK_NAME)?.allow).toEqual([]);
      for (const run of [1, 2]) {
        const tuiEnv = await Bun.file(join(dir, `tui-env-${run}.json`)).json() as Record<string, string>;
        for (const key of ["AGENT_BUS_TOKEN", "AGENT_BUS_NAME", "AGENT_BUS_SESSION_FILE"]) expect(tuiEnv[key], `run ${run} ${key}`).toBeUndefined();
      }
      expect(await Bun.file(join(dir, "tui-fork.json")).json()).toEqual({ status: 400, text: "an Ask AI session keeps the person's fixed Ask AI name; it is not forked" });
      expect(await Bun.file(join(dir, "tui-rename.json")).json()).toEqual({ status: 400, text: "an Ask AI session keeps the person's fixed Ask AI name; it is not renamed" });
      expect(await Bun.file(join(dir, "tui-take-over.json")).json()).toEqual({ status: 409, text: "an Ask AI session keeps its name; end it from Ask AI" });
      reset();
      // An ordinary start refuses it by id, and otherwise leaves it alone, starting its own under a bus name (the
      // fixture's new session has the same id).
      const pick = await runtimeRun(runtime, dir, bus.addr, { bridge: false, args: runtime === "codex" ? ["resume", id] : ["--session", id], env: { TEST_EXISTING: "1" } });
      expect(await pick.finish()).not.toBe(0);
      reset();
      const plain = await runtimeRun(runtime, dir, bus.addr, { bridge: false, env: { TEST_EXISTING: "1" } });
      expect(await plain.finish()).toBe(0);
      expect(await resumed()).toBe(false);
      expect(writes()).toContain("/register");
    } finally { bus.server.stop(true); rmSync(dir, { recursive: true, force: true }); }
  }, 120_000);
}

test("a runtime session that never binds is refused with its own text, not left waiting", async () => {
  mkdirSync(scratch, { recursive: true });
  const dir = mkdtempSync(join(scratch, "unbound-"));
  const path = join(dir, "bridge.sock");
  const listener = createServer().listen(path);
  try {
    await once(listener, "listening");
    const connected = once(listener, "connection").then(([s]) => s as Socket);
    const bridge = new AskAIBridge(path);
    const served = bridge.serve(() => askAIBound<Controls>(() => undefined, 300, CODEX_UNBOUND), "Codex could not open the Ask AI session.");
    const rows = createInterface({ input: await connected })[Symbol.asyncIterator]();
    const row = await within(rows.next(), 5_000);
    expect(row && !row.done ? JSON.parse(row.value) : undefined).toEqual({ kind: "unavailable", text: CODEX_UNBOUND });
    await served;
    // A session that binds is returned as soon as it does.
    let thread: string | undefined;
    setTimeout(() => { thread = "thread-late"; }, 150);
    expect(await askAIBound(() => thread, 5_000, CODEX_UNBOUND)).toBe("thread-late");
  } finally { listener.close(); rmSync(dir, { recursive: true, force: true }); }
});

// Slice 5c: Ask AI acts as the person, through the admin MCP under its own
// name; the safe tools and read verbs run unasked, the destructive ones are denied.
const PERSON = "env -u AGENT_BUS_TOKEN -u AGENT_BUS_SESSION_FILE -u AGENT_BUS_NAME agent-bus";
// Destructive, and credential_issue (the Owner's /token issues any principal's bearer); registration (Q451) is allowed.
const DESTRUCTIVE = ["record_deactivate", "record_retire", "record_transfer", "record_remove", "user_replace-key", "user_deactivate", "credential_remove",
  "credential_rotate", "group_transfer", "mount_remove", "agent_stop", "agent_disable", "instance_delete"];
const CLI = ["status", "ls", "help", "logs", "holders", "may-send", "register", "ack", "done", "unsubscribe", "group", "lock", "try-lock",
  "extend", "config", "call", "send", "reply", "publish", "schedule", "kv", "bigfile", "release", "manage", "unregister", "stop",
  "token", "secret", "enrol", "consume", "run", "cli"];

// Claude's Bash rule check in auto mode, as seen on claude 2.1.336: a deny
// matches the command as written or past its env wrapper; an allow only as
// written; a command no rule names is unlisted, and auto mode may run it.
type Ruling = "denied" | "allowed" | "unlisted";
function ruling(command: string): Ruling {
  // `:*` is a prefix of whole words; any other `*` matches any text (both seen live).
  const matcher = (rule: string) => {
    const body = rule.slice("Bash(".length, -")".length);
    if (body.endsWith(":*")) { const p = body.slice(0, -2); return (c: string) => c === p || c.startsWith(p + " "); }
    const re = new RegExp("^" + body.split("*").map(s => s.replace(/[.+?^${}()|[\]\\]/g, "\\$&")).join(".*") + "$");
    return (c: string) => re.test(c);
  };
  const rules = (list: string[]) => list.filter(r => r.startsWith("Bash(")).map(matcher);
  const bare = command.replace(/^env( -u \S+)* /, "");
  if (rules(askAIClaudeDenied()).some(m => m(command) || m(bare))) return "denied";
  return rules(askAIClaudeAllowed()).some(m => m(command)) ? "allowed" : "unlisted";
}

test("Ask AI runs every command as the person, removals, credentials and runner messages included, and never one aimed at another socket", () => {
  const run = ["secret '#a@r'", "secret '#a@r' value", "kv delete r k", "kv json r k '[]'", "schedule delete 7", "bigfile rm r n",
    "release r n --force", "token '#a@r'", "token '#a@r' --rotate", "manage '#a@r' --status=inactive", "manage '#a@r' --owner=bob",
    "unregister '#a@r'", "stop '#a@r'", "enrol bob",
    "call '#runner/p@r' stop", "call --wait=5s '#runner/p-user@r' disable x", "send '#runner/p@r' stop", "reply --to='#runner/p@r' stop",
    "publish --channel=c hi", "schedule add r '0 * * * *' '#runner/p@r' stop", "schedule in r 1m '#a@r' hi", "schedule at r 12:00 '#a@r' hi",
    "schedule edit 7 --body=stop", "schedule enable 7", "schedule run 7",
    "status", "ls --tag=x", "help kv", "logs '#a@r'", "holders r", "may-send '#a@r'", "register '#a@r'", "ack 1", "done 1", "unsubscribe c", "group @g",
    "lock r n", "try-lock r n", "extend r n", "config '#a@r'", "config '#a@r' '{}'", "schedule list", "schedule get 7", "schedule disable 7",
    "call '#mx/ceo' status", "call --wait=30s '#a@r' 'how are you'", "send '#a@r' hi", "reply 1 ok", "reply --to='#a@r' done",
    "kv get r k", "kv set r k v", "kv inc r k", "bigfile ls r", "bigfile get r n -o f", "bigfile put r n f", "consume", "run '#a@r' x", "cli"];
  for (const c of run) {
    expect(ruling(`${PERSON} ${c}`), c).toBe("allowed");
    // A bare agent-bus may act as the session's own agent: never pre-approved, left to auto mode's judgement.
    expect(ruling(`agent-bus ${c}`), c).toBe("unlisted");
  }
  // --addr points the command at another socket, and so at someone other than the person: denied in both spellings.
  for (const c of ["--addr=/run/x.sock token '#a@r'", "--addr /run/x.sock secret '#a@r'", "--addr=/run/x.sock status", "--addr /run/x.sock ls"]) {
    expect(ruling(`${PERSON} ${c}`), c).toBe("denied");
    expect(ruling(`agent-bus ${c}`), c).toBe("denied");
  }
});

test("every agent-bus verb and subcommand in the CLI's usage is classified and allowed as the person", () => {
  const usage = readFileSync(join(import.meta.dir, "../cmd/agent-bus/usage.go"), "utf8");
  const found: Record<string, string[]> = {};
  for (const [, verb, synopsis] of usage.matchAll(/\{"([a-z-]+)", "([^"]*)",/g)) {
    const subs = synopsis!.split("\\n").map(l => l.replace(/^\s*(agent-bus )?/, "").split(" ")).filter(w => w[0] === verb)
      .flatMap(w => /^[a-z|-]+$/.test(w[1] ?? "") && !w[1]!.startsWith("-") ? w[1]!.split("|") : [""]);
    found[verb!] = [...new Set(subs)].sort();
  }
  expect(Object.keys(found).length).toBeGreaterThan(30);
  for (const [verb, subs] of Object.entries(found)) expect(Object.keys(ASK_AI_CLI_EFFECTS[verb] ?? {}).sort(), verb).toEqual(subs);
  for (const verb of Object.keys(ASK_AI_CLI_EFFECTS)) if (verb !== "help") expect(found[verb], verb).toBeDefined();
  for (const [verb, subs] of Object.entries(ASK_AI_CLI_EFFECTS)) for (const [sub, effect] of Object.entries(subs)) {
    expect(["read", "change", "send", "destructive", "credential", "message"], `${verb} ${sub}`).toContain(effect);
    expect(ruling(`${PERSON} ${verb}${sub ? " " + sub : ""} x`), `${verb} ${sub}`).toBe("allowed");
  }
});

test("Ask AI allows every admin tool, every offered client tool and every verb, by exact name and full prefix", () => {
  expect([...ASK_AI_CLI_ALLOWED].sort()).toEqual([...CLI].sort());
  expect(askAIClaudeAllowed()).toEqual([
    ...askAITools,
    ...askAIAdminAllowed.map(t => "mcp__agent-bus-ask-ai-admin__" + t),
    ...Object.keys(PERSON_TOOLS).filter(personOffers).map(t => "mcp__agent-bus-ask-ai-client__" + t),
    "mcp__agent-bus-ask-ai-client__post_to_panel",
    ...ASK_AI_CLI_ALLOWED.map(v => `Bash(${PERSON} ${v}:*)`),
  ]);
  // The person's admin tool: destructive tools and issuing a token run too, confirmed in the chat first.
  for (const t of ["record_list", "record_save", "record_register", "group_register", "mount_create", "credential_issue", ...DESTRUCTIVE]) {
    expect(askAIAdminAllowed, t).toContain(t);
    expect(askAIClaudeAllowed()).toContain("mcp__agent-bus-ask-ai-admin__" + t);
  }
  // No bare prefix: every Bash rule is the full person form with one verb.
  for (const rule of askAIClaudeAllowed().filter(r => r.startsWith("Bash("))) expect(rule).toMatch(new RegExp(`^Bash\\(${PERSON} [a-z-]+:\\*\\)$`));
});

test("Ask AI denies only --addr in either spelling and the client tools a session alone has", () => {
  expect(askAIClaudeDenied()).toEqual([
    ...["ab_receipt", "ab_rename", "ab_tab_title", "ab_reset"].map(t => "mcp__agent-bus-ask-ai-client__" + t),
    "Bash(agent-bus --addr:*)", "Bash(agent-bus --addr=*)",
  ]);
  // No blanket deny: it would refuse every stripped verb as well.
  expect(askAIClaudeDenied()).not.toContain("Bash(agent-bus:*)");
});

test("Ask AI's settings file carries the person's auto mode and exactly the flags' rules, written privately and whole", () => {
  expect(JSON.parse(askAIClaudeSettings())).toEqual({ permissions: { defaultMode: "auto", allow: askAIClaudeAllowed(), deny: askAIClaudeDenied() }, skipAutoPermissionPrompt: true });
  const dir = mkdtempSync(join(scratch, "settings-"));
  try {
    const file = writeAskAISettings(join(dir, "state"));
    expect(file).toBe(join(dir, "state", "agent-bus", "ask-ai", "settings.json"));
    expect(statSync(file).mode & 0o777).toBe(0o600);
    expect(statSync(join(dir, "state", "agent-bus", "ask-ai")).mode & 0o777).toBe(0o700);
    // Each start rewrites it whole, and leaves no temporary file.
    writeFileSync(file, "stale");
    expect(readFileSync(writeAskAISettings(join(dir, "state")), "utf8")).toBe(askAIClaudeSettings());
    expect(readdirSync(join(dir, "state", "agent-bus", "ask-ai"))).toEqual(["settings.json"]);
    // A directory another can reach, or a link to one, is refused, and nothing is written there.
    chmodSync(join(dir, "state", "agent-bus", "ask-ai"), 0o755);
    expect(() => writeAskAISettings(join(dir, "state"))).toThrow("must be a private directory of this account");
    mkdirSync(join(dir, "elsewhere"), { mode: 0o700 });
    mkdirSync(join(dir, "linked", "agent-bus"), { recursive: true });
    symlinkSync(join(dir, "elsewhere"), join(dir, "linked", "agent-bus", "ask-ai"));
    expect(() => writeAskAISettings(join(dir, "linked"))).toThrow("must be a private directory of this account");
    expect(readdirSync(join(dir, "elsewhere"))).toEqual([]);
  } finally { rmSync(dir, { recursive: true, force: true }); }
});

test("Ask AI's client face runs as the person from an empty environment with only the allowed paths; the admin MCP takes the token from the environment, never a value", () => {
  const env = { HOME: "/home/alice", PATH: "/usr/bin:/bin", AGENT_BUS_ADDR: "/run/user/1/agent-bus/user-alice.sock", AGENT_BUS_TOKEN: "t", OPENAI_API_KEY: "k" };
  const client = { type: "stdio", command: "/usr/bin/env", args: ["-i", "HOME=/home/alice", "PATH=/usr/bin:/bin", "AGENT_BUS_ADDR=/run/user/1/agent-bus/user-alice.sock",
    "LANG=C.UTF-8", "AGENT_BUS_MCP_PERSON=1", "/opt/ab/agent-bus", "mcp"] };
  expect(JSON.parse(askAIClaudeMcpConfig(["/opt/ab/agent-bus", "mcp"], false, env))).toEqual({ mcpServers: { "agent-bus-ask-ai-client": client } });
  expect(JSON.parse(askAIClaudeMcpConfig(["/opt/ab/agent-bus", "mcp"], true, env))).toEqual({ mcpServers: { "agent-bus-ask-ai-client": client,
    "agent-bus-ask-ai-admin": { type: "http", url: "http://127.0.0.1:6782/mcp", headers: { Authorization: "Bearer ${AGENT_BUS_ADMIN_TOKEN}" } } } });
});

test("no secret of the runtime's environment reaches the client face of any runtime, however the runtime passes its environment on", () => {
  mkdirSync(scratch, { recursive: true });
  const dir = mkdtempSync(join(scratch, "client-env-"));
  try {
    const dump = join(dir, "face");
    writeFileSync(dump, `#!/bin/sh\n/usr/bin/env > "$1"\n`, { mode: 0o755 });
    const allowed = { HOME: dir, PATH: "/usr/bin:/bin", USER: "alice", LOGNAME: "alice", XDG_RUNTIME_DIR: "/run/user/1", AGENT_BUS_ADDR: "/run/user/1/agent-bus/user-alice.sock",
      AGENT_BUS_ASK_AI_POSTS: "/run/user/1/ask-ai/ch-1/post.sock" };
    const canaries = { OPENAI_API_KEY: "canary-01", ANTHROPIC_API_KEY: "canary-02", CLAUDE_CODE_MESSAGING_TOKEN: "canary-03", FOO_TOKEN: "canary-04",
      AGENT_BUS_TOKEN: "canary-05", AGENT_BUS_ADMIN_TOKEN: "canary-06", AGENT_BUS_SESSION_FILE: "canary-07", OPENCODE_SERVER_PASSWORD: "canary-08",
      AGENT_BUS_CODEX_AUTH_TOKEN: "canary-09", AGENT_BUS_PUSH: "canary-on", OPENCODE_CONFIG_CONTENT: '{"canary":10}', CLAUDE_CODE_SESSION_ID: "canary-11",
      // Free-form values ride nowhere: not inherited, so not in the arguments either.
      TMPDIR: "/tmp/canary-12", LANG: "canary-13", LC_ALL: "canary-14", LC_CTYPE: "canary-15" };
    const parent = { ...allowed, ...canaries };
    const claudeConfig = askAIClaudeMcpConfig([dump], false, parent);
    const codexArgs = codexFaceArgs(true, [dump], "/x", parent);
    const opencodeConfig = opencodeFaceServers(true, [dump], "/x", parent);
    // Everything the launcher hands a runtime, arguments and config alike, holds no canary.
    const generated = JSON.stringify([claudeConfig, codexArgs, opencodeConfig]);
    for (const [name, value] of Object.entries(canaries)) expect(generated, name).not.toContain(value);
    const table = codexArgs[1] ?? "";
    const codexCommand = table.match(/command=("[^"]*"),args=\[(.*?)\],enabled/);
    const commands: Record<string, string[]> = {
      claude: (({ command, args }) => [command, ...args])(JSON.parse(claudeConfig).mcpServers["agent-bus-ask-ai-client"]),
      codex: codexCommand ? [JSON.parse(codexCommand[1]!), ...JSON.parse(`[${codexCommand[2]}]`)] : [],
      opencode: (opencodeConfig["agent-bus-ask-ai-client"] as { command?: string[] } | undefined)?.command ?? [],
    };
    for (const [runtime, command] of Object.entries(commands)) {
      expect(command[0], `${runtime} has a client command`).toBe("/usr/bin/env");
      const out = join(dir, `${runtime}.env`);
      // The runtime hands its whole environment on: the worst case, as Claude and OpenCode do.
      const r = spawnSync(command[0]!, [...command.slice(1), out], { env: parent, encoding: "utf8" });
      expect(r.status, `${runtime}: ${r.stderr}`).toBe(0);
      const got = Object.fromEntries(readFileSync(out, "utf8").trim().split("\n").map(l => [l.slice(0, l.indexOf("=")), l.slice(l.indexOf("=") + 1)]));
      delete got.PWD; delete got.SHLVL; delete got._;
      expect(got, runtime).toEqual({ ...allowed, LANG: "C.UTF-8", AGENT_BUS_MCP_PERSON: "1" });
      // Nothing that names a credential is taken, whatever its name's case.
      for (const name of Object.keys(got)) expect(name, runtime).not.toMatch(/KEY|TOKEN|SECRET|PASSWORD/i);
    }
  } finally { rmSync(dir, { recursive: true, force: true }); }
});

test("Codex's and OpenCode's admin MCP name the token's variable and never its value, and Codex blanks it in the model's commands", () => {
  const token = "person-token-value";
  process.env.AGENT_BUS_ADMIN_TOKEN = token;
  try {
    expect(askAIAdminEnv(token, { NO_PROXY: "corp.example" })).toEqual({ AGENT_BUS_ADMIN_TOKEN: token,
      NO_PROXY: "corp.example,127.0.0.1,localhost,::1", no_proxy: "corp.example,127.0.0.1,localhost,::1" });
    expect(codexAdminArgs(false)).toEqual([]);
    const codex = codexAdminArgs(true);
    expect(codex).toEqual(["-c", `mcp_servers.agent-bus-ask-ai-admin={url="http://127.0.0.1:6782/mcp",bearer_token_env_var="AGENT_BUS_ADMIN_TOKEN",enabled=true,tool_timeout_sec=${CODEX_TOOL_TIMEOUT_SEC},default_tools_approval_mode="approve"}`,
      "-c", 'shell_environment_policy.set.AGENT_BUS_ADMIN_TOKEN=""']);
    // Never the whole policy, which would replace the person's own excludes.
    expect(codex.join(" ")).not.toMatch(/shell_environment_policy\.(exclude|include_only|inherit)|shell_environment_policy=/);
    expect(opencodeAdminServers(false)).toEqual({});
    const remote = { type: "remote", url: "http://127.0.0.1:6782/mcp", headers: { Authorization: "Bearer {env:AGENT_BUS_ADMIN_TOKEN}" } };
    expect(opencodeAdminServers(true)).toEqual({ "agent-bus-ask-ai-admin": remote });
    // An argument is world-readable and the config is handed on: neither holds the value.
    expect(JSON.stringify([codex, opencodeAdminServers(true)])).not.toContain(token);
  } finally { delete process.env.AGENT_BUS_ADMIN_TOKEN; }
  // The launcher puts the token only in the MCP holder's environment: Claude, or the Codex or OpenCode server, not their terminal client.
  const launcher = readFileSync(join(import.meta.dir, "launcher.ts"), "utf8");
  expect(launcher.match(/adminEnv\b/g)?.length).toBe(4);
  expect(launcher).toContain("const serverEnv = { ...cleanEnv, ...shellIdentity(!!askAI, envFile, process.env.AGENT_BUS_ADDR), ...askAIPath, ...adminEnv, OPENCODE_SERVER_PASSWORD: password,");
  expect(launcher).toContain("const serverEnv = { ...cleanEnv, ...shellIdentity(!!askAI, envFile, process.env.AGENT_BUS_ADDR), ...askAIPath, ...adminEnv };");
  expect(launcher).toContain('start([...binary, "app-server", ...serverArgs, "--listen", listen], serverEnv, fd)');
  expect(launcher).toContain('...tuiEnv, ...(runtime === "claude" ? adminEnv : {}), ...askAIPath }');
  expect(launcher).toContain("...opencodeAdminServers(!!adminToken)");
  expect(launcher).toContain("...codexAdminArgs(!!adminToken)");
  expect(launcher).not.toContain("[ASK_AI_ADMIN_TOKEN_ENV]");
});

test("Ask AI fetches the person's token on the account socket with no session identity, and none on a refusal", () => {
  mkdirSync(scratch, { recursive: true });
  const dir = mkdtempSync(join(scratch, "token-"));
  try {
    // A stand-in agent-bus: it answers only `token`, only on the given socket, and only without a session identity.
    writeFileSync(join(dir, "agent-bus"), `#!/bin/sh
[ "$1" = token ] && [ "$AGENT_BUS_ADDR" = /run/acct.sock ] && [ -z "$AGENT_BUS_TOKEN$AGENT_BUS_SESSION_FILE$AGENT_BUS_NAME$SSH_ORIGINAL_COMMAND" ] || exit 1
echo person-token
`, { mode: 0o755 });
    // Run by the runner's path under the launch's fixed PATH, which has no agent-bus of its own.
    const env = { PATH: "/usr/bin:/bin", ASK_AI_CLI: join(dir, "agent-bus"), SSH_ORIGINAL_COMMAND: "agent-bus-token --rotate other", AGENT_BUS_TOKEN: "session", AGENT_BUS_SESSION_FILE: "/s", AGENT_BUS_NAME: "#claude/x" };
    expect(askAIPersonToken(env, "/run/acct.sock")).toBe("person-token");
    expect(askAIPersonToken({ ...env, ASK_AI_CLI: undefined, PATH: dir }, "/run/acct.sock")).toBeUndefined();
    expect(askAIPersonToken({ ...env, ASK_AI_CLI: "agent-bus" }, "/run/acct.sock")).toBeUndefined();
    expect(askAIPersonToken(env, "/run/other.sock")).toBeUndefined();
    expect(askAIPersonToken(env, undefined)).toBeUndefined();
  } finally { rmSync(dir, { recursive: true, force: true }); }
});

test("Ask AI attaches the admin MCP only while the unit's effective account alone holds 127.0.0.1 at its port", () => {
  mkdirSync(scratch, { recursive: true });
  const dir = mkdtempSync(join(scratch, "listener-"));
  try {
    const tcp = join(dir, "tcp");
    const head = "  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode\n";
    const row = (local: string, st: string, uid: number) => `   0: ${local} 00000000:0000 ${st} 00000000:00000000 00:00000000 00000000   ${uid}        0 1 1 0000000000000000 100 0 0 10 0\n`;
    const v4 = "0100007F:1A7E", any = "00000000:1A7E";
    // The unit's effective User= (systemctl show, drop-ins included) and its uid through NSS.
    const accounts: Record<string, string> = { "agent-bus-web": "490", other: "1001" };
    const sources = (user: string | null) => ({ user: () => user ?? undefined, uid: (u: string) => accounts[u], tcp });
    const check = (rows: string, user: string | null = "agent-bus-web") => {
      writeFileSync(tcp, head + rows);
      return askAIAdminListener(sources(user), "linux");
    };
    expect(check(row(v4, "0A", 490) + row(v4, "01", 1001))).toBeUndefined();
    expect(check(row(v4, "0A", 1001))).toBe("the admin MCP's port 6782 is not held by agent-bus-web alone");
    // Another account's wildcard listener on the port also answers 127.0.0.1.
    expect(check(row(v4, "0A", 490) + row(any, "0A", 1001))).toBe("the admin MCP's port 6782 is not held by agent-bus-web alone");
    expect(check(row(any, "0A", 1001))).toBe("the admin MCP's port 6782 is not held by agent-bus-web alone");
    // Only another port on 127.0.0.1: nothing holds the admin MCP's address.
    expect(check(row("0100007F:1A7F", "0A", 490))).toBe("nothing listens on 127.0.0.1:6782");
    // A ::1-only admin MCP (its row in /proc/net/tcp6, which is never read) proves nothing for 127.0.0.1.
    expect(check("")).toBe("nothing listens on 127.0.0.1:6782");
    // A drop-in that runs the unit as another account moves the check to it.
    expect(check(row(v4, "0A", 490), "other")).toBe("the admin MCP's port 6782 is not held by other alone");
    expect(check(row(v4, "0A", 490), null)).toBe("no User= for agent-bus-admin-mcp.service");
    expect(check(row(v4, "0A", 490), "nobody-here")).toBe("no account nobody-here");
    expect(askAIAdminListener(sources("agent-bus-web"), "freebsd")).toBe("the admin MCP is attached only on Linux and macOS");
  } finally { rmSync(dir, { recursive: true, force: true }); }
});

// The Mac finds its admin MCP by the tokenless probe alone: detection, not
// trust (Q463). Anything but the admin MCP's own 401 leaves the CLI route.
test("on a Mac, Ask AI attaches the admin MCP only when a tokenless probe answers 401 with a Bearer challenge", () => {
  const darwin = (head: string | undefined) => askAIAdminListener({ probe: () => head, tcp: "/nonexistent" }, "darwin");
  expect(darwin("HTTP/1.1 401 Unauthorized\r\nwww-authenticate: Bearer\r\ncontent-type: application/json\r\n\r\n")).toBeUndefined();
  expect(darwin("HTTP/1.1 401 Unauthorized\r\nWWW-Authenticate: Bearer\r\n\r\n")).toBeUndefined();
  expect(darwin(undefined)).toBe("nothing answers on 127.0.0.1:6782");
  expect(darwin("HTTP/1.1 200 OK\r\nwww-authenticate: Bearer\r\n\r\n")).toBe("127.0.0.1:6782 answered a tokenless probe with 200, not the admin MCP's 401");
  expect(darwin("HTTP/1.1 302 Found\r\nlocation: http://elsewhere/\r\n\r\n")).toBe("127.0.0.1:6782 answered a tokenless probe with 302, not the admin MCP's 401");
  expect(darwin("HTTP/1.1 401 Unauthorized\r\nwww-authenticate: Basic realm=x\r\n\r\n")).toBe("127.0.0.1:6782 answered a tokenless probe with 401 but no Bearer challenge, not the admin MCP's 401");
  expect(darwin("SSH-2.0-OpenSSH\r\n")).toBe("127.0.0.1:6782 answered a tokenless probe with no status, not the admin MCP's 401");
  expect(askAIAdminProbe("HTTP/1.1 401 x\r\nx-www-authenticate: Bearer\r\n")).toContain("no Bearer challenge");
  // The probe never stands in for a token: a probe that passes still fetches the person's own.
  expect(askAIAdminToken({ PATH: "/nonexistent" }, "/acct.sock", () => askAIAdminListener({ probe: () => "HTTP/1.1 401 x\r\nwww-authenticate: Bearer\r\n" }, "darwin")))
    .toEqual({ reason: "the runner handed this launch no agent-bus CLI" });
});

// The probe as it runs, through the system's curl, against the real admin
// MCP listener and against a server that answers anything with 200. Each
// server runs in its own process: the probe blocks this one while it waits.
test("the Mac's probe, run for real, finds the admin MCP's listener and nothing else", async () => {
  const serve = async (code: string) => {
    const p = Bun.spawn(["bun", "-e", code], { cwd: import.meta.dir, stdout: "pipe", stderr: "inherit" });
    const reader = p.stdout.getReader();
    let text = "";
    while (!text.includes("\n")) { const { value, done } = await reader.read(); if (done) break; text += new TextDecoder().decode(value); }
    return { p, url: `http://127.0.0.1:${text.trim()}/mcp` };
  };
  const admin = await serve(`import { serveOptions } from "../mcp/admin-mcp.ts"; import { Daemon } from "../web/daemon.ts";
    const s = Bun.serve(serveOptions({ hostname: "127.0.0.1", port: 0 }, new Daemon("/nonexistent/bus.sock"))); console.log(s.port);`);
  const other = await serve(`const s = Bun.serve({ hostname: "127.0.0.1", port: 0, fetch: () => new Response("ok") }); console.log(s.port);`);
  try {
    expect(askAIAdminProbe(askAIAdminCurlProbe(admin.url))).toBeUndefined();
    expect(askAIAdminProbe(askAIAdminCurlProbe(other.url))).toBe("127.0.0.1:6782 answered a tokenless probe with 200, not the admin MCP's 401");
    other.p.kill(); await other.p.exited;
    expect(askAIAdminCurlProbe(other.url)).toBeUndefined();
  } finally { admin.p.kill(); other.p.kill(); }
});

test("Claude's admin MCP bypasses any proxy the person set, keeping their own exceptions", () => {
  expect(askAIAdminNoProxy({ HTTP_PROXY: "http://proxy:3128", NO_PROXY: "corp.example" }))
    .toEqual({ NO_PROXY: "corp.example,127.0.0.1,localhost,::1", no_proxy: "corp.example,127.0.0.1,localhost,::1" });
  expect(askAIAdminNoProxy({ NO_PROXY: "a.example", no_proxy: "b.example" }))
    .toEqual({ NO_PROXY: "a.example,b.example,127.0.0.1,localhost,::1", no_proxy: "a.example,b.example,127.0.0.1,localhost,::1" });
  expect(askAIAdminNoProxy({})).toEqual({ NO_PROXY: "127.0.0.1,localhost,::1", no_proxy: "127.0.0.1,localhost,::1" });
});

test("Ask AI fetches no token when the listener check refuses or the runner handed no CLI", () => {
  mkdirSync(scratch, { recursive: true });
  const dir = mkdtempSync(join(scratch, "gate-"));
  try {
    const fetched = join(dir, "fetched");
    writeFileSync(join(dir, "agent-bus"), `#!/bin/sh\ntouch ${fetched}\necho person-token\n`, { mode: 0o755 });
    const env = { PATH: "/usr/bin:/bin", ASK_AI_CLI: join(dir, "agent-bus") };
    expect(askAIAdminToken({ PATH: dir }, "/run/acct.sock", () => undefined)).toEqual({ reason: "the runner handed this launch no agent-bus CLI" });
    expect(askAIAdminToken(env, "/run/acct.sock", () => "127.0.0.1:6782 is not held by agent-bus-web alone"))
      .toEqual({ reason: "127.0.0.1:6782 is not held by agent-bus-web alone" });
    expect(existsSync(fetched)).toBe(false);
    expect(askAIAdminToken(env, "/run/acct.sock", () => undefined)).toEqual({ token: "person-token" });
  } finally { rmSync(dir, { recursive: true, force: true }); }
});

test("a user-install Ask AI launch never probes the system admin MCP and keeps its own CLI socket", () => {
  mkdirSync(scratch, { recursive: true });
  const dir = mkdtempSync(join(scratch, "user-install-"));
  try {
    const fetched = join(dir, "fetched");
    writeFileSync(join(dir, "agent-bus"), `#!/bin/sh\nprintf '%s' "$AGENT_BUS_ADDR" > '${fetched}'\necho person-token\n`, { mode: 0o755 });
    const addr = "/Users/alice/.local/state/agent-bus/user-alice.sock";
    const env = { PATH: "/usr/bin:/bin", ASK_AI_CLI: join(dir, "agent-bus"), AGENT_BUS_ADDR: addr };
    const userEnv = { ...env, ASK_AI_NO_SYSTEM_ADMIN_MCP: "1" };
    let probes = 0;
    const systemListener = () => { probes++; return undefined; };
    expect(askAIAdminToken(userEnv, addr, systemListener).token).toBeUndefined();
    expect(probes).toBe(0);
    expect(existsSync(fetched)).toBe(false);
    expect(askAIUserInstallBus(userEnv)).toEqual({ AGENT_BUS_ADDR: addr });
    expect(askAIUserInstallBus(env)).toEqual({});
    // The root installation still probes and fetches its own user's token.
    const systemAddr = "/usr/local/var/run/agent-bus/user-alice.sock";
    expect(askAIAdminToken(env, systemAddr, systemListener)).toEqual({ token: "person-token" });
    expect(probes).toBe(1);
    expect(readFileSync(fetched, "utf8")).toBe(systemAddr);
  } finally { rmSync(dir, { recursive: true, force: true }); }
});

test("Ask AI names the installed docs beside the runner's CLI, or the published ones when the install has none", () => {
  const dir = mkdtempSync(join(scratch, "docs-"));
  try {
    mkdirSync(join(dir, "src")); mkdirSync(join(dir, "docs"));
    expect(askAIDocs(join(dir, "src/agent-bus"))).toBeUndefined();
    expect(askAIFace("/b", true, import.meta.dir, join(dir, "src/agent-bus")).AGENT_BUS_ASK_AI_DOCS).toBeUndefined();
    writeFileSync(join(dir, "docs", "00-overview.md"), "# Overview\n");
    expect(askAIDocs(join(dir, "src/agent-bus"))).toBe(join(dir, "docs"));
    expect(askAIFace("/b", true, import.meta.dir, join(dir, "src/agent-bus")).AGENT_BUS_ASK_AI_DOCS).toBe(join(dir, "docs"));
  } finally { rmSync(dir, { recursive: true, force: true }); }
  expect(askAIDocsText("/srv/ab/docs")).toContain("installed at /srv/ab/docs: /srv/ab/docs/user/ask-ai.md is the Ask AI guide");
  for (const unsafe of [undefined, "", "docs", "/srv/../etc"]) expect(askAIDocsText(unsafe)).toContain("https://github.com/parf/ai-agent-bus/tree/main/docs");
});

test("every runtime's Ask AI text prefers the admin MCP, works through the person's CLI without it, and messages through the client MCP", () => {
  const native = askAITurnText("q");
  // The person's view through the stripped CLI, one command per call, in the person's voice (J178 part B),
  // and messages as the person through the client face's ab_call, or the CLI.
  for (const text of [native, ASK_AI_CHANNEL_INSTRUCTIONS]) {
    expect(text).toContain(`run the agent-bus CLI exactly as \`${PERSON} <verb>\`, one simple command per tool call, with no pipes, redirects or chains.`);
    expect(text).toContain("Never run a plain `agent-bus`");
    expect(text).toContain("\"As parf I see these agents: …\"");
    expect(text).toContain(`call ab_call on the agent-bus-ask-ai-client MCP with to \`#mx/ceo\` and text \`status\`, or run \`${PERSON} call --wait=75s '#mx/ceo' status\``);
    expect(text).toContain("ab_call waits 75s by default here, and on the CLI pass --wait=75s. Never wait longer, since the person sees nothing until you answer.");
    expect(text).toContain("at the start of your next answer, collect it with ab_consume and the topic and tag ab_call gave, and show it in the chat");
    expect(text).not.toContain("Never message a runner");
  }
  for (const text of [native, ASK_AI_CHANNEL_INSTRUCTIONS]) expect(text).toContain("use the agent-bus-ask-ai-admin MCP tools (the admin MCP) when this session has them");
  for (const absent of ["Use no agent-bus tool", "Send no message here"]) expect(native, absent).not.toContain(absent);
  // Every runtime confirms a destructive step in the chat first, and no longer refuses a token.
  for (const text of [native, ASK_AI_CHANNEL_INSTRUCTIONS]) {
    expect(text).toContain("Before any destructive action (delete, deactivate, unregister, stop, rotate key, drop, overwrite), state exactly what you will do and ask the person to confirm in the chat; act only after an explicit yes.");
    expect(text).not.toContain("Issue no token here");
    expect(text).not.toContain("never propose them");
  }
});

test("an Ask AI Codex or OpenCode session gets the client face as the person instead of a bus face of its own, and an ordinary one keeps it (J178)", () => {
  const face = ["/opt/ab/agent-bus", "mcp"], file = "/run/user/1/ab/session.json";
  const env = { HOME: "/home/alice", AGENT_BUS_ADDR: "/run/user/1/agent-bus/user-alice.sock", XDG_RUNTIME_DIR: "/run/user/1", AGENT_BUS_TOKEN: "t", OPENAI_API_KEY: "k" };
  const client = askAIClientCommand(face, env);
  expect(client).toEqual(["/usr/bin/env", "-i", "HOME=/home/alice", "XDG_RUNTIME_DIR=/run/user/1", "AGENT_BUS_ADDR=/run/user/1/agent-bus/user-alice.sock", "LANG=C.UTF-8", "AGENT_BUS_MCP_PERSON=1", ...face]);
  const [askFlag, askTable] = codexFaceArgs(true, face, file, env);
  expect(askFlag).toBe("-c");
  expect(askTable).toBe(`mcp_servers.agent-bus-ask-ai-client={command="/usr/bin/env",args=[${client.slice(1).map(a => JSON.stringify(a)).join(",")}],` +
    `enabled=true,tool_timeout_sec=${CODEX_TOOL_TIMEOUT_SEC},default_tools_approval_mode="approve"}`);
  expect(askTable).not.toContain("session.json");
  expect(opencodeFaceServers(true, face, file, env)).toEqual({ "agent-bus-ask-ai-client": { type: "local", command: client, environment: {} } });
  const [flag, table, ...more] = codexFaceArgs(false, face, file);
  expect(flag).toBe("-c");
  expect(table).toStartWith('mcp_servers.agent-bus={command="/opt/ab/agent-bus",args=["mcp"],env={AGENT_BUS_SESSION_FILE="/run/user/1/ab/session.json",AGENT_BUS_WAIT_FOR_SESSION_FILE="1"},enabled=true,');
  expect(more).toEqual(["-c", "features.mcp_lazy_stdio_startup=false"]); // or a killed face does not come back on a reload
  expect(opencodeFaceServers(false, face, file)).toEqual({ "agent-bus": { type: "local", command: face, environment: { AGENT_BUS_SESSION_FILE: file } } });
  // The launcher hands both its own Ask AI switch, and builds no face entry any other way.
  const launcher = readFileSync(join(import.meta.dir, "launcher.ts"), "utf8");
  expect(launcher.match(/codexFaceArgs\([^)]*\)/g)).toEqual(["codexFaceArgs(!!askAI, faceCommand, envFile, askClient)"]);
  expect(launcher.match(/opencodeFaceServers\([^)]*\)/g)).toEqual(["opencodeFaceServers(!!askAI, faceCommand, envFile, askClient)"]);
  expect(launcher).not.toContain("mcp_servers.agent-bus");
  expect(launcher).not.toContain('"agent-bus": {');
});

test("ab-codex trusts exactly its launch directory in Codex per run, in every start, dotted names included", () => {
  expect(codexTrustArgs("/Users/a/.local/state/agent-bus-ask-ai/work")).toEqual(["-c", 'projects={"/Users/a/.local/state/agent-bus-ask-ai/work"={trust_level="trusted"}}']);
  expect(codexTrustArgs("/app/realty/.ai-team/w1")).toEqual(["-c", 'projects={"/app/realty/.ai-team/w1"={trust_level="trusted"}}']);
  for (const cwd of ['/srv/q"uote', "/srv/back\\slash", "/srv/[bracket]", '/srv/a.b/"[\\]"']) {
    const [flag, arg] = codexTrustArgs(cwd);
    expect(flag).toBe("-c");
    expect(trusted(arg!)).toEqual([cwd]);
  }
});

test("Ask AI's Claude settings answer auto mode's first-use question and change no permission", () => {
  const settings = JSON.parse(askAIClaudeSettings());
  expect(settings.skipAutoPermissionPrompt).toBe(true);
  expect(settings.permissions.defaultMode).toBe("auto");
  expect(Object.keys(settings).sort()).toEqual(["permissions", "skipAutoPermissionPrompt"]);
});

// T-96: an Ask AI start runs only under the name the runner hands it, and never beside a live session of that name.
async function refusedStart(env: Record<string, string>, records: [string, Record<string, unknown>][] = []) {
  mkdirSync(scratch, { recursive: true });
  const dir = mkdtempSync(join(scratch, "refused-"));
  const bus = scratchBus();
  for (const [name, record] of records) bus.records.set(name, record);
  try {
    const base: Record<string, string> = Object.fromEntries(Object.entries(process.env).filter(([k]) => !k.startsWith("AGENT_BUS_") && k !== "AB_TAB_TITLE" && k !== "CLAUDE_CONFIG_DIR")) as Record<string, string>;
    const proc = Bun.spawn(launcherCommand("claude", "--session-id", session), {
      cwd: dir, stdout: "pipe", stderr: "pipe",
      env: { ...base, HOME: dir, XDG_STATE_HOME: join(dir, "state"), CLAUDE_BIN: "/bin/false", AGENT_BUS_ADDR: bus.addr, AB_TEST_BUS: bus.addr, AGENT_BUS_TOKEN: callerToken,
        AGENT_BUS_ASK_AI_BRIDGE: join(dir, "bridge.sock"), ASK_AI_CLI: "/srv/ab/src/agent-bus", ...env },
    });
    const code = await within(proc.exited, 20_000);
    if (code === undefined) proc.kill("SIGKILL");
    return { code, stderr: await new Response(proc.stderr).text(), writes: [...new Set(bus.seen)].filter(p => !["/identity", "/status", "/ls"].includes(p)), asked: bus.seen.length };
  } finally { bus.server.stop(true); rmSync(dir, { recursive: true, force: true }); }
}

test("an Ask AI start without the runner's bus name is refused before any bus write (T-96)", async () => {
  const r = await refusedStart({ AGENT_BUS_NAME: "" });
  expect(r.code).toBe(1);
  expect(r.stderr).toContain("an Ask AI start needs its bus name");
  expect(r.writes).toEqual([]);
}, 30_000);

test("a start with a session's token is refused on another bus, and one with another token goes on", async () => {
  const session = (token: string) => ({ AGENT_BUS_NAME: "", ...tokenBus({ AGENT_BUS_TOKEN: token, AGENT_BUS_ADDR: "/run/session.sock" }) });
  const refused = await refusedStart(session(callerToken));
  expect(refused.stderr).toContain('this token is for the session\'s bus "/run/session.sock", not for "http://127.0.0.1:');
  expect(refused.stderr).not.toContain(callerToken);
  expect(refused).toMatchObject({ code: 1, asked: 0 });
  expect((await refusedStart(session("another"))).stderr).toContain("an Ask AI start needs its bus name");
}, 30_000);

test("an Ask AI start is refused by name while the person's Ask AI session is live (T-96)", async () => {
  const r = await refusedStart({ AGENT_BUS_NAME: ASK_NAME }, [[ASK_NAME, { name: ASK_NAME, kind: "agent", allow: [], owner: "owner@test", readers: 1 }]]);
  expect(r.code).toBe(1);
  expect(r.stderr).toContain(`${ASK_NAME} is already live`);
  expect(r.writes).toEqual([]);
}, 30_000);

test("an Ask AI tab names the tool, since every runtime shares the one bus name (T-96)", () => {
  expect(["claude", "codex", "opencode"].map(askAITabLabel)).toEqual(["Ask AI · Claude", "Ask AI · Codex", "Ask AI · OpenCode"]);
});
