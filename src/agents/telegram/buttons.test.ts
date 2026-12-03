import { expect, test } from "bun:test";
import { spawn, type Subprocess } from "bun";
import { join } from "node:path";
import { Bus, KVNotFound } from "../../clients/typescript/src/index.js";
import { identity, startFixture } from "../slack/daemon.ts";
import { handlePress } from "./press.ts";
import type { CallbackQuery } from "./receive.ts";
import { Router } from "./router.ts";
import { telegramWeb } from "./telegramapi.ts";

const plain = 100, open = -200, drop = -300;
const expiryNotice = "route expired or evicted; use #tag";
const data = "#b " + "é".repeat(30) + "!"; // 64 UTF-8 bytes, with a tag-shaped prefix.
const buttons = [[{ text: "Note", data }, { text: "Junk", data: "junk" }]];

type Params = Record<string, unknown>;
type BotCall = { method: string; params: Params };

function callback(id: string, message: number, user = 42, chat = plain, choice = data): CallbackQuery {
  return {
    id, data: choice, from: { id: user, username: `person${user}` },
    message: { message_id: message, chat: { id: chat, type: "supergroup", title: "Fixture chat" } },
  };
}

async function until(description: string, check: () => boolean | Promise<boolean>) {
  const deadline = Date.now() + 6000;
  while (Date.now() < deadline) {
    if (await check()) return;
    await Bun.sleep(20);
  }
  throw new Error(`Telegram fixture did not ${description}`);
}

function fakeBot(onCall: (method: string, params: Params) => Promise<unknown> | unknown) {
  const calls: BotCall[] = [];
  const server = Bun.serve({ hostname: "127.0.0.1", port: 0, async fetch(request) {
    const method = new URL(request.url).pathname.split("/").at(-1)!;
    const params = await request.json() as Params;
    calls.push({ method, params });
    const result = await onCall(method, params);
    if (result === undefined) return Response.json({ ok: false, description: `unexpected ${method}` }, { status: 400 });
    return Response.json({ ok: true, result });
  } });
  return { calls, url: `http://127.0.0.1:${server.port}`, stop: () => server.stop(true) };
}

function assertAnswers(calls: BotCall[], id: string, ...notices: (string | undefined)[]) {
  const actual = calls.filter(c => c.method === "answerCallbackQuery" && c.params.callback_query_id === id);
  expect(actual.map(c => c.params)).toEqual(notices.map(text => ({ callback_query_id: id, ...(text === undefined ? {} : { text }) })));
}

async function makeTelegram() {
  const fx = await startFixture();
  const self = `#tg-buttons-${process.pid}@t`, a = `#button-poster-${process.pid}@t`, b = `#button-default-${process.pid}@t`;
  let agent: Subprocess | undefined;
  let sequence = 0, message = 100;
  const updates: { update_id: number; callback_query: CallbackQuery }[] = [];
  const bot = fakeBot((method, params) => {
    if (method === "getMe") return { id: 99, is_bot: true, username: "fixture_bot" };
    if (method === "getUpdates") return updates.filter(update => update.update_id >= Number(params.offset));
    if (method === "sendMessage") return { message_id: ++message };
    if (method === "answerCallbackQuery" || method === "editMessageReplyMarkup") return true;
  });
  async function stopAgent() {
    if (!agent) return;
    agent.kill("SIGKILL");
    await agent.exited;
    agent = undefined;
  }
  async function close() {
    await stopAgent();
    bot.stop();
    await fx.stop();
  }
  try {
    const token = await identity(fx, self);
    const owner = Bus.connect({ addr: fx.socket, token: fx.ownerToken });
    const poster = Bus.connect({ addr: fx.socket, token: await identity(fx, a) });
    const other = Bus.connect({ addr: fx.socket, token: await identity(fx, b) });
    const kv = owner.record(self).kv;
    await fx.call(fx.ownerToken, "POST", "/configure", { name: self, config: {
      default: "#plain", aliases: { "#plain": String(plain), "#open": String(open), "#drop": String(drop) },
      route: b, tags: { a, b }, users: { 42: "alex" },
      chats: { "#open": { anyone: true, route: b }, "#drop": { handler: "drop" } },
    } });
    await fx.call(fx.ownerToken, "POST", "/secret", { name: self,
      secret: `TELEGRAM_BOT_TOKEN=fixture\nTELEGRAM_API_URL=${bot.url}\n` });
    async function start() {
      const log = join(fx.dir, "buttons.log");
      agent = spawn(["bun", "telegram.ts"], { cwd: import.meta.dir,
        env: { ...process.env, AGENT_BUS_ADDR: fx.socket, AGENT_BUS_NAME: self, AGENT_BUS_TOKEN: token },
        stdout: Bun.file(log), stderr: Bun.file(log) });
      await until("start serving", async () => Number((await owner.record(self).lookup()).readers) > 0);
    }
    async function post(channel = "#plain") {
      const tag = `ask-${message + 1}`, topic = "original-post";
      const id = await poster.send(self, JSON.stringify({ method: "post", channel, text: "Choose", buttons }), { topic, tag });
      let answer = await poster.consume({ topic, tag, wait: 3000 });
      while (answer?.receipt === "ack") answer = await poster.consume({ topic, tag, wait: 3000 });
      expect(answer?.re).toBe(id);
      const result = JSON.parse(answer!.body);
      return { id, topic, tag, mid: Number(result.message_id) };
    }
    async function waitOffset(update: number) {
      await until(`persist offset beyond update ${update}`, async () => {
        try { return Number((await kv.get("string", "offset")).value) > update; }
        catch (error) { if (error instanceof KVNotFound) return false; throw error; }
      });
    }
    async function press(q: CallbackQuery) {
      const id = ++sequence;
      updates.push({ update_id: id, callback_query: q });
      await waitOffset(id);
      return id;
    }
    const readRoutes = async () => JSON.parse(String((await kv.get("string", "reply_routes")).value));
    const writeRoutes = (routes: unknown) => kv.set("string", "reply_routes", JSON.stringify(routes), { mode: "set" });
    const sendCount = () => bot.calls.filter(c => c.method === "sendMessage").length;
    async function noDelivery() {
      expect(await poster.consume({ wait: 50 })).toBeNull();
      expect(await other.consume({ wait: 50 })).toBeNull();
    }
    await start();
    return { a, bot, close, fx, kv, noDelivery, other, owner, post, poster, press, readRoutes, self, sendCount, start, stopAgent, waitOffset, writeRoutes };
  } catch (error) {
    await close();
    throw error;
  }
}

test("a Telegram button follows the posting session and its answer replies to the post", async () => {
  const t = await makeTelegram();
  try {
    const post = await t.post();
    await t.press(callback("listed", post.mid));
    const got = await t.poster.consume({ wait: 250 });
    expect(got?.envelope).toMatchObject({ from: t.self, to: t.a, topic: post.topic, tag: post.tag, re: post.id, body: `[alex (TG button)] ${data}` });
    expect(await t.other.consume({ wait: 50 })).toBeNull();
    assertAnswers(t.bot.calls, "listed", undefined);
    const before = t.sendCount();
    await t.poster.reply(got!, "Choice received");
    await until("post the session answer", () => t.sendCount() > before);
    const answer = t.bot.calls.filter(c => c.method === "sendMessage").at(-1);
    expect(answer?.params).toMatchObject({ chat_id: String(plain), reply_to_message_id: post.mid, text: "Choice received\n\n#a" });
  } finally { await t.close(); }
}, 15000);

test("an unlisted Telegram presser needs anyone on the post's chat", async () => {
  const t = await makeTelegram();
  try {
    const closedPost = await t.post(), openPost = await t.post("#open");
    const before = t.sendCount();
    await t.press(callback("denied", closedPost.mid, 77));
    await t.noDelivery();
    assertAnswers(t.bot.calls, "denied", "we do not know you");
    expect(t.sendCount()).toBe(before);
    const refused = await t.owner.call(t.self, '{"method":"refused"}', { timeout: 3000 });
    expect(refused.kind).toBe("answer");
    if (refused.kind === "answer") expect(JSON.parse(refused.message.body).senders).toMatchObject([{ id: "77", chat: String(plain), count: 1 }]);
    await t.press(callback("allowed", openPost.mid, 77, open));
    expect((await t.poster.consume({ wait: 250 }))?.envelope).toMatchObject({ re: openPost.id, body: `[Telegram user 77 (TG button)] ${data}` });
    expect(await t.other.consume({ wait: 50 })).toBeNull();
    assertAnswers(t.bot.calls, "allowed", undefined);
  } finally { await t.close(); }
}, 20000);

test("expired evicted and unmapped Telegram buttons never fall through to a chat route", async () => {
  const t = await makeTelegram();
  try {
    const expired = await t.post(), evicted = await t.post();
    await t.stopAgent();
    const routes = await t.readRoutes();
    routes.messages[`${plain}:${expired.mid}`].until = Date.now() - 1;
    delete routes.messages[`${plain}:${evicted.mid}`];
    (routes.gone ??= {})[`${plain}:${evicted.mid}`] = Date.now();
    await t.writeRoutes(routes);
    await t.start();
    const before = t.sendCount();
    for (const [id, mid] of [["expired", expired.mid], ["evicted", evicted.mid], ["unmapped", 9999]] as const) {
      await t.press(callback(id, mid));
      await t.noDelivery();
      assertAnswers(t.bot.calls, id, expiryNotice);
    }
    expect(t.sendCount()).toBe(before);
  } finally { await t.close(); }
}, 20000);

test("forged Telegram button data never sends to the session or default route", async () => {
  const t = await makeTelegram();
  try {
    const post = await t.post();
    await t.press(callback("forged", post.mid, 42, plain, "#b forged"));
    await t.noDelivery();
    assertAnswers(t.bot.calls, "forged", "unknown button");
    await t.press(callback("overlong", post.mid, 42, plain, data + "!"));
    await t.noDelivery();
    assertAnswers(t.bot.calls, "overlong", "unknown button");
    // The forgery leaves the stored buttons available for the first real press.
    await t.press(callback("valid", post.mid));
    expect((await t.poster.consume({ wait: 250 }))?.envelope).toMatchObject({ re: post.id });
    assertAnswers(t.bot.calls, "valid", undefined);
  } finally { await t.close(); }
}, 15000);

test("a second Telegram press and a redelivered update send once per post", async () => {
  const t = await makeTelegram();
  try {
    const post = await t.post();
    const update = await t.press(callback("first", post.mid));
    // Replay the original getUpdates entry after a restart with its old offset.
    await t.stopAgent();
    await t.kv.set("string", "offset", String(update), { mode: "set" });
    await t.start();
    await t.waitOffset(update);
    await t.press(callback("second", post.mid, 42, plain, "junk"));
    const delivered = await t.poster.consume({ wait: 250 });
    expect(delivered?.body).toBe(`[alex (TG button)] ${data}`);
    await t.noDelivery();
    assertAnswers(t.bot.calls, "first", undefined, undefined);
    assertAnswers(t.bot.calls, "second", "already chosen: Note");
  } finally { await t.close(); }
}, 20000);

test("a dropped inline or undeliverable Telegram press is answered exactly once", async () => {
  const t = await makeTelegram();
  try {
    const dropped = await t.post("#drop"), post = await t.post();
    await t.press(callback("drop", dropped.mid, 42, drop));
    await t.press({ id: "inline", from: { id: 42 }, data });
    // The fixture daemon refuses this press after routing it to the poster.
    await t.fx.call(t.fx.ownerToken, "POST", "/manage", { name: t.a, allow: [] });
    await t.press(callback("undeliverable", post.mid));
    assertAnswers(t.bot.calls, "drop", undefined);
    assertAnswers(t.bot.calls, "inline", undefined);
    assertAnswers(t.bot.calls, "undeliverable", "not delivered; press again");
    await t.noDelivery();
    await t.fx.call(t.fx.ownerToken, "POST", "/manage", { name: t.a, allow: ["*"] });
    await t.press(callback("retry", post.mid));
    assertAnswers(t.bot.calls, "retry", undefined);
    expect((await t.poster.consume({ wait: 250 }))?.envelope).toMatchObject({ re: post.id });
  } finally { await t.close(); }
}, 20000);

test("racing Telegram presses send once before a held keyboard edit finishes", async () => {
  const fx = await startFixture();
  const self = `#tg-race-${process.pid}@t`, peer = `#tg-race-peer-${process.pid}@t`;
  const send = Promise.withResolvers<void>(), edit = Promise.withResolvers<void>();
  let sends = 0, edits = 0;
  const bot = fakeBot(async method => {
    if (method === "editMessageReplyMarkup") {
      if (++edits === 1) await edit.promise;
      return true;
    }
    if (method === "answerCallbackQuery") return true;
  });
  const work: Promise<void>[] = [];
  try {
    const bus = Bus.connect({ addr: fx.socket, token: await identity(fx, self) });
    const recipient = Bus.connect({ addr: fx.socket, token: await identity(fx, peer) });
    const router = new Router({ self, get: async () => undefined, set: async () => {},
      config: async () => ({ aliases: {}, users: { 42: "alex" } }), fallback: async () => false, log: () => {},
      tell: async () => { throw new Error("a callback must be answered by the Bot API"); },
      send: async (route, body, reply_to) => {
        if (++sends === 1) await send.promise;
        return (await bus.request("POST", "/send", { ...route, body, reply_to })).message_id;
      },
    });
    const original = await recipient.send(self, "post", { topic: "original", tag: "one" });
    await router.posted(String(plain), 7, { to: peer, topic: "original", tag: "one", re: original }, buttons.flat());
    const deps: Parameters<typeof handlePress>[1] = {
      route: (p, chat, title) => router.press(p, chat, title), log: () => {},
      call: (method, params) => telegramWeb("fixture", bot.url, "write", method, params),
    };
    work.push(handlePress(callback("race-first", 7), deps));
    await until("enter the first send", () => sends === 1);
    work.push(handlePress(callback("race-second", 7, 42, plain, "junk"), deps));
    send.resolve();
    await until("enter the held keyboard edit", () => edits > 0);
    await work[1];
    expect(sends).toBe(1);
    expect((await recipient.consume({ wait: 250 }))?.envelope).toMatchObject({ re: original, body: `[alex (TG button)] ${data}` });
    expect(await recipient.consume({ wait: 50 })).toBeNull();
    assertAnswers(bot.calls, "race-first");
    assertAnswers(bot.calls, "race-second", "already chosen: Note");
    edit.resolve();
    await work[0];
    assertAnswers(bot.calls, "race-first", undefined);
  } finally {
    send.resolve();
    edit.resolve();
    await Promise.allSettled(work);
    bot.stop();
    await fx.stop();
  }
}, 15000);
