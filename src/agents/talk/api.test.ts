import { afterEach, beforeEach, expect, setDefaultTimeout, test } from "bun:test";
import { FakeTalk, ocs } from "./fake-talk.ts";
import { chatPath, DeadlinePassed, LoginRefused, mePath, NoAnswer, noTalk, Stopped, Talk, talkCall, whyNoList, whyNot, type Answer, type Login } from "./talkapi.ts";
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
  expect(fake.requests.map(r => [r.method, r.agent])).toEqual([["GET", `agent-bus-talk/${version}`], ["POST", `agent-bus-talk/${version}`]]);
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
  expect((await talkCall(login, post)).status).toBe(502);
  expect(fake.requests.length).toBe(1);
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
  expect(await day({ ...login, password: "wrong" })).toEqual([0, 60]);
  expect(await day({ ...login, password: "wrong as well" })).toEqual([0, 60]);
  expect(paths()).toEqual([`GET ${mePath}`, `GET ${mePath}`]);
  expect(await ends(talk.call(login, post))).toBe(201); // the right one works at once
});

test("a refusal says when it was, and whether the login is tried again", async () => {
  start();
  const talk = new Talk(), wrong = { ...login, password: "wrong" }, at = () => new Date(Date.now()).toISOString().slice(0, 16).replace("T", " ");
  const first = at(), once = await refusal(talk.call(wrong, post));
  expect(once.message).toBe(`the server refused the login (401) at ${first} UTC; check TALK_USER and TALK_APP_PASSWORD in the Secret. It is tried once more after a minute`);
  minutes = 5;
  const second = at(), twice = await refusal(talk.call(wrong, post));
  minutes = 700;
  expect((await refusal(talk.call(wrong, me))).message).toBe(twice.message);
  expect(twice.message).toBe(`the server refused the login (401) at ${second} UTC; check TALK_USER and create a new app password. It is not tried again until the Secret or server changes, or the agent restarts`);
});

test("one request alone tries a new login, and what the server says to it holds for all who wait", async () => {
  start();
  const talk = new Talk(), five = (login: Login) => Promise.allSettled(Array.from({ length: 5 }, () => talk.call(login, post)));
  const first = (answer: () => Response) => { fake.requests.length = 0; fake.rules = [{ path: /user$/, times: 1, answer: async () => { await Bun.sleep(30); return answer(); } }]; };
  first(() => ocs(401, []));
  for (const r of await five({ ...login })) expect((r as PromiseRejectedResult).reason).toBeInstanceOf(LoginRefused);
  expect(paths()).toEqual([`GET ${mePath}`]);
  // A server that fails says nothing of the login: nobody's request is sent, and the next call tries again.
  const same = { ...login };
  first(() => ocs(503, null, { "X-Nextcloud-Maintenance-Mode": "1" }));
  for (const r of await five(same)) expect((r as PromiseFulfilledResult<any>).value).toMatchObject({ status: 503, maintenance: true });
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
  expect((await talk.call({ ...login }, me)).data.id).toBe("agentbus");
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
  // Accepted again, so the next refusal is a first one.
  fake.accounts.get("agentbus")!.password = "changed";
  expect(await asks(1)).toBe(false);
  minutes = 2.2; expect(await asks(1)).toBe(true);
  fake.accounts.get("agentbus")!.password = password;
  for (minutes of [3.3, 60, 1500, 100_000]) expect(await asks(0)).toBe(true);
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
