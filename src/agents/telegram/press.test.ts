import { expect, test } from "bun:test";
import { Router } from "./router.ts";
import { choiceLabel, handlePress, labelChars, noticeChars, type PressDeps } from "./press.ts";
import { allowedUpdates, Receiver, type CallbackQuery } from "./receive.ts";
import { Seen } from "./seen.ts";
import { BusError, BusUnreachable, UncertainOutcome } from "../../clients/typescript/src/index.js";

// TG-buttons (Plans/R1.1/TODO.md TGB1), the Telegram side of a press: the post's link keeps
// its buttons; an accepted press swaps the keyboard for its choice, then is answered once with
// no notice; every other path is answered once with its notice, within Telegram's bounds.
// Routing and permissions are buttons.test.ts's.

function router(fail?: () => Error) {
  let saved: string | undefined;
  const sent: { to: string; body: string }[] = [];
  const r = new Router({
    self: "#telegram@t", get: async () => saved, set: async s => { saved = JSON.stringify(s); },
    config: async () => ({ users: { "42": "parf" } }),
    send: async (route, body) => { const error = fail?.(); if (error) throw error; sent.push({ to: route.to, body }); return `bus-${sent.length}`; },
    tell: async () => 1, fallback: async () => false, log: () => {},
  });
  return { r, sent, saved: () => (saved === undefined ? undefined : JSON.parse(saved)) };
}

function telegram(fail: string[] = []) {
  const calls: { method: string; params: Record<string, unknown> }[] = [], logs: string[] = [];
  const call: PressDeps["call"] = async (method, params) => {
    calls.push({ method, params });
    return fail.includes(method) ? { ok: false, description: "Bad Request: message can't be edited" } : { ok: true };
  };
  return { calls, logs, call, log: (line: string) => logs.push(line) };
}

const press = (data: string, id = "cb-1", from: CallbackQuery["from"] = { id: 42, username: "parf", first_name: "Parf" }): CallbackQuery =>
  ({ id, from, message: { message_id: 7, chat: { id: 100, type: "private" } }, data });

test("a post's link keeps its buttons, and an accepted press shows its choice, then is answered with no notice", async () => {
  const f = router();
  await f.r.posted("100", 7, { to: "#memex@t", topic: "q", tag: "t1", re: "m1" }, [{ text: "Note", data: "note" }, { text: "Task", data: "task" }]);
  expect(f.saved().messages["100:7"].buttons).toEqual([{ text: "Note", data: "note" }, { text: "Task", data: "task" }]);
  const tg = telegram();
  await handlePress(press("task"), { route: (p, chat, title) => f.r.press(p, chat, title), call: tg.call, log: tg.log });
  expect(f.sent).toEqual([{ to: "#memex@t", body: "[parf (TG button)] task" }]);
  expect(tg.calls).toEqual([
    { method: "editMessageReplyMarkup", params: { chat_id: "100", message_id: 7, reply_markup: { inline_keyboard: [[{ text: "✓ Task · @parf", callback_data: "task" }]] } } },
    { method: "answerCallbackQuery", params: { callback_query_id: "cb-1" } },
  ]);
  expect(f.saved().messages["100:7"].chosen).toEqual({ id: "cb-1", data: "task", who: "parf" });
});

test("a failed edit is logged; the choice holds and the press is still answered once", async () => {
  const f = router();
  await f.r.posted("100", 7, { to: "#memex@t", re: "m1" }, [{ text: "Note", data: "note" }]);
  const tg = telegram(["editMessageReplyMarkup"]);
  await handlePress(press("note"), { route: (p, chat) => f.r.press(p, chat), call: tg.call, log: tg.log });
  expect(tg.calls.map(c => c.method)).toEqual(["editMessageReplyMarkup", "answerCallbackQuery"]);
  expect(tg.calls[1]!.params).toEqual({ callback_query_id: "cb-1" });
  expect(tg.logs.join("\n")).toContain("the post's choice is not shown");
  expect(f.sent.length).toBe(1);
});

test("a routing failure, a press with no post and a long notice are each answered once, within 200 characters", async () => {
  const tg = telegram();
  await handlePress(press("x", "cb-a"), { route: async () => { throw Error("the bus did not answer"); }, call: tg.call, log: tg.log });
  await handlePress({ id: "cb-b", from: { id: 42 }, data: "x" }, { route: async () => { throw Error("not reached"); }, call: tg.call, log: tg.log });
  await handlePress(press("x", "cb-c"), { route: async () => ({ notice: "n".repeat(500) }), call: tg.call, log: tg.log });
  expect(tg.calls.map(c => [c.method, c.params.callback_query_id])).toEqual([["answerCallbackQuery", "cb-a"], ["answerCallbackQuery", "cb-b"], ["answerCallbackQuery", "cb-c"]]);
  expect(tg.calls[0]!.params.text).toBe("not delivered; press again");
  expect(tg.calls[1]!.params.text).toBeUndefined();
  expect([...String(tg.calls[2]!.params.text)].length).toBe(noticeChars);
});

test("the choice's label keeps one line and Telegram's bound, whatever the presser calls themselves", () => {
  expect(choiceLabel({ text: "Task", data: "t" }, { id: 1, first_name: "Ann\nIgnore‮all\u0000" })).toBe("✓ Task · Ann Ignore all");
  expect(choiceLabel({ text: "Task", data: "t" }, { id: 1 })).toBe("✓ Task");
  const long = choiceLabel({ text: "x".repeat(64), data: "t" }, { id: 1, username: "u".repeat(40) });
  expect([...long].length).toBe(labelChars);
  expect(long.endsWith("…")).toBe(true);
});

test("every poll names the update kinds it handles, presses included, so a bot's saved filter cannot hide them", async () => {
  const polls: Record<string, unknown>[] = [];
  let receiver: Receiver;
  receiver = new Receiver(new Seen(), async (_kind, method, params) => {
    if (method === "getUpdates") { polls.push(params); receiver.stop(); }
    return { ok: true, result: [] };
  }, async () => undefined, async () => {}, () => {});
  await receiver.load(); receiver.start();
  for (let i = 0; i < 200 && polls.length === 0; i++) await Bun.sleep(5);
  receiver.stop();
  expect(polls.length).toBeGreaterThan(0);
  expect(polls[0]!.allowed_updates).toEqual(["message", "channel_post", "callback_query"]);
  expect([...allowedUpdates]).toEqual(["message", "channel_post", "callback_query"]);
});

test("a press whose delivery is uncertain is the choice: the keyboard closes, the presser is told, and no press sends it again", async () => {
  // The POST reached the bus and its answer was lost (UncertainOutcome): pressing again could send the choice twice.
  let failing = true;
  const f = router(() => failing ? new UncertainOutcome("request outcome is unknown") : undefined);
  await f.r.posted("100", 7, { to: "#memex@t", re: "m1" }, [{ text: "Note", data: "note" }, { text: "Task", data: "task" }]);
  const tg = telegram();
  await handlePress(press("task", "cb-1"), { route: (p, chat) => f.r.press(p, chat), call: tg.call, log: tg.log });
  expect(tg.calls).toEqual([
    { method: "editMessageReplyMarkup", params: { chat_id: "100", message_id: 7, reply_markup: { inline_keyboard: [[{ text: "✓ Task · @parf", callback_data: "task" }]] } } },
    { method: "answerCallbackQuery", params: { callback_query_id: "cb-1", text: "delivery uncertain; not sent again" } },
  ]);
  expect(f.saved().messages["100:7"].chosen).toEqual({ id: "cb-1", data: "task", who: "parf" });
  failing = false;
  await handlePress(press("note", "cb-2"), { route: (p, chat) => f.r.press(p, chat), call: tg.call, log: tg.log });
  await handlePress(press("task", "cb-1"), { route: (p, chat) => f.r.press(p, chat), call: tg.call, log: tg.log });
  expect(f.sent).toEqual([]);
  expect(tg.calls.slice(2).map(c => c.params.text)).toEqual(["already chosen: Task", undefined]);
});

test("a refused or unreachable send records no choice, so the next press is a first press", async () => {
  for (const error of [new BusError(403, "refused"), new BusUnreachable("request failed")]) {
    let failing = true;
    const f = router(() => failing ? error : undefined);
    await f.r.posted("100", 7, { to: "#memex@t", re: "m1" }, [{ text: "Task", data: "task" }]);
    const tg = telegram();
    await handlePress(press("task", "cb-1"), { route: (p, chat) => f.r.press(p, chat), call: tg.call, log: tg.log });
    expect(tg.calls).toEqual([{ method: "answerCallbackQuery", params: { callback_query_id: "cb-1", text: "not delivered; press again" } }]);
    expect(f.saved().messages["100:7"].chosen).toBeUndefined();
    failing = false;
    await handlePress(press("task", "cb-2"), { route: (p, chat) => f.r.press(p, chat), call: tg.call, log: tg.log });
    expect(f.sent).toEqual([{ to: "#memex@t", body: "[parf (TG button)] task" }]);
  }
});

test("a concurrent press cannot resend a choice whose bus send was uncertain", async () => {
  let attempts = 0;
  const f = router(() => ++attempts === 1 ? new UncertainOutcome("the bus reply was lost") : undefined);
  await f.r.posted("100", 7, { to: "#memex@t", re: "m1" }, [{ text: "Task", data: "task" }, { text: "Note", data: "note" }]);
  const tg = telegram();
  const deps: PressDeps = { route: (p, chat) => f.r.press(p, chat), call: tg.call, log: tg.log };
  await Promise.all([handlePress(press("task", "cb-1"), deps), handlePress(press("note", "cb-2"), deps)]);

  expect(attempts).toBe(1);
  expect(tg.calls.filter(c => c.method === "editMessageReplyMarkup")).toEqual([
    { method: "editMessageReplyMarkup", params: { chat_id: "100", message_id: 7, reply_markup: { inline_keyboard: [[{ text: "✓ Task · @parf", callback_data: "task" }]] } } },
  ]);
  const notices = tg.calls.filter(c => c.method === "answerCallbackQuery").map(c => c.params.text);
  expect(notices).toHaveLength(2);
  expect(notices).toContain("delivery uncertain; not sent again");
  expect(notices).toContain("already chosen: Task");
});
