// One parser for both call forms (Plans/R1.0-Release/done/telegram/README.md
// § methods): the text form and the JSON form parse to the same call, and
// anything unknown or malformed is `help` — never a guess.
//
// Text: prefix tokens (method, chat, id, …) are separated by any whitespace,
// and a tail — a post's text, an edit's text, a filter — is the original
// bytes from where it starts to the end, spaces, tabs and newlines kept.
// On `post` and `read` the chat is optional: the first word is a chat only
// when it starts with `#` or `@` or is an integer; otherwise the whole tail
// is the text and the destination is the declared default (TG.3). JSON: a
// field that is absent takes its default; one that is present but of the
// wrong type or value is no call at all, so a bad limit is never silently
// dropped.

export type Call =
  | { method: "post"; channel?: string; text: string; reply_to?: string; buttons?: Button[][] }
  | { method: "read"; channel?: string; limit: number }
  | { method: "channels"; filter?: string }
  | { method: "channel"; channel: string }
  | { method: "users"; filter?: string }
  | { method: "user"; who: string }
  | { method: "react"; channel: string; id: string; emoji: string }
  | { method: "edit"; channel: string; id: string; text: string }
  | { method: "delete"; channel: string; id: string }
  | { method: "sub.list" }
  | { method: "sub.add"; channel: string; target: string; filter?: string }
  | { method: "sub.delete"; id: string }
  | { method: "whoami" }
  | { method: "refused" }
  | { method: "help"; why?: string };

export const helpCall: Call = { method: "help" };

/** One inline button of a post: its label and the data a press sends back. */
export type Button = { text: string; data: string };

/** The bounds on `post`'s buttons (docs/agents/telegram.md § buttons): Telegram's own
 *  1–64 bytes of callback data, distinct within a post so a press names one button; ours
 *  on the label, the row and the total. */
export const buttonLimits = { dataBytes: 64, textChars: 64, perRow: 8, total: 16 } as const;

/** The buttons of a JSON post, or why they are refused. */
export function parseButtons(v: unknown): Button[][] | string {
  if (!Array.isArray(v) || v.length === 0) return "buttons takes a non-empty list of rows";
  const seen = new Set<string>();
  let total = 0;
  const rows: Button[][] = [];
  for (const row of v) {
    if (!Array.isArray(row) || row.length === 0) return "each buttons row is a non-empty list";
    if (row.length > buttonLimits.perRow) return `a buttons row holds at most ${buttonLimits.perRow} buttons`;
    const out: Button[] = [];
    for (const b of row) {
      if (!b || typeof b !== "object" || Array.isArray(b)) return "each button is an object with text and data";
      const extra = Object.keys(b).find(k => k !== "text" && k !== "data");
      if (extra !== undefined) return `a button takes no "${extra}"`;
      const { text, data } = b as Record<string, unknown>;
      if (typeof text !== "string" || text.trim() === "" || /[\r\n]/.test(text) || [...text].length > buttonLimits.textChars) return `a button's text is 1-${buttonLimits.textChars} characters on one line`;
      if (typeof data !== "string" || data === "" || Buffer.byteLength(data) > buttonLimits.dataBytes) return `a button's data is 1-${buttonLimits.dataBytes} bytes`;
      if (seen.has(data)) return "each button's data is distinct within the post";
      seen.add(data);
      out.push({ text, data });
    }
    total += out.length;
    if (total > buttonLimits.total) return `a post holds at most ${buttonLimits.total} buttons`;
    rows.push(out);
  }
  return rows;
}

/** The documented bound on `read` (README § methods). */
export const maxLimit = 200;

/** A chat names itself: `#alias`, `@alias`, or a numeric chat id. Anything
 *  else in the first position of `post`/`read` is the text, not the chat. */
export function isChat(word: string | undefined): boolean {
  return word !== undefined && (word.startsWith("#") || word.startsWith("@") || /^-?\d+$/.test(word));
}

/** The methods the parser accepts, for the test that keeps help and the
 *  parser listing the same set (tg1-review P3-2). */
export const methods = ["post", "read", "channels", "channel", "users", "user", "react", "edit", "delete", "sub add", "sub list", "sub delete", "whoami", "refused", "help"] as const;

/** The keys each JSON method takes, besides "method" — the same keyword
 *  Slack's table uses, with the destination spelled channel (tg5: a JSON
 *  key the method does not take is refused by name, never ignored). */
export const KEYS: Record<string, string[]> = {
  help: [], whoami: [], refused: [], "sub.list": [],
  post: ["channel", "text", "reply_to", "buttons"],
  read: ["channel", "limit"],
  "sub.add": ["channel", "target", "filter"],
  "sub.delete": ["id"],
  channels: ["filter"], users: ["filter"], user: ["who"], channel: ["channel"],
  react: ["channel", "id", "emoji"], edit: ["channel", "id", "text"], delete: ["channel", "id"],
};

/** Parse one call body: the shared entry for the text and JSON forms. */
export function parseCall(body: string): Call {
  const trimmed = body.trim();
  if (trimmed === "") return helpCall;
  if (trimmed.startsWith("{")) return fromJSON(trimmed);
  return fromText(body);
}

/** A field's verdict: absent, its value, or invalid. */
const BAD = Symbol("invalid");
type Field<T> = T | undefined | typeof BAD;

function fromJSON(body: string): Call {
  let p: any;
  try {
    p = JSON.parse(body);
  } catch {
    return helpCall;
  }
  if (!p || typeof p !== "object" || Array.isArray(p) || typeof p.method !== "string") return helpCall;
  const has = (k: string) => Object.prototype.hasOwnProperty.call(p, k) && p[k] !== undefined;
  const str = (k: string): Field<string> => (!has(k) ? undefined : typeof p[k] === "string" && p[k].trim() !== "" ? p[k] : BAD);
  const text = (k: string): Field<string> => (!has(k) ? undefined : typeof p[k] === "string" && p[k] !== "" ? p[k] : BAD);
  const limit = (k: string): Field<number> => (!has(k) ? undefined : Number.isSafeInteger(p[k]) && p[k] >= 1 && p[k] <= maxLimit ? p[k] : BAD);
  const filter = (k: string): Field<string> => (!has(k) ? undefined : typeof p[k] === "string" ? p[k] : BAD);
  // An id arrives as a JSON number from Telegram's own answers and as a
  // word from the text form: both become the string of its digits, so the
  // two forms agree on one call.
  const id = (k: string): Field<string> => (!has(k) ? undefined : Number.isSafeInteger(p[k]) && p[k] >= 1 ? String(p[k]) : typeof p[k] === "string" && /^\d+$/.test(p[k]) ? p[k] : BAD);
  const need = <T,>(v: Field<T>): v is T => v !== undefined && v !== BAD;
  const fine = (...vs: Field<unknown>[]) => vs.every(v => v !== BAD);
  // A JSON destination must name a chat by the same rule the text form
  // uses: a bare word is not silently taken as one. The key is "channel",
  // the same keyword Slack's JSON takes (tg3 review).
  const chat = (k: string): Field<string> => {
    const v = str(k);
    return v === undefined || v === BAD ? v : isChat(v as string) ? v : BAD;
  };
  const m = p.method;
  // A key the method does not take is refused by name, never ignored: a
  // misspelt "chanel" would otherwise post as if no channel were named.
  const allowed = Object.hasOwn(KEYS, m) ? KEYS[m] : undefined;
  // By presence, not truthiness: an empty key "" is unknown too.
  const extra = allowed ? Object.keys(p).find(k => k !== "method" && !allowed.includes(k)) : undefined;
  if (extra !== undefined) return { method: "help", why: `${m} takes no "${extra}"` };
  switch (m) {
    case "help":
    case "refused":
    case "whoami":
    case "sub.list":
      return { method: m };
    case "post": {
      const [c, t, r] = [chat("channel"), text("text"), id("reply_to")];
      if (!need(t) || !fine(c, r)) return helpCall;
      const buttons = has("buttons") ? parseButtons(p.buttons) : undefined;
      if (typeof buttons === "string") return { method: "help", why: buttons };
      return { method: m, ...(c !== undefined ? { channel: c as string } : {}), text: t as string, ...(r !== undefined ? { reply_to: r as string } : {}), ...(buttons !== undefined ? { buttons } : {}) };
    }
    case "read": {
      const [c, l] = [chat("channel"), limit("limit")];
      if (!fine(c, l)) return helpCall;
      return { method: m, ...(c !== undefined ? { channel: c as string } : {}), limit: (l as number | undefined) ?? 20 };
    }
    case "channels":
    case "users": {
      const f = filter("filter");
      if (!fine(f)) return helpCall;
      return { method: m, ...(f !== undefined ? { filter: f as string } : {}) };
    }
    case "channel": {
      const c = chat("channel");
      return need(c) ? { method: m, channel: c as string } : helpCall;
    }
    case "user": {
      const w = str("who");
      return need(w) ? { method: m, who: w } : helpCall;
    }
    case "react": {
      const [c, mid, e] = [chat("channel"), id("id"), str("emoji")];
      return need(c) && need(mid) && need(e) ? { method: m, channel: c as string, id: mid as string, emoji: e } : helpCall;
    }
    case "edit": {
      const [c, mid, t] = [chat("channel"), id("id"), text("text")];
      return need(c) && need(mid) && need(t) ? { method: m, channel: c as string, id: mid as string, text: t } : helpCall;
    }
    case "delete": {
      const [c, mid] = [chat("channel"), id("id")];
      return need(c) && need(mid) ? { method: m, channel: c as string, id: mid as string } : helpCall;
    }
    case "sub.add": {
      const [c, t, f] = [chat("channel"), str("target"), filter("filter")];
      if (!need(c) || !need(t) || !fine(f)) return helpCall;
      return { method: m, channel: c as string, target: t, ...(f !== undefined && f !== "" ? { filter: f as string } : {}) };
    }
    case "sub.delete": {
      const id = str("id");
      return need(id) ? { method: m, id } : helpCall;
    }
    default:
      return helpCall;
  }
}

/** The body's whitespace-separated tokens, each with where it starts. */
function tokens(body: string): { word: string; at: number }[] {
  const out: { word: string; at: number }[] = [];
  for (const m of body.matchAll(/\S+/g)) out.push({ word: m[0], at: m.index! });
  return out;
}

function fromText(body: string): Call {
  const toks = tokens(body);
  const word = (i: number): string | undefined => toks[i]?.word;
  const n = toks.length;
  // The original bytes from token i to the end, trailing whitespace dropped.
  const tail = (i: number): string => (i < n ? body.slice(toks[i]!.at).replace(/\s+$/, "") : "");
  const count = (i: number): number | undefined => {
    const v = Number(word(i));
    return word(i) !== undefined && /^\d+$/.test(word(i)!) && v >= 1 && v <= maxLimit ? v : undefined;
  };
  const [first, second] = [word(0), word(1)];
  if (first === "sub") {
    switch (second) {
      case "list":
        return n === 2 ? { method: "sub.list" } : helpCall;
      case "add": {
        const [channel, target] = [word(2), word(3)];
        if (!channel || !target || !isChat(channel)) return helpCall;
        // A leading selector token from the shared chat grammar that this agent
        // does not offer is refused BY NAME, never folded into the filter. A
        // filter that merely contains an = sign (x=y) is not one of these keys
        // and stays a filter.
        const selector = word(4) && /^(from|mentions|thread-reply)=/.exec(word(4)!);
        if (selector) return { method: "help", why: `${selector[1]}= is not supported by this agent` };
        const filter = tail(4);
        return { method: "sub.add", channel, target, ...(filter !== "" ? { filter } : {}) };
      }
      case "delete":
        return n === 3 ? { method: "sub.delete", id: word(2)! } : helpCall;
      default:
        return helpCall;
    }
  }
  switch (first) {
    case "help":
      return helpCall;
    case "refused":
    case "whoami":
      return n === 1 ? { method: first } : helpCall;
    case "post": {
      // The first word is a chat only when it names one (#alias, @alias, or
      // an integer); otherwise it starts the text and the default takes it.
      const chat = isChat(second) ? second! : undefined;
      const text = tail(chat !== undefined ? 2 : 1);
      return text !== "" ? { method: "post", ...(chat !== undefined ? { channel: chat } : {}), text } : helpCall;
    }
    case "read": {
      // read [<chat>] [N]: a leading chat by the first-word rule, then an
      // optional count. A bare integer first word is a chat, so `read 5`
      // reads chat 5, never "the last 5 of the default".
      if (n > 3) return helpCall;
      const chat = isChat(second) ? second! : undefined;
      const limitAt = chat !== undefined ? 2 : 1;
      const limit = n > limitAt ? count(limitAt) : 20;
      return limit !== undefined ? { method: "read", ...(chat !== undefined ? { channel: chat } : {}), limit } : helpCall;
    }
    case "channels":
    case "users":
      return n <= 2 ? { method: first, ...(word(1) !== undefined ? { filter: word(1)! } : {}) } : helpCall;
    // channel, and the message methods, name a chat first: the word must
    // be one (tg5 P3-4), the same rule the JSON form applies.
    case "user":
      return n === 2 ? { method: "user", who: word(1)! } : helpCall;
    case "channel":
      return n === 2 && isChat(word(1)) ? { method: "channel", channel: word(1)! } : helpCall;
    case "react":
      return n === 4 && isChat(word(1)) ? { method: "react", channel: word(1)!, id: word(2)!, emoji: word(3)! } : helpCall;
    case "edit": {
      const text = tail(3);
      return n >= 4 && isChat(word(1)) && text !== "" ? { method: "edit", channel: word(1)!, id: word(2)!, text } : helpCall;
    }
    case "delete":
      return n === 3 && isChat(word(1)) ? { method: "delete", channel: word(1)!, id: word(2)! } : helpCall;
    default:
      return helpCall;
  }
}
