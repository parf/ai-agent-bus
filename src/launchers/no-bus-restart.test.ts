import { expect, test } from "bun:test";
import { existsSync, mkdirSync, mkdtempSync, readFileSync, realpathSync, rmSync, symlinkSync, writeFileSync } from "node:fs";
import { once } from "node:events";
import { createServer } from "node:net";
import { userInfo } from "node:os";
import { join, resolve } from "node:path";
import { CLIENT_PROTOCOL } from "../mcp/protocol.ts";
import { REFUSED, guardedBuild, guardedPath, machineDirs, noBus, ownBus, refusal } from "./bus-guard.ts";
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
  // The Go launcher's trial program searches as agent-bus does, but knows neither --addr nor a session's file.
  for (const go of ["trial-launcher", "ab-claude-go", "ab-codex-go", "ab-agy-go", "ab-opencode-go"]) expect(asked(go).exitCode).toBe(REFUSED);
  const trial = (more: Record<string, string>, ...args: string[]) => refusal({ ...env, AGENT_BUS_SESSION_FILE: session, AB_TEST_BUS: "http://127.0.0.1:1", ...more }, "trial-launcher", other, args) ?? "passed";
  expect(trial({}, "--addr=http://127.0.0.1:1")).toContain(`would reach ${join(dir, "run/agent-bus/bus.sock")}`);
  expect(trial({ AGENT_BUS_ADDR: "http://127.0.0.1:2" })).toContain("would reach http://127.0.0.1:2");
  expect(trial({ AGENT_BUS_ADDR: "http://127.0.0.1:1" })).toBe("passed");
  // A script goes by the launcher that it starts: the old one takes the first socket, and another one that is there too,
  // such as this machine's, is no reason to refuse. An unset AB_LAUNCHER is the script's own default.
  const mine = join(dir, "mine/agent-bus"), taken = join(mine, `user-${userInfo().username}.sock`);
  mkdirSync(mine, { recursive: true });
  const first = Bun.serve({ unix: taken, fetch: () => new Response() });
  try {
    symlinkSync(socket, join(mine, "bus.sock"));
    for (const script of ["ab-claude", "ab-codex", "ab-opencode", "ab-agy"]) {
      const choice = (AB_LAUNCHER?: string) => refusal({ ...env, XDG_RUNTIME_DIR: join(dir, "mine"), AB_TEST_BUS: taken, AB_LAUNCHER }, script, other) ?? "passed";
      const standard = readFileSync(join(import.meta.dir, script), "utf8").match(/^AB_LAUNCHER_DEFAULT=(old|new)\b/m)?.[1];
      expect([script, choice("old")]).toEqual([script, "passed"]);
      expect(choice("new")).toContain(`would reach ${join(mine, "bus.sock")}`);
      expect(standard).toBeString();
      expect([script, choice()]).toEqual([script, choice(standard)]);
      expect([script, choice("")]).toEqual([script, choice(standard)]);
    }
  } finally { first.stop(true); }
  // agent-bus launcher itself searches as the trial program does.
  const go = (more: Record<string, string>) => refusal({ ...env, AGENT_BUS_SESSION_FILE: session, AB_TEST_BUS: "http://127.0.0.1:1", ...more }, "agent-bus", other, ["launcher", "claude", "--addr=http://127.0.0.1:1"]) ?? "passed";
  expect(go({})).toContain(`would reach ${join(dir, "run/agent-bus/bus.sock")}`);
  expect(go({ AGENT_BUS_ADDR: "http://127.0.0.1:2" })).toContain("would reach http://127.0.0.1:2");
  expect(go({ AGENT_BUS_ADDR: "http://127.0.0.1:1" })).toBe("passed");
  // A launcher in a launcher's session finds the guarded commands already there: they are not guarded twice.
  writeFileSync(join(bin, "agent-bus"), "#!/bin/sh\n", { mode: 0o700 });
  const place = join(dir, "guarded-commands"), once = guardedPath(`${bin}:/usr/bin`, place);
  expect(once).toEndWith(`:${bin}:/usr/bin`);
  expect(guardedPath(once, place)).toBe(once);
  // agent-bus takes --addr before the command, and cli leaves the session.
  const address = (...args: string[]) => refusal({ ...env, AGENT_BUS_SESSION_FILE: session, AB_TEST_BUS: "http://127.0.0.1:1" }, "agent-bus", other, args);
  expect(address("status")).toBeUndefined();
  expect(address("send", "--addr=http://127.0.0.1:3")).toBeUndefined(); // the command's own word
  for (const args of [["--addr", "http://127.0.0.1:3", "status"], ["--addr=http://127.0.0.1:3", "status"]]) expect(address(...args) ?? "passed").toContain("would reach http://127.0.0.1:3");
  // The connector reads its session's file and nothing else; without an address there it searches.
  const unnamed = join(dir, "unnamed.json");
  writeFileSync(unnamed, "{}");
  const own = { AGENT_BUS_ADDR: "http://127.0.0.1:1", AB_TEST_BUS: "http://127.0.0.1:1" };
  expect(refusal({ ...env, ...own, AGENT_BUS_SESSION_FILE: session }, "agent-bus", other, ["connector"])).toBeUndefined();
  for (const args of [["connector"], ["--addr=http://127.0.0.1:1", "connector"]])
    expect(refusal({ ...env, ...own, AGENT_BUS_SESSION_FILE: unnamed }, "agent-bus", other, args) ?? "passed").toContain(join(dir, "run/agent-bus"));
  expect(address("cli") ?? "passed").toContain(join(dir, "run/agent-bus"));
  for (const own of ["/run/agent-bus/bus.sock", `/run/user/${process.getuid!()}/agent-bus/bus.sock`])
    expect(refusal({ ...env, AGENT_BUS_ADDR: own, AB_TEST_BUS: own }, "launcher", machineDirs())).toContain("this machine's own bus");
}));

test("the guard sees through an address that a test names itself", () => beside(async ({ dir, socket, env }) => {
  const other = [join(dir, "no-machine")], named = join(dir, "named");
  const why = (address: string, bus = address, machine = other) => refusal({ ...env, AGENT_BUS_ADDR: address, AB_TEST_BUS: bus }, "launcher", machine) ?? "passed";
  mkdirSync(named);
  for (const own of ["http://127.0.0.1:6767", "https://bus.example:6767", "http://[::1]:6767/", "http://127.0.0.1:6768"]) expect(why(own)).toContain("the port of a machine's own bus");
  expect(why("https://bus.example")).toBe("passed");
  for (const odd of ["run/agent-bus/bus.sock", "../run/agent-bus/bus.sock", "unix:/run/agent-bus/bus.sock", "127.0.0.1:6767"]) expect(why(odd)).toContain("neither an absolute path nor an http address");
  // Neither `..` nor a link leads out of a named folder, there or not there yet, and `..` does not hide the machine's.
  symlinkSync(socket, join(named, "link.sock"));
  symlinkSync(join(dir, "run"), join(named, "folder"));
  // The system follows a link before the ".." after it: this is dir/elsewhere.sock, not named/elsewhere.sock.
  mkdirSync(join(dir, "deep"));
  symlinkSync("../deep", join(named, "away"));
  expect(why(`${named}/away/../elsewhere.sock`, named)).toContain(`would reach ${named}/away/../elsewhere.sock, and the test's bus is ${named}`);
  symlinkSync("../later/bus.sock", join(named, "nowhere.sock")); // nothing is there yet
  symlinkSync("../round.sock", join(named, "round.sock"));
  symlinkSync("round.sock", join(dir, "round.sock"));
  // A machine's folder counts as written too: a link in it may lead out.
  expect(why(`${named}/folder/x.sock`, dir, [join(named, "folder/x.sock")])).toContain("this machine's own bus");
  symlinkSync(named, join(dir, "machine"));
  symlinkSync(join(dir, "elsewhere.sock"), join(named, "out.sock"));
  expect(why(`${dir}/machine/out.sock`, dir, [join(dir, "machine")])).toContain("this machine's own bus");
  for (const out of ["../run/agent-bus/bus.sock", "../later/bus.sock", "link.sock", "nowhere.sock", "folder/agent-bus/bus.sock", "folder/later.sock"])
    expect(why(`${named}/${out}`, named)).toContain(`the test's bus is ${named}`);
  expect(why(`${named}/later.sock`, named)).toBe("passed");
  expect(why(`${named}/round.sock`, named)).toBeString(); // links in a ring end the search
  expect(why("/nonexistent/../run/agent-bus/bus.sock", undefined, machineDirs())).toContain("this machine's own bus");
  // The login's own folders, where they are no test's scratch; a Mac user install's.
  const mine = machineDirs(1, { XDG_RUNTIME_DIR: "/srv/run/someone", XDG_STATE_HOME: "/srv/state" }, "/home/someone");
  for (const own of ["/run/user/1/agent-bus", "/srv/run/someone/agent-bus", "/srv/state/agent-bus", "/home/someone/.local/state/agent-bus"]) expect(mine).toContain(own);
  expect(machineDirs(1, { XDG_RUNTIME_DIR: env.XDG_RUNTIME_DIR, XDG_STATE_HOME: env.XDG_STATE_HOME }, "/home/someone").filter(d => d.startsWith(dir))).toEqual([]);
  // A start whose bus is the one in its environment: without an address it would search, and find this one.
  expect(() => ownBus(env)).toThrow(`test guard: a face would reach ${socket}, and the test's bus is not named`);
  expect(() => ownBus({ ...env, AGENT_BUS_ADDR: "http://127.0.0.1:6767" })).toThrow("the port of a machine's own bus");
  expect(ownBus({ ...env, AGENT_BUS_ADDR: "http://127.0.0.1:1" }).AGENT_BUS_ADDR).toBe("http://127.0.0.1:1");
  // The face takes its bus from a session's file, when it is given one.
  const session = (address: string) => { const file = join(dir, "own.json"); writeFileSync(file, JSON.stringify({ AGENT_BUS_ADDR: address })); return { ...env, AGENT_BUS_SESSION_FILE: file }; };
  expect(() => ownBus({ ...session("/run/agent-bus/bus.sock"), AGENT_BUS_ADDR: "http://127.0.0.1:1" })).toThrow("a face would reach /run/agent-bus/bus.sock, this machine's own bus");
  expect(() => ownBus(session("http://127.0.0.1:6767"))).toThrow("the port of a machine's own bus");
  expect(() => ownBus({ ...session("http://127.0.0.1:2"), AGENT_BUS_ADDR: "http://127.0.0.1:1" })).toThrow("the test's bus is http://127.0.0.1:1");
  expect(() => ownBus({ ...session("http://127.0.0.1:1"), AGENT_BUS_ADDR: "http://127.0.0.1:1" })).not.toThrow();
  expect(() => ownBus({ ...session(""), AGENT_BUS_ADDR: "http://127.0.0.1:1" })).toThrow(`would reach ${socket}`); // an empty one lets it search
  expect(ownBus(noBus(env)).AGENT_BUS_ADDR).toStartWith("/nonexistent/");
}));

// The way launchers of a test reached a live bus: a session of the test, on the test's bus, whose shell had lost its
// address, and the commands typed there.
test("a launcher or agent-bus started in a test session's shell without the address is refused too", () => beside(async ({ dir, env, ran, reached }) => {
  const build = join(dir, "build"), typed = join(dir, "typed"), kept = join(dir, "kept"), done = join(dir, "cli");
  mkdirSync(build);
  for (const runtime of ["claude", "codex", "opencode", "agy"]) symlinkSync(join(import.meta.dir, `ab-${runtime}`), join(build, `ab-${runtime}`));
  for (const go of ["trial-launcher", "ab-claude-go", "ab-codex-go", "ab-agy-go", "ab-opencode-go"]) writeFileSync(join(build, go), `#!/bin/sh\necho trial "$@" >> '${done}'\n`, { mode: 0o700 });
  writeFileSync(join(build, "agent-bus"), `#!/bin/sh\necho "$@" >> '${done}'\n`, { mode: 0o700 });
  const copy = guardedBuild(build, join(dir, "copy"));
  const lost = "env -u AGENT_BUS_ADDR -u AGENT_BUS_SESSION_FILE";
  writeFileSync(join(dir, "shell"), `#!/bin/sh
[ "$1" = plugin ] && exit 0
[ "$1" = conversations ] && exit 0
echo "\${AGENT_BUS_SESSION_FILE:-none}" > '${kept}'
for x in ab-claude ab-codex ab-opencode ab-agy trial-launcher ab-claude-go ab-codex-go ab-agy-go ab-opencode-go 'agent-bus status'; do ${lost} ${copy}/$x >> '${typed}' 2>&1; echo "$x $?" >> '${typed}'; done
for x in ab-claude trial-launcher ab-claude-go ab-codex-go ab-agy-go ab-opencode-go 'agent-bus status' 'agent-bus cli'; do ${lost} $x >> '${typed}' 2>&1; echo "by name: $x $?" >> '${typed}'; done
env -u AGENT_BUS_ADDR agent-bus cli >> '${typed}' 2>&1; echo "with the session's file: agent-bus cli $?" >> '${typed}'
${copy}/agent-bus kept; ${lost} ${copy}/agent-bus --version
for x in --help --version; do ${lost} trial-launcher $x >> '${typed}' 2>&1; echo "trial-launcher $x $?" >> '${typed}'; done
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
    expect(said.split("\n").filter(l => / \d+$/.test(l))).toEqual(["ab-claude", "ab-codex", "ab-opencode", "ab-agy", "trial-launcher", "ab-claude-go", "ab-codex-go", "ab-agy-go", "ab-opencode-go", "agent-bus status",
      "by name: ab-claude", "by name: trial-launcher", "by name: ab-claude-go", "by name: ab-codex-go", "by name: ab-agy-go", "by name: ab-opencode-go", "by name: agent-bus status", "by name: agent-bus cli", "with the session's file: agent-bus cli", "trial-launcher --help", "trial-launcher --version"].map(x => `${x} ${REFUSED}`));
    expect(said.split("would reach").length).toBe(22);
    // With the session's file it is the test's bus; the version needs none.
    expect(readFileSync(kept, "utf8")).not.toBe("none\n");
    expect(readFileSync(done, "utf8")).toBe("kept\n--version\n");
    expect([reached(), existsSync(ran)]).toEqual([0, false]);
  } finally { bus.stop(true); }
}), 60_000);

// The wrapper for trials by hand, with a stand-in for the daemon and for the CLI that asks it for a token. The scratch
// socket that plays this machine's bus lies in the caller's runtime directory. The ones in /tmp play the person's tmux
// server, and a daemon that makes its folder anew while the trial runs: those can lie nowhere else.
test("a trial by hand sees neither this machine's bus nor the person's home, only its own bus", () => beside(async ({ dir, socket, env, reached }) => {
  const programs = join(dir, "programs");
  mkdirSync(programs);
  writeFileSync(join(programs, "agent-busd"), `#!${process.execPath}
Bun.serve({ unix: process.argv[process.argv.indexOf("--socket") + 1], fetch: () => Response.json({ you: "owner@test" }) });
`, { mode: 0o700 });
  writeFileSync(join(programs, "agent-bus"), '#!/bin/sh\necho "token-of $AGENT_BUS_ADDR"\n', { mode: 0o700 });
  const start = (given: Record<string, string>, ...command: string[]) => Bun.spawn([join(import.meta.dir, "trial.sh"), ...command], { cwd: given.CWD ?? dir, stdin: "ignore", stdout: "pipe", stderr: "pipe",
    env: { ...env, CLIENT_BIN: programs, AGENT_BUS_SESSION_FILE: "/of/the/caller", AGENT_BUS_TOKEN: "of-the-caller", ...given } });
  const end = async (p: ReturnType<typeof start>) => {
    const [stdout, stderr, exitCode] = await Promise.all([new Response(p.stdout).text(), new Response(p.stderr).text(), p.exited]);
    return { stdout, stderr, exitCode };
  };
  const hidden = [import.meta.dir, dir].map(at => realpathSync(at)).find(at => /^\/(run|tmp|var\/tmp)\//.test(at));
  if (hidden) { console.log(`NOT TESTED: the wrapper for trials by hand: ${hidden} is one of those that it hides`); return; }
  const probe = Bun.spawnSync(["unshare", "--map-current-user", "--mount", "--net", "--keep-caps", "--pid", "--fork", "--mount-proc", "true"]);
  if (process.platform !== "linux" || probe.exitCode !== 0) { console.log(`NOT TESTED: the wrapper for trials by hand: ${probe.stderr.toString().trim() || process.platform}`); return; }
  const before = mkdtempSync("/tmp/ab-trial-test-"), later = `${before}-later`, left = `${86400 + process.pid}.25`;
  const listen = (at: string) => { mkdirSync(at, { recursive: true }); return Bun.serve({ unix: join(at, "default"), fetch: () => new Response("outside") }); };
  const servers: ReturnType<typeof listen>[] = [];
  try {
  const web = Bun.serve({ hostname: "127.0.0.1", port: 0, fetch: () => new Response("outside") });
  servers.push(web, listen(before));
  const running = start({}, "bash", "-c", `
echo "bus $AGENT_BUS_ADDR"; echo "named $AB_TEST_BUS"; echo "home $HOME"; echo "runtime $XDG_RUNTIME_DIR"; echo "file \${AGENT_BUS_SESSION_FILE:-none}"
[ -S "$AGENT_BUS_ADDR" ] && echo "its own bus is there"
echo "in sight: $(find '${join(dir, "run")}' -mindepth 1 | wc -l)"
command -v agent-bus
env -u AGENT_BUS_ADDR '${process.execPath}' '${join(import.meta.dir, "bus-guard.ts")}' agent-bus >/dev/null && echo "a lost address finds nothing"
AGENT_BUS_ADDR='${socket}' '${process.execPath}' '${join(import.meta.dir, "bus-guard.ts")}' agent-bus 2>&1; echo "refused $?"
echo "covers: $(find /run /tmp /var/tmp -mindepth 1 ! -path /run/mount ! -path /run/user ! -path "/run/user/$(id -u)" | wc -l)"; echo "own: $(stat -c %a "/run/user/$(id -u)") $(ls -A "/run/user/$(id -u)" | wc -l)"; echo "tmux $TMUX_TMPDIR"
[ -S '${before}/default' ] && echo "a server outside is in sight"
touch '${dir}/started'; for i in $(seq 200); do [ -e '${dir}/made' ] && break; sleep 0.05; done
[ -e '${dir}/made' ] && [ ! -e '${later}' ] && echo "nothing appears later"
(exec 3<>/dev/tcp/127.0.0.1/${web.port}) 2>/dev/null && echo "the network is in sight"
echo "processes: $(ls /proc | grep -c '^[0-9]')"
setsid sleep ${left} >/dev/null 2>&1 & sleep 0.1
echo "rights $(sed -n 's/^CapEff:[^0-9a-f]*//p' /proc/self/status)"; umount /run/agent-bus 2>/dev/null && echo "uncovered"; exit 5`);
  const until = Date.now() + 20_000;
  while (!existsSync(join(dir, "started")) && running.exitCode === null && Date.now() < until) await Bun.sleep(20);
  servers.push(listen(later));
  writeFileSync(join(dir, "made"), "");
  const ran = await end(running);
  const said = ran.stdout, at = said.match(/^named (.*)$/m)?.[1] ?? "none";
  expect(ran.exitCode, said + ran.stderr).toBe(5);
  expect(Number(said.match(/^processes: (\d+)$/m)?.[1])).toBeLessThan(20);
  expect(at).toStartWith(resolve(import.meta.dir, "../../tmp/clients-test."));
  for (const line of [`bus ${at}/bus.sock`, `home ${at}/home`, `runtime ${at}/run`, "file none", "its own bus is there", "in sight: 0", "a lost address finds nothing", "rights 0000000000000000", "covers: 0", "own: 700 0", `tmux ${at}/run`, "nothing appears later", `refused ${REFUSED}`])
    expect(said.split("\n")).toContain(line);
  expect(said).not.toMatch(/uncovered|in sight$/m);
  expect(Bun.spawnSync(["pgrep", "-f", `sleep ${left}`]).stdout.toString()).toBe(""); // it went with the trial
  expect(said).toContain(`${at}/guarded-commands/`);
  expect([reached(), existsSync(at)]).toEqual([0, false]);
  // What the command needs must not lie where it cannot see it, and a runtime directory elsewhere must be there to be hidden.
  for (const [given, command, why] of [
    [{}, [], "which command? For example: trial.sh bash"],
    [{ CWD: before }, ["true"], `${before} is hidden in a trial: start it from another directory, with programs from another one`],
    [{ CLIENT_BIN: before }, ["true"], `${before} is hidden in a trial: start it from another directory, with programs from another one`],
    [{ XDG_RUNTIME_DIR: join(dir, "not-yet") }, ["true"], `the runtime directory ${join(dir, "not-yet")} is not there yet, so it cannot be hidden`],
  ] as const) {
    const none = await end(start(given, ...command));
    expect([none.exitCode, none.stderr]).toEqual([2, `trial.sh: ${why}\n`]);
  }
  } finally {
    for (const server of servers) server.stop(true);
    for (const at of [before, later]) rmSync(at, { recursive: true, force: true });
  }
}), 60_000);
