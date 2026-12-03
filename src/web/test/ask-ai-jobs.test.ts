import { expect, test } from "bun:test";
import type { AskAIJob } from "../ask-ai.ts";
import { followAskAIJobs, mergeAskAIJobs } from "../client/ask-ai-jobs.ts";

const accepted: AskAIJob = {
  id: "72300000-0000-4000-8000-000000000001", owner: "alice", session: "fixture", started: 1, sequence: 1,
  question: "fixture question", state: "accepted",
};
const preview: AskAIJob = { ...accepted, sequence: 4, state: "progress", preview: "The whole preview so far." };

test("the latest whole preview wins over an older snapshot and duplicate updates", () => {
  const stale = { ...preview, sequence: 2, preview: "stale preview" };
  const duplicate = { ...preview, preview: "different bytes at the same sequence" };
  expect(mergeAskAIJobs([preview], [stale, duplicate]), "an older snapshot must not replace a newer whole preview").toEqual([preview]);
  const final = { ...accepted, sequence: 8, state: "answer", message: "Whole answer." };
  expect(mergeAskAIJobs([preview], [final, preview])).toEqual([final]);
});

test("subscribe first, then recover on a new subscription without a second snapshot or submission", async () => {
  const calls: string[] = [];
  const stop = new AbortController();
  const final: AskAIJob = { ...accepted, sequence: 8, state: "answer", message: "Whole answer." };
  const statuses: string[] = [];
  let view: AskAIJob[] = [];
  let watches = 0;
  const ndjson = (rows: AskAIJob[]) => new Response(rows.map(job => JSON.stringify({ state: "job", job }) + "\n").join(""), {
    headers: { "Content-Type": "application/x-ndjson" },
  });
  await followAskAIJobs(async fields => {
    calls.push(fields.action!);
    if (fields.action === "jobs") return Response.json({ state: "jobs", jobs: [accepted] });
    expect(fields.action).toBe("watch-job");
    return ++watches === 1 ? ndjson([accepted, preview]) : ndjson([final, preview]);
  }, stop.signal, rows => {
    view = mergeAskAIJobs(view, rows);
    if (statuses.at(-1) !== view[0]!.state) statuses.push(view[0]!.state);
    if (view[0]!.state === "answer") stop.abort();
  }, () => {});
  expect(calls, "the first subscription must precede the snapshot").toEqual(["watch-job", "jobs", "watch-job"]);
  expect(statuses).toEqual(["accepted", "progress", "answer"]);
  expect(view).toEqual([final]);
}, 4000);

test("an idle Ask AI panel reads its initial snapshot and stops the subscription", async () => {
  const actions: string[] = [];
  const controller = new AbortController();
  await followAskAIJobs(async fields => {
    actions.push(fields.action!);
    if (fields.action === "jobs") return Response.json({ state: "jobs", jobs: [] });
    return new Response('{"state":"watching"}\n', { headers: { "Content-Type": "application/x-ndjson" } });
  }, controller.signal, () => {}, () => {});
  expect(actions).toEqual(["watch-job", "jobs"]);
}, 2000);
