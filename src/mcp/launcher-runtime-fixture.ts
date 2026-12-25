import { Bus } from "./bus.ts";
import { shareFixtureInbox } from "./smoke-access.ts";
// Runtime boundary fixture. The bus and MCP face are real in smoke.sh.
import { join } from "node:path";
import { appendFileSync, mkdirSync, existsSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { Client } from "@modelcontextprotocol/sdk/client/index.js";
import { StdioClientTransport } from "@modelcontextprotocol/sdk/client/stdio.js";

const args = process.argv.slice(2);
const value = (flag: string) => args[args.indexOf(flag) + 1];
const file = process.env.TEST_EVENTS!;
const event = (kind: string, data: unknown = {}) => appendFileSync(file, JSON.stringify({ kind, data, pid: process.pid, at: Date.now() }) + "\n");
event("argv", args);
event("config-dir", process.env.CLAUDE_CONFIG_DIR || null);
if (args[0] === "plugin") {
  // A home where the plugin cannot be installed: a reset onto it must put everything back.
  if (process.env.TEST_PLUGIN_FAIL_HOME && process.env.CLAUDE_CONFIG_DIR === process.env.TEST_PLUGIN_FAIL_HOME) { console.error("fixture refuses the plugin here"); process.exit(1); }
  const home = process.env.CLAUDE_CONFIG_DIR! + "/plugins";
  mkdirSync(home, {recursive:true});
  if (args[1] === "marketplace" && args[2] === "add") {
    const root = args[3]!;
    if (!existsSync(root + "/.claude-plugin/marketplace.json")) throw Error("missing local marketplace");
    writeFileSync(home + "/known_marketplaces.json", JSON.stringify({"agent-bus-local":{source:{source:"directory",path:root}}}));
    event("plugin-marketplace",root);
  } else if (args[1] === "install" && args[2] === "agent-bus@agent-bus-local" && value("--scope") === "user") {
    writeFileSync(home + "/installed_plugins.json", JSON.stringify({plugins:{"agent-bus@agent-bus-local":[{scope:"user"}]}}));
    event("plugin-installed");
  } else throw Error("unexpected plugin command");
  process.exit(0);
}

const savedTitle = () => process.env.TEST_TITLE_FILE && existsSync(process.env.TEST_TITLE_FILE)
  ? readFileSync(process.env.TEST_TITLE_FILE, "utf8") : process.env.TEST_TITLE || null;
const saveTitle = (title: string) => { if (process.env.TEST_TITLE_FILE) writeFileSync(process.env.TEST_TITLE_FILE, title); };
if (process.env.TEST_FAIL_START && (args[0] === "app-server" || args[0] === "serve")) { console.error("fixture server refuses to start: TEST_FAIL_START"); process.exit(7); }

// The session's shell: Codex and OpenCode run commands in their server, with the server's environment. A test's
// commands stand one to a line; all that are there run at the same time.
if (process.env.TEST_SHELL && ["app-server", "serve"].includes(args[0]!)) void (async () => {
  for (let n = 0; ; await Bun.sleep(25)) {
    const lines = existsSync(file + ".shell") ? readFileSync(file + ".shell", "utf8").split("\n").slice(0, -1) : [];
    for (; n < lines.length; n++) {
      const at = n, proc = Bun.spawn(["sh", "-c", JSON.parse(lines[n]!)[0]], { stdin: "ignore", stdout: "pipe", stderr: "pipe" });
      void Promise.all([new Response(proc.stdout).text(), new Response(proc.stderr).text()]).then(said => event("shell", { n: at, said: said.join("") }));
    }
  }
})();

// opencode: the server the launcher owns, and the TUI attaches to it. The
// fixture speaks v2: responses are wrapped as {data}, the API is under /api,
// and prompt bodies carry text.
if (args[0] === "serve") {
  const config = JSON.parse(process.env.OPENCODE_CONFIG_CONTENT || "{}");
  event("permission", config.permission);
  writeFileSync(file + ".mcp", JSON.stringify(config.mcp?.servers?.["agent-bus"]));
  const id = process.env.TEST_SESSION_ID || "opencode-session";
  const session = { id, title: savedTitle(), directory: process.cwd(), location: { directory: process.cwd() } };
  const expected = process.env.OPENCODE_SERVER_PASSWORD && "Basic " + Buffer.from(`opencode:${process.env.OPENCODE_SERVER_PASSWORD}`).toString("base64");
  const listener = Bun.serve({
    hostname: "127.0.0.1", port: Number(value("--port")),
    async fetch(req) {
      const url = new URL(req.url);
      // Anything that can reach this server can drive the session.
      if (expected && req.headers.get("authorization") !== expected) return new Response("unauthorized", { status: 401 });
      event("http", { method: req.method, path: url.pathname, query: url.search });
      // v2 serves the API under /api.
      const base = "/api";
      const reply = <T>(data: T, status = 200) => new Response(JSON.stringify({ data }), { status, headers: { "content-type": "application/json" } });
      if (url.pathname === base + "/config") return reply([]);
      if (url.pathname === base + "/session" && req.method === "GET") return reply(process.env.TEST_NO_HISTORY ? [] : [session]);
      // A reset asks the server for a session of its own; the first start resumes the listed one.
      if (url.pathname === base + "/session" && req.method === "POST") {
        if (process.env.TEST_RESET_FAIL) return new Response("fixture refuses a new session", { status: 500 });
        return reply(process.env.TEST_RESET ? { ...session, id: "opencode-reset-session", title: null } : session);
      }
      // A reset stops the retired session's turn and waits for it to be idle.
      if (req.method === "POST" && /^\/api\/session\/[^/]+\/interrupt$/.test(url.pathname)) return reply({ interrupted: true });
      if (req.method === "POST" && /^\/api\/experimental\/session\/[^/]+\/wait$/.test(url.pathname)) return new Response(null, { status: 204 });
      const one = url.pathname.match(/^\/(?:api\/)?session\/([^/]+)$/);
      if (one && req.method === "PATCH") {
        session.title = (await req.json() as any).title;
        event("runtime-renamed", session.title);
        saveTitle(session.title!);
        return reply(session);
      }
      if (one && req.method === "GET") return reply({ ...session, id: one[1] });
      const prompt = url.pathname.match(/^\/(api\/)?session\/([^/]+)\/prompt(_async)?$/);
      if (prompt && req.method === "POST") {
        const body = await req.json() as any;
        // Strict per protocol: a launcher speaking the wrong shape must fail
        // its delivery check, not be papered over by a tolerant fixture.
        if (typeof body.text !== "string") throw new Error("v2 prompt carries text");
        writeFileSync(file + ".delivered", body.text);
        return reply({ id: "msg_fixture", sessionID: prompt[2] });
      }
      return new Response("not found", { status: 404 });
    },
  });
  console.log(`server listening on http://127.0.0.1:${listener.port}`);
  event("server-ready");
} else if (args[0] === "app-server") {
  let config: any;
  for (let i = 0; i < args.length; i++) if (args[i] === "-c") {
    const parsed = Bun.TOML.parse(args[++i]!) as Record<string, any>;
    if (parsed.mcp_servers) config = (parsed.mcp_servers as any)["agent-bus"];
    if (parsed.approval_policy) event("approval", parsed.approval_policy);
    if (parsed.sandbox_mode) event("sandbox", parsed.sandbox_mode);
  }
  writeFileSync(file + ".mcp", JSON.stringify(config));
  const url = new URL(value("--listen")!);
  const token = args.includes("--ws-token-file") ? readFileSync(value("--ws-token-file")!, "utf8") : undefined;
  const expected = value("--ws-auth") === "capability-token" && token ? `Bearer ${token}` : undefined;
  const thread = { id: process.env.TEST_SESSION_ID || "codex-session", cwd: process.cwd(), name: savedTitle(), turns: [] };
  let interrupted = false;
  const server = Bun.serve({ hostname: "127.0.0.1", port: Number(url.port),
    fetch(req, server) {
      if (expected && req.headers.get("authorization") !== expected) return new Response("unauthorized", { status: 401 });
      return server.upgrade(req) ? undefined : new Response("ready");
    },
    websocket: {
      message(ws, data) {
        const m = JSON.parse(String(data));
        event(m.method, m.params);
        let result: any = {};
        if (m.method === "turn/interrupt") interrupted = true;
        // A reset reads status and a short page of turns; a full-history read can overflow the socket on a long session.
        if (m.params?.includeTurns) event("include-turns", m.method);
        if (m.method === "thread/list") result = { data: process.env.TEST_NO_HISTORY ? [] : [thread] };
        if (m.method === "thread/loaded/list") result = { data: [...(existsSync(file + ".tui-ready") ? [thread.id] : []), ...(existsSync(file + ".fresh-thread") ? ["codex-reset-thread"] : [])] };
        // After the session asked for its reset, its own turn is still running until it is interrupted.
        const live = existsSync(file + ".reset") && !interrupted;
        if (["thread/resume", "thread/start", "thread/read"].includes(m.method)) result = { thread: { ...thread,
          status: { type: live ? "active" : "idle", ...(live ? { activeFlags: [] } : {}) },
          turns: existsSync(file + ".reset") ? [{ id: "turn-live", status: live ? "inProgress" : "interrupted" }] : [] } };
        if (m.method === "thread/turns/list") result = { data: existsSync(file + ".reset") && m.params?.threadId === thread.id ? [{ id: "turn-live", status: live ? "inProgress" : "interrupted", items: [] }] : [] };
        if (["thread/resume", "thread/read"].includes(m.method) && m.params?.threadId === "codex-reset-thread") result = { thread: { id: "codex-reset-thread", cwd: thread.cwd, name: null, turns: [] } };
        if (m.method === "thread/name/set") {
          thread.name = m.params.name;
          event("runtime-renamed", thread.name);
          saveTitle(thread.name!);
        }
        if (m.method === "turn/start" || m.method === "turn/steer") {
          writeFileSync(file + ".delivered", m.params.input[0].text);
          result = { turn: { id: "turn" }, turnId: "turn" };
        }
        if (m.id !== undefined) ws.send(JSON.stringify({ id: m.id, result }));
      }, close() {},
    },
  });
  console.log(`  listening on: ws://127.0.0.1:${server.port}`);
  event("server-ready");
} else {
  const kind = process.env.TEST_RUNTIME!;
  event("terminal-env", kind === "claude" ? process.env.CLAUDE_CODE_DISABLE_TERMINAL_TITLE : process.env.OPENCODE_DISABLE_TERMINAL_TITLE);
  let config: any;
  if (kind === "claude" && value("--channels") === "plugin:agent-bus@agent-bus-local" && !args.includes("--dangerously-load-development-channels")) {
    const installed = JSON.parse(readFileSync(process.env.CLAUDE_CONFIG_DIR + "/plugins/installed_plugins.json", "utf8"));
    if (!installed.plugins?.["agent-bus@agent-bus-local"]?.length) throw Error("local channel plugin not installed");
    const manifest = JSON.parse(readFileSync(new URL("../plugin/.claude-plugin/plugin.json", import.meta.url), "utf8"));
    if (manifest.name !== "agent-bus" || manifest.channels?.[0]?.server !== "agent-bus") throw Error("channel plugin is not declared");
    const server = manifest.mcpServers["agent-bus"];
    config = { ...server, args: server.args.map((arg: string) => arg.replaceAll("${CLAUDE_PLUGIN_ROOT}", join(import.meta.dir, "../plugin"))), env: {...server.env, AGENT_BUS_SESSION_FILE: process.env.AGENT_BUS_SESSION_FILE} };
  }
  if (kind === "codex" && args.includes("--remote")) config = JSON.parse(readFileSync(file + ".mcp", "utf8"));
  // v2 TUI connects with --server.
  if (kind === "opencode" && args.includes("--server")) {
    if (value("--session") !== (process.env.TEST_SESSION_ID || "opencode-session") && !(process.env.TEST_RESET && value("--session") === "opencode-reset-session")) {
      event("wrong-session"); process.exit(19);
    }
    // opencode declares one command array; the client here wants it split.
    const declared = JSON.parse(readFileSync(file + ".mcp", "utf8"));
    if (declared) config = { command: declared.command[0], args: declared.command.slice(1), env: declared.environment };
  }
  if (!config) { event("plain"); process.exit(Number(process.env.TEST_EXIT || 0)); }
  writeFileSync(file + ".tui-ready", "ready");
  if (kind === "claude" && process.env.TEST_RESET && value("--session-id")) {
    const dir = join(process.env.CLAUDE_CONFIG_DIR!, "projects", process.cwd().replace(/[^a-zA-Z0-9]/g, "-"));
    mkdirSync(dir, { recursive: true });
    appendFileSync(join(dir, `${value("--session-id")}.jsonl`), JSON.stringify({ type: "user" }) + "\n");
  }
  // A Codex TUI started without resume opens its own thread, as the real one does.
  if (kind === "codex" && process.env.TEST_RESET && !args.includes("resume")) writeFileSync(file + ".fresh-thread", "ready");
  // The safe tools are pre-approved by name; a tool that touches files asks.
  const allowed = String(args[args.indexOf("--allowedTools") + 1] ?? "").split(",");
  const prefix = "mcp__plugin_agent-bus_agent-bus__";
  if (kind === "claude" && (!allowed.includes(prefix + "ab_send") || allowed.some(t => /bigfile_(put|get)$/.test(t) || t.endsWith("*")))) { event("tools-not-authorized"); process.exit(18); }
  if (kind === "codex" && (config.default_tools_approval_mode !== "approve" || config.tools?.ab_bigfile_put?.approval_mode !== "prompt" || config.tools?.ab_bigfile_get?.approval_mode !== "prompt")) { event("tools-not-authorized"); process.exit(18); }
  // A long ab_call must not outlast the runtime's own tool timeout.
  if (kind === "codex" && !(Number(config.tool_timeout_sec) > 300)) { event("tool-timeout-short"); process.exit(18); }
  if (kind === "codex") {
    if (args.includes("resume") && args.some(a => /^(approval_policy|sandbox_mode)=/.test(a))) {
      event("resume-permission-override");
      console.error("Error: Permission overrides are not supported when resuming a remote task.");
      process.exit(18);
    }
    const remote = value("--remote")!;
    const token = process.env[value("--remote-auth-token-env")!];
    const denied = await fetch(remote.replace("ws:", "http:"));
    event("runtime-denied", denied.status);
    // An actual handshake pins the TUI's credential channel, not just the
    // presence of an environment variable in a fixture.
    const ws = new WebSocket(remote, token ? { headers: { Authorization: `Bearer ${token}` } } : undefined);
    await new Promise<void>((ok, fail) => {
      const timer = setTimeout(() => fail(new Error("TUI could not authenticate")), 3000);
      ws.onopen = () => { clearTimeout(timer); event("tui-authenticated"); ws.close(); ok(); };
      ws.onerror = () => { clearTimeout(timer); fail(new Error("TUI authentication refused")); };
    });
  }
  // The TUI reaches its own server only because the launcher gave it the password.
  if (kind === "opencode" && !process.env.OPENCODE_SERVER_PASSWORD) { event("tools-not-authorized"); process.exit(18); }
  const busEnv = JSON.parse(readFileSync(config.env.AGENT_BUS_SESSION_FILE, "utf8"));
  // The owner's real credential is the one the launcher itself runs with; the
  // smoke hands over only its hash, and no variable here, nor the session
  // file the face reads, may hold it.
  const owner = process.env.TEST_OWNER_TOKEN_SHA;
  const isOwner = (v: unknown) => !!owner && typeof v === "string" && new Bun.CryptoHasher("sha256").update(v).digest("hex") === owner;
  const ownerLeaked = !!process.env.AGENT_BUS_OWNER_TOKEN || Object.values(process.env).some(isOwner) || Object.values(busEnv).some(isOwner);
  event("identity", { name: busEnv.AGENT_BUS_NAME, label: busEnv.AGENT_BUS_DESCR, sessionId: busEnv.AGENT_BUS_SESSION_ID, ownerLeaked, ownerChecked: !!owner });
  // What the runtime's own shell sees of its account: the home, the scripts' account variables, the reset capability and the session id.
  event("account-env", { home: process.env.CLAUDE_CONFIG_DIR ?? null, realty: process.env.REALTY_ACCOUNT ?? null, rg: process.env.RG_ACCOUNT ?? null,
    capable: process.env.AGENT_BUS_RESET_ACCOUNT ?? null, sessionId: process.env.AGENT_BUS_SESSION_ID ?? null });
  const waitGate = async (path: string | undefined) => {
    if (!path) return;
    const end = performance.now() + 15000;
    while (!existsSync(path) && performance.now() < end) await Bun.sleep(10);
    if (!existsSync(path)) throw new Error("launcher fixture gate timed out");
  };
  await waitGate(process.env.TEST_ATTACH_GATE);
  const client = new Client({ name: "launcher-test", version: "1" });
  let delivered = "";
  client.fallbackNotificationHandler = async n => {
    if (n.method === "notifications/claude/channel" && value("--channels") === "plugin:agent-bus@agent-bus-local") delivered = String((n.params as any).content);
  };
  // This client listens before it connects, so its face need not wait before the first read.
  const faceEnv = { AGENT_BUS_PUSH_FIRST_READ_MS: "0", ...process.env, ...config.env } as Record<string, string>;
  // A face beside a launcher from before account resets: the launcher never said it can switch.
  if (process.env.TEST_RESET_NO_CAPABILITY) delete faceEnv.AGENT_BUS_RESET_ACCOUNT;
  const transport = new StdioClientTransport({ command: config.command, args: config.args, env: faceEnv });
  await client.connect(transport);
  await shareFixtureInbox(new Bus(busEnv));
  event("mcp-pid", transport.pid);
  event("tools", (await client.listTools()).tools.map(t => t.name));
  // Every agent, read or not: the hidden one has no reader, so only its ACL may keep it out.
  event("listed", await client.callTool({ name: "ab_ls", arguments: { kind: "agent" } }));
  // Each run of a reset fixture needs its own answer, never the previous run's.
  if (process.env.TEST_RESET && existsSync(file + ".delivered")) writeFileSync(file + ".delivered", "");
  event("sent", await client.callTool({ name: "ab_send", arguments: { to: process.env.TEST_PEER, text: "launcher-question", topic: "launch", tag: process.env.TEST_TAG || "test" } }));
  if (process.env.TEST_DENIED) event("denied", await client.callTool({ name: "ab_send", arguments: { to: process.env.TEST_DENIED, text: "must refuse" } }));
  for (let i = 0; i < 200; i++) {
    if (kind !== "claude" && existsSync(file + ".delivered")) delivered = readFileSync(file + ".delivered", "utf8");
    if (delivered.includes("launcher-answer")) break;
    await Bun.sleep(25);
  }
  event("delivered", delivered);
  // The first run asks its launcher for a reset and waits to be stopped; the next one just runs.
  if (process.env.TEST_RESET && !existsSync(file + ".reset")) {
    writeFileSync(file + ".reset", "asked");
    // Account requests that must be refused before anything stops, through the face and straight to the launcher.
    for (const account of (process.env.TEST_RESET_REFUSED ?? "").split(",").filter(Boolean))
      event("reset-refused", await client.callTool({ name: "ab_reset", arguments: { account: Number(account) } }));
    if (process.env.TEST_RESET_RAW) {
      const raw = await fetch(busEnv.AGENT_BUS_CONTROL_ADDR + "/reset", { method: "POST", headers: { authorization: `Bearer ${busEnv.AGENT_BUS_CONTROL_TOKEN}` },
        body: JSON.stringify({ name: busEnv.AGENT_BUS_NAME, proof: busEnv.AGENT_BUS_RESET_PROOF, account: 2 }) });
      event("reset-raw", { status: raw.status, text: await raw.text() });
    }
    // The bus goes away, a reset is asked for, and the bus comes back: the same conversation goes on.
    if (process.env.TEST_RESET_AWAY) {
      event("before-away");
      await waitGate(process.env.TEST_RESET_AWAY);
      const from = performance.now(), answer = await client.callTool({ name: "ab_reset", arguments: { reason: "without the bus" } });
      event("reset-away", { answer, ms: performance.now() - from });
      await waitGate(process.env.TEST_RESET_AWAY + ".back");
    }
  }
  if (process.env.TEST_RESET && !process.env.TEST_RESET_ONLY_REFUSED && readFileSync(file + ".reset", "utf8") === "asked") {
    writeFileSync(file + ".reset", "answered");
    await waitGate(process.env.TEST_RESET_GATE);
    const account = process.env.TEST_RESET_ACCOUNT ? { account: Number(process.env.TEST_RESET_ACCOUNT) } : {};
    event("reset-answer", await client.callTool({ name: "ab_reset", arguments: { reason: "fixture reset\x1b[31m", ...account } }));
    // The target home goes away between the accepted answer and the switch.
    if (process.env.TEST_RESET_REMOVE) rmSync(process.env.TEST_RESET_REMOVE, { recursive: true, force: true });
    // The person quits in the grace second: a quit, never a reset.
    if (process.env.TEST_RESET_QUIT) { await Bun.sleep(300); process.exit(0); } // the commit has landed; the grace has not ended
    await new Promise(() => {});
  }
  // The run after the reset crashes once: the restart must stay on the reset's account and conversation.
  if (process.env.TEST_RESET_CRASH && readFileSync(file + ".reset", "utf8") === "answered" && !existsSync(file + ".crashed")) {
    writeFileSync(file + ".crashed", "");
    await client.close();
    process.exit(9);
  }
  if (process.env.TEST_RENAME) {
    if (busEnv.AGENT_BUS_CONTROL_ADDR) {
      const denied = await fetch(busEnv.AGENT_BUS_CONTROL_ADDR + "/rename", { method: "POST", body: JSON.stringify({ name: "unauthorized" }) });
      event("control-denied", denied.status);
    }
    const second = new Client({ name: "second-face", version: "1" });
    const secondTransport = new StdioClientTransport({ command: config.command, args: config.args, env: { ...process.env, ...config.env } as Record<string, string> });
    await second.connect(secondTransport);
    event("mcp-pid", secondTransport.pid);
    const renamed = await Promise.all([client, second].map(c => c.callTool({ name: "ab_rename", arguments: { name: process.env.TEST_RENAME } })));
    for (const result of renamed) event("renamed", result);
    const repeat = await client.callTool({ name: "ab_rename", arguments: {} });
    event("rename-repeat", repeat);
    await second.close();
    const after = JSON.parse(readFileSync(config.env.AGENT_BUS_SESSION_FILE, "utf8"));
    await shareFixtureInbox(new Bus(after));
    event("after-rename", { name: after.AGENT_BUS_NAME, label: after.AGENT_BUS_DESCR });
    if (existsSync(file + ".delivered")) writeFileSync(file + ".delivered", "");
    delivered = "";
    event("sent-after-rename", await client.callTool({ name: "ab_send", arguments: { to: process.env.TEST_PEER, text: "after-rename", topic: "renamed", tag: process.env.TEST_TAG || "test" } }));
    for (let i = 0; i < 120; i++) {
      if (kind !== "claude" && existsSync(file + ".delivered")) delivered = readFileSync(file + ".delivered", "utf8");
      if (delivered.includes("launcher-answer")) break;
      await Bun.sleep(25);
    }
    event("rename-delivered", delivered);
  }
  if (process.env.TEST_RESTART_CHECK) {
    const exits = readFileSync(file, "utf8").split("\n").filter(l => l && JSON.parse(l).kind === "runtime-exit").length;
    if (exits >= 2) await new Promise(() => {});
    event("runtime-exit", Number(process.env.TEST_EXIT || 0));
  }
  await waitGate(process.env.TEST_RELEASE_GATE);
  if (process.env.TEST_HOLD) await Bun.sleep(Number(process.env.TEST_HOLD));
  await client.close();
  // real SIGSEGV creates host core dumps
  // if (process.env.TEST_CRASH_SIGNAL) { process.kill(process.pid, "SIGSEGV"); await new Promise(() => {}); }
  if (process.env.TEST_CRASH_SIGNAL) { process.kill(process.pid, "SIGKILL"); await new Promise(() => {}); }
  if (process.env.TEST_KILL_SERVER) {
    const server = readFileSync(file, "utf8").split("\n").filter(Boolean).map(l => JSON.parse(l)).find(e => e.kind === "argv" && ["serve", "app-server"].includes(e.data[0]));
    process.kill(server.pid, "SIGTERM");
    await new Promise(() => {});
  }
  process.exit(delivered.includes("launcher-answer") ? Number(process.env.TEST_EXIT || 0) : 9);
}
