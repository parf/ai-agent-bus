import { expect, test } from "bun:test";
import { existsSync, mkdirSync, mkdtempSync, readFileSync, realpathSync, rmSync, writeFileSync } from "node:fs";
import { join, resolve } from "node:path";
import { CLIENT_PROTOCOL } from "../mcp/protocol.ts";
import { launcherCommand } from "./launcher-under-test.ts";

// J13: without a bus, a restart after the first session's transcript exists
// continues that conversation instead of starting a new one.
test("no-bus Claude restart continues the transcript the crashed start wrote", async () => {
  const root = resolve(import.meta.dir, "../../tmp/no-bus-tests");
  mkdirSync(root, { recursive: true });
  const dir = mkdtempSync(join(root, "run-"));
  try {
    const home = join(dir, "claude"), cwd = join(dir, "work"), calls = join(dir, "calls");
    mkdirSync(cwd);
    const project = join(home, "projects", cwd.replace(/[^a-zA-Z0-9]/g, "-"));
    // The fake runtime records its arguments; the first start writes a transcript and crashes.
    const fake = join(dir, "claude-fake");
    writeFileSync(fake, `#!${process.execPath}
import { appendFileSync, existsSync, mkdirSync, writeFileSync } from "node:fs";
const args = process.argv.slice(2);
if (args[0] === "plugin") { // the launcher's plugin setup, as the runtime fixture answers it
  const plugins = process.env.CLAUDE_CONFIG_DIR + "/plugins";
  mkdirSync(plugins, { recursive: true });
  if (args[1] === "marketplace") writeFileSync(plugins + "/known_marketplaces.json", JSON.stringify({ "agent-bus-local": { source: { source: "directory", path: args[3] } } }));
  else writeFileSync(plugins + "/installed_plugins.json", JSON.stringify({ plugins: { "agent-bus@agent-bus-local": [{ scope: "user" }] } }));
  process.exit(0);
}
const first = !existsSync(process.env.TEST_CALLS);
appendFileSync(process.env.TEST_CALLS, JSON.stringify(args) + "\\n");
if (first) {
  mkdirSync(process.env.TEST_PROJECT, { recursive: true });
  writeFileSync(process.env.TEST_PROJECT + "/11111111-1111-4111-8111-111111111111.jsonl", JSON.stringify({ type: "user", message: { content: "hi" } }) + "\\n");
  process.exit(3);
}
process.exit(0);
`, { mode: 0o700 });
    // No bus: no token or address, and an `id` that names no account, so the
    // launcher cannot find this host's own socket and register on a live bus.
    const bin = join(dir, "bin");
    mkdirSync(bin);
    writeFileSync(join(bin, "id"), "#!/bin/sh\nexit 1\n", { mode: 0o700 });
    const env: Record<string, string> = { ...process.env as Record<string, string>, AGENT_BUS_TOKEN: "", AGENT_BUS_ADDR: "", AGENT_BUS_NAME: "",
      AB_TAB_TITLE: "", AGENT_BUS_TITLE_OWNER: "", CLAUDE_BIN: fake, CLAUDE_CONFIG_DIR: home, XDG_STATE_HOME: join(dir, "state"),
      TEST_CALLS: calls, TEST_PROJECT: project, PATH: `${bin}:${process.env.PATH}` };
    const proc = Bun.spawn(launcherCommand("claude", "--restart=1"), { cwd, env, stdout: "pipe", stderr: "pipe" });
    const timer = setTimeout(() => proc.kill("SIGKILL"), 20_000); // success returns; a hang fails below
    const code = await proc.exited;
    if (code !== 0) console.log(await new Response(proc.stderr).text());
    clearTimeout(timer);
    const runs = existsSync(calls) ? readFileSync(calls, "utf8").trim().split("\n").map(l => JSON.parse(l) as string[]) : [];
    expect(code).toBe(0);
    expect(runs).toHaveLength(2);
    expect(runs[0]).not.toContain("--channels"); // the plain runtime path, not the bus one
    expect(runs[0]).not.toContain("--continue");
    expect(runs[1]).toContain("--continue");
  } finally { rmSync(dir, { recursive: true, force: true }); }
});

// J262: from "--" on, the runtime reads everything as the prompt. So the launcher's own options go before it, and
// words of the prompt that look like options stay in it. Every runtime is a stand-in that notes its arguments.
const PROMPT = ["--", "--fresh", "-2", "--permission-mode", "plan", "-s", "resume", "--continue", "-i", "x"];

async function start(runtime: string, onBus: boolean, args: string[], crashes = 0): Promise<string[][]> {
  const root = resolve(import.meta.dir, "../../tmp/no-bus-tests");
  mkdirSync(root, { recursive: true });
  const dir = realpathSync(mkdtempSync(join(root, "prompt-"))), calls = join(dir, "calls"), cwd = join(dir, "work"), bin = join(dir, "bin"), fake = join(dir, "fake");
  mkdirSync(cwd);
  mkdirSync(bin);
  // An `id` that names no account: the launcher cannot find this host's own socket.
  writeFileSync(join(bin, "id"), "#!/bin/sh\nexit 1\n", { mode: 0o700 });
  writeFileSync(fake, `#!${process.execPath}
import { appendFileSync, mkdirSync, readFileSync, writeFileSync } from "node:fs";
const args = process.argv.slice(2);
if (args[0] === "plugin") {
  const plugins = process.env.HOME + "/.claude/plugins";
  mkdirSync(plugins, { recursive: true });
  if (args[1] === "marketplace") writeFileSync(plugins + "/known_marketplaces.json", JSON.stringify({ "agent-bus-local": { source: { source: "directory", path: args[3] } } }));
  else writeFileSync(plugins + "/installed_plugins.json", JSON.stringify({ plugins: { "agent-bus@agent-bus-local": [{ scope: "user" }] } }));
} else if (args[0] !== "conversations") {
  appendFileSync(${JSON.stringify(calls)}, JSON.stringify(args) + "\\n");
  if (readFileSync(${JSON.stringify(calls)}, "utf8").trim().split("\\n").length <= ${crashes}) process.exit(3);
}
`, { mode: 0o700 });
  let session = "";
  const bus = Bun.serve({ hostname: "127.0.0.1", port: 0, async fetch(req) {
    switch (new URL(req.url).pathname) {
      case "/identity": return Response.json({ protocol: CLIENT_PROTOCOL, protocol_min: CLIENT_PROTOCOL });
      case "/status": return Response.json({ you: req.headers.get("x-agent-bus-token") === "session" ? session : "owner@test", realm: "test" });
      case "/ls": return Response.json(session ? [{ name: session, kind: "agent", readers: 0 }] : []);
      case "/register": { const record = await req.json() as { name: string }; session = record.name; return Response.json(record); }
      case "/token": return Response.json({ token: "session" });
    }
    return Response.json({ error: "not in this bus" }, { status: 404 });
  } });
  const env = { PATH: `${bin}:${process.env.PATH}`, HOME: dir, XDG_STATE_HOME: join(dir, "state"), XDG_RUNTIME_DIR: join(dir, "run"), NO_COLOR: "1", [`${runtime.toUpperCase()}_BIN`]: fake,
    ...(process.env.AB_LAUNCHER_PROGRAM ? { AB_LAUNCHER_PROGRAM: process.env.AB_LAUNCHER_PROGRAM } : {}), ...(onBus ? { AGENT_BUS_ADDR: `http://127.0.0.1:${bus.port}`, AGENT_BUS_TOKEN: "caller" } : {}) };
  try {
    const proc = Bun.spawn(launcherCommand(runtime, ...args), { cwd, env, stdin: "ignore", stdout: "ignore", stderr: "pipe" });
    const timer = setTimeout(() => proc.kill("SIGKILL"), 20_000);
    const said = await new Response(proc.stderr).text(), code = await proc.exited;
    clearTimeout(timer);
    if (code !== 0) throw new Error(`${runtime}: ${code} ${said}`);
    return existsSync(calls) ? readFileSync(calls, "utf8").trim().split("\n").map(l => JSON.parse(l) as string[]) : [];
  } finally { bus.stop(true); rmSync(dir, { recursive: true, force: true }); }
}

// What each must have before "--": an option that the launcher adds behind the person's own.
for (const [runtime, onBus, own] of [
  ["claude", false, ["--settings", "--permission-mode"]], ["claude", true, ["--settings", "--permission-mode", "--channels", "--session-id"]],
  ["codex", false, ["resume", "--dangerously-bypass-approvals-and-sandbox"]], ["opencode", false, ["--continue"]],
  ["agy", false, ["--dangerously-skip-permissions"]], ["agy", true, ["--dangerously-skip-permissions", "-i"]],
] as const) test(`ab-${runtime}${onBus ? "" : " without a bus"} puts its options before "--" and leaves the prompt as it is`, async () => {
  const [args] = await start(runtime, onBus, ["--model", "m", ...PROMPT]);
  const at = args!.indexOf("--");
  expect(args!.slice(at)).toEqual(PROMPT);
  const before = args!.slice(0, at);
  expect(before).toContain("m");
  for (const option of own) expect(before).toContain(option);
  if (runtime === "claude") expect(before[before.indexOf("--permission-mode") + 1]).toBe("auto");
}, 30_000);

test("a restart after a crash keeps ab-claude's prompt behind its options", async () => {
  const runs = await start("claude", true, ["--restart=1", ...PROMPT], 1);
  expect(runs).toHaveLength(2);
  for (const args of runs) {
    expect(args.slice(args.indexOf("--"))).toEqual(PROMPT);
    expect(args.slice(0, args.indexOf("--"))).toContain("--permission-mode");
  }
}, 30_000);
