#!/usr/bin/env bun
// The Nextcloud Talk agent (docs/agents/nc-talk.md): one process that serves itself over the bus and puts
// one Nextcloud account's conversations behind #nc-talk/<instance>@<realm>.
//
// The Secret and the Configuration are read for each call, so a change reaches the next one without a
// restart, and a call never mixes two of them. Each call has one deadline, its caller's. Every method
// answers a result, and one boundary turns it into text or JSON: nothing of the login, of an address or
// of a stack leaves the agent.
import { createHash } from "node:crypto";
import { Bus, type Message } from "../../clients/typescript/src/index.js";
import { loopbackDirect } from "../shared/loopback.ts";
import { parseEnvFile } from "../shared/envfile.js";
import { dispatchAsk } from "../shared/metadata.ts";
import { ChatPort, ChatSubscriptions, KINDS, staff, subscriptionList } from "../shared/subscription-port.ts";
import { own } from "../shared/own.ts";
import { SubscriptionError } from "../shared/subscriptions.ts";
import manifest from "./agent.json";
import { defaultPolls, namedIn, noConfiguration, parseConfig, resolvePlace, secretFault, type Config } from "./config.ts";
import { tell, type TalkEvent } from "./events.ts";
import { describe } from "./help.ts";
import { indented, oneLine, personId, plainName, readMessage, type TalkMessage } from "./message.ts";
import { parseCall, type Call } from "./parse.ts";
import { CannotRead, pageEntry, readable, Receiver, type Me, type Room } from "./receive.ts";
import { fail, ok, render, type Result } from "./render.ts";
import { TalkRouter } from "./routing.ts";
import { capabilitiesPath, chatPath, DeadlinePassed, LoginRefused, mePath, messagePath, NoAnswer, noTalk, reactionPath, roomPath, sameLogin, signedIn, Talk, whyNoList, whyNot, type Answer, type Login, type Request } from "./talkapi.ts";

loopbackDirect(); // a Nextcloud on the runner's own host is asked directly, whatever proxy the environment names
const log = (line: string): void => console.error(`nc-talk: ${line}`);
const name = (process.env.AGENT_BUS_NAME ?? "").trim().toLowerCase();
if (!name) {
  log("AGENT_BUS_NAME is not set; the agent cannot know whose secret to read");
  process.exit(1);
}
const bus = Bus.connect({ expectName: name });
const stop = new AbortController();
const talk: Talk = new Talk(stop.signal, () => receiver.save());

/** What the agent needs is not there: `unconfigured` when a person has to set it, else the bus failed. */
class NotReady extends Error {
  constructor(message: string, readonly unconfigured: boolean) { super(message); this.name = "NotReady"; }
}

// The last Configuration read, for what cannot wait for one: a subscription's alias and the poll limit.
let lastConfig: Config | undefined;
async function configuration(): Promise<Config> {
  let raw: unknown = null;
  try { raw = await bus.record(name).config(); }
  catch (e) { if (!noConfiguration(e)) throw new NotReady("the bus did not answer", false); }
  const parsed = parseConfig(raw);
  if (typeof parsed === "string") throw new NotReady(parsed, true);
  return (lastConfig = parsed);
}

let known: Login | undefined, reading: Promise<unknown> = Promise.resolve();
/** Where to ask and as whom. The same login stays the same object, because what the server said of it is kept
 *  with that object (./talkapi.ts Talk). So it is read one call after another: of two readings at once, the
 *  later to end could bring the old login back, and its tries would begin again. */
function login(config?: Config): Promise<Login> {
  const mine = reading.then(() => readLogin(config));
  reading = mine.catch(() => {});
  return mine;
}
/** Never from the process environment: that is the runner's. */
async function readLogin(config?: Config): Promise<Login> {
  let env: Record<string, string>, bytes: Uint8Array;
  try { env = parseEnvFile("the bus secret", bytes = (await bus.record(name).secret()).reveal()); }
  catch (e) { const f = secretFault(e); throw new NotReady(f.message, f.kind !== "bus"); }
  const user = env.TALK_USER, password = env.TALK_APP_PASSWORD;
  if (!user || !password) throw new NotReady(`${user ? "TALK_APP_PASSWORD" : "TALK_USER"} is not set in the Secret`, true);
  const { server } = config ?? await configuration();
  if (!server) throw new NotReady("server is not set in the Configuration", true);
  // The sum that the record shows as secret_sha.
  const now = { server, user, password, secret_sha: createHash("sha256").update(bytes).digest("hex") };
  return known && sameLogin(known, now) ? known : (known = now);
}

// Who the account is, as the server says; asked again after any change of the login or the address.
let session: { login: Login; me: Me } | undefined;
async function me(): Promise<Me> {
  const current = await login();
  if (session?.login === current) return session.me;
  const a = await talk.call(current, { method: "GET", path: mePath }, Date.now() + 30_000, stop.signal);
  if (!signedIn(a)) throw Error(whyNot(a, "that server"));
  session = { login: current, me: { server: current.server, user: a.data.id } };
  return session.me;
}

const kv = () => bus.record(name).kv;
async function stored(key: string): Promise<string | undefined> {
  try {
    const { value } = await kv().get("string", key);
    return typeof value === "string" ? value : value === undefined ? undefined : new TextDecoder().decode(value as Uint8Array);
  } catch (e) {
    if ((e as { status?: number })?.status === 404) return undefined;
    throw e;
  }
}
const store = async (key: string, value: string): Promise<void> => { await kv().set("string", key, value, { mode: "set" }); };

const subscriptions = new ChatSubscriptions(new ChatPort(bus, name), {
  selectors: { kinds: KINDS },
  tag: token => `#${token}`,
  resolve: async channel => { const place = resolvePlace(channel, lastConfig ?? await configuration()); return place.ok ? place.token : undefined; },
  warning: (code, id) => log(`warning: subscription ${id ?? "store"}: ${code}`),
});
async function forward(m: TalkMessage, room: Room): Promise<boolean> {
  const body = JSON.stringify({
    chat: `#${room.token}`, ...(room.title ? { chat_name: room.title } : {}), user: m.person, ...(m.name ? { user_name: m.name } : {}),
    text: m.text, message_id: Number(m.id), ...(m.reply_to ? { reply_to: Number(m.reply_to) } : {}),
  });
  return (await subscriptions.deliver(room.token, m.person, m.text, body, "nc-talk")).matched > 0;
}
/** What was done there besides writing is for subscriptions alone: it is no Reply, and nobody gets an answer to it. */
async function happened(e: TalkEvent, room: Room): Promise<void> {
  const { aliases, chats } = await configuration();
  if (own(chats, room.token)?.handler === "drop") return;
  const where = Object.keys(aliases).find(alias => aliases[alias] === room.token) ?? `#${room.token}`;
  await tell(e, where, (line, seen) => subscriptions.deliver(room.token, e.person, seen, line, "nc-talk", { kind: e.kind }));
}

/** Post once; the id of the new message, or why there is none. */
async function say(who: Login, token: string, where: string, text: string, reply_to: string | undefined, deadline: number): Promise<{ id: string } | { error: string; noReply?: boolean }> {
  let a;
  try { a = await talk.call(who, { method: "POST", path: chatPath(token), params: { message: text, ...(reply_to ? { replyTo: reply_to } : {}) } }, deadline); }
  catch (e) { if (e instanceof NoAnswer) return { error: `${e.message}; ${e.reached ? "the message may have been posted, check with read" : "nothing was posted"}` }; throw e; }
  if (a.status === 201 && Number.isSafeInteger(a.data?.id)) return { id: String(a.data.id) };
  if (a.status === 400 && a.data?.error === "reply-to") return { error: `message ${reply_to} in ${where} is gone or takes no reply`, noReply: true };
  return { error: whyNot(a, where) };
}

// The server shows a post to people before it answers the agent, so a quick Reply can be read before the
// post is on record. A Reply therefore waits for the posts under way when it is read.
const posting = new Set<Promise<void>>();
function recorded<T>(work: Promise<T>): Promise<T> {
  const done: Promise<void> = work.then(() => {
    // Answers are expected there now, so the conversation is polled at once.
    if (router.active().some(token => !receiver.expects(token))) receiver.refresh();
  }, () => {}).finally(() => posting.delete(done));
  posting.add(done);
  return work;
}

async function post(call: Extract<Call, { method: "post" }>, deadline: number, e: Message): Promise<Result> {
  const cfg = await configuration(), place = resolvePlace(call.channel, cfg);
  if (!place.ok) return fail(place.error);
  const who = await login(cfg), why = await absent(who, place, deadline);
  if (why) return fail(why);
  const tag = await router.tag(e.from, cfg);
  const posted = await say(who, place.token, place.named, `${call.text}\n\n#${tag}`, call.reply_to, deadline);
  if ("error" in posted) return fail(posted.error);
  await router.posted(place.token, posted.id, { to: e.from, topic: e.topic, tag: e.tag, re: e.message_id });
  return ok(`${place.named} message ${posted.id}`, { channel: place.named, token: `#${place.token}`, message_id: Number(posted.id) });
}

/** React to a message, or change or delete one. Those two are for the session that posted it alone, and only the
 *  agent knows which that is: for the server every post is the account's, and a moderator may change everybody's. */
async function act(call: Extract<Call, { method: "react" | "edit" | "delete" }>, deadline: number, e: Message): Promise<Result> {
  const cfg = await configuration(), place = resolvePlace(call.channel, cfg);
  if (!place.ok) return fail(place.error);
  const { token, named } = place, message = `message ${call.id} in ${named}`;
  // Refused before the server is asked for anything.
  if (call.method !== "react" && !router.postedBy(e.from, token, call.id))
    return fail(`${message} is not on record as your post; a session can edit or delete only what it posted itself, for at most seven days`);
  const who = await login(cfg), why = await absent(who, place, deadline);
  if (why) return fail(why);
  const request: Request = call.method === "react" ? { method: "POST", path: reactionPath(token, call.id), params: { reaction: call.emoji } }
    : call.method === "edit" ? { method: "PUT", path: messagePath(token, call.id), params: { message: `${call.text}\n\n#${await router.tag(e.from, cfg)}` } }
    : { method: "DELETE", path: messagePath(token, call.id) };
  let a: Answer;
  try { a = await talk.call(who, request, deadline); }
  catch (error) { if (error instanceof NoAnswer) return fail(`${error.message}; ${error.reached ? "it may have been done all the same, and asking again does no harm" : "nothing was changed"}`); throw error; }
  // 200, 201 for a new reaction, and 202 where the server also tells a bot or another service of it.
  if (a.status < 200 || a.status > 299 || a.data === undefined) return fail(undone(call.method, a, message, named));
  return ok(call.method === "react" ? `reacted ${call.emoji} to ${message}` : `${message} ${call.method}${call.method === "edit" ? "ed" : "d"}`, { channel: named, token: `#${token}`, message_id: Number(call.id) });
}
/** Why the server did not do it, where that is about this very message; ./talkapi.ts whyNot knows the rest. */
function undone(method: "react" | "edit" | "delete", a: Answer, message: string, where: string): string {
  if (a.status === 404) return `there is no ${message} for the account (404)`;
  // The server does not say which of the two it was.
  if (a.status === 400 && method === "react") return `the server took no such reaction to ${message}: give one emoji, such as 👍, and a message that is not deleted`;
  if (a.status === 400 && (method === "delete" || a.data?.error === "age")) return `${message} is older than ${method === "edit" ? 24 : 6} hours; the server's Talk does not ${method} it any more`;
  // Before Talk 19 there is nothing at that address for an edit, so the answer is not Talk's.
  if (a.status === 405) return method === "edit" && a.data === undefined ? "the server cannot edit messages; that needs Talk 19 or later" : `${message} is deleted already, or is no ordinary message`;
  return whyNot(a, where);
}

async function read(call: Extract<Call, { method: "read" }>, deadline: number): Promise<Result> {
  const cfg = await configuration(), place = resolvePlace(call.channel, cfg);
  if (!place.ok) return fail(place.error);
  const who = await login(cfg), why = await absent(who, place, deadline), found: TalkMessage[] = [], page = 100, pages = 5;
  if (why) return fail(why);
  // The server counts its own notices (joined, reacted, …) and hidden messages too, so more pages may be
  // needed, and a short one is not the last.
  let ended = false; // the server has no older entries
  for (let n = 0, before = "0"; n < pages && found.length < call.limit; n++) {
    const a = await talk.call(who, { method: "GET", path: chatPath(place.token), params: { lookIntoFuture: 0, limit: page, lastKnownMessageId: before, includeLastKnown: 0, setReadMarker: 0, noStatusUpdate: 1 } }, deadline);
    if (a.status === 304) { ended = true; break; }
    if (a.status !== 200 || !Array.isArray(a.data)) return fail(whyNot(a, place.named));
    for (const raw of a.data) { const m = readMessage(raw, ""); if (m && found.length < call.limit) found.push(m); }
    if (a.given === undefined || a.given === before) { ended = true; break; }
    before = a.given;
  }
  found.reverse();
  const by = (m: TalkMessage) => { const shown = plainName(m.name); return shown && shown !== m.person ? `${m.person} (${shown})` : m.person; };
  return ok(found.map(m => `${m.id} ${by(m)}: ${indented(m.text)}`).join("\n") || `no messages in ${place.named}${ended ? "" : ` among its last ${pages * page} entries`}`, {
    channel: place.named, token: `#${place.token}`, count: found.length,
    messages: found.map(m => ({ message_id: Number(m.id), user: m.person, user_name: m.name, date: m.date, text: m.text, ...(m.reply_to ? { reply_to: Number(m.reply_to) } : {}) })),
  });
}

type Row = { token: string; type: number; displayName: string };
/** Every conversation with other people the account is in, or why the list is not to be had. */
async function rooms(who: Login, deadline: number): Promise<Row[] | string> {
  const a = await talk.call(who, { method: "GET", path: roomPath, params: { noStatusUpdate: 1, includeLastMessage: 0 } }, deadline);
  return a.status === 200 && Array.isArray(a.data) ? (a.data as Row[]).filter(r => typeof r?.token === "string" && readable(r)) : whyNoList(a);
}

/** Why the agent has no part in that conversation, or undefined. One that lives on another server is as
 *  good as none (./receive.ts readable). */
async function absent(who: Login, place: { token: string; named: string }, deadline: number): Promise<string | undefined> {
  if (receiver.knows(place.token)) return undefined;
  const rows = await rooms(who, deadline);
  if (typeof rows === "string") return rows;
  return rows.some(r => r.token === place.token) ? undefined : `the account is not in ${place.named}; add it to the conversation first`;
}

const kinds: Record<number, string> = { 1: "one-to-one", 2: "group", 3: "public", 5: "former one-to-one" };
async function channels(call: Extract<Call, { method: "channels" }>, deadline: number): Promise<Result> {
  const cfg = await configuration(), who = await login(cfg);
  const rows = await rooms(who, deadline);
  if (typeof rows === "string") return fail(rows);
  const f = call.filter?.toLowerCase();
  const list = rows
    .map(r => ({ token: `#${r.token}`, name: oneLine(r.displayName), type: kinds[r.type] ?? "other", aliases: Object.keys(cfg.aliases).filter(k => cfg.aliases[k] === r.token) }))
    .filter(r => !f || [r.name, r.token, ...r.aliases].some(s => s.toLowerCase().includes(f)));
  // Strangers choose names, so a name is quoted: one like "#team" is not taken for an alias.
  return ok(list.map(r => `${r.token}${r.aliases.map(k => ` ${k}`).join("")} ${JSON.stringify(r.name)} (${r.type})`).join("\n") || (f ? "no such conversation" : "the account is in no conversation"), { count: list.length, channels: list });
}

const roles: Record<number, string> = { 1: "owner", 2: "moderator", 3: "user", 4: "guest", 5: "user by link", 6: "guest moderator" };
async function users(call: Extract<Call, { method: "users" }>, deadline: number): Promise<Result> {
  const cfg = await configuration(), place = resolvePlace(call.channel, cfg);
  if (!place.ok) return fail(place.error);
  const who = await login(cfg), why = await absent(who, place, deadline);
  if (why) return fail(why);
  const a = await talk.call(who, { method: "GET", path: `${roomPath}/${place.token}/participants` }, deadline);
  if (a.status !== 200 || !Array.isArray(a.data)) return fail(whyNot(a, place.named));
  const f = call.filter?.toLowerCase();
  const list = (a.data as { actorType: string; actorId: string; displayName: string; participantType: number }[])
    .map(p => ({ id: personId(p?.actorType, p?.actorId), name: oneLine(p?.displayName), role: roles[p?.participantType] ?? "unknown" }))
    .filter(p => !f || p.id.toLowerCase().includes(f) || p.name.toLowerCase().includes(f));
  return ok(list.map(p => `${p.id} ${JSON.stringify(p.name)} (${p.role})`).join("\n") || (f ? "no such participant" : `nobody in ${place.named}`), { channel: place.named, count: list.length, users: list });
}

async function whoami(deadline: number): Promise<Result> {
  const who = await login();
  const a = await talk.call(who, { method: "GET", path: mePath }, deadline);
  if (!signedIn(a)) return fail(whyNot(a, "that server"));
  const b = await talk.call(who, { method: "GET", path: capabilitiesPath }, deadline);
  if (b.status !== 200 || !b.data) return fail(whyNot(b, "that server"));
  const version = (v: unknown) => (typeof v === "string" && /^[\w.+ -]{1,40}$/.test(v) ? v : "unknown");
  const spreed = b.data.capabilities?.spreed;
  if (!spreed) return fail(noTalk);
  const nextcloud = version(b.data.version?.string), talkVersion = version(spreed.version), trouble = receiver.trouble();
  return ok(`${a.data.id} (${oneLine(a.data.displayname)}) on ${who.server}: Nextcloud ${nextcloud}, Talk ${talkVersion}${trouble ? `; nothing arrives now: ${trouble}` : ""}`, {
    user: a.data.id, name: oneLine(a.data.displayname), server: who.server, nextcloud, talk: talkVersion, ...(trouble ? { trouble } : {}),
  });
}

async function subscribe(call: Extract<Call, { method: "sub.add" }>, deadline: number, e: Message): Promise<Result> {
  const cfg = await configuration(), place = resolvePlace(call.channel, cfg);
  if (!place.ok) return fail(place.error);
  // A subscription to a conversation the account is not in would stay silent for ever.
  const why = await absent(await login(cfg), place, deadline);
  if (why) return fail(why);
  const add = () => subscriptions.add(e, call.channel, call.target, call.filter, undefined, undefined, undefined, call.kinds);
  // The list shows no edit, reaction or the like, so some may be unread there from before this subscription.
  const row = await (call.kinds?.some(kind => kind !== "messages") ? receiver.atEnd(place.token, deadline, add) : add());
  receiver.refresh();
  return ok(JSON.stringify({ id: row.id }), { id: row.id });
}

/** A call without a deadline of its caller's still ends. */
function deadlineOf(e: Message): number {
  const at = typeof e.deadline === "string" ? Date.parse(e.deadline) : NaN;
  // Go's zero time is no deadline.
  return Number.isFinite(at) && new Date(at).getUTCFullYear() > 1 ? at : Date.now() + 60_000;
}

async function handle(e: Message): Promise<string | null> {
  const answer = dispatchAsk(e.ask, manifest.asks, ask => describe(staff(e, name), ask), { status: () => receiver.status() });
  if (answer !== undefined) return answer;
  const json = e.body.trim().startsWith("{"), call = parseCall(e.body);
  if (call.method === "help") {
    const help = describe(staff(e, name));
    if (json) return call.why === undefined && asksForHelp(e.body) ? describe(staff(e, name), "help", true) : JSON.stringify({ ok: false, error: call.why ?? "not a call this agent knows", help });
    return call.why === undefined ? help : `error: ${call.why}\n\n${help}`;
  }
  try { return render(json, await run(call, deadlineOf(e), e)); }
  catch (error) {
    if (error instanceof SubscriptionError) return render(json, fail(error.code));
    if (error instanceof NotReady || error instanceof DeadlinePassed || error instanceof LoginRefused || error instanceof NoAnswer || error instanceof CannotRead) return render(json, fail(error.message));
    // Not a refusal that says what to do: the journal gets the reason, the caller only that it failed.
    log(`warning: ${call.method} failed: ${oneLine(error instanceof Error ? error.message : "unknown", 200)}`);
    return render(json, fail(`${call.method} failed`));
  }
}

function asksForHelp(body: string): boolean {
  try { return JSON.parse(body)?.method === "help"; } catch { return false; }
}

async function run(call: Exclude<Call, { method: "help" }>, deadline: number, e: Message): Promise<Result> {
  switch (call.method) {
    case "post": return recorded(post(call, deadline, e));
    case "read": return read(call, deadline);
    case "channels": return channels(call, deadline);
    case "users": return users(call, deadline);
    case "react": case "edit": case "delete": return act(call, deadline, e);
    case "whoami": return whoami(deadline);
    case "refused": {
      if (!staff(e, name)) return fail("refused requires owner or maintainer");
      const senders = router.refused().map(s => ({ ...s, chat: `#${s.chat}` }));
      return ok(senders.map(s => JSON.stringify(s)).join("\n") || "no refused senders", { senders });
    }
    case "sub.add": return subscribe(call, deadline, e);
    case "sub.list": return subscriptionList(await subscriptions.list(e));
    case "sub.delete": {
      await subscriptions.delete(e, call.id);
      receiver.refresh();
      return ok("deleted", { id: call.id });
    }
  }
}

// The conversations that the Configuration names and the account is not in, each said once: most likely it is mistyped.
let absentThere = new Set<string>();
function sayAbsent(config: Config): void {
  const named = [...namedIn(config)].filter(([token]) => !receiver.knows(token));
  for (const [token, as] of named) if (!absentThere.has(token)) log(`warning: the account is not in ${as}, which the Configuration names`);
  absentThere = new Set(named.map(([token]) => token));
}
/** The conversations in use. The receiver asks after it has read the list. */
async function inUse(): Promise<string[]> {
  const config = await configuration();
  sayAbsent(config);
  return [...router.active(), ...(await subscriptions.channels()).keys(), ...Object.entries(config.chats ?? {}).filter(([, c]) => c.route !== undefined).map(([token]) => token)];
}

const router = new TalkRouter({
  self: name, config: configuration, log, forward,
  get: () => stored("reply_routes"), set: state => store("reply_routes", JSON.stringify(state)),
  send: async (route, body, reply_to) => (await bus.request("POST", "/send", { ...route, body, reply_to })).message_id,
  tell: async (chat, message, text) => {
    const who = await login(), deadline = Date.now() + 60_000;
    let posted = await say(who, chat, `#${chat}`, text, message, deadline);
    // The message was deleted meanwhile: the answer is still worth posting.
    if ("error" in posted && posted.noReply) posted = await say(who, chat, `#${chat}`, text, undefined, deadline);
    if ("error" in posted) throw Error(posted.error);
    return posted.id;
  },
});
const receiver = new Receiver({
  me, log, entry: pageEntry(bus, name), signal: stop.signal,
  call: (r, until = Date.now() + 90_000) => talk.call(session!.login, r, until, stop.signal),
  handle: async (m, room) => { if (m.reply_to) await Promise.all(posting); await router.event(m, room); },
  happened,
  needed: inUse,
  maxPolls: () => lastConfig?.max_polls ?? defaultPolls,
  load: () => stored("offset"), save: value => store("offset", value), login: talk,
});

await bus.register({ name, kind: "agent", descr: manifest.description }, { createOnly: false });
try {
  await login();
  await subscriptions.ready();
  await router.load();
  await receiver.load();
} catch (e) {
  log(e instanceof Error ? e.message : "the start failed");
  // 78 says "not configured" and the runner waits for a reload; anything else is tried again.
  process.exit(e instanceof NotReady && e.unconfigured ? 78 : 1);
}
process.on("SIGINT", () => stop.abort());
process.on("SIGTERM", () => stop.abort());
// The first request asks who the account is; until that is known nothing is read, so the agent never
// takes its own posts for somebody else's. Calls are answered meanwhile.
const receiving = receiver.run();
await bus.serve(handle, { signal: stop.signal, drainTimeout: 5000, matchesReply: message => router.matchesReply(message), onReply: message => recorded(router.answer(message)) });
stop.abort();
subscriptions.close();
await Promise.race([receiving, Bun.sleep(3000)]);
await bus.close();
process.exit(0);
