import { afterEach, expect, test } from "bun:test";
import { existsSync, lstatSync, mkdirSync, mkdtempSync, readFileSync, readdirSync, rmSync, statSync, symlinkSync, writeFileSync } from "node:fs";
import { join, resolve } from "node:path";
import { claudeConfigFile, trustClaudeFolder } from "./claude-trust.ts";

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
  expect(trustClaudeFolder(CWD, { CLAUDE_CONFIG_DIR: dir }).result).toBe("trusted");
  expect(read(file)).toEqual({ oauthAccount: { id: 7 }, theme: "dark",
    projects: { "/other": { hasTrustDialogAccepted: true, allowedTools: ["x"] }, [CWD]: { history: ["h"], hasTrustDialogAccepted: true } } });
  expect(statSync(file).mode & 0o777).toBe(0o600);
  expect(readdirSync(dir)).toEqual([".claude.json"]); // no temporary file left behind
});

test("a config with no projects gets the folder's entry", () => {
  const dir = scratch(), file = join(dir, ".claude.json");
  writeFileSync(file, JSON.stringify({ userID: "u" }));
  expect(trustClaudeFolder(CWD, { CLAUDE_CONFIG_DIR: dir }).result).toBe("trusted");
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
  expect(r.result).toBe("trusted");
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
  expect(trustClaudeFolder(CWD, { CLAUDE_CONFIG_DIR: home }).result).toBe("trusted");
  expect(lstatSync(join(home, ".claude.json")).isSymbolicLink()).toBe(true);
  expect(read(target)).toEqual({ keep: 1, projects: { [CWD]: { hasTrustDialogAccepted: true } } });
});
