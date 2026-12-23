import { afterEach, expect, test } from "bun:test";
import { closeSync, mkdirSync, mkdtempSync, openSync, readdirSync, readFileSync, renameSync, rmSync, statSync, symlinkSync, writeFileSync } from "node:fs";
import { join, resolve } from "node:path";
import { spawnSync } from "node:child_process";
import { createHash } from "node:crypto";
import { Bus } from "./bus.ts";
import { BIGFILE_DIR, fencedInput, fencedOutput, NOT_CONFIGURED } from "./bigfile-fence.ts";

const base = resolve(import.meta.dir, "../../tmp");
mkdirSync(base, { recursive: true });
const made: string[] = [];
afterEach(() => { for (const d of made.splice(0)) rmSync(d, { recursive: true, force: true }); });
function area() {
  const top = mkdtempSync(join(base, "fence-")); made.push(top);
  const allowed = join(top, "allowed"), outside = join(top, "outside");
  mkdirSync(allowed); mkdirSync(outside);
  writeFileSync(join(outside, "secret"), "s"); writeFileSync(join(allowed, "ok"), "o");
  return { top, allowed, outside, env: { [BIGFILE_DIR]: allowed } };
}
type Env = Record<string, string>;
const read = async (env: Env, path: string) => {
  const file = await fencedInput(env, path);
  try { return readFileSync(file, "utf8"); } finally { closeSync(file); }
};
const write = async (env: Env, path: string, text: string) => {
  const out = await fencedOutput(env, path);
  try { await out.put(async (file) => writeFileSync(file, text)); } finally { out.close(); }
};
const refused = async (p: Promise<unknown>, text?: string) => {
  let error: any;
  try { await p; } catch (e) { error = e; }
  expect(error, "expected a refusal").toBeDefined();
  if (text) expect(error.message).toContain(text);
};

test("with no directory configured both directions refuse", async () => {
  const { allowed } = area();
  await refused(fencedInput({}, join(allowed, "ok")), NOT_CONFIGURED);
  await refused(fencedOutput({}, join(allowed, "new")), NOT_CONFIGURED);
  await refused(fencedInput({ [BIGFILE_DIR]: "  " }, join(allowed, "ok")), NOT_CONFIGURED);
});

test("a configured directory must be absolute and exist", async () => {
  const { allowed } = area();
  await refused(fencedInput({ [BIGFILE_DIR]: "relative/dir" }, "ok"), "absolute");
  await refused(fencedInput({ [BIGFILE_DIR]: join(allowed, "nope") }, "ok"), "existing directory");
  await refused(fencedInput({ [BIGFILE_DIR]: join(allowed, "ok") }, "ok"), "existing directory");
});

test("a file inside is read by absolute or relative path", async () => {
  const { allowed, env } = area();
  expect(await read(env, join(allowed, "ok"))).toBe("o");
  expect(await read(env, "ok")).toBe("o");
  mkdirSync(join(allowed, "sub/deep"), { recursive: true });
  await write(env, "sub/deep/fresh", "new");
  expect(await read(env, join(allowed, "sub/deep/fresh"))).toBe("new");
  await write(env, join(allowed, "ok"), "replaced");
  expect(await read(env, "ok")).toBe("replaced");
  expect(readdirSync(allowed).sort()).toEqual(["ok", "sub"]);
  expect(statSync(join(allowed, "ok")).mode & 0o7777).toBe(0o600);
});

test("a .. segment is refused even when it stays inside", async () => {
  const { allowed, outside, env } = area();
  mkdirSync(join(allowed, "sub"));
  await refused(fencedInput(env, `${allowed}/sub/../ok`), "..");
  await refused(fencedInput(env, `${allowed}/../outside/secret`), "..");
  await refused(fencedOutput(env, `${allowed}/../outside/new`), "..");
  await refused(fencedOutput(env, "../outside/new"), "..");
  void outside;
});

test("an absolute path elsewhere is refused", async () => {
  const { outside, env } = area();
  await refused(fencedInput(env, join(outside, "secret")), "outside");
  await refused(fencedOutput(env, join(outside, "new")), "outside");
  await refused(fencedInput(env, "/etc/passwd"), "outside");
});

test("a symlink that leads out is refused, one that stays inside is read", async () => {
  const { allowed, outside, env } = area();
  symlinkSync(join(outside, "secret"), join(allowed, "link-out"));
  symlinkSync(outside, join(allowed, "dir-out"));
  symlinkSync(join(allowed, "ok"), join(allowed, "link-in"));
  await refused(fencedInput(env, "link-out"), "outside");
  await refused(fencedInput(env, "dir-out/secret"), "outside");
  await refused(fencedOutput(env, "dir-out/new"), "outside");
  expect(await read(env, "link-in")).toBe("o");
});

test("a download never goes through a link at the target, and never onto a directory", async () => {
  const { allowed, outside, env } = area();
  symlinkSync(join(outside, "secret"), join(allowed, "target-link"));
  symlinkSync(join(allowed, "ok"), join(allowed, "target-link-in"));
  mkdirSync(join(allowed, "adir"));
  await refused(fencedOutput(env, "target-link"), "link");
  await refused(fencedOutput(env, "target-link-in"), "link");
  await refused(fencedOutput(env, "adir"), "regular file");
  await refused(fencedOutput(env, "missing-dir/new"), "does not exist");
});

test("a FIFO or a device is not a regular file", async () => {
  const { allowed, env } = area();
  const made_ = spawnSync("mkfifo", [join(allowed, "pipe")]);
  expect(made_.status).toBe(0);
  await refused(fencedInput(env, "pipe"), "regular file");
  await refused(fencedOutput(env, "pipe"), "regular file");
  symlinkSync("/dev/null", join(allowed, "dev"));
  await refused(fencedInput(env, "dev"), "outside");
  await refused(fencedInput(env, allowed), "regular file");
});

// A daemon that holds one value and does something first when it is asked.
async function transfer(env: Env, before: (path: string) => void, run: (bus: Bus) => Promise<void>) {
  const held = { value: "stored" };
  const daemon = Bun.serve({ port: 0, hostname: "127.0.0.1", fetch: async (req) => {
    const path = new URL(req.url).pathname;
    before(path);
    if (path === "/identity") return Response.json({ protocol: 1, protocol_min: 1 });
    const sha256 = () => createHash("sha256").update(held.value).digest("hex");
    if (req.method === "PUT") { held.value = await req.text(); return Response.json({ size: held.value.length, sha256: sha256() }); }
    return new Response(held.value, { headers: { "Content-Length": String(held.value.length), "X-Bigfile-Sha256": sha256() } });
  } });
  try { await run(new Bus({ ...env, AGENT_BUS_NAME: "#a@fixture", AGENT_BUS_ADDR: `http://127.0.0.1:${daemon.port}`, AGENT_BUS_TOKEN: "fixture-only" })); }
  finally { daemon.stop(true); }
  return held.value;
}

test("an upload sends the file it opened, whatever its path means later", async () => {
  const { allowed, outside, env } = area();
  const sent = await transfer(env, (path) => {
    if (path !== "/identity") return;
    renameSync(join(allowed, "ok"), join(allowed, "moved"));
    symlinkSync(join(outside, "secret"), join(allowed, "ok"));
  }, async (bus) => { await bus.bigPut("r", "n", "ok"); });
  expect(sent).toBe("o");
});

test("a download stays with the directory it opened, whatever its path means later", async () => {
  const { allowed, outside, env } = area();
  mkdirSync(join(allowed, "sub"));
  await transfer(env, (path) => {
    if (path !== "/bigfile") return;
    renameSync(join(allowed, "sub"), join(allowed, "moved"));
    symlinkSync(outside, join(allowed, "sub"));
  }, async (bus) => { await bus.bigGet("r", "n", "sub/secret"); });
  expect(readFileSync(join(outside, "secret"), "utf8")).toBe("s");
  expect(readdirSync(outside)).toEqual(["secret"]);
  expect(readFileSync(join(allowed, "moved/secret"), "utf8")).toBe("stored");
  expect(readdirSync(join(allowed, "moved"))).toEqual(["secret"]);
});

test("a path that keeps changing is read and written inside, or refused", async () => {
  const { top, allowed, outside, env } = area();
  mkdirSync(join(allowed, "turn"));
  writeFileSync(join(allowed, "turn/secret"), "inside");
  symlinkSync(outside, join(allowed, "turned"));
  writeFileSync(join(top, "swap.ts"), `import { renameSync as mv } from "node:fs"; process.chdir(${JSON.stringify(allowed)}); console.log("on");
    for (;;) { mv("turn", "spare"); mv("turned", "turn"); mv("turn", "turned"); mv("spare", "turn"); }`);
  const swapper = Bun.spawn([process.execPath, join(top, "swap.ts")], { stdout: "pipe", stderr: "ignore" });
  let inside = 0, wrote = 0;
  try {
    await swapper.stdout.getReader().read();
    for (const until = Date.now() + 1500; Date.now() < until;) {
      const got = await read(env, "turn/secret").catch(() => undefined);
      if (got !== undefined) { expect(got).toBe("inside"); inside++; }
      await write(env, "turn/new", "x").then(() => { wrote++; }, () => {});
    }
  } finally { swapper.kill(); await swapper.exited; }
  expect(readdirSync(outside)).toEqual(["secret"]);
  expect(inside).toBeGreaterThan(0);
  expect(wrote).toBeGreaterThan(0);
});

test("a target that cannot be looked at is refused", async () => {
  const { env } = area();
  await refused(fencedOutput(env, "n".repeat(300)), "cannot be checked");
});

test("a transfer that fails leaves nothing behind and closes what it opened", async () => {
  const { allowed, env } = area();
  const next = () => { const file = openSync(join(allowed, "ok"), "r"); closeSync(file); return file; };
  await read(env, "ok");
  const before = next();
  for (let i = 0; i < 20; i++) {
    const out = await fencedOutput(env, "ok");
    try { await refused(out.put(async () => { throw new Error("cut off"); }), "cut off"); } finally { out.close(); }
    await refused(fencedInput(env, "missing"), "does not exist");
  }
  expect(next()).toBe(before);
  expect(readdirSync(allowed)).toEqual(["ok"]);
  expect(await read(env, "ok")).toBe("o");
});
