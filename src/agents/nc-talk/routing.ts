// Which session hears a message (docs/agents/nc-talk.md#reply-routing). The order is the shared router's:
// a Reply to a session's post, a leading tag, subscriptions, the conversation's route, the default one.
//
// A Talk account sees everything said in its conversations, so the router gets only what is meant for
// the agent: a one-to-one message, a mention of the account, or a Reply to a post it knows. The rest
// is for subscriptions alone and is never answered.
import { own } from "../shared/own.ts";
import { Router, type Config, type Incoming, type RefusedReply, type RouterDeps } from "../shared/router.ts";
import { indented, plainName, type TalkMessage } from "./message.ts";
import type { Room } from "./receive.ts";

/** What a session hears of a refused reply to its post; the reply's own text is never in it. */
export function refusedNotice(r: RefusedReply<string>): string {
  const left = r.left_out > 0 ? ` Left out since the last notice: ${r.left_out}.` : "";
  return `Refused a reply to your post, nothing was routed: conversation #${r.chat}, message ${r.message.message_id}, sender ${r.message.from_id ?? "unknown"}, name "${plainName(r.message.name)}" (chosen by the sender), reason: ${r.reason}.${left}`;
}

const hourMs = 60 * 60_000;

/** The router's stored posts, "<conversation>:<message>", as far as `active` and `postedBy` need them. */
type Posts = Record<string, { to: string; until: number }>;
type Deps = Omit<RouterDeps<string>, "fallback" | "platform" | "refusedNotice" | "refusedAnswer"> & {
  /** Give the message to the matching subscriptions; true when there was one. */
  forward: (m: TalkMessage, room: Room) => Promise<boolean>;
};

export class TalkRouter extends Router<string> {
  // The router's fallback gets back the very object `event` gave it.
  private readonly origin: WeakMap<Incoming<string>, { m: TalkMessage; room: Room }>;
  private readonly stored: { posts: Posts };
  /** When strangers in a conversation may next be told of a changed post. Only one that is open to everybody
   *  gets in here, so the Configuration bounds it. */
  private readonly tellAgain = new Map<string, number>();
  constructor(private readonly talk: Deps) {
    const origin = new WeakMap<Incoming<string>, { m: TalkMessage; room: Room }>(), stored: { posts: Posts } = { posts: {} };
    super({
      ...talk, platform: { label: "Talk", name: "Talk", topic: "nc-talk-router" }, refusedNotice,
      fallback: async message => { const o = origin.get(message); return o ? talk.forward(o.m, o.room) : false; },
      get: async () => {
        const raw = await talk.get();
        try { stored.posts = JSON.parse(raw ?? "{}")?.messages ?? {}; } catch { /* the router says so */ }
        return raw;
      },
      set: async state => { stored.posts = state.messages; await talk.set(state); },
    });
    this.origin = origin;
    this.stored = stored;
  }

  /** The conversations where a session's post can still be replied to. The agent's own notices ("we do not
   *  know you") are no such posts, so a stranger cannot bring a conversation into use. */
  active(): string[] {
    const now = Date.now();
    return [...new Set(Object.entries(this.stored.posts).filter(([, post]) => post?.until > now).map(([key]) => key.split(":")[0]!))];
  }

  /** Whether that session posted the message, as long as a Reply to it still finds the way. The server cannot say:
   *  there every post is the account's. */
  postedBy(session: string, token: string, message: string): boolean {
    const post = own(this.stored.posts, `${token}:${message}`);
    return post?.to === session && post.until > Date.now();
  }

  /** One ordinary message of another person. A failure is thrown, and the receiver tries again. */
  async event(m: TalkMessage, room: Room, snapshot?: Config): Promise<void> {
    const config = snapshot ?? await this.talk.config();
    const chat = own(config.chats, room.token);
    if (chat?.handler === "drop") return;
    const replied = m.reply_to !== undefined && this.mapped(room.token, m.reply_to);
    const addressed = room.type === 1 || m.mentioned || replied;
    const listed = own(config.users, m.person) !== undefined;
    const open = chat?.anyone === true;
    if (!addressed || !listed) {
      // Somebody not listed cannot pick a session, but subscriptions carry everybody's messages.
      const taken = !(addressed && open && replied) && await this.talk.forward(m, room);
      if (taken || !addressed) return;
      // A bot never picks a session. Guests and people of other servers do only where anyone may; elsewhere
      // they get no answer, since a guest has a new id on every visit and the hourly notice would not hold.
      if (m.kind === "bots" || (!open && m.kind !== "users")) return;
    }
    // A session's post can be changed by a moderator as well, and then the answer is not to what it asked.
    if (replied && m.reply_changed && (listed || open)) {
      if (!listed) {
        // Once an hour in that conversation, not per person: a guest has a new id on every visit.
        if (Date.now() < (this.tellAgain.get(room.token) ?? 0)) return;
        this.tellAgain.set(room.token, Date.now() + hourMs);
      }
      this.talk.log(`warning: a reply by ${m.person} in #${room.token} was not passed on: somebody else changed message ${m.reply_to}`);
      await this.talk.tell(room.token, m.id, `somebody else changed the message you replied to, so your reply was not passed on${listed ? "; use #tag" : ""}`);
      return;
    }
    const message: Incoming<string> = {
      message_id: m.id, from_id: m.person, name: m.name, date: m.date,
      // A stranger's further lines are indented, so none can look like a "[person (Talk)]" line.
      text: listed ? m.plain : indented(m.plain), ...(m.reply_to ? { reply_to: m.reply_to } : {}),
    };
    this.origin.set(message, { m, room });
    await this.incoming(message, room.token, room.title, config);
  }
}
