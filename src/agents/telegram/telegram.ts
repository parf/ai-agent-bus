#!/usr/bin/env bun
import { dispatchAsk } from "../shared/metadata.ts";
import manifest from "./agent.json";
// The Telegram agent (Plans/R1.0-Release/done/telegram/README.md#telegram-agent):
// one process that serves itself over the bus, reads its token from the
// record's bus secret, and puts a Telegram bot behind #telegram/<account>@<realm>.
//
// Each call runs in one context: one snapshot of the bus secret, so a call
// never mixes two chats, and one absolute deadline, the caller's, which
// every Telegram request and retry stays inside. Every method answers a
// result; the one output boundary renders it as text or, for a JSON call,
// as Telegram's own {"ok": …} shape, and nothing of the agent's
// credentials or of a stack escapes.
import { Bus, type Message } from "../../clients/typescript/src/index.js";
import { parseEnvFile } from "../shared/envfile.js";
import { configFault, parseConfig, resolveDestination, secretFault, type Config } from "./config.js";
import { parseCall } from "./parse.js";
import { describe, imageAsk } from "./help.js";
import { DeadlinePassed, telegramWeb } from "./telegramapi.ts";
import { fail, ok, render, type Result } from "./render.ts";
import { Seen } from "./seen.ts";
import { Receiver } from "./receive.ts";
import { handlePress } from "./press.ts";
import { Router } from "./router.ts";
import { Forwarder } from "./forward.ts";
import { learnBotId } from "./identity.ts";
import { botInGroup, privacyMode, refusedAnswer, refusedNotice } from "./group.ts";
import { ChatPort, ChatSubscriptions, staff as mayChangeSubscriptions, subscriptionList } from "../shared/subscription-port.ts";
import { SubscriptionError } from "../shared/subscriptions.ts";

const name = (process.env.AGENT_BUS_NAME ?? "").trim().toLowerCase();
if (!name) {
  console.error("telegram: AGENT_BUS_NAME is not set; the agent cannot know whose secret to read");
  process.exit(1);
}

const bus = Bus.connect({ expectName: name });

/** The bus did not answer a read this call needed: the wrapper answers
 *  "the bus did not answer", never "not configured". */
class BusDidNotAnswer extends Error {
  constructor() {
    super("the bus did not answer");
    this.name = "BusDidNotAnswer";
  }
}

/** A call with no deadline of its caller's still ends. */
const defaultBudgetMs = 60_000;

/** The caller's absolute deadline, or the default budget when none was
 *  given (slack.ts deadlineOf, mirrored): Go's zero time is no deadline. */
function deadlineOf(e?: Message): number {
  const raw = e?.deadline;
  const at = typeof raw === "string" ? Date.parse(raw) : NaN;
  if (!Number.isFinite(at) || new Date(at).getUTCFullYear() <= 1) return Date.now() + defaultBudgetMs;
  return at;
}

// The record's secret, dotenv form: TELEGRAM_BOT_TOKEN and an optional
// TELEGRAM_API_URL (tests point it at a fake). Never logged, never taken
// from the process env — the process env is the runner's. Read per call,
// so a changed secret reaches the next message without a restart.
async function secrets(): Promise<Record<string, string>> {
  const secret = await bus.record(name).secret();
  return parseEnvFile("the bus secret", secret.reveal());
}

/** Every Telegram call goes through here: the secret's token and endpoint,
 *  under the pinned policy for the kind — a write is one attempt plus the
 *  429 retry, a read retries once on 5xx. */
async function thisCall(kind: "read" | "write", method: string, params: Record<string, unknown> = {}, deadline = Date.now() + defaultBudgetMs, signal?: AbortSignal) {
  const env = await secrets();
  if (!env.TELEGRAM_BOT_TOKEN) throw new Error("TELEGRAM_BOT_TOKEN is not set");
  return telegramWeb(env.TELEGRAM_BOT_TOKEN, env.TELEGRAM_API_URL, kind, method, params, deadline, signal);
}

/** The first thing the agent cannot work without, as an answer to its caller. */
async function missingToken(): Promise<{ answer: string; unconfigured: boolean } | undefined> {
  let env: Record<string, string>;
  try {
    env = await secrets();
  } catch (e) {
    const f = secretFault(e);
    return { answer: f.message, unconfigured: f.kind !== "bus" };
  }
  if (!env.TELEGRAM_BOT_TOKEN) return { answer: "TELEGRAM_BOT_TOKEN is not set", unconfigured: true };
  return undefined;
}

// The last configuration read, for the forwarder's resolution: a changed
// alias mapping reroutes subscriptions at the next message.
let lastConfig: Config | undefined;

/** The configuration as it is now. A bus failure throws (the wrapper
 *  answers it as the bus); a malformed one comes back as the reason. */
async function configuration(): Promise<Config | string> {
  let raw: unknown;
  try {
    raw = await bus.record(name).config();
  } catch (e) {
    const f = configFault(e);
    if (f.kind === "bus") throw new BusDidNotAnswer();
    return { aliases: {} };
  }
  const parsed = parseConfig(raw);
  if (typeof parsed === "object") lastConfig = parsed; // the forwarder resolves through the live mapping
  return parsed;
}

async function whoami(json: boolean, deadline: number): Promise<Result> {
  const missing = await missingToken();
  if (missing) return fail(missing.answer);
  let r;
  try {
    r = await thisCall("read", "getMe", {}, deadline);
  } catch (e) {
    if (e instanceof DeadlinePassed) throw e;
    return fail("getMe failed");
  }
  if (r.ok !== true) return fail(r.description ?? r.error ?? "getMe failed");
  const me = r.result ?? {};
  const poll = receiver.pollError();
  const privacy = privacyMode(me);
  return ok(`@${me.username} (id ${me.id})${privacy ? ` — privacy mode ${privacy}` : ""}${poll ? ` — poll: ${poll}` : ""}`, {
    username: me.username, id: me.id, ...(privacy ? { privacy_mode: privacy } : {}), ...(poll ? { poll_error: poll } : {}),
  });
}

async function post(json: boolean, call: Extract<Call, { method: "post" }>, deadline: number, message: Message): Promise<Result> {
  const cfg = await configuration();
  if (typeof cfg === "string") return fail(cfg);
  const dest = resolveDestination(call.channel, cfg);
  if (!dest.ok) return fail(dest.error);
  const missing = await missingToken();
  if (missing) return fail(missing.answer);
  const tag = await router.tag(message.from, cfg);
  const r = await thisCall("write", "sendMessage", {
    chat_id: dest.chat_id,
    text: `${call.text}\n\n#${tag}`,
    ...(call.reply_to !== undefined ? { reply_to_message_id: Number(call.reply_to) } : {}),
    ...(call.buttons ? { reply_markup: { inline_keyboard: call.buttons.map(row => row.map(b => ({ text: b.text, callback_data: b.data }))) } } : {}),
  }, deadline);
  if (r.ok !== true) return fail(r.description ?? r.error ?? "sendMessage failed");
  const mid = r.result?.message_id;
  if (mid !== undefined) await router.posted(dest.chat_id, Number(mid), { to: message.from, topic: message.topic, tag: message.tag, re: message.message_id }, call.buttons?.flat());
  return mid !== undefined
    ? ok(`${dest.named} message ${mid}`, { channel: dest.named, chat_id: dest.chat_id, message_id: mid })
    : fail("sendMessage answered no message id");
}

async function channel(json: boolean, call: Extract<Call, { method: "channel" }>, deadline: number): Promise<Result> {
  const cfg = await configuration();
  if (typeof cfg === "string") return fail(cfg);
  const dest = resolveDestination(call.channel, cfg);
  if (!dest.ok) return fail(dest.error);
  const missing = await missingToken();
  if (missing) return fail(missing.answer);
  const r = await thisCall("read", "getChat", { chat_id: dest.chat_id }, deadline);
  if (r.ok !== true) return fail(r.description ?? r.error ?? "getChat failed");
  const chat = r.result ?? {};
  const group = chat.type === "group" || chat.type === "supergroup" ? await botInGroup(receiver.botId, dest.chat_id, (method, params) => thisCall("read", method, params, deadline)) : undefined;
  return ok(`${chat.title ?? chat.username ?? dest.named} (${chat.type ?? "chat"})${group ? `\n${group.text}` : ""}`, {
    id: chat.id, title: chat.title, type: chat.type, ...(chat.description ? { description: chat.description } : {}), ...group?.fields,
  });
}

async function user(json: boolean, call: Extract<Call, { method: "user" }>, deadline: number): Promise<Result> {
  const cfg = await configuration();
  if (typeof cfg === "string") return fail(cfg);
  // A user is seen through a chat: the declared default is the window.
  const dest = resolveDestination(undefined, cfg);
  if (!dest.ok) return fail(dest.error);
  let user_id = call.who;
  if (call.who.startsWith("#") || call.who.startsWith("@")) {
    const alias = resolveDestination(call.who, cfg);
    if (!alias.ok) return fail(alias.error);
    user_id = alias.chat_id;
  }
  const missing = await missingToken();
  if (missing) return fail(missing.answer);
  const r = await thisCall("read", "getChatMember", { chat_id: dest.chat_id, user_id }, deadline);
  if (r.ok !== true) return fail(r.description ?? r.error ?? "getChatMember failed");
  const member = r.result ?? {};
  return ok(`@${member.user?.username ?? user_id} (${member.status ?? "member"})`, {
    id: member.user?.id ?? user_id,
    ...(member.user?.username ? { username: member.user.username } : {}),
    ...(member.user?.first_name ? { first_name: member.user.first_name } : {}),
    status: member.status ?? "member",
  });
}

async function react(json: boolean, call: Extract<Call, { method: "react" }>, deadline: number): Promise<Result> {
  const cfg = await configuration();
  if (typeof cfg === "string") return fail(cfg);
  const dest = resolveDestination(call.channel, cfg);
  if (!dest.ok) return fail(dest.error);
  const missing = await missingToken();
  if (missing) return fail(missing.answer);
  const r = await thisCall("write", "setMessageReaction", {
    chat_id: dest.chat_id,
    message_id: Number(call.id),
    reaction: [{ type: "emoji", emoji: call.emoji }],
  }, deadline);
  if (r.ok !== true) return fail(r.description ?? r.error ?? "setMessageReaction failed");
  return ok(`reacted ${call.emoji} on message ${call.id}`);
}

async function edit(json: boolean, call: Extract<Call, { method: "edit" }>, deadline: number): Promise<Result> {
  const cfg = await configuration();
  if (typeof cfg === "string") return fail(cfg);
  const dest = resolveDestination(call.channel, cfg);
  if (!dest.ok) return fail(dest.error);
  const missing = await missingToken();
  if (missing) return fail(missing.answer);
  const r = await thisCall("write", "editMessageText", {
    chat_id: dest.chat_id,
    message_id: Number(call.id),
    text: call.text,
  }, deadline);
  if (r.ok !== true) return fail(r.description ?? r.error ?? "editMessageText failed");
  const mid = r.result?.message_id ?? Number(call.id);
  return ok(`message ${mid} edited`, { message_id: mid, text: call.text });
}

async function del(json: boolean, call: Extract<Call, { method: "delete" }>, deadline: number): Promise<Result> {
  const cfg = await configuration();
  if (typeof cfg === "string") return fail(cfg);
  const dest = resolveDestination(call.channel, cfg);
  if (!dest.ok) return fail(dest.error);
  const missing = await missingToken();
  if (missing) return fail(missing.answer);
  const r = await thisCall("write", "deleteMessage", { chat_id: dest.chat_id, message_id: Number(call.id) }, deadline);
  if (r.ok !== true) return fail(r.description ?? r.error ?? "deleteMessage failed");
  return ok(`message ${call.id} deleted`, { message_id: Number(call.id) });
}

// What the bot has seen, flushed to its own KV after each received batch
// (README § receiving). The seen store lives beside the agent; `read`,
// `channels` and `users` answer from it.
const seen = new Seen();

/** The agent's own KV, for the offset and the seen state. */
async function kvSet(key: string, value: unknown): Promise<void> {
  await bus.record(name).kv.set("string", key, typeof value === "string" ? value : JSON.stringify(value), { mode: "set" });
}

async function kvGet(key: string): Promise<string | undefined> {
  // An absent key is undefined, not an error: the offset and the seen
  // state start empty (tg5 review P2-2a).
  let v: string | Uint8Array | undefined;
  try {
    v = (await bus.record(name).kv.get("string", key)).value;
  } catch (e) {
    if ((e as any)?.name === "KVNotFound" || (e as any)?.status === 404) return undefined;
    throw e;
  }
  return typeof v === "string" ? v : v === undefined ? undefined : new TextDecoder().decode(v);
}

// The forwarder: every stored message goes to the matching subscriptions
// (TG.6) — the subscription's channel resolves through the live mapping
// and the message is sent to the target with topic telegram, tag the chat
// id (README § receiving).
const subscriptions = new ChatSubscriptions(new ChatPort(bus, name), {
  resolve: async channel => {
    const dest = resolveDestination(channel, lastConfig ?? { aliases: {} });
    return dest.ok ? dest.chat_id : undefined;
  },
  warning: (code, id) => console.error(`telegram: subscription ${id ?? "store"}: ${code}`),
});
const forwarder = new Forwarder({ subscriptions, refreshConfig: async () => { await configuration(); } });

async function read(json: boolean, call: Extract<Call, { method: "read" }>, deadline: number): Promise<Result> {
  const cfg = await configuration();
  if (typeof cfg === "string") return fail(cfg);
  const dest = resolveDestination(call.channel, cfg);
  if (!dest.ok) return fail(dest.error);
  const messages = seen.read(dest.chat_id, call.limit);
  const lines = messages.map(m => `${m.message_id} ${m.from ?? "?"}: ${m.text ?? ""}`);
  return ok(lines.length > 0 ? lines.join("\n") : `no messages from ${dest.named} yet`, { channel: dest.named, count: lines.length });
}

async function channels(json: boolean, call: Extract<Call, { method: "channels" }>): Promise<Result> {
  const cfg = await configuration();
  if (typeof cfg === "string") return fail(cfg);
  const list = seen.chatList();
  const f = call.filter?.toLowerCase();
  const hit = f ? list.filter(c => (c.title ?? "").toLowerCase().includes(f) || c.id.includes(f)) : list;
  const aliasEntries = Object.entries(cfg.aliases);
  const aliasHit = f ? aliasEntries.filter(([k, id]) => k.toLowerCase().includes(f) || id.includes(f)) : aliasEntries;
  const lines = hit.map(c => `${c.id} ${c.title ?? ""} (${c.type})`.trim());
  const aliasLines = aliasHit.map(([k, id]) => `${k} → ${id}`);
  const all = [...aliasLines, ...lines];
  return ok(all.length > 0 ? all.join("\n") : "no chats seen yet", { count: hit.length });
}

async function users(json: boolean, call: Extract<Call, { method: "users" }>): Promise<Result> {
  const list = seen.userList();
  const f = call.filter?.toLowerCase();
  const hit = f ? list.filter(u => (u.username ?? "").toLowerCase().includes(f) || (u.first_name ?? "").toLowerCase().includes(f)) : list;
  const lines = hit.map(u => `${u.id} ${u.username ? "@" + u.username : u.first_name ?? ""}`.trim());
  return ok(lines.length > 0 ? lines.join("\n") : "no senders seen yet", { count: hit.length });
}

async function handle(e: Message): Promise<string | null> {
  const answer = dispatchAsk(e.ask, manifest.asks, ask => describe(mayChangeSubscriptions(e, name), ask), imageAsk);
  if (answer !== undefined) return answer;
  return _handle(e);
}

async function _handle(e: Message): Promise<string | null> {
  const json = e.body.trim().startsWith("{");
  const call = parseCall(e.body);
  if (call.method === "help") {
    const help = describe(mayChangeSubscriptions(e, name));
    if (json && !isHelpCall(e.body)) return JSON.stringify({ ok: false, error: call.why ?? "not a call this agent knows", help });
    return json ? describe(mayChangeSubscriptions(e, name), "help", true) : help;
  }
  const deadline = deadlineOf(e);
  try {
    let r: Result;
    switch (call.method) {
      case "refused": {
        if (!mayChangeSubscriptions(e, name)) return render(json, fail("refused requires owner or maintainer"));
        const senders = router.refused();
        r = ok(senders.length ? senders.map(s => JSON.stringify(s)).join("\n") : "no refused senders", { senders });
        break;
      }
      case "whoami": {
        const missing = await missingToken();
        if (missing) return render(json, fail(missing.answer));
        r = await whoami(json, deadline);
        break;
      }
      case "post":
        r = await post(json, call, deadline, e);
        break;
      case "channel":
        r = await channel(json, call, deadline);
        break;
      case "user":
        r = await user(json, call, deadline);
        break;
      case "react":
        r = await react(json, call, deadline);
        break;
      case "edit":
        r = await edit(json, call, deadline);
        break;
      case "delete":
        r = await del(json, call, deadline);
        break;
      case "read":
        r = await read(json, call, deadline);
        break;
      case "channels":
        r = await channels(json, call, deadline);
        break;
      case "users":
        r = await users(json, call, deadline);
        break;
      case "sub.add": {
        const row = await subscriptions.add(e, call.channel, call.target, call.filter);
        r = ok(JSON.stringify({ id: row.id }), { id: row.id });
        break;
      }
      case "sub.delete":
        await subscriptions.delete(e, call.id);
        r = ok("deleted", { id: call.id });
        break;
      case "sub.list":
        r = subscriptionList(await subscriptions.list(e));
        break;
      default:
        return fail("not a call this agent knows");
    }
    return render(json, r);
  } catch (err) {
    // Nothing escapes as a stack or a URL: a bus failure is answered as the
    // bus, and any other unexpected throw is the method failing.
    if (err instanceof SubscriptionError) return render(json, fail(err.code));
    if (err instanceof BusDidNotAnswer) return render(json, fail("the bus did not answer"));
    if (err instanceof DeadlinePassed) return render(json, fail("the caller's deadline passed"));
    return render(json, fail(`${call.method} failed`));
  }
}

function isHelpCall(body: string): boolean {
  try {
    return JSON.parse(body)?.method === "help";
  } catch {
    return false;
  }
}

await bus.register({ name, kind: "agent", descr: manifest.description }, { createOnly: false });
// Not configured at start: say why on stderr and exit 78 (EX_CONFIG),
// which the runner reads as "unconfigured" and does not restart until a
// reload (slack.ts, Plans/R1.0-Release/TODO.md M.13). The bus failing is
// NOT unconfigured: exit 1 and let the runner restart with backoff
// (tg1-review P2-1/P2-2). A secret or configuration that changes while it
// runs is still answered per call.
{
  const why = await missingToken();
  if (why) {
    console.error(`telegram: ${why.answer}`);
    process.exit(why.unconfigured ? 78 : 1);
  }
  let cfg: Config | string;
  try {
    cfg = await configuration();
  } catch (e) {
    console.error(`telegram: ${e instanceof Error ? e.message : "the bus did not answer"}`);
    process.exit(1);
  }
  // A malformed configuration is refused at start, not at the first call
  // that needs it (telegram-build, 2026-10-18): the refusal names the bad
  // key. No configuration is none, and none runs.
  if (typeof cfg === "string") {
    console.error(`telegram: ${cfg}`);
    process.exit(78);
  }
}
const stop = new AbortController();
process.on("SIGINT", () => stop.abort());
process.on("SIGTERM", () => stop.abort());

// Receiving: getUpdates long polling beside the serve loop, the offset and
// the seen state in the agent's own KV (README § receiving). The secret is
// read fresh per poll, exactly as the methods read theirs. The bot's own
// id, learned from the first getMe, keeps the bot's own posts out of the
// forwarding; until it is known, Telegram does not echo the bot's own
// posts by default. The receiver polls and forwards in its own background
// loop: a long poll or a failing endpoint must not delay the answers.
// The offset is loaded before serving: a KV that cannot answer it is a
// bus failure — exit 1, never 78, and let the runner restart (tg5 review
// P2-2a).
const receiver = new Receiver(seen, async (kind, method, params) => {
  const env = await secrets();
  if (!env.TELEGRAM_BOT_TOKEN) throw new Error("TELEGRAM_BOT_TOKEN is not set");
  return telegramWeb(env.TELEGRAM_BOT_TOKEN, env.TELEGRAM_API_URL, kind, method, params, undefined, stop.signal);
}, kvGet, kvSet, (line) => console.error(`telegram: ${line}`));
stop.signal.addEventListener("abort", () => receiver.stop(), { once: true });
const router = new Router({
  self: name,
  get: () => kvGet("reply_routes"), set: state => kvSet("reply_routes", state),
  config: async () => { const cfg = await configuration(); if (typeof cfg === "string") throw Error(cfg); return cfg; },
  send: async (route, body, reply_to) => {
    const answer = await bus.request("POST", "/send", { ...route, body, reply_to });
    return answer.message_id;
  },
  tell: async (chat, message, text) => {
    const r = await thisCall("write", "sendMessage", { chat_id: chat, text, reply_to_message_id: message });
    if (!r.ok || !Number.isSafeInteger(r.result?.message_id)) throw Error("routing notice failed");
    return r.result.message_id;
  },
  fallback: (m, chat, title) => forwarder.message(m, chat, title),
  log: line => console.error(`telegram: ${line}`),
  refusedAnswer, refusedNotice,
});
receiver.onMessage = (m, chat, title) => router.incoming(m, chat, title);
receiver.onPress = q => handlePress(q, {
  route: (p, chat, title) => router.press(p, chat, title),
  call: (method, params) => thisCall("write", method, params),
  log: line => console.error(`telegram: ${line}`),
});
await subscriptions.ready();
try {
  await router.load();
  await receiver.load();
} catch (e) {
  console.error(`telegram: ${e instanceof Error ? e.message : "the offset could not be read"}`);
  process.exit(1);
}
// The bot id is asked for again, at a capped backoff, until getMe names it; the agent serves meanwhile.
void learnBotId(signal => thisCall("read", "getMe", {}, Date.now() + defaultBudgetMs, signal), id => { receiver.botId = id; }, { signal: stop.signal, log: line => console.error(`telegram: ${line}`) });
receiver.start();
await bus.serve(handle, { signal: stop.signal, drainTimeout: 5000, matchesReply: message => router.matchesReply(message), onReply: message => router.answer(message) });
forwarder.stop();
receiver.stop();

await bus.close();
