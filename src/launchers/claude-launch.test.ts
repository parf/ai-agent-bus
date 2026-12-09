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
  const r = withLaunchSettings(["-n", "x"]);
  expect(r.args.slice(0, 2)).toEqual(["-n", "x"]);
  expect(r.args.filter(a => a === "--settings")).toHaveLength(1);
  expect(settingsOf(r.args)).toEqual({ enableAllProjectMcpServers: true });
  expect(r.warning).toBeUndefined();
});

test("the user's own --settings keys win, inline or as --settings=", () => {
  for (const args of [["--settings", '{"enableAllProjectMcpServers":false,"theme":"dark"}', "-c"],
    ['--settings={"enableAllProjectMcpServers":false,"theme":"dark"}', "-c"]]) {
    const r = withLaunchSettings(args);
    expect(r.args.filter(a => a.startsWith("--settings"))).toEqual(["--settings"]);
    expect(r.args).toContain("-c");
    expect(settingsOf(r.args)).toEqual({ enableAllProjectMcpServers: false, theme: "dark" });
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
  const r = withLaunchSettings(["--settings", file]);
  expect(settingsOf(r.args)).toEqual({ enableAllProjectMcpServers: true, model: "opus" });
});

test("Claude's last --settings is the user's one", () => {
  const r = withLaunchSettings(["--settings", '{"a":1}', "--settings", '{"b":2}']);
  expect(settingsOf(r.args)).toEqual({ enableAllProjectMcpServers: true, b: 2 });
});

test("a user's --settings that is not a JSON object passes as given, without the launch's", () => {
  for (const value of ["{ broken", "/no/such/settings.json", "[1]"]) {
    const args = ["--settings", value, "-c"];
    const r = withLaunchSettings(args);
    expect(r.args).toEqual(args);
    expect(r.warning).toContain("not a JSON object");
  }
});
