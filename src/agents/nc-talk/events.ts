// What was done in a conversation, besides writing (docs/agents/nc-talk.md#edits-reactions-and-members): a message was
// edited or deleted, somebody reacted to a post of the account, people came or went. Talk writes each as a row of its
// own kind. The sentence in such a row is translated and not used, only its kind and its ids are.
//
// A session gets an event as one line. Before an edit's text stand only the agent's words and ids, and the text's
// further lines are indented; a copy of a message starts with "{". So nobody can write what looks like an event.
import type { Kind } from "../shared/subscription-port.ts";
import { indented, messageId, personId, readMessage } from "./message.ts";

export type TalkEvent = {
  id: string;
  kind: Exclude<Kind, "messages">;
  /** Who did it, never the account itself. */
  person: string;
  /** What they did, as it follows their name: "deleted message 1234 by ann". */
  deed: string;
  /** Whom they added or removed. */
  people?: string[];
  /** What an edited message says, as far as these are the words of `person`. */
  text?: string;
  /** Of a reaction that was taken back: who, and which post. Talk leaves two rows of it when nobody had read it yet:
   *  the reaction's own, `unread`, and then the ordinary one. Then there is nothing to tell. */
  undone?: string;
  unread?: true;
};
// The server's people may have ids of several words. In quotes, such an id does not read like the words around it;
// no id written bare has a quote in it (./config.ts isUserId).
const quoted = (person: string): string => (/^[\p{L}\p{M}\p{N}_.@+'%/-]+$/u.test(person) ? person : `"${person}"`);
type Raw = Record<string, any>;
const object = (v: unknown): Raw => (v && typeof v === "object" && !Array.isArray(v) ? v as Raw : {});

/** Somebody named in a row's parameters. One whose account was deleted since is no "user" there. */
function named(p: Raw): string | undefined {
  if (typeof p.id !== "string" || p.id === "") return undefined;
  if (p.type === "highlight") return personId("deleted_users", "deleted_users");
  if (p.type !== "user") return undefined;
  // Nextcloud leaves https:// out of the ids of other servers' people, and nothing else.
  return typeof p.server === "string" && p.server !== "" ? personId("federated_users", `${p.id}@${p.server.replace(/^https:\/\//, "")}`) : personId("users", p.id);
}

// Talk takes nothing but an emoji for a reaction; anything else here would be a stranger's words. Some come without
// the mark at their end that makes them an emoji, as "❤" does.
const isEmoji = (s: string): boolean => /^\p{RGI_Emoji}$/v.test(s) || /^\p{RGI_Emoji}$/v.test(`${s}\ufe0f`);

const comings: Record<string, readonly [parameter: string, others: string, oneself: string]> = {
  user_added: ["user", "added", "joined"], user_removed: ["user", "removed", "left"],
  federated_user_added: ["federated_user", "added", "joined"], federated_user_removed: ["federated_user", "removed", "left"],
};

/** What a row says was done, or undefined: a message, a kind that is not forwarded (calls, polls, a new name, …), what
 *  the account `me` did itself, and a reaction to somebody else's message. */
export function readEvent(raw: unknown, me: string): TalkEvent | undefined {
  const row = object(raw), id = messageId(row.id), kind = row.systemMessage;
  if (id === undefined || typeof kind !== "string" || (row.actorType === "users" && row.actorId === me)) return undefined;
  const person = personId(row.actorType, row.actorId), base = { id, person };

  if (Object.hasOwn(comings, kind)) {
    const [parameter, others, oneself] = comings[kind]!, who = named(object(object(row.messageParameters)[parameter]));
    if (who === undefined) return undefined;
    return { ...base, kind: "members", ...(who === person ? { deed: oneself } : { deed: others, people: [who] }) };
  }

  const on = object(row.parent), post = messageId(on.id);
  if (post === undefined) return undefined;
  const author = typeof on.actorType === "string" ? personId(on.actorType, on.actorId) : undefined;
  const message = `message ${post}${author !== undefined && author !== person ? ` by ${quoted(author)}` : ""}`;
  if (kind === "message_deleted") return { ...base, kind: "deletions", deed: `deleted ${message}` };
  if (kind === "message_edited") {
    // The row carries the message as it is now, which somebody else may have changed after this edit.
    const now = readMessage(on, me);
    if (now?.person === person) return { ...base, kind: "edits", deed: `edited ${message}`, text: now.text };
    return { ...base, kind: "edits", deed: `edited ${message} (${on.deleted === true ? "deleted" : "changed again"} since)` };
  }
  if (on.actorType !== "users" || on.actorId !== me) return undefined;
  const undone = `${person} ${post}`;
  if (kind === "reaction") return { ...base, kind: "reactions", deed: `added ${isEmoji(String(row.message)) ? row.message : "a reaction"} to message ${post}` };
  if (kind === "reaction_deleted") return { ...base, kind: "reactions", deed: "", undone, unread: true };
  if (kind === "reaction_revoked") return { ...base, kind: "reactions", deed: `took back a reaction to message ${post}`, undone };
  return undefined;
}

/** Whether `next` is the same deed to one more person: whoever adds a group adds each of its people in a row of its own. */
export const goesOn = (e: TalkEvent, next: TalkEvent | undefined): next is TalkEvent & { people: string[] } =>
  e.people !== undefined && next?.people !== undefined && next.person === e.person && next.deed === e.deed;

const label = { edits: "edit", deletions: "deletion", reactions: "reaction", members: "member" } as const;
/** The bytes a line of names has at most. Past 8,192 the subscriptions drop every copy (../shared/subscriptions.ts). */
export const longestLine = 8_000;

/** The line for a session, from a conversation as it is called there. `seen` is what a filter looks at: a person's
 *  words where there are some, else the line without the conversation's name. `names` is how many of `people` it has. */
export function eventLine(e: TalkEvent, where: string): { line: string; seen: string; names: number } {
  const start = `[${label[e.kind]}] ${where} `;
  let words = `${quoted(e.person)} ${e.deed}`, names = 0;
  for (const who of e.people ?? []) {
    const more = `${words}${names > 0 ? "," : ""} ${quoted(who)}`;
    if (names > 0 && Buffer.byteLength(start + more) > longestLine) break;
    words = more; names++;
  }
  return { line: start + words + (e.text === undefined ? "" : `: ${indented(e.text)}`), seen: e.text ?? words, names };
}

/** Give an event on, in as many lines as its names take. Names given on are taken off it, so another try after a
 *  failure goes on with the rest. */
export async function tell(e: TalkEvent, where: string, give: (line: string, seen: string) => Promise<unknown>): Promise<void> {
  do {
    const { line, seen, names } = eventLine(e, where);
    await give(line, seen);
    e.people?.splice(0, names);
  } while (e.people?.length);
}
