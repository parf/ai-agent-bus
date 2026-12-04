// Catch-up on start and on each Socket Mode reconnect: for every channel with a
// subscription, deliver the messages missed since that channel's persisted
// last-delivered ts, by reading conversations.history (and conversations.replies
// for threads with new or watched roots) and feeding each one through the SAME
// intake as a live event. No history is polled on a timer: a catch-up runs only
// when run()/request() is called, on start and reconnect.
import { httpStatusOf } from "./slackapi.ts";
import type { Identity } from "./forward.ts";

export const CATCHUP_CAPS = { perChannel: 200, threads: 20, repliesPerThread: 100 };
// One history/replies page. Slack caps a page at 200 for these reads.
export const CATCHUP_PAGE = 200;
// A corrupt or very old persisted ts falls back to this window; a crash never.
export const CATCHUP_FALLBACK_MS = 24 * 60 * 60 * 1000;

/** A Slack `conversations.history`/`replies` message, only the fields the intake
 *  reads. Unknown fields are ignored; nothing is forwarded from them. */
type Msg = {
  ts?: string; text?: string; user?: string; bot_id?: string; app_id?: string;
  thread_ts?: string; subtype?: string; parent_user_id?: string;
  reply_count?: number; latest_reply?: string;
};

export type CatchupDeps = {
  /** One Slack read, one attempt (no retry). The slackWeb result, so
   *  httpStatusOf(result) gives the HTTP status and result.ok the API outcome. */
  read(method: "conversations.history" | "conversations.replies", params: Record<string, unknown>): Promise<any>;
  /** The channel ids that have at least one subscription. */
  channels(): Promise<string[]>;
  /** The persisted last-delivered ts per channel; undefined when none was ever
   *  stored (a first start: no backfill). A value that is not a ts is corrupt. */
  loadTs(): Promise<Record<string, string> | undefined>;
  /** Seed "starts now" for a subscribed channel with no mark. The per-message
   *  advance after delivery is the intake's, not the catch-up's. */
  saveTs(channel: string, ts: string): Promise<void>;
  /** The persisted tracked roots for a channel (authored by a thread-reply=
   *  author, within the lifetime), newest first. Their replies are caught up
   *  even when the root is older than the window. */
  loadRoots(channel: string): Promise<string[]>;
  /** The intake: dedup by channel+ts, deliver, advance the mark. Resolves once
   *  the event has left the pump; rejects if its delivery failed. */
  admit(event: any, eventId: string): Promise<void>;
  /** The agent's own Slack identity; catch-up does nothing until it is known. */
  identity(): Promise<Identity | undefined>;
  now?(): number;
  log(line: string): void;
};

const num = (ts: string | undefined): number => {
  const n = ts === undefined ? NaN : Number(ts);
  return Number.isFinite(n) ? n : NaN;
};
const tsOf = (ms: number): string => (ms / 1000).toFixed(6);

/** A reconnect storm must not stack catch-ups: at most one running and one
 *  pending. request() is fire-and-forget; run() awaits the current pass. */
export class Catchup {
  gaps = 0;
  private running: Promise<{ delivered: number; gaps: number }> | undefined;
  private pending = false;
  constructor(private readonly deps: CatchupDeps) {}

  /** Trigger a pass, coalesced: if one is running, mark one pending; no more. */
  request(): void {
    void this.run().catch(() => {});
  }

  run(): Promise<{ delivered: number; gaps: number }> {
    if (this.running) { this.pending = true; return this.running; }
    this.running = this.pass().finally(() => {
      this.running = undefined;
      if (this.pending) { this.pending = false; this.request(); }
    });
    return this.running;
  }

  private async pass(): Promise<{ delivered: number; gaps: number }> {
    const me = await this.deps.identity();
    if (!me) { this.deps.log("catch-up: the agent's Slack identity is unknown; nothing caught up"); return { delivered: 0, gaps: 0 }; }
    const marks = (await this.deps.loadTs()) ?? {};
    const now = (this.deps.now ?? Date.now)();
    const gaps0 = this.gaps;
    let delivered = 0;
    for (const channel of await this.deps.channels()) {
      delivered += await this.channel(channel, marks[channel], now);
    }
    return { delivered, gaps: this.gaps - gaps0 };
  }

  /** Catch one channel up. Returns how many it delivered; a short read, a cap or
   *  a delivery failure stops it and counts one gap, however many of them meet. */
  private async channel(channel: string, mark: string | undefined, now: number): Promise<number> {
    let sent = 0, gapped = false;
    const gap = (why: string) => { if (!gapped) { gapped = true; this.countGap(channel, why); } };
    const floorMs = now - CATCHUP_FALLBACK_MS;
    if (mark === undefined) { await this.deps.saveTs(channel, tsOf(now)); return sent; } // first start: no backfill
    const markNum = num(mark);
    // The window is the mark or 24 h back, whichever is newer; a corrupt mark is 24 h.
    const sinceNum = Number.isNaN(markNum) ? floorMs / 1000 : Math.max(markNum, floorMs / 1000);
    const since = tsOf(sinceNum * 1000);

    const history = await this.read("conversations.history", { channel, oldest: since, limit: CATCHUP_PAGE }, CATCHUP_CAPS.perChannel);
    if (!history) { gap("a history read error"); return sent; }

    // Tracked threads: persisted roots first (the window cannot see them), then
    // window roots with a reply newer than the floor. Overall cap 20 per channel.
    const candidates: string[] = [...await this.deps.loadRoots(channel)];
    for (const m of history.msgs) {
      const ts = m.ts ?? "";
      if (ts && (m.thread_ts === undefined || m.thread_ts === ts) && (m.reply_count ?? 0) > 0 && num(m.latest_reply) > sinceNum) candidates.push(ts);
    }
    const roots = [...new Set(candidates)];
    if (roots.length > CATCHUP_CAPS.threads) { roots.length = CATCHUP_CAPS.threads; gap("the thread cap"); }

    const items: Msg[] = history.msgs.filter(m => num(m.ts) > sinceNum);
    for (const root of roots) {
      // Only the window's replies: a long thread's first page is its oldest, so
      // without `oldest` the cap could keep none of the new ones.
      const replies = await this.read("conversations.replies", { channel, ts: root, oldest: since, limit: CATCHUP_PAGE }, CATCHUP_CAPS.repliesPerThread);
      if (!replies) { gap("a replies read error"); break; }
      if (replies.capped) gap("the reply cap");
      for (const m of replies.msgs) if (m.ts !== root && num(m.ts) > sinceNum) items.push(m);
    }
    if (history.capped) gap("the message cap");

    // Deliver ascending, deduped by channel+ts, in batches that drain the pump so
    // a burst never evicts a live event from the intake's dedupe ring.
    items.sort((a, b) => num(a.ts) - num(b.ts));
    const seen = new Set<string>();
    for (let i = 0; i < items.length; i += CATCHUP_PAGE) {
      for (const m of items.slice(i, i + CATCHUP_PAGE)) {
        const ts = m.ts ?? "";
        if (!ts || seen.has(ts)) continue;
        seen.add(ts);
        try { await this.deps.admit(this.event(channel, m), `${channel}:${ts}`); sent++; }
        catch { gap("a delivery failure"); return sent; }
      }
    }
    return sent;
  }

  /** One Slack read, one attempt. Pages until the cap, then reports the page was
   *  capped. undefined on any non-2xx or ok:false: the caller stops and counts a gap. */
  private async read(method: "conversations.history" | "conversations.replies", params: Record<string, unknown>, cap: number): Promise<{ msgs: Msg[]; capped: boolean } | undefined> {
    const msgs: Msg[] = [];
    let cursor: string | undefined;
    for (;;) {
      const result = await this.deps.read(method, cursor ? { ...params, cursor } : params);
      const status = httpStatusOf(result);
      if ((status !== undefined && status >= 300) || result?.ok !== true || !Array.isArray(result.messages)) return undefined;
      for (const m of result.messages as Msg[]) { msgs.push(m); if (msgs.length >= cap) return { msgs, capped: true }; }
      cursor = typeof result.response_metadata?.next_cursor === "string" && result.response_metadata.next_cursor !== "" ? result.response_metadata.next_cursor : undefined;
      if (!cursor) return { msgs, capped: false };
    }
  }

  private event(channel: string, m: Msg): any {
    return {
      type: "message", __catchup: true, channel, ts: m.ts,
      text: m.text, user: m.user, bot_id: m.bot_id, app_id: m.app_id,
      thread_ts: m.thread_ts, subtype: m.subtype, parent_user_id: m.parent_user_id,
    };
  }

  private countGap(channel: string, why: string): void {
    this.gaps++;
    this.deps.log(`catch-up: ${channel}: stopped at ${why} (${this.gaps} gaps so far)`);
  }
}
