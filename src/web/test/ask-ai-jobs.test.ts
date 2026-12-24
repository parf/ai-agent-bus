import { expect, test } from "bun:test";
import type { AskAIJob } from "../ask-ai.ts";
import { followAskAIJob, mergeAskAIJobs } from "../client/ask-ai-jobs.ts";

const accepted: AskAIJob = {
  id: "72300000-0000-4000-8000-000000000001", owner: "alice", session: "fixture", started: 1, sequence: 1,
  question: "fixture question", state: "accepted",
};
const working: AskAIJob = { ...accepted, sequence: 4 };

test("the latest update wins over an older snapshot and duplicate updates", () => {
  const stale = { ...accepted, sequence: 2 };
  const duplicate = { ...working, state: "failed", message: "different bytes at the same sequence" };
  expect(mergeAskAIJobs([working], [stale, duplicate]), "an older snapshot must not replace a newer update").toEqual([working]);
  const final = { ...accepted, sequence: 8, state: "answer", message: "Whole answer." };
  expect(mergeAskAIJobs([working], [final, working])).toEqual([final]);
});

const line = (reply: object) => JSON.stringify(reply) + "\n";
const ndjson = (body: string | ReadableStream) => new Response(body, { headers: { "content-type": "application/x-ndjson" } });
const follow = async (answer: () => Response | Promise<Response>, silentMs?: number, signal = new AbortController().signal) => {
  const heard: (AskAIJob | undefined)[] = [];
  return { end: await followAskAIJob(async () => answer(), accepted.id, signal, job => heard.push(job), silentMs), heard };
};

test("a subscription passes every good line on and says how it ended, and asks only once", async () => {
  expect(await follow(() => ndjson(line({ state: "watching" }) + line({ state: "job", job: accepted }) + line({ state: "job", job: working }))))
    .toEqual({ end: { failed: false }, heard: [undefined, accepted, working] });
  // A no ends it, whatever came before; so does a reply that is none.
  const no = { failed: true, message: "The runner did not answer." };
  expect((await follow(() => ndjson(line({ state: "job", job: accepted }) + line({ state: "failed", message: no.message }) + line({ state: "watching" }))))).toEqual({ end: no, heard: [accepted] });
  expect((await follow(() => Response.json({ state: "failed", message: no.message }))).end).toEqual(no);
  expect((await follow(() => ndjson(line({ state: "disabled" })))).end).toEqual({ failed: true, message: "Ask AI job updates are unavailable." });
  for (const bad of [() => { throw new TypeError("Failed to fetch"); }, () => new Response("<h1>502</h1>", { status: 502 }), () => ndjson(""), () => ndjson("{\n"), () => ndjson("x".repeat(130_000))]) {
    expect((await follow(bad)).end).toEqual({ failed: true });
  }
});

test("a subscription that falls silent ends, and one that speaks goes on for as long as the AI works", async () => {
  let cancelled = 0;
  const silent = () => ndjson(new ReadableStream({ start(c) { c.enqueue(new TextEncoder().encode(line({ state: "watching" }))); }, cancel() { cancelled++; } }));
  expect(await follow(silent, 20)).toEqual({ end: { failed: false }, heard: [undefined] });
  expect(cancelled).toBe(1);
  const hangs = followAskAIJob((_, signal) => new Promise((_, reject) => signal!.addEventListener("abort", () => reject(signal!.reason))), accepted.id, new AbortController().signal, () => {}, 20);
  expect(await hangs).toEqual({ failed: false });
  let n = 0;
  const slow = () => ndjson(new ReadableStream({ async pull(c) {
    await Bun.sleep(15);
    if (++n > 6) c.close();
    else c.enqueue(new TextEncoder().encode(line({ state: "watching" })));
  } }));
  expect((await follow(slow, 60)).heard).toHaveLength(6);
  // The panel's own stop ends it at once.
  const stop = new AbortController();
  setTimeout(() => stop.abort(), 10);
  expect((await follow(silent, 10_000, stop.signal)).end).toEqual({ failed: false });
}, 3000);
