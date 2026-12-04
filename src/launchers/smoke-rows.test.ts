import { afterAll, expect, test } from "bun:test";
import { mkdirSync, mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { join, resolve } from "node:path";
import { failureReport, registeredName, rowsOf } from "./smoke-rows.ts";

// J193: a runtime that stops before registering leaves the launcher smoke a
// clear FAIL with its reason in the log, never a crash on a nameless send.
const scratch = resolve(import.meta.dir, "../../tmp");
mkdirSync(scratch, { recursive: true });
const dir = mkdtempSync(join(scratch, "smoke-rows-"));
afterAll(() => rmSync(dir, { recursive: true, force: true }));

test("a run with no identity row has no registered name, so the rename block is skipped", () => {
  expect(registeredName(rowsOf('{"kind":"argv","data":[]}\n{"kind":"server-ready","pid":1}\n'))).toBeUndefined();
  expect(registeredName(rowsOf('{"kind":"identity","data":{"name":""}}\n'))).toBeUndefined();
  expect(registeredName([])).toBeUndefined();
  expect(registeredName(rowsOf('{"kind":"argv","data":[]}\n{"kind":"identity","data":{"name":"#codex/named-session@srv1"}}\n'))).toBe("#codex/named-session@srv1");
});

test("a failed start reports its exit code, terminal output and the tail of every startup log", () => {
  const runs = join(dir, "runs");
  mkdirSync(runs);
  writeFileSync(join(runs, "codex-AB-app-server.log"), Array.from({ length: 50 }, (_, i) => `line ${i}`).join("\n") + "\nYou've hit your usage limit. Try again at 3:00 PM.\n");
  writeFileSync(join(runs, "notes.txt"), "not a log\n");
  const report = failureReport("codex", 1, "port 35363 is held by another process; not sending credentials\n", runs);
  expect(report).toContain("codex exited with code 1");
  expect(report).toContain("port 35363 is held by another process");
  expect(report).toContain("codex startup log codex-AB-app-server.log (last 40 lines):");
  expect(report).toContain("You've hit your usage limit");
  expect(report).toContain("line 49");
  expect(report).not.toContain("line 10\n");
  expect(report).not.toContain("not a log");
});

test("a failed start with no startup log says so", () => {
  const report = failureReport("codex", null, "", join(dir, "missing"));
  expect(report).toContain("codex exited with code null");
  expect(report).toContain("(none)");
  expect(report).toContain(`codex left no startup log in ${join(dir, "missing")}`);
});
