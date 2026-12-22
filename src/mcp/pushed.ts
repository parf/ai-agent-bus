// What the Claude face pushed into its session, kept in memory so the session
// can ask for it again (docs/06-launchers.md#pushed-messages-kept).
//
// Claude Code gives the face no sign that it listens to the channel. So the
// face keeps the last messages it pushed until the session shows that it reads
// them: an answer naming a pushed id. The daemon has already handed these over
// (docs/04-messaging.md#one-reader-per-inbox); nothing here goes back to an inbox.

import type { Envelope } from "./bus.ts";

export const KEEP_MESSAGES = 20;
export const KEEP_BYTES = 256 * 1024;

/** One kept message as a plain ab_consume gives it back: when it was pushed and how many are still kept. */
export type Again = { message: Envelope; at: number; left: number };

export function keepPushed(maxMessages = KEEP_MESSAGES, maxBytes = KEEP_BYTES) {
  const kept = new Map<string, { message: Envelope; at: number; bytes: number }>();
  let total = 0, proven = false;
  const drop = (id: string) => {
    const k = kept.get(id);
    if (!k) return;
    total -= k.bytes;
    kept.delete(id);
  };
  return {
    /** A message the face has just pushed. The oldest make room; one larger than the whole bound is not kept. */
    add(message: Envelope, at = Date.now()): void {
      if (proven) return;
      drop(message.message_id);
      const bytes = Buffer.byteLength(JSON.stringify(message));
      if (bytes > maxBytes) return;
      while (kept.size > 0 && (kept.size >= maxMessages || total + bytes > maxBytes)) drop(kept.keys().next().value!);
      kept.set(message.message_id, { message, at, bytes });
      total += bytes;
    },
    /** The session answered this id. Only a message that is still kept counts: it was pushed and never given
     *  back, so the session can only have read it from the channel. That proves the channel for the life of
     *  this face, and nothing is kept from then on. */
    answered(id: string): void {
      if (!kept.has(id)) return;
      proven = true;
      kept.clear();
      total = 0;
    },
    /** The oldest kept message. It leaves the list: a message is given back once. */
    take(): Again | undefined {
      const first = kept.values().next().value;
      if (!first) return undefined;
      drop(first.message.message_id);
      return { message: first.message, at: first.at, left: kept.size };
    },
    count: (): number => kept.size,
    bytes: (): number => total,
  };
}
