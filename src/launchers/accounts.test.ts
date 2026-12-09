import { expect, test } from "bun:test";
import { existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { join, resolve } from "node:path";

// ab-claude -2 to -5 run Claude under a sibling configuration home, and the flag never reaches Claude. Other runtimes
// refuse a Claude account flag. Every runtime is the fake, so a refusal that fails never starts a real one. No bus: the launcher takes the plain runtime path, as in no-bus-restart.test.ts.
async function launch(runtime: string, flag: string) {
  const root = resolve(import.meta.dir, "../../tmp/no-bus-tests");
  mkdirSync(root, { recursive: true });
  const dir = mkdtempSync(join(root, "acct-"));
  const home = join(dir, "claude"), calls = join(dir, "calls"), cwd = join(dir, "work"), bin = join(dir, "bin");
  mkdirSync(cwd);
  mkdirSync(bin);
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
appendFileSync(process.env.TEST_CALLS, JSON.stringify({ home: process.env.CLAUDE_CONFIG_DIR, args }) + "\\n");
`, { mode: 0o700 });
  writeFileSync(join(bin, "id"), "#!/bin/sh\nexit 1\n", { mode: 0o700 });
  const env: Record<string, string> = { ...process.env as Record<string, string>, AGENT_BUS_TOKEN: "", AGENT_BUS_ADDR: "", AGENT_BUS_NAME: "",
    AB_TAB_TITLE: "", AGENT_BUS_TITLE_OWNER: "", CLAUDE_BIN: fake, CODEX_BIN: fake, AGY_BIN: fake, CLAUDE_CONFIG_DIR: home, XDG_STATE_HOME: join(dir, "state"),
    TEST_CALLS: calls, PATH: `${bin}:${process.env.PATH}` };
  const proc = Bun.spawn([process.execPath, join(import.meta.dir, "launcher.ts"), runtime, flag], { cwd, env, stdout: "pipe", stderr: "pipe" });
  const timer = setTimeout(() => proc.kill("SIGKILL"), 20_000);
  const code = await proc.exited;
  clearTimeout(timer);
  const stderr = await new Response(proc.stderr).text();
  const runs = existsSync(calls) ? readFileSync(calls, "utf8").trim().split("\n").map(l => JSON.parse(l) as { home: string; args: string[] }) : [];
  rmSync(dir, { recursive: true, force: true });
  return { code, stderr, runs, home };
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

test("ab-codex and ab-agy refuse -5, a Claude account", async () => {
  for (const runtime of ["codex", "agy"]) {
    const r = await launch(runtime, "-5");
    expect(r.code).not.toBe(0);
    expect(r.stderr).toContain("-5 selects a Claude account and applies to ab-claude only");
  }
});
