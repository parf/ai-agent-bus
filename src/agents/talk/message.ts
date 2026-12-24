// What a Talk message says and who wrote it. Names, texts and placeholders come from strangers:
// a person is named so that nobody can pass for a listed one, a placeholder is filled once from the
// message's own parameters, and a name stays on one plain line.
import { own } from "../shared/own.ts";
import { isUserId } from "./config.ts";

export type TalkMessage = {
  id: string;
  /** Talk's kind of author: users, guests, bots, bridged, federated_users, … */
  kind: string;
  /** Who says this, as Configuration `users` writes a user; any other kind has its kind and a "/" in front. */
  person: string;
  name: string;
  text: string;
  /** The text without the mentions of the account, for the session it goes to. */
  plain: string;
  mentioned: boolean;
  /** Written or last edited by the account itself: a poll gives the agent its own posts too. */
  own: boolean;
  reply_to?: string;
  /** Somebody else changed the message it answers, so a "yes" may be meant for other words. */
  reply_changed?: true;
  date: number;
};
type Raw = Record<string, any>;
export const messageId = (v: unknown): string | undefined => (Number.isSafeInteger(v) && (v as number) > 0 ? String(v) : undefined);

/** The one name a person has on the bus side. Only a user of this server has a bare id. */
export function personId(kind: unknown, id: unknown): string {
  const type = typeof kind === "string" && /^[a-z_]{1,30}$/.test(kind) ? kind : "unknown";
  const text = typeof id === "string" ? id : "";
  if (type === "users" && isUserId(text)) return text;
  return `${type}/${[...text].map(c => (/[A-Za-z0-9._@+-]/.test(c) ? c : encodeURIComponent(c.isWellFormed() ? c : "\ufffd"))).join("").slice(0, 120)}`;
}

/** One line of at most `limit` characters: no line break, control or direction mark survives. */
export function oneLine(text: unknown, limit = 80): string {
  const line = [...(typeof text === "string" ? text : "").normalize("NFC").replace(/[\s\p{C}\p{Zl}\p{Zp}]+/gu, " ").trim()];
  return line.length > limit ? line.slice(0, limit - 1).join("").trimEnd() + "…" : line.join("");
}

// A person picks their own name and the session reads it, so it is cut exactly as #telegram cuts one
// (telegram/group.ts plainName, compared in parse.test.ts): letters, digits, commas, apostrophes and
// hyphens on one line. It cannot close quotes, look like a "[person (Talk)]" line or be formatting.
const nameLimit = 40;
const lookalikes = /(?![ー々])\p{Lm}|[\u01C0-\u01C3\u0903\u0A83\u0C03\u0C83\u030E\u0348\u05F2\u115F\u1160\u16C1\u141C-\u142B\u1431\u1433\u1438\u144A\u2D4F\u3164\uFFA0]/gu;
export function plainName(name: string | undefined): string {
  const plain = [...(name ?? "").normalize("NFC").replace(lookalikes, " ").replace(/(?:[^\p{L}\p{M}\p{Nd},'-]|(?<![\p{L}\p{M}])\p{M}+)+/gu, " ").trim()];
  return plain.length > nameLimit ? plain.slice(0, nameLimit - 1).join("").trimEnd() + "…" : plain.join("");
}

// Others chose what stands for a placeholder, so it must not read like the author's own words: an object's
// name is quoted, and so is a person's of more than one word, as Nextcloud itself writes such a mention.
const people = new Set(["user", "guest", "user-group", "circle", "email", "call", "federated-user"]);
function shown(parameter: Raw): string {
  const type = typeof parameter.type === "string" && /^[a-z-]{1,30}$/.test(parameter.type) ? parameter.type : "object";
  if (!people.has(type)) return `[${type}: ${JSON.stringify(oneLine(parameter.name))}]`;
  const name = plainName(typeof parameter.name === "string" ? parameter.name : "") || "someone";
  return /^[\p{L}\p{M}\p{Nd}]+$/u.test(name) ? `@${name}` : `@"${name}"`;
}

// One pass over the text: what a parameter puts in is never looked at again, and braces that name no
// parameter are what the person typed.
const fill = (text: string, parameters: Record<string, Raw>, show: (p: Raw) => string): string =>
  text.replace(/\{([\w-]{1,80})\}/g, (whole, key: string) => { const p = own(parameters, key); return p === undefined ? whole : show(p); });

/** The kinds of message a person writes; all others (system, command, comment_deleted, …) are the server's. */
const written = new Set(["comment", "voice-message", "record-audio", "record-video"]);

/** An ordinary message, or undefined for a system message, a deleted one or a malformed row.
 *  `me` is the account's own user id, to find mentions of it. */
export function readMessage(raw: unknown, me: string): TalkMessage | undefined {
  if (!raw || typeof raw !== "object" || Array.isArray(raw)) return undefined;
  const m = raw as Raw, id = messageId(m.id);
  if (id === undefined || typeof m.message !== "string" || m.systemMessage !== "" || !written.has(m.messageType)) return undefined;
  // Without parameters the server sends an empty list instead of an object.
  const parameters: Record<string, Raw> = Object.create(null);
  if (m.messageParameters && typeof m.messageParameters === "object" && !Array.isArray(m.messageParameters))
    for (const [key, p] of Object.entries(m.messageParameters as Raw)) if (p && typeof p === "object" && !Array.isArray(p)) parameters[key] = p as Raw;
  const mine = (p: Raw) => p.type === "user" && p.id === me && !p.server;
  // A file with a caption keeps the caption as its text, so the file is named after it.
  const file = parameters.file && !m.message.includes("{file}") ? `\n${shown(parameters.file)}` : "";
  const text = fill(m.message, parameters, shown) + file;
  const reply_to = messageId(m.parent?.id);
  // A moderator may change what others wrote, and the message still names its first author. The words are
  // those of whoever edited it last.
  const edited = (x: Raw): boolean => !!(x.lastEditActorType || x.lastEditActorId || x.lastEditTimestamp);
  const by = edited(m) ? { kind: m.lastEditActorType, id: m.lastEditActorId, name: m.lastEditActorDisplayName } : { kind: m.actorType, id: m.actorId, name: m.actorDisplayName };
  const isMe = (kind: unknown, who: unknown) => kind === "users" && who === me;
  return {
    id, kind: typeof by.kind === "string" ? by.kind : "unknown", person: personId(by.kind, by.id), name: oneLine(by.name, 60),
    text, plain: (fill(m.message, parameters, p => (mine(p) ? "" : shown(p))) + file).trim(),
    mentioned: Object.values(parameters).some(mine), own: isMe(m.actorType, m.actorId) || isMe(by.kind, by.id), ...(reply_to ? { reply_to } : {}),
    ...(reply_to && edited(m.parent) && !isMe(m.parent.lastEditActorType, m.parent.lastEditActorId) ? { reply_changed: true as const } : {}), date: Number.isSafeInteger(m.timestamp) ? m.timestamp : 0,
  };
}

/** Further lines of a text, indented, so that none of them can look like a line of its own. */
export const indented = (text: string): string => text.replace(/\r\n?|[\n\v\f\u0085\u2028\u2029]/g, "\n  ").replace(/[^\n\t\P{Cc}]/gu, "");
