import { expect, test } from "bun:test";
import { askAIControls, askAISendsOn } from "../client/ask-ai-controls.ts";

test("Start again shows only when the session has failed or stopped; a running one offers Compact alone", () => {
  expect(askAIControls("ready")).toEqual(["compact"]);
  expect(askAIControls("ready")).not.toContain("reset");
  // A stop or a lapse reports the session as failed, with the stop's reason.
  expect(askAIControls("failed")).toEqual(["reset"]);
  for (const state of ["starting", "disabled", undefined]) expect(askAIControls(state)).toEqual([]);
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
