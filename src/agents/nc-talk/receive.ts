// Receiving (docs/agents/nc-talk.md#how-messages-arrive). One loop reads the list of conversations; the
// active ones are long-polled as well, at most `max_polls` at a time, and any other is read when the
// list shows something new in it. Each conversation has one position: the id the server gave last
// (X-Chat-Last-Given), never the conversation's last message, which leaves out system messages.
// Messages the server hides, such as expired ones, count in a page and are not in it: a short page is
// not the last one, only a 304 says that nothing more is there.
//
// A message is handled before its position moves, in order, and by one at a time for each conversation
// (`inTurn`). Positions are one KV value, saved after each batch, and a refused login stands in it as well. It
// lives under "offset": the subscriptions refuse to work beside a key they do not know (../shared/subscription-port.ts).
import { setTimeout as sleep } from "node:timers/promises";
import type { Bus } from "../../clients/typescript/src/index.js";
import { idOrder, SendUncertain } from "../shared/router.ts";
import { goesOn, readEvent, type TalkEvent } from "./events.ts";
import { oneLine, readMessage, type TalkMessage } from "./message.ts";
import { capabilitiesPath, chatPath, DeadlinePassed, LoginRefused, NoAnswer, readRefusal, roomPath, Stopped, whyNoList, whyNoStamp, whyNot, type Answer, type Refusal, type Request } from "./talkapi.ts";

/** A conversation as the list shows it. `mark` changes when something new was written there. */
export type Room = { token: string; type: number; title: string; last?: string; activity: number; mark: string };
/** Who the account is, and where; the positions belong to this pair. */
export type Me = { server: string; user: string };
// last: the newest message handled. since: the server time from which things count in a conversation not read
// yet. Without `last` it tells the position. Beside `last`, the last message the list showed, it is for what
// the list does not show: an edit or a reaction after that message can still be older.
type Spot = { last?: string; since?: number };
// Before the first list there are no positions. refused: what the server said last of the login, when it was a
// refusal. alert: the agent's page has an alert that no notice has followed yet.
type Stored = Partial<Me & { stamp: string; rooms: Record<string, Spot> }> & { refused?: Refusal; alert?: true };

export type ReceiverDeps = {
  /** Who the account is, asked of the server again after a changed login. Throws while it is unknown. */
  me: () => Promise<Me>;
  /** `until`: the deadline of the caller for whom it is asked. */
  call: (r: Request, until?: number) => Promise<Answer>;
  handle: (m: TalkMessage, room: Room) => Promise<void>;
  /** Something was done there besides writing. A second try gets the same object. */
  happened: (e: TalkEvent, room: Room) => Promise<void>;
  /** The conversations in use: a subscription, a route of their own or a session's post waits there. */
  needed: () => Promise<Iterable<string>>;
  maxPolls: () => number;
  load: () => Promise<string | undefined>;
  save: (value: string) => Promise<void>;
  /** The refusal of the login that is stored beside the positions, and put back here before the first request. */
  login: { refusal?: Refusal };
  log: (line: string) => void;
  entry: PageEntry;
  signal: AbortSignal;
};
/** For the agent's page on the bus: what a person has to act on, and that it is over. Whether the bus took it;
 *  undefined when it did not say. */
export type PageEntry = (level: "alert" | "notice", text: string) => Promise<boolean | undefined>;
/** An entry in the agent's own log on the bus, which its page shows. The error output of an agent that serves
 *  itself stays in the journal (docs/agents/nc-talk.md#warnings-and-alerts). */
export const pageEntry = (bus: Pick<Bus, "call">, name: string): PageEntry => async (level, text) => {
  const r = await bus.call("#bus", JSON.stringify({ method: "write", log: name, level, text }), { timeout: 10_000 }).catch(() => undefined);
  return r?.kind === "answer" ? !r.message.body.startsWith("error:") : undefined;
};
// tick: between two looks at the list. full: between two whole lists. poll: how long the server holds a
// poll. retry: the first wait after a failure. quiet: the longest wait, but limited: the longest after a 429.
export type Timing = { tickMs: number; fullMs: number; pollS: number; retryMs: number; quietMs: number; limitedMs: number };
export const usual: Timing = { tickMs: 10_000, fullMs: 300_000, pollS: 30, retryMs: 5_000, quietMs: 60_000, limitedMs: 600_000 };
/** A message older than this is not handled after a stop. */
export const windowS = 24 * 60 * 60;
const pageSize = 100;
const readersAtOnce = 5;
// … each for so many pages at a turn, so that one written to without end does not keep the others waiting.
const pagesAtOnce = 20;
// The list tells changes by the second, and a message can enter it a moment after its own time. So each
// look goes back this far, and `mark` keeps what is listed twice from being read twice.
const overlapS = 30;
/** So many positions are stored at most. With the longest token, the longest id that the server may name and a time
 *  one takes 83 bytes, and a value of the store ends at 512 KiB; past that every save would fail. */
export const storedAtMost = 5_000;
/** So many reactions that were taken back unread are remembered of each conversation. */
export const undoneAtMost = 100;
const hourMs = 60 * 60_000;
/** Whether the agent reads a conversation at all. The changelog (4) and the account's note to self (6) have
 *  no other people in them; in one that lives on another server, who wrote is only what that server says. */
export const readable = (row: { type: number; remoteServer?: unknown }): boolean => row.type !== 4 && row.type !== 6 && !row.remoteServer;

/** Why nothing can be read now, in words for whoever asked for it. */
export class CannotRead extends Error {}
/** The server or the login fails as a whole, not one conversation. */
class Down extends CannotRead {
  constructor(message: string, readonly limitedS?: number) { super(message); this.name = "Down"; }
}
/** One conversation refuses: the account left it, or its lobby is closed. The list tells when it is back. */
class Gone extends CannotRead {
  constructor(a: Answer) { super(whyNot(a)); this.name = "Gone"; }
}
const everywhere = (a: Answer): boolean => [429, 502, 503, 504].includes(a.status) || (a.status >= 300 && a.status < 400 && a.status !== 304);

export class Receiver {
  private me?: Me;
  private stamp = "";
  private spots = new Map<string, Spot>();
  private rooms = new Map<string, Room>();
  private wanted = new Set<string>();   // to be long-polled
  private polling = new Set<string>();  // long-polled now, a leaving one included until its request ends
  private reading = new Set<string>();  // read once, because the list showed something new
  private readTo = new Map<string, string>(); // the mark with which a conversation was last read to its end
  private turn = new Map<string, number>(); // counts up: when a conversation was last read once
  private turns = 0;
  private quiet = new Map<string, number>(); // a conversation that failed on its own rests until then
  private failed = new Map<string, string>(); // … and why, said once
  private misses = new Map<string, number>(); // reads in a row that got no answer
  private turnsOf = new Map<string, Promise<void>>(); // when the last of those who wait for a conversation's turn is done
  private unread = new WeakMap<Spot, string[]>(); // reactions taken back before they were read (./events.ts `undone`)
  private needed = new Set<string>();
  private neededAt = 0;
  private fullAt = 0;
  private savedAt = 0;
  private overCapAt = 0;
  private overStoredAt = 0;
  private down?: string;
  private refusal?: LoginRefused; // for which the login was given up, and which the page has to show
  private shown?: LoginRefused | "unsure"; // … and the one it shows; unsure: the bus did not say whether it took the alert
  private telling = false;
  private untold?: string; // the entry the bus did not take, said once
  private up: () => void = () => {};
  private isUp: Promise<void> = Promise.resolve();
  private nudge = new AbortController();
  private asking: (() => void)[] = []; // those who wait for a look at the whole list that begins from now on
  private dirty = false;
  private saving?: Promise<void>;
  private readers = new Set<Promise<void>>();

  constructor(private readonly deps: ReceiverDeps, private readonly timing: Timing = usual, private readonly keepAtMost = storedAtMost) {}

  /** What keeps messages from arriving now; "" when nothing does. */
  trouble(): string { return this.down ?? ""; }
  /** The answer to the `status` ask. */
  status(): string { return this.down !== undefined ? `nothing arrives now: ${this.down}` : this.fullAt === 0 ? "starting: reading the list of conversations" : "ok"; }
  /** Whether the list, as last read, has the conversation. */
  knows(token: string): boolean { return this.rooms.has(token); }

  async load(): Promise<void> {
    const raw = await this.deps.load();
    if (raw === undefined) return;
    try {
      const s = JSON.parse(raw) as Stored;
      this.deps.login.refusal = readRefusal(s.refused);
      // The page has its alert from before the stop. A refusal that still stands writes another one, and an accepted
      // login the notice; until one of them comes there is nothing to say.
      if (s.alert) this.refusal = this.shown = new LoginRefused(0, true);
      if (s.constructor === Object && Object.keys(s).every(key => key === "refused" || key === "alert")) return;
      if (typeof s.server !== "string" || typeof s.user !== "string" || !/^\d+$/.test(s.stamp ?? "") || !s.rooms || typeof s.rooms !== "object") throw Error();
      this.me = { server: s.server, user: s.user };
      this.stamp = s.stamp!;
      for (const [token, spot] of Object.entries(s.rooms)) if (/^\d+$/.test(spot?.last ?? "") || Number.isSafeInteger(spot?.since)) this.spots.set(token, spot);
    } catch {
      this.deps.log("warning: the stored positions are not readable; receiving starts from now");
      this.me = undefined; this.stamp = ""; this.spots.clear();
    }
  }

  /** Whether the conversation was in use when that was last looked up. */
  expects(token: string): boolean { return this.needed.has(token); }
  /** Look at once which conversations are in use now. */
  refresh(): void { this.neededAt = 0; this.wakeUp(); }
  private wakeUp(): void { this.nudge.abort(); }

  /** Runs until the signal; then every reader has ended and the positions are saved. */
  async run(): Promise<void> {
    let wait = this.timing.retryMs;
    while (!this.deps.signal.aborted) {
      const asked = this.asking.splice(0);
      try {
        await this.tick(asked.length > 0);
        wait = this.timing.retryMs;
        if (this.down !== undefined) { this.deps.log("receiving goes on"); this.down = undefined; }
        this.refusal = undefined; this.tellPage();
        this.up(); this.looked(asked);
        await this.rest(this.timing.tickMs, true);
      } catch (e) {
        this.asking.push(...asked);
        if (e instanceof Stopped || this.deps.signal.aborted) break;
        this.close(e); this.looked();
        // A refused login ends in the client, so that a changed Secret is noticed at the next look.
        if (e instanceof LoginRefused) { await this.rest(this.timing.tickMs); continue; }
        const limited = e instanceof Down ? e.limitedS : undefined;
        await this.rest(Math.max(wait, (limited ?? 0) * 1000));
        wait = Math.min(wait * 2, limited === undefined ? this.timing.quietMs : this.timing.limitedMs);
      }
    }
    this.up(); this.looked();
    await Promise.all(this.readers);
    await this.saving;
  }
  private looked(asked = this.asking): void { for (const done of asked.splice(0)) done(); }

  // Everything waits for the list loop, the only one that asks a failing server again.
  private close(e: unknown): void {
    const why = e instanceof Error ? e.message.slice(0, 200) : "unknown";
    if (this.down !== why) this.deps.log(`warning: nothing arrives now: ${why}${e instanceof LoginRefused ? "" : "; asking again"}`);
    if (e instanceof LoginRefused && e.last) this.refusal = e;
    this.tellPage();
    if (this.down === undefined) this.isUp = new Promise(done => { this.up = done; });
    this.down = why;
  }
  /** The agent's page says that the login was given up, and later that it is accepted again. One entry is under way
   *  at a time, so they stay in this order, and one that the bus did not take is written again at the next look. */
  private tellPage(): void {
    const now = this.refusal;
    if (this.telling || this.shown === now) return;
    // The page shows 200 characters.
    const [level, text] = now ? ["alert", `stopped: ${now.message}`] as const : ["notice", "the server accepts the login again"] as const;
    this.telling = true;
    void this.deps.entry(level, text).then(taken => {
      const before = !this.shown;
      if (!taken && this.untold !== text) this.deps.log(`warning: the bus did not ${taken === false ? "take" : "confirm"} the ${level}: ${text}`);
      this.untold = taken ? undefined : text;
      if (taken) this.shown = now; else if (taken === undefined && now) this.shown = "unsure";
      if (before !== !this.shown && !this.deps.signal.aborted) this.save();
    }).finally(() => { this.telling = false; });
  }

  private async rest(ms: number, wakeable = false): Promise<void> {
    // A nudge that came during the look itself ends this rest before it begins.
    if (!wakeable || !this.nudge.signal.aborted) await sleep(ms, undefined, { signal: wakeable ? AbortSignal.any([this.deps.signal, this.nudge.signal]) : this.deps.signal }).catch(() => {});
    if (wakeable && this.nudge.signal.aborted) this.nudge = new AbortController();
  }

  private async call(r: Request, until?: number): Promise<Answer> {
    let a: Answer;
    try { a = await this.deps.call(r, until); } catch (e) { throw e instanceof NoAnswer ? new Down(e.message) : e; }
    if (everywhere(a)) throw new Down(whyNot(a), a.status === 429 ? a.retryAfter ?? 30 : undefined);
    return a;
  }

  private async tick(whole: boolean): Promise<void> {
    const me = await this.deps.me();
    if (this.me && (this.me.server !== me.server || this.me.user !== me.user)) {
      this.deps.log("the server or the account changed; receiving starts from now");
      this.stamp = ""; this.spots.clear(); this.rooms.clear(); this.fullAt = 0;
    }
    this.me = me;
    // Leaving a conversation shows only in the whole list, so that is read now and then as well.
    whole ||= this.fullAt === 0 || Date.now() - this.fullAt >= this.timing.fullMs;
    const first = this.stamp === "", before = Number(this.stamp) - overlapS;
    const a = await this.call({ method: "GET", path: roomPath, params: { noStatusUpdate: 1, ...(whole ? {} : { modifiedSince: before }) } });
    if (a.status !== 200 || !Array.isArray(a.data)) throw new Down(whyNoList(a));
    if (a.stamp === undefined) throw await this.call({ method: "GET", path: capabilitiesPath })
      .then(c => new Down(whyNoStamp(c)), e => (e instanceof Down ? new Down(whyNoStamp(e.message), e.limitedS) : e));
    if (whole) { this.rooms.clear(); this.fullAt = Date.now(); }
    for (const row of a.data) {
      const room = readRoom(row, Number(a.stamp));
      if (!room) continue;
      this.rooms.set(room.token, room);
      if (this.spots.has(room.token)) continue;
      // The first start begins from now. A conversation that appears later is new to the account, or its
      // position was not stored (`kept`). What was written in it since the list before this one is answered,
      // and its history is not. Where nothing was, no request is needed to find that out.
      const since = first ? Number(a.stamp) : before, quiet = first || room.activity < before;
      this.spots.set(room.token, quiet && room.last !== undefined ? { last: room.last, since } : { since });
      this.dirty = true;
    }
    if (whole) for (const token of this.spots.keys()) if (!this.rooms.has(token)) { this.spots.delete(token); this.dirty = true; }
    this.stamp = a.stamp;
    await this.choose(); // before the save: which positions are stored depends on it
    if (this.dirty || Date.now() - this.savedAt >= this.timing.quietMs) this.save();
    this.start();
  }

  /** Which conversations to long-poll: those in use, the most recently active ones first. */
  private async choose(): Promise<void> {
    if (this.neededAt === 0 || Date.now() - this.neededAt >= this.timing.fullMs) {
      this.needed = new Set(await this.deps.needed());
      this.neededAt = Date.now();
    }
    const now = Date.now(), cap = this.deps.maxPolls();
    const active = [...this.rooms.values()].filter(r => this.needed.has(r.token)).sort((a, b) => b.activity - a.activity);
    this.wanted = new Set(active.slice(0, cap).map(r => r.token));
    const over = active.slice(cap);
    if (over.length > 0 && now - this.overCapAt >= hourMs) {
      this.overCapAt = now;
      this.deps.log(`warning: ${active.length} active conversations and max_polls ${cap}: messages in ${over.map(r => `#${r.token}`).join(", ").slice(0, 400)} arrive up to ${Math.round(this.timing.tickMs / 1000)} s later`);
    }
  }

  private start(): void {
    const ready = (token: string) => !this.polling.has(token) && !this.reading.has(token) && (this.quiet.get(token) ?? 0) <= Date.now();
    for (const token of this.wanted) if (this.polling.size < this.deps.maxPolls() && ready(token)) this.follow(token, this.polling);
    // The one that has waited longest is next.
    const next = [...this.rooms.values()].filter(r => ready(r.token) && this.news(r)).sort((a, b) => (this.turn.get(a.token) ?? 0) - (this.turn.get(b.token) ?? 0));
    for (const room of next.slice(0, readersAtOnce - this.reading.size)) { this.turn.set(room.token, ++this.turns); this.follow(room.token, this.reading); }
  }

  /** Whether the list shows something in the conversation that was not read yet. */
  private news(room: Room): boolean {
    const last = this.spots.get(room.token)?.last;
    return last === undefined || (room.mark !== this.readTo.get(room.token) && (room.last === undefined || (idOrder(room.last, last) ?? 0) > 0));
  }

  private follow(token: string, as: Set<string>): void {
    as.add(token);
    const reader = this.read(token, as === this.polling).catch(e => {
      if (e instanceof Stopped || this.deps.signal.aborted) return;
      if (e instanceof Gone) { this.pause(token, e.message); return; }
      // The list loop finds out at once whether the server is down and says so once, for all readers. A
      // conversation that keeps getting no answer while the list is fine is named on its own.
      const missed = (this.misses.get(token) ?? 0) + 1;
      this.misses.set(token, missed);
      if (missed < 3 && (e instanceof Down || e instanceof LoginRefused)) { this.quiet.set(token, Date.now() + this.timing.retryMs); this.wakeUp(); return; }
      this.pause(token, e instanceof Error ? e.message : "unknown");
    }).finally(() => {
      as.delete(token); this.readers.delete(reader);
      if (as === this.reading && this.down === undefined && !this.deps.signal.aborted) this.start();
    });
    this.readers.add(reader);
  }

  private pause(token: string, why: string): void {
    this.quiet.set(token, Date.now() + this.timing.quietMs);
    if (this.failed.get(token) !== why) this.deps.log(`warning: #${token} is not read now: ${why.slice(0, 200)}; trying again`);
    this.failed.set(token, why);
  }

  /** Who hands out a conversation's messages and moves its position does so in turn. */
  private inTurn<T>(token: string, work: () => Promise<T>): Promise<T> {
    const mine = (this.turnsOf.get(token) ?? Promise.resolve()).then(work), done = mine.then(() => {}, () => {});
    this.turnsOf.set(token, done);
    void done.then(() => { if (this.turnsOf.get(token) === done) this.turnsOf.delete(token); });
    return mine;
  }

  /** Read a conversation to its end and then run `work`, all in one turn: what was there is handed out as ever, and
   *  what comes while `work` runs is handed out after it, once and in order. When the conversation cannot be read, or
   *  the caller's deadline `until` has passed, it throws why, and `work` does not run. */
  atEnd<T>(token: string, until: number, work: () => Promise<T>): Promise<T> {
    const all = this.inTurn(token, async () => {
      const count = { old: 0 };
      try {
        for (;;) {
          if (this.down !== undefined) throw new Down(this.down); // only the list loop asks a failing server again
          const spot = this.spot(token) ?? await this.listed(token, until);
          await this.locate(token, spot, until);
          // For 30 seconds Talk answers from memory that nothing came after the position itself, though a reaction
          // did. So it is asked for one message more, which is left out here like all that was read before.
          const from = spot.last!, before = String(BigInt(from) - (from === "0" ? 0n : 1n));
          await this.take(token, spot, await this.page(token, before, 0, until), count);
          if (spot.last === from && this.spots.get(token) === spot) break;
        }
        if (Date.now() >= until) throw new DeadlinePassed();
        return await work();
      } finally { this.skipped(token, count); }
    });
    const reader = all.then(() => {}, () => {}).finally(() => this.readers.delete(reader));
    this.readers.add(reader);
    return all;
  }

  /** The position in a conversation that the list has shown. A stored one alone does not say what the conversation is. */
  private spot(token: string): Spot | undefined { return this.rooms.has(token) ? this.spots.get(token) : undefined; }

  /** … in one that the list has not shown yet, because the agent has just started or the account was just added. */
  private async listed(token: string, until: number): Promise<Spot> {
    let late: ReturnType<typeof setTimeout> | undefined;
    if (!this.deps.signal.aborted) await new Promise<void>(done => {
      this.asking.push(done); this.wakeUp();
      late = setTimeout(done, Math.min(until - Date.now(), 2 ** 31 - 1)); // with a longer time a timer ends at once
    });
    clearTimeout(late);
    if (this.deps.signal.aborted) throw new Stopped();
    if (Date.now() >= until) throw new DeadlinePassed();
    if (this.down !== undefined) throw new Down(this.down);
    const spot = this.spot(token);
    if (!spot) throw new Gone({ status: 404 });
    return spot;
  }

  private skipped(token: string, count: { old: number }): void {
    if (count.old > 0) this.deps.log(`#${token}: skipped ${count.old} messages older than ${windowS / 3600} hours`);
  }

  private async read(token: string, poll: boolean): Promise<void> {
    const listed = this.rooms.get(token)?.mark, count = { old: 0 };
    try {
      for (let pages = 1; !this.deps.signal.aborted; pages++) {
        const spot = this.spots.get(token);
        if (!spot) return;
        await this.inTurn(token, () => this.locate(token, spot));
        const asked = Date.now(), from = spot.last!, a = await this.page(token, from, poll ? this.timing.pollS : 0);
        this.misses.delete(token);
        if (this.failed.delete(token)) this.deps.log(`#${token} is read again`);
        await this.inTurn(token, () => this.take(token, spot, a, count));
        const still = spot.last === from;
        if (poll ? !this.wanted.has(token) : still) { if (listed !== undefined) this.readTo.set(token, listed); return; }
        if (!poll && pages === pagesAtOnce) return;
        if (this.down !== undefined) await this.isUp;
        // A server that does not hold a poll must not be asked without a pause.
        else if (still && Date.now() - asked < 1000) await this.rest(1000);
      }
    } finally { this.skipped(token, count); }
  }

  /** What the conversation has after the message `from`; a refusal is thrown. */
  private async page(token: string, from: string, waitS: number, until?: number): Promise<Answer> {
    const a = await this.call({ method: "GET", path: chatPath(token), waitS,
      params: { lookIntoFuture: 1, lastKnownMessageId: from, timeout: waitS, limit: pageSize, includeLastKnown: 0, setReadMarker: 0, noStatusUpdate: 1 } }, until);
    if (a.status !== 304 && (a.status !== 200 || !Array.isArray(a.data))) throw new Gone(a);
    return a;
  }

  /** Hand out the rows of a page and move the position past each one. Rows that another reader took meanwhile are
   *  left out, and so is a page asked for at a position that is no longer the conversation's. */
  private async take(token: string, spot: Spot, a: Answer, count: { old: number }): Promise<void> {
    const room = this.rooms.get(token), me = this.me!.user;
    if (this.spots.get(token) !== spot) return;
    if (a.status === 304) this.unread.delete(spot);
    let moved = false;
    const past = (id: unknown): boolean => (idOrder(String(id), spot.last!) ?? 0) > 0;
    const to = (id: string): void => { spot.last = id; moved = true; };
    try {
      const rows = (a.status === 304 ? [] : a.data as { id?: unknown; timestamp?: unknown }[]).filter(raw => Number.isSafeInteger(raw?.id) && past(raw.id))
        .map(raw => ({ id: String(raw.id), date: Number(raw.timestamp) || 0, m: readMessage(raw, me), e: readEvent(raw, me) }));
      for (let i = 0; i < rows.length; i++) {
        const { date, m, e } = rows[i]!, old = date < Number(this.stamp) - windowS;
        if (room && m && !m.own) {
          if (old) count.old++;
          else await this.attempt(`message ${m.id}`, token, () => this.deps.handle(m, room));
        } else if (room && e && !this.undone(spot, e) && !old && date >= (spot.since ?? 0)) {
          for (let next = rows[i + 1]?.e; goesOn(e, next); next = rows[++i + 1]?.e) e.people!.push(...next.people);
          await this.attempt(`event ${e.id}`, token, () => this.deps.happened(e, room));
        }
        if (date >= (spot.since ?? Infinity)) delete spot.since;
        to(rows[i]!.id);
      }
      // The server's own word for where to go on; it can be past the last row, never before it.
      if (a.given !== undefined && past(a.given)) to(a.given);
    } finally {
      if (moved) this.save(); // also when stopped inside a batch: what was handled is not handled again
    }
  }

  /** Where only a time is known: the position is just before the first message at or after it (server time). */
  private async locate(token: string, spot: Spot, until?: number): Promise<void> {
    if (spot.last !== undefined) return;
    const since = spot.since ?? Number(this.stamp);
    const at = (id: string): void => { spot.last = id; delete spot.since; this.save(); };
    // Back from the newest message, page by page; `first` is the oldest seen so far.
    for (let before = "0", first = 1; ;) {
      const a = await this.call({ method: "GET", path: chatPath(token), params: { lookIntoFuture: 0, limit: pageSize, lastKnownMessageId: before, includeLastKnown: 0, setReadMarker: 0, noStatusUpdate: 1 } }, until);
      if (a.status !== 304 && (a.status !== 200 || !Array.isArray(a.data))) throw new Gone(a);
      const rows = a.status === 304 ? [] : (a.data as { id: number; timestamp: number }[]).filter(m => Number.isSafeInteger(m?.id));
      const old = rows.find(m => !(m.timestamp >= since));
      if (old) return at(String(old.id));
      if (rows.length > 0) first = rows.at(-1)!.id;
      // An id that is no message of the conversation is a position as well.
      if (a.status === 304 || a.given === undefined || a.given === before) return at(String(first - 1));
      before = a.given;
    }
  }

  /** Whether it is about a reaction that was taken back before it was read. Talk writes the second row at once. Where a
   *  server leaves it out, the reaction is forgotten when nothing more is there, or as the oldest of too many. */
  private undone(spot: Spot, e: TalkEvent): boolean {
    if (e.undone === undefined) return false;
    const unread = this.unread.get(spot) ?? [], at = unread.indexOf(e.undone);
    if (e.unread) unread.push(e.undone); else if (at >= 0) unread.splice(at, 1); else return false;
    this.unread.set(spot, unread.slice(-undoneAtMost));
    return true;
  }

  /** Three tries in place, and then the next one. */
  private async attempt(what: string, token: string, work: () => Promise<void>): Promise<void> {
    for (let attempt = 1; ; attempt++) {
      try { await work(); return; }
      catch (e) {
        if (this.deps.signal.aborted) throw new Stopped();
        // A send the bus may have delivered is not sent again, and a refusal stays one.
        const status = (e as { status?: number })?.status;
        const refused = status !== undefined && status >= 400 && status < 500 && status !== 408 && status !== 429;
        const uncertain = e instanceof SendUncertain;
        if (refused || uncertain || attempt === 3) {
          this.deps.log(`${what} in #${token}: ${refused ? "delivery refused" : uncertain ? "delivery uncertain; not sent again" : "handling failed after 3 attempts"}; moving on`);
          return;
        }
        await this.rest(this.timing.retryMs * attempt);
        if (this.deps.signal.aborted) throw new Stopped();
      }
    }
  }

  /** The positions to store. A conversation left out goes on after a restart from the last list, which loses
   *  nothing where all was read by then. So one with something unread comes first; then those in use, whose
   *  polls run ahead of the list; then the most recently active. */
  private kept(): [string, Spot][] {
    const all = [...this.spots];
    if (all.length <= this.keepAtMost) return all;
    const rows = all.map(spot => {
      const room = this.rooms.get(spot[0]);
      return { spot, activity: room?.activity ?? 0, rank: !room || this.news(room) ? 2 : this.needed.has(room.token) ? 1 : 0 };
    }).sort((a, b) => b.rank - a.rank || b.activity - a.activity);
    if (Date.now() - this.overStoredAt >= hourMs) {
      this.overStoredAt = Date.now();
      const unread = rows.slice(this.keepAtMost).filter(r => r.rank === 2).length;
      this.deps.log(`warning: the account is in ${all.length} conversations, and the positions of ${this.keepAtMost} are stored${unread > 0 ? `; a restart now would skip unread messages in ${unread} of them` : ""}. Let it leave those it does not need`);
    }
    return rows.slice(0, this.keepAtMost).map(r => r.spot);
  }

  /** One write at a time; what changed meanwhile goes into the next one. Ends when all of it is stored, or when the
   *  agent stops and the bus does not take it. */
  save(): Promise<void> {
    this.dirty = true;
    return this.saving ??= (async () => {
      for (let attempt = 1; this.dirty; attempt++) {
        this.dirty = false;
        const { refusal: refused } = this.deps.login, positions = this.me && this.stamp ? { ...this.me, stamp: this.stamp, rooms: Object.fromEntries(this.kept()) } : {};
        const value: Stored = { ...positions, ...(refused ? { refused } : {}), ...(this.shown ? { alert: true } : {}) };
        try { await this.deps.save(JSON.stringify(value)); this.savedAt = Date.now(); attempt = 0; }
        catch (e) {
          this.dirty = true;
          if (attempt === 1) this.deps.log(`warning: the positions could not be saved: ${e instanceof Error ? e.message.slice(0, 100) : "unknown"}; trying again`);
          if (this.deps.signal.aborted && attempt >= 3) break;
          await sleep(Math.min(200 * attempt, 5_000));
        }
      }
      this.saving = undefined;
    })();
  }
}

function readRoom(row: any, stamp: number): Room | undefined {
  if (!row || typeof row.token !== "string" || !/^[a-z0-9]{4,30}$/.test(row.token) || !Number.isInteger(row.type) || !readable(row)) return undefined;
  const last = row.lastMessage && !Array.isArray(row.lastMessage) && Number.isSafeInteger(row.lastMessage.id) ? String(row.lastMessage.id) : undefined;
  // A sensitive conversation hides its last message, and an expired one is gone. Then the time tells that
  // there is news; one too fresh to be final differs at the next look, so the conversation is read again.
  const activity = Number(row.lastActivity) || 0, mark = last ?? (activity < stamp - overlapS ? `${activity}` : `${activity} at ${stamp}`);
  return { token: row.token, type: row.type, title: oneLine(row.displayName), activity, mark, ...(last ? { last } : {}) };
}
