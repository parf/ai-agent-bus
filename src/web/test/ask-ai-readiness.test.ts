import { expect, test } from "bun:test";
import type { AskAIReply } from "../ask-ai.ts";
import { ASK_AI_CHECK_MS, ASK_AI_START_TIMEOUT, ASK_AI_START_WAIT_MS, checkAskAIReadiness } from "../client/ask-ai-readiness.ts";

function clock() {
  let t = 0;
  return { now: () => t, sleep: async (ms: number) => { t += ms; } };
}

test("a check without an answer blames neither the runner nor its session", async () => {
  const replies: AskAIReply[] = [];
  await checkAskAIReadiness(false, reply => replies.push(reply), new AbortController().signal, async () => {
    throw new Error("fixture connection failure");
  });
  expect(replies).toEqual([{ state: "unreachable", message: "This page cannot reach Agent Bus. Trying again…" }]);
});

test("a check has a deadline: it aborts the request, and the late answer changes nothing", async () => {
  for (const slow of ["status", "renew"]) {
    const replies: AskAIReply[] = [], aborted: string[] = [];
    let late = () => {};
    await checkAskAIReadiness(true, reply => replies.push(reply), new AbortController().signal, ({ action }, signal) => action !== slow
      ? Promise.resolve({ state: "ready" }) : new Promise((resolve, reject) => {
        late = () => resolve({ state: "ready" });
        signal!.addEventListener("abort", () => { aborted.push(action!); reject(signal!.reason); });
      }), undefined, undefined, undefined, 20);
    late();
    await Bun.sleep(5);
    expect(aborted).toEqual([slow]);
    expect(replies.map(reply => reply.state)).toEqual(["unreachable"]);
  }
  expect(ASK_AI_CHECK_MS).toBe(20_000);
});

// The runner bounds its own start and then says why it failed: the panel must
// still be following when it does, and show that reason, never wait forever.
test("the panel shows the runner's own reason for a start that failed after a long wait", async () => {
  const replies: AskAIReply[] = [];
  let calls = 0;
  const { now, sleep } = clock();
  const runnerBound = 130_000;
  const ask = async () => {
    calls++;
    return now() < runnerBound ? { state: "starting" } as AskAIReply
      : { state: "failed", message: "Your Claude Code session did not connect to Ask AI." } as AskAIReply;
  };
  await checkAskAIReadiness(false, r => replies.push(r), new AbortController().signal, ask, ASK_AI_START_WAIT_MS, now, sleep);
  expect(replies.at(-1)).toEqual({ state: "failed", message: "Your Claude Code session did not connect to Ask AI." });
  expect(replies[1]!.message).toMatch(/^Waiting for Ask AI to start… \d+ s$/);
  expect(calls).toBeGreaterThan(1);
});

test("a runner that answers starting forever ends in a bounded failure", async () => {
  const replies: AskAIReply[] = [];
  const { now, sleep } = clock();
  await checkAskAIReadiness(false, r => replies.push(r), new AbortController().signal, async () => ({ state: "starting" }) as AskAIReply, ASK_AI_START_WAIT_MS, now, sleep);
  expect(replies.at(-1)).toEqual({ state: "failed", message: ASK_AI_START_TIMEOUT });
  expect(now()).toBeLessThanOrEqual(ASK_AI_START_WAIT_MS + 750);
});

// A session waiting for the person to sign in shows where to sign in, and is
// followed past the panel's deadline until the runner says how it went.
test("a start waiting at Claude's sign-in is followed until it is ready", async () => {
  const replies: AskAIReply[] = [];
  const { now, sleep } = clock();
  const waiting = { state: "starting", login: "Sign-in required", message: "Sign in to Claude: run `agent-bus cli` in a terminal" } as AskAIReply;
  const ask = async () => now() < 300_000 ? waiting : { state: "ready" } as AskAIReply;
  await checkAskAIReadiness(false, r => replies.push(r), new AbortController().signal, ask, ASK_AI_START_WAIT_MS, now, sleep);
  expect(replies[0]).toEqual(waiting);
  expect(replies.at(-1)).toEqual({ state: "ready" });
});
