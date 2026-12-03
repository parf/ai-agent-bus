// Slack-specific intake, deduplication, routing and self-echo suppression.
// Shared subscriptions own filtering, admission and one-shot send accounting.
import type { ChatSubscriptions } from "../shared/subscription-port.ts";
import { SendUncertain } from "../shared/router.ts";
const queueMax = Number(process.env.SLACK_AGENT_QUEUE ?? "1000");
const dedupMax = 1000;
const forwardedSubtypes = new Set([undefined, "thread_broadcast", "bot_message"]);
/** How long start-up asks Slack who the agent is: 20 s. SLACK_AGENT_IDENTITY_GIVE_MS is a hook for
 *  the tests, not a setting (and not in the user docs): unset is the default, anything but a
 *  positive whole number of milliseconds is an `error` and the agent refuses to start. */
export function identityGiveMs(raw: string | undefined): { ms: number } | { error: string } {
  if (raw === undefined) return { ms: 20_000 };
  if (/^[1-9][0-9]{0,8}$/.test(raw)) return { ms: Number(raw) };
  return { error: "SLACK_AGENT_IDENTITY_GIVE_MS must be a positive whole number of milliseconds" };
}
/** What a failed ask for the identity means for asking again. `atStart` holds the start-up wait;
 *  `perEvent` lets one event's learn() ask again after short waits. A bus or secret hiccup is worth
 *  asking again for an event but is not Slack's to wait out at start; a refusal is neither. */
export type IdentityFailure = "bus" | "slack-transient" | "refused";
export function identityRetry(cause: IdentityFailure): { atStart: boolean; perEvent: boolean } {
  switch (cause) {
    case "slack-transient": return { atStart: true, perEvent: true };
    case "bus": return { atStart: false, perEvent: true };
    default: return { atStart: false, perEvent: false };
  }
}
export type Identity = { botUser?: string; botId?: string; appId?: string };
export type ForwardDeps = {
  route?(event: any, identity: Identity): Promise<void | false>;
  subscriptions: Pick<ChatSubscriptions, "deliver" | "close">;
  userName(id: string): Promise<string>;
  channelName(id: string): Promise<string>;
  identity(): Promise<Identity | undefined>;
  /** Whether the failure of the last identity() is worth asking again after a wait: false after a
   *  definitive refusal such as a bad token. Absent means yes. */
  identityRetryable?(): boolean;
  /** Waits between tries to learn the agent's own identity for one event; default 250, 500 and 1000 ms. */
  identityRetryMs?: number[];
  posted(channel: string, ts: string): Promise<boolean>;
  log(line: string): void;
  scrub(text: string): string;
};
export class Forwarder {
  private queue: { event: any; eventId: string }[] = [];
  private seen: string[] = [];
  private seenSet = new Set<string>();
  private pumping: Promise<void> | undefined;
  private stopping = false;
  dropped = 0;
  constructor(private readonly deps: ForwardDeps) {}
  /** Take one event from the socket: dedup, queue, and let the pump run. */
  admit(event: any, eventId: string): void {
    if (this.stopping) return;
    if (eventId !== "") {
      if (this.seenSet.has(eventId)) return;
      this.seenSet.add(eventId);
      this.seen.push(eventId);
      if (this.seen.length > dedupMax) this.seenSet.delete(this.seen.shift()!);
    }
    if (this.queue.length >= queueMax) {
      this.queue.shift();
      this.dropped++;
      this.deps.log(`forward: the queue is full; the oldest event was dropped (${this.dropped} so far)`);
    }
    this.queue.push({ event, eventId });
    this.pumping ??= this.pump().finally(() => (this.pumping = undefined));
  }

  private async pump(): Promise<void> {
    while (this.queue.length > 0) {
      const { event } = this.queue.shift()!;
      try { await this.handle(event); }
      catch { this.deps.log("forward: subscription handling unavailable; event not replayed"); }
    }
  }
  /** The agent's identity, asked again after each wait in identityRetryMs while it is unknown and the
   *  failure is one worth retrying. */
  private async learn(): Promise<Identity | undefined> {
    const waits = this.deps.identityRetryMs ?? [250, 500, 1000];
    for (let i = 0; ; i++) {
      const me = await this.deps.identity();
      if (me || i >= waits.length) return me;
      if (this.deps.identityRetryable && !this.deps.identityRetryable()) return me; // a refusal will not pass by waiting
      await Bun.sleep(waits[i]!);
    }
  }
  private async handle(event: any): Promise<void> {
    if (event?.type !== "message") return;
    if (!forwardedSubtypes.has(event.subtype)) return;
    const me = await this.learn();
    const channel = typeof event.channel === "string" ? event.channel : "";
    if (!me) {
      // Not knowing which posts are its own, it forwards none: one dropped
      // message is better than a loop of its own replies (slack-review-S.5).
      // It was asked again first, so a slow or briefly failing Slack costs a
      // wait, not the event; the pump is serial, so later events queue behind it.
      this.deps.log(`forward: warning: the agent's own Slack identity is still unknown; the event in ${channel || "an unknown channel"} at ${typeof event.ts === "string" ? event.ts : "an unknown time"} was not forwarded`);
      return;
    }
    if (!channel) return;
    const bots = (me.botUser && event.user === me.botUser) || (me.botId && event.bot_id === me.botId) || (me.appId && event.app_id === me.appId);
    if (bots && (await this.deps.posted(channel, typeof event.ts === "string" ? event.ts : ""))) return;
    if (this.deps.route) {
      for (let attempt = 1; attempt <= 3; attempt++) {
        try { if (await this.deps.route(event, me) === false) return; break; }
        catch (error) {
          const status = (error as { status?: number })?.status;
          const refused = status !== undefined && status >= 400 && status < 500 && status !== 408 && status !== 429;
          const uncertain = error instanceof SendUncertain;
          if (uncertain || refused || attempt === 3) {
            const reason = uncertain ? "delivery uncertain; not sent again" : refused ? "delivery refused" : "handling failed after 3 attempts";
            this.deps.log(`routing: message ${channel}:${event.ts}: ${reason}; moving on`);
            break;
          }
          await Bun.sleep(attempt * 250);
        }
      }
    }
    const text = typeof event.text === "string" ? event.text : "";
    const who = typeof event.user === "string" ? await this.deps.userName(event.user) : "";
    const body = JSON.stringify({
      channel, channel_name: await this.deps.channelName(channel),
      user: typeof event.user === "string" ? event.user : typeof event.bot_id === "string" ? event.bot_id : "",
      ...(who ? { user_name: who } : {}), text,
      ts: typeof event.ts === "string" ? event.ts : "",
      ...(typeof event.thread_ts === "string" ? { thread_ts: event.thread_ts } : {}),
    });
    await this.deps.subscriptions.deliver(channel, event.bot_id ?? event.user ?? "", text, body, "slack");
  }
  async stop(drainMs = 5000): Promise<void> {
    this.stopping = true;
    await Promise.race([this.pumping, Bun.sleep(drainMs)]);
    this.deps.subscriptions.close();
  }
}

/** The messages this agent posted, by channel and ts, for a while: its own
 *  posts are told from others' in the same bot's name by this, not by name.
 *  An event can outrun the post's answer, so a question waits, boundedly,
 *  for the posts still in flight. */
export class Posted {
  private at = new Map<string, number>();
  private flying = 0;
  private settle: (() => void)[] = [];

  constructor(private readonly keepMs = 10 * 60_000, private readonly most = 1000, private readonly waitMs = 5000) {}

  /** A post is being sent. */
  begin(): void {
    this.flying++;
  }

  /** It was answered: where it landed, or nothing when it failed. */
  end(channel?: string, ts?: string): void {
    if (channel && ts) {
      this.at.set(`${channel} ${ts}`, Date.now());
      const old = Date.now() - this.keepMs;
      for (const [k, when] of this.at) {
        if (this.at.size <= this.most && when >= old) break;
        this.at.delete(k);
      }
    }
    if (--this.flying === 0) for (const f of this.settle.splice(0)) f();
  }

  async mine(channel: string, ts: string): Promise<boolean> {
    const k = `${channel} ${ts}`;
    if (!this.at.has(k) && this.flying > 0) {
      await new Promise<void>(done => {
        const t = setTimeout(done, this.waitMs);
        this.settle.push(() => { clearTimeout(t); done(); });
      });
    }
    return this.at.has(k);
  }
}
