import { afterEach, expect, test } from "bun:test";
import { existsSync, lstatSync, mkdirSync, mkdtempSync, readFileSync, readdirSync, rmSync, statSync, symlinkSync, writeFileSync } from "node:fs";
import { basename, join, resolve } from "node:path";
import { claudeConfigFile, claudeSettingsFile, skipAutoModeNotice, trustClaudeFolder } from "./claude-trust.ts";

// Scratch configs only, under the repository's tmp/: never a real ~/.claude*.
const root = resolve(import.meta.dir, "../../tmp/claude-trust-tests");
// Bun reads HOME for os.homedir() once, at start, so setting it here would change nothing. These tests run in a child
// started with a scratch HOME instead: a fallback to homedir() that bypasses the env still lands under tmp/.
const confined = process.env.AB_CLAUDE_TRUST_CONFINED === "1" && !!process.env.HOME?.startsWith(root + "/");
if (!confined) {
  test("the Claude-config tests pass in a process whose HOME is scratch", () => {
    mkdirSync(root, { recursive: true });
    const scratchHome = mkdtempSync(join(root, "home-")); // per run: a concurrent run never removes ours
    let r: ReturnType<typeof Bun.spawnSync>;
    try {
      r = Bun.spawnSync([process.execPath, "test", "./" + basename(import.meta.path)],
        { cwd: import.meta.dir, env: { ...process.env, HOME: scratchHome, AB_CLAUDE_TRUST_CONFINED: "1" }, stdout: "pipe", stderr: "pipe" });
    } finally { rmSync(scratchHome, { recursive: true, force: true }); }
    const out = r.stdout!.toString() + r.stderr!.toString();
    if (r.exitCode !== 0) console.log(out);
    // Every confined test ran and passed: as many passes as t( tests in this file, none skipped or failed.
    const count = (readFileSync(import.meta.path, "utf8").match(/^t\(/gm) ?? []).length;
    expect(count).toBeGreaterThan(0);
    expect(out).toMatch(new RegExp(`^ ${count} pass$`, "m"));
    expect(out).toMatch(/^ 0 fail$/m);
    expect(out).not.toMatch(/^ \d+ skip$/m);
    expect(r.exitCode).toBe(0);
  }, 60_000);
}
const t = confined ? test : test.skip;
const dirs: string[] = [];
function scratch() {
  mkdirSync(root, { recursive: true });
  const dir = mkdtempSync(join(root, "t-"));
  dirs.push(dir);
  return dir;
}
afterEach(() => { for (const d of dirs.splice(0)) rmSync(d, { recursive: true, force: true }); });
const read = (f: string) => JSON.parse(readFileSync(f, "utf8"));
// Every file these tests may touch is under tmp/: a scratch HOME as well as a scratch CLAUDE_CONFIG_DIR, and a guard
// that refuses to run a write whose file resolves anywhere else, such as a real ~/.claude.json.
function guard(env: NodeJS.ProcessEnv) {
  if (!env.HOME?.startsWith(root + "/")) throw new Error(`test env HOME ${env.HOME} is not under ${root}`);
  for (const f of [claudeConfigFile(env), claudeSettingsFile(env)])
    if (!f.startsWith(root + "/")) throw new Error(`test would touch ${f}, outside ${root}`);
}
const trust = (cwd: string, env: NodeJS.ProcessEnv, hook?: (attempt: number) => void) => { guard(env); return trustClaudeFolder(cwd, env, hook); };
const skip = (env: NodeJS.ProcessEnv, hook?: (attempt: number) => void) => { guard(env); return skipAutoModeNotice(env, hook); };
const CWD = "/work/project";

t("the account's config is inside a set CLAUDE_CONFIG_DIR, else ~/.claude.json", () => {
  expect(claudeConfigFile({ CLAUDE_CONFIG_DIR: "/h/.claude5/", HOME: "/h" })).toBe("/h/.claude5/.claude.json");
  expect(claudeConfigFile({ CLAUDE_CONFIG_DIR: "/h/.claude2", HOME: "/h" })).toBe("/h/.claude2/.claude.json");
  expect(claudeConfigFile({ HOME: "/h" })).toBe("/h/.claude.json");
  expect(claudeConfigFile({ CLAUDE_CONFIG_DIR: "", HOME: "/h" })).toBe("/h/.claude.json");
});

t("trusting a folder keeps every other project and key", () => {
  const dir = scratch(), file = join(dir, ".claude.json");
  writeFileSync(file, JSON.stringify({ oauthAccount: { id: 7 }, theme: "dark",
    projects: { "/other": { hasTrustDialogAccepted: true, allowedTools: ["x"] }, [CWD]: { history: ["h"], hasTrustDialogAccepted: false } } }));
  expect(trust(CWD, { CLAUDE_CONFIG_DIR: dir, HOME: dir }).result).toBe("changed");
  expect(read(file)).toEqual({ oauthAccount: { id: 7 }, theme: "dark", hasCompletedOnboarding: true,
    projects: { "/other": { hasTrustDialogAccepted: true, allowedTools: ["x"] }, [CWD]: { history: ["h"], hasTrustDialogAccepted: true } } });
  expect(statSync(file).mode & 0o777).toBe(0o600);
  expect(readdirSync(dir)).toEqual([".claude.json"]); // no temporary file left behind
});

t("a config with no projects gets the folder's entry", () => {
  const dir = scratch(), file = join(dir, ".claude.json");
  writeFileSync(file, JSON.stringify({ userID: "u" }));
  expect(trust(CWD, { CLAUDE_CONFIG_DIR: dir, HOME: dir })).toMatchObject({ result: "changed", trusted: true });
  expect(read(file)).toEqual({ userID: "u", projects: { [CWD]: { hasTrustDialogAccepted: true } } });
});

t("a folder already trusted is not written", async () => {
  const dir = scratch(), file = join(dir, ".claude.json");
  writeFileSync(file, JSON.stringify({ projects: { [CWD]: { hasTrustDialogAccepted: true } } }));
  const before = statSync(file);
  await Bun.sleep(20);
  expect(trust(CWD, { CLAUDE_CONFIG_DIR: dir, HOME: dir }).result).toBe("already");
  const after = statSync(file);
  expect([after.mtimeMs, after.ino]).toEqual([before.mtimeMs, before.ino]);
});

t("a fresh account with no config is left for Claude's first run", () => {
  const dir = scratch();
  expect(trust(CWD, { CLAUDE_CONFIG_DIR: dir, HOME: dir }).result).toBe("missing");
  expect(readdirSync(dir)).toEqual([]);
});

t("a config that is not a JSON object is never overwritten", () => {
  for (const text of ["{ not json", "[1,2]", '{"projects": [1]}']) {
    const dir = scratch(), file = join(dir, ".claude.json");
    writeFileSync(file, text);
    const before = statSync(file);
    expect(trust(CWD, { CLAUDE_CONFIG_DIR: dir, HOME: dir }).result).toBe("corrupt");
    expect(readFileSync(file, "utf8")).toBe(text);
    expect(statSync(file).ino).toBe(before.ino);
    expect(readdirSync(dir)).toEqual([".claude.json"]);
  }
});

t("a session's write between the read and the rename is kept", () => {
  const dir = scratch(), file = join(dir, ".claude.json");
  writeFileSync(file, JSON.stringify({ projects: {} }));
  const r = trust(CWD, { CLAUDE_CONFIG_DIR: dir, HOME: dir }, attempt => {
    if (attempt === 0) writeFileSync(file, JSON.stringify({ projects: {}, written: "by the session meanwhile" }));
  });
  expect(r.result).toBe("changed");
  expect(read(file)).toEqual({ projects: { [CWD]: { hasTrustDialogAccepted: true } }, written: "by the session meanwhile" });
});

t("a config that keeps changing is left alone", () => {
  const dir = scratch(), file = join(dir, ".claude.json");
  writeFileSync(file, "{}");
  let n = 0;
  const r = trust(CWD, { CLAUDE_CONFIG_DIR: dir, HOME: dir }, () => writeFileSync(file, JSON.stringify({ n: ++n })));
  expect(r.result).toBe("busy");
  expect(read(file)).toEqual({ n: 3 });
  expect(readdirSync(dir)).toEqual([".claude.json"]);
});

t("a linked config is written at its target and the link stays", () => {
  const dir = scratch(), target = join(dir, "real.json"), home = join(dir, "home");
  mkdirSync(home);
  writeFileSync(target, JSON.stringify({ keep: 1 }));
  symlinkSync(target, join(home, ".claude.json"));
  expect(trust(CWD, { CLAUDE_CONFIG_DIR: home, HOME: home }).result).toBe("changed");
  expect(lstatSync(join(home, ".claude.json")).isSymbolicLink()).toBe(true);
  expect(read(target)).toEqual({ keep: 1, projects: { [CWD]: { hasTrustDialogAccepted: true } } });
});

// A logged-in account's onboarding is marked complete in the same write as the trust; a fresh one is left to Claude.
t("a logged-in account's onboarding is marked complete with the trust, in one write", () => {
  const dir = scratch(), file = join(dir, ".claude.json");
  writeFileSync(file, JSON.stringify({ oauthAccount: { emailAddress: "a@b" }, theme: "dark" }));
  expect(trust(CWD, { CLAUDE_CONFIG_DIR: dir, HOME: dir }).result).toBe("changed");
  expect(read(file)).toEqual({ oauthAccount: { emailAddress: "a@b" }, theme: "dark", hasCompletedOnboarding: true,
    projects: { [CWD]: { hasTrustDialogAccepted: true } } });
});

t("onboarding alone is written when the folder is already trusted", () => {
  const dir = scratch(), file = join(dir, ".claude.json");
  writeFileSync(file, JSON.stringify({ oauthAccount: { id: 1 }, projects: { [CWD]: { hasTrustDialogAccepted: true } } }));
  const r = trust(CWD, { CLAUDE_CONFIG_DIR: dir, HOME: dir });
  expect([r.result, r.trusted]).toEqual(["changed", false]); // onboarding changed; the trust did not
  expect(read(file).hasCompletedOnboarding).toBe(true);
  expect(trust(CWD, { CLAUDE_CONFIG_DIR: dir, HOME: dir }).result).toBe("already");
});

t("an account that is not logged in keeps its onboarding", () => {
  const dir = scratch(), file = join(dir, ".claude.json");
  writeFileSync(file, JSON.stringify({ theme: "dark" }));
  trust(CWD, { CLAUDE_CONFIG_DIR: dir, HOME: dir });
  expect(read(file)).toEqual({ theme: "dark", projects: { [CWD]: { hasTrustDialogAccepted: true } } });
});

t("the auto-mode notice is skipped in settings.json, keeping its other keys", async () => {
  const dir = scratch(), file = join(dir, "settings.json");
  expect(claudeSettingsFile({ CLAUDE_CONFIG_DIR: dir })).toBe(file);
  expect(claudeSettingsFile({ HOME: "/h" })).toBe("/h/.claude/settings.json");
  writeFileSync(file, JSON.stringify({ model: "opus", permissions: { allow: ["Read"] } }));
  expect(skip({ CLAUDE_CONFIG_DIR: dir, HOME: dir }).result).toBe("changed");
  expect(read(file)).toEqual({ model: "opus", permissions: { allow: ["Read"] }, skipAutoPermissionPrompt: true });
  const before = statSync(file);
  await Bun.sleep(20);
  expect(skip({ CLAUDE_CONFIG_DIR: dir, HOME: dir }).result).toBe("already");
  expect(statSync(file).mtimeMs).toBe(before.mtimeMs);
});

t("a missing settings.json is created holding only that key, but an account folder never is", () => {
  const dir = scratch(), file = join(dir, "settings.json");
  expect(skip({ CLAUDE_CONFIG_DIR: dir, HOME: dir }).result).toBe("changed");
  expect(read(file)).toEqual({ skipAutoPermissionPrompt: true });
  expect(statSync(file).mode & 0o777).toBe(0o600);
  expect(readdirSync(dir)).toEqual(["settings.json"]); // the temporary file is gone
  const absent = join(dir, ".claude5");
  expect(skip({ CLAUDE_CONFIG_DIR: absent, HOME: absent }).result).toBe("missing");
  expect(existsSync(absent)).toBe(false);
  const home = join(dir, "home");
  mkdirSync(home);
  expect(skip({ HOME: home }).result).toBe("missing");
  expect(existsSync(join(home, ".claude"))).toBe(false);
});

t("a settings.json that is not a JSON object is left alone", () => {
  const dir = scratch(), file = join(dir, "settings.json");
  writeFileSync(file, "{ broken");
  expect(skip({ CLAUDE_CONFIG_DIR: dir, HOME: dir }).result).toBe("corrupt");
  expect(readFileSync(file, "utf8")).toBe("{ broken");
});

t("a settings.json a session creates while ours is being created is merged into, never replaced", () => {
  const dir = scratch(), file = join(dir, "settings.json");
  const r = skip({ CLAUDE_CONFIG_DIR: dir, HOME: dir }, attempt => {
    if (attempt === 0) writeFileSync(file, JSON.stringify({ model: "opus" }));
  });
  expect(r.result).toBe("changed");
  expect(read(file)).toEqual({ model: "opus", skipAutoPermissionPrompt: true });
  expect(readdirSync(dir)).toEqual(["settings.json"]);
});
