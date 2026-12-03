import { expect, test } from "bun:test";
import { once } from "node:events";
import { mkdirSync, mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { createServer, type Socket } from "node:net";
import { join, resolve } from "node:path";
import { createInterface } from "node:readline";
import { lines } from "../mcp/rpc.ts";
import { askAIFace, askAIStart, askAITools } from "./ask-ai.ts";

const scratch = resolve(import.meta.dir, "../../tmp/ask-ai-launcher");
const root = resolve(import.meta.dir, "../plugin");
const session = "11111111-1111-4111-8111-111111111111";

// Within a bounded wait, or undefined: a channel that never connects fails an
// assertion, not the test's timeout.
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
    // The guide is named in the person's own profile, as Claude finds it.
    expect(initialized.result.instructions).toContain("guide at " + join(c.dir, ".claude/agent-bus-guide.md") + " for");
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
});

// A release's plugin runs `agent-bus-mcp channel`, which switches on the variable.
test("an Ask AI start's channel connects to the runner's bridge from a release", async () => {
  await servesTheBridge([process.execPath, resolve(import.meta.dir, "../ts-main.ts"), "mcp", "channel"], true);
});

test("an Ask AI start is refused where it cannot be served", () => {
  expect(askAIStart("claude", undefined, undefined)).toBeUndefined();
  expect(askAIStart("claude", "/run/user/1/ask-ai/bridge.sock", session)).toBe("/run/user/1/ask-ai/bridge.sock");
  expect(() => askAIStart("claude", "bridge.sock", session)).toThrow("absolute");
  expect(() => askAIStart("claude", "/b.sock", undefined)).toThrow("--session-id");
  for (const runtime of ["codex", "opencode", "opencode1"]) expect(() => askAIStart(runtime, "/b.sock", session)).toThrow("ab-claude only");
});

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
    const proc = Bun.spawn([process.execPath, join(import.meta.dir, "launcher.ts"), "claude", "--session-id", session], {
      cwd: dir, stdout: "pipe", stderr: "pipe",
      env: { ...process.env, AGENT_BUS_TOKEN: "", AGENT_BUS_ADDR: "", AGENT_BUS_NAME: "", AB_TAB_TITLE: "", AGENT_BUS_TITLE_OWNER: "",
        AGENT_BUS_ASK_AI_BRIDGE: join(dir, "bridge.sock"), CLAUDE_BIN: join(dir, "claude"), HOME: dir, CLAUDE_CONFIG_DIR: "",
        XDG_STATE_HOME: join(dir, "state"), PATH: `${bin}:${process.env.PATH}` },
    });
    expect(await within(proc.exited, 15_000)).toBe(1);
    expect(await new Response(proc.stderr).text()).toContain("an Ask AI start needs the bus");
    expect(await Bun.file(calls).exists()).toBe(false);
  } finally { rmSync(dir, { recursive: true, force: true }); }
});
