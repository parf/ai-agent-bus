// How the launcher puts a push in front of a Codex thread or an OpenCode session, and starts it again after a
// failed delivery. launcher.ts is a script, so this is the part a test can drive: the real bindThread and
// bindSession, with the launcher's one holder (J60b).
import { agyTransientDelivery, type AgyBinding } from "../mcp/agy.ts";
import type { Bus } from "../mcp/bus.ts";
import { sidecarMessage } from "../mcp/messages.ts";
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
};

/** One line per message a push consumed and still holds undelivered: what the session is told when it quits with
 *  them, since the bus has already handed them over and nothing will deliver them again (T-114). Never the body. */
export function unsentNotices(held: Held): string[] {
  return [...(held.kept?.values() ?? [])].map(({ message: e }) =>
    `message ${e.message_id} from ${e.from}${e.topic ? ` (topic ${e.topic})` : ""} was consumed but not delivered before this session quit; ask ${e.from} to send it again`);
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
  const claim = (id: string) => {
    if (id !== b.session.id) {
      if (!b.bindings.lock(`${b.runtime}:${id}`)) throw new Error("runtime selected an already launched session");
      const prev = b.session.id;
      // Release any placeholder/previous lock once the real runtime ID is locked.
      if (prev) b.bindings.unlock?.(`${b.runtime}:${prev}`);
      // An Ask AI thread is saved under the Ask AI mark, never its bus name, so an ordinary start leaves it alone (J185, T-96).
      if (b.inbox === false) b.bindings.save(id, ASK_AI_LABEL, ASK_AI_LABEL);
      else b.bindings.save(id, b.name(), b.base());
      b.session.id = id;
    }
  };
  const bindThread = (thread: { id: string }, readerReleaseMs = 0) => {
    claim(thread.id);
    if (b.inbox === false) return;
    b.setPush(pushInto(async e => {
      await b.codex!.deliver(sidecarMessage(e), e.message_id);
    }, readerReleaseMs));
  };
  const bindSession = (id: string, readerReleaseMs = 0) => {
    claim(id);
    b.opencode!.bind(id);
    if (b.inbox === false) return;
    b.setPush(pushInto(async e => {
      await b.opencode!.deliver(sidecarMessage(e), e.message_id);
    }, readerReleaseMs));
  };
  const bindAgy = (info: AgyBinding, readerReleaseMs = 0) => {
    claim(info.conversationId);
    b.agy!.bind(info);
    if (b.inbox === false) return;
    b.setPush(pushInto(async e => {
      await b.agy!.deliver(sidecarMessage(e), e.message_id, `Message from ${e.from}`);
    }, readerReleaseMs));
  };
  return { held, bindThread, bindSession, bindAgy };
}
