import { expect, setSystemTime, test } from "bun:test";
import { BusUnreachable, UncertainOutcome } from "../../clients/typescript/src/index.js";
import { SlackRouter } from "./routing.ts";
process.env.SLACK_AGENT_QUEUE = "3";
// A distinct module instance pins this fixture even if J22 imported the default first.
const { Forwarder, identityGiveMs, identityRetry } = await import("./forward.ts?queue-fixture");
delete process.env.SLACK_AGENT_QUEUE;
const event = (text = "x", extra = {}) => ({ type: "message", channel: "C1", user: "U1", text, ts: text, ...extra });
function fixture(over: any = {}) {
  const sent: string[] = [], logs: string[] = [];
  let closed = 0;
  const subscriptions = { deliver: async (_channel: string, _author: string, _text: string, body: string) => { sent.push(JSON.parse(body).text); return { matched: 1, sent: 1, dropped: 0 }; }, close: () => { closed++; } };
  const f = new Forwarder({ subscriptions, userName: async () => "Ada", channelName: async () => "#dev", identity: async () => ({ url: "https://t" }), posted: async () => false, log: s => logs.push(s), scrub: s => s, ...over });
  return { f, sent, logs, closed: () => closed };
}

test("slow forwarding never delays admission; a full queue keeps newest events and counts losses", async () => {
  const sent: string[] = []; let release!: () => void;
  const gate = new Promise<void>(r => { release = r; });
  const { f } = fixture({ subscriptions: { deliver: async (_c: string, _a: string, text: string) => { await gate; sent.push(text); }, close: () => {} } });
  const started = performance.now();
  for (let i = 0; i < 10; i++) f.admit(event(`m${i}`), `E${i}`);
  expect(performance.now() - started).toBeLessThan(50);
  release(); await f.stop(2000);
  expect(sent).toEqual(["m0", "m7", "m8", "m9"]); expect(f.dropped).toBe(6);
});

test("duplicate provider event ids do not make duplicate copies", async () => {
  const x = fixture(); x.f.admit(event("one"), "same"); x.f.admit(event("one"), "same"); x.f.admit(event("two"), "different");
  await x.f.stop(2000); expect(x.sent).toEqual(["one", "two"]);
});

test("unknown identity and own posted messages forward nothing; shared-token messages still forward", async () => {
  const unknown = fixture({ identity: async () => undefined, identityRetryMs: [1, 1] }); unknown.f.admit(event(), "unknown"); await unknown.f.stop(1000); expect(unknown.sent).toEqual([]);
  const own = fixture({ identity: async () => ({ botUser: "UBOT" }), posted: async (_c: string, ts: string) => ts === "mine" });
  own.f.admit(event("mine", { user: "UBOT" }), "own"); own.f.admit(event("shared", { user: "UBOT" }), "shared");
  await own.f.stop(1000); expect(own.sent).toEqual(["shared"]);
});

test("an identity that Slack has not given yet is asked for again, and the event waits instead of being lost", async () => {
  let asked = 0;
  const x = fixture({ identity: async () => (++asked < 3 ? undefined : {}), identityRetryMs: [1, 1, 1] });
  x.f.admit(event("late"), "late-1"); x.f.admit(event("later"), "late-2");
  await x.f.stop(2000);
  expect(x.sent).toEqual(["late", "later"]); expect(asked).toBe(4); // 3 for the first event, 1 for the second
  expect(x.logs.filter(l => l.includes("warning"))).toEqual([]);
});

test("a definitive refusal of the identity is not waited out, a try-again answer is, and each is counted", async () => {
  for (const [retryable, calls] of [[false, 1], [true, 4], [undefined, 4]] as const) {
    let asked = 0;
    const x = fixture({ identity: async () => { asked++; return undefined; }, identityRetryMs: [1, 1, 1], ...(retryable === undefined ? {} : { identityRetryable: () => retryable }) });
    x.f.admit(event("refused"), "r-" + retryable);
    await x.f.stop(2000);
    expect(asked).toBe(calls);
    expect(x.sent).toEqual([]);
    expect(x.logs.filter(l => l.includes("warning")).length).toBe(1);
  }
});

test("a bus or secret hiccup is asked again per event (4 calls) but does not hold the start; a refusal is neither", async () => {
  expect(identityRetry("slack-transient")).toEqual({ atStart: true, perEvent: true });
  expect(identityRetry("bus")).toEqual({ atStart: false, perEvent: true });
  expect(identityRetry("refused")).toEqual({ atStart: false, perEvent: false });
  for (const cause of ["slack-transient", "bus", "refused"] as const) {
    let asked = 0;
    const x = fixture({ identity: async () => { asked++; return undefined; }, identityRetryMs: [1, 1, 1], identityRetryable: () => identityRetry(cause).perEvent });
    x.f.admit(event("hiccup"), "h-" + cause);
    await x.f.stop(2000);
    expect(asked).toBe(cause === "refused" ? 1 : 4);
  }
});

test("an event lost for want of an identity is logged at warning with its channel and ts, never its text", async () => {
  const x = fixture({ identity: async () => undefined, identityRetryMs: [1, 1] });
  x.f.admit(event("secret body text", { ts: "1700.5" }), "gone");
  await x.f.stop(2000);
  expect(x.sent).toEqual([]);
  const lines = x.logs.filter(l => l.includes("warning"));
  expect(lines.length).toBe(1); expect(lines[0]).toContain("C1"); expect(lines[0]).toContain("1700.5"); expect(lines[0]).not.toContain("secret body text");
});

test("edits and deletes are not forwarded; thread broadcasts and bot posts are", async () => {
  const x = fixture();
  for (const subtype of ["message_changed", "message_deleted", "thread_broadcast", "bot_message"]) x.f.admit(event(subtype, { subtype }), subtype);
  await x.f.stop(1000); expect(x.sent).toEqual(["thread_broadcast", "bot_message"]);
});

test("routing drop stops subscriptions, while a routing failure does not gate them", async () => {
  const drop = fixture({ route: async () => false }); drop.f.admit(event(), "drop"); await drop.f.stop(1000); expect(drop.sent).toEqual([]);
  let attempts = 0;
  const fail = fixture({ route: async () => { attempts++; throw Object.assign(Error("no"), { status: 403 }); } });
  fail.f.admit(event(), "failure"); await fail.f.stop(1000); expect(fail.sent).toEqual(["x"]); expect(attempts).toBe(1);
});

test("pre-send routing failures retry boundedly without retrying subscription copies", async () => {
  let attempts = 0;
  const x = fixture({ route: async () => { attempts++; throw Error("unavailable"); } });
  x.f.admit(event(), "routing"); await x.f.stop(2000); expect(attempts).toBe(3); expect(x.sent).toEqual(["x"]);
});

for (const { label, where, error, routes, sends, reason } of [
  { label: "uncertain send", where: "send", error: new UncertainOutcome("the bus reply was lost"),
    routes: 1, sends: 1, reason: "delivery uncertain; not sent again" },
  { label: "unreachable send", where: "send", error: new BusUnreachable("no daemon"),
    routes: 3, sends: 3, reason: "handling failed after 3 attempts" },
  { label: "uncertain pre-send write", where: "set", error: new UncertainOutcome("the KV reply was lost"),
    routes: 3, sends: 0, reason: "handling failed after 3 attempts" },
]) {
  test(`Slack routes a message with an ${label}`, async () => {
    let attempts = 0;
    let sendAttempts = 0;
    const router = new SlackRouter({
      self: "#slack@t",
      config: async () => ({ enabled: true, tags: { pinned: "#session@t" }, users: { U1: "Ada" }, route: "#session@t" }),
      get: async () => undefined,
      set: async () => { if (where === "set") throw error; },
      send: async () => { sendAttempts++; throw error; },
      tell: async () => "0.0",
      log: () => {},
    });
    const x = fixture({ route: async (message: ReturnType<typeof event>) => { attempts++; return router.event(message); } });
    x.f.admit(event("hello", { channel_type: "im", ts: "12.34" }), "route-fixture");
    await x.f.stop(2000);
    expect(attempts).toBe(routes);
    expect(sendAttempts).toBe(sends);
    expect(x.logs).toEqual([`routing: message C1:12.34: ${reason}; moving on`]);
    expect(x.sent).toEqual(["hello"]);
  });
}

test("stop is bounded, closes shared workers and refuses further intake", async () => {
  let closed = 0;
  const x = fixture({ subscriptions: { deliver: () => new Promise(() => {}), close: () => { closed++; } } });
  x.f.admit(event(), "one");
  const result = await Promise.race([x.f.stop(50).then(() => "stopped"), Bun.sleep(1000).then(() => "hung")]);
  expect(result).toBe("stopped"); expect(closed).toBe(1);
});

test("the start-up identity wait takes only a positive whole number; anything else is an error", () => {
  expect(identityGiveMs(undefined)).toEqual({ ms: 20_000 });
  expect(identityGiveMs("1500")).toEqual({ ms: 1500 });
  for (const bad of ["abc", "", "-5", "0", "1.5", "1e3", " 7", "99999999999"]) {
    expect(identityGiveMs(bad)).toEqual({ error: "SLACK_AGENT_IDENTITY_GIVE_MS must be a positive whole number of milliseconds" });
  }
});

// --- T-87: mentions, thread-reply permalink, and the event-driven parent cache ---
const { mentionedIds, permalinkOf, ParentCache } = await import("./forward.ts?queue-fixture");
const { routeLifetimeMs } = await import("../shared/router.ts");

// A forwarder whose mock subscriptions behaves like a thread-reply subscription
// on channel C1: it always consults the parents supplier and records the facts
// and body each copy carries, plus how many times the one bounded lookup ran.
function audienceFixture(over: any = {}) {
  const facts: any[] = [], logs: string[] = [];
  let replyCalls = 0;
  const { parent, ...deps } = over; // `parent` sets the lookup result; the counter always runs
  const subscriptions = {
    deliver: async (_c: string, _a: string, _t: string, body: string, _topic: string, f: any) => {
      const parents = f?.parents ? await f.parents() : undefined;
      facts.push({ mentioned: f?.mentioned, parents, body: JSON.parse(body) });
      return { matched: 0, sent: 0, dropped: 0 };
    },
    close: () => {},
  };
  const result = parent ?? (async () => ({ user: "UPARENT" }));
  const replyParent = async (c: string, t: string) => { replyCalls++; return result(c, t); };
  const f = new Forwarder({ subscriptions, userName: async () => "", channelName: async () => "#dev",
    identity: async () => ({ botUser: "UBOT", url: "https://t" }), posted: async () => false,
    replyParent, log: (s: string) => logs.push(s), scrub: (s: string) => s, ...deps });
  return { f, facts, logs, replyCalls: () => replyCalls };
}

test("mentionedIds reads <@U…> tokens, with or without a label, once each", () => {
  expect(mentionedIds("hi <@U9> and <@U9|ada> and <@W7>")).toEqual(["U9", "W7"]);
  expect(mentionedIds("no mentions here, user@example.com")).toEqual([]);
});

test("permalinkOf builds the archive link locally, with the thread query for a reply", () => {
  expect(permalinkOf("https://t", "C1", "1700.5")).toBe("https://t/archives/C1/p17005");
  expect(permalinkOf("https://t/", "C1", "1700.5", "1600.1")).toBe("https://t/archives/C1/p17005?thread_ts=1600.1&cid=C1");
  expect(permalinkOf(undefined, "C1", "1700.5")).toBeUndefined();
  expect(permalinkOf("not a url", "C1", "1700.5")).toBeUndefined();
});

test("a forwarded copy carries the message mentions and a permalink", async () => {
  const x = audienceFixture();
  x.f.admit(event("hi <@U9>", { ts: "1700.5" }), "e1");
  await x.f.stop(1000);
  expect(x.facts[0].mentioned).toEqual(["U9"]);
  expect(x.facts[0].body.permalink).toBe("https://t/archives/C1/p17005");
});

test("a reply's copy carries thread_ts and the thread permalink", async () => {
  const x = audienceFixture();
  x.f.admit(event("re", { ts: "1700.9", thread_ts: "1600.1", parent_user_id: "UPAR" }), "e1");
  await x.f.stop(1000);
  expect(x.facts[0].body.thread_ts).toBe("1600.1");
  expect(x.facts[0].body.permalink).toBe("https://t/archives/C1/p17009?thread_ts=1600.1&cid=C1");
});

test("the workspace URL being unknown drops the permalink and is logged once", async () => {
  const x = audienceFixture({ identity: async () => ({ botUser: "UBOT" }) });
  x.f.admit(event("a", { ts: "1.1" }), "e1"); x.f.admit(event("b", { ts: "2.2" }), "e2");
  await x.f.stop(1000);
  expect(x.facts.every(f => f.body.permalink === undefined)).toBe(true);
  expect(x.logs.filter(l => l.includes("workspace URL is unknown"))).toHaveLength(1);
});

test("event-driven parent: parent_user_id needs no lookup", async () => {
  const x = audienceFixture();
  x.f.admit(event("re", { ts: "r1", thread_ts: "t1", parent_user_id: "UPAR" }), "e1");
  await x.f.stop(1000);
  expect(x.facts[0].parents).toEqual(["UPAR"]);
  expect(x.replyCalls()).toBe(0);
});

test("event-driven parent: a reply after a seen root needs no lookup", async () => {
  const x = audienceFixture();
  x.f.admit(event("root", { ts: "t1", user: "UROOT" }), "root"); // recorded by ts as it is seen
  x.f.admit(event("re", { ts: "r1", thread_ts: "t1" }), "re");
  await x.f.stop(1000);
  expect(x.facts.find(f => f.body.ts === "r1").parents).toEqual(["UROOT"]);
  expect(x.replyCalls()).toBe(0);
});

test("event-driven parent: an unseen thread is looked up exactly once, then cached", async () => {
  const x = audienceFixture();
  x.f.admit(event("re1", { ts: "r1", thread_ts: "t9" }), "re1");
  x.f.admit(event("re2", { ts: "r2", thread_ts: "t9" }), "re2");
  await x.f.stop(1000);
  expect(x.replyCalls()).toBe(1);
  expect(x.facts.map(f => f.parents)).toEqual([["UPARENT"], ["UPARENT"]]);
});

test("event-driven parent: a reply hours after a seen root still needs no lookup", async () => {
  // A parent author never changes, so a seen root's entry lives the thread-link
  // lifetime, not minutes: a bot asks, the answer comes hours later, no lookup.
  try {
    setSystemTime(new Date(0));
    const x = audienceFixture();
    x.f.admit(event("root", { ts: "t1", user: "UROOT" }), "root");
    for (let i = 0; i < 200 && x.facts.length < 1; i++) await Bun.sleep(5); // root recorded
    setSystemTime(new Date(6 * 60 * 60 * 1000)); // six hours later
    x.f.admit(event("re", { ts: "r1", thread_ts: "t1" }), "re");
    await x.f.stop(1000);
    expect(x.replyCalls()).toBe(0);
    expect(x.facts.find(f => f.body.ts === "r1").parents).toEqual(["UROOT"]);
  } finally {
    setSystemTime();
  }
});

test("event-driven parent: a lookup failure forwards no parent, counted and logged", async () => {
  const x = audienceFixture({ parent: async () => undefined });
  x.f.admit(event("re", { ts: "r1", thread_ts: "t9" }), "re");
  await x.f.stop(1000);
  expect(x.facts[0].parents).toEqual([]); // no parent, so the thread arm cannot match
  expect(x.f.parentFailures).toBe(1);
  expect(x.logs.filter(l => l.includes("could not be read"))).toHaveLength(1);
});

test("event-driven parent: a failed lookup is cached negatively; a second reply makes no new call", async () => {
  const x = audienceFixture({ parent: async () => undefined });
  x.f.admit(event("re1", { ts: "r1", thread_ts: "t9" }), "re1");
  x.f.admit(event("re2", { ts: "r2", thread_ts: "t9" }), "re2");
  await x.f.stop(1000);
  expect(x.replyCalls()).toBe(1); // one lookup total: the second reply hit the negative cache
  expect(x.facts.map(f => f.parents)).toEqual([[], []]); // neither forwarded by thread-reply
  expect(x.logs.filter(l => l.includes("could not be read"))).toHaveLength(1); // only the real failure logs
});

test("event-driven parent: the negative cache is short-lived; after its window, one new try", async () => {
  try {
    setSystemTime(new Date(0));
    const x = audienceFixture({ parent: async () => undefined });
    x.f.admit(event("re1", { ts: "r1", thread_ts: "t9" }), "re1");
    for (let i = 0; i < 200 && x.facts.length < 1; i++) await Bun.sleep(5);
    expect(x.replyCalls()).toBe(1);
    setSystemTime(new Date(11 * 60 * 1000)); // eleven minutes later, past the ten-minute window
    x.f.admit(event("re2", { ts: "r2", thread_ts: "t9" }), "re2");
    await x.f.stop(1000);
    expect(x.replyCalls()).toBe(2); // exactly one new try
  } finally {
    setSystemTime();
  }
});

test("event-driven parent: replies never evict their own root from the bounded cache", async () => {
  const cache = new ParentCache(routeLifetimeMs, 10 * 60_000, 2); // a tiny size bound
  const x = audienceFixture({ parentCache: cache, parent: async () => ({ user: "ULOOKED_UP" }) });
  x.f.admit(event("root", { ts: "t1", user: "UROOT" }), "root");
  for (let i = 0; i < 5; i++) x.f.admit(event(`re${i}`, { ts: `r${i}`, thread_ts: "t1" }), `re${i}`);
  await x.f.stop(2000);
  // Replies are not recorded, so the root is never evicted and never looked up.
  expect(x.replyCalls()).toBe(0);
  expect(x.facts.filter(f => f.body.thread_ts === "t1").every(f => f.parents.includes("UROOT"))).toBe(true);
});
