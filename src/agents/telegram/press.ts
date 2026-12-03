// A press of a post's inline button (https://core.telegram.org/bots/api#callbackquery). The
// shared router decides where it goes and whether it is the post's choice; then the post's
// keyboard shows that choice (editMessageReplyMarkup), and the press is answered on every path
// (answerCallbackQuery), so the presser's spinner always stops.
import type { CallbackQuery } from "./receive.ts";
import type { PostButton, Press, PressOutcome } from "./router.ts";

/** answerCallbackQuery takes a notice of 0-200 characters. */
export const noticeChars = 200;
/** The choice's label stays within the bound a post's own button text has (parse.ts). */
export const labelChars = 64;
const nameChars = 32;

// The presser's display name is untrusted: no control or format characters, one line.
const clean = (s: string) => s.replace(/[\p{Cc}\p{Cf}\p{Zl}\p{Zp}]/gu, " ").replace(/\s+/g, " ").trim();
const cap = (s: string, n: number) => {
  const chars = [...s];
  return chars.length <= n ? s : chars.slice(0, n - 1).join("") + "…";
};

/** The one button left on a post once it is chosen: "✓ <label> · <presser>". */
export function choiceLabel(button: PostButton, from?: CallbackQuery["from"]): string {
  const who = cap(clean(from?.username ? `@${from.username}` : from?.first_name ?? ""), nameChars);
  return cap(`✓ ${button.text}${who ? ` · ${who}` : ""}`, labelChars);
}

export type PressDeps = {
  route: (p: Press, chat: string, title?: string) => Promise<PressOutcome>;
  call: (method: string, params: Record<string, unknown>) => Promise<{ ok: boolean; description?: string; error?: string }>;
  log: (line: string) => void;
};

const why = (r: { description?: string; error?: string }) => r.description ?? r.error ?? "unknown";
const failure = (error: unknown) => (error instanceof Error ? error.message.slice(0, 100) : "unknown");

/** Route one press, show the choice, and answer it, whatever happened. Never throws. */
export async function handlePress(q: CallbackQuery, deps: PressDeps): Promise<void> {
  let notice: string | undefined;
  try {
    const m = q.message;
    // A press on an inline-mode message, or one without data, is not a post's: answered, nothing else.
    if (!m?.chat || typeof q.data !== "string") return;
    const chat = String(m.chat.id);
    const name = [q.from?.first_name, q.from?.last_name].filter(Boolean).join(" ");
    const outcome = await deps.route({ id: q.id, message: m.message_id, from_id: q.from?.id, username: q.from?.username, ...(name ? { name } : {}), data: q.data }, chat, m.chat.title);
    notice = outcome.notice;
    if (outcome.chosen) {
      // The choice is already recorded: a failed edit only leaves the old keyboard showing.
      try {
        const r = await deps.call("editMessageReplyMarkup", {
          chat_id: chat, message_id: m.message_id,
          reply_markup: { inline_keyboard: [[{ text: choiceLabel(outcome.chosen, q.from), callback_data: outcome.chosen.data }]] },
        });
        if (r.ok !== true) deps.log(`button press ${q.id}: the post's choice is not shown: ${why(r)}`);
      } catch (error) { deps.log(`button press ${q.id}: the post's choice is not shown: ${failure(error)}`); }
    }
  } catch (error) {
    notice = "not delivered; press again";
    deps.log(`button press ${q.id}: not delivered: ${failure(error)}`);
  } finally {
    try {
      const r = await deps.call("answerCallbackQuery", { callback_query_id: q.id, ...(notice ? { text: cap(notice, noticeChars) } : {}) });
      if (r.ok !== true) deps.log(`button press ${q.id}: not answered: ${why(r)}`);
    } catch (error) { deps.log(`button press ${q.id}: not answered: ${failure(error)}`); }
  }
}
