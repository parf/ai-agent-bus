import { expect, test } from "bun:test";
import { askAIAtNewest, askAIControlFields, askAIControls, askAIKeyInHelp, askAIOpensOn, HELP_POPUP_OPEN, askAISendsOn, askAITakesQuestions, askAIThread } from "../client/ask-ai-controls.ts";

test("the panel opens the first session and can reset a ready or failed earlier session", () => {
  expect(askAIControls("failed", false)).toEqual(["open"]);
  expect(askAIControls("ready", true)).toEqual(["compact", "reset"]);
  expect(askAIControls("failed", true)).toEqual(["reset"]);
  for (const state of ["starting", "disabled", undefined]) expect(askAIControls(state, true)).toEqual([]);
});

test("the start and reset actions send only an enabled runtime choice, and an empty selection uses the saved choice", () => {
  expect(askAIControlFields("open", "claude", ["claude"])).toEqual({ action: "open", runtime: "claude" });
  expect(askAIControlFields("reset", "opencode", ["claude", "opencode"])).toEqual({ action: "reset", runtime: "opencode" });
  expect(askAIControlFields("open", "", ["claude"])).toEqual({ action: "open" });
  expect(askAIControlFields("compact", "claude", ["claude"])).toEqual({ action: "compact" });
  expect(askAIControlFields("reset", "codex", ["claude"])).toBeUndefined();
  expect(askAIControlFields("open", "/usr/bin/claude", ["claude"])).toBeUndefined();
  expect(askAIControlFields("status", "claude", ["claude"])).toBeUndefined();
});

test("Ctrl+Enter sends, Cmd+Enter too on macOS, and plain Enter stays a newline", () => {
  const key = (k: string, ctrlKey = false, metaKey = false, isComposing = false) => ({ key: k, ctrlKey, metaKey, isComposing });
  for (const mac of [false, true]) {
    expect(askAISendsOn(key("Enter", true), mac)).toBe(true);
    expect(askAISendsOn(key("Enter"), mac)).toBe(false);
    expect(askAISendsOn(key("a", true), mac)).toBe(false);
    expect(askAISendsOn(key("Enter", true, false, true), mac)).toBe(false);
  }
  expect(askAISendsOn(key("Enter", false, true), true)).toBe(true);
  expect(askAISendsOn(key("Enter", false, true), false)).toBe(false);
});

test("the a key opens Ask AI only alone, outside a field, and not as the end of a g chord", () => {
  const key = (k: string, mods: Partial<Record<"ctrlKey" | "metaKey" | "altKey" | "shiftKey", boolean>> = {}) =>
    ({ key: k, ctrlKey: false, metaKey: false, altKey: false, shiftKey: false, ...mods });
  expect(askAIOpensOn(key("a"), false, false)).toBe(true);
  // Focus in an input, textarea, select or contenteditable.
  expect(askAIOpensOn(key("a"), true, false)).toBe(false);
  for (const mod of ["ctrlKey", "metaKey", "altKey", "shiftKey"] as const) expect(askAIOpensOn(key("a", { [mod]: true }), false, false)).toBe(false);
  // `g a` stays the navigation chord.
  expect(askAIOpensOn(key("a"), false, true)).toBe(false);
  for (const other of ["A", "b", "Enter", "Escape"]) expect(askAIOpensOn(key(other), false, false)).toBe(false);
});

test("the question box takes text only while the session is ready", () => {
  expect(askAITakesQuestions("ready")).toBe(true);
  for (const state of ["starting", "failed", "disabled", undefined]) expect(askAITakesQuestions(state)).toBe(false);
});

test("the thread runs oldest first, shows Working until the answer, and marks where a new session began", () => {
  const job = (session: string, question: string, state: string, message?: string) => ({ session, question, state, message });
  expect(askAIThread([])).toEqual([]);
  expect(askAIThread([
    job("s1", "first", "answer", "one"),
    job("s1", "second", "failed", "not delivered"),
    job("s2", "third", "accepted"),
  ])).toMatchObject([
    { who: "You", text: "first" }, { who: "Ask AI", text: "one" },
    { who: "You", text: "second" }, { who: "Ask AI", text: "not delivered" },
    { who: "", text: "New session" },
    { who: "You", text: "third" }, { who: "Ask AI", text: "Working…" },
  ]);
  // Q452: only an accepted job is being worked on; an ended one shows its message and nothing else.
  expect(askAIThread([job("s1", "q", "accepted")]).at(-1)).toEqual({ who: "Ask AI", text: "Working…", at: undefined });
  expect(askAIThread([job("s1", "q", "interrupted", "Interrupted.")]).at(-1)).toEqual({ who: "Ask AI", text: "Interrupted.", at: undefined });
  expect(askAIThread([job("s1", "q", "answer", "the whole answer")]).at(-1)).toEqual({ who: "Ask AI", text: "the whole answer", at: undefined });
});

test("a question without an answer for 90 s says so, and nothing fails", () => {
  const at = (now: number) => askAIThread([{ question: "q", state: "accepted", session: "s1", started: 1_000 }], now).at(-1)!.text;
  expect(at(90_999)).toBe("Working…");
  expect(at(91_000)).toBe("No answer yet. The AI may still be working. You can wait, or select Stop this question.");
});

test("a live update follows the newest message only from the bottom of the thread", () => {
  expect(askAIAtNewest({ scrollTop: 600, scrollHeight: 1000, clientHeight: 400 })).toBe(true);
  expect(askAIAtNewest({ scrollTop: 595, scrollHeight: 1000, clientHeight: 400 })).toBe(true);
  // After (i), or scrolled up to read.
  expect(askAIAtNewest({ scrollTop: 0, scrollHeight: 1000, clientHeight: 400 })).toBe(false);
  expect(askAIAtNewest({ scrollTop: 500, scrollHeight: 1000, clientHeight: 400 })).toBe(false);
  // A thread shorter than the panel is at its newest.
  expect(askAIAtNewest({ scrollTop: 0, scrollHeight: 300, clientHeight: 400 })).toBe(true);
});

test("a key pressed inside an open help popup is the popup's, so `a` there does not click the Ask AI opener", () => {
  // The popup's Copy button sits inside the open popover; a button anywhere else does not.
  const inside = { closest: (selector: string) => selector === HELP_POPUP_OPEN ? {} : null };
  const outside = { closest: () => null };
  expect(askAIKeyInHelp(inside)).toBe(true);
  expect(askAIKeyInHelp(outside)).toBe(false);
  expect(askAIKeyInHelp(null)).toBe(false);
  // The selector names the face's help popup only while it is open: a closed one in the page holds no focus.
  expect(HELP_POPUP_OPEN).toBe(".context-help:popover-open");
  const key = { key: "a", ctrlKey: false, metaKey: false, altKey: false, shiftKey: false };
  expect(askAIOpensOn(key, false || askAIKeyInHelp(inside), false)).toBe(false);
  expect(askAIOpensOn(key, false || askAIKeyInHelp(outside), false)).toBe(true);
});
