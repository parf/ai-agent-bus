// One parser for both forms of a call (docs/agents/nc-talk.md#use-examples): text and JSON give the same
// call, and anything unknown or malformed is `help`, never a guess.
//
// Text: words are separated by any whitespace, and a tail (a post's text, a filter) is the original
// bytes to the end. A first word that starts with `#` or `@` names a conversation; anything else
// begins the text, and the default conversation takes it. JSON: a missing field takes its default,
// and a field of the wrong type, or one the method does not take, is refused.
import { KINDS, type Kind } from "../shared/subscription-port.ts";
import { oneLine } from "./message.ts";

export type Call =
  | { method: "post"; channel?: string; text: string; reply_to?: string }
  | { method: "read"; channel?: string; limit: number }
  | { method: "channels"; filter?: string }
  | { method: "users"; channel?: string; filter?: string }
  | { method: "react"; channel?: string; id: string; emoji: string }
  | { method: "edit"; channel?: string; id: string; text: string }
  | { method: "delete"; channel?: string; id: string }
  | { method: "sub.list" }
  | { method: "sub.add"; channel: string; target: string; kinds?: Kind[]; filter?: string }
  | { method: "sub.delete"; id: string }
  | { method: "whoami" }
  | { method: "refused" }
  | { method: "help"; why?: string };

export const maxLimit = 200;
const usualLimit = 20;
const help = (why?: string): Call => (why === undefined ? { method: "help" } : { method: "help", why });
/** `#alias`, `@alias` or `#token`. */
export const isChat = (word: string | undefined): word is string => word !== undefined && /^[#@]\S+$/.test(word);
/** A message's id, as the server counts them. */
const isId = (word: unknown): word is string => typeof word === "string" && /^[1-9]\d{0,18}$/.test(word);

/** The keys each JSON method takes besides "method". */
export const KEYS: Record<string, string[]> = {
  post: ["channel", "text", "reply_to"], read: ["channel", "limit"], channels: ["filter"], users: ["channel", "filter"],
  react: ["channel", "id", "emoji"], edit: ["channel", "id", "text"], delete: ["channel", "id"],
  whoami: [], refused: [], "sub.add": ["channel", "target", "kinds", "filter"], "sub.list": [], "sub.delete": ["id"], help: [],
};

const oneOrMore = `one or more of ${KINDS.join(", ")}`;
/** The kinds that a subscription names, or why they cannot be taken. */
function kindsOf(names: unknown[]): Kind[] | string {
  const odd = names.length === 0 ? "" : names.find(name => !(KINDS as readonly unknown[]).includes(name));
  return odd === undefined ? names as Kind[] : `kinds takes ${oneOrMore}; ${oneLine(JSON.stringify(odd), 40)} is none of them`;
}

export function parseCall(body: string): Call {
  const trimmed = body.trim();
  return trimmed === "" ? help() : trimmed.startsWith("{") ? fromJSON(trimmed) : fromText(body);
}

function fromJSON(body: string): Call {
  let p: any;
  try { p = JSON.parse(body); } catch { return help("not JSON"); }
  if (!p || typeof p !== "object" || typeof p.method !== "string") return help();
  const m: string = p.method, allowed = Object.hasOwn(KEYS, m) ? KEYS[m]! : undefined;
  if (!allowed) return help();
  const extra = Object.keys(p).find(k => k !== "method" && !allowed.includes(k));
  if (extra !== undefined) return help(`${m} takes no "${extra}"`);
  // The first field that is present but unusable is named; an absent one is undefined.
  let bad: string | undefined;
  const field = <T>(key: string, usable: (v: unknown) => boolean, what: string, as: (v: any) => T = v => v): T | undefined => {
    if (p[key] === undefined) return undefined;
    if (usable(p[key])) return as(p[key]);
    bad ??= `${m}: ${key} is not ${what}`;
    return undefined;
  };
  const words = (v: unknown) => typeof v === "string" && v.trim() !== "";
  const channel = field<string>("channel", v => typeof v === "string" && isChat(v), "a conversation: #alias, @alias or # and its token");
  const text = field<string>("text", words, "a text");
  const messageId = (key: string) => field(key, v => (Number.isSafeInteger(v) && (v as number) > 0) || isId(v), "a message id", String);
  const reply_to = messageId("reply_to");
  const limit = field<number>("limit", v => Number.isInteger(v) && (v as number) >= 1 && (v as number) <= maxLimit, `a number from 1 to ${maxLimit}`);
  const filter = field<string>("filter", v => typeof v === "string", "a string");
  const target = field<string>("target", words, "a bus name");
  const emoji = field<string>("emoji", words, "an emoji");
  const id = m === "sub.delete" ? field<string>("id", words, "a subscription id") : messageId("id");
  const named = field<unknown[]>("kinds", Array.isArray, "a list"), kinds = named && kindsOf(named);
  if (bad !== undefined) return help(bad);
  if (typeof kinds === "string") return help(`${m}: ${kinds}`);
  // As in the text form: taken for a filter, it would wait for those very words and never say so.
  if (m === "sub.add" && /^\s*kinds?=/i.test(filter ?? "")) return help('sub.add: kinds is a field of its own, not a part of the filter: "kinds":["edits"]');
  const some = <T extends object>(o: T): T => Object.fromEntries(Object.entries(o).filter(([, v]) => v !== undefined && v !== "")) as T;
  switch (m) {
    case "post": return text === undefined ? help("post needs a text") : some({ method: m, channel, text, reply_to });
    case "read": return some({ method: m, channel, limit: limit ?? usualLimit });
    case "channels": return some({ method: m, filter });
    case "users": return some({ method: m, channel, filter });
    case "react": return id === undefined || emoji === undefined ? help("react needs a message's id and an emoji") : some({ method: m, channel, id, emoji });
    case "edit": return id === undefined || text === undefined ? help("edit needs a message's id and a text") : some({ method: m, channel, id, text });
    case "delete": return id === undefined ? help("delete needs a message's id") : some({ method: m, channel, id });
    case "sub.add": return channel === undefined || target === undefined ? help("sub.add needs a channel and a target") : some({ method: m, channel, target, kinds, filter });
    case "sub.delete": return id === undefined ? help("sub.delete needs an id") : { method: m, id };
    case "whoami": case "refused": case "sub.list": return { method: m };
    default: return help();
  }
}

function fromText(body: string): Call {
  const words = [...body.matchAll(/\S+/g)].map(m => ({ word: m[0], at: m.index! }));
  const word = (i: number): string | undefined => words[i]?.word;
  const n = words.length;
  const tail = (i: number): string => (i < n ? body.slice(words[i]!.at).replace(/\s+$/, "") : "");
  const chat = isChat(word(1)) ? word(1) : undefined;
  const at = chat === undefined ? 1 : 2, named = chat === undefined ? {} : { channel: chat };
  switch (word(0)) {
    case "post": return n > at ? { method: "post", ...named, text: tail(at) } : help();
    case "read": {
      const limit = n > at ? Number(/^\d{1,3}$/.test(word(at)!) ? word(at) : NaN) : usualLimit;
      return n <= at + 1 && limit >= 1 && limit <= maxLimit ? { method: "read", ...named, limit } : help();
    }
    case "channels": return { method: "channels", ...(n > 1 ? { filter: tail(1) } : {}) };
    case "users": return { method: "users", ...named, ...(n > at ? { filter: tail(at) } : {}) };
    case "react": return n === at + 2 && isId(word(at)) ? { method: "react", ...named, id: word(at)!, emoji: word(at + 1)! } : help();
    case "edit": return n > at + 1 && isId(word(at)) ? { method: "edit", ...named, id: word(at)!, text: tail(at + 1) } : help();
    case "delete": return n === at + 1 && isId(word(at)) ? { method: "delete", ...named, id: word(at)! } : help();
    case "whoami": case "refused": return n === 1 ? { method: word(0) as "whoami" | "refused" } : help();
    case "sub": switch (word(1)) {
      case "list": return n === 2 ? { method: "sub.list" } : help();
      case "delete": return n === 3 ? { method: "sub.delete", id: word(2)! } : help();
      case "add": {
        if (n < 4 || !isChat(word(2))) return help();
        const kinds = word(4)?.startsWith("kinds=") ? kindsOf(word(4)!.slice("kinds=".length).split(",")) : undefined;
        if (typeof kinds === "string") return help(kinds);
        const at = kinds ? 5 : 4, next = word(at) ?? "";
        // A second or misspelt kinds=, and the other chat agents' author selectors, are refused by name, never taken for a filter.
        const near = /^(kinds?)=/i.exec(next)?.[1], selector = /^(from|mentions|thread-reply)=/.exec(next)?.[1];
        if (near === "kinds") return help("kinds= is there twice; write one, such as kinds=edits,reactions");
        if (near !== undefined) return help(`did you mean kinds= instead of ${near}=? It takes ${oneOrMore}`);
        if (selector !== undefined) return help(`${selector}= is not supported by this agent`);
        return { method: "sub.add", channel: word(2)!, target: word(3)!, ...(kinds ? { kinds } : {}), ...(n > at ? { filter: tail(at) } : {}) };
      }
      default: return help();
    }
    default: return help();
  }
}
