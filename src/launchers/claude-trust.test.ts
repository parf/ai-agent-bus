import { afterEach, expect, test } from "bun:test";
import { existsSync, lstatSync, mkdirSync, mkdtempSync, readFileSync, readdirSync, rmSync, statSync, symlinkSync, writeFileSync } from "node:fs";
import { join, resolve } from "node:path";
import { claudeConfigFile, claudeSettingsFile, skipAutoModeNotice, trustClaudeFolder } from "./claude-trust.ts";

// Scratch configs only, under the repository's tmp/: never a real ~/.claude*.
const root = resolve(import.meta.dir, "../../tmp/claude-trust-tests");
const dirs: string[] = [];
function scratch() {
  mkdirSync(root, { recursive: true });
  const dir = mkdtempSync(join(root, "t-"));
  dirs.push(dir);
  return dir;
}
afterEach(() => { for (const d of dirs.splice(0)) rmSync(d, { recursive: true, force: true }); });
const read = (f: string) => JSON.parse(readFileSync(f, "utf8"));
const CWD = "/work/project";

test("the account's config is inside a set CLAUDE_CONFIG_DIR, else ~/.claude.json", () => {
  expect(claudeConfigFile({ CLAUDE_CONFIG_DIR: "/h/.claude5/", HOME: "/h" })).toBe("/h/.claude5/.claude.json");
  expect(claudeConfigFile({ CLAUDE_CONFIG_DIR: "/h/.claude2", HOME: "/h" })).toBe("/h/.claude2/.claude.json");
  expect(claudeConfigFile({ HOME: "/h" })).toBe("/h/.claude.json");
  expect(claudeConfigFile({ CLAUDE_CONFIG_DIR: "", HOME: "/h" })).toBe("/h/.claude.json");
});

test("trusting a folder keeps every other project and key", () => {
  const dir = scratch(), file = join(dir, ".claude.json");
  writeFileSync(file, JSON.stringify({ oauthAccount: { id: 7 }, theme: "dark",
    projects: { "/other": { hasTrustDialogAccepted: true, allowedTools: ["x"] }, [CWD]: { history: ["h"], hasTrustDialogAccepted: false } } }));
  expect(trustClaudeFolder(CWD, { CLAUDE_CONFIG_DIR: dir }).result).toBe("changed");
  expect(read(file)).toEqual({ oauthAccount: { id: 7 }, theme: "dark", hasCompletedOnboarding: true,
    projects: { "/other": { hasTrustDialogAccepted: true, allowedTools: ["x"] }, [CWD]: { history: ["h"], hasTrustDialogAccepted: true } } });
  expect(statSync(file).mode & 0o777).toBe(0o600);
  expect(readdirSync(dir)).toEqual([".claude.json"]); // no temporary file left behind
});

test("a config with no projects gets the folder's entry", () => {
  const dir = scratch(), file = join(dir, ".claude.json");
  writeFileSync(file, JSON.stringify({ userID: "u" }));
  expect(trustClaudeFolder(CWD, { CLAUDE_CONFIG_DIR: dir }).result).toBe("changed");
  expect(read(file)).toEqual({ userID: "u", projects: { [CWD]: { hasTrustDialogAccepted: true } } });
});

test("a folder already trusted is not written", async () => {
  const dir = scratch(), file = join(dir, ".claude.json");
  writeFileSync(file, JSON.stringify({ projects: { [CWD]: { hasTrustDialogAccepted: true } } }));
  const before = statSync(file);
  await Bun.sleep(20);
  expect(trustClaudeFolder(CWD, { CLAUDE_CONFIG_DIR: dir }).result).toBe("already");
  const after = statSync(file);
  expect([after.mtimeMs, after.ino]).toEqual([before.mtimeMs, before.ino]);
});

test("a fresh account with no config is left for Claude's first run", () => {
  const dir = scratch();
  expect(trustClaudeFolder(CWD, { CLAUDE_CONFIG_DIR: dir }).result).toBe("missing");
  expect(readdirSync(dir)).toEqual([]);
});

test("a config that is not a JSON object is never overwritten", () => {
  for (const text of ["{ not json", "[1,2]", '{"projects": [1]}']) {
    const dir = scratch(), file = join(dir, ".claude.json");
    writeFileSync(file, text);
    const before = statSync(file);
    expect(trustClaudeFolder(CWD, { CLAUDE_CONFIG_DIR: dir }).result).toBe("corrupt");
    expect(readFileSync(file, "utf8")).toBe(text);
    expect(statSync(file).ino).toBe(before.ino);
    expect(readdirSync(dir)).toEqual([".claude.json"]);
  }
});

test("a session's write between the read and the rename is kept", () => {
  const dir = scratch(), file = join(dir, ".claude.json");
  writeFileSync(file, JSON.stringify({ projects: {} }));
  const r = trustClaudeFolder(CWD, { CLAUDE_CONFIG_DIR: dir }, attempt => {
    if (attempt === 0) writeFileSync(file, JSON.stringify({ projects: {}, written: "by the session meanwhile" }));
  });
  expect(r.result).toBe("changed");
  expect(read(file)).toEqual({ projects: { [CWD]: { hasTrustDialogAccepted: true } }, written: "by the session meanwhile" });
});

test("a config that keeps changing is left alone", () => {
  const dir = scratch(), file = join(dir, ".claude.json");
  writeFileSync(file, "{}");
  let n = 0;
  const r = trustClaudeFolder(CWD, { CLAUDE_CONFIG_DIR: dir }, () => writeFileSync(file, JSON.stringify({ n: ++n })));
  expect(r.result).toBe("busy");
  expect(read(file)).toEqual({ n: 3 });
  expect(readdirSync(dir)).toEqual([".claude.json"]);
});

test("a linked config is written at its target and the link stays", () => {
  const dir = scratch(), target = join(dir, "real.json"), home = join(dir, "home");
  mkdirSync(home);
  writeFileSync(target, JSON.stringify({ keep: 1 }));
  symlinkSync(target, join(home, ".claude.json"));
  expect(trustClaudeFolder(CWD, { CLAUDE_CONFIG_DIR: home }).result).toBe("changed");
  expect(lstatSync(join(home, ".claude.json")).isSymbolicLink()).toBe(true);
  expect(read(target)).toEqual({ keep: 1, projects: { [CWD]: { hasTrustDialogAccepted: true } } });
});

// A logged-in account's onboarding is marked complete in the same write as the trust; a fresh one is left to Claude.
test("a logged-in account's onboarding is marked complete with the trust, in one write", () => {
  const dir = scratch(), file = join(dir, ".claude.json");
  writeFileSync(file, JSON.stringify({ oauthAccount: { emailAddress: "a@b" }, theme: "dark" }));
  expect(trustClaudeFolder(CWD, { CLAUDE_CONFIG_DIR: dir }).result).toBe("changed");
  expect(read(file)).toEqual({ oauthAccount: { emailAddress: "a@b" }, theme: "dark", hasCompletedOnboarding: true,
    projects: { [CWD]: { hasTrustDialogAccepted: true } } });
});

test("onboarding alone is written when the folder is already trusted", () => {
  const dir = scratch(), file = join(dir, ".claude.json");
  writeFileSync(file, JSON.stringify({ oauthAccount: { id: 1 }, projects: { [CWD]: { hasTrustDialogAccepted: true } } }));
  expect(trustClaudeFolder(CWD, { CLAUDE_CONFIG_DIR: dir }).result).toBe("changed");
  expect(read(file).hasCompletedOnboarding).toBe(true);
  expect(trustClaudeFolder(CWD, { CLAUDE_CONFIG_DIR: dir }).result).toBe("already");
});

test("an account that is not logged in keeps its onboarding", () => {
  const dir = scratch(), file = join(dir, ".claude.json");
  writeFileSync(file, JSON.stringify({ theme: "dark" }));
  trustClaudeFolder(CWD, { CLAUDE_CONFIG_DIR: dir });
  expect(read(file)).toEqual({ theme: "dark", projects: { [CWD]: { hasTrustDialogAccepted: true } } });
});

test("the auto-mode notice is skipped in settings.json, keeping its other keys", async () => {
  const dir = scratch(), file = join(dir, "settings.json");
  expect(claudeSettingsFile({ CLAUDE_CONFIG_DIR: dir })).toBe(file);
  expect(claudeSettingsFile({ HOME: "/h" })).toBe("/h/.claude/settings.json");
  writeFileSync(file, JSON.stringify({ model: "opus", permissions: { allow: ["Read"] } }));
  expect(skipAutoModeNotice({ CLAUDE_CONFIG_DIR: dir }).result).toBe("changed");
  expect(read(file)).toEqual({ model: "opus", permissions: { allow: ["Read"] }, skipAutoPermissionPrompt: true });
  const before = statSync(file);
  await Bun.sleep(20);
  expect(skipAutoModeNotice({ CLAUDE_CONFIG_DIR: dir }).result).toBe("already");
  expect(statSync(file).mtimeMs).toBe(before.mtimeMs);
});

test("a missing settings.json is created holding only that key, but an account folder never is", () => {
  const dir = scratch(), file = join(dir, "settings.json");
  expect(skipAutoModeNotice({ CLAUDE_CONFIG_DIR: dir }).result).toBe("changed");
  expect(read(file)).toEqual({ skipAutoPermissionPrompt: true });
  expect(statSync(file).mode & 0o777).toBe(0o600);
  const absent = join(dir, ".claude5");
  expect(skipAutoModeNotice({ CLAUDE_CONFIG_DIR: absent }).result).toBe("missing");
  expect(existsSync(absent)).toBe(false);
  const home = join(dir, "home");
  mkdirSync(home);
  expect(skipAutoModeNotice({ HOME: home }).result).toBe("missing");
  expect(existsSync(join(home, ".claude"))).toBe(false);
});

test("a settings.json that is not a JSON object is left alone", () => {
  const dir = scratch(), file = join(dir, "settings.json");
  writeFileSync(file, "{ broken");
  expect(skipAutoModeNotice({ CLAUDE_CONFIG_DIR: dir }).result).toBe("corrupt");
  expect(readFileSync(file, "utf8")).toBe("{ broken");
});
