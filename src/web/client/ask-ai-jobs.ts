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

/** How long a subscription may say nothing. The Web Face sends a line at least every 12 s. */
export const ASK_AI_SILENT_MS = 25_000;

/** How a subscription ended. failed: the last word was a no, with its message, or there was no usable word at all. */
export type AskAIFollowEnd = { failed: boolean; message?: string };

/**
 * One subscription to a question's updates, from its first line to its last. It decides nothing: heard gets every good
 * line, and what follows the end is AskAIWatch's to say. One that falls silent has ended as well, such as behind a
 * proxy that keeps the lines back.
 */
export async function followAskAIJob(post: AskAIPost, id: string, signal: AbortSignal,
  heard: (job?: AskAIJob) => void, silentMs = ASK_AI_SILENT_MS): Promise<AskAIFollowEnd> {
  const silence = new AbortController();
  let timer: ReturnType<typeof setTimeout> | undefined;
  const wait = () => { clearTimeout(timer); timer = setTimeout(() => silence.abort(), silentMs); };
  const no = (reply: AskAIReply): AskAIFollowEnd => ({ failed: true, message: reply.message ?? "Ask AI job updates are unavailable." });
  let good = false;
  wait();
  try {
    const response = await post({ action: "watch-job", job_id: id }, AbortSignal.any([signal, silence.signal]));
    if (!response.headers.get("content-type")?.startsWith("application/x-ndjson") || !response.body) {
      return no(await response.json() as AskAIReply);
    }
    const reader = response.body.pipeThrough(new TextDecoderStream()).getReader();
    const cancel = () => void reader.cancel().catch(() => {});
    silence.signal.addEventListener("abort", cancel);
    signal.addEventListener("abort", cancel);
    try {
      let buffer = "";
      while (true) {
        const { value, done } = await reader.read();
        if (done || signal.aborted) return { failed: !good && !silence.signal.aborted };
        wait();
        buffer += value;
        let newline: number;
        while ((newline = buffer.indexOf("\n")) !== -1) {
          const reply = JSON.parse(buffer.slice(0, newline)) as AskAIReply;
          buffer = buffer.slice(newline + 1);
          if (reply.state === "disabled" || reply.state === "failed") return no(reply);
          good = true;
          heard(reply.job);
          if (signal.aborted) return { failed: false };
        }
        if (buffer.length > 128_000) return { failed: true };
      }
    } finally {
      signal.removeEventListener("abort", cancel);
      cancel();
    }
  } catch {
    return { failed: !silence.signal.aborted };
  } finally {
    clearTimeout(timer);
  }
}
