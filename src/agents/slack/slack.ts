#!/usr/bin/env bun
import { dispatchAsk } from "../shared/metadata.ts";
import manifest from "./agent.json";
import { SubscriptionError } from "../shared/subscriptions.ts";
// The Slack agent (Plans/R1.2/done/slack/README.md#slack-agent): one process that
// serves itself over the bus, reads its tokens from the record's bus secret,
// and puts a Slack workspace behind #slack@<realm>.
//
// Each call runs in one context: one snapshot of the bus secret, so a call
// never mixes two workspaces, and one absolute deadline, the caller's, which
// every Slack request and retry stays inside. Every method answers a result;
// the one output boundary renders it as text or, for a JSON call, as Slack's
// own `{"ok": …}` shape (README § JSON answers), and scrubs the agent's
// credentials from whatever leaves.
import { createHash } from "node:crypto";
import { hostname } from "node:os";
import { Bus, type Message } from "../../clients/typescript/src/index.js";
import { slackSecret } from "./secrets.js";
import { DeadlinePassed, endpoint, httpStatusOf, scrub, slackWeb } from "./slackapi.js";
import { parseCall, type Call } from "./parse.js";
import { BusError, KVNotFound } from "../../clients/typescript/src/index.js";
import { ChatPort, ChatSubscriptions, staff as mayChangeSubscriptions, subscriptionList } from "../shared/subscription-port.ts";
import { Forwarder, Posted, identityGiveMs, identityRetry, type Identity, type IdentityFailure } from "./forward.js";
import { SocketMode } from "./socket.js";
import { Catchup } from "./catchup.ts";
import { CATCHUP_KEY, CatchupStore } from "./catchup-store.ts";
import { postAs } from "./postas.js";
import { describe, describeMCP, imageAsk, mayUseMethod } from "./describe.js";
import { SlackRouter, routingConfig, type RoutingConfig } from "./routing.ts";

const name = (process.env.AGENT_BUS_NAME ?? "").trim().toLowerCase();
if (!name) {
  console.error("slack: AGENT_BUS_NAME is not set; the agent cannot know whose secret to read");
  process.exit(1);
}

const bus = Bus.connect({ expectName: name });
const subscriptions = new ChatSubscriptions(new ChatPort(bus, name), {
  resolve: eventChannelId,
  warning: (code, id) => console.error(`slack: subscription ${id ?? "store"}: ${code}`),
  // Slack delivers both audience facts (mentioned ids and thread-parent authors).
  selectors: { mentions: true, thread_reply: true },
});
const help = describe(name, false);
const helpFor = (e: Message) => describe(name, mayChangeSubscriptions(e, name));

function answerAsk(e: Message, status: () => string): string | undefined {
  const staff = mayChangeSubscriptions(e, name);
  return dispatchAsk(e.ask, manifest.asks, ask => describe(name, staff, ask), {
    ...imageAsk, status, mcp: () => describeMCP(staff),
  });
}

/** The tokens as last read, for scrubbing logs. */
const known: { bot?: string; app?: string } = {};

/** A call with no deadline of its caller's still ends. */
const defaultBudgetMs = 60_000;

/** One call's context: the secret as it was when the call began, and the deadline. */
type Ctx = { env: Record<string, string>; deadline: number; key: string };

/** What a method answers: its text form and its JSON fields, or a failure. */
type Result = { ok: true; text: string; fields: Record<string, unknown> } | { ok: false; error: string };
const fail = (error: string): Result => ({ ok: false, error });
const ok = (text: string, fields: Record<string, unknown> = {}): Result => ({ ok: true, text, fields });

// The record's secret, dotenv form: SLACK_BOT_TOKEN, SLACK_APP_TOKEN and an
// optional SLACK_API_URL. Never logged, never taken from the process env —
// the process env is the runner's, and a token arriving by accident there is
// one nobody set (Plans/R1.2/done/slack/README.md#how-it-runs). Read per call, so
// a changed secret reaches the next message without a restart.
async function secrets(): Promise<Record<string, string>> {
  const secret = await bus.record(name).secret();
  return slackSecret(secret.reveal());
}

/** The call's context, or, as a string, the configuration it lacks. Only a
 *  secret that is not stored (404) or not an env file is a configuration
 *  fault; a bus that does not answer is thrown, never reported as "not set",
 *  so at start it is an ordinary failure the runner restarts, not exit 78. */
async function context(e?: Message): Promise<Ctx | string> {
  let env: Record<string, string>;
  try {
    env = await secrets();
  } catch (err) {
    if (err instanceof BusError && err.status === 404) return "the bus secret is not set";
    if (err instanceof BusError) throw err;
    if (err instanceof Error && /^the bus secret/.test(err.message)) return err.message;
    throw err;
  }
  known.bot = env.SLACK_BOT_TOKEN;
  known.app = env.SLACK_APP_TOKEN;
  if (!env.SLACK_BOT_TOKEN) return "SLACK_BOT_TOKEN is not set";
  if (!env.SLACK_APP_TOKEN) return "SLACK_APP_TOKEN is not set";
  // The directories are this workspace's: keyed by the endpoint and the
  // token's digest, so a changed secret starts empty (slack-review-S.3b).
  const key = endpoint(env.SLACK_API_URL) + "|" + createHash("sha256").update(env.SLACK_BOT_TOKEN).digest("hex");
  return { env, deadline: deadlineOf(e), key };
}

function deadlineOf(e?: Message): number {
  const raw = e?.deadline;
  const at = typeof raw === "string" ? Date.parse(raw) : NaN;
  // Go's zero time, or none, is no deadline of the caller's.
  if (!Number.isFinite(at) || new Date(at).getUTCFullYear() <= 1) return Date.now() + defaultBudgetMs;
  return at;
}

/** Every Slack call goes through here, inside the call's deadline. */
function web(ctx: Ctx, kind: "write" | "read", method: string, params: Record<string, unknown> = {}, once = false) {
  return slackWeb(ctx.env.SLACK_BOT_TOKEN!, ctx.env.SLACK_API_URL, kind, method, params, ctx.deadline, once);
}

type Channel = { id: string; name: string; num_members?: number; is_member?: boolean; topic?: string };
type Person = { id: string; name: string; real_name?: string; email?: string; is_bot?: boolean; deleted?: boolean };

/** Cached directories, one per workspace (the context's key): #name and
 *  @name resolve through them, refreshed once when a lookup misses (S.3b). */
const directories = new Map<string, { channels?: Channel[]; users?: Person[]; strangers?: Set<string> }>();
const dir = (ctx: Ctx) => {
  let d = directories.get(ctx.key);
  if (!d) directories.set(ctx.key, (d = {}));
  return d;
};

const nextCursor = (page: any): string | undefined =>
  typeof page.response_metadata?.next_cursor === "string" && page.response_metadata.next_cursor !== "" ? page.response_metadata.next_cursor : undefined;

async function listChannels(ctx: Ctx): Promise<Channel[]> {
  const d = dir(ctx);
  if (d.channels) return d.channels;
  const all: any[] = [];
  let cursor: string | undefined;
  do {
    const page: any = await web(ctx, "read", "conversations.list", { types: "public_channel,private_channel", limit: 200, ...(cursor ? { cursor } : {}) });
    if (page.ok !== true) throw new Error(page.error);
    all.push(...(Array.isArray(page.channels) ? page.channels : []));
    cursor = nextCursor(page);
  } while (cursor);
  d.channels = all.map((c: any) => ({ id: String(c.id), name: String(c.name), num_members: typeof c.num_members === "number" ? c.num_members : undefined, is_member: c.is_member === true, topic: typeof c.topic?.value === "string" ? c.topic.value : undefined }));
  return d.channels;
}

async function listUsers(ctx: Ctx): Promise<Person[]> {
  const d = dir(ctx);
  if (d.users) return d.users;
  const all: any[] = [];
  let cursor: string | undefined;
  do {
    const page: any = await web(ctx, "read", "users.list", { limit: 200, ...(cursor ? { cursor } : {}) });
    if (page.ok !== true) throw new Error(page.error);
    all.push(...(Array.isArray(page.members) ? page.members : []));
    cursor = nextCursor(page);
  } while (cursor);
  d.users = all.map(personOf);
  return d.users;
}

const personOf = (m: any): Person => ({ id: String(m.id), name: String(m.name), real_name: typeof m.real_name === "string" ? m.real_name : undefined, email: typeof m.profile?.email === "string" ? m.profile.email : undefined, is_bot: m.is_bot === true, deleted: m.deleted === true });

/** A user id's person: from the directory, loaded at start and kept in
 *  memory; one who is not in it — joined since — is asked for once and kept,
 *  and one Slack does not know is not asked for again. */
async function whoIs(ctx: Ctx, id: string): Promise<Person | undefined> {
  if (!/^[UW][A-Z0-9]+$/.test(id)) return undefined;
  let all: Person[];
  try {
    all = await listUsers(ctx);
  } catch {
    return undefined;
  }
  const hit = all.find(u => u.id === id);
  if (hit) return hit;
  const d = dir(ctx);
  if (d.strangers?.has(id)) return undefined;
  const one: any = await web(ctx, "read", "users.info", { user: id }).catch(() => undefined);
  if (one?.ok === true && one.user) {
    const p = personOf(one.user);
    all.push(p);
    return p;
  }
  (d.strangers ??= new Set()).add(id);
  return undefined;
}

type Resolved = { id: string } | { error: string };

/** A channel as Slack wants it: a CID as it is, an email to its user id, a
 *  #name from the cached channel list, refreshed once if it misses. */
async function resolveChannel(ctx: Ctx, channel: string): Promise<Resolved> {
  if (channel.includes("@")) {
    const found = await web(ctx, "read", "users.lookupByEmail", { email: channel });
    if (found.ok === true && typeof found.user?.id === "string") return { id: found.user.id };
    return { error: `${channel}: ${found.error ?? "no such user"}` };
  }
  if (channel.startsWith("#")) {
    for (let attempt = 0; attempt < 2; attempt++) {
      const hit = (await listChannels(ctx)).find(c => c.name === channel.slice(1));
      if (hit) return { id: hit.id };
      if (attempt === 0) dir(ctx).channels = undefined; // one refresh, then it really is not there; the fresh list is kept
    }
    return { error: `no channel ${channel}` };
  }
  return { id: channel };
}

/** A person: an email by lookup, an id as it is, an @name from the cached
 *  user list, refreshed once if it misses (slack-review-S.3b). */
async function resolveUser(ctx: Ctx, who: string): Promise<Resolved> {
  if (who.includes("@") && !who.startsWith("@")) {
    const found = await web(ctx, "read", "users.lookupByEmail", { email: who });
    if (found.ok === true && typeof found.user?.id === "string") return { id: found.user.id };
    return { error: `${who}: ${found.error ?? "no such user"}` };
  }
  if (!who.startsWith("@") && /^[UW][A-Z0-9]+$/.test(who)) return { id: who };
  const bare = who.replace(/^@/, "");
  for (let attempt = 0; attempt < 2; attempt++) {
    const hit = (await listUsers(ctx)).find(u => u.name === bare);
    if (hit) return { id: hit.id };
    dir(ctx).users = undefined;
  }
  return { error: `no user ${who}` };
}

/** Resolve the complete author list before any subscription write. Bot IDs
 * are workspace-specific; a bot user name maps to its profile's bot_id. */
async function resolveAuthors(ctx: Ctx, names: string[]): Promise<{ ids: string[] } | { error: string }> {
  const ids: string[] = [];
  for (const who of names) {
    let id: string;
    if (/^B[A-Z0-9]+$/.test(who)) {
      const one: any = await web(ctx, "read", "bots.info", { bot: who });
      if (one.ok !== true || one.bot?.id !== who || one.bot.deleted) return { error: `${who}: ${one.error ?? "no such bot"}` };
      id = who;
    } else {
      const resolved = await resolveUser(ctx, who);
      if ("error" in resolved) return resolved;
      const one: any = await web(ctx, "read", "users.info", { user: resolved.id });
      if (one.ok !== true || one.user?.id !== resolved.id || one.user.deleted) return { error: `${who}: ${one.error ?? "no such user"}` };
      id = one.user.is_bot ? one.user.profile?.bot_id : resolved.id;
      if (typeof id !== "string" || !/^[BUW][A-Z0-9]+$/.test(id)) return { error: `${who}: no author ID` };
    }
    if (!ids.includes(id)) ids.push(id);
  }
  return { ids };
}

/** Every id a mentions= or thread-reply= name may appear as in a Slack fact:
 *  a user's user id, and a bot's user id AND its bot id. A mention token carries
 *  the user id; a bot-posted thread parent may carry only the bot id, so both
 *  are stored and either one matches. Checked at save, like from=. */
async function resolveMentionables(ctx: Ctx, names: string[]): Promise<{ ids: string[] } | { error: string }> {
  const ids: string[] = [];
  for (const who of names) {
    const got: string[] = [];
    const add = (id: unknown) => { if (typeof id === "string" && /^[BUW][A-Z0-9]+$/.test(id) && !got.includes(id)) got.push(id); };
    if (/^B[A-Z0-9]+$/.test(who)) {
      const one: any = await web(ctx, "read", "bots.info", { bot: who });
      if (one.ok !== true || one.bot?.id !== who || one.bot.deleted) return { error: `${who}: ${one.error ?? "no such bot"}` };
      add(one.bot.id); add(one.bot.user_id);
    } else {
      const resolved = await resolveUser(ctx, who);
      if ("error" in resolved) return resolved;
      const one: any = await web(ctx, "read", "users.info", { user: resolved.id });
      if (one.ok !== true || one.user?.id !== resolved.id || one.user.deleted) return { error: `${who}: ${one.error ?? "no such user"}` };
      add(one.user.id);
      if (one.user.is_bot) add(one.user.profile?.bot_id);
    }
    if (got.length === 0) return { error: `${who}: no author ID` };
    for (const id of got) if (!ids.includes(id)) ids.push(id);
  }
  return { ids };
}

type Line = { ts: string; user?: string; user_name?: string; text?: string; thread_ts?: string };
// A bot's post has no user: it is shown by the name it posted under, else its bot id.
const authorOf = (m: any): string | undefined => [m.user, m.username, m.bot_id].find(v => typeof v === "string" && v !== "");
const lineOf = (m: any): Line | undefined =>
  typeof m?.ts === "string" ? { ts: m.ts, user: authorOf(m), text: typeof m.text === "string" ? m.text : undefined, ...(typeof m.thread_ts === "string" ? { thread_ts: m.thread_ts } : {}) } : undefined;
const mention = /<@([UW][A-Z0-9]+)(?:\|[^>]*)?>/g;

/** Messages answered with their authors' names: JSON keeps the ids and adds
 *  user_name; the text form shows @name, mentions in the text included. */
async function named(ctx: Ctx, lines: Line[], empty: string): Promise<Result> {
  const names = new Map<string, string | undefined>();
  const nameOf = async (id: string) => {
    if (!names.has(id)) names.set(id, (await whoIs(ctx, id))?.name);
    return names.get(id);
  };
  const out: string[] = [];
  for (const m of lines) {
    const who = m.user ? await nameOf(m.user) : undefined;
    if (who) m.user_name = who;
    let text = m.text ?? "";
    for (const [, id] of [...text.matchAll(mention)]) await nameOf(id!);
    text = text.replace(mention, (all, id) => (names.get(id) ? `@${names.get(id)}` : all));
    out.push(`${m.ts} ${who ? `@${who}` : (m.user ?? "unknown")} ${text}`);
  }
  return ok(out.join("\n") || empty, { messages: lines });
}

/** Pages of messages until N are had. `newestFirst` is history's order, which
 *  is reversed to oldest first; replies come oldest first already. */
async function messages(ctx: Ctx, method: string, params: Record<string, unknown>, limit: number, newestFirst: boolean): Promise<Line[] | { error: string }> {
  const cap = Math.min(limit, 200);
  const got: Line[] = [];
  let cursor: string | undefined;
  do {
    const page: any = await web(ctx, "read", method, { ...params, limit: Math.min(cap - got.length, 200) || 200, ...(cursor ? { cursor } : {}) });
    if (page.ok !== true) return { error: page.error };
    for (const m of Array.isArray(page.messages) ? page.messages : []) {
      const line = lineOf(m);
      if (line) got.push(line);
    }
    cursor = nextCursor(page);
  } while (got.length < cap && cursor);
  const kept = got.slice(0, cap);
  return newestFirst ? kept.reverse() : kept;
}

async function post(ctx: Ctx, call: Extract<Call, { method: "post" }>, message: Message): Promise<Result> {
  const where = await resolveChannel(ctx, call.channel);
  if ("error" in where) return fail(where.error);
  const config = await routing();
  const tag = config.enabled ? await router.tag(message.from, config) : undefined;
  const params: Record<string, unknown> = { channel: where.id, text: tag ? `${call.text}\n\n#${tag}` : call.text };
  if (call.thread_ts !== undefined) params.thread_ts = call.thread_ts;
  // Appearance comes from the call or the runner environment.
  Object.assign(params, postAs(call, process.env, hostname()));
  posted.begin();
  let sent: any;
  try {
    sent = await web(ctx, "write", "chat.postMessage", params);
  } finally {
    posted.end(sent?.ok === true && typeof sent.channel === "string" ? sent.channel : where.id, sent?.ok === true ? String(sent.ts) : undefined);
  }
  if (sent.ok !== true) return fail(sent.error);
  // Where it landed is the conversation Slack answered with — a DM's own id
  // when posted to a person — and a post that landed is never reported as
  // failed, nor posted again, because its permalink could not be had.
  const channel = typeof sent.channel === "string" ? sent.channel : where.id;
  const ts = String(sent.ts);
  if (tag) await router.posted(channel, call.thread_ts ?? ts, { to: message.from, topic: message.topic, tag: message.tag, re: message.message_id });
  try {
    const link = await web(ctx, "read", "chat.getPermalink", { channel, message_ts: ts });
    if (link.ok === true && typeof link.permalink === "string") return ok(link.permalink, { channel, ts, permalink: link.permalink });
  } catch {
    /* the message is posted; only its link is missing */
  }
  return ok(`${channel} ts=${ts}`, { channel, ts });
}

async function run(ctx: Ctx, e: Message, call: Call): Promise<Result> {
  switch (call.method) {
    case "refused": {
      const refused = router.refused();
      return ok(refused.map(row => JSON.stringify(row)).join("\n") || "(no refused senders)", { refused });
    }
    case "whoami": {
      const r = await web(ctx, "read", "auth.test");
      if (r.ok !== true) return fail(r.error);
      return ok(`${r.user} on ${r.team} (${r.url})`, { user: r.user, user_id: r.user_id, team: r.team, team_id: r.team_id, url: r.url });
    }
    case "post":
      return post(ctx, call, e);
    case "read": {
      const where = await resolveChannel(ctx, call.channel);
      if ("error" in where) return fail(where.error);
      const lines = await messages(ctx, "conversations.history", { channel: where.id }, call.limit, true);
      if ("error" in lines) return fail(lines.error);
      return named(ctx, lines, "");
    }
    case "thread": {
      const where = await resolveChannel(ctx, call.channel);
      if ("error" in where) return fail(where.error);
      const lines = await messages(ctx, "conversations.replies", { channel: where.id, ts: call.ts }, call.limit, false);
      if ("error" in lines) return fail(lines.error);
      return named(ctx, lines, "(no replies)");
    }
    case "channels": {
      const all = await listChannels(ctx);
      const rows = (call.filter ? all.filter(c => c.name.toLowerCase().includes(call.filter!.toLowerCase())) : all).filter(c => !call.member_only || c.is_member);
      const text = rows.map(c => `${c.id} #${c.name}${c.num_members !== undefined ? ` members=${c.num_members}` : ""}${c.is_member ? " member" : ""}${c.topic ? ` topic=${c.topic}` : ""}`).join("\n") || "(no channels)";
      return ok(text, { channels: rows.map(c => ({ id: c.id, name: c.name, members: c.num_members, is_member: c.is_member === true, topic: c.topic })) });
    }
    case "users": {
      const all = (await listUsers(ctx)).filter(u => !u.deleted && !u.is_bot);
      const rows = call.filter ? all.filter(u => (u.name + " " + (u.real_name ?? "") + " " + (u.email ?? "")).toLowerCase().includes(call.filter!.toLowerCase())) : all;
      const text = rows.map(u => `${u.id} ${u.name}${u.real_name ? ` (${u.real_name})` : ""}${u.email ? ` <${u.email}>` : ""}`).join("\n") || "(no users)";
      return ok(text, { users: rows.map(u => ({ id: u.id, name: u.name, real_name: u.real_name, email: u.email })) });
    }
    case "user": {
      const id = await resolveUser(ctx, call.who);
      if ("error" in id) return fail(id.error);
      const one: any = await web(ctx, "read", "users.info", { user: id.id });
      if (one.ok !== true) return fail(one.error);
      const u = one.user ?? {};
      const user = { id: u.id, name: u.name, real_name: u.real_name, email: u.profile?.email, tz: u.tz, title: u.profile?.title, is_bot: u.is_bot === true };
      return ok(`${u.id} ${u.name}${u.real_name ? ` (${u.real_name})` : ""}${u.profile?.email ? ` <${u.profile.email}>` : ""} tz=${u.tz ?? "?"}${u.profile?.title ? ` title=${u.profile.title}` : ""}${u.is_bot ? " bot" : ""}`, { user });
    }
    case "channel": {
      const where = await resolveChannel(ctx, call.channel);
      if ("error" in where) return fail(where.error);
      // Slack leaves the member count out unless asked for it (S.3b).
      const one: any = await web(ctx, "read", "conversations.info", { channel: where.id, include_num_members: true });
      if (one.ok !== true) return fail(one.error);
      const c = one.channel ?? {};
      const members = typeof c.num_members === "number" ? c.num_members : undefined;
      const channel = { id: c.id, name: c.name, topic: c.topic?.value, purpose: c.purpose?.value, members, created: c.created };
      return ok(`${c.id} #${c.name}${members !== undefined ? ` members=${members}` : ""}${c.topic?.value ? ` topic=${c.topic.value}` : ""}${c.purpose?.value ? ` purpose=${c.purpose.value}` : ""} created=${c.created ?? "?"}`, { channel });
    }
    case "react":
    case "edit":
    case "delete":
    case "join": {
      const where = await resolveChannel(ctx, call.channel);
      if ("error" in where) return fail(where.error);
      const [method, params, word]: [string, Record<string, unknown>, string] =
        call.method === "react" ? ["reactions.add", { channel: where.id, timestamp: call.ts, name: call.emoji.replace(/^:|:$/g, "") }, "reacted"]
        : call.method === "edit" ? ["chat.update", { channel: where.id, ts: call.ts, text: call.text }, "edited"]
        : call.method === "delete" ? ["chat.delete", { channel: where.id, ts: call.ts }, "deleted"]
        : ["conversations.join", { channel: where.id }, `joined ${call.channel}`];
      const done: any = await web(ctx, "write", method, params);
      if (done.ok !== true) return fail(done.error);
      return ok(word, { channel: where.id, ...("ts" in call ? { ts: call.ts } : {}) });
    }
    case "sub.list":
      return subscriptionList(await subscriptions.list(e));
    case "sub.add": {
      const authors = call.from_users === undefined ? undefined : await resolveAuthors(ctx, call.from_users);
      if (authors && "error" in authors) return fail(authors.error);
      const mentions = call.mentions === undefined ? undefined : await resolveMentionables(ctx, call.mentions);
      if (mentions && "error" in mentions) return fail(mentions.error);
      const threads = call.thread_reply === undefined ? undefined : await resolveMentionables(ctx, call.thread_reply);
      if (threads && "error" in threads) return fail(threads.error);
      const row = await subscriptions.add(e, call.channel, call.target, call.filter, authors?.ids, mentions?.ids, threads?.ids);
      return ok(JSON.stringify({ id: row.id }), { id: row.id });
    }
    case "sub.delete":
      await subscriptions.delete(e, call.id);
      return ok("deleted", { id: call.id });
    default:
      return ok(help, { help });
  }
}

/** The one output boundary: text or JSON by the request's form, and nothing
 *  of the agent's credentials in either (slack-review-S.1). */
function render(json: boolean, r: Result, ctx?: Ctx): string {
  const out = json
    ? JSON.stringify(r.ok ? { ok: true, ...r.fields } : { ok: false, error: r.error })
    : r.ok ? r.text : `error: ${r.error}`;
  return ctx ? scrub(out, ctx.env.SLACK_BOT_TOKEN, ctx.env.SLACK_APP_TOKEN) : out;
}

// The client's serve loop acks each message before the handler runs and
// refuses receipts there, so they are consumed and never answered here.
async function handle(e: Message): Promise<string | null> {
  const answer = answerAsk(e, () => identity ? "ok" : `not ready: Slack has not said who the agent is yet (${identityWhy || "not asked yet"})`);
  if (answer !== undefined) return answer;
  const json = e.body.trim().startsWith("{");
  const call = parseCall(e.body);
  if (call.method === "help") {
    const help = helpFor(e);
    // A JSON call that is no call is refused, with the help to say why.
    if (json && !isHelpCall(e.body)) return JSON.stringify({ ok: false, error: call.why ?? "not a call this agent knows", help });
    return json ? describe(name, mayChangeSubscriptions(e, name), "help", true) : help;
  }
  if (!mayUseMethod(call.method, mayChangeSubscriptions(e, name))) {
    return render(json, fail(`${call.method} requires this agent's Owner or Maintainer role`));
  }
  let ctx: Ctx | string;
  try {
    ctx = await context(e);
  } catch {
    return render(json, fail("the bus did not answer"));
  }
  if (typeof ctx === "string") return render(json, fail(ctx));
  try {
    return render(json, await run(ctx, e, call), ctx);
  } catch (err) {
    const why = err instanceof SubscriptionError ? err.code : err instanceof DeadlinePassed ? "the caller's deadline passed" : err instanceof Error ? err.message : "the call failed";
    return render(json, fail(why), ctx);
  }
}

function isHelpCall(body: string): boolean {
  try {
    return JSON.parse(body)?.method === "help";
  } catch {
    return false;
  }
}

// Forwarding (S.5) and Socket Mode (S.6). Each event gets a context of its
// own: the secret as it is then, and a 15 s budget for its Slack lookups.
let identity: Identity | undefined;
const posted = new Posted();
let identityFor = ""; // the workspace key it was learned for
const unknownChannels = new Map<string, number>(); // workspace key|#name → asked again after
async function eventCtx(): Promise<Ctx> {
  const ctx = await context();
  if (typeof ctx === "string") throw new Error(ctx);
  ctx.deadline = Date.now() + 15_000;
  return ctx;
}
async function eventChannelId(channel: string): Promise<string | undefined> {
    if (!channel.startsWith("#")) return channel;
    const ctx = await eventCtx();
    // A #name Slack does not know is not asked for again for a minute: one
    // stale subscription would otherwise page the channel list twice per event.
    const miss = `${ctx.key}|${channel}`;
    if ((unknownChannels.get(miss) ?? 0) > Date.now()) return undefined;
    const where = await resolveChannel(ctx, channel);
    if ("id" in where) return where.id;
    unknownChannels.set(miss, Date.now() + 60_000);
    console.error(`slack: routing skipped unresolved channel ${channel}`);
    return undefined;
}
// The catch-up's marks and watched roots, in their own key (catchup-store.ts).
const catchupStore = new CatchupStore({
  get: async () => {
    try { const v = (await bus.record(name).kv.get("string", CATCHUP_KEY)).value; return typeof v === "string" ? v : undefined; }
    catch (e) { if (e instanceof KVNotFound) return undefined; throw e; }
  },
  set: async value => { await bus.record(name).kv.set("string", CATCHUP_KEY, value, { mode: "set" }); },
  log: line => console.error(`slack: ${scrubKnown(line)}`),
});
/** The subscribed channels and the authors their thread-reply= rows watch,
 *  read again at most once a minute and at every catch-up. */
let audience: { at: number; map: Promise<Map<string, string[]>> } | undefined;
function subscribedChannels(fresh = false): Promise<Map<string, string[]>> {
  if (fresh || !audience || Date.now() - audience.at > 60_000) {
    const map = subscriptions.channels();
    audience = { at: Date.now(), map };
    map.catch(() => { if (audience?.map === map) audience = undefined; });
  }
  return audience.map;
}
const subscribed = async (channel: string) => { try { return (await subscribedChannels()).has(channel); } catch { return false; } };
const forwarder = new Forwarder({
  route: async (event, me) => {
    let title: string | undefined;
    try { title = (await listChannels(await eventCtx())).find(c => c.id === event.channel)?.name; } catch { /* ids still identify the channel */ }
    return router.event(event, me.botUser, title);
  },
  subscriptions,
  async userName(id) {
    try {
      return (await whoIs(await eventCtx(), id))?.name ?? "";
    } catch {
      return "";
    }
  },
  async channelName(id) {
    try {
      const hit = (await listChannels(await eventCtx())).find(c => c.id === id);
      return hit ? `#${hit.name}` : "";
    } catch {
      return "";
    }
  },
  identity: () => ensureIdentity(),
  identityRetryable: () => identityEventRetryable,
  // One bounded, ONE-ATTEMPT lookup for a thread this agent never saw a root
  // for; its result is cached by the forwarder (a failure negatively, briefly).
  // No retry: a 429 or 5xx is a failure, so one hiccup costs one request, not
  // two. The parent is messages[0] and its ts must be the thread's.
  async replyParent(channel, thread_ts) {
    try {
      const page: any = await web(await eventCtx(), "read", "conversations.replies", { channel, ts: thread_ts, limit: 1 }, true);
      const status = httpStatusOf(page);
      if (status !== undefined && status >= 300) return undefined; // a 429/5xx body can still say ok:true; the status is the truth
      const m = page?.ok === true && Array.isArray(page.messages) ? page.messages[0] : undefined;
      if (!m || String(m.ts) !== thread_ts) return undefined;
      return { user: typeof m.user === "string" ? m.user : undefined, bot_id: typeof m.bot_id === "string" ? m.bot_id : undefined };
    } catch { return undefined; }
  },
  posted: (channel, ts) => posted.mine(channel, ts),
  log: line => console.error(`slack: ${scrubKnown(line)}`),
  scrub: text => scrubKnown(text),
  // Only a subscribed channel keeps a mark: the store stays one per subscription.
  saveTs: async (channel, ts) => { if (await subscribed(channel)) await catchupStore.saveTs(channel, ts); },
  watchedAuthors: async channel => { try { return (await subscribedChannels()).get(channel) ?? []; } catch { return []; } },
  rememberRoot: (channel, ts) => catchupStore.rememberRoot(channel, ts),
});
// On start and each Socket Mode reconnect, what was missed is read once and fed
// through the same intake (catchup.ts); nothing polls Slack on a timer.
const catchup = new Catchup({
  read: async (method, params) => web(await eventCtx(), "read", method, params, true),
  channels: async () => {
    const ids = [...(await subscribedChannels(true)).keys()];
    await catchupStore.retain(ids);
    return ids;
  },
  loadTs: () => catchupStore.loadTs(),
  saveTs: (channel, ts) => catchupStore.saveTs(channel, ts),
  loadRoots: channel => catchupStore.loadRoots(channel),
  admit: (event, eventId) => forwarder.admit(event, eventId),
  identity: () => ensureIdentity(),
  log: line => console.error(`slack: ${scrubKnown(line)}`),
});
/** The tokens the agent last read, scrubbed from anything it logs. */
function scrubKnown(text: string): string {
  return scrub(text, known.bot, known.app);
}
async function routing(): Promise<RoutingConfig> {
  let raw: unknown;
  try { raw = await bus.record(name).config(); }
  catch (e) { if (!(e instanceof BusError && e.status === 404)) throw e; }
  return routingConfig(raw, eventChannelId);
}
const router = new SlackRouter({
  self: name, config: routing,
  person: async id => whoIs(await eventCtx(), id),
  get: async () => {
    try { return (await bus.record(name).kv.get("string", "reply_routes")).value; }
    catch (e) { if (e instanceof KVNotFound) return undefined; throw e; }
  },
  set: async state => { await bus.record(name).kv.set("string", "reply_routes", JSON.stringify(state), { mode: "set" }); },
  send: async (route, body, reply_to) => (await bus.request("POST", "/send", { ...route, body, reply_to })).message_id,
  tell: async (channel, thread_ts, text) => {
    posted.begin();
    let sent: any;
    try { sent = await web(await eventCtx(), "write", "chat.postMessage", { channel, thread_ts, text }); }
    finally { posted.end(channel, sent?.ok === true ? String(sent.ts) : undefined); }
    if (!sent?.ok || typeof sent.ts !== "string") throw Error("routing answer was not posted");
    // A Slack reply remains in the original root thread.
    return thread_ts;
  },
  log: line => console.error(`slack: ${scrubKnown(line)}`),
});
const socket = new SocketMode(
  async () => {
    const env = await secrets();
    return { appToken: env.SLACK_APP_TOKEN, api: env.SLACK_API_URL };
  },
  ({ event, eventId }) => { void forwarder.admit(event, eventId).catch(() => {}); }, // a live event's delivery failure is logged in the pump; nothing awaits it here
  line => console.error(`slack: ${scrubKnown(line)}`),
  { onConnected: () => catchup.request() },
);

/** Who the agent is in Slack, so its own posts are never forwarded back:
 *  learned for the workspace in use, again whenever the token changes or the
 *  last attempt failed (slack-review-S.5). */
async function ensureIdentity(): Promise<Identity | undefined> {
  let ctx: Ctx;
  try {
    ctx = await eventCtx();
  } catch {
    return lost("bus", "the secret or the bus could not be read"); // not Slack: holding the start would only hide it
  }
  if (identity && identityFor === ctx.key) return identity;
  let me: any;
  try {
    me = await web(ctx, "read", "auth.test");
  } catch {
    return lost("slack-transient", "Slack did not answer");
  }
  if (me.ok !== true || typeof me.user_id !== "string") {
    // By the HTTP status first: 429 and any 5xx are "try again" whatever the body says (a gateway's HTML
    // 502 is not Slack's JSON); Slack's own error codes count only on a reply that was otherwise fine.
    const http = httpStatusOf(me);
    const code = me.ok === false && typeof me.error === "string" ? me.error.slice(0, 60).replace(/[^\w ().-]/g, "") : "";
    const again = http === 429 || (http !== undefined && http >= 500) || ((http === undefined || http < 300) && transientSlack.test(code));
    return lost(again ? "slack-transient" : "refused", code || (http !== undefined ? `HTTP ${http}` : "Slack's answer had no user id"));
  }
  identity = { botUser: me.user_id, botId: me.bot_id, appId: me.app_id, url: typeof me.url === "string" ? me.url : undefined };
  identityFor = ctx.key;
  return identity;
}
/** Slack's own "try again" answers; any other refusal (a bad token, a malformed reply) is
 *  not worth holding the start for. */
const transientSlack = /^(ratelimited|service_unavailable|internal_error|fatal_error|request_timeout)$/;
let identityRetryable = false; // the last failed ask is one start-up should wait out
let identityEventRetryable = false; // ... and one an event should ask again for (the forwarder's dependency)
// The two flags are module globals written by whichever ask failed last (start-up, an event or the background asker); a
// race between them can only make one retry more or fewer, never lose or duplicate an event.
let identityWhy = ""; // what the last failed ask said, for `status`
/** The identity is unknown again (a failed ask, or a changed token): once the
 *  agent is serving, something keeps asking, so `status` does not wait for an event to do it. */
function lost(cause: IdentityFailure, why: string): undefined {
  identity = undefined;
  const retry = identityRetry(cause);
  identityRetryable = retry.atStart;
  identityEventRetryable = retry.perEvent;
  identityWhy = why;
  if (serving) keepAsking();
  return undefined;
}
let serving = false; // the start-up asking is over
let asking = false;
function keepAsking(): void {
  if (asking) return;
  asking = true;
  void (async () => {
    try {
      for (let wait = 1000; !(await ensureIdentity()); wait = Math.min(wait * 2, 30_000)) await new Promise(done => setTimeout(done, wait));
      console.error("slack: the agent's Slack identity is known now");
    } finally { asking = false; }
  })();
}

// A bad test hook is a configuration error, said before anything starts (exit 78, as an unconfigured agent).
const giveMs = identityGiveMs(process.env.SLACK_AGENT_IDENTITY_GIVE_MS);
if ("error" in giveMs) {
  console.error(`slack: ${giveMs.error}`);
  process.exit(78);
}
await bus.register({ name, kind: "agent", descr: manifest.description }, { createOnly: false });
// While it initializes the agent answers asks and only asks (RT25): an
// asks-only read takes `status` and the help asks, and ordinary messages stay
// queued until the serve loop below. It stops between polls, so an ask it has
// taken is always answered, and the serve loop starts after it.
let phase = "starting: reading its configuration";
let initializing = true;
const earlyAsks = (async () => {
  while (initializing) {
    let m: Message | null;
    try {
      m = await bus.consume({ asks: "only", wait: "500ms" });
    } catch {
      await new Promise(done => setTimeout(done, 250));
      continue;
    }
    if (!m?.ask) continue;
    const ask = m.ask;
    try {
      await m.reply(answerAsk(m, () => phase) ?? `unsupported: ${ask}`);
    } catch {
      /* the caller gave up */
    }
  }
})();
// Not configured at start: say why on stderr and exit 78 (EX_CONFIG), which
// the runner reads as "unconfigured" and does not restart until a reload
// (Plans/R1.0-Release/TODO.md M.13). A secret that changes while it runs is
// still answered per call.
{
  const why = await context();
  if (typeof why === "string") {
    console.error(`slack: ${why}`);
    process.exit(78);
  }
}
phase = "starting: reading routing and who the agent is in Slack";
await routing();
await router.load();
// Slack's own answer to who this agent is comes before any event is taken: a
// failing or slow auth.test is asked again with a growing wait while `status`
// says what it waits for. The wait is given up after ~20 s (SLACK_AGENT_IDENTITY_GIVE_MS), so at
// worst ~35 s counting one auth.test of up to 15 s that began just inside it.
// If it still fails the agent starts anyway, says so once, and keeps asking
// in the background; `status` is "ok" only once it knows.
{
  const give = Date.now() + (giveMs as { ms: number }).ms;
  for (let attempt = 1; !(await ensureIdentity()) && identityRetryable && Date.now() < give; attempt++) {
    phase = `starting: waiting for Slack to say who the agent is (try ${attempt})`;
    await new Promise(done => setTimeout(done, Math.min(500 * 2 ** (attempt - 1), 4000)));
  }
  serving = true;
  if (!identity) {
    console.error("slack: warning: Slack has not said who the agent is; identity unknown, retrying");
    keepAsking();
  }
}
phase = "starting: loading the workspace's users and channels";
// The directories, loaded once at start and kept in memory: names resolve
// without a Slack call each time. A failure leaves them to the first use.
try {
  const ctx = await eventCtx();
  await Promise.allSettled([listUsers(ctx), listChannels(ctx)]);
} catch {
  /* loaded on first use */
}
phase = "starting: loading subscriptions";
await subscriptions.ready();
initializing = false;
await earlyAsks;
void socket.start();
const stop = new AbortController();
const shutdown = () => stop.abort();
process.on("SIGINT", shutdown);
process.on("SIGTERM", shutdown);
await bus.serve(handle, { signal: stop.signal, drainTimeout: 5000, matchesReply: message => router.matchesReply(message), onReply: message => router.answer(message) });
// Stopped: the socket and its timers first, then the queue drained, counters flushed.
socket.stop();
await forwarder.stop(5000);
process.exit(0);
