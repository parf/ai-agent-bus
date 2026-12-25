import { expect, test } from "bun:test";
import { spawnSync } from "node:child_process";
import { existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, statSync } from "node:fs";
import { join, resolve } from "node:path";

// package.sh makes the directory a runner serves, and the sandbox mounts that directory alone.
test("the package is self-contained and starts from its bundle", () => {
  const scratch = join(resolve(import.meta.dir, "../../.."), "tmp");
  mkdirSync(scratch, { recursive: true });
  const parent = mkdtempSync(join(scratch, "nc-talkpkg-")), dest = join(parent, "nc-talk");
  try {
    // Twice: the second one replaces the first.
    for (let i = 0; i < 2; i++) expect(spawnSync(join(import.meta.dir, "package.sh"), [dest], { encoding: "utf8" }).status).toBe(0);
    const agent = JSON.parse(readFileSync(join(dest, "agent.json"), "utf8")), bundle = readFileSync(join(dest, "nc-talk.js"), "utf8");
    expect(agent.command).toBe("./nc-talk.js");
    expect(bundle.startsWith("#!/usr/bin/env bun\n")).toBe(true);
    expect(bundle).not.toMatch(/from\s+["']\.\.\//);
    expect(bundle).not.toContain("internal/version/VERSION");
    expect(bundle).toContain(`version: ${JSON.stringify(agent.version)},`);
    for (const part of ["class Subscriptions", "admission_refused", "filter_invalid", "class TalkRouter"]) expect(bundle).toContain(part);
    // The tests' server is no part of it.
    expect(bundle).not.toContain("class FakeTalk");
    for (const file of ["env.dist", "licenses/NOTICE.md"]) expect(existsSync(join(dest, file))).toBe(true);
    expect(statSync(dest).mode & 0o777).toBe(0o755);
    expect(statSync(join(dest, "nc-talk.js")).mode & 0o777).toBe(0o755);
    expect(existsSync(`${dest}.old`)).toBe(false);
    const run = spawnSync("bun", [join(dest, "nc-talk.js")], { cwd: parent, encoding: "utf8", env: { PATH: process.env.PATH! } });
    expect([run.status, run.stderr.trim()]).toEqual([1, "nc-talk: AGENT_BUS_NAME is not set; the agent cannot know whose secret to read"]);
  } finally { rmSync(parent, { recursive: true, force: true }); }
}, 30_000);
