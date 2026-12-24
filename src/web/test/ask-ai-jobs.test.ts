import { expect, test } from "bun:test";
import type { AskAIJob } from "../ask-ai.ts";
import { followAskAIJobs, mergeAskAIJobs } from "../client/ask-ai-jobs.ts";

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
    return ++watches === 1 ? ndjson([accepted, working]) : ndjson([final, working]);
  }, stop.signal, rows => {
    view = mergeAskAIJobs(view, rows);
    if (statuses.at(-1) !== view[0]!.state) statuses.push(view[0]!.state);
    if (view[0]!.state === "answer") stop.abort();
  }, () => {});
  expect(calls, "the first subscription must precede the snapshot").toEqual(["watch-job", "jobs", "watch-job"]);
  expect(statuses).toEqual(["accepted", "answer"]);
  expect(view).toEqual([final]);
}, 4000);

test("the panel follows a question for as long as it runs", async () => {
  const stop = new AbortController(), reports: string[] = [];
  const real = Date.now;
  let watches = 0, seen: AskAIJob | undefined;
  try {
    await followAskAIJobs(async fields => {
      if (fields.action === "jobs") return Response.json({ state: "jobs", jobs: [] });
      // An hour passes between the first update and the answer.
      if (++watches === 2) { const at = real(); Date.now = () => at + 3_600_000; }
      const job = watches < 3 ? { ...accepted, sequence: watches } : { ...accepted, sequence: 9, state: "answer", message: "Late." };
      return new Response(JSON.stringify({ state: "job", job }) + "\n", { headers: { "content-type": "application/x-ndjson" } });
    }, stop.signal, rows => { seen = rows[0]; }, message => { if (message) reports.push(message); }, accepted.id);
  } finally { Date.now = real; }
  expect(seen).toMatchObject({ state: "answer", message: "Late." });
  expect(reports).toEqual([]);
}, 8000);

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

test("the panel's own waits decide when updates are asked for again, and when no more", async () => {
  const lines = (text: string) => new Response(text, { headers: { "content-type": "application/x-ndjson" } });
  const failed = '{"state":"failed","message":"The runner did not answer."}\n';
  const answers = [undefined, failed, failed, JSON.stringify({ state: "job", job: accepted }) + "\n", failed, undefined, failed];
  const asked: [number, boolean][] = [], reports: string[] = [];
  let watches = 0;
  await followAskAIJobs(async fields => {
    if (fields.action === "jobs") return Response.json({ state: "jobs", jobs: [] });
    const answer = answers[watches++];
    if (answer === undefined) throw new TypeError("Failed to fetch");
    return lines(answer);
  }, new AbortController().signal, () => {}, message => reports.push(message), accepted.id,
  (failures, answered) => { asked.push([failures, answered]); return asked.length < answers.length ? 0 : undefined; });
  // Failures in a row, and whether the page answered: the good update in between starts them again.
  expect(asked).toEqual([[1, false], [2, true], [3, true], [0, true], [1, true], [2, false], [3, true]]);
  expect(watches).toBe(answers.length);
  expect(reports.at(-1)).toBe("Ask AI job updates are unavailable. This panel no longer checks. Reopen Ask AI to check again.");
}, 2000);
