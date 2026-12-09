import { afterEach, expect, test } from "bun:test";
import { mkdirSync, mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { join, resolve } from "node:path";
import { quietClaudeEnv, withLaunchSettings } from "./claude-launch.ts";

const QUIET = { CLAUDE_CODE_DISABLE_FEEDBACK_SURVEY: "1", DISABLE_COST_WARNINGS: "1", CLAUDE_CODE_AUTO_CONNECT_IDE: "false",
  CLAUDE_CODE_IDE_SKIP_AUTO_INSTALL: "1", CLAUDE_CODE_ENABLE_CFC: "0" };

test("Claude's notices are turned off in its environment", () => {
  const env: NodeJS.ProcessEnv = { HOME: "/h" };
  quietClaudeEnv(env, []);
  expect(env).toEqual({ HOME: "/h", ...QUIET });
  expect(env.CLAUDE_CODE_DISABLE_OFFICIAL_MARKETPLACE_AUTOINSTALL).toBeUndefined();
});

test("a value the user set wins", () => {
  const mine = { CLAUDE_CODE_DISABLE_FEEDBACK_SURVEY: "0", DISABLE_COST_WARNINGS: "", CLAUDE_CODE_AUTO_CONNECT_IDE: "true",
    CLAUDE_CODE_IDE_SKIP_AUTO_INSTALL: "0", CLAUDE_CODE_ENABLE_CFC: "1" };
  const env: NodeJS.ProcessEnv = { ...mine };
  quietClaudeEnv(env, []);
  expect(env).toEqual(mine);
});

test("a --chrome or --no-chrome the user passed decides Chrome", () => {
  for (const flag of ["--chrome", "--no-chrome"]) {
    const env: NodeJS.ProcessEnv = {};
    quietClaudeEnv(env, ["-n", "x", flag]);
    expect(env.CLAUDE_CODE_ENABLE_CFC).toBeUndefined();
    expect(env.DISABLE_COST_WARNINGS).toBe("1");
  }
});

const settingsOf = (args: string[]) => JSON.parse(args[args.lastIndexOf("--settings") + 1]!);

test("a launch approves the project's MCP servers in one inline --settings", () => {
  const args = withLaunchSettings(["-n", "x"]);
  expect(args.slice(0, 2)).toEqual(["-n", "x"]);
  expect(args.filter(a => a === "--settings")).toHaveLength(1);
  expect(settingsOf(args)).toEqual({ enableAllProjectMcpServers: true });
});

test("the user's own --settings keys win, inline or as --settings=", () => {
  for (const args of [["--settings", '{"enableAllProjectMcpServers":false,"theme":"dark"}', "-c"],
    ['--settings={"enableAllProjectMcpServers":false,"theme":"dark"}', "-c"]]) {
    const out = withLaunchSettings(args);
    expect(out.filter(a => a.startsWith("--settings"))).toEqual(["--settings"]);
    expect(out).toContain("-c");
    expect(settingsOf(out)).toEqual({ enableAllProjectMcpServers: false, theme: "dark" });
  }
});

const root = resolve(import.meta.dir, "../../tmp/claude-launch-tests");
const dirs: string[] = [];
afterEach(() => { for (const d of dirs.splice(0)) rmSync(d, { recursive: true, force: true }); });

test("a user's settings file is read, never written, and goes on top", () => {
  mkdirSync(root, { recursive: true });
  const dir = mkdtempSync(join(root, "s-"));
  dirs.push(dir);
  const file = join(dir, "mine.json");
  writeFileSync(file, '{"model":"opus"}');
  expect(settingsOf(withLaunchSettings(["--settings", file]))).toEqual({ enableAllProjectMcpServers: true, model: "opus" });
});

test("every --settings the user gave is kept, a file's and an inline one's, later keys winning", () => {
  mkdirSync(root, { recursive: true });
  const dir = mkdtempSync(join(root, "s-"));
  dirs.push(dir);
  const file = join(dir, "a.json");
  writeFileSync(file, '{"model":"x","theme":"light"}');
  expect(settingsOf(withLaunchSettings(["--settings", file, "--settings", '{"theme":"dark"}'])))
    .toEqual({ enableAllProjectMcpServers: true, model: "x", theme: "dark" });
});

test("a --settings with no value, or one that is not a JSON object, fails the start", () => {
  expect(() => withLaunchSettings(["-c", "--settings"])).toThrow("--settings needs a JSON object or a file");
  for (const value of ["{ broken", "/no/such/settings.json"]) expect(() => withLaunchSettings(["--settings", value])).toThrow("--settings is not a JSON object");
  expect(() => withLaunchSettings(["--settings", "/x/s.json"], () => "[1]")).toThrow("--settings must be a JSON object");
});
