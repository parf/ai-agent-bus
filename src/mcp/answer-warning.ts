import type { Bus, SendResult } from "./bus.ts";

// An advisory for direct agent requests. Cache only confirmed permission,
// scoped to the sender, intended answerer and actual reply address.
export function answerWarnings(now = () => performance.now()) {
  const allowed = new Map<string, number>();
  return async (bus: Pick<Bus, "get">, sent: SendResult): Promise<string> => {
    const { from, to: who } = sent;
    const back = sent.reply_to ? sent.reply_to.name : from;
    if (!sent.message_id || sent.re || sent.receipt || ![from, who, back].every(
      n => typeof n === "string" && n.startsWith("#") && n !== "#bus" && !n.includes(":"),
    )) return "";
    const key = JSON.stringify([from, who, back]);
    if ((allowed.get(key) ?? 0) > now()) return "";
    const signal = AbortSignal.timeout(200);
    try {
      const agent = await bus.get("/lookup?" + new URLSearchParams({ name: who }), signal) as
        { name: string; kind: string; subs?: string[]; route_allowed?: boolean } | null;
      if (agent?.name !== who || agent.kind !== "agent" || agent.route_allowed !== undefined) return "";
      if (agent.subs !== undefined && (!Array.isArray(agent.subs) || agent.subs.length !== 0)) return "";
      const answer = await bus.get("/may-send?" + new URLSearchParams({ name: back, who }), signal) as
        { who: string; may_send: boolean } | null;
      if (signal.aborted || answer?.who !== who) return "";
      if (answer.may_send === false) {
        allowed.delete(key);
        return `\nwarning: ${who} may not answer ${back}. Check the reply address's Allow. Do not resend.`;
      }
      if (answer.may_send === true) {
        allowed.set(key, now() + 60_000);
        if (allowed.size > 256) allowed.delete(allowed.keys().next().value!);
      }
    } catch { /* An unavailable check leaves the acceptance unchanged. */ }
    return "";
  };
}
