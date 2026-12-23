// How the launcher puts a push in front of a Codex thread or an OpenCode session, and starts it again after a
// failed delivery. launcher.ts is a script, so this is the part a test can drive: the real bindThread and
// bindSession, with the launcher's one holder (J60b).
import { agyTransientDelivery, type AgyBinding } from "../mcp/agy.ts";
import type { Bus } from "../mcp/bus.ts";
import { label, sidecarMessage } from "../mcp/messages.ts";
import { transientDelivery } from "../mcp/codex.ts";
import { startPush, type Deliver, type Held, type Push } from "../mcp/push.ts";
import { ASK_AI_LABEL } from "../mcp/session-marks.ts";

export type PushBinding = {
  runtime: string;
  session: { id: string };
  bindings: { lock(key: string): boolean; unlock?(key: string): void; save(id: string, name: string, base: string): void };
  // Read each time: a rename replaces them.
  bus: () => Bus;
  env: () => NodeJS.ProcessEnv;
  name: () => string;
  base: () => string;
  log: (s: string) => void;
  warn: (s: string) => void;
  codex?: { deliver(text: string, id: string): Promise<unknown> };
  opencode?: { bind(id: string): void; deliver(text: string, id: string): Promise<unknown> };
  agy?: { bind(info: AgyBinding): void; deliver(text: string, id: string, title?: string): Promise<unknown> };
  setPush: (push: Push) => void;
  // False for an Ask AI session, which acts as the person: the thread is still claimed and saved as Ask AI's,
  // and no inbox is read into it (J178).
  inbox?: boolean;
  // True once another session has taken the name over: a thread is still claimed, but never saved under the name,
  // and no inbox is read into it any more.
  lost?: () => boolean;
};

// No C0/C1 control or bidi override from a sender's name or topic reaches the terminal (as cleanLabel strips them).
const plain = (s: string) => s.replace(/[\x00-\x1f\x7f-\x9f\u061c\u200e\u200f\u202a-\u202e\u2066-\u2069]/g, "");

/** One line per message a push consumed and may not have delivered: each one kept after a failed delivery, and the
 *  one in hand when the push stopped (a slow send cut off by the quit, or one the runtime accepted just before).
 *  The bus has already handed them over and nothing will deliver them again, so the session is told (T-114).
 *  Never the body. */
export function unsentNotices(held: Held): string[] {
  const all = [...(held.kept?.values() ?? [])].map(k => k.message);
  if (held.inHand && !all.some(e => e.message_id === held.inHand!.message_id)) all.push(held.inHand);
  return all.map(e => {
    const from = plain(e.from), topic = e.topic ? plain(e.topic) : "";
    return `message ${plain(e.message_id)} from ${from}${topic ? ` (topic ${topic})` : ""} was consumed and may not have been delivered before this session quit; ask ${from} to send it again if it was`;
  });
}

/** How a launcher quits, in this order: stop the pushes and adapters; give a stopping push up to `settleMs` to
 *  finish the delivery in hand, so one that completes is not reported; tear down the children and files; restore
 *  the terminal; then tell what may not have been delivered, where the person sees it once the runtime is gone. */
export async function quitInOrder(q: {
  stop: () => void;
  pushDone: () => Promise<unknown> | undefined;
  settleMs: number;
  teardown: () => Promise<void>;
  restore: () => void;
  notices: () => string[];
  warn: (s: string) => void;
}): Promise<void> {
  q.stop();
  const done = q.pushDone();
  if (done) await Promise.race([done.catch(() => {}), Bun.sleep(q.settleMs)]);
  await q.teardown();
  q.restore();
  for (const line of q.notices()) q.warn(line);
}

export function pushBinders(b: PushBinding) {
  // The one place a push starts. The supervisor restarts a push that stopped after a failed delivery, and `held`
  // outlives each one: the message it could not deliver goes in first when the next starts, and a drop reaches the
  // session as a notice (J60b). Every restart goes through here, so none gets a holder of its own.
  const held: Held = {
    transient: b.runtime === "agy" ? agyTransientDelivery : transientDelivery,
    notice: (s) => b.warn(s),
  };
  const pushInto = (deliver: Deliver, readerReleaseMs: number): Push =>
    startPush(b.bus(), deliver, b.log, undefined, readerReleaseMs, b.env(), undefined, undefined, held);
  const deaf = () => b.inbox === false || !!b.lost?.();
  const claim = (id: string) => {
    if (id !== b.session.id) {
      if (!b.bindings.lock(`${b.runtime}:${id}`)) throw new Error("runtime selected an already launched session");
      const prev = b.session.id;
      // Release any placeholder/previous lock once the real runtime ID is locked.
      if (prev) b.bindings.unlock?.(`${b.runtime}:${prev}`);
      // An Ask AI thread is saved under the Ask AI mark, never its bus name, so an ordinary start leaves it alone (J185, T-96).
      if (b.inbox === false) b.bindings.save(id, ASK_AI_LABEL, ASK_AI_LABEL);
      else if (!b.lost?.()) b.bindings.save(id, b.name(), b.base());
      b.session.id = id;
    }
  };
  const bindThread = (thread: { id: string }, readerReleaseMs = 0) => {
    claim(thread.id);
    if (deaf()) return;
    b.setPush(pushInto(async e => {
      await b.codex!.deliver(sidecarMessage(e), e.message_id);
    }, readerReleaseMs));
  };
  const bindSession = (id: string, readerReleaseMs = 0) => {
    claim(id);
    b.opencode!.bind(id);
    if (deaf()) return;
    b.setPush(pushInto(async e => {
      await b.opencode!.deliver(sidecarMessage(e), e.message_id);
    }, readerReleaseMs));
  };
  const bindAgy = (info: AgyBinding, readerReleaseMs = 0) => {
    claim(info.conversationId);
    b.agy!.bind(info);
    if (deaf()) return;
    b.setPush(pushInto(async e => {
      await b.agy!.deliver(sidecarMessage(e), e.message_id, `Message from ${label(e.from)}`);
    }, readerReleaseMs));
  };
  return { held, bindThread, bindSession, bindAgy };
}
