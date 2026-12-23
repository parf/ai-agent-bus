// What a group lets the bot see, and what is said about a refused message there
// (docs/agents/telegram.md#in-a-group). Telegram alone supplies these to the shared router.
import type { Incoming, RefusedReply } from "../shared/router.ts";

/** The bot's privacy mode as getMe tells it; undefined when it does not say. */
export function privacyMode(me: { can_read_all_group_messages?: unknown } | undefined): "on" | "off" | undefined {
  const all = me?.can_read_all_group_messages;
  return typeof all === "boolean" ? (all ? "off" : "on") : undefined;
}

const otherBots = "other bots' messages only with Bot-to-Bot Communication Mode on in @BotFather";

/** One plain line: which of a group's messages reach the bot, by its place there (a ChatMember). */
export function reaches(member: { status?: unknown; is_member?: unknown }, privacy: "on" | "off" | undefined): string {
  const status = member.status;
  if (status === "left" || status === "kicked" || (status === "restricted" && member.is_member === false)) return "nothing, the bot is not in this group";
  if (status === "administrator" || status === "creator") return `everything; ${otherBots}`;
  if (status !== "member" && !(status === "restricted" && member.is_member === true)) return "unknown, Telegram did not say what the bot is here";
  if (privacy === "on") return "only replies to its posts and commands to it";
  if (privacy === "off") return `everything, if the bot joined after privacy mode was turned off; ${otherBots}`;
  return "unknown, Telegram did not say whether privacy mode is on";
}

/** The bot's own place in a group and what reaches it there. What Telegram did not say is said, never guessed. */
export async function botInGroup(botId: string | undefined, chat_id: string, ask: (method: string, params: Record<string, unknown>) => Promise<any>): Promise<{ text: string; fields: Record<string, unknown> }> {
  const say = (status: string, what: string) => ({ text: `bot here: ${status}\nreaches the bot: ${what}`, fields: { bot_status: status, reaches_bot: what } });
  if (botId === undefined) return say("unknown", "unknown, Telegram has not said yet which bot this is; try again");
  const r = await ask("getChatMember", { chat_id, user_id: Number(botId) });
  if (r.ok !== true) return say("unknown", `unknown, Telegram did not say what the bot is here: ${r.description ?? r.error ?? "getChatMember failed"}`);
  const member = r.result ?? {};
  // Read now, not at the start: the owner may have changed it in @BotFather since.
  const me = await ask("getMe", {});
  return say(String(member.status ?? "unknown"), reaches(member, me.ok === true ? privacyMode(me.result) : undefined));
}

// A sender picks their own name, and the session reads it: letters, digits, commas, apostrophes and
// hyphens stay, on one line, so it cannot close its quotes, look like a "[person (TG)]" line or be formatting.
const nameLimit = 40;
// Other letters go too: modifier letters, most of which look like quotes or colons (but for the two
// that Japanese names are written with), and those that look like a bar, bracket, quote or colon or like nothing.
const lookalikes = /(?![ー々])\p{Lm}|[\u01C0-\u01C3\u0903\u0A83\u0C03\u0C83\u030E\u0348\u05F2\u115F\u1160\u16C1\u141C-\u142B\u1431\u1433\u1438\u144A\u2D4F\u3164\uFFA0]/gu;
// A combining mark stays only on a letter: on its own it can show as a quote.
export function plainName(name: string | undefined): string {
  const plain = [...(name ?? "").normalize("NFC").replace(lookalikes, " ").replace(/(?:[^\p{L}\p{M}\p{Nd},'-]|(?<![\p{L}\p{M}])\p{M}+)+/gu, " ").trim()];
  return plain.length > nameLimit ? plain.slice(0, nameLimit - 1).join("").trimEnd() + "…" : plain.join("");
}

/** What a session hears of a refused reply to its post. The reply's own text is never in it. */
export function refusedNotice(r: RefusedReply): string {
  const left = r.left_out > 0 ? ` Left out since the last notice: ${r.left_out}.` : "";
  return `Refused a reply to your post, nothing was routed: chat ${r.chat}, message ${r.message.message_id}, sender ${r.message.from_id ?? "unknown"}, name "${plainName(r.message.name ?? r.message.username)}" (chosen by the sender), reason: ${r.reason}.${left}`;
}

// The stand-in sender of an anonymous administrator's message, for one that names no sender_chat.
const anonymousAdmin = 1087968824;

/** The chat's answer to a refused message, where the usual one would not help. */
export function refusedAnswer(message: Incoming): string | undefined {
  if (!(message.anonymous_admin ?? message.from_id === anonymousAdmin)) return undefined;
  return 'You post as an anonymous admin, so I cannot tell who you are. Turn off "Remain anonymous" in your admin rights (perhaps only the group\'s owner or whoever promoted you can), or ask this agent\'s owner to allow this chat.';
}
