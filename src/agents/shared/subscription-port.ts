// The chat agents supply KV/transport and selectors; all subscription policy
// and delivery accounting live in the shared TypeScript engine.
import { Bus, BusError, KVNotFound } from "../../clients/typescript/src/index.js";
import { Subscriptions, SubscriptionError, FIELDS, type Caller, type Port, type Row, type WarningCode } from "./subscriptions.ts";
const validAuthors = (value: unknown): value is string[] => Array.isArray(value) && value.length <= 100 && value.every(u => typeof u === "string" && /^[A-Z][A-Z0-9]*$/.test(u));
// mentions/thread-reply ids are never empty: an empty audience is no selector.
const validAudience = (value: unknown): value is string[] => Array.isArray(value) && value.length >= 1 && value.length <= 100 && value.every(u => typeof u === "string" && /^[A-Z][A-Z0-9]*$/.test(u));

export const staff = (e: Caller, source: string) => (!e.original_to || e.original_to.toLowerCase() === source.toLowerCase()) && e.roles.some(r => r === "owner" || r === "maintainer");

/** What a subscription can carry, in the one order in which it is stored and shown.
 *  A subscription that names no kind takes messages alone, and a delivery that
 *  names none is a message. */
export const KINDS = ["messages", "edits", "deletions", "reactions", "members"] as const;
export type Kind = (typeof KINDS)[number];

/** Which optional audience selectors an agent can actually supply facts for,
 *  and the kinds it delivers.
 *  A selector naming one the agent does not offer is refused BY NAME, never
 *  silently ignored: only the agent that delivers the facts may store it. */
export type SelectorCaps = { mentions?: boolean; thread_reply?: boolean; kinds?: readonly Kind[] };
const AUDIENCE_LABEL = { mentions: "mentions", thread_reply: "thread-reply" } as const;
// #telegram and #slack answer with the code of a subscription error and nothing else.
const noKinds = () => new SubscriptionError("kinds= is not supported by this agent");

/** The chat selector validator for an agent with these capabilities. `channel`
 *  is always required; `from_users` always optional; `mentions`/`thread_reply`
 *  and `kinds` only where the agent can supply them, and named when it cannot. */
export function makeValidateSelector(caps: SelectorCaps = {}): (selector: Record<string, unknown>) => void {
  return selector => {
    // An unsupported audience key is named before the generic unknown-key check,
    // so a non-supporting agent refuses it by name, not as "invalid selector".
    for (const key of ["mentions", "thread_reply"] as const) {
      if (Object.hasOwn(selector, key) && !caps[key]) throw Error(`${AUDIENCE_LABEL[key]}= is not supported by this agent`);
    }
    if (Object.hasOwn(selector, "kinds") && !caps.kinds) throw noKinds();
    const allowed = new Set(["channel", "from_users", ...(caps.mentions ? ["mentions"] : []), ...(caps.thread_reply ? ["thread_reply"] : []), ...(caps.kinds ? ["kinds"] : [])]);
    for (const key of Object.keys(selector)) if (!allowed.has(key)) throw Error("invalid selector");
    if (typeof selector.channel !== "string" || !selector.channel || selector.channel.length > 256 || /[\x00-\x20\x7f]/.test(selector.channel)) throw Error("invalid channel");
    if (selector.from_users !== undefined && !validAuthors(selector.from_users)) throw Error("invalid authors");
    for (const key of ["mentions", "thread_reply"] as const) {
      if (selector[key] !== undefined && !validAudience(selector[key])) throw Error(`invalid ${AUDIENCE_LABEL[key]}`);
    }
    if (selector.kinds !== undefined && !(Array.isArray(selector.kinds) && selector.kinds.length > 0 && selector.kinds.every(k => caps.kinds!.includes(k)))) throw Error("invalid kinds");
  };
}

/** The legacy channel/from_users validator, for callers with no audience selectors. */
export const validateSelector = makeValidateSelector();

/** Each kind once, in KINDS' order, so that one choice is stored in one form.
 *  An unknown kind stays in, for the validator to refuse. */
const rank = (kind: string) => (KINDS as readonly string[]).indexOf(kind);
const inOrder = (kinds: string[]) => [...new Set(kinds)].sort((a, b) => rank(a) - rank(b));

export class ChatPort implements Port {
  deadline = Infinity;
  constructor(readonly bus: Bus, readonly source: string) {}
  operation() {
    const timeout = Math.min(1000, this.deadline - Date.now());
    if (timeout <= 0) throw new SubscriptionError("admission_unavailable");
    return { timeout };
  }
  async admits(who: string, target: string) {
    try { return await this.bus.maySend(who, target, this.operation()) ? "yes" as const : "no" as const; }
    catch (e) { return e instanceof BusError && e.status === 404 ? "no" as const : "unavailable" as const; }
  }
  async kind(target: string) {
    try { return (await this.bus.request("GET", "/lookup", undefined, { ...this.operation(), query: { name: target } })).kind; }
    catch { return undefined; }
  }
  async load(): Promise<Map<string, unknown>> {
    const kv = this.bus.record(this.source).kv;
    const listing = await kv.list(this.operation());
    const rows = new Map<string, unknown>();
    for (const [kind, items] of Object.entries(listing)) {
      if (!Array.isArray(items)) throw Error("unsupported subscription state: listing");
      for (const item of items) {
        const name = item?.name;
        // These string keys belong to the current chat history/reply router,
        // and catchup to the Slack catch-up's marks.
        if (kind === "string" && typeof name === "string" &&
            (["reply_routes", "offset", "chats", "users", "catchup"].includes(name) || /^seen:-?[0-9]+$/.test(name))) continue;
        // Set aside for what an agent writes on its own page. No agent writes it
        // yet: one that does can then be put back to a version that knows the key.
        if (kind === "json" && name === "notices") continue;
        if (kind !== "json" || typeof name !== "string" || !/^sub\.[0-9a-f]{12}$/.test(name))
          throw Error("unsupported subscription state: key");
        try {
          const value = (await kv.get("json", name, this.operation())).value;
          if (!value || typeof value !== "object" || Array.isArray(value) || value instanceof Uint8Array || Object.keys(value).sort().join() !== FIELDS || value.id !== name.slice(4))
            throw Error("unsupported subscription state: row");
          rows.set(name, value);
        } catch (e) { if (!(e instanceof KVNotFound)) throw e; }
      }
    }
    return rows;
  }
  async create(key: string, row: Row) {
    try { await this.bus.record(this.source).kv.set("json", key, row as any, { ...this.operation(), mode: "add" }); return true; }
    catch (e) { if (e instanceof BusError && e.status === 412) return false; throw e; }
  }
  remove(key: string) { return this.bus.record(this.source).kv.delete("json", key, this.operation()); }
  async counts(key: string, sent: number, dropped: number) {
    const kv = this.bus.record(this.source).kv;
    // All local subscription operations share ChatSubscriptions' turn. Do not
    // create a row removed by an external operator between load and counters.
    await kv.get("json", key, this.operation());
    await kv.jsonApply(key, [{ op: "set", key: "sent", value: sent }, { op: "set", key: "dropped", value: dropped }], this.operation());
  }
  async send(target: string, body: string, options: { topic?: string; tag?: string; deadline?: number }) {
    try {
      // No wait: this is a forward, not a call expecting a reply. The real
      // daemon refuses an explicit zero wait too (B.29's adapter regression).
      await this.bus.send(target, body, { ...this.operation(), topic: options.topic, tag: options.tag });
      return "ok" as const;
    } catch (e) {
      return e instanceof BusError && e.status >= 400 && e.status < 500 ? "refused" as const : "unknown" as const;
    }
  }
}

export type ChatOptions = {
  resolve: (channel: string) => Promise<string | undefined>;
  warning: (code: WarningCode, id?: string) => void;
  /** How the tag of a copy names its channel; by the id when absent. */
  tag?: (channel: string) => string;
  /** The audience selectors this agent supplies facts for, and the kinds it
   *  delivers; absent means no such selector. */
  selectors?: SelectorCaps;
};
/** What is delivered, a message unless `kind` says otherwise, and the facts an
 *  audience selector matches against, supplied by the delivering agent.
 *  `parents` is a lazy, memoized supplier: it is asked only when a row
 *  for this channel carries a thread_reply selector, so a channel with none
 *  never pays for a parent lookup. undefined from it means the parent could not
 *  be learned (no match, counted by the agent), never a guess. */
export type DeliveryFacts = { kind?: Kind; mentioned?: string[]; parents?: () => Promise<string[] | undefined> };
export class ChatSubscriptions {
  readonly engine: Subscriptions;
  private readonly validate: (selector: Record<string, unknown>) => void;
  private tail: Promise<unknown> = Promise.resolve();
  constructor(readonly port: ChatPort, private options: ChatOptions) {
    this.validate = makeValidateSelector(options.selectors);
    this.engine = new Subscriptions(port, port.source, {
      validateSelector: this.validate,
      // Generic over both audience selectors: channel, kind and from= AND the OR
      // of mentions and thread-reply. A row only carries a key its agent
      // supports, so this stays inert for agents that supply no such facts.
      selectorMatches: (selector, event) => {
        if (!(Array.isArray(event.channels) && event.channels.includes(selector.channel))) return false;
        if (!(Array.isArray(selector.kinds) ? selector.kinds : ["messages"]).includes(event.kind)) return false;
        if (Array.isArray(selector.from_users) && selector.from_users.length > 0 && !selector.from_users.includes(event.author)) return false;
        const mentions = Array.isArray(selector.mentions) && selector.mentions.length > 0 ? (selector.mentions as string[]) : undefined;
        const threads = Array.isArray(selector.thread_reply) && selector.thread_reply.length > 0 ? (selector.thread_reply as string[]) : undefined;
        if (!mentions && !threads) return true;
        const mentioned = Array.isArray(event.mentioned) ? (event.mentioned as string[]) : [];
        const parents = Array.isArray(event.parent_authors) ? (event.parent_authors as string[]) : [];
        return Boolean((mentions && mentions.some(id => mentioned.includes(id))) || (threads && threads.some(id => parents.includes(id))));
      },
      warning: options.warning,
    });
  }
  // Socket events and bus calls can overlap. Serialize the engine's full
  // load/operation/counter cycle so delete cannot race a counter write.
  private run<T>(fn: () => Promise<T> | T, deadline = Date.now() + 15_000): Promise<T> {
    const next = this.tail.then(async () => {
      this.port.deadline = deadline;
      await this.engine.reload(); // Validate storage before calls or forwarding.
      return fn();
    });
    this.tail = next.catch(() => {});
    return next;
  }
  ready() { return this.run(() => undefined); }
  add(caller: Caller, channel: string, target: string, filter = "", from_users?: string[], mentions?: string[], thread_reply?: string[], kinds?: string[]) {
    // Messages alone need no word. An empty list is no choice, so it stays in, to be refused.
    const only = kinds && inOrder(kinds);
    const selector = { channel, ...(from_users?.length ? { from_users } : {}), ...(mentions?.length ? { mentions } : {}), ...(thread_reply?.length ? { thread_reply } : {}), ...(only && String(only) !== "messages" ? { kinds: only } : {}) };
    // Validate here too: the engine masks a validator message as invalid_selector,
    // so a by-name refusal (an unsupported audience selector) must surface first,
    // as a rejection so callers handle it like any other add failure.
    try {
      this.validate(selector);
      // Taken for a filter, it would wait for those very words and never say so. Only a new subscription is
      // refused: a stored one would turn damaged, and its creator could neither see nor delete it.
      if (!this.options.selectors?.kinds && /^\s*kinds=/i.test(filter)) throw noKinds();
    } catch (e) { return Promise.reject(e); }
    return this.run(() => this.engine.add(caller, target, selector, filter));
  }
  list(caller: Caller) { return this.run(() => this.engine.list(caller)); }
  /** Every channel a subscription names, resolved to its provider id, with the
   *  author ids its thread-reply= rows watch there. A selector that does not
   *  resolve is left out. */
  channels(): Promise<Map<string, string[]>> {
    return this.run(async () => {
      const rows = this.engine.list({ from: this.port.source, roles: ["owner"] });
      const out = new Map<string, string[]>();
      for (const r of rows) {
        if (!("selector" in r)) continue;
        const selector = r.selector as Record<string, unknown>;
        let id: string | undefined;
        try { id = await this.options.resolve(String(selector.channel)); } catch { continue; }
        if (!id) continue;
        const watched = out.get(id) ?? [];
        for (const a of Array.isArray(selector.thread_reply) ? selector.thread_reply : []) if (typeof a === "string" && !watched.includes(a)) watched.push(a);
        out.set(id, watched);
      }
      return out;
    });
  }
  delete(caller: Caller, id: string) { return this.run(() => this.engine.delete(caller, id)); }
  deliver(channel: string, author: string, text: string, body: string, topic: string, facts: DeliveryFacts = {}) {
    return this.run(async () => {
      // Internal enumeration supplies selector resolution, never user-facing
      // visibility. A user's list always uses their authenticated caller.
      const rows = this.engine.list({ from: this.port.source, roles: ["owner"] });
      const channels: string[] = [];
      for (const selector of new Set(rows.flatMap(r => "selector" in r ? [String(r.selector.channel)] : []))) {
        try { if (await this.options.resolve(selector) === channel) channels.push(selector); }
        catch { /* one unresolved provider selector cannot stop the others */ }
      }
      // Ask for parent authors only when a row for this channel needs them.
      const needParents = !!facts.parents && rows.some(r => "selector" in r && channels.includes(String(r.selector.channel)) &&
        Array.isArray((r.selector as Record<string, unknown>).thread_reply) && ((r.selector as Record<string, unknown>).thread_reply as unknown[]).length > 0);
      const parent_authors = needParents ? (await facts.parents!()) ?? [] : [];
      return this.engine.deliver({ channels, author, kind: facts.kind ?? "messages", mentioned: facts.mentioned ?? [], parent_authors }, text, body, { topic, tag: this.options.tag?.(channel) ?? channel, deadline: this.port.deadline });
    });
  }
  close() { this.engine.close(); }
}

export function subscriptionList(rows: Awaited<ReturnType<ChatSubscriptions["list"]>>) {
  const named = (sel: Record<string, unknown>, key: "mentions" | "thread_reply" | "kinds", label: string) =>
    Array.isArray(sel[key]) && (sel[key] as unknown[]).length ? ` ${label}=${(sel[key] as string[]).join(",")}` : "";
  const text = rows.map(r => "selector" in r
    ? `${r.id} ${r.selector.channel} ${r.target}${Array.isArray(r.selector.from_users) && r.selector.from_users.length ? ` from=${r.selector.from_users.join(",")}` : ""}${named(r.selector, "mentions", "mentions")}${named(r.selector, "thread_reply", "thread-reply")}${named(r.selector, "kinds", "kinds")} filter=${JSON.stringify(r.filter)} by=${r.created_by} at=${r.created_at} sent=${r.sent} dropped=${r.dropped}${r.reason ? ` reason=${r.reason}` : ""}`
    : `${r.id} reason=${r.reason}`).join("\n") || "(no subscriptions)";
  return { ok: true as const, text, fields: { subs: rows } };
}
