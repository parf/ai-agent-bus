import { expect, test } from "bun:test";
import { chmodSync, existsSync, mkdirSync, mkdtempSync, readFileSync, realpathSync, rmSync, symlinkSync, writeFileSync } from "node:fs";
import { join, resolve } from "node:path";
import { launcherCommand } from "./launcher-under-test.ts";

// ab-claude -2 to -5 run Claude under a sibling configuration home, and the flag never reaches Claude. Other runtimes
// refuse a Claude account flag. Every runtime is the fake, so a refusal that fails never starts a real one. No bus: the launcher takes the plain runtime path, as in no-bus-restart.test.ts.
async function launch(runtime: string, flag?: string, configDir = true, readOnly = false) {
  const root = resolve(import.meta.dir, "../../tmp/no-bus-tests");
  mkdirSync(root, { recursive: true });
  const dir = mkdtempSync(join(root, "acct-"));
  const home = join(dir, "claude"), calls = join(dir, "calls"), cwd = join(dir, "work"), bin = join(dir, "bin");
  mkdirSync(cwd);
  mkdirSync(bin);
  // Every account's config exists, so a trust written to the wrong one shows; the default one is ~/.claude.json.
  const configs = ["", "2", "3", "4", "5"].map(n => join(home + n, ".claude.json"));
  for (const c of configs) { mkdirSync(join(c, ".."), { recursive: true }); writeFileSync(c, JSON.stringify({ account: c })); }
  writeFileSync(join(dir, ".claude.json"), JSON.stringify({ account: "default" }));
  // The selected config linked into a folder this account cannot write: the trust write fails there.
  const locked = join(dir, "locked");
  if (readOnly) {
    mkdirSync(locked);
    writeFileSync(join(locked, "real.json"), "{}");
    rmSync(configs[0]!);
    symlinkSync(join(locked, "real.json"), configs[0]!);
    chmodSync(locked, 0o500);
  }
  const fake = join(dir, "claude-fake");
  writeFileSync(fake, `#!${process.execPath}
import { appendFileSync, mkdirSync, writeFileSync } from "node:fs";
const args = process.argv.slice(2);
if (args[0] === "plugin") {
  const plugins = process.env.CLAUDE_CONFIG_DIR + "/plugins";
  mkdirSync(plugins, { recursive: true });
  if (args[1] === "marketplace") writeFileSync(plugins + "/known_marketplaces.json", JSON.stringify({ "agent-bus-local": { source: { source: "directory", path: args[3] } } }));
  else writeFileSync(plugins + "/installed_plugins.json", JSON.stringify({ plugins: { "agent-bus@agent-bus-local": [{ scope: "user" }] } }));
  process.exit(0);
}
appendFileSync(process.env.TEST_CALLS, JSON.stringify({ home: process.env.CLAUDE_CONFIG_DIR, codexHome: process.env.CODEX_HOME, args, cfc: process.env.CLAUDE_CODE_ENABLE_CFC,
  quiet: ["CLAUDE_CODE_DISABLE_FEEDBACK_SURVEY", "DISABLE_COST_WARNINGS", "CLAUDE_CODE_AUTO_CONNECT_IDE", "CLAUDE_CODE_IDE_SKIP_AUTO_INSTALL", "CLAUDE_CODE_ENABLE_CFC"].filter(k => process.env[k] !== undefined) }) + "\\n");
`, { mode: 0o700 });
  writeFileSync(join(bin, "id"), "#!/bin/sh\nexit 1\n", { mode: 0o700 });
  const env: Record<string, string> = { ...process.env as Record<string, string>, AGENT_BUS_TOKEN: "", AGENT_BUS_ADDR: "", AGENT_BUS_NAME: "",
    AB_TAB_TITLE: "", AGENT_BUS_TITLE_OWNER: "", CLAUDE_BIN: fake, CODEX_BIN: fake, AGY_BIN: fake, CLAUDE_CONFIG_DIR: configDir ? home : "", CODEX_HOME: "", HOME: dir, XDG_STATE_HOME: join(dir, "state"),
    TEST_CALLS: calls, PATH: `${bin}:${process.env.PATH}` };
  // The quiet defaults are the launcher's to add: none comes from the shell running the tests.
  for (const k of ["CLAUDE_CODE_DISABLE_FEEDBACK_SURVEY", "DISABLE_COST_WARNINGS", "CLAUDE_CODE_AUTO_CONNECT_IDE", "CLAUDE_CODE_IDE_SKIP_AUTO_INSTALL", "CLAUDE_CODE_ENABLE_CFC"]) delete env[k];
  try {
    const proc = Bun.spawn(launcherCommand(runtime, ...(flag ? [flag] : [])), { cwd, env, stdout: "pipe", stderr: "pipe" });
    const timer = setTimeout(() => proc.kill("SIGKILL"), 20_000);
    const code = await proc.exited;
    clearTimeout(timer);
    const stderr = await new Response(proc.stderr).text();
    const runs = existsSync(calls) ? readFileSync(calls, "utf8").trim().split("\n").map(l => JSON.parse(l) as { home: string; codexHome?: string; args: string[]; cfc?: string; quiet: string[] }) : [];
    // Which configs trust the launch folder.
    const folder = realpathSync(cwd);
    const trusted = [...configs, join(dir, ".claude.json")].filter(c => JSON.parse(readFileSync(c, "utf8")).projects?.[folder]?.hasTrustDialogAccepted === true)
      .map(c => c.slice(dir.length + 1));
    // Which account folders got the auto-mode notice skipped.
    const skipped = ["", "2", "3", "4", "5"].map(n => join(home + n, "settings.json"))
      .filter(f => existsSync(f) && JSON.parse(readFileSync(f, "utf8")).skipAutoPermissionPrompt === true).map(f => f.slice(dir.length + 1));
    return { code, stderr, runs, home, trusted, skipped, dir };
  } finally {
    if (readOnly) chmodSync(locked, 0o700);
    rmSync(dir, { recursive: true, force: true });
  }
}

for (const n of ["2", "5"]) {
  test(`ab-claude -${n} runs Claude under the configuration home with ${n} appended, without the flag`, async () => {
    const r = await launch("claude", `-${n}`);
    expect(r.stderr).not.toContain("Error");
    expect(r.code).toBe(0);
    expect(r.runs).toHaveLength(1);
    expect(r.runs[0]!.home).toBe(r.home + n);
    expect(r.runs[0]!.args).not.toContain(`-${n}`);
  });
}

test("ab-codex -2 runs Codex under ~/.codex2, without the flag; no flag keeps the default home", async () => {
  const r = await launch("codex", "-2");
  expect(r.stderr).not.toContain("Error");
  expect(r.code).toBe(0);
  expect(r.runs).toHaveLength(1);
  expect(r.runs[0]!.codexHome).toBe(join(r.dir, ".codex2"));
  expect(r.runs[0]!.args).not.toContain("-2");
  const plain = await launch("codex");
  expect(plain.code).toBe(0);
  expect(plain.runs[0]!.codexHome || "").toBe("");
});

test("ab-codex and ab-agy refuse -5, a Claude account", async () => {
  for (const runtime of ["codex", "agy"]) {
    const r = await launch(runtime, "-5");
    expect(r.code).not.toBe(0);
    expect(r.stderr).toContain("-5 selects a Claude account and applies to ab-claude only");
  }
});

// ab-claude trusts its launch folder in the selected account's config, and only there.
for (const n of ["2", "3", "4", "5"]) {
  test(`ab-claude -${n} trusts the launch folder in account ${n}'s config only`, async () => {
    const r = await launch("claude", `-${n}`);
    expect(r.code).toBe(0);
    expect(r.trusted).toEqual([`claude${n}/.claude.json`]);
  });
}

test("ab-claude trusts the launch folder in the set CLAUDE_CONFIG_DIR, else in ~/.claude.json", async () => {
  expect((await launch("claude")).trusted).toEqual(["claude/.claude.json"]);
  expect((await launch("claude", undefined, false)).trusted).toEqual([".claude.json"]);
});

test("ab-codex trusts no Claude folder and gets none of Claude's quiet defaults", async () => {
  const r = await launch("codex");
  expect(r.trusted).toEqual([]);
  expect(r.skipped).toEqual([]);
  expect(r.runs).toHaveLength(1);
  expect(r.runs[0]!.quiet).toEqual([]);
  expect(r.runs[0]!.args).not.toContain("--settings");
});

// Every failure to mark the folder trusted is a warning: Claude still starts.
// Root writes into a 0500 folder anyway, so this proves nothing there.
test.skipIf(process.getuid?.() === 0)("ab-claude still starts Claude when its config cannot be written", async () => {
  const r = await launch("claude", undefined, true, true);
  expect(r.stderr).toContain("could not mark this folder trusted");
  expect(r.code).toBe(0);
  expect(r.runs).toHaveLength(1);
  expect(r.trusted).toEqual([]);
});

// ab-claude starts without questions: the project's MCP servers approved per launch, Chrome off unless asked for,
// and the auto-mode notice skipped in the selected account's settings only.
test("ab-claude -5 starts Claude with the launch's settings, quiet defaults and account 5's notice skipped", async () => {
  const r = await launch("claude", "-5");
  expect(r.code).toBe(0);
  const args = r.runs[0]!.args;
  expect(JSON.parse(args[args.lastIndexOf("--settings") + 1]!)).toEqual({ enableAllProjectMcpServers: true });
  expect(r.runs[0]!.cfc).toBe("0");
  expect(r.skipped).toEqual(["claude5/settings.json"]);
});

test("ab-claude --chrome leaves Chrome to the flag", async () => {
  const r = await launch("claude", "--chrome");
  expect(r.runs[0]!.args).toContain("--chrome");
  expect(r.runs[0]!.cfc).toBeUndefined();
});
