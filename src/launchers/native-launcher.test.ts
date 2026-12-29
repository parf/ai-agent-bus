import { expect, test } from "bun:test";
import { version } from "../mcp/version.ts";
import { existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { join, resolve } from "node:path";
import { CLIENT_PROTOCOL } from "../mcp/protocol.ts";
import { ASK_AI_LABEL } from "../mcp/session-marks.ts";
import { Bindings } from "./sessions.ts";
import { codexFaceArgs, codexTrustArgs, opencodeFaceServers } from "./native-config.ts";
import { launcherCommand } from "./launcher-under-test.ts";

const scratch = resolve(import.meta.dir, "../../tmp/native-launcher");
const session = "11111111-1111-4111-8111-111111111111";

const within = <T>(work: Promise<T>, ms = 5000) =>
  Promise.race([work, new Promise<undefined>(done => setTimeout(done, ms))]);

const callerToken = "caller-token-must-not-reach-the-session";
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
process.exit(0);
`;

function reap(pids: string) {
  if (!existsSync(pids)) return;
  for (const pid of readFileSync(pids, "utf8").split("\n").filter(Boolean)) {
    try { process.kill(Number(pid), "SIGKILL"); } catch { /* already gone */ }
  }
}

async function launch(dir: string, bus: string, more: Record<string, string> = {}) {
  const record = join(dir, "claude.json"), claude = join(dir, "claude"), work = join(dir, "work");
  mkdirSync(work, { recursive: true });
  writeFileSync(claude, standIn(record), { mode: 0o700 });
  const env: Record<string, string> = Object.fromEntries(Object.entries(process.env).filter(([k]) => !k.startsWith("AGENT_BUS_") && k !== "CLAUDE_CONFIG_DIR" && k !== "AB_TAB_TITLE")) as Record<string, string>;
  Object.assign(env, { HOME: dir, XDG_STATE_HOME: join(dir, "state"), CLAUDE_BIN: claude, AGENT_BUS_ADDR: bus, AB_TEST_BUS: bus, AGENT_BUS_TOKEN: callerToken,
    AGENT_BUS_UNRELATED: "must-not-reach-the-session" });
  Object.assign(env, more);
  const proc = Bun.spawn(launcherCommand("claude", "--session-id", session), { cwd: work, env, stdout: "pipe", stderr: "pipe" });
  const code = await within(proc.exited, 20_000);
  if (code !== 0) {
    proc.kill("SIGKILL");
    reap(record + ".pids");
    console.log(await within(new Response(proc.stderr).text(), 1000));
  }
  expect(code).toBe(0);
  const said = await new Response(proc.stderr).text();
  return { ...await Bun.file(record).json(), said } as { args: string[]; env: Record<string, string>; said: string };
}

// The light client is one start's own choice (docs/06-launchers.md#light-client).
test("AGENT_BUS_LIGHT gives the light client to this ab-claude start only", async () => {
  mkdirSync(scratch, { recursive: true });
  const dir = mkdtempSync(join(scratch, "light-"));
  const bus = scratchBus();
  const path = (name: string, version: string) => {
    const bin = join(dir, name);
    mkdirSync(bin);
    writeFileSync(join(bin, "agent-bus"), `#!/bin/sh\necho ${version}\necho build_info: test\n`, { mode: 0o700 });
    return `${bin}:${process.env.PATH}`;
  };
  try {
    const good = path("good", readFileSync(join(import.meta.dir, "../internal/version/VERSION"), "utf8").trim()), other = path("other", "0.0.1");
    // Every refused wish is told, and nothing else is.
    const marker = async (name: string, more: Record<string, string>, told = "") => {
      const { env, said } = await launch(join(dir, name), bus.addr, more);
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
  } finally {
    for (const run of ["on", "off", "inside", "unknown", "older", "plugin"]) reap(join(dir, run, "claude.json.pids"));
    bus.server.stop(true); rmSync(dir, { recursive: true, force: true });
  }
}, 90_000);

const codexStandIn = (dir: string) => `#!${process.execPath}
import { copyFileSync, existsSync, writeFileSync } from "node:fs";
const args = process.argv.slice(2), dir = ${JSON.stringify(dir)};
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
  const run = (existsSync(dir + "/tui-runs") ? Number(require("node:fs").readFileSync(dir + "/tui-runs", "utf8")) : 0) + 1;
  writeFileSync(dir + "/tui-runs", String(run));
  writeFileSync(dir + "/tui-args-" + run + ".json", JSON.stringify(args));
  writeFileSync(dir + "/tui-env-" + run + ".json", JSON.stringify(Object.fromEntries(Object.entries(process.env).filter(([k]) => k.startsWith("AGENT_BUS_")))));
  writeFileSync(dir + "/tui-env.json", JSON.stringify(Object.fromEntries(Object.entries(process.env).filter(([k]) => k.startsWith("AGENT_BUS_")))));
  writeFileSync(dir + "/tui-ready", "");
  for (let i = 0; i < 400 && !(existsSync(dir + "/done") && (!process.env.TEST_ASKS || existsSync(dir + "/answers.json"))); i++) await Bun.sleep(50);
  process.exit(0);
}
`;

const opencodeStandIn = (dir: string) => `#!${process.execPath}
import { existsSync, writeFileSync } from "node:fs";
const args = process.argv.slice(2), dir = ${JSON.stringify(dir)};
if (args[0] === "serve") {
  const config = JSON.parse(process.env.OPENCODE_CONFIG_CONTENT || "{}");
  writeFileSync(dir + "/server.json", JSON.stringify({ askAI: config.mcp?.servers?.["ask-ai"] ?? null,
    admin: JSON.stringify(config).includes("agent-bus-ask-ai-admin") || !!process.env.AGENT_BUS_ADMIN_TOKEN,
    bridge: process.env.AGENT_BUS_ASK_AI_BRIDGE ?? null, path: process.env.PATH, bus: Object.fromEntries(Object.entries(process.env).filter(([k]) => /^AGENT_BUS_(SESSION_FILE|ADDR|TOKEN|NAME)$/.test(k))) }));
  const session = { id: "ses_fromopencode", title: null, directory: process.cwd(), location: { directory: process.cwd() } };
  const streams = new Set(), encoder = new TextEncoder();
  const port = Number(args[args.indexOf("--port") + 1]);
  const server = Bun.serve({ hostname: "127.0.0.1", port, idleTimeout: 0, async fetch(req) {
    const url = new URL(req.url), reply = data => Response.json({ data });
    if (url.pathname === "/api/config") return reply([]);
    if (url.pathname === "/api/event") return new Response(new ReadableStream({ start: c => { streams.add(c); c.enqueue(encoder.encode(": open\\n\\n")); } }), { headers: { "content-type": "text/event-stream" } });
    if (url.pathname === "/api/session" && req.method === "GET") return reply(process.env.TEST_EXISTING ? [session] : []);
    if (url.pathname === "/api/session" && req.method === "POST") { writeFileSync(dir + "/created", ""); return reply(session); }
    if (url.pathname === "/api/session/" + session.id) return reply(session);
    return new Response("not found", { status: 404 });
  } });
  console.log("server listening on http://127.0.0.1:" + server.port);
} else {
  for (let i = 0; i < 400 && !existsSync(dir + "/done"); i++) await Bun.sleep(50);
  process.exit(0);
}
`;

async function runtimeRun(runtime: "codex" | "opencode", dir: string, bus: string, opts: { args?: string[]; env?: Record<string, string>; work?: string }) {
  const work = join(dir, opts.work ?? "work");
  mkdirSync(work, { recursive: true });
  writeFileSync(join(dir, runtime), runtime === "codex" ? codexStandIn(dir) : opencodeStandIn(dir), { mode: 0o700 });
  const env: Record<string, string> = Object.fromEntries(Object.entries(process.env).filter(([k]) => !k.startsWith("AGENT_BUS_") && !["AB_TAB_TITLE", "HC_TERMINAL_ID", "HC_TERMINAL_SOCKET"].includes(k) && !/_proxy$/i.test(k))) as Record<string, string>;
  Object.assign(env, { HOME: dir, XDG_STATE_HOME: join(dir, "state"), XDG_DATA_HOME: join(dir, "data"), CODEX_HOME: join(dir, "codex-home"),
    CODEX_BIN: join(dir, "codex"), OPENCODE_BIN: join(dir, "opencode"), AGENT_BUS_ADDR: bus, AB_TEST_BUS: bus, AGENT_BUS_TOKEN: callerToken, ...opts.env });
  writeFileSync(join(dir, "done"), "");
  const proc = Bun.spawn(launcherCommand(runtime, ...(opts.args ?? [])), { cwd: work, env, stdout: "pipe", stderr: "pipe" });
  const finish = async () => {
    writeFileSync(join(dir, "done"), "");
    const code = await within(proc.exited, 15_000);
    if (code !== 0) { proc.kill("SIGKILL"); console.log(await within(new Response(proc.stderr).text(), 1000)); }
    return code;
  };
  const server = async () => Bun.file(join(dir, runtime === "codex" ? "app-server.json" : "server.json")).json();
  return { finish, server };
}

test.if(process.platform === "linux")("ab-codex uses a private Unix socket inside Herdr", async () => {
  mkdirSync(scratch, { recursive: true });
  const dir = mkdtempSync(join(scratch, "codex-herdr-"));
  const bus = scratchBus();
  try {
    const launched = await runtimeRun("codex", dir, bus.addr, { env: {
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

test("ab-codex leaves Codex's questions to the person's terminal", async () => {
  mkdirSync(scratch, { recursive: true });
  const dir = mkdtempSync(join(scratch, "codex-asks-"));
  const bus = scratchBus();
  try {
    const launched = await runtimeRun("codex", dir, bus.addr, { env: { TEST_ASKS: "1", TEST_EXISTING: "1" } });
    expect(await launched.finish()).toBe(0);
    expect(await Bun.file(join(dir, "answers.json")).json()).toEqual({ 9002: "accept" });
    expect(readFileSync(join(dir, "session.log"), "utf8")).toContain("left to the terminal: item/tool/requestUserInput\n");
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
    const launched = await runtimeRun("codex", dir, bus.addr, { work: name });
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
      env: { ...env, TEST_ACTIVE_WRITER: "always" },
    });
    expect(await blocked.finish()).toBe(1);
    expect(bus.records.size).toBe(0);
    expect(existsSync(join(dir, "blocked", "tui-ready"))).toBe(false);

    const plain = await runtimeRun("codex", join(dir, "plain"), bus.addr, {
      env: { ...env, TEST_ACTIVE_WRITER: "1" },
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
  test(`ab-${runtime} gives its shell the session file and address`, async () => {
    mkdirSync(scratch, { recursive: true });
    const dir = mkdtempSync(join(scratch, runtime + "-"));
    const bus = scratchBus();
    try {
      const plain = await runtimeRun(runtime, join(dir, "plain"), bus.addr, {});
      expect(await plain.finish()).toBe(0);
      const ordinary = await plain.server();
      expect(ordinary.askAI).toEqual(runtime === "codex" ? [] : null);
      // Its shell has the session's name: the private file, and the bus that the file is for. No token.
      expect(ordinary.bus).toEqual({ AGENT_BUS_SESSION_FILE: expect.stringMatching(/\/runs\/[^/]+\/bus-env\.json$/), AGENT_BUS_ADDR: bus.addr });
    } finally { bus.server.stop(true); rmSync(dir, { recursive: true, force: true }); }
  }, 90_000);

  test(`ab-${runtime} opens a new session instead of resuming a session marked for Ask AI`, async () => {
    mkdirSync(scratch, { recursive: true });
    const dir = mkdtempSync(join(scratch, runtime + "-resume-"));
    const bus = scratchBus();
    const writes = () => [...new Set(bus.seen)].filter(p => !["/identity", "/status", "/ls"].includes(p));
    // Codex resumes by the TUI's resume argument; OpenCode starts fresh by creating a session.
    const resumed = async () => runtime === "codex" ? (await Bun.file(join(dir, "tui-args-1.json")).json() as string[]).includes("resume") : !existsSync(join(dir, "created"));
    try {
      const bindings = new Bindings(join(dir, "state/agent-bus/sessions"), runtime);
      bindings.save(id, ASK_AI_LABEL, ASK_AI_LABEL);
      // An ordinary start refuses it by id, and otherwise leaves it alone, starting its own under a bus name (the
      // fixture's new session has the same id).
      const pick = await runtimeRun(runtime, dir, bus.addr, { args: runtime === "codex" ? ["resume", id] : ["--session", id], env: { TEST_EXISTING: "1" } });
      expect(await pick.finish()).not.toBe(0);
      const plain = await runtimeRun(runtime, dir, bus.addr, { env: { TEST_EXISTING: "1" } });
      expect(await plain.finish()).toBe(0);
      expect(await resumed()).toBe(false);
      expect(writes()).toContain("/register");
    } finally { bus.server.stop(true); rmSync(dir, { recursive: true, force: true }); }
  }, 120_000);
}

test("Codex and OpenCode configure the session's own bus face", () => {
  const face = ["/opt/ab/agent-bus", "mcp"], file = "/run/user/1/ab/session.json";
  const [flag, table, ...more] = codexFaceArgs(face, file);
  expect(flag).toBe("-c");
  expect(table).toStartWith('mcp_servers.agent-bus={command="/opt/ab/agent-bus",args=["mcp"],env={AGENT_BUS_SESSION_FILE="/run/user/1/ab/session.json",AGENT_BUS_WAIT_FOR_SESSION_FILE="1"},enabled=true,');
  expect(more).toEqual(["-c", "features.mcp_lazy_stdio_startup=false"]); // or a killed face does not come back on a reload
  expect(opencodeFaceServers(face, file)).toEqual({ "agent-bus": { type: "local", command: face, environment: { AGENT_BUS_SESSION_FILE: file } } });
  const launcher = readFileSync(join(import.meta.dir, "launcher.ts"), "utf8");
  expect(launcher.match(/codexFaceArgs\([^)]*\)/g)).toEqual(["codexFaceArgs(faceCommand, envFile)"]);
  expect(launcher.match(/opencodeFaceServers\([^)]*\)/g)).toEqual(["opencodeFaceServers(faceCommand, envFile)"]);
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
