import type { AskAIReply as Reply } from "../ask-ai.ts";

/**
 * How long the panel follows a start. The runner bounds its own start: the
 * sign-in check (10 s), the session's connection (30 s) and its first ready
 * (90 s), each ending in a failure that names why. The panel waits past that,
 * so the runner's own reason reaches it; the panel's own deadline is only for
 * a runner that never answers at all.
 */
export const ASK_AI_START_WAIT_MS = 150_000;

/** How long one status request may take. The Web Face itself waits 5 s for the runner. */
export const ASK_AI_CHECK_MS = 20_000;

/** The browser got no answer: it says nothing about the runner or its session. */
export const ASK_AI_UNREACHABLE = "This page cannot reach Agent Bus.";

/** The panel's line while a start runs: what it waits on, and for how long. */
export function askAIStartingText(elapsedMs: number): string {
  return `Waiting for Ask AI to start… ${Math.floor(elapsedMs / 1000)} s`;
}

export const ASK_AI_START_TIMEOUT = "Ask AI did not start within 150 s and the runner gave no reason. Reopen Ask AI to check again.";

/**
 * Follows the runner's state until it is no longer starting, showing each
 * reply: a failure carries the runner's own reason to the panel. A start the
 * runner still calls starting after the deadline is shown as failed. A request
 * without an answer ends it as "unreachable", which is the panel's own state.
 */
export async function checkAskAIReadiness(renewLive: boolean, update: (reply: Reply) => void, signal: AbortSignal,
  ask: (fields: Record<string, string>, signal?: AbortSignal) => Promise<Reply>,
  waitMs = ASK_AI_START_WAIT_MS, now: () => number = Date.now, sleep = (ms: number) => new Promise(resolve => setTimeout(resolve, ms)), checkMs = ASK_AI_CHECK_MS) {
  const started = now();
  // Past its deadline a request is aborted, so its answer can never arrive late.
  const check = (action: string) => ask({ action }, AbortSignal.any([signal, AbortSignal.timeout(checkMs)]));
  try {
    while (!signal.aborted) {
      let reply = await check("status");
      if (signal.aborted) return;
      // Renew can only extend a ready session, even if it stopped after status.
      if (renewLive && reply.state === "ready") reply = await check("renew");
      renewLive = false;
      if (signal.aborted) return;
      if (reply.state === "starting" && !reply.message) reply = { ...reply, message: askAIStartingText(now() - started) };
      update(reply);
      if (reply.state !== "starting") return;
      // A session waiting for the person to sign in is followed as long as the runner waits.
      if (now() - started >= waitMs && reply.login !== "Sign-in required") break;
      await sleep(750);
    }
  } catch {
    if (!signal.aborted) update({ state: "unreachable", message: `${ASK_AI_UNREACHABLE} Trying again…` });
    return;
  }
  if (!signal.aborted) update({ state: "failed", message: ASK_AI_START_TIMEOUT });
}
