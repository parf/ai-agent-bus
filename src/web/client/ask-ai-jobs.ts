import type { AskAIJob, AskAIReply } from "../ask-ai.ts";

export type AskAIPost = (fields: Record<string, string>, signal?: AbortSignal) => Promise<Response>;

export function mergeAskAIJobs(current: readonly AskAIJob[], updates: readonly AskAIJob[]): AskAIJob[] {
  const latest = new Map(current.map(job => [job.id, job]));
  for (const job of updates) {
    if (job.sequence > (latest.get(job.id)?.sequence ?? 0)) latest.set(job.id, job);
  }
  return [...latest.values()].sort((a, b) => a.started - b.started).slice(-6);
}

export function newAskAIJobID(): string {
  const id = crypto.getRandomValues(new Uint8Array(16));
  id[6] = (id[6]! & 0x0f) | 0x40;
  id[8] = (id[8]! & 0x3f) | 0x80;
  const text = Array.from(id, byte => byte.toString(16).padStart(2, "0")).join("");
  return [text.slice(0, 8), text.slice(8, 12), text.slice(12, 16), text.slice(16, 20), text.slice(20)].join("-");
}

export async function followAskAIJobs(post: AskAIPost, signal: AbortSignal,
  receive: (jobs: AskAIJob[]) => void, report: (message: string) => void, submittedID = ""): Promise<void> {
  let first = !submittedID;
  let id = submittedID;
  let deadline = Date.now() + 18_000;
  let active = false;
  let wait = 750;
  while (!signal.aborted && Date.now() < deadline) {
    try {
      const response = await post({ action: "watch-job", job_id: id }, signal);
      if (!response.headers.get("content-type")?.startsWith("application/x-ndjson") || !response.body) {
        const reply = await response.json() as AskAIReply;
        if (!signal.aborted) report(reply.message ?? "Ask AI job updates are unavailable.");
        return;
      }
      const reader = response.body.pipeThrough(new TextDecoderStream()).getReader();
      try {
        let buffer = "";
        while (!signal.aborted && Date.now() < deadline) {
          const { value, done } = await reader.read();
          if (done || signal.aborted) break;
          buffer += value;
          let newline: number;
          while ((newline = buffer.indexOf("\n")) !== -1) {
            const reply = JSON.parse(buffer.slice(0, newline)) as AskAIReply;
            buffer = buffer.slice(newline + 1);
            if (reply.state === "disabled" || reply.state === "failed") {
              report(reply.message ?? "Ask AI job updates are unavailable.");
              if (reply.state === "disabled" || reply.message === "Sign in to use Ask AI.") return;
              // Reconnect to the subscription. The latest whole job will catch up.
              break;
            }
            if (first) {
              first = false;
              // The runner answered the subscription before this initial read.
              // The two responses may arrive out of order.
              void post({ action: "jobs" }, signal)
                .then(response => response.json() as Promise<AskAIReply>)
                .then(snapshot => {
                  if (!signal.aborted && snapshot.jobs) receive(snapshot.jobs);
                }).catch(() => {});
            }
            wait = 750;
            report("");
            if (reply.job) {
              receive([reply.job]);
              id = reply.job.id;
              if (reply.job.state !== "accepted" && reply.job.state !== "progress") return;
              if (!active) {
                active = true;
                // The runner bounds the turn to 90 seconds. Stop polling if a
                // long outage or eviction keeps it from reporting the result.
                deadline = Date.now() + 120_000;
              }
            } else if (!id && reply.state === "watching") {
              return;
            }
          }
          if (buffer.length > 128_000) throw new Error("Invalid Ask AI job update");
        }
      } finally {
        await reader.cancel().catch(() => {});
        reader.releaseLock();
      }
    } catch {
      if (!signal.aborted) report("Reconnecting to Ask AI job updates…");
    }
    if (!signal.aborted) {
      await new Promise(resolve => setTimeout(resolve, wait));
      wait = Math.min(5000, wait * 2);
    }
  }
  if (!signal.aborted) report("Ask AI could not finish receiving updates. Reopen the panel to check the saved job.");
}
