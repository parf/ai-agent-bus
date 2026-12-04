// Slack-specific intake, deduplication, routing and self-echo suppression.
// Shared subscriptions own filtering, admission and one-shot send accounting.
import type { ChatSubscriptions } from "../shared/subscription-port.ts";
import { SendUncertain, routeLifetimeMs } from "../shared/router.ts";
const queueMax = Number(process.env.SLACK_AGENT_QUEUE ?? "1000");
// The dedupe ring outlasts one channel's full catch-up (up to perChannel +
// threads × repliesPerThread = 2200 keys); a catch-up over several full
// channels can still rotate it, so SLACK_AGENT_DEDUP is tunable.
const dedupMax = Number(process.env.SLACK_AGENT_DEDUP ?? "5000");
const forwardedSubtypes = new Set([undefined, "thread_broadcast", "bot_message"]);

/** The user ids a message @mentions: the `<@U…>` (and `<@U…|label>`) tokens in
 *  its text, in order, once each. A bot is mentioned by its user id, so a
 *  foreign app's bot is covered without any lookup. */
const MENTION = /<@([UW][A-Z0-9]+)(?:\|[^>]*)?>/g;
export function mentionedIds(text: string): string[] {
  const ids: string[] = [];
  for (const [, id] of text.matchAll(MENTION)) if (id && !ids.includes(id)) ids.push(id);
  return ids;
}

/** A message's Slack permalink, built locally from the workspace URL learned at
 *  identity (auth.test): `<url>archives/<channel>/p<ts without the dot>`, plus
 *  the thread query for a reply. undefined when the URL is not a web URL. */
export function permalinkOf(url: string | undefined, channel: string, ts: string, parent?: string): string | undefined {
  if (typeof url !== "string" || !/^https?:\/\//.test(url) || !channel || !ts) return undefined;
  const base = (url.endsWith("/") ? url : url + "/") + `archives/${channel}/p${ts.replace(".", "")}`;
  return parent ? `${base}?thread_ts=${encodeURIComponent(parent)}&cid=${encodeURIComponent(channel)}` : base;
}

/** Thread-parent authors by channel+thread_ts, filled from the root messages
 *  the agent sees and from at most one lookup per unseen thread: a bounded LRU
 *  map, so no history or replies polling is ever needed. A known parent never
 *  changes, so it lives as long as a routed thread link (seven days): a reply
 *  hours after its root still needs no lookup. A failed lookup is remembered
 *  separately and briefly (ten minutes) so a busy thread is not re-queried
 *  every reply, while a transient failure still clears within the window. */
export class ParentCache {
  // ids === null is a negative entry: the parent could not be learned.
  private at = new Map<string, { ids: string[] | null; until: number }>();
  constructor(private readonly keepMs = routeLifetimeMs, private readonly negativeMs = 10 * 60_000, private readonly most = 2000) {}
  private put(key: string, ids: string[] | null, ttl: number): void {
    this.at.delete(key); // re-insert at the end: least-recently-set is evicted first
    this.at.set(key, { ids, until: Date.now() + ttl });
    while (this.at.size > this.most) {
      const oldest = this.at.keys().next().value;
      if (oldest === undefined) break;
      this.at.delete(oldest);
    }
  }
  /** Record a known parent's author ids (user and/or bot) for the long lifetime. */
  record(channel: string, ts: string, user?: string, bot_id?: string): string[] {
    const ids = [user, bot_id].filter((x): x is string => typeof x === "string" && x !== "");
    if (ts) this.put(`${channel} ${ts}`, ids, this.keepMs);
    return ids;
  }
  /** Record that a thread's parent could not be learned, for the short lifetime. */
  recordMiss(channel: string, thread_ts: string): void {
    if (thread_ts) this.put(`${channel} ${thread_ts}`, null, this.negativeMs);
  }
  /** The cached authors, "miss" for a known-unresolved parent, or undefined when
   *  unknown (never seen, or expired). */
  get(channel: string, thread_ts: string): string[] | "miss" | undefined {
    const key = `${channel} ${thread_ts}`;
    const hit = this.at.get(key);
    if (!hit) return undefined;
    if (Date.now() >= hit.until) { this.at.delete(key); return undefined; }
    return hit.ids === null ? "miss" : hit.ids;
  }
}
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
export type Identity = { botUser?: string; botId?: string; appId?: string; url?: string };
export type ForwardDeps = {
  route?(event: any, identity: Identity): Promise<void | false>;
  subscriptions: Pick<ChatSubscriptions, "deliver" | "close">;
  userName(id: string): Promise<string>;
  channelName(id: string): Promise<string>;
  identity(): Promise<Identity | undefined>;
  /** The author ids of a thread's parent, by one bounded conversations.replies
   *  lookup, only for a thread this agent never saw a root for. undefined on any
   *  failure, rate limit, or a first message whose ts is not the parent's.
   *  Absent where no thread-reply subscription needs it. */
  replyParent?(channel: string, thread_ts: string): Promise<{ user?: string; bot_id?: string } | undefined>;
  /** Whether the failure of the last identity() is worth asking again after a wait: false after a
   *  definitive refusal such as a bad token. Absent means yes. */
  identityRetryable?(): boolean;
  /** Waits between tries to learn the agent's own identity for one event; default 250, 500 and 1000 ms. */
  identityRetryMs?: number[];
  posted(channel: string, ts: string): Promise<boolean>;
  log(line: string): void;
  scrub(text: string): string;
  /** A pre-built parent cache, for tests that need a small bound; the default is a fresh one. */
  parentCache?: ParentCache;
  /** Persist the channel's last-delivered ts, after a message is delivered (the
   *  catch-up starts from it on the next start or reconnect). Monotonic: it never
   *  moves back. Absent where no catch-up is wired. */
  saveTs?(channel: string, ts: string): Promise<void>;
  /** The ids a thread-reply= subscription on this channel names, so a root by one
   *  of them is remembered for later catch-up. Absent disables root tracking. */
  watchedAuthors?(channel: string): Promise<string[]>;
  /** Remember a root authored by a watched id, for catch-up of its late replies. */
  rememberRoot?(channel: string, ts: string): Promise<void>;
};
type Queued = { event: any; key: string; resolve: () => void; reject: (e: unknown) => void };
export class Forwarder {
  private queue: Queued[] = [];
  private seen: string[] = [];
  private seenSet = new Set<string>();
  private pumping: Promise<void> | undefined;
  private stopping = false;
  dropped = 0;
  /** A thread parent could not be learned this many times: each is a reply not
   *  forwarded by thread-reply=, counted and logged, never guessed. */
  parentFailures = 0;
  private readonly parents: ParentCache;
  private loggedNoUrl = false;
  constructor(private readonly deps: ForwardDeps) { this.parents = deps.parentCache ?? new ParentCache(); }
  /** Take one event: dedup by channel+ts (the same key live and caught-up, so an
   *  overlap is delivered once), queue, and let the pump run. The promise resolves
   *  once the event has left the pump and rejects if its delivery failed; the live
   *  socket caller ignores it, a catch-up awaits it to pace and to count gaps. */
  admit(event: any, eventId = ""): Promise<void> {
    if (this.stopping) return Promise.resolve();
    const channel = typeof event?.channel === "string" ? event.channel : "";
    const ts = typeof event?.ts === "string" ? event.ts : "";
    const key = channel && ts ? `${channel}:${ts}` : eventId;
    if (key !== "") {
      if (this.seenSet.has(key)) return Promise.resolve(); // already delivered (overlap or a Slack resend)
      this.seenSet.add(key);
      this.seen.push(key);
      if (this.seen.length > dedupMax) this.seenSet.delete(this.seen.shift()!);
    }
    return new Promise<void>((resolve, reject) => {
      if (this.queue.length >= queueMax) {
        const old = this.queue.shift()!;
        this.dropped++;
        this.deps.log(`forward: the queue is full; the oldest event was dropped (${this.dropped} so far)`);
        // It left the queue undelivered. The next catch-up re-reads it only if no
        // later message on its channel was delivered first, which moves the mark past it.
        old.resolve();
      }
      this.queue.push({ event, key, resolve, reject });
      this.kick();
    });
  }

  /** Run the pump unless it runs. An item admitted after the pump left its loop
   *  but before it was marked done would otherwise wait for the next admit:
   *  the end restarts the pump for whatever is still queued. */
  private kick(): void {
    this.pumping ??= this.pump().finally(() => {
      this.pumping = undefined;
      if (this.queue.length > 0) this.kick();
    });
  }

  private async pump(): Promise<void> {
    while (this.queue.length > 0) {
      const item = this.queue.shift()!;
      try { await this.handle(item.event); item.resolve(); }
      catch (e) {
        // A failed delivery is un-seen so a later reconnect retries it, and its
        // mark was not advanced (the save is after delivery), so it is not lost.
        this.seenSet.delete(item.key);
        const i = this.seen.lastIndexOf(item.key); if (i >= 0) this.seen.splice(i, 1);
        this.deps.log("forward: subscription handling unavailable; event not replayed");
        item.reject(e);
      }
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
    const ts = typeof event.ts === "string" ? event.ts : "";
    const thread_ts = typeof event.thread_ts === "string" ? event.thread_ts : "";
    // Event-driven parent cache: record ROOT messages only (a reply is never a
    // parent, and recording replies would let a busy thread evict its own root
    // from the bounded map), so a later reply finds its parent's author without
    // any lookup. Done before the self-echo and routing skips, own roots too.
    const rootUser = typeof event.user === "string" ? event.user : undefined;
    const rootBot = typeof event.bot_id === "string" ? event.bot_id : undefined;
    if (thread_ts === "" || thread_ts === ts) {
      this.parents.record(channel, ts, rootUser, rootBot);
      // A root by an author a thread-reply= row names is remembered, so a reply
      // that lands while the agent is down is still caught up next reconnect.
      if (this.deps.rememberRoot && this.deps.watchedAuthors) {
        const watched = await this.deps.watchedAuthors(channel);
        if (watched.length > 0 && ((rootUser && watched.includes(rootUser)) || (rootBot && watched.includes(rootBot)))) await this.deps.rememberRoot(channel, ts);
      }
    }
    const bots = (me.botUser && event.user === me.botUser) || (me.botId && event.bot_id === me.botId) || (me.appId && event.app_id === me.appId);
    // Its own posts are not forwarded. Live, only the ones this process posted are
    // suppressed (Posted); a catch-up cannot know which it sent after a restart, so
    // it suppresses every post in its own identity (a known limit when the bot
    // identity posts from elsewhere). Either way the mark advances past it.
    if (bots && (event.__catchup === true || (await this.deps.posted(channel, ts)))) { await this.deps.saveTs?.(channel, ts); return; }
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
    const isReply = thread_ts !== "" && thread_ts !== ts;
    const permalink = permalinkOf(me.url, channel, ts, isReply ? thread_ts : undefined);
    if (!permalink && !this.loggedNoUrl) {
      this.loggedNoUrl = true;
      this.deps.log("forward: the workspace URL is unknown; forwarded copies carry no permalink");
    }
    const body = JSON.stringify({
      channel, channel_name: await this.deps.channelName(channel),
      user: typeof event.user === "string" ? event.user : typeof event.bot_id === "string" ? event.bot_id : "",
      ...(who ? { user_name: who } : {}), text,
      ts,
      ...(thread_ts !== "" ? { thread_ts } : {}),
      ...(permalink ? { permalink } : {}),
    });
    // The parent authors are read lazily and at most once: the engine asks only
    // when a row for this channel carries thread-reply=.
    let parentsMemo: Promise<string[] | undefined> | undefined;
    const parents = () => (parentsMemo ??= this.parentAuthors(event, channel, ts, thread_ts, isReply));
    await this.deps.subscriptions.deliver(channel, event.bot_id ?? event.user ?? "", text, body, "slack", { mentioned: mentionedIds(text), parents });
    // Advance the channel's mark only now the message is delivered: a failure above
    // throws before this, leaving the mark for the next catch-up to retry from.
    await this.deps.saveTs?.(channel, ts);
  }
  /** The thread parent's author ids: parent_user_id first, then the cache of
   *  roots seen, then at most one one-attempt lookup for a never-seen thread.
   *  [] when not a reply, or when the parent cannot be learned (counted; a fresh
   *  failure is also negatively cached so the thread is not re-queried at once). */
  private async parentAuthors(event: any, channel: string, ts: string, thread_ts: string, isReply: boolean): Promise<string[]> {
    if (!isReply) return [];
    if (typeof event.parent_user_id === "string" && event.parent_user_id) return [event.parent_user_id];
    const cached = this.parents.get(channel, thread_ts);
    if (cached === "miss") { this.parentFailures++; return []; } // known-unresolved: no call, counted
    if (cached) return cached; // a known parent, possibly [] for an authorless root
    if (!this.deps.replyParent) { this.notLearned(channel, thread_ts); return []; }
    const parent = await this.deps.replyParent(channel, thread_ts).catch(() => undefined);
    if (!parent || (!parent.user && !parent.bot_id)) {
      this.parents.recordMiss(channel, thread_ts);
      this.notLearned(channel, thread_ts);
      return [];
    }
    return this.parents.record(channel, thread_ts, parent.user, parent.bot_id);
  }
  private notLearned(channel: string, thread_ts: string): void {
    this.parentFailures++;
    this.deps.log(`forward: thread-reply: the parent of ${channel}:${thread_ts} could not be read; not forwarded (${this.parentFailures} so far)`);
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
