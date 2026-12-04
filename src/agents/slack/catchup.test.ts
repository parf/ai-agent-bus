// T-87b: the catch-up after a start or a reconnect, driven through fixtures and
// counted Slack reads only (no live Slack, no timers of its own).
import { afterEach, expect, setSystemTime, test } from "bun:test";
import { CATCHUP_CAPS, CATCHUP_FALLBACK_MS, Catchup, type CatchupDeps } from "./catchup.ts";

afterEach(() => setSystemTime());

type Msg = { ts: string; user?: string; bot_id?: string; text?: string; thread_ts?: string; reply_count?: number; latest_reply?: string };
type Read = { method: string; params: Record<string, unknown> };

/** A Slack answer as slackWeb gives it: the body, with the HTTP status carried
 *  off the enumerable fields where httpStatusOf finds it. */
function answer(body: object, status = 200): any {
  return Object.defineProperty({ ...body }, "httpStatus", { value: status, enumerable: false });
}

// The catch-up's clock: every fixture message sits within its 24-hour window.
const NOW = Date.parse("2026-12-04T13:00:00Z");
const ts = (n: number) => `${NOW / 1000 - 7200 + n}.000100`;
const msg = (n: number, extra: Partial<Msg> = {}): Msg => ({ ts: ts(n), user: "U1", text: `m${n}`, ...extra });

/** A workspace whose history and replies follow Slack's paging: history is
 *  newest first, after `oldest` (exclusive), `limit` a page with a cursor;
 *  replies start with the thread's root. `fail` answers a call instead. */
function workspace(history: Record<string, Msg[]>, replies: Record<string, Msg[]> = {}, fail?: (r: Read, n: number) => any) {
  const reads: Read[] = [];
  const read: CatchupDeps["read"] = async (method, params) => {
    reads.push({ method, params });
    const failed = fail?.({ method, params }, reads.length);
    if (failed !== undefined) return failed;
    const limit = Number(params.limit ?? 100), from = Number(params.cursor ?? 0);
    if (method === "conversations.history") {
      const all = (history[String(params.channel)] ?? []).filter(m => params.oldest === undefined || Number(m.ts) > Number(params.oldest))
        .sort((a, b) => Number(b.ts) - Number(a.ts));
      const page = all.slice(from, from + limit), more = from + limit < all.length;
      return answer({ ok: true, messages: page, has_more: more, response_metadata: { next_cursor: more ? String(from + limit) : "" } });
    }
    const thread = replies[`${params.channel} ${params.ts}`] ?? [];
    const all = thread.filter(m => m.ts === params.ts || params.oldest === undefined || Number(m.ts) > Number(params.oldest));
    const page = all.slice(from, from + limit), more = from + limit < all.length;
    return answer({ ok: true, messages: page, has_more: more, response_metadata: { next_cursor: more ? String(from + limit) : "" } });
  };
  const count = (method: string) => reads.filter(r => r.method === method).length;
  return { read, reads, count };
}

/** A catch-up over stubbed deps; `admit` records each event id once delivered. */
function catchup(options: Partial<Omit<CatchupDeps, "channels">> & { marks?: Record<string, string> | undefined; channels?: string[] }) {
  const admitted: string[] = [], saved: [string, string][] = [], logs: string[] = [];
  const { marks: given, channels, ...over } = options;
  const marks = "marks" in options ? given : { C1: ts(0) };
  const deps: CatchupDeps = {
    read: workspace({}).read,
    channels: async () => channels ?? ["C1"],
    loadTs: async () => marks,
    saveTs: async (channel, at) => { saved.push([channel, at]); },
    admit: async (_event, id) => { admitted.push(id); },
    loadRoots: async () => [],
    identity: async () => ({ botUser: "UBOT", botId: "BBOT" }),
    now: () => NOW,
    log: line => logs.push(line),
    ...over,
  };
  return { c: new Catchup(deps), admitted, saved, logs };
}

const ids = (channel: string, ns: number[]) => ns.map(n => `${channel}:${ts(n)}`);

test("a restart after a gap delivers each missed message once, oldest first, and nothing from before its mark", async () => {
  const w = workspace({ C1: [msg(-1), msg(0), msg(1), msg(2), msg(3)] });
  const x = catchup({ read: w.read });
  const r = await x.c.run();
  expect(x.admitted).toEqual(ids("C1", [1, 2, 3]));
  expect(r).toEqual({ delivered: 3, gaps: 0 });
  // One page of history, read once: the catch-up asks per page, never per message.
  expect(w.count("conversations.history")).toBe(1);
});

test("a first start with no persisted mark reads no history and seeds each subscribed channel from now", async () => {
  const w = workspace({ C1: [msg(1)], C2: [msg(2)] });
  const x = catchup({ read: w.read, marks: undefined, channels: ["C1", "C2"] });
  const r = await x.c.run();
  expect(w.reads).toEqual([]);
  expect(x.admitted).toEqual([]);
  expect(r.delivered).toBe(0);
  expect(x.saved.map(([c]) => c).sort()).toEqual(["C1", "C2"]);
  for (const [, at] of x.saved) expect(Math.abs(Number(at) * 1000 - NOW)).toBeLessThan(1000);
});

test("a corrupt persisted mark falls back to the last 24 hours and never throws", async () => {
  const w = workspace({ C1: [] });
  const x = catchup({ read: w.read, marks: { C1: "not-a-ts" } });
  await expect(x.c.run()).resolves.toBeDefined();
  const oldest = Number(w.reads.find(r => r.method === "conversations.history")?.params.oldest);
  expect(Math.abs(oldest * 1000 - (NOW - CATCHUP_FALLBACK_MS))).toBeLessThan(1000);
});

test("250 missed messages deliver the 200-message cap and count one gap", async () => {
  const many = Array.from({ length: 250 }, (_, i) => msg(i + 1));
  const w = workspace({ C1: many });
  const x = catchup({ read: w.read });
  const r = await x.c.run();
  expect(CATCHUP_CAPS.perChannel).toBe(200);
  expect(x.admitted.length).toBe(200);
  expect(new Set(x.admitted).size).toBe(200);
  const order = x.admitted.map(id => Number(id.split(":")[1]));
  expect(order).toEqual([...order].sort((a, b) => a - b));
  expect(r.gaps).toBe(1);
  expect(x.c.gaps).toBe(1);
});

test("replies are read for at most 20 threads and at most 100 replies each", async () => {
  const roots = Array.from({ length: 25 }, (_, i) => msg(i + 1, { reply_count: 150, latest_reply: ts(1000 + i) }));
  const replies: Record<string, Msg[]> = {};
  for (const [i, root] of roots.entries())
    replies[`C1 ${root.ts}`] = [root, ...Array.from({ length: 150 }, (_, j) => msg(2000 + i * 200 + j, { thread_ts: root.ts }))];
  const w = workspace({ C1: roots }, replies);
  const x = catchup({ read: w.read });
  await x.c.run();
  expect(CATCHUP_CAPS).toEqual({ perChannel: 200, threads: 20, repliesPerThread: 100 });
  const threads = new Set(w.reads.filter(r => r.method === "conversations.replies").map(r => String(r.params.ts)));
  expect(threads.size).toBeLessThanOrEqual(20);
  for (const root of roots) {
    const thread = replies[`C1 ${root.ts}`]!.slice(1).map(m => `C1:${m.ts}`);
    expect(x.admitted.filter(id => thread.includes(id)).length).toBeLessThanOrEqual(100);
  }
  expect(new Set(x.admitted).size).toBe(x.admitted.length);
  expect(x.c.gaps).toBe(1); // the thread and reply caps both cut it short: one gap
});

test("a watched root with 150 old replies still has its 2 new replies read and delivered", async () => {
  const root = msg(-1000, { reply_count: 152, latest_reply: ts(6) });
  const old = Array.from({ length: 150 }, (_, j) => msg(-900 + j, { thread_ts: root.ts }));
  const fresh = [msg(5, { thread_ts: root.ts }), msg(6, { thread_ts: root.ts })];
  const w = workspace({ C1: [] }, { [`C1 ${root.ts}`]: [root, ...old, ...fresh] });
  const x = catchup({ read: w.read, loadRoots: async () => [root.ts] });
  await x.c.run();
  expect(x.admitted).toEqual(ids("C1", [5, 6]));
  expect(x.c.gaps).toBe(0);
});

test("a 429 stops that channel's catch-up, counts the gap, and nothing asks Slack again later", async () => {
  setSystemTime(new Date("2026-12-04T13:00:00Z"));
  const root = msg(1, { reply_count: 2, latest_reply: ts(3) });
  // History is read; the thread's replies answer 429.
  const w = workspace({ C1: [root, msg(2)] }, { [`C1 ${root.ts}`]: [root, msg(3, { thread_ts: root.ts })] },
    r => r.method === "conversations.replies" ? answer({ ok: false, error: "ratelimited" }, 429) : undefined);
  const x = catchup({ read: w.read });
  const r = await x.c.run();
  const before = w.reads.length;
  expect(r.gaps).toBe(1);
  expect(w.count("conversations.replies")).toBe(1);
  expect(x.admitted).not.toContain(`C1:${ts(3)}`);
  // No timer of its own: an hour later nothing has asked Slack again.
  setSystemTime(new Date("2026-12-04T14:00:00Z"));
  await Bun.sleep(50);
  expect(w.reads.length).toBe(before);
});

test("an error status with an ok:true body is a failed read: the page is not delivered and the gap is counted", async () => {
  const w = workspace({ C1: [msg(1), msg(2)] }, {}, r => r.method === "conversations.history" ? answer({ ok: true, messages: [msg(1), msg(2)], has_more: false }, 503) : undefined);
  const x = catchup({ read: w.read });
  const r = await x.c.run();
  expect(x.admitted).toEqual([]);
  expect(r.gaps).toBe(1);
});

test("a failed delivery stops that channel's catch-up at the message that failed and counts one gap", async () => {
  const w = workspace({ C1: [msg(1), msg(2), msg(3)] });
  const admitted: string[] = [];
  const x = catchup({ read: w.read, admit: async (_e, id) => { if (id === `C1:${ts(2)}`) throw new Error("delivery failed"); admitted.push(id); } });
  const r = await x.c.run();
  expect(admitted).toEqual(ids("C1", [1]));
  expect(r.gaps).toBe(1);
});

test("a persisted root older than the window still has its new reply read and delivered once", async () => {
  const root = msg(-500, { reply_count: 1, latest_reply: ts(5) });
  const w = workspace({ C1: [msg(1)] }, { [`C1 ${root.ts}`]: [root, msg(5, { thread_ts: root.ts })] });
  const x = catchup({ read: w.read, loadRoots: async channel => channel === "C1" ? [root.ts] : [] });
  await x.c.run();
  expect(w.reads.filter(r => r.method === "conversations.replies").map(r => r.params.ts)).toEqual([root.ts]);
  expect(x.admitted.filter(id => id === `C1:${ts(5)}`)).toHaveLength(1);
  expect(x.admitted).not.toContain(`C1:${root.ts}`);
});

test("no identity, no catch-up: nothing is read or admitted", async () => {
  const w = workspace({ C1: [msg(1)] });
  const x = catchup({ read: w.read, identity: async () => undefined });
  await x.c.run();
  expect(w.reads).toEqual([]);
  expect(x.admitted).toEqual([]);
});

test("five quick reconnects run one catch-up and at most one more", async () => {
  let release!: () => void;
  const gate = new Promise<void>(r => { release = r; });
  const inner = workspace({ C1: [msg(1)] });
  let runs = 0;
  const x = catchup({
    read: async (m, p) => { await gate; return inner.read(m, p); },
    loadTs: async () => { runs++; return { C1: ts(0) }; },
  });
  for (let i = 0; i < 5; i++) x.c.request();
  await Bun.sleep(20);
  release();
  for (let i = 0; i < 50 && inner.reads.length < 2; i++) await Bun.sleep(10);
  await Bun.sleep(50);
  expect(runs).toBeGreaterThanOrEqual(1);
  expect(runs).toBeLessThanOrEqual(2);
  expect(inner.count("conversations.history")).toBeLessThanOrEqual(2);
});

// The intake side: catch-up items go through the real forwarder, the same
// path and seen-set as live events, so overlap, the mark and own posts are
// decided there. A small queue shows a catch-up burst never pushes out a live event.
process.env.SLACK_AGENT_QUEUE = "3";
const { Forwarder } = await import("./forward.ts?catchup-fixture");
delete process.env.SLACK_AGENT_QUEUE;

function intake(over: { deliver?: (text: string) => Promise<void>; watched?: string[] } = {}) {
  const sent: string[] = [], steps: string[] = [], roots: string[] = [];
  const f = new Forwarder({
    subscriptions: {
      deliver: async (_channel: string, _author: string, _text: string, body: string) => {
        const text = JSON.parse(body).text;
        await over.deliver?.(text);
        sent.push(text); steps.push(`deliver ${text}`);
        return { matched: 1, sent: 1, dropped: 0 };
      },
      close: () => {},
    },
    userName: async () => "Ada", channelName: async () => "#dev",
    identity: async () => ({ botUser: "UBOT", botId: "BBOT", url: "https://t" }),
    posted: async () => false,
    saveTs: async (channel: string, at: string) => { steps.push(`save ${channel} ${at}`); },
    watchedAuthors: async () => over.watched ?? [],
    rememberRoot: async (channel: string, at: string) => { roots.push(`${channel} ${at}`); },
    log: () => {}, scrub: (s: string) => s,
  } as any);
  return { f, sent, steps, roots };
}
const live = (m: Msg, channel = "C1") => ({ type: "message", channel, ...m });

test("a live event that overlaps the catch-up is delivered once", async () => {
  const x = intake();
  const inner = workspace({ C1: [msg(1), msg(2), msg(3)] });
  const c = catchup({
    read: async (m, p) => {
      // The socket hands over msg 2 while the catch-up is reading its page.
      x.f.admit(live(msg(2)), `C1:${ts(2)}`)?.catch?.(() => {});
      return inner.read(m, p);
    },
    admit: (event, id) => x.f.admit(event, id),
  });
  await c.c.run();
  await x.f.stop(2000);
  expect(x.sent.filter(t => t === "m2")).toHaveLength(1);
  expect([...x.sent].sort()).toEqual(["m1", "m2", "m3"]);
});

test("the mark advances per message only after its delivery; a failed delivery leaves it where it was", async () => {
  const x = intake({ deliver: async text => { if (text === "m2") throw new Error("bus down"); } });
  const w = workspace({ C1: [msg(1), msg(2), msg(3)] });
  const c = catchup({ read: w.read, admit: (event, id) => x.f.admit(event, id) });
  await c.c.run();
  await x.f.stop(2000);
  expect(x.steps).toEqual(["deliver m1", `save C1 ${ts(1)}`]);
});

test("the agent's own posts in the window are not forwarded, with no record of having posted them", async () => {
  const x = intake();
  const w = workspace({ C1: [msg(1), msg(2, { user: "UBOT" }), msg(3, { user: undefined, bot_id: "BBOT" }), msg(4)] });
  const c = catchup({ read: w.read, admit: (event, id) => x.f.admit(event, id) });
  await c.c.run();
  await x.f.stop(2000);
  expect(x.sent).toEqual(["m1", "m4"]);
});

test("a live root by a thread-reply= author is remembered, so a reply under it while the agent is down is caught up; other roots and replies are not", async () => {
  const x = intake({ watched: ["UBUILD", "BBUILD"] });
  x.f.admit(live(msg(1, { user: "UBUILD" })), `C1:${ts(1)}`)?.catch?.(() => {});
  x.f.admit(live(msg(2, { user: undefined, bot_id: "BBUILD" })), `C1:${ts(2)}`)?.catch?.(() => {});
  x.f.admit(live(msg(3, { user: "U1" })), `C1:${ts(3)}`)?.catch?.(() => {});
  x.f.admit(live(msg(4, { user: "UBUILD", thread_ts: ts(1) })), `C1:${ts(4)}`)?.catch?.(() => {});
  await x.f.stop(2000);
  expect(x.roots).toEqual([`C1 ${ts(1)}`, `C1 ${ts(2)}`]);
});

test("a catch-up burst larger than the queue never drops a live event", async () => {
  const x = intake();
  const many = Array.from({ length: 10 }, (_, i) => msg(i + 1));
  const inner = workspace({ C1: many, C2: [] });
  let fired = false;
  const c = catchup({
    channels: ["C1"],
    read: inner.read,
    admit: async (event, id) => {
      await x.f.admit(event, id);
      if (!fired && id === `C1:${ts(5)}`) { fired = true; x.f.admit(live(msg(99), "C2"), `C2:${ts(99)}`)?.catch?.(() => {}); }
    },
  });
  await c.c.run();
  await x.f.stop(2000);
  expect(x.sent).toContain("m99");
  expect(x.sent.filter(t => t !== "m99")).toHaveLength(10);
  expect(x.f.dropped).toBe(0);
});

// The persisted state: its own key, bounded, never a crash.
import { CatchupStore, parseCatchup } from "./catchup-store.ts";
import { routeLifetimeMs } from "../shared/router.ts";

function store(initial?: string, opts: { failSet?: boolean; failGet?: boolean } = {}) {
  let value = initial, writes = 0, clock = NOW;
  const logs: string[] = [];
  const s = new CatchupStore({
    get: async () => { if (opts.failGet) throw new Error("bus down"); return value; },
    set: async v => { if (opts.failSet) throw new Error("bus down"); value = v; writes++; },
    now: () => clock,
    log: line => logs.push(line),
  });
  return { s, value: () => value, writes: () => writes, logs, tick: (ms: number) => { clock += ms; } };
}

test("the store has no marks before any is saved, keeps each channel's newest, and never moves one back", async () => {
  const x = store();
  expect(await x.s.loadTs()).toBeUndefined();
  await x.s.saveTs("C1", ts(5));
  await x.s.saveTs("C1", ts(3));
  await x.s.saveTs("C1", ts(7));
  expect(await x.s.loadTs()).toEqual({ C1: ts(7) });
  expect(x.writes()).toBe(2);
});

test("a stored value that does not read is no state, so the next pass seeds from now; a corrupt mark is kept for the 24-hour window", async () => {
  expect(await store("{not json").s.loadTs()).toBeUndefined();
  expect(await store("[]").s.loadTs()).toBeUndefined();
  expect(await store(JSON.stringify({ ts: { C1: "garbage" } })).s.loadTs()).toEqual({ C1: "garbage" });
  expect(parseCatchup(JSON.stringify({ ts: {}, roots: { C1: [{ ts: "x", at: 1 }, { ts: ts(1), at: NOW }] } }))!.roots).toEqual({ C1: [{ ts: ts(1), at: NOW }] });
});

test("a read or write the bus refuses is logged, never thrown", async () => {
  const down = store(undefined, { failSet: true });
  await expect(down.s.saveTs("C1", ts(1))).resolves.toBeUndefined();
  expect(down.logs.some(l => l.includes("could not be saved"))).toBe(true);
  const unread = store(undefined, { failGet: true });
  expect(await unread.s.loadTs()).toBeUndefined();
  expect(unread.logs.some(l => l.includes("could not be read"))).toBe(true);
});

test("watched roots are bounded: newest 20 a channel, each kept for the route lifetime", async () => {
  const x = store();
  for (let i = 1; i <= 25; i++) await x.s.rememberRoot("C1", ts(i));
  const roots = await x.s.loadRoots("C1");
  expect(roots).toHaveLength(20);
  expect(roots[0]).toBe(ts(25));
  expect(roots).not.toContain(ts(5));
  x.tick(routeLifetimeMs + 1);
  expect(await x.s.loadRoots("C1")).toEqual([]);
});

test("only subscribed channels keep a mark or roots", async () => {
  const x = store();
  await x.s.saveTs("C1", ts(1)); await x.s.saveTs("C2", ts(1)); await x.s.rememberRoot("C2", ts(1));
  await x.s.retain(["C1"]);
  expect(await x.s.loadTs()).toEqual({ C1: ts(1) });
  expect(await x.s.loadRoots("C2")).toEqual([]);
  expect(JSON.parse(x.value()!)).toEqual({ ts: { C1: ts(1) }, roots: {} });
});
