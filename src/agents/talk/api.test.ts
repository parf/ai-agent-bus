import { afterEach, expect, setDefaultTimeout, test } from "bun:test";
import { FakeTalk, ocs } from "./fake-talk.ts";
import { chatPath, DeadlinePassed, LoginRefused, mePath, NoAnswer, noTalk, Stopped, Talk, talkCall, whyNoList, whyNot, type Login } from "./talkapi.ts";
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

test("a refused login rests, for everybody's calls, until it changes or the rest is over", async () => {
  start();
  const talk = new Talk(), wrong = { ...login, password: "wrong" }, now = Date.now;
  let minutes = 0;
  Date.now = () => now() + minutes * 60_000;
  const good = () => talk.call(login, me).then(a => a.status, e => e.name);
  // How many requests a call with the wrong login makes: 1 when it is tried, 0 while it rests.
  const tries = async (r: Parameters<Talk["call"]>[1] = me) => { fake.requests.length = 0; expect(await thrown(talk.call(wrong, r))).toBeInstanceOf(LoginRefused); return fake.requests.length; };
  let release = () => {};
  const slow = new Promise<void>(done => { release = done; });
  try {
    // A long request begun before the first refusal: its own refusal comes late.
    fake.rules = [{ path: /user/, times: 1, answer: async () => { await slow; return ocs(401, []); } }];
    const late = thrown(talk.call(wrong, me));
    while (fake.requests.length === 0) await Bun.sleep(1);
    expect(await tries()).toBe(1);
    expect([await tries(), await tries(post)]).toEqual([0, 0]); // Nextcloud counts every failure against the whole address
    expect(await good()).toBe(200); // a changed Secret works at once
    expect(await tries()).toBe(0);
    minutes = 1.1; expect(await tries()).toBe(1);
    release(); expect(await late).toBeInstanceOf(LoginRefused);
    minutes = 2.9; expect(await tries()).toBe(0); // the second rest is twice as long, and the late one did not shorten it
    minutes = 3.3; expect(await tries()).toBe(1);
    for (let i = 0; i < 8; i++) { minutes += 31; await tries(); } // … and none is longer than half an hour
    minutes += 31; expect(await tries()).toBe(1);
    expect(await good()).toBe(200);
  } finally { Date.now = now; release(); }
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
