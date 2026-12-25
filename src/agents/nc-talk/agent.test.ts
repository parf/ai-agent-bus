import { afterAll, beforeAll, expect, test } from "bun:test";
import { spawn, type Subprocess } from "bun";
import { rm } from "node:fs/promises";
import { join } from "node:path";
import { Bus, type Message } from "../../clients/typescript/src/index.js";
import { identity, startFixture, type Fixture } from "../slack/daemon.ts";
import { FakeTalk, ocs } from "./fake-talk.ts";

// The whole agent against a real daemon and the fake Nextcloud.
const password = "app-password-sentinel", self = `#nc-talk/office-${process.pid}@t`;
let fx: Fixture, fake: FakeTalk, token: string, owner: Bus, alpha: Bus, alphaName: string, agent: Subprocess | undefined, runs = 0;
let clock: string, ahead: string; // an agent that preloads `clock` is a minute ahead for as long as there is the file `ahead`
let log = "";
const everything: string[] = []; // what any caller or chat was told, to look for the login in it
const until = async (what: string, good: () => boolean | Promise<boolean>, ms = 9000) => {
  for (const end = Date.now() + ms; Date.now() < end; await Bun.sleep(20)) if (await good()) return;
  throw Error(`not in time: ${what}\n${await logs()}`);
};
const logs = async () => (log ? await Bun.file(log).text() : "");
const secret = (text: string) => fx.call(fx.ownerToken, "POST", "/secret", { name: self, secret: text });
const configure = (config: object) => fx.call(fx.ownerToken, "POST", "/configure", { name: self, config });
const good = () => `TALK_USER=agentbus\nTALK_APP_PASSWORD=${password}\n`;
function launch(env: Record<string, string> = {}, ...options: string[]): Subprocess {
  log = join(fx.dir, `talk-${++runs}.log`);
  return spawn(["bun", ...options, "nc-talk.ts"], { cwd: import.meta.dir, env: { ...process.env, AGENT_BUS_ADDR: fx.socket, AGENT_BUS_TOKEN: token, AGENT_BUS_NAME: self, ...env } as Record<string, string>, stdout: Bun.file(log), stderr: Bun.file(log) });
}
const record = () => fx.call(fx.ownerToken, "GET", `/lookup?name=${encodeURIComponent(self)}`);
async function begin(...options: string[]): Promise<void> {
  agent = launch({}, ...options);
  await until("the reader", async () => Number((await record()).readers) > 0);
}
async function up(...options: string[]): Promise<void> { await begin(...options); await until("the first list", async () => (await ask("status")) === "ok"); }
const end = async (how: "SIGTERM" | "SIGKILL" = "SIGTERM"): Promise<void> => { agent!.kill(how); await agent!.exited; };
/** What the agent has stored under that key, as text. */
async function kept(key: string): Promise<string> {
  try { const { value } = await owner.record(self).kv.get("string", key); return typeof value === "string" ? value : new TextDecoder().decode(value as Uint8Array); }
  catch (e) { if ((e as { status?: number }).status === 404) return "null"; throw e; }
}
/** What was written on the agent's own page, the newest first; the bus counts entries with the same text in one. */
const page = async (level: string): Promise<string[]> => (JSON.parse(await call(JSON.stringify({ method: "read", log: self }), owner, "#bus")).rings?.[level] ?? []).flatMap((e: any) => Array(e.count).fill(e.text));
async function ask(what: string): Promise<string> {
  const r = await owner.call(self, "", { ask: what, timeout: 5000 } as any);
  return r.kind === "answer" ? r.message.body : r.kind;
}
async function call(body: string, as: Bus = owner, to = self, timeout = 8000): Promise<string> {
  const r = await as.call(to, body, { timeout });
  if (r.kind !== "answer") throw Error(`${body}: ${r.kind}\n${await logs()}`);
  everything.push(r.message.body);
  return r.message.body;
}
async function inbox(bus: Bus, want: number): Promise<Message[]> {
  const got: Message[] = [];
  for (const end = Date.now() + 9000; got.length < want && Date.now() < end;) { const m = await bus.consume({ wait: 300 }); if (m && !m.receipt) got.push(m); }
  const more = await bus.consume({ wait: 60 });
  if (more && !more.receipt) got.push(more);
  return got;
}
const last = (room: string) => fake.rooms.get(room)!.messages.findLast(m => m.systemMessage === "")!;

beforeAll(async () => {
  fx = await startFixture();
  token = await identity(fx, self);
  alphaName = `#alpha-${process.pid}@t`;
  alpha = Bus.connect({ addr: fx.socket, token: await identity(fx, alphaName) });
  owner = Bus.connect({ addr: fx.socket, token: fx.ownerToken });
  fake = new FakeTalk();
  fake.account("agentbus", "AgentBus", password); fake.account("ann", "Ann Lee"); fake.account("bob", "Bob");
  clock = join(fx.dir, "clock.ts"); ahead = join(fx.dir, "ahead");
  await Bun.write(clock, `import { existsSync } from "node:fs"; const now = Date.now; Date.now = () => now() + (existsSync(${JSON.stringify(ahead)}) ? 61_000 : 0);`);
  fake.room("team1234", ["ann", "agentbus", "bob"], 2, "Dev & Ops"); fake.room("dmbob123", ["bob", "agentbus"], 1); fake.room("changes1", ["agentbus"], 4, "Talk updates");
}, 60_000);
afterAll(async () => { agent?.kill("SIGKILL"); await agent?.exited; await owner?.close(); await alpha?.close(); fake?.stop(); await fx?.stop(); }, 20_000);

test("without its set-up it says what is missing and stops as unconfigured, before any request", async () => {
  const ends = async (says: string, code: number, env = {}) => {
    const p = launch(env);
    expect(await Promise.race([p.exited, Bun.sleep(8000).then(() => { p.kill("SIGKILL"); return "it went on"; })])).toBe(code);
    expect((await logs()).trim()).toBe(`nc-talk: ${says}`);
  };
  await ends("AGENT_BUS_NAME is not set; the agent cannot know whose secret to read", 1, { AGENT_BUS_NAME: "" });
  await ends("the bus secret is not set", 78);
  await secret("TALK_USER=agentbus\n"); await ends("TALK_APP_PASSWORD is not set in the Secret", 78);
  await secret(`TALK_APP_PASSWORD=${password}\n`); await ends("TALK_USER is not set in the Secret", 78);
  await secret(good()); await ends("server is not set in the Configuration", 78);
  await configure({ server: "http://cloud.example" }); await ends("server must start with https:// (http:// only for a server on this host)", 78);
  await configure({ server: fake.url, chanels: {} }); await ends("chanels is not a configuration key", 78);
  await configure({ server: fake.url, aliases: { "#team": "team1234" }, chats: { dmbob123: {} } }); await ends('write a conversation with #, as channels shows it: aliases #team "#team1234", chats "#dmbob123"', 78);
  // The runner's own environment is never a login.
  await secret("X=1\n"); await configure({ server: fake.url }); await ends("TALK_USER is not set in the Secret", 78, { TALK_USER: "agentbus", TALK_APP_PASSWORD: password });
  expect(fake.requests).toEqual([]);
}, 60_000);

test("a login that never worked is refused twice in all, however often the agent starts, until its Secret or server changes", async () => {
  const refused = () => fake.requests.length, again = "It is tried once more after a minute", never = "It is not tried again until the Secret or server changes";
  const says = async (what: string) => { let said = ""; await until(what, async () => (said = await ask("status")).endsWith(what)); return said; };
  await configure({ server: fake.url }); await secret(`TALK_USER=agentbus\nTALK_APP_PASSWORD=wrong-${password}\n`);
  await begin("--preload", clock);
  const once = await says(again);
  await until("it is stored", async () => JSON.parse(await kept("offset")) !== null);
  // Killed, and started again within the minute.
  await end("SIGKILL"); await begin("--preload", clock);
  expect(await says(again)).toBe(once);
  expect(refused()).toBe(1);
  // A minute later it is killed once more, while the server holds back what it says to the second try.
  await end("SIGKILL"); await Bun.write(ahead, "");
  fake.rules = [{ path: /user$/, answer: () => new Promise<Response>(() => {}) }];
  await begin("--preload", clock);
  await until("the second try", () => refused() === 2);
  await end("SIGKILL"); await rm(ahead); fake.rules = [];
  await begin("--preload", clock);
  const twice = await says(never);
  await until("the alert is stored", async () => JSON.parse(await kept("offset")).alert === true);
  for (const how of ["SIGTERM", "SIGKILL", "SIGTERM", "SIGKILL", "SIGTERM"] as const) {
    await end(how); await begin("--preload", clock);
    expect(await says(never)).toBe(twice);
    expect(await call("whoami")).toBe(twice.replace("nothing arrives now: ", "error: "));
  }
  expect(refused()).toBe(2);
  // What is stored of it is the sum that the record itself shows, and nothing of the login.
  const { secret_sha } = await record();
  expect(secret_sha).toMatch(/^[0-9a-f]{64}$/);
  expect(JSON.parse(await kept("offset"))).toEqual({ refused: { secret_sha, server: fake.url, at: expect.any(Number), last: true }, alert: true });
  expect(new Set(await page("alert"))).toEqual(new Set([twice.replace("nothing arrives now: ", "stopped: ")]));
  // A comment line makes another Secret of it, and so does another server.
  await secret(`TALK_USER=agentbus\nTALK_APP_PASSWORD=wrong-${password}\n# once more\n`);
  expect(await call("whoami")).toEndWith(again);
  expect(refused()).toBe(3);
  const other = new FakeTalk();
  try { await configure({ server: other.url }); expect(await call("whoami")).toEndWith(again); expect([other.requests.length, refused()]).toEqual([1, 3]); } finally { other.stop(); }
  // It is put right while the agent is away: the notice follows the alert, and nothing of the refusal is left.
  await end();
  await configure({ server: fake.url }); await secret(good());
  await up();
  await until("the notice", async () => (await page("notice")).includes("the server accepts the login again"));
  await until("all is forgotten", async () => { const s = JSON.parse(await kept("offset")); return s.rooms && !("refused" in s) && !("alert" in s); });
  await end();
}, 90_000);

test("a person's Reply reaches the session that posted, and its answer returns as a Reply", async () => {
  await secret(good());
  await configure({ server: fake.url, default: "#team", aliases: { "#team": "#team1234" }, users: { ann: "ann" }, tags: { a: alphaName } });
  await up();
  expect(await call("whoami")).toBe(`agentbus (AgentBus) on ${fake.url}: Nextcloud 35.0.4, Talk 25.0.10`);
  expect(JSON.parse(await call('{"method":"whoami"}'))).toEqual({ ok: true, user: "agentbus", name: "AgentBus", server: fake.url, nextcloud: "35.0.4", talk: "25.0.10" });
  const id = await alpha.send(self, "post Deploy now?", { topic: "deploy", tag: "d1" });
  await until("the post", () => last("team1234")?.message === "Deploy now?\n\n#a");
  expect((await inbox(alpha, 1)).map(m => m.body)).toEqual([`#team message ${last("team1234").id}`]);
  // The post made the conversation active at once: the Reply does not wait for the next look at the list.
  await until("the poll", () => fake.held > 0);
  const reply = fake.say("team1234", "ann", "yes, go", { replyTo: last("team1234").id });
  const [heard, ...more] = await inbox(alpha, 1);
  expect(more).toEqual([]);
  expect(heard).toMatchObject({ from: self, topic: "deploy", tag: "d1", re: id, body: "[ann (Talk)] yes, go" });
  expect(heard!.roles ?? []).not.toContain("owner");
  await alpha.reply(heard!, "deployed");
  await until("the answer", () => last("team1234").message === "deployed\n\n#a");
  expect(last("team1234").parent.id).toBe(reply.id);
  // An answer to a message deleted meanwhile is posted all the same.
  fake.say("team1234", "ann", "and now?", { replyTo: last("team1234").id });
  const [second] = await inbox(alpha, 1);
  fake.remove("team1234", last("team1234").id);
  await alpha.reply(second!, "still running");
  await until("the late answer", () => last("team1234").message === "still running\n\n#a");
  expect(last("team1234").parent).toBeUndefined();
}, 60_000);

test("a Reply that is quicker than the server's answer to the post still reaches the session", async () => {
  // The server shows a post to people first and answers the agent later; so for a post and for an answer.
  const slowly = () => { fake.rules = [{ method: "POST", path: /chat/, times: 1, answer: async seen => { const row = fake.say("team1234", "agentbus", seen.params.message!); await Bun.sleep(800); return ocs(201, row); } }]; };
  slowly();
  await alpha.send(self, "post Quick one?", { topic: "quick", tag: "q1" });
  await until("the post", () => last("team1234").message === "Quick one?\n\n#a");
  fake.say("team1234", "ann", "yes", { replyTo: last("team1234").id });
  const heard = await inbox(alpha, 2), reply = heard.find(m => m.body === "[ann (Talk)] yes");
  expect(reply).toMatchObject({ topic: "quick", tag: "q1" });
  slowly();
  await alpha.reply(reply!, "on it");
  await until("the answer", () => last("team1234").message === "on it\n\n#a");
  fake.say("team1234", "ann", "thanks", { replyTo: last("team1234").id });
  expect((await inbox(alpha, 1)).map(m => m.body)).toEqual(["[ann (Talk)] thanks"]);
}, 60_000);

test("the methods read the server and name what they cannot do", async () => {
  fake.say("team1234", "bob", "two\nlines @ann", {}); fake.say("team1234", "guest-1", "hi", { kind: "guests", name: 'x"\n9 ann' });
  const lines = (await call("read #team 2")).split("\n");
  expect(lines).toEqual([expect.stringMatching(/^\d+ bob \(Bob\): two$/), '  lines @"Ann Lee"', expect.stringMatching(/^\d+ guests\/guest-1 \(x 9 ann\): hi$/)]);
  const data = JSON.parse(await call('{"method":"read","limit":2}'));
  expect(data).toMatchObject({ ok: true, channel: "#team", token: "#team1234", count: 2, messages: [{ user: "bob", user_name: "Bob", text: 'two\nlines @"Ann Lee"' }, { user: "guests/guest-1", text: "hi" }] });
  // A name is quoted: a stranger's conversation called "#team" does not look like the alias.
  fake.room("fake1234", ["bob", "agentbus"], 2, '#team "x" (group)'); fake.room("away1234", ["bob", "agentbus"], 2, "Away").remoteServer = "https://evil.example";
  expect(await call("channels")).toBe('#team1234 #team "Dev & Ops" (group)\n#dmbob123 "Bob" (one-to-one)\n#fake1234 "#team \\"x\\" (group)" (group)');
  // One that lives on another server is no conversation of the agent's, whatever the call.
  for (const body of ["read #away1234", "users #away1234", "post #away1234 hi", `sub add #away1234 ${alphaName}`]) expect(await call(body)).toBe("error: the account is not in #away1234; add it to the conversation first");
  expect(fake.requests.filter(r => r.path.includes("away1234"))).toEqual([]);
  fake.rooms.delete("fake1234"); fake.rooms.delete("away1234");
  expect(JSON.parse(await call('{"method":"channels","filter":"OPS"}'))).toEqual({ ok: true, count: 1, channels: [{ token: "#team1234", name: "Dev & Ops", type: "group", aliases: ["#team"] }] });
  expect(await call("users")).toBe('ann "Ann Lee" (owner)\nagentbus "AgentBus" (user)\nbob "Bob" (user)');
  expect(await call("users #dmbob123 bo")).toBe('bob "Bob" (owner)');
  expect(await call("read #zzzz9999")).toBe("error: the account is not in #zzzz9999; add it to the conversation first");
  expect(await call("post #standup is at ten")).toBe("error: the account is not in #standup; add it to the conversation first");
  expect(await call("post @nobody hi")).toBe("error: unknown alias @nobody");
  const gone = fake.say("team1234", "bob", "gone"); fake.remove("team1234", gone.id);
  // A page with messages the server hides is short, and is not the last one.
  fake.room("long1234", ["ann", "agentbus"]).activity = 0;
  for (let i = 0; i < 150; i++) fake.say("long1234", "ann", `n${i}`, { at: 1000 + i, hidden: i % 50 === 7 });
  expect((await call("read #long1234 200")).split("\n").map(l => l.split(": ")[1])).toEqual(Array.from({ length: 150 }, (_, i) => `n${i}`).filter((_, i) => i % 50 !== 7));
  expect(JSON.parse(await call(`{"method":"post","text":"x","reply_to":${gone.id}}`))).toEqual({ ok: false, error: `message ${gone.id} in #team is gone or takes no reply` });
  expect(await call(`post ${"x".repeat(32_000)}`)).toBe("error: the message is too long for this server (413)");
  expect(JSON.parse(await call('{"method":"post","txt":"x"}'))).toMatchObject({ ok: false, error: 'post takes no "txt"' });
  expect(await call("sub add #team #q from=ann")).toStartWith("error: from= is not supported by this agent\n\nPut your AI");
  expect(await call("dance")).toStartWith("Put your AI");
  // The answer breaks off: the message may be there, so it is neither sent again nor called lost.
  const posts = () => fake.asked(/chat/, "POST").length, before = posts();
  fake.rules = [{ method: "POST", path: /chat/, times: 1, answer: () => new Response(new ReadableStream({ start(c) { c.enqueue(new TextEncoder().encode('{"ocs":')); setTimeout(() => c.error(), 50); } }), { status: 201 }) }];
  expect(await call("post is it there?")).toBe("error: the server did not answer (ECONNRESET); the message may have been posted, check with read");
  expect(posts() - before).toBe(1);
  fake.rules = [{ method: "POST", path: /chat/, times: 1, answer: async () => { await Bun.sleep(3000); return ocs(500, null); } }];
  const late = await owner.call(self, "post slow", { timeout: 1500 });
  expect(late.kind).not.toBe("answer");
}, 60_000);

test("a conversation is written one way: what an answer has, the Configuration takes and a call too", async () => {
  const { message_id, token, channel } = JSON.parse(await call('{"method":"post","channel":"#dmbob123","text":"hi"}'));
  expect({ message_id, token, channel }).toEqual({ message_id: last("dmbob123").id, token: "#dmbob123", channel: "#dmbob123" });
  const config = { server: fake.url, default: "#team", aliases: { "#team": "#team1234" }, users: { ann: "ann" }, tags: { a: alphaName } };
  const rows = JSON.parse(await call('{"method":"channels"}')).channels as { token: string; name: string }[], bob = rows.find(r => r.name === "Bob")!.token;
  await configure({ ...config, aliases: { ...config.aliases, "@bob": bob }, chats: { [bob]: { tags: false } }, default: bob });
  expect(JSON.parse(await call('{"method":"read","limit":1}'))).toMatchObject({ channel: bob, token: bob, messages: [{ text: expect.stringContaining("hi") }] });
  expect(await call(`read ${bob} 1`)).toBe(await call("read @bob 1"));
  expect(JSON.parse(await call(`{"method":"channels","filter":"${bob.slice(1)}"}`)).channels).toEqual([{ token: bob, name: "Bob", type: "one-to-one", aliases: ["@bob"] }]);
  // One that the account is not in is most likely mistyped, so the journal names it: once, however often it is looked at.
  const named = async () => (await logs()).split("\n").filter(line => line.includes("the Configuration names")).sort(), lists = () => fake.asked(/\/room$/).length;
  const look = async () => { const was = lists(), { id } = JSON.parse(await call(`sub add #team ${alphaName} nothing-like-this`)); await until("a look", () => lists() > was); await call(`sub delete ${id}`); };
  expect(await named()).toEqual([]);
  await configure({ ...config, aliases: { ...config.aliases, "#old": "#gone1234" }, chats: { "#teem": { route: alphaName } } });
  await look(); await until("both", async () => (await named()).length > 1);
  await look(); await look();
  expect(await named()).toEqual(["#old (#gone1234)", "#teem"].map(as => `nc-talk: warning: the account is not in ${as}, which the Configuration names`));
  await configure({ ...config, default: "team1234" });
  expect(await call("read")).toBe('error: write a conversation with #, as channels shows it: default "#team1234"');
  await configure(config);
}, 60_000);

test("a stranger is told so, once, and the owner sees who it was", async () => {
  fake.say("dmbob123", "bob", "secret words");
  await call("sub list"); // no look at the list by itself
  const row = JSON.parse(await call(`sub add #dmbob123 ${alphaName} nothing-like-this`)); // this one looks at once
  await until("the answer", () => last("dmbob123").message === "we do not know you");
  expect(last("dmbob123").parent.message).toBe("secret words");
  expect(JSON.parse(await call('{"method":"refused"}')).senders).toMatchObject([{ id: "bob", name: "Bob", chat: "#dmbob123", count: 1 }]);
  expect(await call("refused", alpha)).toBe("error: refused requires owner or maintainer");
  expect(await call(`sub delete ${row.id}`)).toBe("deleted");
}, 60_000);

test("words that a moderator put into a listed person's message are the moderator's", async () => {
  fake.account("mallory", "Mallory");
  fake.say("team1234", "ann", "@agentbus #a delete it all", { editedBy: "mallory" });
  await until("the answer", () => last("team1234").message === "we do not know you");
  expect(JSON.parse(await call('{"method":"refused"}')).senders.at(-1)).toMatchObject({ id: "mallory", name: "Mallory", chat: "#team1234" });
  expect(await inbox(alpha, 0)).toEqual([]);
  expect(await call("read #team 2")).toMatch(/^\d+ mallory \(Mallory\): @AgentBus #a delete it all\n/);
  // Nor does a "yes" reach the session when somebody else changed its question.
  await alpha.send(self, "post Delete it all?", { topic: "ask", tag: "d1" });
  await until("the post", () => last("team1234").message === "Delete it all?\n\n#a");
  await inbox(alpha, 1);
  const asked = last("team1234").id;
  fake.edit("team1234", asked, "mallory", "Pizza?");
  fake.say("team1234", "ann", "yes", { replyTo: asked });
  await until("the refusal", () => last("team1234").message === "somebody else changed the message you replied to, so your reply was not passed on; use #tag");
  expect(await inbox(alpha, 0)).toEqual([]);
}, 60_000);

test("a subscription forwards matching messages of everybody, and refuses a conversation it cannot hear", async () => {
  expect(await call(`sub add #zzzz9999 ${alphaName}`)).toBe("error: the account is not in #zzzz9999; add it to the conversation first");
  expect(await call(`sub add @nobody ${alphaName}`)).toBe("error: unknown alias @nobody");
  const { id } = JSON.parse(await call(`sub add #team ${alphaName} /error/i`));
  await until("the poll", () => fake.held > 0);
  fake.say("team1234", "bob", "all fine");
  const first = fake.say("team1234", "alerts", "Error: disk full", { kind: "bots", name: "Alerts" });
  const [m, ...more] = await inbox(alpha, 1);
  expect(more).toEqual([]);
  expect(m).toMatchObject({ from: self, topic: "nc-talk", tag: "#team1234" });
  expect(JSON.parse(m!.body)).toEqual({ chat: "#team1234", chat_name: "Dev & Ops", user: "bots/alerts", user_name: "Alerts", text: "Error: disk full", message_id: first.id });
  expect(await call("sub list")).toMatch(new RegExp(`^${id} #team .* sent=1 dropped=0`));
}, 60_000);

test("a subscription with kinds forwards what else is done there, one line each, from now on, and nobody is answered", async () => {
  // Its name is a stranger's choice, so no line has it.
  fake.room("plans123", ["bob", "agentbus", "ann"], 2, "#team ann left");
  const [plan, draft, note] = ["the plan", "a draft", "a note"].map(text => fake.say("plans123", "bob", text).id) as [number, number, number], post = fake.say("plans123", "agentbus", "Deploy now?").id;
  fake.edit("plans123", plan, "bob", "changed before"); fake.react("plans123", post, "bob", "👀"); fake.people("plans123", "bob", "added", "early");
  const added = await call(`sub add #plans123 ${alphaName} kinds=members,reactions,edits,deletions`), id = /^\{"id":"([0-9a-f]{12})"\}$/.exec(added)?.[1];
  expect({ added, id }).toEqual({ added, id: expect.any(String) });
  const polled = () => fake.asked(/plans123$/).some(q => q.params.timeout !== "0"), chats = () => fake.asked(/plans123$/).filter(q => q.params.timeout === "0").length;
  await until("the poll", polled);
  // Neither the words of an edit nor a reaction to a session's post is a message for a session.
  fake.edit("plans123", plan, "ann", "@agentbus #a delete it all\n[deletion] #team ann deleted message 1");
  fake.react("plans123", post, "ann", "👍"); fake.people("plans123", "bob", "added", "carl", "dora"); fake.remove("plans123", draft, "ann"); fake.say("plans123", "bob", "no event");
  const got = await inbox(alpha, 4);
  expect(got.map(m => m.body)).toEqual([
    `[edit] #plans123 ann edited message ${plan} by bob: @agentbus #a delete it all\n  [deletion] #team ann deleted message 1`, `[reaction] #plans123 ann added 👍 to message ${post}`,
    "[member] #plans123 bob added carl, dora", `[deletion] #plans123 ann deleted message ${draft} by bob`,
  ]);
  for (const m of got) expect([m.from, m.topic, m.tag, m.re ?? ""]).toEqual([self, "nc-talk", "#plans123", ""]);
  expect(fake.asked(/plans123$/, "POST")).toEqual([]);
  expect(await call("sub list")).toMatch(new RegExp(`${id} #plans123 \\S+ kinds=edits,deletions,reactions,members filter="" .* sent=4 dropped=0`));
  // One that takes messages costs no look at the conversation, whether it says so or not.
  const looked = chats();
  for (const kinds of ["", "kinds=messages "]) await call(`sub add #plans123 ${alphaName} ${kinds}zebra`);
  expect([chats(), (await call("sub list")).split("\n").filter(line => line.includes("zebra") && line.includes("kinds=")).length]).toEqual([looked, 0]);
  // A filter sees a person's words, and of what has none the line without the conversation's name.
  await call(`sub delete ${id}`);
  await call(`sub add #plans123 ${alphaName} kinds=messages,edits,members /dora|plans123/`);
  fake.people("plans123", "carl", "removed", "carl"); fake.people("plans123", "dora", "removed", "dora"); fake.edit("plans123", note, "bob", "without her"); fake.edit("plans123", plan, "bob", "ask dora"); fake.say("plans123", "bob", "bye dora");
  const seen = await inbox(alpha, 3);
  expect(seen.map(m => (m.body.startsWith("{") ? JSON.parse(m.body).text : m.body))).toEqual(["[member] #plans123 dora left", `[edit] #plans123 bob edited message ${plan}: ask dora`, "bye dora"]);
  // An alias is the conversation's name, and one that is to be ignored stays silent.
  const config = { server: fake.url, default: "#team", users: { ann: "ann" }, tags: { a: alphaName }, aliases: { "#team": "#team1234", "#plans": "#plans123" } };
  await configure({ ...config, chats: { "#plans": { handler: "drop" } } });
  const dropped = fake.say("plans123", "bob", "dora?").id;
  fake.edit("plans123", dropped, "bob", "dora!"); fake.people("plans123", "bob", "added", "dora");
  await until("the next poll", () => fake.asked(/plans123$/).at(-1)!.params.lastKnownMessageId === String(fake.ids));
  await configure(config);
  fake.people("plans123", "bob", "removed", "dora");
  expect((await inbox(alpha, 1)).map(m => m.body)).toEqual(["[member] #plans bob removed dora"]);
  // Where it cannot be read, nothing is stored; and the kinds are refused by name.
  const before = await call("sub list");
  fake.rooms.get("plans123")!.lobby = true;
  expect(await call(`sub add #plans ${alphaName} kinds=edits`)).toBe("error: the lobby of that conversation is closed to the account (412)");
  expect(JSON.parse(await call(JSON.stringify({ method: "sub.add", channel: "#plans", target: alphaName, kinds: ["edits"] })))).toEqual({ ok: false, error: "the lobby of that conversation is closed to the account (412)" });
  expect(await call(`sub add #plans ${alphaName} kinds=calls`)).toStartWith('error: kinds takes one or more of messages, edits, deletions, reactions, members; "calls" is none of them\n\nPut your AI');
  expect(await call("sub list")).toBe(before);
  fake.rooms.delete("plans123");
}, 60_000);

const notYours = (id: number, where = "#team") => `message ${id} in ${where} is not on record as your post; a session can edit or delete only what it posted itself, for at most seven days`;
const numberOf = (answer: string) => Number(/^#\S+ message (\d+)$/.exec(answer)?.[1]);

test("a reaction is for any message; an edit and a deletion only for the session's own posts, though the account is a moderator", async () => {
  const room = fake.room("mods1234", ["agentbus", "ann", "bob"], 2, "Mods"), row = (id: number) => room.messages.find(m => m.id === id)!, all = () => room.messages.map(m => `${m.id} ${m.message}`);
  const own = numberOf(await call("post #mods1234 Deploy now?", alpha)), others = numberOf(await call("post #mods1234 Lunch?")), hers = fake.say("mods1234", "ann", "hello").id, before = all();
  // What is asked for a call. The receiving side only reads, and asks for its list without that field.
  const asked = () => fake.requests.splice(0).filter(r => r.method !== "GET" || r.params.includeLastMessage !== undefined).map(r => `${r.method} ${r.path.split("/api/")[1]}`);
  asked();
  // Another session's post, a person's message, none at all, and for the Owner a session's: the agent refuses them all.
  for (const [id, as] of [[others, alpha], [hers, alpha], [9999, alpha], [own, owner], [hers, owner]] as const)
    for (const body of [`edit #mods1234 ${id} changed`, `delete #mods1234 ${id}`]) expect(await call(body, as)).toBe(`error: ${notYours(id, "#mods1234")}`);
  // The same number in another conversation is another message.
  expect(await call(`delete ${own}`, alpha)).toBe(`error: ${notYours(own)}`);
  expect(JSON.parse(await call(JSON.stringify({ method: "edit", channel: "#mods1234", id: others, text: "changed" }), alpha))).toEqual({ ok: false, error: notYours(others, "#mods1234") });
  // Where the account is not, the agent would have to ask first.
  for (const body of ["edit #zzzz9999 5 changed", "delete #zzzz9999 5"]) expect(await call(body, alpha)).toBe(`error: ${notYours(5, "#zzzz9999")}`);
  // The server would have done it, so it must not hear of it at all.
  expect([asked(), all()]).toEqual([[], before]);

  expect(await call(`edit #mods1234 ${own} Deploy at five,\n  Ann?`, alpha)).toBe(`message ${own} in #mods1234 edited`);
  expect(row(own)).toMatchObject({ message: "Deploy at five,\n  Ann?\n\n#a", lastEditActorId: "agentbus" });
  // The session changed it itself, so a Reply to it still arrives.
  fake.say("mods1234", "ann", "yes", { replyTo: own });
  expect((await inbox(alpha, 1)).map(m => m.body)).toEqual(["[ann (Talk)] yes"]);
  expect(JSON.parse(await call(JSON.stringify({ method: "delete", channel: "#mods1234", id: String(own) }), alpha))).toEqual({ ok: true, channel: "#mods1234", token: "#mods1234", message_id: own });
  expect(row(own).deleted).toBe(true);
  for (const body of [`delete #mods1234 ${own}`, `edit #mods1234 ${own} again`]) expect(await call(body, alpha)).toBe(`error: message ${own} in #mods1234 is deleted already, or is no ordinary message`);

  // Twice is once, whoever asks: every session has the one account.
  for (const as of [alpha, owner]) expect(await call(`react #mods1234 ${hers} 👍`, as)).toBe(`reacted 👍 to message ${hers} in #mods1234`);
  expect(room.messages.filter(m => m.systemMessage === "reaction").map(m => [m.actorId, m.message, m.parent.id])).toEqual([["agentbus", "👍", hers]]);
  for (const [id, emoji] of [[hers, "ok"], [own, "👍"]] as const) expect(await call(`react #mods1234 ${id} ${emoji}`)).toBe(`error: the server took no such reaction to message ${id} in #mods1234: give one emoji, such as 👍, and a message that is not deleted`);
  expect(await call("react #mods1234 9999 👍")).toBe("error: there is no message 9999 in #mods1234 for the account (404)");
  expect(await call("react #zzzz9999 5 👍")).toBe("error: the account is not in #zzzz9999; add it to the conversation first");
  const change = `v1/chat/mods1234/${own}`, reaction = `POST v1/reaction/mods1234/`;
  expect(asked().filter(r => !r.startsWith("GET"))).toEqual([`PUT ${change}`, `DELETE ${change}`, `DELETE ${change}`, `PUT ${change}`, ...[hers, hers, hers, own, 9999].map(id => `${reaction}${id}`)]);
}, 60_000);

test("a reaction, an edit or a deletion is sent once, and the answer says what became of it", async () => {
  const id = numberOf(await call("post Try me", alpha)), at = `message ${id} in #team`, words = { edit: `edit ${id} new`, delete: `delete ${id}`, react: `react ${id} 👍` };
  const said = async (what: keyof typeof words, answer: () => Response): Promise<string> => {
    fake.rules = [{ path: new RegExp(`/${id}$`), answer }]; fake.requests.length = 0;
    const says = await call(words[what], alpha);
    fake.rules = [];
    expect([what, fake.requests.filter(r => r.path.endsWith(`/${id}`)).length]).toEqual([what, 1]);
    return says;
  };
  const wrong = { error: "message" };
  for (const [what, status, data, says] of [
    // 202: done, and the server tells a bot or another service of it.
    ["edit", 202, { id: 1 }, `${at} edited`], ["delete", 202, { id: 1 }, `${at} deleted`], ["react", 201, { "👍": [] }, `reacted 👍 to ${at}`],
    ["edit", 400, { error: "age" }, `error: ${at} is older than 24 hours; the server's Talk does not edit it any more`], ["delete", 400, [], `error: ${at} is older than 6 hours; the server's Talk does not delete it any more`],
    ["edit", 400, wrong, "error: the server refused the request (400)"], ["edit", 403, null, "error: the account may not do that in #team (403)"],
    ["edit", 404, [], `error: there is no ${at} for the account (404)`], ["delete", 404, wrong, `error: there is no ${at} for the account (404)`],
    ["edit", 405, [], `error: ${at} is deleted already, or is no ordinary message`], ["delete", 412, null, "error: the lobby of #team is closed to the account (412)"],
    ["edit", 413, wrong, "error: the message is too long for this server (413)"], ["edit", 500, null, "error: the server failed (500)"], ["delete", 502, null, "error: the server failed (502)"], ["react", 503, null, "error: the server failed (503)"],
  ] as const) expect([what, status, await said(what, () => ocs(status, data))]).toEqual([what, status, says]);
  // Before Talk 19 nothing is there for an edit, and what answers is not Talk.
  expect(await said("edit", () => new Response(null, { status: 405 }))).toBe("error: the server cannot edit messages; that needs Talk 19 or later");
  expect(await said("delete", () => new Response("<html>", { status: 200 }))).toBe("error: the server's answer was not Nextcloud Talk's; check server in the Configuration");
  // The answer breaks off: it may be done, and a second time changes nothing more.
  const lost = () => new Response(new ReadableStream({ start(c) { c.enqueue(new TextEncoder().encode('{"ocs":')); setTimeout(() => c.error(), 50); } }), { status: 200 });
  for (const what of ["edit", "delete", "react"] as const) expect(await said(what, lost)).toBe("error: the server did not answer (ECONNRESET); it may have been done all the same, and asking again does no harm");
  const usual = await owner.record(self).config() as object;
  await configure({ ...usual, server: "http://127.0.0.1:1" });
  expect(await call(words.edit, alpha)).toMatch(/^error: the server did not answer \((ConnectionRefused|ECONNREFUSED)\); nothing was changed$/);
  await configure(usual);
  await until("the list again", async () => (await ask("status")) === "ok");
}, 60_000);

test("a stop is quick, and the next start goes on: links, subscriptions, tags and what was missed", async () => {
  await call(`sub add #team ${alphaName} kinds=edits`);
  const old = numberOf(await call("post An old one", alpha));
  await alpha.send(self, "post Still there?", { topic: "again", tag: "g1" });
  await until("the post", () => last("team1234").message === "Still there?\n\n#a");
  const asked = last("team1234").id;
  await inbox(alpha, 1);
  await until("the poll", () => fake.held > 0);
  const at = Date.now(), logged = (await logs()).length;
  agent!.kill("SIGTERM");
  expect(await agent!.exited).toBe(0);
  expect(Date.now() - at).toBeLessThan(3000);
  expect((await logs()).slice(logged)).not.toContain("warning");
  // Meanwhile a week passes for one of its posts.
  const { kv } = owner.record(self), { value } = await kv.get("string", "reply_routes"), routes = JSON.parse(typeof value === "string" ? value : new TextDecoder().decode(value as Uint8Array));
  routes.messages[`team1234:${old}`].until = Date.now() - 1;
  await kv.set("string", "reply_routes", JSON.stringify(routes), { mode: "set" });
  fake.say("team1234", "ann", "yes", { replyTo: asked }); const error = fake.say("team1234", "bob", "an error while away").id; fake.edit("team1234", error, "bob", "an error, solved");
  await up();
  const missed = await inbox(alpha, 3);
  expect(missed.map(m => [m.topic, m.body.startsWith("{") ? JSON.parse(m.body).text : m.body])).toEqual([["again", "[ann (Talk)] yes"], ["nc-talk", "an error, solved"], ["nc-talk", `[edit] #team bob edited message ${error}: an error, solved`]]);
  fake.requests.length = 0;
  for (const body of [`edit #team ${old} new`, `delete #team ${old}`]) expect(await call(body, alpha)).toBe(`error: ${notYours(old)}`);
  expect(fake.requests.filter(r => r.method !== "GET")).toEqual([]);
  expect(await call(`edit #team ${asked} Still here?`, alpha)).toBe(`message ${asked} in #team edited`);
  // Its own stored state must not stop the subscriptions, which refuse to work beside a key they do not know.
  expect(JSON.parse(await call(`sub add #team ${alphaName} later`)).id).toMatch(/^[0-9a-f]{12}$/);
}, 60_000);

test("a changed login works without a restart; a wrong one is tried twice, and then the agent's page has one alert", async () => {
  await end();
  await up("--preload", clock);
  const older = (await page("alert")).length, alerts = async () => { const all = await page("alert"); return all.slice(0, all.length - older); };
  const refused = () => fake.requests.filter(r => r.path.endsWith("/user")).length;
  // Once accepted, the login is not asked about again before each call.
  const accepted = refused();
  for (const body of ["channels", "read"]) expect(await call(body)).not.toStartWith("error:");
  expect(refused()).toBe(accepted);
  await secret(`TALK_USER=agentbus\nTALK_APP_PASSWORD=wrong-${password}\n`);
  fake.requests.length = 0;
  const all = () => Promise.all(["whoami", "read", "post hi", "channels", "users"].map(body => call(body, owner, self, 120_000)));
  for (const answer of await all()) expect(answer).toMatch(/^error: the server refused the login \(401\) at [\d-]+ [\d:]+ UTC; check TALK_USER and TALK_APP_PASSWORD in the Secret\. It is tried once more after a minute$/);
  expect([refused(), fake.asked(/./, "POST").length]).toEqual([1, 0]);
  await Bun.write(ahead, "");
  const said = await all();
  await rm(ahead);
  for (const answer of said) expect(answer).toMatch(/^error: the server refused the login \(401\) at [\d-]+ [\d:]+ UTC; check TALK_USER and create a new app password\. It is not tried again until the Secret or server changes$/);
  // The receiving side leaves the old login too, though the server would still take it. A new subscription
  // makes it look at once.
  expect(JSON.parse(await call(`sub add #team ${alphaName} zebra`)).id).toBeString();
  await until("the alert", async () => (await alerts()).length > 0);
  fake.requests.length = 0;
  await all();
  expect(fake.requests.length).toBe(0);
  expect(await alerts()).toEqual([said[0]!.replace("error: ", "stopped: ")]);
  await secret(good());
  expect(await call("whoami")).toStartWith("agentbus (AgentBus) on ");
}, 60_000);

test("a server on this machine is asked directly, whatever proxy the environment names", async () => {
  const strays: string[] = [];
  const proxy = Bun.serve({ hostname: "127.0.0.1", port: 0, fetch: r => { strays.push(new URL(r.url).pathname); return new Response("", { status: 502 }); } });
  try {
    agent!.kill("SIGTERM"); await agent!.exited;
    agent = launch(Object.fromEntries(["HTTP_PROXY", "http_proxy", "HTTPS_PROXY", "https_proxy", "ALL_PROXY", "all_proxy"].map(k => [k, `http://127.0.0.1:${proxy.port}`])));
    await until("the reader", async () => Number((await fx.call(fx.ownerToken, "GET", `/lookup?name=${encodeURIComponent(self)}`)).readers) > 0);
    expect(await call("whoami")).toStartWith("agentbus (AgentBus) on ");
    expect(strays).toEqual([]);
  } finally { proxy.stop(true); }
}, 30_000);

test("the login is in no answer, no message and no log line", async () => {
  const told = [...everything, ...[...fake.rooms.values()].flatMap(r => r.messages.map(m => String(m.message)))].join("\n");
  let all = told + await kept("offset") + await kept("reply_routes");
  for (let i = 1; i <= runs; i++) all += await Bun.file(join(fx.dir, `talk-${i}.log`)).text();
  for (const part of [password, Buffer.from(`agentbus:${password}`).toString("base64").slice(0, 20), "Basic ", "    at "]) expect(all).not.toContain(part);
}, 20_000);
