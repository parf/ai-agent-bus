import "./restart.test.ts";
import { expect, test } from "bun:test";
import { chmodSync, mkdirSync, mkdtempSync, rmSync, symlinkSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { Bus, BusError, clientSocket, DARWIN_SYSTEM_RUNTIME_DIR, defaultSocket, runningFromUserInstall, runtimeTags, socketDirs, SYSTEM_RUNTIME_DIR, triedSockets } from "../mcp/bus.ts";
import { channelRegistered, checkTokenBus, gitRoot, localAddress, runtimeBinary, tokenBus } from "./local.ts";
import { missingFace } from "./light.ts";

test("a session's token goes with the address of its bus, and no token with none", () => {
  expect(tokenBus({ AGENT_BUS_TOKEN: "abc", AGENT_BUS_ADDR: "/run/bus.sock" })).toEqual({
    AGENT_BUS_TOKEN_BUS: "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad /run/bus.sock" });
  expect(tokenBus({ AGENT_BUS_ADDR: "/run/bus.sock" })).toEqual({});
  // No bus found: said at once, since another look could find another bus.
  const AGENT_BUS_TOKEN = "abc", bus = tokenBus({ AGENT_BUS_TOKEN, AGENT_BUS_ADDR: "/run/bus.sock" });
  expect(() => checkTokenBus({ AGENT_BUS_TOKEN, ...bus })).toThrow("no daemon found; tried: ");
  expect(() => checkTokenBus({ AGENT_BUS_TOKEN: "another", ...bus })).not.toThrow();
});

test("OpenCode uses the user wrapper ahead of PATH, with explicit executable overrides authoritative", () => {
  const root = resolve(import.meta.dir, "../../tmp/runtime-discovery");
  mkdirSync(root, { recursive: true });
  const home = mkdtempSync(join(root, "run-"));
  const local = join(home, ".local/bin/opencode"), system = join(home, "system");
  mkdirSync(join(home, ".local/bin"), { recursive: true });
  mkdirSync(system);
  const binary = join(system, "opencode");
  writeFileSync(binary, "#!/bin/sh\nexit 0\n", { mode: 0o700 });
  try {
    expect(runtimeBinary("opencode", { PATH: system }, home)).toBe(binary);
    writeFileSync(local, "#!/bin/sh\nexit 0\n", { mode: 0o700 });
    expect(runtimeBinary("opencode", { PATH: system }, home)).toBe(local);
    expect(runtimeBinary("opencode", { PATH: system, OPENCODE_BIN: binary }, home)).toBe(binary);
    expect(runtimeBinary("opencode", { PATH: system, OPENCODE_BIN: join(home, "missing") }, home)).toBeNull();
  } finally { rmSync(home, { recursive: true, force: true }); }
});

test("local discovery prefers the login socket, falls back to the system socket, and honors overrides", () => {
  const root = resolve(import.meta.dir, "../../tmp/local-discovery");
  mkdirSync(root, { recursive: true });
  const dir = mkdtempSync(join(root, "run-"));
  const login = join(dir, "login");
  const system = join(dir, "system");
  mkdirSync(join(login, "agent-bus"), { recursive: true });
  mkdirSync(system);
  const filename = `user-${Bun.spawnSync(["id", "-nu"]).stdout.toString().trim()}.sock`;
  const systemPath = join(system, filename);
  const loginPath = join(login, "agent-bus", filename);
  const listeners: ReturnType<typeof Bun.listen>[] = [];
  const listen = (unix: string) => listeners.push(Bun.listen({ unix, socket: { data() {} } }));
  try {
    expect(localAddress({}, system)).toBeUndefined();
    writeFileSync(systemPath, "not a socket");
    expect(localAddress({}, system)).toBeUndefined();
    rmSync(systemPath);
    listen(systemPath);
    expect(localAddress({ XDG_RUNTIME_DIR: login }, system)).toBe(systemPath);
    listen(loginPath);
    expect(localAddress({ XDG_RUNTIME_DIR: login }, system)).toBe(loginPath);
    expect(localAddress({ XDG_RUNTIME_DIR: login, AGENT_BUS_ADDR: "/missing/explicit.sock" }, system)).toBe("/missing/explicit.sock");
    // A token must not be replaced by the mapped socket's owner identity.
    expect(localAddress({ AGENT_BUS_TOKEN: "session-token" }, system)).toBeUndefined();
    const shared = join(system, "bus.sock");
    listen(shared);
    expect(localAddress({ AGENT_BUS_TOKEN: "session-token" }, system)).toBe(shared);
  } finally {
    for (const listener of listeners) listener.stop(true);
    rmSync(dir, { recursive: true, force: true });
  }
});

test("local discovery names the socket after the uid's account, whatever $USER says", () => {
  const root = resolve(import.meta.dir, "../../tmp/local-discovery");
  mkdirSync(root, { recursive: true });
  const system = mkdtempSync(join(root, "account-"));
  const account = Bun.spawnSync(["id", "-nu"]).stdout.toString().trim();
  const own = join(system, `user-${account}.sock`);
  const listener = Bun.listen({ unix: own, socket: { data() {} } });
  const decoy = Bun.listen({ unix: join(system, "user-someone-else.sock"), socket: { data() {} } });
  // Bun reads $USER once, at startup: each environment needs its own process.
  const discovered = (env: Record<string, string>) => Bun.spawnSync([process.execPath, "-e",
    `import { localAddress } from ${JSON.stringify(join(import.meta.dir, "local.ts"))}; console.log(localAddress({}, ${JSON.stringify(system)}))`],
    { env: { PATH: process.env.PATH!, ...env } }).stdout.toString().trim();
  try {
    // A person's socket is theirs by uid; an environment cannot rename them.
    expect(discovered({ USER: "someone-else", LOGNAME: "someone-else" })).toBe(own);
    expect(discovered({})).toBe(own);
  } finally {
    listener.stop(true); decoy.stop(true);
    rmSync(system, { recursive: true, force: true });
  }
});

test("connection errors identify the bus endpoint without disclosing the credential", async () => {
  const path = resolve(import.meta.dir, "../../tmp/nonexistent-bus/socket");
  try {
    await new Bus({ AGENT_BUS_ADDR: path, AGENT_BUS_TOKEN: "private-token" }).status();
    throw new Error("unexpected connection");
  } catch (e) {
    expect(String(e)).toContain(`GET /identity: AGENT_BUS_ADDR=${path} (from the environment) not found; unset it to search: `);
    expect(String(e)).not.toContain("private-token");
  }
});

test("a channel registered under the enclosing repository counts for a directory inside it", () => {
  const config = { projects: { "/rd": { mcpServers: { "agent-bus": {} } } } };
  expect(channelRegistered(config, "/rd/tmp", "/rd")).toBe(true); // Claude keyed it by the git root
  expect(channelRegistered(config, "/rd", undefined)).toBe(true);
  expect(channelRegistered(config, "/elsewhere/tmp", "/elsewhere")).toBe(false);
  expect(channelRegistered({ projects: { "/rd": { mcpServers: {} } } }, "/rd/tmp", "/rd")).toBe(false);
});

test("the git root of a directory inside a repository is the repository", () => {
  const here = resolve(import.meta.dir);
  expect(gitRoot(here)).toBe(resolve(import.meta.dir, "../.."));
  expect(gitRoot("/")).toBeUndefined();
});

test("runtime identity labels name the actual launcher",()=>{
 expect(runtimeTags("claude")).toEqual(["ai-cli", "claude"]);
 expect(runtimeTags("codex")).toEqual(["ai-cli", "codex"]);
 expect(runtimeTags("opencode")).toEqual(["ai-cli", "opencode"]);
 expect(runtimeTags("opencode1")).toEqual([]);
 expect(runtimeTags(undefined)).toEqual([]);
});

// The face finds the daemon as the Go CLI does, and with nothing listening it
// names the installed path: never a guess in /tmp, which anyone may plant a
// socket in to be handed the token.
test("the face's socket discovery falls back to the installed path, never /tmp", () => {
  const root = resolve(import.meta.dir, "../../tmp/face-discovery");
  mkdirSync(root, { recursive: true });
  const dir = mkdtempSync(join(root, "run-"));
  const login = join(dir, "login"), system = join(dir, "system");
  mkdirSync(login); mkdirSync(system);
  const listener = Bun.listen({ unix: join(system, "user-me.sock"), socket: { data() {} } });
  try {
    expect(clientSocket([login, system])).toBe(join(system, "bus.sock"));
    expect(clientSocket([login, system], "me")).toBe(join(system, "user-me.sock"));
    expect(clientSocket([login, system], "you")).toBe(join(system, "user-you.sock"));
    expect(clientSocket([login, SYSTEM_RUNTIME_DIR])).toBe(SYSTEM_RUNTIME_DIR + "/bus.sock");
    expect(SYSTEM_RUNTIME_DIR).toBe("/run/agent-bus");
    expect(defaultSocket({ AGENT_BUS_TOKEN: "t" })).toBe("/run/agent-bus/bus.sock");
    expect(defaultSocket({ AGENT_BUS_TOKEN: "t", XDG_RUNTIME_DIR: login })).toBe("/run/agent-bus/bus.sock");
  } finally {
    listener.stop(true);
    rmSync(dir, { recursive: true, force: true });
  }
});

// New sessions must leave existing records untouched, even when dormant.
// Observe unregister attempts independently of daemon-side refusals.
import { claimIdentity } from "./identity.ts";
import { Bindings, hash } from "./sessions.ts";
import { markLauncher, nameLock, offerLock, takeOverName } from "./take-over.ts";

for (const scenario of [
  { name: "fresh registration", at: -1000, readers: 0 },
  { name: "recent use of an old registration", at: -120000, last_used: -1000, readers: 0 },
  { name: "active reader of an old registration", at: -120000, readers: 1 },
  { name: "dormant registration older than sixty seconds", at: -120000, readers: 0 },
  { name: "old registration and old use", at: -120000, last_used: -90000, readers: 0 },
  { name: "unknown registration time", at: NaN, readers: 0 },
  { name: "unknown last-use time", at: -120000, last_used: NaN, readers: 0 },
  { name: "unknown reader count", at: -120000, readers: undefined },
]) test(`new launcher preserves ${scenario.name}`, async () => {
  const root = resolve(import.meta.dir, "../../tmp/identity-check");
  mkdirSync(root, { recursive: true });
  const dir = mkdtempSync(join(root, "run-"));
  const bindings = new Bindings(dir, "claude");
  const base = "#claude/claim@fixture";
  const timestamp = (offset: number) => Number.isNaN(offset) ? "invalid" : new Date(Date.now() + offset).toISOString();
  let records: any[] = [{ name: base, kind: "agent", descr: "Claim", at: timestamp(scenario.at),
    readers: scenario.readers, ...(scenario.last_used === undefined ? {} : { last_used: timestamp(scenario.last_used) }) }];
  const removed: string[] = [];
  const owner = {
    ls: async () => structuredClone(records),
    unregister: async (name: string) => { removed.push(name); records = records.filter(r => r.name !== name); },
    register: async (record: any) => { expect(records.some(r => r.name === record.name)).toBe(false); records.push(record); },
  } as unknown as Bus;
  try {
    const claimed = await claimIdentity(owner, bindings, base, "Claim");
    expect(removed).toEqual([]);
    expect(claimed.name).toBe("#claude/claim.2@fixture");
    expect(claimed.label).toBe("Claim #2");
  } finally { bindings.close(); rmSync(dir, { recursive: true, force: true }); }
});

for (const scenario of [
  { name: "one second after last use", age: 1000, crash: false },
  { name: "after a crash with no reader", age: 1000, crash: true },
  { name: "after an hour idle", age: 3600000, crash: false },
]) test(`saved launcher names resume exactly ${scenario.name}`, async () => {
  const root = resolve(import.meta.dir, "../../tmp/identity-check");
  mkdirSync(root, { recursive: true });
  const dir = mkdtempSync(join(root, "resume-"));
  const base = "#claude/resume@fixture";
  let records: any[] = [];
  const removed: string[] = [];
  const owner = {
    ls: async () => structuredClone(records),
    unregister: async (name: string) => { removed.push(name); records = records.filter(r => r.name !== name); },
    register: async (record: any, onlyNew: boolean) => {
      if (onlyNew) expect(records.some(r => r.name === record.name)).toBe(false);
      records = [...records.filter(r => r.name !== record.name), record];
    },
  } as unknown as Bus;
  try {
    // Two sessions in one directory reserve distinct names, then both restart.
    for (const id of ["first", "second"]) {
      const bindings = new Bindings(dir, "claude");
      const claimed = await claimIdentity(owner, bindings, base, "Resume");
      expect(claimed.name).toBe(id === "first" ? base : "#claude/resume.2@fixture");
      bindings.save(id, claimed.name, base);
      bindings.close();
    }
    for (const record of records) Object.assign(record, {
      at: new Date(Date.now() - scenario.age).toISOString(),
      last_used: new Date(Date.now() - scenario.age).toISOString(), readers: 0,
    });
    for (const id of ["first", "second"]) {
      const expected = id === "first" ? base : "#claude/resume.2@fixture";
      if (scenario.crash) {
        // A dead child leaves the same on-disk bus lock as an abrupt exit.
        const child = Bun.spawnSync([process.execPath, "-e",
          `import { Bindings, hash } from ${JSON.stringify(join(import.meta.dir, "sessions.ts"))};
           const b = new Bindings(${JSON.stringify(dir)}, "claude");
           if (!b.lock(${JSON.stringify(`bus:${expected}`)})) process.exit(1);`]);
        expect(child.exitCode).toBe(0);
      }
      const restarted = new Bindings(dir, "claude");
      try {
        const saved = restarted.saved({ id });
        expect(saved?.name).toBe(expected);
        const claimed = await claimIdentity(owner, restarted, base, "Resume", saved?.name, saved?.name);
        expect(claimed.name).toBe(expected);
      } finally { restarted.close(); }
    }
    expect(removed).toEqual([]);
    expect(records.map(r => r.name).sort()).toEqual([base, "#claude/resume.2@fixture"].sort());
  } finally { rmSync(dir, { recursive: true, force: true }); }
});

for (const collision of ["listed", "conditional"]) test(`a ${collision} collision does not lock a dormant session out of resuming`, async () => {
  const root = resolve(import.meta.dir, "../../tmp/identity-check");
  mkdirSync(root, { recursive: true });
  const dir = mkdtempSync(join(root, "neighbor-"));
  const base = "#claude/neighbor@fixture";
  const original = new Bindings(dir, "claude");
  original.save("original", base, base); original.close();
  const newcomer = new Bindings(dir, "claude"), resumed = new Bindings(dir, "claude");
  const dormant = { name: base, descr: "Neighbor", readers: 0 };
  let records: any[] = collision === "listed" ? [dormant] : [];
  let raced = false;
  const owner = {
    ls: async () => {
      if (collision === "listed") expect(newcomer.holds(`bus:${base}`)).toBe(false);
      return structuredClone(records);
    },
    unregister: async () => { throw new Error("must not reclaim a reservation"); },
    register: async (record: any, onlyNew: boolean) => {
      if (collision === "conditional" && !raced && onlyNew && record.name === base) {
        raced = true; records.push(dormant);
        throw new BusError(412, "another state directory registered first");
      }
      records = [...records.filter(r => r.name !== record.name), record];
    },
  } as unknown as Bus;
  try {
    expect((await claimIdentity(owner, newcomer, base, "Neighbor")).name).toBe("#claude/neighbor.2@fixture");
    const saved = resumed.saved({ id: "original" });
    const restored = await claimIdentity(owner, resumed, base, "Neighbor", saved?.name, saved?.name);
    expect(restored.name).toBe(base);
    expect(restored.label).toBe("Neighbor");
    expect(records.map(r => r.name).sort()).toEqual([base, "#claude/neighbor.2@fixture"].sort());
  } finally { newcomer.close(); resumed.close(); rmSync(dir, { recursive: true, force: true }); }
});

for (const reservation of ["saved", "explicit"]) test(`${reservation} reservation refuses an existing reader without changing its record`, async () => {
  const root = resolve(import.meta.dir, "../../tmp/identity-check");
  mkdirSync(root, { recursive: true });
  const dir = mkdtempSync(join(root, "live-"));
  const bindings = new Bindings(dir, "claude");
  const name = "#claude/pinned@fixture";
  const record = { name, descr: "live owner's label", readers: 1 };
  const writes: any[] = [];
  const owner = { ls: async () => [structuredClone(record)], register: async (r: any) => { writes.push(r); } } as unknown as Bus;
  try {
    await expect(claimIdentity(owner, bindings, name, "replacement", name, name)).rejects.toThrow(`${name} is already live`);
    expect(writes).toEqual([]);
  } finally { bindings.close(); rmSync(dir, { recursive: true, force: true }); }
});

test("an explicit bus name resumes its own session, never refuses another name's newer one", () => {
  const root = resolve(import.meta.dir, "../../tmp/identity-check");
  mkdirSync(root, { recursive: true });
  const dir = mkdtempSync(join(root, "run-"));
  // Two windows of one account share a directory: the newest session is the other window's.
  const sessions = [{ id: "other-newest" }, { id: "plain" }, { id: "mine" }, { id: "older" }];
  const setup = new Bindings(dir, "claude");
  setup.save("other-newest", "#ab-w1a", "#ab-w1a");
  setup.save("mine", "#ab-qa1", "#ab-qa1");
  setup.save("older", "#ab-qa1", "#ab-qa1");
  setup.close();
  const launch = (list: typeof sessions, explicit?: string) => {
    const b = new Bindings(dir, "claude");
    try {
      const session = b.select(b.candidates(list, explicit));
      return { id: session.id, saved: b.saved(session, explicit)?.name };
    } finally { b.close(); }
  };
  try {
    expect(launch(sessions, "#ab-qa1")).toEqual({ id: "mine", saved: "#ab-qa1" });
    const fresh = launch(sessions, "#ab-new");
    expect(sessions.map(s => s.id)).not.toContain(fresh.id);
    expect(fresh.saved).toBeUndefined();
    expect(launch([{ id: "plain" }, ...sessions], "#ab-new")).toEqual({ id: "plain", saved: undefined });
    expect(launch(sessions)).toEqual({ id: "other-newest", saved: "#ab-w1a" });
  } finally { rmSync(dir, { recursive: true, force: true }); }
});

test("a binding reader spanning publication sees one complete saved identity", async () => {
  const { openSync, readSync, closeSync, readFileSync, statSync } = await import("node:fs");
  const root = resolve(import.meta.dir, "../../tmp/binding-publication");
  mkdirSync(root, { recursive: true });
  const dir = mkdtempSync(join(root, "run-")), bindings = new Bindings(dir, "claude");
  const id = "saved-session", oldName = "#claude/old-name@fixture", newName = "#claude/new-name@fixture";
  try {
    bindings.save(id, oldName, oldName);
    const old = readFileSync(bindings.file(id));
    const fd = openSync(bindings.file(id), "r"), observed = Buffer.alloc(old.length);
    try {
      // Pause a reader halfway through the old name, publish, then continue on
      // the same descriptor. Direct truncation makes it read a hybrid binding.
      const split = old.indexOf("old-name") + 3;
      expect(readSync(fd, observed, 0, split, null)).toBe(split);
      bindings.save(id, newName, newName);
      expect(readSync(fd, observed, split, old.length - split, null)).toBe(old.length - split);
      expect(observed.toString()).toBe(old.toString());
      expect(bindings.saved({ id })?.name).toBe(newName);
      expect(statSync(bindings.file(id)).mode & 0o777).toBe(0o600);
    } finally { closeSync(fd); }
  } finally { bindings.close(); rmSync(dir, { recursive: true, force: true }); }
});


// Isolate filesystem interleaving hooks from other tests and module caches.
function probe(body: string) {
  const root = resolve(import.meta.dir, "../../tmp/lock-tests");
  mkdirSync(root, { recursive: true });
  const dir = mkdtempSync(join(root, "run-"));
  try {
    const child = Bun.spawnSync([process.execPath, "-e", `
      import { mock, expect } from "bun:test";
      import real from "node:fs";
      import { join } from "node:path";
      const fs = { ...real };
      let afterMkdir = () => {}, beforeWrite = () => {}, afterRead = () => {}, afterRename = () => {}, beforeUnlink = () => {};
      mock.module("node:fs", () => ({ ...fs,
        mkdirSync(...args) { const value = fs.mkdirSync(...args); afterMkdir(String(args[0])); return value; },
        writeFileSync(...args) { beforeWrite(String(args[0])); return fs.writeFileSync(...args); },
        readFileSync(...args) { const value = fs.readFileSync(...args); afterRead(String(args[0])); return value; },
        renameSync(...args) { const value = fs.renameSync(...args); afterRename(String(args[1])); return value; },
        unlinkSync(...args) { beforeUnlink(String(args[0])); return fs.unlinkSync(...args); },
      }));
      const { Bindings, hash } = await import(${JSON.stringify(join(import.meta.dir, "sessions.ts"))});
      const dir = ${JSON.stringify(dir)};
      const a = new Bindings(dir, "codex"), b = new Bindings(dir, "codex");
      const path = join(dir, hash("claim") + ".lock");
      try { ${body} } finally { a.close(); b.close(); }
    `]);
    expect(child.stderr.toString()).toBe("");
    expect(child.exitCode).toBe(0);
  } finally { rmSync(dir, { recursive: true, force: true }); }
}

test("preparing a lock never exposes a PID-less reservation to a competing claimant", () => probe(`
  let injected = false, exposed = false;
  const compete = () => {
    if (injected) return;
    injected = true;
    exposed = fs.existsSync(path);
    // B claims and closes A's incomplete lock before A publishes its PID.
    expect(b.lock("claim")).toBe(true);
    b.close();
  };
  afterMkdir = p => { if (p === path) compete(); };
  beforeWrite = p => { if (p.includes(".lock") && p.includes("/pid")) compete(); };
  let won = false, failure;
  try { won = a.lock("claim"); } catch (e) { failure = e; }
  expect(injected).toBe(true);
  expect(failure).toBeUndefined();
  expect(exposed).toBe(false);
  expect(won).toBe(true);
  expect(b.lock("claim")).toBe(false);
`));

test("a stale claimant cannot remove a replacement live lock", () => probe(`
  const dead = Bun.spawnSync([process.execPath, "-e", "console.log(process.pid)"]);
  expect(dead.exitCode).toBe(0);
  fs.mkdirSync(path);
  fs.writeFileSync(join(path, "pid.00000000-0000-0000-0000-000000000000"), dead.stdout.toString().trim());
  let injected = false, secondWon = false;
  afterRead = p => {
    if (!injected && p === join(path, "pid.00000000-0000-0000-0000-000000000000")) {
      injected = true;
      secondWon = b.lock("claim");
    }
  };
  expect(a.lock("claim")).toBe(false);
  expect(injected).toBe(true);
  expect(secondWon).toBe(true);
  const c = new Bindings(dir, "codex");
  try { expect(c.lock("claim")).toBe(false); } finally { c.close(); }
`));

// Passing a held lock on (J254). "a" is the old launcher and "b" the one that takes over; "c" is any third one.
const passing = `
  const c = new Bindings(dir, "codex"), offer = join(dir, hash("offer") + ".lock"), files = p => { try { return fs.readdirSync(p); } catch { return undefined; } };
  const dead = () => { const d = Bun.spawnSync([process.execPath, "-e", "console.log(process.pid)"]); return d.stdout.toString().trim(); };
  expect(a.lock("claim")).toBe(true);
  expect(b.lock("offer")).toBe(true);
  const old = files(path)[0], next = files(offer)[0];
`;

test("a passed lock is never free and ends with its new owner alone", () => probe(`${passing}
  let looks = 0;
  const third = () => { looks++; expect(files(path).length).toBeGreaterThan(0); expect(c.lock("claim")).toBe(false); };
  afterRename = p => { if (p.startsWith(path + "/")) third(); };
  expect(a.pass("claim", "offer")).toBe(process.pid);
  expect(looks).toBe(1);
  third();
  expect(b.settle("claim", "offer")).toBe(true);
  expect(files(path)).toEqual([next]);
  expect(files(offer)).toBeUndefined();
  third();
  // Every end of the old launcher leaves it alone.
  a.unlock("claim"); a.close();
  expect(a.holds("claim")).toBe(false);
  expect(files(path)).toEqual([next]);
  b.close();
  expect(c.lock("claim")).toBe(true);
  c.close();
`));

test("a claimant that read the old owner cannot remove the new one when the old launcher then dies", () => probe(`${passing}
  // The old launcher's pid is a dead one from here on: the third sees it dead whenever it asks.
  fs.writeFileSync(join(path, old), dead());
  let passed = false;
  beforeUnlink = p => {
    if (passed || p !== join(path, old)) return;
    passed = true;
    fs.renameSync(join(offer, next), join(path, next)); // passed on, and the old launcher died before removing its own
  };
  expect(c.lock("claim")).toBe(false);
  expect(passed).toBe(true);
  expect(files(path)).toEqual([next]);
  expect(b.settle("claim", "offer")).toBe(true);
  expect(c.lock("claim")).toBe(false);
`));

test("a launcher that stopped waiting never gets the lock, however late the old one passes it on", () => probe(`${passing}
  expect(b.settle("claim", "offer")).toBe(false);
  expect(a.pass("claim", "offer")).toBeUndefined();
  expect(files(path)).toEqual([old]);
  expect(a.holds("claim")).toBe(true);
  // Withdrawn in the instant between the old launcher's look and its move.
  expect(b.lock("offer")).toBe(true);
  const again = files(offer)[0];
  let withdrawn = false;
  afterRead = p => { if (!withdrawn && p === join(offer, again)) { withdrawn = true; expect(b.settle("claim", "offer")).toBe(false); } };
  expect(a.pass("claim", "offer")).toBeUndefined();
  expect(withdrawn).toBe(true);
  expect(files(path)).toEqual([old]);
  // A launcher that died while it waited is not given the name either.
  afterRead = () => {};
  expect(b.lock("offer")).toBe(true);
  fs.writeFileSync(join(offer, files(offer)[0]), dead());
  expect(a.pass("claim", "offer")).toBeUndefined();
  expect(files(path)).toEqual([old]);
`));

test("a lock passed on by a launcher that died in the middle is the new one's, and free again when both died", () => probe(`${passing}
  fs.renameSync(join(offer, next), join(path, next));
  // Whichever of the two a claimant sees first, one live owner keeps the lock.
  fs.writeFileSync(join(path, next), dead());
  expect(c.lock("claim")).toBe(false);
  fs.writeFileSync(join(path, next), String(process.pid));
  fs.writeFileSync(join(path, old), dead());
  expect(c.lock("claim")).toBe(false);
  expect(b.settle("claim", "offer")).toBe(true);
  expect(files(path)).toEqual([next]);
  fs.writeFileSync(join(path, old), dead());
  fs.writeFileSync(join(path, next), dead());
  expect(c.lock("claim")).toBe(true);
  b.close(); // it lost the lock while it was away, and leaves the new owner's alone
  expect(files(path).length).toBe(1);
  const d = new Bindings(dir, "codex");
  expect(d.lock("claim")).toBe(false);
  c.close();
`));

test("concurrent lock claimants have exactly one winner and all exit cleanly", async () => {
  const root = resolve(import.meta.dir, "../../tmp/lock-tests");
  mkdirSync(root, { recursive: true });
  for (const stale of [false, true]) {
    const dir = mkdtempSync(join(root, "parallel-"));
    const module = JSON.stringify(join(import.meta.dir, "sessions.ts"));
    const script = `
      import { existsSync, renameSync, writeFileSync } from "node:fs";
      import { join } from "node:path";
      import { Bindings, hash } from ${module};
      const dir = ${JSON.stringify(dir)}, id = process.argv[1];
      const b = new Bindings(dir, "codex");
      writeFileSync(join(dir, id + ".ready"), "");
      while (!existsSync(join(dir, "go"))) await Bun.sleep(1);
      const won = b.lock("claim");
      // Written whole, then renamed into place: a reader that sees the file sees its answer,
      // not the empty file a create-then-write leaves for an instant.
      writeFileSync(join(dir, id + ".result.tmp"), String(won));
      renameSync(join(dir, id + ".result.tmp"), join(dir, id + ".result"));
      while (!existsSync(join(dir, "release"))) await Bun.sleep(1);
      b.close();
    `;
    if (stale) {
      const dead = Bun.spawnSync([process.execPath, "-e",
        `import { Bindings, hash } from ${module}; const b = new Bindings(${JSON.stringify(dir)}, "codex"); if (!b.lock("claim")) process.exit(1);`]);
      expect(dead.exitCode).toBe(0);
    }
    const children = Array.from({ length: 12 }, (_, i) => Bun.spawn([process.execPath, "-e", script, String(i)], { stdout: "ignore", stderr: "pipe" }));
    const errors = children.map(c => new Response(c.stderr).text());
    const fs = await import("node:fs");
    const until = async (suffix: string) => {
      const deadline = performance.now() + 10000;
      while (performance.now() < deadline && !children.every((_, i) => fs.existsSync(join(dir, i + suffix)))) await Bun.sleep(5);
      return children.every((_, i) => fs.existsSync(join(dir, i + suffix)));
    };
    try {
      expect(await until(".ready")).toBe(true);
      fs.writeFileSync(join(dir, "go"), "");
      expect(await until(".result")).toBe(true);
      const results = children.map((_, i) => fs.readFileSync(join(dir, i + ".result"), "utf8"));
      // On failure the received value is the results themselves: what each claimant wrote.
      expect(results.filter(r => r === "true").length || results).toBe(1);
      fs.writeFileSync(join(dir, "release"), "");
      expect(await Promise.all(children.map(c => c.exited))).toEqual(children.map(() => 0));
      expect(await Promise.all(errors)).toEqual(children.map(() => ""));
    } finally {
      for (const c of children) if (c.exitCode === null) c.kill();
      await Promise.all(children.map(c => c.exited));
      rmSync(dir, { recursive: true, force: true });
    }
  }
}, 30000);

test("session purpose is explicit and does not change a saved identity", async () => {
  const { descriptionOption } = await import("./description.ts");
  expect(descriptionOption(["resume", "--descr", "Review billing"]).description).toBe("Review billing");
  expect(descriptionOption(["resume"]).description).toBeUndefined();
  expect(descriptionOption(["--descr=Review billing", "resume"]).args).toEqual(["resume"]);
  expect(() => descriptionOption(["--descr"])).toThrow();
  const name = "#codex/billing@t";
  let record: any = { name, kind: "agent", descr: "codex(/work/billing)", allow: ["@owner"], tags: ["codex", "personal"], readers: 0 };
  const owner: any = { ls: async () => [record], register: async (next: any) => { record = { ...record, ...next }; } };
  const bindings: any = { lock: () => true, holds: () => false, unlock: () => {} };
  const before = { ...record };
  const claimed = await claimIdentity(owner, bindings, name, "Billing", name, name, "codex", undefined, "");
  expect(claimed.name).toBe(name);
  expect(record).toEqual({ ...before, descr: "", tags:["ai-cli","codex","personal"] });
  await claimIdentity(owner, bindings, name, "Billing", name, name, "codex", undefined, "Review billing");
  expect(record).toEqual({ ...before, descr: "Review billing", tags:["ai-cli","codex","personal"] });
  await claimIdentity(owner, bindings, name, "Billing", name, name, "codex");
  expect(record.descr).toBe("Review billing");
});

test("session tags are set explicitly, preserved on resume and inherited on rename", async () => {
  for (const runtime of ["claude", "codex", "opencode"]) {
    const name = `#${runtime}/tags@t`, next = `#${runtime}/renamed@t`;
    const records: any[] = [];
    const owner: any = {ls: async () => records, register: async (record: any) => {
      const old = records.find(r => r.name === record.name);
      if (old) Object.assign(old, {...record, tags: [...new Set([...(old.tags ?? []), ...record.tags])].sort()}); else records.push({...record});
    }, post: async (path: string, change: any) => { expect(path).toBe("/manage"); Object.assign(records.find(r => r.name === change.name), change); }};
    const bindings: any = {lock: () => true, holds: () => false, unlock: () => {}};
    const automatic = runtime;
    await claimIdentity(owner, bindings, name, "Tags", undefined, undefined, runtime, undefined, undefined, ["review", "billing"]);
    expect(records[0].tags).toEqual(["ai-cli", "billing", automatic, "personal", "review"].sort());
    records[0].tags.push("web-edit");
    await claimIdentity(owner, bindings, name, "Tags", name, name, runtime);
    expect(records[0].tags).toContain("web-edit");
    await claimIdentity(owner, bindings, next, "Tags", name, undefined, runtime);
    expect(records[1].tags).toEqual(records[0].tags);
    await claimIdentity(owner, bindings, name, "Tags", name, name, runtime, undefined, undefined, []);
    expect(records[0].tags).toEqual(["ai-cli", automatic, "personal"].sort());
  }
});

test("all launcher entrypoints refuse bad tags by name and advertise grouping", async () => {
  for (const runtime of ["claude", "codex", "opencode"]) {
    const bad = Bun.spawn(launcherCommand(runtime, "--tag", "bad tag", "--help"), {env: noBus(), stdout: "pipe", stderr: "pipe"});
    expect(await bad.exited).toBe(1);
    expect(await new Response(bad.stderr).text()).toContain('invalid tag "bad tag"');
    const good = Bun.spawn(launcherCommand(runtime, "--tag", "review,billing", "--help"), {env: noBus(), stdout: "pipe", stderr: "pipe"});
    expect(await good.exited).toBe(0);
    expect(await new Response(good.stdout).text()).toContain("--tag");
  }
});

test("launcher tags use the protocol vectors and repeatable comma options", async () => {
  const { normalizeTags } = await import("../mcp/tags.ts");
  const { tagOption } = await import("./tags.ts");
  const vectors = await Bun.file(resolve(import.meta.dir, "../internal/protocol/testdata/tags.json")).json();
  for (const vector of vectors) {if(vector.invalid) expect(()=>normalizeTags(vector.input)).toThrow(); else expect(normalizeTags(vector.input)).toEqual(vector.expected);}
  expect(tagOption(["resume", "--tag", "BUILD-Notes,review", "--tag=v2", "--tag", "review"]).tags).toEqual(["build-notes", "review", "v2"]);
  expect(tagOption(["resume"]).tags).toBeUndefined();
  expect(tagOption(["--tag", ""]).tags).toEqual([]);
  expect(tagOption(["--tag=review", "--", "--tag", "runtime"]).args).toEqual(["--", "--tag", "runtime"]);
  for (const args of [["--tag"], ["--tag", "--help"], ["--tag", "no-tags"], ["--tag", "", "--tag=review"]]) expect(() => tagOption(args)).toThrow();
  for (const value of ["review,,billing", "review,", ",review", "review, ,billing"])
    expect(() => tagOption([`--tag=${value}`])).toThrow("--tag wants a tag; an empty one would drop the filter");
});

test("Claude channel plugin loads the launcher-selected face and inherits its session environment", async () => {
  const dir = resolve(import.meta.dir, "../../tmp/plugin-entry");
  mkdirSync(dir, {recursive: true});
  const scratch = mkdtempSync(join(dir, "run-"));
  try {
    const entry = join(scratch, "face.ts"), marker = join(scratch, "loaded.json");
    writeFileSync(entry, 'await Bun.write(process.env.TEST_MARKER!, JSON.stringify({name:process.env.AGENT_BUS_NAME,addr:process.env.AGENT_BUS_ADDR,runtime:process.env.AGENT_BUS_RUNTIME}));');
    const root = resolve(import.meta.dir, "../plugin");
    const manifest = await Bun.file(join(root, ".claude-plugin/plugin.json")).json();
    const server = manifest.mcpServers["agent-bus"];
    const env = Object.fromEntries(Object.entries(process.env).filter(([key]) => !key.startsWith("AGENT_BUS_")));
    const proc = Bun.spawn([server.command, ...server.args.map((arg: string) => arg.replaceAll("${CLAUDE_PLUGIN_ROOT}", root))], {
      env: {...env, ...server.env, AGENT_BUS_MCP_ENTRY: entry, AGENT_BUS_NAME:"#fixture@host",AGENT_BUS_ADDR:"/private/socket",AGENT_BUS_RUNTIME:"claude",TEST_MARKER:marker}, stdout:"pipe",stderr:"pipe",
    });
    expect(await proc.exited).toBe(0);
    expect(await Bun.file(marker).exists()).toBe(true);
    expect(await Bun.file(marker).json()).toEqual({name:"#fixture@host",addr:"/private/socket",runtime:"claude"});
    expect(manifest.name).toBe("agent-bus");
    expect(manifest.channels).toEqual([{server:"agent-bus"}]);
  } finally {rmSync(scratch,{recursive:true,force:true});}
});

test("NO BUS names the program that the plugin's start line could not run", async () => {
  const dir = resolve(import.meta.dir, "../../tmp/plugin-entry");
  mkdirSync(dir, {recursive: true});
  const scratch = mkdtempSync(join(dir, "missing-"));
  try {
    const has = (name: string, mode: number) => { mkdirSync(join(scratch, name)); writeFileSync(join(scratch, name, name), "#!/bin/sh\n", {mode}); return join(scratch, name); };
    for (const [compiled, face, program] of [[false, undefined, "bun"], [true, undefined, "agent-bus-mcp"], [false, "light", "agent-bus"], [true, "light", "agent-bus"]] as const) {
      const others = ["bun", "agent-bus-mcp", "agent-bus"].filter(name => name !== program);
      const told = ` (there is no ${program} on PATH that can run)`;
      const path = (which: string[]) => which.map(name => join(scratch, name)).join(":");
      for (const name of [...others, program]) rmSync(join(scratch, name), {recursive: true, force: true});
      others.forEach(name => has(name, 0o700));
      expect(missingFace(compiled, face, path(others))).toBe(told);
      has(program, 0o600);
      expect(missingFace(compiled, face, path([...others, program]))).toBe(told);
      chmodSync(join(scratch, program, program), 0o700);
      expect(missingFace(compiled, face, path([...others, program]))).toBe("");
    }
    expect(missingFace(false, undefined, undefined)).toContain("bun");
  } finally {rmSync(scratch,{recursive:true,force:true});}
});

test("the plugin's start line becomes today's client itself, or the light one when the launcher marked it", async () => {
  const dir = resolve(import.meta.dir, "../../tmp/plugin-entry");
  mkdirSync(dir, {recursive: true});
  const scratch = mkdtempSync(join(dir, "line-"));
  try {
    // Each stand-in tells which program it is, as which process, and with how many arguments.
    for (const name of ["bun", "agent-bus", "agent-bus-mcp"]) writeFileSync(join(scratch, name), '#!/bin/sh\necho "${0##*/} $$ $#: $*"\n', {mode: 0o700});
    const server = (await Bun.file(resolve(import.meta.dir, "../plugin/.claude-plugin/plugin.json")).json()).mcpServers["agent-bus"];
    const args = server.args.map((arg: string) => arg.replaceAll("${CLAUDE_PLUGIN_ROOT}", "/a plugin"));
    const shells = [[server.command], ["bash", "--posix"], ["dash"], ["busybox", "sh"]].filter(s => Bun.which(s[0]!));
    const usual = "bun PID 1: /a plugin/channel.ts\n";
    for (const shell of shells) for (const [face, want] of [[undefined, usual], ["", usual], ["light", "agent-bus PID 1: connector\n"], ["LIGHT", usual], ["light ", usual], ["x = x -o light", usual], ["$(echo light)", usual]] as const) {
      const proc = Bun.spawn([Bun.which(shell[0]!)!, ...shell.slice(1), ...args], {env: {PATH: `${scratch}:/usr/bin:/bin`, ...(face === undefined ? {} : {AGENT_BUS_FACE: face})}, stdout: "pipe", stderr: "pipe"});
      const said = await new Response(proc.stdout).text();
      // Its own process id: no shell is left between Claude and the client.
      expect([shell[0], face, said.replace(` ${proc.pid} `, " PID ")]).toEqual([shell[0], face, want]);
      expect(await new Response(proc.stderr).text()).toBe("");
    }
    // agent-bus went away after the launcher's check: the start fails and says why, and the launcher then reports NO BUS.
    rmSync(join(scratch, "agent-bus"));
    for (const shell of shells) {
      const proc = Bun.spawn([Bun.which(shell[0]!)!, ...shell.slice(1), ...args], {env: {PATH: scratch, AGENT_BUS_FACE: "light"}, stdout: "pipe", stderr: "pipe"});
      expect([await new Response(proc.stdout).text(), await proc.exited]).toEqual(["", 127]);
      expect(await new Response(proc.stderr).text()).toContain("agent-bus: not found");
    }
  } finally {rmSync(scratch,{recursive:true,force:true});}
});

test("automatic runtime cwd descriptions refresh on resume and preserve a custom purpose", async () => {
 const records:any[]=[];
 const owner:any={ls:async()=>records,register:async(r:any)=>{const old=records.find(x=>x.name===r.name);if(old)Object.assign(old,r);else records.push(r)}};
 const bindings:any={lock:()=>true,holds:()=>false,unlock:()=>{}};
 for(const runtime of ["claude","codex","opencode"]){
  const kind=runtime,name=`#${runtime}/cwd@t`;
  await claimIdentity(owner,bindings,name,"Fixture",undefined,undefined,runtime,undefined,undefined,undefined,"/first/work");
  const record=records.find(r=>r.name===name);expect(record.descr).toBe(`${kind} /first/work`);
  await claimIdentity(owner,bindings,name,"Fixture",name,name,runtime,undefined,undefined,undefined,"/second/work");
  expect(record.descr).toBe(`${kind} /second/work`);
  record.descr="Owner purpose";
  await claimIdentity(owner,bindings,name,"Fixture",name,name,runtime,undefined,undefined,undefined,"/third/work");
  expect(record.descr).toBe("Owner purpose");
 }
});

// RD129: one live session per bus name, takeover, and a name of its own for a fork.
import { automaticBase, claimFork, forkBase } from "./identity.ts";
import { defaultNameIn } from "../mcp/bus.ts";
import { numberedName } from "./sessions.ts";
import { serveControl } from "./control.ts";
import { noBus } from "./bus-guard.ts";
import { launcherCommand } from "./launcher-under-test.ts";

test("numbering a name keeps a realm-less name whole", () => {
  expect(numberedName("#claude/ab", 2)).toBe("#claude/ab.2"); // it was "#claude/a.2b"
  expect(numberedName("#claude/ab@parf.us", 2)).toBe("#claude/ab.2@parf.us");
});

// The bus is never asked for its realm: an automatic name is bare (Plans/R1.2/short-names.md#shape).
const silentBus = { status: async () => { throw new Error("the bus was asked for its realm"); } } as any;

test("each launcher's automatic name is bare; only an explicit realm or name adds one", async () => {
  const env = { AGENT_BUS_RUNTIME: "ignored" } as NodeJS.ProcessEnv;
  for (const runtime of ["claude", "codex", "opencode", "agy"])
    expect(await automaticBase(silentBus, env, runtime, "/work/Billing")).toBe(`#${runtime}/work-billing`);
  // the whole 64 characters go to the session, none to a realm
  const long = await automaticBase(silentBus, env, "claude", "x".repeat(80));
  expect(long).toBe(`#claude/${"x".repeat(64 - "#claude/".length)}`);
  // an explicit AGENT_BUS_REALM is still the caller's own choice, normalized as before
  expect(await automaticBase(silentBus, { AGENT_BUS_REALM: "mine" }, "claude", "Billing")).toBe("#claude/billing@mine");
  expect(await automaticBase(silentBus, { AGENT_BUS_REALM: "Team_" }, "claude", "Billing")).toBe("#claude/billing@team");
  // a session the plugin started without a name derives the same bare one; a given name stays as given
  expect(new Bus({ AGENT_BUS_TOKEN: "t", AGENT_BUS_RUNTIME: "claude", AGENT_BUS_CWD: "/work/Billing" }).name).toBe("#claude/work-billing");
  expect(new Bus({ AGENT_BUS_TOKEN: "t", AGENT_BUS_NAME: "#claude/Mine@Parf.us" }).name).toBe("#claude/mine@parf.us");
});

test("a session bound under a realm resumes its exact name; a rename takes a bare one", async () => {
  const env = {} as NodeJS.ProcessEnv;
  const bound = (name: string, base?: string) => ({ name, base: base ?? name });
  expect(await automaticBase(silentBus, env, "claude", "Billing", bound("#claude/billing@old.test"))).toBe("#claude/billing@old.test");
  expect(await automaticBase(silentBus, env, "claude", "Billing", bound("#claude/billing.2@old.test", "#claude/billing@old.test"))).toBe("#claude/billing@old.test");
  // a long title was cut by the bound realm's length: that cut is the one that matches
  const long = "x".repeat(70);
  const old = defaultNameIn("a-much-longer-realm.example.test", { AGENT_BUS_RUNTIME: "claude", AGENT_BUS_CWD: long });
  expect(await automaticBase(silentBus, env, "claude", long, bound(old))).toBe(old);
  // a real rename (a different title) is a new name, and bare
  expect(await automaticBase(silentBus, env, "claude", "Invoices", bound("#claude/billing@old.test"))).toBe("#claude/invoices");
  expect(await automaticBase(silentBus, env, "claude", "Billing", bound("#claude/billing"))).toBe("#claude/billing");
});

test("a name rebuilt in a bound realm keeps that realm exactly, or refuses when it leaves no room", () => {
  const env = { AGENT_BUS_RUNTIME: "claude", AGENT_BUS_CWD: "Billing" };
  // slug() would trim these edges and name a different realm
  for (const realm of ["tenant.", "team_", "team-", "a..b"]) expect(defaultNameIn(realm, env)).toBe(`#claude/billing@${realm}`);
  expect(() => defaultNameIn("r".repeat(62), env)).toThrow("leaves no room");
  const fits = "r".repeat(64 - "#claude/x@".length);
  expect(defaultNameIn(fits, env)).toBe(`#claude/g@${fits}`);
});

test("a fork's base is its parent's with .job before the realm", () => {
  expect(forkBase("#claude/ab@parf.us")).toBe("#claude/ab.job@parf.us");
  expect(forkBase("#claude/ab")).toBe("#claude/ab.job");
  expect(forkBase(`#claude/${"x".repeat(80)}@parf.us`).length).toBeLessThanOrEqual(64);
});

test("an explicit takeover claims a live name that is otherwise refused", async () => {
  const root = resolve(import.meta.dir, "../../tmp/identity-check");
  mkdirSync(root, { recursive: true });
  const dir = mkdtempSync(join(root, "take-"));
  const bindings = new Bindings(dir, "claude");
  const name = "#claude/held@fixture";
  const writes: any[] = [];
  const owner = { ls: async () => [{ name, descr: "live", readers: 1 }], register: async (r: any) => { writes.push(r); } } as unknown as Bus;
  try {
    await expect(claimIdentity(owner, bindings, name, "again", name, name)).rejects.toThrow(`${name} is already live`);
    const claimed = await claimIdentity(owner, bindings, name, "again", name, name, undefined, undefined, undefined, undefined, undefined, true);
    expect(claimed.name).toBe(name);
    expect(writes).toHaveLength(1);
  } finally { bindings.close(); rmSync(dir, { recursive: true, force: true }); }
});

test("each fork of one session gets a name of its own, and a resumed fork gets its name back", async () => {
  const root = resolve(import.meta.dir, "../../tmp/identity-check");
  mkdirSync(root, { recursive: true });
  const dir = mkdtempSync(join(root, "fork-"));
  const bindings = new Bindings(dir, "claude");
  const parent = { id: "11111111-1111-1111-1111-111111111111" };
  const base = "#claude/parent@fixture";
  let records: any[] = [{ name: base, kind: "agent", descr: "parent", readers: 1 }];
  const owner = {
    ls: async () => structuredClone(records),
    register: async (record: any, onlyNew: boolean) => {
      if (onlyNew) expect(records.some(r => r.name === record.name)).toBe(false);
      records = [...records.filter(r => r.name !== record.name), record];
    },
  } as unknown as Bus;
  try {
    const one = await claimFork(owner, bindings, parent, base, "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa", "parent fork");
    const two = await claimFork(owner, bindings, parent, base, "bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb", "parent fork");
    expect(one.name).toBe("#claude/parent.job@fixture");
    expect(two.name).toBe("#claude/parent.job.2@fixture");
    expect([one.name, two.name]).not.toContain(base);
    // Resumed: the first fork's face is gone (no reader), and its name returns.
    records = records.map(r => ({ ...r, readers: r.name === base ? 1 : 0 }));
    const again = await claimFork(owner, bindings, parent, base, "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa", "parent fork");
    expect(again.name).toBe(one.name);
    // A live fork's name is never taken by a resume of another.
    records = records.map(r => ({ ...r, readers: r.name === one.name ? 1 : r.readers }));
    await expect(claimFork(owner, bindings, parent, base, "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa", "parent fork")).rejects.toThrow("already live");
  } finally { bindings.close(); rmSync(dir, { recursive: true, force: true }); }
});

test("the control endpoint's label capability needs the bearer token and reaches neither the rename, the binding nor the bus name", async () => {
  const bus = { name: "#claude/home@t", binding: "home" };
  const renamed: (string | undefined)[] = [], forked: string[] = [], labels: (string | undefined)[] = [];
  let label = "home";
  const control = serveControl(async t => { renamed.push(t); bus.name = "#claude/moved@t"; bus.binding = "moved"; return "renamed"; },
    async id => { forked.push(id); return "#claude/fork@t"; },
    text => { labels.push(text); if (text !== undefined) label = text; return { current: label, recommended: "home" }; });
  try {
    const at = (path: string, body: unknown, auth = true) => fetch(`${control.env.AGENT_BUS_CONTROL_ADDR}${path}`, {
      method: "POST", body: JSON.stringify(body),
      headers: auth ? { authorization: `Bearer ${control.env.AGENT_BUS_CONTROL_TOKEN}` } : {},
    });
    expect((await at("/label", { label: "W1B T-35" }, false)).status).toBe(401);
    expect(labels).toEqual([]);
    expect((await at("/label", { label: 7 })).status).toBe(400);
    expect(await (await at("/label", {})).json()).toEqual({ current: "home", recommended: "home" });
    const set = await at("/label", { label: "W1B T-35", name: "#claude/other@t" });
    expect(await set.json()).toEqual({ current: "W1B T-35", recommended: "home" });
    expect(labels).toEqual([undefined, "W1B T-35"]);
    expect(renamed).toEqual([]);
    expect(forked).toEqual([]);
    expect(bus).toEqual({ name: "#claude/home@t", binding: "home" });
  } finally { control.stop(); }
});

test("the control endpoint's fork capability takes a session id only, under the bearer token", async () => {
  const asked: string[] = [];
  const control = serveControl(async () => "renamed", async id => { asked.push(id); return "#claude/x.job@fixture"; });
  try {
    const at = (path: string, body: unknown, auth = true) => fetch(`${control.env.AGENT_BUS_CONTROL_ADDR}${path}`, {
      method: "POST", body: JSON.stringify(body),
      headers: auth ? { authorization: `Bearer ${control.env.AGENT_BUS_CONTROL_TOKEN}` } : {},
    });
    expect((await at("/fork", { id: "11111111-1111-1111-1111-111111111111" }, false)).status).toBe(401);
    expect((await at("/fork", { id: "not-a-session" })).status).toBe(400);
    expect((await at("/fork", { name: "#someone@else" })).status).toBe(400); // no address or principal is accepted
    const ok = await at("/fork", { id: "11111111-1111-1111-1111-111111111111" });
    expect(await ok.text()).toBe("#claude/x.job@fixture"); // the name, never a token
    expect(asked).toEqual(["11111111-1111-1111-1111-111111111111"]);
  } finally { control.stop(); }
});


test("bindings require an explicit base and leave obsolete state untouched", () => {
  const root = resolve(import.meta.dir, "../../tmp/binding-format");
  mkdirSync(root, {recursive: true});
  const dir = mkdtempSync(join(root, "case-"));
  const bindings = new Bindings(dir, "codex");
  try {
    writeFileSync(bindings.file("session"), JSON.stringify({name: "#codex.old@t"}));
    expect(() => bindings.saved({id: "session"})).toThrow("name and base are required");
    bindings.save("session", "#codex/current@t", "#codex/current@t");
    expect(bindings.saved({id: "session"})).toEqual({name: "#codex/current@t", base: "#codex/current@t"});
    const lock = join(dir, hash("fixed") + ".lock");
    mkdirSync(lock);
    writeFileSync(join(lock, "pid"), "999999999");
    expect(bindings.lock("fixed")).toBe(false);
  } finally { bindings.close(); rmSync(dir, {recursive: true, force: true}); }
});


test("non-object saved bindings refuse before a resumed identity can be claimed", () => {
  const root = resolve(import.meta.dir, "../../tmp/binding-format");
  mkdirSync(root, {recursive: true});
  const dir = mkdtempSync(join(root, "invalid-")), bindings = new Bindings(dir, "codex");
  try {
    for (const value of [null, false, 0, "", [], {name:"#codex/a@t"}, {name:"#codex/a@t",base:"#codex/a@t",old:true}]) {
      writeFileSync(bindings.file("s"), JSON.stringify(value));
      expect(() => bindings.saved({id:"s"})).toThrow("invalid session binding");
    }
  } finally {bindings.close();rmSync(dir,{recursive:true,force:true});}
});


test("launcher version accepts the canonical flag and refuses its retired alias", async () => {
  for (const runtime of ["claude", "codex", "opencode"]) {
    for (const args of [["--version"], ["-V"], ["-V", "--version"]]) {
      const proc = Bun.spawn(launcherCommand(runtime, ...args), { env: noBus(), stdout: "pipe", stderr: "pipe" });
      const out = new Response(proc.stdout).text(), err = new Response(proc.stderr).text();
      expect(await proc.exited).toBe(args[0] === "--version" ? 0 : 1);
      if (args[0] === "--version") expect(await out).toContain("build_info:");
      else { expect(await err).toContain("use --version"); expect(await out).toBe(""); }
    }
  }
});

test("launcher refuses the retired opencode1 runtime by name", async () => {
  // opencode1 was removed; the single runtime gate rejects it before anything
  // else runs, rather than silently falling through to another runtime.
  for (const args of [["--version"], ["--help"], []]) {
    const proc = Bun.spawn(launcherCommand("opencode1", ...args), { env: noBus(), stdout: "pipe", stderr: "pipe" });
    const out = new Response(proc.stdout).text(), err = new Response(proc.stderr).text();
    expect(await proc.exited).toBe(1);
    expect(await err).toContain("expected claude, codex, opencode, or agy");
    expect(await out).toBe("");
  }
});

// A Mac user install binds in ~/.local/state/agent-bus (docs/platforms/macos.md):
// discovery tries it after the system directory, or first for the user
// install's own programs, the order the Go CLI uses (src/internal/api/socket.go).
test("discovery orders a Mac user install's directory beside the system one", () => {
  const env = { HOME: "/Users/alice", XDG_RUNTIME_DIR: "/run/user/501" };
  expect(socketDirs(env, DARWIN_SYSTEM_RUNTIME_DIR, "darwin", false))
    .toEqual(["/run/user/501/agent-bus", DARWIN_SYSTEM_RUNTIME_DIR, "/Users/alice/.local/state/agent-bus"]);
  expect(socketDirs(env, DARWIN_SYSTEM_RUNTIME_DIR, "darwin", true))
    .toEqual(["/run/user/501/agent-bus", "/Users/alice/.local/state/agent-bus", DARWIN_SYSTEM_RUNTIME_DIR]);
  expect(socketDirs({ ...env, XDG_STATE_HOME: "/Users/alice/state" }, DARWIN_SYSTEM_RUNTIME_DIR, "darwin", true))
    .toEqual(["/run/user/501/agent-bus", "/Users/alice/state/agent-bus", DARWIN_SYSTEM_RUNTIME_DIR]);
  expect(socketDirs(env, SYSTEM_RUNTIME_DIR, "linux", true)).toEqual(["/run/user/501/agent-bus", SYSTEM_RUNTIME_DIR]);
});

test("an unreachable system directory does not hide the user install's socket, and a miss lists every path", () => {
  const base = mkdtempSync(join(tmpdir(), "ui-"));
  const system = join(base, "sys"), state = join(base, "state");
  mkdirSync(system, { mode: 0o700 });
  mkdirSync(join(state, "agent-bus"), { recursive: true, mode: 0o700 });
  const own = join(state, "agent-bus", "user-me.sock");
  const server = Bun.listen({ unix: own, socket: { data() {} } });
  chmodSync(system, 0);
  try {
    const dirs = socketDirs({ XDG_STATE_HOME: state }, system, "darwin", false);
    expect(dirs).toEqual([system, join(state, "agent-bus")]);
    expect(clientSocket(dirs, "me")).toBe(own);
    expect(triedSockets(dirs, "me")).toBe(`${join(system, "user-me.sock")}, ${own}`);
  } finally {
    server.stop(true);
    chmodSync(system, 0o700);
    rmSync(base, { recursive: true, force: true });
  }
});

test("a compiled program knows its user install by its own executable", () => {
  const home = mkdtempSync(join(tmpdir(), "uh-"));
  const release = join(home, ".local/lib/agent-bus/releases/r1");
  mkdirSync(release, { recursive: true });
  mkdirSync(join(home, ".local/bin"), { recursive: true });
  writeFileSync(join(release, "agent-bus-ts"), "");
  symlinkSync(join(release, "agent-bus-ts"), join(home, ".local/bin/agent-bus-ts"));
  try {
    // Bun names a compiled program's script by a virtual path; its executable is real.
    expect(runningFromUserInstall({ HOME: home }, ["/$bunfs/root/agent-bus-ts", join(home, ".local/bin/agent-bus-ts")])).toBe(true);
    expect(runningFromUserInstall({ HOME: home }, ["/$bunfs/root/agent-bus-ts", "/usr/local/bin/agent-bus-ts"])).toBe(false);
  } finally {
    rmSync(home, { recursive: true, force: true });
  }
});

// The new launcher's question to the one that holds the name (J254), against a stand-in for the old one.
test("a take-over goes by the lock and not by the answer, and every refusal leaves the name where it was", async () => {
  const root = resolve(import.meta.dir, "../../tmp/lock-tests");
  mkdirSync(root, { recursive: true });
  const dir = mkdtempSync(join(root, "ask-")), name = "#claude/asked", key = nameLock(name), offer = offerLock(name);
  const old = new Bindings(dir, "claude"), next = new Bindings(dir, "claude"), third = new Bindings(dir, "claude");
  const run = join(dir, "runs/old");
  mkdirSync(run, { recursive: true });
  let answer: (body: any) => Response | Promise<Response> = () => new Response("no", { status: 409 });
  const asked: any[] = [];
  const server = Bun.serve({ port: 0, hostname: "127.0.0.1", async fetch(req) {
    const body = await req.json();
    asked.push([req.method, new URL(req.url).pathname, req.headers.get("authorization"), body]);
    return answer(body);
  } });
  // The question goes straight to the launcher's own address.
  let strays = 0;
  const elsewhere = Bun.serve({ port: 0, hostname: "127.0.0.1", fetch: () => { strays++; return new Response("elsewhere"); } });
  const kept = process.env.HTTP_PROXY, lower = process.env.http_proxy;
  process.env.HTTP_PROXY = process.env.http_proxy = `http://127.0.0.1:${elsewhere.port}`;
  const refused = async (words: string, waitMs?: number) => {
    await expect(takeOverName(next, name, waitMs)).rejects.toThrow(words);
    expect([old.holds(key), old.holder(key), next.holds(key), next.holds(offer), next.holder(offer), third.lock(key)]).toEqual([true, process.pid, false, false, undefined, false]);
  };
  try {
    expect(old.lock(key)).toBe(true);
    await refused("was started by a version that cannot hand it over; end it first");
    writeFileSync(join(run, "launcher"), "1 1\n");
    await refused("cannot hand it over"); // another launcher's directory
    markLauncher(run);
    await refused("is still starting; try again");
    writeFileSync(join(run, "bus-env.json"), JSON.stringify({ AGENT_BUS_NAME: name, AGENT_BUS_CONTROL_ADDR: `http://127.0.0.1:${server.port}`, AGENT_BUS_CONTROL_TOKEN: "secret" }));
    answer = () => new Response("an Ask AI session keeps its name", { status: 409 });
    await refused("an Ask AI session keeps its name; #claude/asked was not taken over");
    expect(asked).toEqual([["POST", "/take-over", "Bearer secret", { name }]]);
    answer = () => new Response("yes", { status: 200 }); // a yes without the lock is none
    await refused("was not taken over");
    answer = async () => { await Bun.sleep(600); return new Response("late"); };
    await refused(`launcher pid ${process.pid}) does not answer; continue it or end it`, 200);
    // Somebody else is at it.
    expect(third.lock(offer)).toBe(true);
    await expect(takeOverName(next, name)).rejects.toThrow("another session is taking #claude/asked over right now; try again");
    third.unlock(offer);
    // Passed on, and then the old launcher is gone before its yes, or slower than the new one waits.
    answer = async () => { old.pass(key, offer); await Bun.sleep(600); return new Response("late"); };
    expect(await takeOverName(next, name, 200)).toBe(process.pid);
    expect([next.holds(key), old.holds(key), third.lock(key), next.holder(offer)]).toEqual([true, false, false, undefined]);
    next.close();
    expect(await takeOverName(old, name)).toBeUndefined(); // a free name is simply taken
    // The holder ends while it is asked.
    answer = () => { old.close(); return new Response("ending", { status: 409 }); };
    expect(await takeOverName(next, name)).toBeUndefined();
    expect(next.holds(key)).toBe(true);
    expect(strays).toBe(0);
  } finally {
    if (kept === undefined) delete process.env.HTTP_PROXY; else process.env.HTTP_PROXY = kept;
    if (lower === undefined) delete process.env.http_proxy; else process.env.http_proxy = lower;
    server.stop(true); elsewhere.stop(true);
    for (const b of [old, next, third]) b.close();
    rmSync(dir, { recursive: true, force: true });
  }
}, 15_000);
