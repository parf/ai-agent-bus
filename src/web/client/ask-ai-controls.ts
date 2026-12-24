import { isAskAIRuntime, type AskAIRuntime } from "../ask-ai-runtime.ts";

// Reset can also start a session after a failure. The runner may need to
// retire the failed start before it can open a fresh session.
export function askAIControls(state: string | undefined, hasStarted: boolean): string[] {
  if (state === "ready") return ["compact", "reset"];
  if (state === "failed") return [hasStarted ? "reset" : "open"];
  return [];
}

export function askAIControlFields(action: string, runtime: string, enabled: readonly AskAIRuntime[]): Record<string, string> | undefined {
  if (action === "compact") return { action };
  if (action !== "open" && action !== "reset") return undefined;
  if (runtime === "") return { action };
  if (isAskAIRuntime(runtime) && enabled.includes(runtime)) return { action, runtime };
}

// A key in the question box sends it on Ctrl+Enter, or Cmd+Enter on macOS;
// plain Enter stays a newline, and Enter that ends an IME composition is not
// a send.
export function askAISendsOn(key: { key: string; ctrlKey: boolean; metaKey: boolean; isComposing?: boolean }, mac: boolean): boolean {
  if (key.key !== "Enter" || key.isComposing) return false;
  return key.ctrlKey || (mac && key.metaKey);
}

// The `a` key opens Ask AI from anywhere in the Web Face: alone, outside a
// field being typed in, and not as the second key of a `g` chord (`g a`).
export function askAIOpensOn(key: { key: string; ctrlKey: boolean; metaKey: boolean; altKey: boolean; shiftKey: boolean }, typing: boolean, chord: boolean): boolean {
  return key.key === "a" && !typing && !chord && !key.ctrlKey && !key.metaKey && !key.altKey && !key.shiftKey;
}

// A key pressed inside an open help popup belongs to that popup (its Copy
// button, its Compact button), not to the page's shortcuts.
export const HELP_POPUP_OPEN = ".context-help:popover-open";
export function askAIKeyInHelp(target: { closest(selector: string): unknown } | null): boolean {
  return !!target?.closest(HELP_POPUP_OPEN);
}

// The question box is always shown and takes text only while the session is ready.
export function askAITakesQuestions(state: string | undefined): boolean {
  return state === "ready";
}

// A live update follows the newest message only when the person is already
// at the bottom of the thread, not while they read further up.
export function askAIAtNewest(area: { scrollTop: number; scrollHeight: number; clientHeight: number }): boolean {
  return area.scrollHeight - area.scrollTop - area.clientHeight <= 8;
}

// A turn has no time limit. Past this without an answer, the thread says so and what the person can do; nothing fails.
export const ASK_AI_NO_ANSWER_MS = 90_000;
const NO_ANSWER = "No answer yet. The AI may still be working. You can wait, or select Stop this question.";

/** What a restart costs, said before it: the conversation always, and the question the AI is still working on. */
export function askAIRestartWarning(working: boolean): string {
  return working
    ? "The AI is still working on a question. A restart ends it and this conversation. To keep the conversation, select Stop this question instead."
    : "A restart ends this conversation: the AI will remember nothing of it.";
}

/** Who a post is from: the AI, by itself and not in answer to a question. */
export const ASK_AI_POSTED = "Message from Ask AI";

/** How often an open panel asks for the session's state, which also names a new post. */
export const ASK_AI_VISIBLE_POLL_MS = 5_000;
export const ASK_AI_HIDDEN_POLL_MS = 15_000;
const RETRY_MS = [5_000, 10_000, 20_000, 30_000];

/** The wait before the next status check. After failures in a row it grows, so a page that is down is not flooded,
 *  and is up to a fifth shorter or longer, so many open panels do not all ask in the second it comes back. */
export function askAIPollWait(failures: number, hidden: boolean, chance: () => number = Math.random): number {
  if (!failures) return hidden ? ASK_AI_HIDDEN_POLL_MS : ASK_AI_VISIBLE_POLL_MS;
  const wait = hidden ? RETRY_MS.at(-1)! : RETRY_MS[Math.min(failures, RETRY_MS.length) - 1]!;
  return Math.round(wait * (0.8 + 0.4 * chance()));
}

/** How old a question must be before a runner that does not know it means that it never arrived. */
export const ASK_AI_ARRIVAL_MS = 5_000;

export interface AskAILine { who: "You" | "Ask AI" | typeof ASK_AI_POSTED | ""; text: string; at?: number }

// A bubble's header time, as "07:31 PM".
export function askAIClock(ms: number): string {
  return new Date(ms).toLocaleTimeString("en-US", { hour: "2-digit", minute: "2-digit" });
}

// The thread, oldest first: each question and what came of it. A line marks
// where a new session began, since the CLI remembers nothing of an ended one.
export function askAIThread(jobs: readonly { session?: string; question: string; state: string; started?: number; message?: string }[],
  now = Date.now(), posts: readonly { time: number; text: string }[] = []): AskAILine[] {
  const lines: AskAILine[] = [];
  let session: string | undefined;
  let next = 0;
  // A post stands by its time between the exchanges, never inside one.
  const postsBefore = (time: number) => {
    for (; next < posts.length && posts[next]!.time < time; next++) lines.push({ who: ASK_AI_POSTED, text: posts[next]!.text, at: posts[next]!.time });
  };
  for (const job of jobs) {
    if (job.started !== undefined) postsBefore(job.started);
    if (session !== undefined && job.session !== undefined && job.session !== session) lines.push({ who: "", text: "New session" });
    session = job.session ?? session;
    lines.push({ who: "You", text: job.question, at: job.started });
    const working = job.state === "accepted";
    // The job records when the question was asked; the answer's header shows that time.
    lines.push({ who: "Ask AI", text: working ? (job.started !== undefined && now - job.started >= ASK_AI_NO_ANSWER_MS ? NO_ANSWER : "Working…") : job.message ?? "", at: job.started });
  }
  postsBefore(Infinity);
  return lines;
}
