// One call to an agent, as the caller whose credential the bus function
// carries. It depends on the daemon client alone, so the admin MCP shares it
// with the Web Face without the face's pages.
import { Refusal, type CallOptions } from "./daemon.ts";

export type CallResult = { kind: "answer"; body: string } | { kind: "done" } | { kind: "timeout" } | { kind: "lost"; why: string };
export type Ask = "help" | "help-json" | "status" | "image";
/** `deadline` (epoch ms) bounds the whole call, send and consume together;
 *  without one, the wait starts after the send. */
export type CallObserver = { expectedFrom?: string; onSent?: () => void; signal?: AbortSignal; deadline?: number };
export type BusCall = <T = any>(method: string, path: string, o?: Omit<CallOptions, "cred">) => Promise<T>;

/** One call to an agent as the caller whose credential bus carries: send on
 *  a fresh tag, then consume that tag until the answer, a done receipt or
 *  the wait runs out. The Web Face and the admin MCP both call through it. */
export async function callAgent(bus: BusCall, to: string, body: string, waitMs: number, ask?: Ask, observer?: CallObserver): Promise<CallResult> {
  const topic = "web", tag = `web-${crypto.randomUUID()}`;
  const started = Date.now(), deadline = observer?.deadline;
  const sendTimeout = deadline !== undefined ? Math.max(1, deadline - started) : ask ? waitMs : undefined;
  await bus("POST", "/send", { body: { to, topic, tag, body, ...(ask ? { ask } : {}), wait: `${waitMs}ms` }, signal: observer?.signal, ...(sendTimeout !== undefined ? { timeoutMs: sendTimeout } : {}) });
  observer?.onSent?.();
  const until = deadline !== undefined ? Math.min(deadline, Date.now() + waitMs) : (ask ? started : Date.now()) + waitMs;
  try {
    for (let left = Math.max(0, until - Date.now()); left > 0; left = until - Date.now()) {
      const e = await bus<{ body?: string; receipt?: string; from?: string } | undefined>("GET", "/consume", { query: { topic, tag, wait: `${left}ms` }, timeoutMs: ask || deadline !== undefined ? left : left + 5000, signal: observer?.signal });
      if (!e || (observer?.expectedFrom && e.from !== observer.expectedFrom)) continue;
      if (e.receipt === "done") return { kind: "done" };
      if (!e.receipt) return { kind: "answer", body: e.body ?? "" };
    }
  } catch (err) {
    return { kind: "lost", why: err instanceof Refusal ? err.detail : "the daemon did not answer" };
  }
  return { kind: "timeout" };
}

/** Whether a record is a runner: an Agent named #runner or #runner/<instance>,
 *  bare (the node's own realm, SN1) or with one @realm. Only a runner is sent
 *  a runner verb; any other agent might take the words as work. */
export const isRunner = (r: { name: string; kind: string }) => r.kind === "agent" && /^#runner(\/[^/@]+)?(@[^/@]+)?$/.test(r.name);

/** A runner's realm as its name spells it; "" for a bare name, which is this node's. */
export const runnerRealm = (name: string) => name.includes("@") ? name.slice(name.indexOf("@") + 1) : "";
