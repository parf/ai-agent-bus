import { afterAll, afterEach, beforeAll, expect, test } from "bun:test";
import { spawn, type Subprocess } from "bun";
import { join } from "node:path";
import { startFixture, type Fixture } from "./daemon.ts";
import { Bus, type CallOutcome } from "../../clients/typescript/src/index.js";
import { SocketMode } from "./socket.ts";

// S.5 forwarding and S.6 reconnect (Plans/R1.2/done/slack/TODO.md): a fake Slack
// with a Socket Mode websocket feeds events to the real agent over a real
// daemon, and what reaches each target's inbox is counted there.
const t = (name: string, fn: () => Promise<void>) => test(name, fn, 40000);

let fx: Fixture;
let agent: Subprocess;
let ownerCaller: string;
const pid = process.pid;
const name = `#slack-fwd-${pid}@t`;
const target = `#target-${pid}@t`;
const closed = `#closed-${pid}@t`;
const news = `news-${pid}@t`;
const r1 = `#r1-${pid}@t`;
const r2 = `#r2-${pid}@t`;
let tokens: Record<string, string> = {};
let fake: ReturnType<typeof Bun.serve>;
let sockets: any[] = [];
let upgrades = 0;
let acks: string[] = [];
let envelope = 0;
let posts = 0;
let lists = 0;
let repliesHits = 0; // conversations.replies requests the fake served
let repliesStatus = 0; // 0 = answer a parent; >=400 = that HTTP status (429 carries retry-after)
let history: Record<string, any[]> = {}; // conversations.history per channel, newest first
let historyHits = 0;

function push(event: any, eventId = `Ev${++envelope}`): string {
  const id = `env-${envelope}-${Math.random()}`;
  for (const ws of sockets) ws.send(JSON.stringify({ envelope_id: id, type: "events_api", payload: { event_id: eventId, event } }));
  return id;
}

beforeAll(async () => {
  fx = await startFixture();
  ownerCaller = fx.ownerToken; // the Owner itself: it holds the generated owner role
  for (const n of [name]) await fx.call(fx.ownerToken, "POST", "/register", { name: n, kind: "agent", allow: ["*"] });
  for (const n of [target, r1, r2]) await fx.call(fx.ownerToken, "POST", "/register", { name: n, kind: "agent", allow: [name, news] });
  await fx.call(fx.ownerToken, "POST", "/register", { name: closed, kind: "agent" }); // admits nobody but its Owner
  await fx.call(fx.ownerToken, "POST", "/register", { name: news, kind: "pubsub", allow: [name] });
  await fx.call(fx.ownerToken, "POST", "/manage", { name: news, subs: [r1, r2] });
  for (const n of [name, target, r1, r2, closed]) tokens[n] = (await fx.call(fx.ownerToken, "POST", "/token", { name: n })).token;
  fake = Bun.serve({
    port: 0, hostname: "127.0.0.1",
    async fetch(req, server) {
      const path = new URL(req.url).pathname;
      if (path === "/socket") return server.upgrade(req) ? undefined : new Response("no", { status: 400 });
      const method = path.slice("/api/".length);
      if (method === "apps.connections.open") return Response.json({ ok: true, url: `ws://127.0.0.1:${fake.port}/socket` });
      if (method === "auth.test") return Response.json({ ok: true, user: "slackbot", user_id: "UBOT", bot_id: "BBOT", team: "T", url: "https://t" });
      if (method === "chat.postMessage") {
        // Slack's event for the post outruns the post's own answer.
        const ts = `77.${++posts}`;
        push({ type: "message", subtype: "bot_message", channel: "C1", bot_id: "BBOT", text: "mine", ts });
        await Bun.sleep(300);
        return Response.json({ ok: true, channel: "C1", ts });
      }
      const people = [{ id: "U1", name: "ada" }, { id: "U2", name: "bob", profile: { email: "bob@x.com" } }, { id: "UBUILD", name: "buildbot", is_bot: true, profile: { bot_id: "BBUILD" } }];
      if (method === "users.list") return Response.json({ ok: true, members: people });
      if (["users.info", "users.lookupByEmail", "bots.info"].includes(method)) {
        const args = new URLSearchParams(await req.text());
        if (method === "bots.info") return Response.json(args.get("bot") === "BBUILD" ? { ok: true, bot: { id: "BBUILD" } } : { ok: false, error: "bot_not_found" });
        const user = people.find(p => method === "users.info" ? p.id === args.get("user") : p.profile?.email === args.get("email"));
        return Response.json(user ? { ok: true, user } : { ok: false, error: "user_not_found" });
      }
      if (method === "conversations.list") lists++;
      if (method === "conversations.list") return Response.json({ ok: true, channels: [{ id: "C1", name: "dev" }, { id: "C2", name: "ops" }] });
      if (method === "conversations.history") {
        historyHits++;
        const args = new URLSearchParams(await req.text());
        const oldest = Number(args.get("oldest") ?? 0);
        return Response.json({ ok: true, messages: (history[args.get("channel") ?? ""] ?? []).filter(m => Number(m.ts) > oldest), has_more: false });
      }
      if (method === "conversations.replies") {
        repliesHits++;
        if (repliesStatus >= 400) return new Response(JSON.stringify({ ok: false, error: "err" }), { status: repliesStatus, headers: { "content-type": "application/json", ...(repliesStatus === 429 ? { "retry-after": "1" } : {}) } });
        const args = new URLSearchParams(await req.text());
        return Response.json({ ok: true, messages: [{ ts: args.get("ts"), user: "UPARENT" }] });
      }
      return Response.json({ ok: false, error: "no route" });
    },
    websocket: {
      open(ws) { upgrades++; sockets.push(ws); },
      message(_ws, data) { try { const m = JSON.parse(String(data)); if (m.envelope_id) acks.push(m.envelope_id); } catch { /* not an ack */ } },
      close(ws) { sockets = sockets.filter(s => s !== ws); },
    },
  });
  await fx.call(fx.ownerToken, "POST", "/secret", { name, secret: `SLACK_BOT_TOKEN=xoxb-fwd\nSLACK_APP_TOKEN=xapp-fwd\nSLACK_API_URL=http://127.0.0.1:${fake.port}/api/\n` });
  agent = spawn(["bun", "slack.ts"], {
    cwd: import.meta.dir,
    // The agent's timing is this test's alone, nothing inherited.
    env: { ...Object.fromEntries(Object.entries(process.env).filter(([k]) => !k.startsWith("SLACK_AGENT_"))), AGENT_BUS_ADDR: fx.socket, AGENT_BUS_NAME: name, AGENT_BUS_TOKEN: tokens[name]!, SLACK_AGENT_FLUSH_MS: "1500", SLACK_AGENT_BACKOFF_MS: "100" },
    stderr: Bun.file(join(fx.dir, "agent.log")), stdout: Bun.file(join(fx.dir, "agent.log")),
  });
  for (let i = 0; i < 200 && sockets.length === 0; i++) await Bun.sleep(50);
}, 40000);

afterAll(async () => {
  agent?.kill("SIGKILL");
  await Bun.sleep(50);
  fake?.stop(true);
  await fx?.stop();
}, 15000);

async function call(body: string): Promise<string> {
  const bus = Bus.connect({ addr: fx.socket, token: ownerCaller });
  const outcome: CallOutcome = await bus.call(name, body, { timeout: 12000 });
  return outcome.kind === "answer" ? outcome.message.body : "(timeout)";
}

/** An inbox's messages: until `want` have come (then 300 ms more, so an
 *  extra one is seen), or, with no `want`, until it has been quiet for 300 ms
 *  after the first wait of `ms`. Bounded either way. */
async function drain(who: string, ms = 1500, want?: number): Promise<{ body: string; topic?: string; tag?: string }[]> {
  const bus = Bus.connect({ addr: fx.socket, token: tokens[who]! });
  const out: { body: string; topic?: string; tag?: string }[] = [];
  // With a count the wait is for that many, however slow the host (it returns the moment they are
  // there, so a quiet host pays nothing); without one it is a bounded quiet window.
  const until = Date.now() + (want === undefined ? 10000 : 30000);
  for (let wait = ms; Date.now() < until; ) {
    const m = await bus.consume({ wait }).catch(() => null);
    if (!m) {
      if (want === undefined || out.length >= want) break;
      continue; // still short of what was asked for: keep waiting, within the bound
    }
    if (m.receipt) continue;
    out.push({ body: m.body, topic: m.topic as string | undefined, tag: m.tag as string | undefined });
    wait = 300;
  }
  return out;
}

const live = new Set<string>();
async function addSub(args: string): Promise<string> {
  const id = JSON.parse(await call(`sub add ${args}`)).id;
  expect(typeof id).toBe("string");
  live.add(id);
  return id;
}

// A test that fails leaves no subscription behind to double the next one's deliveries.
afterEach(async () => {
  for (const id of live) await call(`sub delete ${id}`);
  live.clear();
  for (const who of [target, r1, r2, closed]) await drain(who, 100);
});

// A unique, increasing ts per message (real Slack ts are unique per channel): the
// intake dedupes by channel+ts, so distinct messages must not share one.
let tsSeq = 0;
const msg = (over: Record<string, unknown>) => ({ type: "message", channel: "C1", user: "U1", text: "hello", ts: `${(1_000_000 + ++tsSeq) / 1000}`, ...over });

t("a matching event reaches its target as JSON, topic slack, tag the channel; a filtered-out one does not", async () => {
  const id = await addSub(`#dev ${target} ^agent: `);
  push(msg({ text: "agent: deploy now" }));
  push(msg({ text: "chatter" }));
  push(msg({ channel: "C2", text: "agent: other channel" }));
  const got = await drain(target, 1500, 1);
  expect(got).toHaveLength(1);
  expect(got[0]!.topic).toBe("slack");
  expect(got[0]!.tag).toBe("C1");
  expect(JSON.parse(got[0]!.body)).toMatchObject({ channel: "C1", channel_name: "#dev", user: "U1", user_name: "ada", text: "agent: deploy now" });
  await call(`sub delete ${id}`);
});

t("its own posts are dropped, even ahead of their answer; others in the same bot's name are not; edits and deletes are dropped", async () => {
  const id = await addSub(`C1 ${target}`);
  expect(await call("post C1 mine")).toContain("77.");
  // slack-post or CI with the same bot token: the bot's name, not this agent's post.
  push(msg({ user: "UBOT", text: "shared by user" }));
  push(msg({ user: undefined, bot_id: "BBOT", subtype: "bot_message", text: "shared by bot" }));
  push(msg({ subtype: "message_changed", text: "edited" }));
  push(msg({ subtype: "message_deleted" }));
  push(msg({ user: undefined, bot_id: "BALERT", subtype: "bot_message", text: "alert" }));
  push({ type: "reaction_added", item: { channel: "C1" } });
  const got = await drain(target, 1500, 3);
  expect(got.map(m => JSON.parse(m.body).text)).toEqual(["shared by user", "shared by bot", "alert"]);
  await call(`sub delete ${id}`);
});

t("thread-reply= and mentions= resolve a bot name to both its user id and bot id, checked at save", async () => {
  const id = await addSub(`C1 ${target} thread-reply=@buildbot`);
  expect(await call("sub list")).toContain("thread-reply=UBUILD,BBUILD");
  await call(`sub delete ${id}`);
  const id2 = await addSub(`C1 ${target} mentions=@buildbot`);
  expect(await call("sub list")).toContain("mentions=UBUILD,BBUILD");
  await call(`sub delete ${id2}`);
});

t("a message that @mentions a subscribed user forwards with channel, ts and a permalink", async () => {
  const id = await addSub(`C1 ${target} mentions=@buildbot`); // buildbot's user id is UBUILD
  push(msg({ text: "hey <@UBUILD> look", ts: "1700.5" }));
  push(msg({ text: "no mention here", ts: "1700.6" }));
  const got = await drain(target, 1500, 1);
  expect(got).toHaveLength(1);
  const body = JSON.parse(got[0]!.body);
  expect(body).toMatchObject({ channel: "C1", ts: "1700.5", text: "hey <@UBUILD> look", permalink: "https://t/archives/C1/p17005" });
  expect(body.thread_ts).toBeUndefined();
  await call(`sub delete ${id}`);
});

t("a reply under a foreign bot's parent forwards by thread-reply with thread_ts and the thread permalink, event-driven", async () => {
  const id = await addSub(`C1 ${target} thread-reply=@buildbot`);
  // The agent sees the foreign bot's root post (bot_id only); it is recorded,
  // so the reply needs no conversations.replies lookup.
  push(msg({ user: undefined, bot_id: "BBUILD", subtype: "bot_message", text: "root by bot", ts: "1600.1" }));
  push(msg({ text: "a human reply", ts: "1700.9", thread_ts: "1600.1" }));
  push(msg({ text: "reply in another thread", ts: "1700.8", thread_ts: "1600.2" })); // parent never seen → not matched
  const got = await drain(target, 1500, 1);
  expect(got).toHaveLength(1);
  const body = JSON.parse(got[0]!.body);
  expect(body).toMatchObject({ channel: "C1", ts: "1700.9", thread_ts: "1600.1", text: "a human reply", permalink: "https://t/archives/C1/p17009?thread_ts=1600.1&cid=C1" });
  await call(`sub delete ${id}`);
});

t("a thread-reply parent lookup is one attempt: a 503 makes exactly one HTTP request and no forward", async () => {
  const id = await addSub(`C1 ${target} thread-reply=@buildbot`);
  repliesHits = 0; repliesStatus = 503;
  push(msg({ text: "reply under an unseen root", ts: "1800.1", thread_ts: "1800.0" }));
  expect(await drain(target, 800)).toEqual([]); // the parent could not be read; not forwarded
  expect(repliesHits).toBe(1); // one attempt, no retry on a 5xx read
  repliesStatus = 0;
  await call(`sub delete ${id}`);
});

t("a 429 parent lookup is one request, then the thread is negatively cached (no second request)", async () => {
  const id = await addSub(`C1 ${target} thread-reply=@buildbot`);
  repliesHits = 0; repliesStatus = 429;
  push(msg({ text: "r1", ts: "1900.1", thread_ts: "1900.0" }));
  push(msg({ text: "r2", ts: "1900.2", thread_ts: "1900.0" }));
  expect(await drain(target, 800)).toEqual([]);
  expect(repliesHits).toBe(1); // 429 is not retried, and the second reply hit the negative cache
  repliesStatus = 0;
  await call(`sub delete ${id}`);
});

t("shared subscriptions refuse a pubsub target rather than silently fan out", async () => {
  expect(await call(`sub add C1 ${news}`)).toContain("invalid_target");
  push(msg({ text: "not subscribed" }));
  expect(await drain(r1, 100)).toEqual([]); expect(await drain(r2, 100)).toEqual([]);
});

t("the same event_id on a new connection is forwarded once, and every envelope is acked", async () => {
  const id = await addSub(`C1 ${target}`);
  const before = acks.length;
  // Slack resends the same message, the same ts, under the same event_id.
  const same = msg({ text: "once" });
  push(same, "EvSame");
  for (let i = 0; i < 40 && acks.length < before + 1; i++) await Bun.sleep(25); // acked before the drop
  const was = upgrades;
  for (const ws of sockets) ws.close(); // the agent reconnects
  for (let i = 0; i < 100 && upgrades === was; i++) await Bun.sleep(50);
  push(same, "EvSame");
  const got = await drain(target, 1500, 1);
  expect(got.map(m => JSON.parse(m.body).text)).toEqual(["once"]);
  for (let i = 0; i < 40 && acks.length < before + 2; i++) await Bun.sleep(25);
  expect(acks.length).toBe(before + 2);
  await call(`sub delete ${id}`);
});

t("a target this agent cannot see is refused at add; one it loses sight of drops its copy without disabling", async () => {
  // Refused at add: the author may send there, the agent cannot see it (RD141).
  expect(await call(`sub add C1 ${closed}`)).toContain("admission_refused");
  // Added while visible, then the ACL closes: the check before the send says 404 and the subscription is disabled, visibly, with nothing sent.
  const later = `#later-${process.pid}@t`;
  await fx.call(fx.ownerToken, "POST", "/register", { name: later, kind: "agent", allow: [name] });
  tokens[later] = (await fx.call(fx.ownerToken, "POST", "/token", { name: later })).token;
  const id = await addSub(`C1 ${later}`);
  await fx.call(fx.ownerToken, "POST", "/manage", { name: later, allow: [] });
  push(msg({ text: "nobody may" }));
  await Bun.sleep(800);
  expect(await drain(later, 300)).toHaveLength(0);
  const listed = JSON.parse(await call('{"method":"sub.list"}')).subs.find((s: any) => s.id === id);
  expect(listed).not.toHaveProperty("disabled");
  expect(listed.sent).toBe(0);
  expect(listed.dropped).toBe(1);
  await fx.call(fx.ownerToken, "POST", "/manage", { name: later, allow: [name] });
  push(msg({ text: "back again" }));
  expect((await drain(later, 1000, 1)).map(m => JSON.parse(m.body).text)).toEqual(["back again"]);
  await call(`sub delete ${id}`);
});

t("shared counters persist per copy and deleted subscriptions do not reappear", async () => {
  const id = await addSub(`C1 ${target}`);
  for (let i = 0; i < 5; i++) push(msg({ text: `n${i}` }));
  expect(await drain(target, 1500, 5)).toHaveLength(5);
  const kv = Bus.connect({ addr: fx.socket, token: fx.ownerToken }).record(name).kv as any;
  // No-write-per-event is proved by the explicit-flush forward unit; the
  // agent-wide timer may legitimately flush before this integration reaches KV.
  expect(JSON.parse(await call('{"method":"sub.list"}')).subs.find((s: any) => s.id === id).sent).toBe(5);
  expect((await kv.get("json", `sub.${id}`)).value.sent).toBe(5);
  // A deleted subscription stays deleted through a flush that had its counts.
  push(msg({ text: "late" }));
  expect(await drain(target, 1500, 1)).toHaveLength(1);
  await call(`sub delete ${id}`);
  await Bun.sleep(100);
  await expect(kv.get("json", `sub.${id}`)).rejects.toThrow();
  await expect(kv.get("int", `stat.${id}.forwarded`)).rejects.toThrow();
});

t("unsupported filters are refused before storage and never disable healthy subscriptions", async () => {
  expect(await call(`sub add C1 ${target} ^(a+)+$`)).toContain("invalid_filter");
  await addSub(`C1 ${target} /invoice/i`);
  push(msg({ text: "invoice" }));
  expect((await drain(target, 1000, 1)).map(m => JSON.parse(m.body).text)).toEqual(["invoice"]);
});

t("a subscription to a #name Slack does not know costs no channel list per event, and the others still forward", async () => {
  await addSub(`#gone ${target}`);
  await addSub(`#dev ${target}`);
  push(msg({ text: "first" }));
  expect(await drain(target, 1500, 1)).toHaveLength(1);
  const before = lists; // the first event's miss paged the list, and its one refresh
  for (const text of ["second", "third", "fourth"]) push(msg({ text }));
  expect((await drain(target, 1500, 3)).map(m => JSON.parse(m.body).text)).toEqual(["second", "third", "fourth"]);
  expect(lists - before).toBe(0);
});

t("a message posted while the socket is down reaches its target once after the reconnect; one already forwarded does not repeat (T-87b)", async () => {
  const id = await addSub(`C1 ${target}`);
  const reconnect = async () => {
    const was = upgrades, hits = historyHits;
    for (const ws of sockets) ws.close();
    for (let i = 0; i < 200 && (upgrades === was || historyHits === hits); i++) await Bun.sleep(50);
  };
  await reconnect(); // the first pass for C1 marks now and backfills nothing
  const now = Date.now() / 1000;
  const seen = msg({ text: "live", ts: (now + 1).toFixed(6) });
  push(seen);
  expect((await drain(target, 1500, 1)).map(m => JSON.parse(m.body).text)).toEqual(["live"]);
  history.C1 = [{ user: "U1", text: "missed", ts: (now + 2).toFixed(6) }, { user: seen.user, text: seen.text, ts: seen.ts }, { user: "U1", text: "before the mark", ts: (now - 60).toFixed(6) }];
  await reconnect();
  expect((await drain(target, 1500, 1)).map(m => JSON.parse(m.body).text)).toEqual(["missed"]);
  await reconnect(); // the mark moved past it: nothing again
  expect(await drain(target, 500)).toEqual([]);
  history = {};
  await call(`sub delete ${id}`);
});

t("a dropped socket reconnects (S.6)", async () => {
  const before = upgrades;
  for (const ws of sockets) ws.close();
  for (let i = 0; i < 100 && upgrades === before; i++) await Bun.sleep(50);
  expect(upgrades).toBe(before + 1);
});

t("a silent connection is refreshed by the watchdog (S.6)", async () => {
  let opened = 0;
  const quiet = Bun.serve({ port: 0, hostname: "127.0.0.1",
    fetch(req, server) {
      if (new URL(req.url).pathname === "/socket") return server.upgrade(req) ? undefined : new Response("no", { status: 400 });
      return Response.json({ ok: true, url: `ws://127.0.0.1:${quiet.port}/socket` });
    },
    websocket: { open() { opened++; }, message() {}, close() {} },
  });
  const s = new SocketMode(async () => ({ appToken: "xapp-x", api: `http://127.0.0.1:${quiet.port}/api/` }), () => {}, () => {}, { backoffMs: 50, watchdogMs: 300 });
  try {
    s.start();
    for (let i = 0; i < 100 && opened === 0; i++) await Bun.sleep(20);
    await Bun.sleep(900); // three watchdog periods with no traffic at all
    expect(opened).toBeGreaterThanOrEqual(2);
  } finally {
    s.stop();
    quiet.stop(true);
  }
});

t("stopping ends the socket and every timer; nothing reconnects after (S.6)", async () => {
  let opened = 0;
  const local = Bun.serve({ port: 0, hostname: "127.0.0.1",
    fetch(req, server) {
      if (new URL(req.url).pathname === "/socket") return server.upgrade(req) ? undefined : new Response("no", { status: 400 });
      return Response.json({ ok: true, url: `ws://127.0.0.1:${local.port}/socket` });
    },
    websocket: { open() { opened++; }, message() {}, close() {} },
  });
  const s = new SocketMode(async () => ({ appToken: "xapp-x", api: `http://127.0.0.1:${local.port}/api/` }), () => {}, () => {});
  s.start();
  for (let i = 0; i < 100 && opened === 0; i++) await Bun.sleep(20);
  expect(opened).toBe(1);
  s.stop();
  expect(s.armed).toBe(false);
  await Bun.sleep(400);
  expect(opened).toBe(1);
  local.stop(true);
});

t("what Slack says on a failed open is logged without the token (slack-review-S.5)", async () => {
  const lines: string[] = [];
  const reflect = Bun.serve({ port: 0, hostname: "127.0.0.1", fetch: req => Response.json({ ok: false, error: `bad ${req.headers.get("authorization")}` }) });
  const s = new SocketMode(async () => ({ appToken: "xapp-LOGGED-SECRET-1", api: `http://127.0.0.1:${reflect.port}/api/` }), () => {}, l => lines.push(l), { backoffMs: 50 });
  try {
    s.start();
    for (let i = 0; i < 100 && lines.length === 0; i++) await Bun.sleep(20);
    expect(lines.length).toBeGreaterThan(0);
    expect(lines.join("\n")).not.toContain("xapp-LOGGED-SECRET-1");
    expect(lines.join("\n")).toContain("[redacted]");
  } finally {
    s.stop();
    reflect.stop(true);
  }
});

t("a socket URL that cannot be opened is reconnected from, not a crash, and is not logged (slack-review-S.5)", async () => {
  let asked = 0;
  const lines: string[] = [];
  const bad = Bun.serve({ port: 0, hostname: "127.0.0.1", fetch: () => { asked++; return Response.json({ ok: true, url: "not a websocket URL ticket=SECRET-TICKET" }); } });
  const s = new SocketMode(async () => ({ appToken: "xapp-x", api: `http://127.0.0.1:${bad.port}/api/` }), () => {}, l => lines.push(l), { backoffMs: 30 });
  const escaped: unknown[] = [];
  const caught = (e: unknown) => escaped.push(e);
  process.on("unhandledRejection", caught);
  try {
    await expect(s.start()).resolves.toBeUndefined(); // the first attempt did not throw
    for (let i = 0; i < 100 && asked < 3; i++) await Bun.sleep(20);
    expect(escaped).toEqual([]); // nothing escaped the reconnect loop
    expect(asked).toBeGreaterThanOrEqual(3); // it kept trying
    expect(lines.join("\n")).not.toContain("SECRET-TICKET");
  } finally {
    process.off("unhandledRejection", caught);
    s.stop();
    bad.stop(true);
  }
});

t("stopping while a reconnect is waiting cancels it (S.6)", async () => {
  let asked = 0;
  const refusing = Bun.serve({ port: 0, hostname: "127.0.0.1", fetch: () => { asked++; return Response.json({ ok: false, error: "not_now" }); } });
  const s = new SocketMode(async () => ({ appToken: "xapp-x", api: `http://127.0.0.1:${refusing.port}/api/` }), () => {}, () => {});
  s.start();
  for (let i = 0; i < 100 && asked === 0; i++) await Bun.sleep(20);
  await Bun.sleep(20); // the refusal is in; a reconnect is waiting
  expect(s.armed).toBe(true);
  s.stop();
  expect(s.armed).toBe(false);
  const was = asked;
  await Bun.sleep(400); // past the 100 ms backoff
  expect(asked).toBe(was);
  refusing.stop(true);
});


t("S.9 authors resolve before storage, constrain bots and preserve the following filter", async () => {
  let id = await addSub(`#dev ${target} from=@ada,BBUILD /error/i`);
  const listing = JSON.parse(await call('{"method":"sub.list"}'));
  expect(listing.subs.find((s: any) => s.id === id).selector.from_users).toEqual(['U1','BBUILD']);
  expect(await call('sub list')).toContain('from=U1,BBUILD');
  push(msg({text:'ERROR listed user'}));
  push(msg({user:'U2',text:'ERROR excluded user'}));
  push(msg({subtype:'bot_message',user:undefined,bot_id:'BBUILD',text:'ERROR listed bot'}));
  push(msg({subtype:'bot_message',user:'U1',bot_id:'BOTHER',text:'ERROR excluded bot'}));
  push(msg({user:'UBUILD',bot_id:'BBUILD',bot_profile:{id:'BBUILD'},text:'ERROR listed modern bot'}));
  push(msg({user:'U1',bot_id:'BOTHER',bot_profile:{id:'BOTHER'},text:'ERROR excluded modern bot'}));
  push(msg({text:'listed but regex misses'}));
  expect((await drain(target,1500,3)).map(m => JSON.parse(m.body).text)).toEqual(['ERROR listed user','ERROR listed bot','ERROR listed modern bot']);
  const before = await call('{"method":"sub.list"}');
  for (const who of ['@missing','UNOPE','BNOPE']) {
    expect(await call(`sub edit ${id} from=${who}`)).toContain("sub delete");
    expect(await call(`sub add #dev ${target} from=${who}`)).toContain(who);
  }
  // Counters may flush, but subscription data and count stay the same.
  const after = JSON.parse(await call('{"method":"sub.list"}'));
  expect(after.subs).toEqual(JSON.parse(before).subs);
  await call(`sub delete ${id}`);
  id = await addSub(`#dev ${target} from=bob@x.com,@buildbot /error/i`);
  expect(JSON.parse(await call('{"method":"sub.list"}')).subs.find((s: any) => s.id === id).selector.from_users).toEqual(['U2','BBUILD']);
  push(msg({text:'ERROR formerly listed'}));
  push(msg({user:'U2',text:'ERROR email resolved'}));
  push(msg({subtype:'bot_message',user:undefined,bot_id:'BBUILD',text:'ERROR bot name resolved'}));
  expect((await drain(target,1500,2)).map(m => JSON.parse(m.body).text)).toEqual(['ERROR email resolved','ERROR bot name resolved']);
  await call(`sub delete ${id}`);
  id = await addSub(`#dev ${target} /error/i`);
  expect(JSON.parse(await call('{"method":"sub.list"}')).subs.find((s: any) => s.id === id).selector.from_users).toBeUndefined();
  push(msg({user:'UOTHER',text:'ERROR all users'}));
  push(msg({subtype:'bot_message',user:undefined,bot_id:'BOTHER',text:'ERROR all bots'}));
  expect((await drain(target,1500,2)).map(m => JSON.parse(m.body).text)).toEqual(['ERROR all users','ERROR all bots']);
});
