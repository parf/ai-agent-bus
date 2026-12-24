import type { AskAIReply as Reply } from "../ask-ai.ts";
import { ASK_AI_ARRIVAL_MS, askAIPollWait } from "./ask-ai-controls.ts";

/** How long a panel nobody uses goes on asking about a runner that is away: every accepted request renews the web sign-in. */
export const ASK_AI_UNATTENDED_MS = 10 * 60_000;

const SOON_MS = 5_000;
const STOPPED = "This panel no longer checks. Reopen Ask AI to check again.";
const RECONNECT_MS = [750, 1_500, 3_000];

/** The words of a panel that has stopped asking: what was wrong, and how to go on. A setup link stays the last line. */
export function askAIStoppedText(message = ""): string {
  const lines = message.split("\n");
  const at = lines.length === 3 ? 1 : lines.length - 1;
  lines[at] = `${lines[at]} ${STOPPED}`.trim();
  return lines.join("\n");
}

/** A question whose answer is awaited, and when it was sent. */
export type Waiting = { id: string; time: number };

/**
 * What an open panel knows, and from that alone: what it shows, when it asks again, and when it looks up a question
 * that may not have arrived. It holds no timer and sends nothing; the panel does both. Times are in ms.
 *
 * - "ready": asked at the usual pace, which the session's own lease ends.
 * - "no page": the browser got no answer. Asked without end, since a request that is not accepted renews nothing.
 * - "runner away": the page answered for a runner that did not. Asked for ASK_AI_UNATTENDED_MS after the person's
 *   last action, then once more when they come back to the tab.
 * - "ended": the runner, or the sign-in, says no. Not asked again.
 */
export class AskAIWatch {
  #knows: "nothing" | "ready" | "no page" | "runner away" | "ended" = "nothing";
  #failures = 0;
  // Whether the runner itself gave the last answer, so it can be asked about a question.
  #answers = false;
  // The reply that the panel shows, and the last one that opened its settings.
  #shown: string | undefined;
  #alerted: string | undefined;
  #message: string | undefined;
  #acted = 0;
  #asked = -Infinity;
  #stopped = false;
  #cameBack = false;
  // Whether a waiting question must be looked up, when each request that carried one ended, and the lookups so far.
  #doubt = false;
  #sent = new Map<string, number>();
  #looking = 0;
  #lookups = 0;
  #lookAt = 0;
  // A question's updates were given up at an empty desk: nothing looks it up until the person is back.
  #gaveUp = false;

  /** The person clicked, typed or opened the panel. True: it had stopped asking, so it asks now. */
  acted(now: number): boolean {
    const stopped = this.#stopped || this.#gaveUp;
    this.#acted = now;
    this.#stopped = this.#cameBack = this.#gaveUp = false;
    if (stopped) this.#shown = undefined;
    return stopped;
  }

  /** The panel opens: nothing is known yet. It looks up a question from before by itself. */
  opened(now: number): void {
    this.acted(now);
    this.#knows = "nothing";
    this.#failures = this.#lookups = this.#lookAt = 0;
    this.#answers = false;
    this.redraw();
  }

  /** The panel shows something else now, so the next reply is shown even when it says what the last one said. */
  redraw(): void { this.#shown = this.#alerted = undefined; }

  /** A status request starts. */
  asks(now: number): void { this.#asked = now; }

  /** A click got no answer: what came of it is not known. */
  unanswered(waiting: boolean): void {
    this.#knows = "no page";
    this.#answers = false;
    this.#doubt ||= waiting;
    this.redraw();
  }

  /** A status arrived. say: the new status line, if it changes; alert: it may open the settings. */
  heard(reply: Reply, waiting: boolean): { say?: string; alert: boolean } {
    const ready = reply.state === "ready", unreachable = reply.state === "unreachable";
    const key = ready ? "ready" : JSON.stringify([reply.state, reply.message, reply.login, reply.enabled_runtimes]);
    const changed = key !== this.#shown;
    this.#shown = key;
    this.#message = reply.message;
    if (changed) this.#stopped = false;
    if (reply.state !== "starting") {
      this.#knows = ready ? "ready" : unreachable ? "no page" : reply.away ? "runner away" : "ended";
      this.#failures = ready ? 0 : this.#failures + 1;
      if (!ready && waiting) this.#doubt = true;
    }
    this.#answers = !unreachable && !reply.away && reply.message !== "Sign in to use Ask AI.";
    // The same trouble opens settings once, also when the page was away in between.
    const alert = !unreachable && key !== this.#alerted;
    if (!unreachable) this.#alerted = key;
    if (ready) return { say: reply.message ?? (changed ? "" : undefined), alert };
    return changed ? { say: reply.message ?? "Waiting for Ask AI to start…", alert } : { alert: false };
  }

  /** The wait before the next status request; none when the panel asks no more. say: tell the person so. */
  next(now: number, hidden: boolean, chance?: () => number): { wait?: number; say?: string } {
    if (this.#knows === "ended") return {};
    const wait = askAIPollWait(this.#failures, hidden, chance);
    if (this.#knows !== "runner away" || this.#attended(now + wait)) return { wait };
    if (this.#stopped) return {};
    this.#stopped = true;
    return { say: askAIStoppedText(this.#message) };
  }

  /** The person's tab shows again: 0 to ask now, a short wait when that was only just done, or nothing to change. */
  back(now: number): number | undefined {
    if (this.#knows !== "no page" && this.#knows !== "runner away") return undefined;
    if (this.#knows === "runner away" && (this.#stopped || !this.#attended(now))) {
      if (this.#cameBack) return undefined;
      this.#cameBack = true;
      return 0;
    }
    return Math.max(0, this.#asked + SOON_MS - now);
  }

  /** A question is on its way. */
  sending(id: string): void { this.#sent.set(id, Infinity); }

  /** Its request ended. doubt: nothing says whether the runner has it. */
  sent(id: string, now: number, doubt: boolean): void {
    this.#sent.set(id, now);
    this.#doubt ||= doubt;
  }

  /** Whether a question the runner does not know may still reach it. */
  arriving({ id, time }: Waiting, now: number): boolean {
    return now < Math.max(time, this.#sent.get(id) ?? 0) + ASK_AI_ARRIVAL_MS;
  }

  /** The wait before the waiting questions are looked up; none while there is no reason, or nobody to ask. */
  lookUpIn(waiting: readonly Waiting[], now: number): number | undefined {
    if (!waiting.length) this.#doubt = false;
    if (!this.#doubt || !this.#answers || this.#looking || this.#gaveUp) return undefined;
    const due = Math.max(now, this.#lookAt, ...waiting.map(row => Math.max(row.time, this.#sent.get(row.id) ?? 0) + ASK_AI_ARRIVAL_MS));
    // A read that keeps failing is a request like any other: not for hours at an empty desk.
    return due === Infinity || this.#lookups && !this.#attended(due) ? undefined : due - now;
  }

  looking(): void { this.#looking++; }

  /** done: every question is found or lost; early: one may still arrive; failed: no list came; cut off: another took over. */
  looked(result: "done" | "early" | "failed" | "cut off", now: number): void {
    this.#looking--;
    if (result === "cut off") return;
    this.#doubt = result !== "done";
    this.#lookups = result === "failed" ? this.#lookups + 1 : 0;
    this.#lookAt = result === "failed" ? now + askAIPollWait(this.#lookups, false) : 0;
  }

  /** The wait before a question's updates are asked for again, after failures in a row. answered: the page did
   *  answer, so the request renewed the sign-in. None: stop, until the person's next action has it looked up. */
  reconnectIn(failures: number, answered: boolean, now: number, hidden: boolean, chance?: () => number): number | undefined {
    const wait = RECONNECT_MS[Math.max(failures, 1) - 1] ?? askAIPollWait(failures - RECONNECT_MS.length, hidden, chance);
    if (!failures || !answered || this.#attended(now + wait)) return wait;
    this.#doubt = this.#gaveUp = true;
    return undefined;
  }

  #attended(at: number): boolean { return at <= this.#acted + ASK_AI_UNATTENDED_MS; }
}
