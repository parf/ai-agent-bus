import type { Bus, SendResult } from "./bus.ts";

const direct = (name: unknown): name is string =>
  typeof name === "string" && name.startsWith("#") && name !== "#bus" && !name.includes(":");

// Whether a direct agent may answer an agent's request: ab_send warns after a sure no, and ab_call does not send.
// A check that is slow, fails or does not apply says nothing, which is no yes. Only a confirmed permission is
// remembered, for the answerer as it was named and the actual reply address.
export function answerChecks(now = () => performance.now()) {
  const allowed = new Map<string, number>();
  // The daemon's own name for who, if it surely may not answer back.
  async function refused(bus: Pick<Bus, "get">, who: string, back: string, most = 200): Promise<string | undefined> {
    const key = JSON.stringify([who, back]);
    if ((allowed.get(key) ?? 0) > now()) return;
    const signal = AbortSignal.timeout(Math.min(200, most));
    try {
      const agent = await bus.get("/lookup?" + new URLSearchParams({ name: who }), signal) as
        { name: string; kind: string; subs?: string[]; route_allowed?: boolean } | null;
      if (!direct(agent?.name) || agent.kind !== "agent" || agent.route_allowed !== undefined) return;
      if (agent.subs !== undefined && (!Array.isArray(agent.subs) || agent.subs.length !== 0)) return;
      const answer = await bus.get("/may-send?" + new URLSearchParams({ name: back, who: agent.name }), signal) as
        { who: string; may_send: boolean } | null;
      if (signal.aborted || answer?.who !== agent.name) return;
      if (answer.may_send === false) {
        allowed.delete(key);
        return agent.name;
      }
      if (answer.may_send === true) {
        allowed.set(key, now() + 60_000);
        if (allowed.size > 256) allowed.delete(allowed.keys().next().value!);
      }
    } catch { /* An unavailable check changes nothing. */ }
  }
  return {
    /** What ab_send adds to an accepted request, or nothing. */
    async warning(bus: Pick<Bus, "get">, sent: SendResult): Promise<string> {
      const back = sent.reply_to ? sent.reply_to.name : sent.from;
      if (!sent.message_id || sent.re || sent.receipt || ![sent.from, sent.to, back].every(direct)) return "";
      const who = await refused(bus, sent.to, back);
      return who ? `\nwarning: ${who} may not answer ${back}. Check the reply address's Allow. Do not resend.` : "";
    },
    /** Why ab_call does not send to an agent, or nothing. It takes most ms at most, and never over 200. */
    async refusal(bus: Pick<Bus, "get">, to: string, back: string, most?: number): Promise<string> {
      const who = direct(to) && direct(back) ? await refused(bus, to, back, most) : undefined;
      return who ? `${who} may not answer ${back}, so nothing was sent: the Allow of ${back} does not admit ${who}, or ${who} is not active. Use ab_send instead if you need no answer.` : "";
    },
  };
}
