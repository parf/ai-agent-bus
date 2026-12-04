import { isAskAIRuntime, type AskAIRuntime } from "../ask-ai-runtime.ts";

// Start opens a session. Start again retires the earlier one, including a
// survivor the runner found after trying to start.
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

export interface AskAILine { who: "You" | "Ask AI" | ""; text: string; at?: number }

// A bubble's header time, as "07:31 PM".
export function askAIClock(ms: number): string {
  return new Date(ms).toLocaleTimeString("en-US", { hour: "2-digit", minute: "2-digit" });
}

// The thread, oldest first: each question and what came of it. A line marks
// where a new session began, since the CLI remembers nothing of an ended one.
export function askAIThread(jobs: readonly { session?: string; question: string; state: string; started?: number; message?: string }[]): AskAILine[] {
  const lines: AskAILine[] = [];
  let session: string | undefined;
  for (const job of jobs) {
    if (session !== undefined && job.session !== undefined && job.session !== session) lines.push({ who: "", text: "New session" });
    session = job.session ?? session;
    lines.push({ who: "You", text: job.question, at: job.started });
    const working = job.state === "accepted" || job.state === "progress";
    // The job records when the question was asked; the answer's header shows that time.
    lines.push({ who: "Ask AI", text: working ? "Working…" : job.message ?? "", at: job.started });
  }
  return lines;
}
