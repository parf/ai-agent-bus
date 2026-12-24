import { expect, test } from "bun:test";
import { existsSync, mkdirSync, mkdtempSync, readFileSync, realpathSync, rmSync, symlinkSync, writeFileSync } from "node:fs";
import { once } from "node:events";
import { createServer } from "node:net";
import { userInfo } from "node:os";
import { join, resolve } from "node:path";
import { CLIENT_PROTOCOL } from "../mcp/protocol.ts";
import { REFUSED, guardedBuild, guardedPath, machineDirs, refusal } from "./bus-guard.ts";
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
    ...(process.env.AB_LAUNCHER_PROGRAM ? { AB_LAUNCHER_PROGRAM: process.env.AB_LAUNCHER_PROGRAM } : {}), ...(onBus ? { AGENT_BUS_ADDR: `http://127.0.0.1:${bus.port}`, AB_TEST_BUS: `http://127.0.0.1:${bus.port}`, AGENT_BUS_TOKEN: "caller" } : {}) };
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

// J281: a launcher that lost its address finds the machine's bus by itself. Here a scratch socket plays that bus, where
// the search finds it first, and counts who connects: the guard decides by the address alone.
async function beside<T>(run: (at: { dir: string; socket: string; env: Record<string, string>; ran: string; reached: () => number }) => Promise<T>): Promise<T> {
  const root = resolve(import.meta.dir, "../../tmp");
  mkdirSync(root, { recursive: true });
  const dir = realpathSync(mkdtempSync(join(root, "g-"))), folder = join(dir, "run/agent-bus"), socket = join(folder, `user-${userInfo().username}.sock`), ran = join(dir, "ran");
  mkdirSync(folder, { recursive: true });
  let connections = 0;
  // A daemon has both: the shared socket for who holds a token, and the account's own.
  const live = [socket, join(folder, "bus.sock")].map(at => createServer(c => { connections++; c.destroy(); }).listen(at));
  await Promise.all(live.map(s => once(s, "listening")));
  writeFileSync(join(dir, "fake"), `#!/bin/sh\n[ "$1" = plugin ] || echo "$@" >> '${ran}'\n`, { mode: 0o700 });
  const env: Record<string, string> = { PATH: process.env.PATH!, HOME: dir, XDG_STATE_HOME: join(dir, "state"), XDG_RUNTIME_DIR: join(dir, "run"), NO_COLOR: "1",
    ...(process.env.AB_LAUNCHER_PROGRAM ? { AB_LAUNCHER_PROGRAM: process.env.AB_LAUNCHER_PROGRAM } : {}) };
  for (const runtime of ["CLAUDE", "CODEX", "OPENCODE", "AGY"]) env[`${runtime}_BIN`] = join(dir, "fake");
  try { return await run({ dir, socket, env, ran, reached: () => connections }); }
  finally { for (const s of live) s.close(); rmSync(dir, { recursive: true, force: true }); }
}

test("a launcher that a test starts refuses every bus but the test's own", () => beside(async ({ socket, env, ran, reached }) => {
  const said = async (runtime: string, more: Record<string, string>) => {
    const proc = Bun.spawn(launcherCommand(runtime), { env: { ...env, ...more }, stdin: "ignore", stdout: "ignore", stderr: "pipe" });
    const timer = setTimeout(() => proc.kill("SIGKILL"), 20_000), text = await new Response(proc.stderr).text();
    clearTimeout(timer);
    return { code: await proc.exited, text };
  };
  for (const runtime of ["claude", "codex", "opencode", "agy"]) {
    const { code, text } = await said(runtime, {});
    expect(text).toContain(`test guard: launcher would reach ${socket}, and the test's bus is not named (AB_TEST_BUS); not started`);
    expect(code).toBe(REFUSED);
  }
  const other = await said("claude", { AB_TEST_BUS: "http://127.0.0.1:1" });
  expect([other.code, other.text.includes("the test's bus is http://127.0.0.1:1")]).toEqual([REFUSED, true]);
  expect([reached(), existsSync(ran)]).toEqual([0, false]);
}), 60_000);

test("the guard goes by the address a program would really reach, and never lets the machine's own through", () => beside(async ({ dir, socket, env }) => {
  const machine = [join(dir, "run/agent-bus")], link = join(dir, "link.sock"), session = join(dir, "session.json");
  const other = [join(dir, "no-machine")];
  symlinkSync(socket, link);
  writeFileSync(session, JSON.stringify({ AGENT_BUS_ADDR: "http://127.0.0.1:1" }));
  expect(refusal({ ...env, AB_TEST_BUS: dir }, "launcher", other)).toBeUndefined(); // found by itself, and the test's
  expect(refusal({ ...env, AGENT_BUS_ADDR: link, AB_TEST_BUS: dir }, "launcher", other)).toBeUndefined();
  for (const reach of [{}, { AGENT_BUS_ADDR: socket }, { AGENT_BUS_ADDR: link }])
    expect(refusal({ ...env, ...reach, AB_TEST_BUS: `${dir}\n${socket}\n${link}` }, "launcher", machine)).toContain("this machine's own bus");
  expect(refusal({ ...env, AGENT_BUS_ADDR: "http://127.0.0.1:2", AB_TEST_BUS: "http://127.0.0.1:1" }, "launcher", other)).toContain("would reach http://127.0.0.1:2");
  // The session's file is agent-bus's address, not a launcher's.
  expect(refusal({ ...env, AGENT_BUS_SESSION_FILE: session, AB_TEST_BUS: "http://127.0.0.1:1" }, "agent-bus", other)).toBeUndefined();
  expect(refusal({ ...env, AGENT_BUS_SESSION_FILE: session, AB_TEST_BUS: "http://127.0.0.1:1" }, "launcher", other)).toContain(socket);
  // An `id` that names no account hides the bus from a launcher, not from agent-bus, and neither does a test's socket
  // before it where nobody listens.
  const bin = join(dir, "bin"), guard = join(import.meta.dir, "bus-guard.ts");
  mkdirSync(bin);
  writeFileSync(join(bin, "id"), "#!/bin/sh\nexit 1\n", { mode: 0o700 });
  const asked = (program: string, more = {}) => Bun.spawnSync([process.execPath, guard, program], { env: { ...env, PATH: `${bin}:${process.env.PATH}`, ...more } });
  expect(asked("launcher").exitCode).toBe(0);
  expect(asked("agent-bus").exitCode).toBe(REFUSED);
  const beyond = asked("agent-bus", { AB_TEST_BUS: join(dir, "run/agent-bus/bus.sock") });
  expect([beyond.exitCode, beyond.stderr.toString().includes(`would reach ${socket}`)]).toEqual([REFUSED, true]);
  // A launcher in a launcher's session finds the guarded commands already there: they are not guarded twice.
  writeFileSync(join(bin, "agent-bus"), "#!/bin/sh\n", { mode: 0o700 });
  const once = guardedPath(`${bin}:/usr/bin`);
  expect(once).toEndWith(`:${bin}:/usr/bin`);
  expect(guardedPath(once)).toBe(once);
  // agent-bus takes --addr before the command, and cli leaves the session.
  const address = (...args: string[]) => refusal({ ...env, AGENT_BUS_SESSION_FILE: session, AB_TEST_BUS: "http://127.0.0.1:1" }, "agent-bus", other, args);
  expect(address("status")).toBeUndefined();
  expect(address("send", "--addr=http://127.0.0.1:3")).toBeUndefined(); // the command's own word
  for (const args of [["--addr", "http://127.0.0.1:3", "status"], ["--addr=http://127.0.0.1:3", "status"]]) expect(address(...args) ?? "passed").toContain("would reach http://127.0.0.1:3");
  expect(address("cli") ?? "passed").toContain(join(dir, "run/agent-bus"));
  for (const own of ["/run/agent-bus/bus.sock", `/run/user/${process.getuid!()}/agent-bus/bus.sock`])
    expect(refusal({ ...env, AGENT_BUS_ADDR: own, AB_TEST_BUS: own }, "launcher", machineDirs())).toContain("this machine's own bus");
}));

// The way launchers of a test reached a live bus: a session of the test, on the test's bus, whose shell had lost its
// address, and the commands typed there.
test("a launcher or agent-bus started in a test session's shell without the address is refused too", () => beside(async ({ dir, env, ran, reached }) => {
  const build = join(dir, "build"), typed = join(dir, "typed"), kept = join(dir, "kept"), done = join(dir, "cli");
  mkdirSync(build);
  for (const runtime of ["claude", "codex", "opencode", "agy"]) symlinkSync(join(import.meta.dir, `ab-${runtime}`), join(build, `ab-${runtime}`));
  writeFileSync(join(build, "agent-bus"), `#!/bin/sh\necho "$@" >> '${done}'\n`, { mode: 0o700 });
  const copy = guardedBuild(build, join(dir, "copy"));
  const lost = "env -u AGENT_BUS_ADDR -u AGENT_BUS_SESSION_FILE";
  writeFileSync(join(dir, "shell"), `#!/bin/sh
[ "$1" = plugin ] && exit 0
[ "$1" = conversations ] && exit 0
echo "\${AGENT_BUS_SESSION_FILE:-none}" > '${kept}'
for x in ab-claude ab-codex ab-opencode ab-agy 'agent-bus status'; do ${lost} ${copy}/$x >> '${typed}' 2>&1; echo "$x $?" >> '${typed}'; done
for x in ab-claude 'agent-bus status' 'agent-bus cli'; do ${lost} $x >> '${typed}' 2>&1; echo "by name: $x $?" >> '${typed}'; done
env -u AGENT_BUS_ADDR agent-bus cli >> '${typed}' 2>&1; echo "with the session's file: agent-bus cli $?" >> '${typed}'
${copy}/agent-bus kept; ${lost} ${copy}/agent-bus --version
exit 0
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
  try {
    const address = `http://127.0.0.1:${bus.port}`, proc = Bun.spawn(launcherCommand("agy"), { cwd: dir, stdin: "ignore", stdout: "ignore", stderr: "pipe",
      env: { ...env, AGY_BIN: join(dir, "shell"), AGENT_BUS_ADDR: address, AB_TEST_BUS: address, AGENT_BUS_TOKEN: "caller", PATH: `${build}:${env.PATH}` } });
    const timer = setTimeout(() => proc.kill("SIGKILL"), 40_000), text = await new Response(proc.stderr).text();
    clearTimeout(timer);
    expect(await proc.exited, text).toBe(0);
    const said = readFileSync(typed, "utf8");
    expect(said.split("\n").filter(l => / \d+$/.test(l))).toEqual(["ab-claude", "ab-codex", "ab-opencode", "ab-agy", "agent-bus status",
      "by name: ab-claude", "by name: agent-bus status", "by name: agent-bus cli", "with the session's file: agent-bus cli"].map(x => `${x} ${REFUSED}`));
    expect(said.split("would reach").length).toBe(10);
    // With the session's file it is the test's bus; the version needs none.
    expect(readFileSync(kept, "utf8")).not.toBe("none\n");
    expect(readFileSync(done, "utf8")).toBe("kept\n--version\n");
    expect([reached(), existsSync(ran)]).toEqual([0, false]);
  } finally { bus.stop(true); }
}), 60_000);
