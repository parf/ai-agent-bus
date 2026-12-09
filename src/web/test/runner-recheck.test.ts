import { expect, test } from "bun:test";
import { RECHECK_DELAYS, recheckAgentState } from "../client/runner-recheck.ts";

const sleeper = () => { const slept: number[] = []; return { slept, sleep: async (ms: number) => { slept.push(ms); } }; };

test("RW17 a recheck reads until the agent settles, at 2, 4 and 8 s, and stops there", async () => {
  const answers = ["starting", "starting", "settled"], shown: string[] = [];
  const { slept, sleep } = sleeper();
  const end = await recheckAgentState(async () => answers.shift()!, f => { shown.push(f); return f === "settled"; }, new AbortController().signal, sleep);
  expect(end).toBe("settled");
  expect(shown).toEqual(["starting", "starting", "settled"]);
  expect(slept).toEqual([2000, 4000, 8000]);
});

test("RW17 a recheck gives up after about 30 s, and a failed read is only skipped", async () => {
  let reads = 0;
  const { slept, sleep } = sleeper();
  const end = await recheckAgentState(async () => { if (++reads === 2) throw new Error("fixture"); return "starting"; }, () => false, new AbortController().signal, sleep);
  expect(end).toBe("unsettled");
  expect(reads).toBe(RECHECK_DELAYS.length);
  expect(slept.reduce((a, b) => a + b)).toBe(30_000);
});

// The tab hidden, the page left or another form sent: nothing more is read,
// and an answer already on its way is never shown over what came after.
test("RW17 a stopped recheck reads nothing more and never shows a late answer", async () => {
  const stop = new AbortController(), shown: string[] = [];
  let reads = 0;
  const end = await recheckAgentState(async () => { reads++; stop.abort(); return "late"; }, f => { shown.push(f); return false; }, stop.signal, async () => {});
  expect(end).toBe("stopped");
  expect(reads).toBe(1);
  expect(shown).toEqual([]);
  const before = new AbortController();
  before.abort();
  expect(await recheckAgentState(async () => { reads++; return "x"; }, () => true, before.signal, async () => {})).toBe("stopped");
  expect(reads).toBe(1);
});
