import { afterEach, beforeEach, expect, setDefaultTimeout, test } from "bun:test";
import { changed, FakeTalk, ocs } from "./fake-talk.ts";
import { chatPath, DeadlinePassed, LoginRefused, mePath, messagePath, NoAnswer, noTalk, readRefusal, Stopped, Talk, talkCall, whyNoList, whyNot, type Answer, type Login, type Refusal } from "./talkapi.ts";
process.env.AGENT_TEST_LOOPBACK_ONLY = "1";
setDefaultTimeout(30_000);

let fake: FakeTalk, login: Login;
const start = () => { fake = new FakeTalk(); login = fake.account("agentbus", "AgentBus", "secret-ä:1"); fake.room("team1234", ["agentbus"]); };
afterEach(() => fake?.stop());
const me = { method: "GET", path: mePath } as const, post = { method: "POST", path: chatPath("team1234"), params: { message: "hi & bye=ä" } } as const;
const thrown = async (f: Promise<unknown>): Promise<any> => { try { await f; } catch (e) { return e; } throw Error("nothing was thrown"); };

test("a call carries the login and the form, and gives Talk's own payload", async () => {
  start();
  expect((await talkCall(login, me)).data.id).toBe("agentbus");
  const a = await talkCall(login, post);
  expect(a.status).toBe(201);
  expect(fake.rooms.get("team1234")!.messages.at(-1)!.message).toBe("hi & bye=ä");
});

test("every request names the agent and the version of the bus", async () => {
  start();
  const version = (await Bun.file(new URL("../../internal/version/VERSION", import.meta.url)).text()).trim();
  await talkCall(login, me);
  await talkCall(login, post);
  expect(fake.requests.map(r => [r.method, r.agent])).toEqual([["GET", `agent-bus-nc-talk/${version}`], ["POST", `agent-bus-nc-talk/${version}`]]);
});

test("a redirect is an answer: the login is never sent after it", async () => {
  start();
  const other = new FakeTalk();
  try {
    fake.rules = [{ path: /user/, answer: () => new Response(null, { status: 302, headers: { location: `${other.url}${mePath}` } }) }];
    const a = await talkCall(login, me);
    expect(a.status).toBe(302);
    expect(whyNot(a)).toContain("redirects elsewhere (302)");
    expect(other.requests).toEqual([]);
  } finally { other.stop(); }
});

test("a read is asked again once after a 5xx, a write never", async () => {
  start();
  fake.rules = [{ path: /./, times: 1, answer: () => ocs(500, null) }];
  expect((await talkCall(login, me)).status).toBe(200);
  expect(fake.requests.length).toBe(2);
  fake.rules = [{ path: /./, answer: () => ocs(502, null) }];
  fake.requests.length = 0;
  const edit = { method: "PUT", path: messagePath("team1234", "5"), params: { message: "ü" } } as const, remove = { method: "DELETE", path: messagePath("team1234", "5") } as const;
  for (const write of [post, edit, remove]) expect((await talkCall(login, write)).status).toBe(502);
  expect(fake.requests.map(r => [r.method, r.path.split("/chat/")[1], r.params])).toEqual([["POST", "team1234", post.params], ["PUT", "team1234/5", edit.params], ["DELETE", "team1234/5", {}]]);
  fake.rules = [{ path: /./, answer: () => ocs(503, null, { "X-Nextcloud-Maintenance-Mode": "1" }) }];
  fake.requests.length = 0;
  expect(whyNot(await talkCall(login, me))).toBe("the server is in maintenance mode (503)");
  expect(fake.requests.length).toBe(1);
});

test("a 429 is tried again once, only when it says how long and the deadline allows it", async () => {
  start();
  const limit = (after?: string) => { fake.requests.length = 0; fake.rules = [{ path: /./, times: 1, answer: () => ocs(429, null, after === undefined ? {} : { "Retry-After": after }) }]; };
  limit("0"); expect((await talkCall(login, post)).status).toBe(201); expect(fake.requests.length).toBe(2);
  limit(); expect((await talkCall(login, post)).status).toBe(429); expect(fake.requests.length).toBe(1);
  limit("3600"); expect((await talkCall(login, me)).status).toBe(429); expect(fake.requests.length).toBe(1);
  limit("5"); expect((await talkCall(login, me, Date.now() + 2000)).status).toBe(429); expect(fake.requests.length).toBe(1);
});

// The fake refuses a wrong password with a 401, as Nextcloud does; `minutes` moves this process's clock.
const now = Date.now;
let minutes = 0;
beforeEach(() => { minutes = 0; Date.now = () => now() + minutes * 60_000; });
afterEach(() => { Date.now = now; });
const refusal = async (f: Promise<unknown>): Promise<LoginRefused> => { const e = await thrown(f); expect(e).toBeInstanceOf(LoginRefused); return e; };
const paths = () => fake.requests.map(r => `${r.method} ${r.path}`);
/** The status a call ends with, or the name of what it throws. */
const ends = (f: Promise<Answer>) => f.then(a => a.status, e => e.name);

test("a refused login is tried twice in a day whoever calls, and a changed one as often", async () => {
  start();
  const talk = new Talk();
  // The list is looked at every ten seconds, and now and then five callers come at once.
  const day = async (login: Login) => {
    const tried: number[] = [], from = minutes;
    fake.requests.length = 0;
    for (let look = 0; look < 6 * 60 * 24; look++, minutes = from + look / 6) {
      const calls = [me, ...(look % 30 === 0 ? [post, me, post, me, post] : [])].map(r => refusal(talk.call(login, r))), before = tried.length;
      await Promise.all(calls);
      while (tried.length < fake.requests.length) tried.push(look * 10);
      expect(tried.length - before).toBeLessThanOrEqual(1);
    }
    return tried;
  };
  expect(await day(changed(login, "wrong"))).toEqual([0, 60]);
  expect(await day(changed(login, "wrong as well"))).toEqual([0, 60]);
  expect(paths()).toEqual([`GET ${mePath}`, `GET ${mePath}`]);
  expect(await ends(talk.call(login, post))).toBe(201); // the right one works at once
});

test("a refusal says when it was, and whether the login is tried again", async () => {
  start();
  const talk = new Talk(), wrong = changed(login, "wrong"), at = () => new Date(Date.now()).toISOString().slice(0, 16).replace("T", " ");
  const first = at(), once = await refusal(talk.call(wrong, post));
  expect(once.message).toBe(`the server refused the login (401) at ${first} UTC; check TALK_USER and TALK_APP_PASSWORD in the Secret. It is tried once more after a minute`);
  minutes = 5;
  const second = at(), twice = await refusal(talk.call(wrong, post));
  minutes = 700;
  expect((await refusal(talk.call(wrong, me))).message).toBe(twice.message);
  expect(twice.message).toBe(`the server refused the login (401) at ${second} UTC; check TALK_USER and create a new app password. It is not tried again until the Secret or server changes`);
});

test("one request alone tries a new login, and what the server says to it holds for all who wait", async () => {
  start();
  const talk = new Talk(), five = (login: Login) => Promise.allSettled(Array.from({ length: 5 }, () => talk.call(login, post)));
  const first = (answer: () => Response) => { fake.requests.length = 0; fake.rules = [{ path: /user$/, times: 1, answer: async () => { await Bun.sleep(30); return answer(); } }]; };
  first(() => ocs(401, []));
  for (const r of await five(changed(login))) expect((r as PromiseRejectedResult).reason).toBeInstanceOf(LoginRefused);
  expect(paths()).toEqual([`GET ${mePath}`]);
  // A server that fails says nothing of the login: nobody's request is sent, and the next call tries again.
  const same = changed(login);
  first(() => ocs(503, null, { "X-Nextcloud-Maintenance-Mode": "1" }));
  for (const r of await five(same)) expect((r as PromiseFulfilledResult<any>).value).toMatchObject({ status: 503, maintenance: true });
  expect(paths()).toEqual([`GET ${mePath}`]);
  // Not even that one is sent again at once, as another read would be: a proxy says 504 while the server holds back a refusal.
  first(() => ocs(504, null));
  for (const r of await five(same)) expect((r as PromiseFulfilledResult<any>).value.status).toBe(504);
  expect(paths()).toEqual([`GET ${mePath}`]);
  first(() => new Response("<html>login</html>"));
  for (const r of await five(same)) expect(whyNot((r as PromiseFulfilledResult<any>).value)).toContain("not Nextcloud Talk's");
  expect(paths()).toEqual([`GET ${mePath}`]);
  first(() => ocs(200, { id: "agentbus" }));
  for (const r of await five(same)) expect((r as PromiseFulfilledResult<any>).value.status).toBe(201);
  expect(paths()).toEqual([`GET ${mePath}`, ...Array(5).fill(`POST ${post.path}`)]);
  // Once accepted, a login is not asked about again.
  first(() => ocs(401, []));
  expect(await ends(talk.call(same, post))).toBe(201);
  // Who the account is takes that one request and no other.
  fake.rules = []; fake.requests.length = 0;
  expect((await talk.call(changed(login), me)).data.id).toBe("agentbus");
  expect(fake.requests.length).toBe(1);
  // The connection is cut under that request: nothing of the others' was sent.
  const cutter = Bun.listen({ hostname: "127.0.0.1", port: 0, socket: { data: s => { s.end(); } } });
  try {
    const none = await thrown(talk.call({ ...login, server: `http://127.0.0.1:${cutter.port}` }, post));
    expect(none).toBeInstanceOf(NoAnswer); expect(none.reached).toBe(false);
  } finally { cutter.stop(true); }
  const cut = new AbortController(), stopping = new Talk(cut.signal);
  fake.rules = [{ path: /user$/, answer: async () => { await Bun.sleep(5000); return ocs(200, null); } }];
  const waiting = thrown(stopping.call(login, post));
  setTimeout(() => cut.abort(), 30);
  expect(await waiting).toBeInstanceOf(Stopped);
});

test("a login that ends in use is tried once more after a minute; a hiccup of the server costs that minute", async () => {
  start();
  const talk = new Talk(), works = async () => expect(await ends(talk.call(login, post))).toBe(201);
  const asks = async (n: number, r: Parameters<Talk["call"]>[1] = post) => { fake.requests.length = 0; const e = await refusal(talk.call(login, r)); expect(fake.requests.length).toBe(n); return e.last; };
  let release = () => {};
  const slow = new Promise<void>(done => { release = done; });
  await works();
  // A long request under way is refused late: it neither counts as the second try nor moves the minute.
  fake.rules = [{ path: /room$/, times: 1, answer: async () => { await slow; return ocs(401, []); } }];
  const late = refusal(talk.call(login, { method: "GET", path: "/ocs/v2.php/apps/spreed/api/v4/room" }));
  while (fake.requests.length < 3) await Bun.sleep(1);
  const password = fake.accounts.get("agentbus")!.password;
  fake.accounts.get("agentbus")!.password = "changed";
  expect(await asks(1)).toBe(false);
  minutes = 0.9;
  release(); expect((await late).last).toBe(false);
  expect(await asks(0)).toBe(false); expect(await asks(0, me)).toBe(false);
  minutes = 1.1;
  // The server fails at that moment: that is no refusal, so the try is still to come.
  fake.rules = [{ path: /user$/, times: 1, answer: () => ocs(429, null) }];
  expect(await ends(talk.call(login, post))).toBe(429);
  fake.accounts.get("agentbus")!.password = password;
  await works();
  // Accepted again, so the next refusal is a first one, with a minute of its own.
  fake.accounts.get("agentbus")!.password = "changed";
  expect(await asks(1)).toBe(false);
  minutes = 1.9; expect(await asks(0)).toBe(false);
  minutes = 2.2; expect(await asks(1)).toBe(true);
  fake.accounts.get("agentbus")!.password = password;
  for (minutes of [3.3, 60, 1500, 100_000]) expect(await asks(0)).toBe(true);
});

test("a stored refusal holds for the same Secret on the same server, over a restart, and for no other", async () => {
  start();
  const wrong = changed(login, "wrong");
  let stored: string | undefined, changes = 0;
  // Each is the agent after another restart, with what the one before it stored.
  const restarted = () => { const talk = new Talk(undefined, async () => { changes++; stored = JSON.stringify(talk.refusal); }); talk.refusal = readRefusal(JSON.parse(stored ?? "null")); fake.requests.length = 0; return talk; };
  const at = Date.now(), first = (await refusal(restarted().call(wrong, post))).message;
  expect(JSON.parse(stored ?? "null")).toEqual({ secret_sha: wrong.secret_sha, server: fake.url, at: expect.any(Number), last: false });
  expect(Math.abs(JSON.parse(stored!).at - at)).toBeLessThan(5000);
  for (const part of ["agentbus", "wrong"]) expect(stored).not.toContain(part);
  // Within the minute nothing is asked, and the second try is one for good.
  for (minutes of [0.3, 0.9]) { expect((await refusal(restarted().call({ ...wrong }, post))).message).toBe(first); expect(fake.requests.length).toBe(0); }
  minutes = 1.1;
  const last = (await refusal(restarted().call({ ...wrong }, post))).message;
  expect(paths()).toEqual([`GET ${mePath}`]);
  expect(last).toContain("It is not tried again until the Secret or server changes");
  for (minutes of [1.2, 60, 100_000]) for (const r of [post, me]) { expect((await refusal(restarted().call({ ...wrong }, r))).message).toBe(last); expect(fake.requests.length).toBe(0); }
  expect(changes).toBe(3); // the first one, and the second before it is sent and when it is heard
  // Another Secret, even with the same login in it, or another server is another login; the right one ends it.
  const before = stored;
  expect((await refusal(restarted().call(changed(wrong), post))).last).toBe(false);
  expect(fake.requests.length).toBe(1);
  stored = before;
  const other = new FakeTalk();
  try { expect((await refusal(restarted().call({ ...wrong, server: other.url }, post))).last).toBe(false); expect(other.requests.length).toBe(1); } finally { other.stop(); }
  stored = before;
  expect(await ends(restarted().call(login, post))).toBe(201);
  expect(stored).toBeUndefined();
  // An accepted login that was not refused before changes nothing of what is stored.
  changes = 0; expect(await ends(restarted().call(login, post))).toBe(201); expect(changes).toBe(0);
  // Refused, and then the clock was set back by a day: the second try does not wait for that day.
  await refusal(restarted().call(wrong, post));
  minutes -= 60 * 24;
  expect((await refusal(restarted().call({ ...wrong }, post))).last).toBe(true);
  expect(fake.requests.length).toBe(1);
});

test("what is stored is no refusal unless all of it can be read", () => {
  const good: Refusal = { secret_sha: "ab", server: "https://cloud.example", at: 5, last: true };
  expect(readRefusal({ ...good, more: 1 })).toEqual(good);
  for (const bad of [undefined, null, 5, "x", {}, { ...good, secret_sha: 1 }, { ...good, server: undefined }, { ...good, at: "5" }, { ...good, at: 1e300 }, { ...good, last: "yes" }]) expect(readRefusal(bad)).toBeUndefined();
});

test("the refusal that is stored is of the login tried last, whatever an older one is told later", async () => {
  start();
  const talk = new Talk(), old = login, wrong = changed(login, "wrong");
  expect(await ends(talk.call(old, post))).toBe(201);
  const held: (() => void)[] = [], slowly = (path: RegExp, answer: () => Response) => { fake.rules.push({ path, times: 1, answer: () => new Promise(done => held.push(() => done(answer()))) }); };
  slowly(/room$/, () => ocs(401, []));
  const late = refusal(talk.call(old, { method: "GET", path: "/ocs/v2.php/apps/spreed/api/v4/room" }));
  while (held.length < 1) await Bun.sleep(1);
  await refusal(talk.call(wrong, post));
  held[0]!(); expect((await late).last).toBe(false);
  expect(talk.refusal).toMatchObject({ secret_sha: wrong.secret_sha, last: false });
  const asked = fake.requests.length; // the older one has its own minute, though nothing of it is stored
  expect((await refusal(talk.call(old, post))).last).toBe(false);
  expect(fake.requests.length).toBe(asked);
  // Nor does it end when the older one is accepted once more.
  slowly(/user$/, () => ocs(200, { id: "agentbus" }));
  const older = changed(login), again = talk.call(older, me);
  while (held.length < 2) await Bun.sleep(1);
  minutes = 1.1;
  expect((await refusal(talk.call(wrong, post))).last).toBe(true);
  held[1]!(); expect((await again).status).toBe(200);
  expect(talk.refusal).toMatchObject({ secret_sha: wrong.secret_sha, last: true });
});

// A server on Nextcloud 31 or older holds back what it says to a login, for 25 seconds at most, once others at the
// same address were refused. Here a second is 10 ms.
const slow = { answerMs: 150, delayMs: 250 }, holds = (status: number, data: unknown = null) => async () => { await Bun.sleep(slow.delayMs); return ocs(status, data); };
const until = async (what: string, good: () => boolean) => { for (const end = now() + 5000; now() < end; await Bun.sleep(5)) if (good()) return; throw Error(`not in time: ${what}`); };

test("a refusal that comes later than an answer is waited for is heard all the same, and nobody waits longer for it", async () => {
  start();
  const talk = new Talk(undefined, undefined, slow), wrong = changed(login, "wrong");
  fake.rules = [{ path: /user$/, answer: holds(401, []) }];
  for (const [minute, last] of [[0, false], [1.1, true]] as const) {
    minutes = minute; fake.requests.length = 0;
    const from = now(), none = await Promise.all([post, me, post].map(r => thrown(talk.call(wrong, r))));
    expect(now() - from).toBeLessThan(slow.delayMs);
    for (const e of none) { expect(e).toBeInstanceOf(NoAnswer); expect([e.message, e.reached]).toEqual(["the server did not answer", false]); }
    // Who comes while the login is still being asked about hears what the server says to it.
    expect((await refusal(talk.call(wrong, post))).last).toBe(last);
    expect(paths()).toEqual([`GET ${mePath}`]);
    expect(talk.refusal).toMatchObject({ last });
  }
  // The right one is accepted as late.
  fake.rules = [{ path: /user$/, answer: holds(200, { id: "agentbus" }) }];
  expect(await ends(talk.call(login, post))).toBe("NoAnswer");
  expect(await ends(talk.call(login, post))).toBe(201);
  // A silent server is given up in the end, and that is no refusal.
  const silent = changed(login);
  fake.rules = [{ path: /user$/, answer: () => new Promise(() => {}) }]; fake.requests.length = 0;
  const from = now();
  while (fake.requests.length < 2) expect(await ends(talk.call(silent, post))).toBe("NoAnswer");
  expect(now() - from).toBeGreaterThanOrEqual(slow.answerMs + slow.delayMs - 5);
  expect(talk.refusal).toBeUndefined();
});

test("a second try counts as the last one before it is sent, and only a refusal leaves it at that", async () => {
  start();
  const wrong = changed(login, "wrong"), sent: (Refusal | undefined)[] = [];
  let taken = true;
  const talk = new Talk(undefined, async () => { if (!taken) await new Promise(() => {}); }, slow), first = await refusal(talk.call(wrong, post));
  const stands = (last: boolean) => ({ secret_sha: wrong.secret_sha, server: fake.url, at: first.at, last });
  minutes = 1.1; fake.requests.length = 0;
  // The bus does not take it: nothing is sent, and the first refusal is what everybody hears.
  taken = false;
  for (let i = 0; i < 2; i++) expect(await refusal(talk.call(wrong, post))).toBe(first);
  expect(fake.requests).toEqual([]);
  taken = true;
  // What is stored when the server gets it, and after an answer that is no refusal: then the try is still to come.
  for (const [answer, end] of [[() => ocs(503, null, { "X-Nextcloud-Maintenance-Mode": "1" }), 503], [() => ocs(429, null), 429], [() => new Promise<Response>(() => {}), "NoAnswer"]] as const) {
    fake.rules = [{ path: /user$/, times: 1, answer: () => { sent.push(talk.refusal); return answer(); } }];
    expect(await ends(talk.call(wrong, post))).toBe(end);
    await until(`the end of ${end}`, () => talk.refusal?.last === false);
    expect(talk.refusal).toEqual(stands(false));
  }
  expect(sent).toEqual([stands(true), stands(true), stands(true)]);
  expect((await refusal(talk.call(wrong, post))).last).toBe(true);
  expect(paths()).toEqual(Array(4).fill(`GET ${mePath}`));
});

test("a login that worked is asked about again after a request that got no answer, and then its refusal is heard", async () => {
  start();
  const talk = new Talk(undefined, undefined, slow), list = { method: "GET", path: "/ocs/v2.php/apps/spreed/api/v4/room" } as const;
  expect(await ends(talk.call(login, post))).toBe(201);
  fake.requests.length = 0;
  // Revoked: two requests under way, of which one is long enough to hear it.
  fake.rules = [{ path: /./, answer: holds(401, []) }];
  const poll = refusal(talk.call(login, { ...list, waitS: 0.3 })), cut = await thrown(talk.call(login, post));
  expect(cut).toBeInstanceOf(NoAnswer); expect(cut.reached).toBe(true);
  expect(talk.refusal).toBeUndefined();
  const next = thrown(talk.call(login, post));
  expect((await poll).last).toBe(false);
  await next;
  await until("the login check", () => fake.requests.length === 3 && talk.refusal !== undefined);
  expect(paths()).toEqual([`GET ${list.path}`, `POST ${post.path}`, `GET ${mePath}`]);
  await Bun.sleep(slow.delayMs);
  for (let i = 0; i < 3; i++) expect((await refusal(talk.call(login, post))).last).toBe(false);
  expect(fake.requests.length).toBe(3);
  minutes = 1.1;
  await thrown(talk.call(login, post));
  expect((await refusal(talk.call(login, post))).last).toBe(true);
  expect(fake.requests.length).toBe(4);
  // On a server that only had a hiccup, one request asks, and the others go on.
  const well = new Talk(undefined, undefined, slow), fine = changed(login);
  fake.rules = []; expect(await ends(well.call(fine, post))).toBe(201);
  fake.rules = [{ path: /chat/, times: 1, answer: () => new Promise(() => {}) }];
  expect(await ends(well.call(fine, post))).toBe("NoAnswer");
  fake.requests.length = 0;
  expect(await Promise.all([post, post, list].map(r => ends(well.call(fine, r))))).toEqual([201, 201, 200]);
  expect(paths().sort()).toEqual([`GET ${list.path}`, `GET ${mePath}`, `POST ${post.path}`, `POST ${post.path}`]);
});

test("the login has 40 seconds for its answer, every other request 15 and as long as the server may hold it", async () => {
  start();
  const talk = new Talk(), timeout = AbortSignal.timeout, given: number[] = [];
  AbortSignal.timeout = ms => { given.push(ms); return timeout.call(AbortSignal, ms); };
  try { for (const r of [post, me, { ...me, path: chatPath("team1234"), waitS: 30, params: { lookIntoFuture: 0 } }]) expect(await ends(talk.call(login, r))).toBeLessThan(300); }
  finally { AbortSignal.timeout = timeout; }
  expect(given).toEqual([40_000, 15_000, 15_000, 45_000]);
});

test("a 429 to the login is said at once when its pause is longer than those who wait would stay", async () => {
  start();
  const talk = new Talk();
  fake.rules = [{ path: /user$/, times: 1, answer: () => ocs(429, null, { "Retry-After": "20" }) }];
  const from = now();
  expect(await ends(talk.call(login, post))).toBe(429);
  expect(now() - from).toBeLessThan(1000);
  expect(paths()).toEqual([`GET ${mePath}`]);
  fake.rules = [{ path: /user$/, times: 1, answer: () => ocs(429, null, { "Retry-After": "1" }) }];
  expect(await ends(talk.call(login, post))).toBe(201);
  expect(talk.refusal).toBeUndefined();
});

test("no answer is told apart from a refusal, with whether the request may have arrived", async () => {
  start();
  fake.rules = [{ path: /./, answer: async () => { await Bun.sleep(5000); return ocs(200, null); } }];
  const late = await thrown(talkCall(login, post, Date.now() + 200));
  expect(late).toBeInstanceOf(NoAnswer); expect(late.reached).toBe(true);
  expect(await thrown(talkCall(login, post, Date.now() - 1))).toBeInstanceOf(DeadlinePassed);
  const stop = new AbortController(), waiting = thrown(talkCall(login, me, undefined, stop.signal));
  setTimeout(() => stop.abort(), 50);
  expect(await waiting).toBeInstanceOf(Stopped);
  const closed = { ...login, server: "http://127.0.0.1:1" }, none = await thrown(talkCall(closed, post));
  expect(none).toBeInstanceOf(NoAnswer); expect(none.reached).toBe(false);
  expect(none.message).toMatch(/^the server did not answer \((ConnectionRefused|ECONNREFUSED)\)$/);
  for (const e of [late, none]) for (const part of ["secret", "127.0.0.1", "agentbus", "Basic"]) expect(`${e.message} ${e.cause ?? ""}`).not.toContain(part);
});

test("what is not Talk's answer has no data, whatever its status", async () => {
  start();
  for (const body of ["<html>login</html>", "[]", "null", '{"ok":true}', ""]) {
    fake.rules = [{ path: /./, answer: () => new Response(body, { status: 200 }) }];
    const a = await talkCall(login, me);
    expect(a.data).toBeUndefined();
    expect(whyNot(a)).toContain("not Nextcloud Talk's");
  }
  fake.rules = [{ path: /./, answer: () => ocs(200, [], { "X-Chat-Last-Given": "12; x", "X-Nextcloud-Talk-Modified-Before": "-5" }) }];
  expect(await talkCall(login, me)).toMatchObject({ given: undefined, stamp: undefined });
});

test("a refusal says what the status means where it was met", async () => {
  const at = (status: number) => whyNot({ status }, "#team");
  expect([at(403), at(404), at(412), at(413), at(429), at(500), at(400)]).toEqual(["the account may not do that in #team (403)", "the account is not in #team (404)", "the lobby of #team is closed to the account (412)", "the message is too long for this server (413)", "the server limits requests now (429); try again later", "the server failed (500)", "the server refused the request (400)"]);
  for (const status of [403, 404]) expect(whyNoList({ status })).toBe(noTalk);
  expect(whyNoList({ status: 502 })).toBe("the server failed (502)");
});

test("a test never reaches a server that is not on this host", async () => {
  start();
  expect((await thrown(talkCall({ ...login, server: "https://cloud.example" }, me))).message).toBe("test endpoint must be loopback");
});
