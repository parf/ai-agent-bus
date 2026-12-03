import { expect, test } from "bun:test";
import { askAIControls } from "../client/ask-ai-controls.ts";

test("a failed start offers Reset as its only recovery, and no other state offers more than a ready one", () => {
  expect(askAIControls("ready")).toEqual(["reset", "compact"]);
  expect(askAIControls("failed")).toEqual(["reset"]);
  for (const state of ["starting", "disabled", undefined]) expect(askAIControls(state)).toEqual([]);
});
