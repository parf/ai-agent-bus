import { expect, test } from "bun:test";
import { callAgent, type BusCall } from "../agent-call.ts";

// A daemon that never answers: each request ends only at its own timeout.
const silent: BusCall = (_m, _p, o) => new Promise((_, reject) => setTimeout(() => reject(new Error("timed out")), o?.timeoutMs ?? 120_000));

test("a call's deadline bounds its send, even with no signal", async () => {
  const t = Date.now();
  await expect(callAgent(silent, "#x", "{}", 60_000, undefined, { deadline: t + 200 })).rejects.toThrow("timed out");
  expect(Date.now() - t).toBeLessThan(1000);
});

test("a call's deadline bounds its wait for the answer", async () => {
  const t = Date.now();
  const sent: BusCall = (_m, path, o) => path === "/send" ? Promise.resolve(undefined as any) : silent(_m, path, o);
  expect(await callAgent(sent, "#x", "{}", 60_000, undefined, { deadline: t + 200 })).toEqual({ kind: "lost", why: "the daemon did not answer" });
  expect(Date.now() - t).toBeLessThan(1000);
});
