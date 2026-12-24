// A fake Nextcloud with Talk for the tests. Its answers copy those of a real server (Nextcloud 35.0.4,
// Talk 25.0.10); shape.ts states the points that matter and can be run against either.
import type { Login } from "./talkapi.ts";

type Row = Record<string, any> & { id: number; timestamp: number; systemMessage: string };
export type FakeRoom = { token: string; type: number; name: string; members: string[]; messages: Row[]; activity: number; lobby?: boolean; readOnly?: boolean; sensitive?: boolean; remoteServer?: string };
export type Seen = { method: string; path: string; params: Record<string, string>; user?: string; agent?: string };
/** An answer in place of the server's own, for the requests it matches. */
export type Rule = { method?: string; path: RegExp; times?: number; answer: (seen: Seen) => Response | Promise<Response> };
type Say = { replyTo?: number; at?: number; kind?: string; name?: string; parameters?: Record<string, unknown>; system?: string; type?: string; hidden?: boolean; editedBy?: string; unnoticed?: boolean };

let secrets = 0;
/** The same account after its Secret was changed: another password, or perhaps only a comment line. */
export const changed = (login: Login, password = login.password): Login => ({ ...login, password, secret_sha: `sum ${++secrets}` });
export const ocs = (status: number, data: unknown, headers: Record<string, string> = {}): Response =>
  Response.json({ ocs: { meta: { status: status < 400 ? "ok" : "failure", statuscode: status, message: "" }, data } }, { status, headers });

export class FakeTalk {
  readonly accounts = new Map<string, { password: string; name: string }>();
  readonly rooms = new Map<string, FakeRoom>();
  readonly requests: Seen[] = [];
  rules: Rule[] = [];
  /** Added to the server's clock, in seconds. */
  ahead = 0;
  /** Long polls held now, and the most at any one time. */
  held = 0;
  mostHeld = 0;
  /** The id of the newest message. */
  ids = 100;
  /** For so long the server remembers of each conversation the last id after which it had nothing. Meanwhile it
   *  answers for that very id without a look, and only an added reaction does not make it forget. */
  memoryMs = 30_000;
  private readonly nothingAfter = new Map<string, { id: number; until: number }>();
  private waiting = new Set<() => void>();
  /** Messages the server counts and does not give, such as an expired one. */
  private hidden = new Set<number>();
  private readonly server = Bun.serve({ hostname: "127.0.0.1", port: 0, idleTimeout: 120, fetch: r => this.answer(r) });
  readonly url = `http://127.0.0.1:${this.server.port}`;

  now(): number { return Math.floor(Date.now() / 1000) + this.ahead; }
  stop(): void { for (const wake of this.waiting) wake(); this.server.stop(true); }
  account(id: string, name = id, password = `pass-${id}`): Login { this.accounts.set(id, { password, name }); return { server: this.url, user: id, password, secret_sha: `sum of ${id}:${password}` }; }
  room(token: string, members: string[], type = 2, name = `Room ${token}`): FakeRoom {
    const room = { token, type, name, members, messages: [], activity: this.now() };
    this.rooms.set(token, room);
    return room;
  }
  asked(path: RegExp, method = "GET"): Seen[] { return this.requests.filter(r => r.method === method && path.test(r.path)); }

  /** Write a message as `who` would in the app; `@id` and `@all` become placeholders there. */
  say(token: string, who: string, text: string, o: Say = {}): Row {
    const room = this.rooms.get(token)!, parameters: Record<string, unknown> = { ...o.parameters };
    let message = text;
    if (!o.parameters && !o.system) {
      let n = 0;
      for (const id of this.accounts.keys()) if (message.includes(`@${id}`)) {
        const key = `mention-user${++n}`;
        parameters[key] = { type: "user", id, name: this.accounts.get(id)!.name, "mention-id": id };
        message = message.replaceAll(new RegExp(`@${id}(?![\\w.-])`, "g"), `{${key}}`);
      }
      if (/@all\b/.test(message)) {
        parameters["mention-call1"] = { type: "call", id: token, name: room.name, "mention-id": "all", "call-type": "group" };
        message = message.replace(/@all\b/g, "{mention-call1}");
      }
    }
    const parent = o.replyTo === undefined ? undefined : room.messages.find(m => m.id === o.replyTo), id = ++this.ids;
    const row: Row = {
      id, token, actorType: o.kind ?? "users", actorId: who, actorDisplayName: o.name ?? this.accounts.get(who)?.name ?? "", timestamp: o.at ?? this.now(),
      message, messageParameters: Object.keys(parameters).length ? parameters : [], systemMessage: o.system ?? "", messageType: o.type ?? (o.system ? "system" : "comment"),
      isReplyable: !o.system, referenceId: "", reactions: {}, expirationTimestamp: 0, markdown: true, threadId: parent?.threadId ?? id,
      ...(o.editedBy ? this.editor(o.editedBy) : {}),
    };
    // A row shows the message it belongs to as that is now, not as it was.
    if (parent) Object.defineProperty(row, "parent", { enumerable: true, get: () => { const { parent: _, ...now } = parent; return now; } });
    room.messages.push(row);
    if (o.hidden) this.hidden.add(id);
    // The list notices ordinary messages only.
    if (!o.system) room.activity = Math.max(room.activity, row.timestamp);
    if (!o.unnoticed) { this.nothingAfter.delete(token); for (const wake of [...this.waiting]) wake(); }
    return row;
  }
  private person(id: string) { return { type: "user", id, name: this.accounts.get(id)?.name ?? id }; }
  /** What Talk notes of itself: `who` did something, to the message `on` when it is about one. */
  note(token: string, who: string, system: string, on?: number, o: Say = {}): Row {
    return this.say(token, who, "{actor} did something", { system, replyTo: on, parameters: { actor: this.person(who) }, ...o });
  }
  private editor(id: string) { return { lastEditActorType: "users", lastEditActorId: id, lastEditActorDisplayName: this.accounts.get(id)?.name ?? id, lastEditTimestamp: this.now() }; }
  /** Change a message, one's own or as a moderator another's: it keeps its author, and a system message says so. */
  edit(token: string, id: number, who: string, message: string): void {
    const row = this.rooms.get(token)!.messages.find(m => m.id === id)!;
    Object.assign(row, { message, ...this.editor(who) });
    this.note(token, who, "message_edited", id);
  }
  /** Delete a message, one's own or as a moderator another's: it stays as a row of another kind, and a system message says so. */
  remove(token: string, id: number, who?: string): void {
    const row = this.rooms.get(token)!.messages.find(m => m.id === id)!;
    Object.assign(row, { message: "Message deleted by author", messageParameters: {}, messageType: "comment_deleted", isReplyable: false, deleted: true });
    this.note(token, who ?? row.actorId, "message_deleted", id);
  }
  /** React to a message. A poll that is held does not notice it until the server forgets or another row comes. */
  react(token: string, id: number, who: string, emoji: string): Row {
    const row = this.note(token, who, "reaction", id, { parameters: {}, unnoticed: true });
    return Object.assign(row, { message: emoji });
  }
  /** Take a reaction back: its row turns into another kind, and a further one names the message, not the emoji. */
  unreact(token: string, id: number, who: string, emoji: string): Row {
    const row = this.rooms.get(token)!.messages.findLast(m => m.systemMessage === "reaction" && m.parent?.id === id && m.actorId === who && m.message === emoji)!;
    Object.assign(row, { message: "Reaction deleted by author", systemMessage: "reaction_deleted" });
    return this.note(token, who, "reaction_revoked", id);
  }
  /** `by` adds these people or removes them, one row each; oneself is joining or leaving. */
  people(token: string, by: string, how: "added" | "removed", ...who: string[]): void {
    const room = this.rooms.get(token)!;
    for (const id of who) {
      room.members = [...room.members.filter(m => m !== id), ...(how === "added" ? [id] : [])];
      this.note(token, by, `user_${how}`, undefined, { parameters: { actor: this.person(by), user: this.person(id) } });
    }
  }

  private view(room: FakeRoom, me: string): Record<string, unknown> {
    const last = room.messages.findLast(m => m.systemMessage === "");
    const other = room.type === 1 ? room.members.find(m => m !== me) : undefined;
    return {
      id: 1, token: room.token, type: room.type, name: room.name, displayName: other ? this.accounts.get(other)?.name ?? other : room.name, description: "",
      actorType: "users", actorId: me, attendeeId: 1, participantType: 3, readOnly: room.readOnly ? 1 : 0, lobbyState: room.lobby ? 1 : 0,
      lastActivity: room.activity, lastMessage: last && !room.lobby && !room.sensitive ? last : [], unreadMessages: 0, isArchived: false, objectType: "", objectId: "", ...(room.remoteServer ? { remoteServer: room.remoteServer, remoteToken: room.token } : {}),
    };
  }

  private async answer(r: Request): Promise<Response> {
    const url = new URL(r.url), params = Object.fromEntries(url.searchParams);
    if (r.method !== "GET") for (const [k, v] of new URLSearchParams(await r.text())) params[k] = v;
    const basic = Buffer.from((r.headers.get("authorization") ?? "").replace(/^Basic /, ""), "base64").toString(), colon = basic.indexOf(":");
    const user = basic.slice(0, Math.max(0, colon)), password = basic.slice(colon + 1);
    const seen: Seen = { method: r.method, path: url.pathname, params, user, agent: r.headers.get("user-agent") ?? "" };
    this.requests.push(seen);
    const rule = this.rules.find(x => (x.method ?? r.method) === r.method && x.path.test(url.pathname) && (x.times === undefined || x.times-- > 0));
    if (rule) return rule.answer(seen);
    if (r.headers.get("ocs-apirequest") !== "true") return ocs(412, { message: "CSRF check failed" });
    if (!user || this.accounts.get(user)?.password !== password) return ocs(401, []);
    const path = url.pathname.replace(/^\/ocs\/v2\.php/, "");
    if (path === "/cloud/user") return ocs(200, { id: user, enabled: true, displayname: this.accounts.get(user)!.name, "display-name": this.accounts.get(user)!.name });
    if (path === "/cloud/capabilities") return ocs(200, { version: { string: "35.0.4" }, capabilities: { spreed: { features: ["chat-v2"], config: { chat: { "max-length": 32000 } }, version: "25.0.10" } } });
    if (path === "/apps/spreed/api/v4/room") return this.list(user, Number(params.modifiedSince ?? 0));
    const [, kind, token, rest] = /^\/apps\/spreed\/api\/(v4\/room|v1\/chat|v1\/reaction)\/([a-z0-9]{4,30})(?:\/(\w+))?$/.exec(path) ?? [];
    const room = token === undefined ? undefined : this.rooms.get(token);
    if (!room || !room.members.includes(user)) return ocs(404, token === undefined ? [] : null);
    if (kind === "v4/room") return rest === "participants" ? ocs(200, room.members.map((id, i) => ({ attendeeId: i + 1, actorType: "users", actorId: id, displayName: this.accounts.get(id)?.name ?? id, participantType: i === 0 ? 1 : 3, sessionIds: [], inCall: 0 }))) : ocs(404, []);
    if (room.lobby) return ocs(412, null);
    if (rest === undefined) return r.method === "POST" ? this.post(room, user, params) : this.chat(room, params, r.signal);
    if (room.readOnly) return ocs(403, null);
    const row = room.messages.find(m => m.id === Number(rest));
    return kind === "v1/reaction" ? this.reaction(room, user, row, params.reaction ?? "") : this.change(room, user, row, r.method === "DELETE" ? undefined : params.message ?? "");
  }

  /** Change one message to `text`, or delete it without one, as far as the account may. */
  private change(room: FakeRoom, user: string, row: Row | undefined, text: string | undefined): Response {
    if (!row) return ocs(404, { error: "message" });
    // A moderator, here the first member, may change everybody's messages, except in a one-to-one conversation.
    if (row.actorId !== user && (room.type === 1 || room.members[0] !== user)) return ocs(403, { error: "permission" });
    if (row.messageType !== "comment") return ocs(405, { error: "message" });
    if (text === undefined) this.remove(room.token, row.id, user);
    else {
      if (row.timestamp < this.now() - 24 * 3600) return ocs(400, { error: "age" });
      if (text.trim() === "") return ocs(400, { error: "message" });
      if ([...text].length > 32000) return ocs(413, { error: "message" });
      this.edit(room.token, row.id, user, text);
    }
    return ocs(200, room.messages.at(-1));
  }

  /** React to one message. The answer has everybody's reactions to it, and a refusal does not say why. */
  private reaction(room: FakeRoom, user: string, row: Row | undefined, emoji: string): Response {
    if (!row) return ocs(404, null);
    if (row.messageType !== "comment" || !/^\p{RGI_Emoji}$/v.test(emoji)) return ocs(400, null);
    const all = () => room.messages.filter(m => m.systemMessage === "reaction" && m.parent?.id === row.id), again = all().some(m => m.actorId === user && m.message === emoji);
    if (!again) this.react(room.token, row.id, user, emoji);
    return ocs(again ? 200 : 201, Object.groupBy(all(), m => m.message));
  }

  private list(user: string, since: number): Response {
    const mine = [...this.rooms.values()].filter(x => x.members.includes(user) && x.activity >= since);
    return ocs(200, mine.map(x => this.view(x, user)), { "X-Nextcloud-Talk-Modified-Before": String(this.now()), "X-Nextcloud-Talk-Hash": "fake" });
  }

  private post(room: FakeRoom, user: string, p: Record<string, string>): Response {
    if (room.readOnly) return ocs(403, null);
    if ((p.message ?? "").trim() === "") return ocs(400, { error: "message" });
    if ([...p.message!].length > 32000) return ocs(413, { error: "message" });
    const replyTo = Number(p.replyTo ?? 0) || undefined;
    if (replyTo !== undefined && !room.messages.find(m => m.id === replyTo)?.isReplyable) return ocs(400, { error: "reply-to" });
    return ocs(201, this.say(room.token, user, p.message!, { replyTo }));
  }

  private async chat(room: FakeRoom, p: Record<string, string>, signal: AbortSignal): Promise<Response> {
    const from = Number(p.lastKnownMessageId ?? 0), limit = Math.min(200, Math.max(1, Number(p.limit ?? 100))), future = p.lookIntoFuture === "1";
    const pick = (): Row[] => {
      if (!future) return room.messages.filter(m => from === 0 || m.id < from).reverse().slice(0, limit);
      const known = this.nothingAfter.get(room.token);
      if (known?.id === from && Date.now() < known.until) return [];
      const rows = room.messages.filter(m => m.id > from).slice(0, limit);
      if (rows.length === 0) this.nothingAfter.set(room.token, { id: from, until: Date.now() + this.memoryMs });
      return rows;
    };
    const waitS = Math.min(30, Number(p.timeout ?? 30));
    let rows = pick();
    if (rows.length === 0 && future && waitS > 0) {
      const until = Date.now() + waitS * 1000;
      this.held++; this.mostHeld = Math.max(this.mostHeld, this.held);
      while (rows.length === 0 && Date.now() < until && !signal.aborted) {
        await new Promise<void>(done => {
          const wake = () => { clearTimeout(timer); this.waiting.delete(wake); signal.removeEventListener("abort", wake); done(); };
          const timer = setTimeout(wake, Math.min(until, this.nothingAfter.get(room.token)?.until ?? until) - Date.now());
          this.waiting.add(wake);
          signal.addEventListener("abort", wake);
        });
        rows = pick();
      }
      this.held--;
    }
    if (rows.length === 0) return new Response(null, { status: 304 });
    // A page is `limit` messages less the hidden ones, so a short page is not the last one.
    return ocs(200, rows.filter(m => !this.hidden.has(m.id)), { "X-Chat-Last-Given": String(rows.at(-1)!.id), "X-Chat-Last-Common-Read": "0" });
  }
}
