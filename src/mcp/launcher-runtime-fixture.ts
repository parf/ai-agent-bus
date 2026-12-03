import { Bus } from "./bus.ts";
import { shareFixtureInbox } from "./smoke-access.ts";
// Runtime boundary fixture. The bus and MCP face are real in smoke.sh.
import { join } from "node:path";
import { appendFileSync, mkdirSync, existsSync, readFileSync, writeFileSync } from "node:fs";
import { Client } from "@modelcontextprotocol/sdk/client/index.js";
import { StdioClientTransport } from "@modelcontextprotocol/sdk/client/stdio.js";

const args = process.argv.slice(2);
const value = (flag: string) => args[args.indexOf(flag) + 1];
const file = process.env.TEST_EVENTS!;
const event = (kind: string, data: unknown = {}) => appendFileSync(file, JSON.stringify({ kind, data, pid: process.pid, at: Date.now() }) + "\n");
event("argv", args);
event("config-dir", process.env.CLAUDE_CONFIG_DIR || null);
if (args[0] === "plugin") {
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

// opencode: the server the launcher owns, and the TUI attaches to it. The
// fixture speaks v2 for TEST_RUNTIME=opencode and 1.x for opencode1: every
// response wrapped as {data}, the API under /api, prompt bodies carry text.
if (args[0] === "serve") {
  const config = JSON.parse(process.env.OPENCODE_CONFIG_CONTENT || "{}");
  event("permission", config.permission);
  const v2 = process.env.TEST_RUNTIME !== "opencode1";
  writeFileSync(file + ".mcp", JSON.stringify(v2 ? config.mcp?.servers?.["agent-bus"] : config.mcp?.["agent-bus"]));
  const id = process.env.TEST_SESSION_ID || "opencode-session";
  const session = { id, title: savedTitle(), directory: process.cwd(), ...(v2 ? { location: { directory: process.cwd() } } : {}) };
  const expected = process.env.OPENCODE_SERVER_PASSWORD && "Basic " + Buffer.from(`opencode:${process.env.OPENCODE_SERVER_PASSWORD}`).toString("base64");
  const listener = Bun.serve({
    hostname: "127.0.0.1", port: Number(value("--port")),
    async fetch(req) {
      const url = new URL(req.url);
      // Anything that can reach this server can drive the session.
      if (expected && req.headers.get("authorization") !== expected) return new Response("unauthorized", { status: 401 });
      event("http", { method: req.method, path: url.pathname, query: url.search });
      // v2 serves the API under /api; 1.x at the root.
      const base = v2 ? "/api" : "";
      const reply = <T>(data: T, status = 200) => new Response(v2 ? JSON.stringify({ data }) : JSON.stringify(data), { status, headers: { "content-type": "application/json" } });
      if (url.pathname === base + "/config") return reply(v2 ? [] : config);
      if (url.pathname === base + "/session" && req.method === "GET") return reply(process.env.TEST_NO_HISTORY ? [] : [session]);
      if (url.pathname === base + "/session" && req.method === "POST") return reply(session);
      if (!v2 && url.pathname === "/event") {
        return new Response(new ReadableStream({
          async start(controller) {
            // The TUI says which session it opened; that is what the launcher binds.
            for (let i = 0; i < 600 && !existsSync(file + ".tui-ready"); i++) await Bun.sleep(50);
            // The real TUI does not announce initial session creation through
            // tui.session.select. The launcher must attach to an explicit ID.
            controller.enqueue(new TextEncoder().encode(`data: ${JSON.stringify({ type: "server.connected", properties: {} })}\n\n`));
          },
        }), { headers: { "content-type": "text/event-stream" } });
      }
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
        writeFileSync(file + ".delivered", v2 ? (() => { if (typeof body.text !== "string") throw new Error("v2 prompt carries text"); return body.text; })() : (() => { if (!Array.isArray(body.parts)) throw new Error("1.x prompt carries parts"); return body.parts[0].text; })());
        return v2 ? reply({ id: "msg_fixture", sessionID: prompt[2] }) : new Response(null, { status: 204 });
      }
      return new Response("not found", { status: 404 });
    },
  });
  console.log(`${v2 ? "server" : "opencode server"} listening on http://127.0.0.1:${listener.port}`);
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
        if (m.method === "thread/list") result = { data: process.env.TEST_NO_HISTORY ? [] : [thread] };
        if (m.method === "thread/loaded/list") result = { data: existsSync(file + ".tui-ready") ? [thread.id] : [] };
        if (["thread/resume", "thread/start", "thread/read"].includes(m.method)) result = { thread };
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
  // v2 TUI connects with --server; 1.x attached as a subcommand.
  if (kind === "opencode" && args.includes("--server")) {
    if (value("--session") !== (process.env.TEST_SESSION_ID || "opencode-session")) {
      event("wrong-session"); process.exit(19);
    }
    // opencode declares one command array; the client here wants it split.
    const declared = JSON.parse(readFileSync(file + ".mcp", "utf8"));
    if (declared) config = { command: declared.command[0], args: declared.command.slice(1), env: declared.environment };
  }
  if (kind === "opencode1" && args[0] === "attach") {
    if (value("--session") !== (process.env.TEST_SESSION_ID || "opencode-session")) {
      event("wrong-session"); process.exit(19);
    }
    // opencode declares one command array; the client here wants it split.
    const declared = JSON.parse(readFileSync(file + ".mcp", "utf8"));
    if (declared) config = { command: declared.command[0], args: declared.command.slice(1), env: declared.environment };
  }
  if (!config) { event("plain"); process.exit(Number(process.env.TEST_EXIT || 0)); }
  writeFileSync(file + ".tui-ready", "ready");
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
  if ((kind === "opencode" || kind === "opencode1") && !process.env.OPENCODE_SERVER_PASSWORD) { event("tools-not-authorized"); process.exit(18); }
  const busEnv = JSON.parse(readFileSync(config.env.AGENT_BUS_SESSION_FILE, "utf8"));
  // The owner's real credential is the one the launcher itself runs with; the
  // smoke hands over only its hash, and no variable here, nor the session
  // file the face reads, may hold it.
  const owner = process.env.TEST_OWNER_TOKEN_SHA;
  const isOwner = (v: unknown) => !!owner && typeof v === "string" && new Bun.CryptoHasher("sha256").update(v).digest("hex") === owner;
  const ownerLeaked = !!process.env.AGENT_BUS_OWNER_TOKEN || Object.values(process.env).some(isOwner) || Object.values(busEnv).some(isOwner);
  event("identity", { name: busEnv.AGENT_BUS_NAME, label: busEnv.AGENT_BUS_DESCR, ownerLeaked, ownerChecked: !!owner });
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
  const transport = new StdioClientTransport({ command: config.command, args: config.args, env: { ...process.env, ...config.env } as Record<string, string> });
  await client.connect(transport);
  await shareFixtureInbox(new Bus(busEnv));
  event("mcp-pid", transport.pid);
  event("tools", (await client.listTools()).tools.map(t => t.name));
  // Every agent, read or not: the hidden one has no reader, so only its ACL may keep it out.
  event("listed", await client.callTool({ name: "ab_ls", arguments: { kind: "agent" } }));
  event("sent", await client.callTool({ name: "ab_send", arguments: { to: process.env.TEST_PEER, text: "launcher-question", topic: "launch", tag: process.env.TEST_TAG || "test" } }));
  if (process.env.TEST_DENIED) event("denied", await client.callTool({ name: "ab_send", arguments: { to: process.env.TEST_DENIED, text: "must refuse" } }));
  for (let i = 0; i < 200; i++) {
    if (kind !== "claude" && existsSync(file + ".delivered")) delivered = readFileSync(file + ".delivered", "utf8");
    if (delivered.includes("launcher-answer")) break;
    await Bun.sleep(25);
  }
  event("delivered", delivered);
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
