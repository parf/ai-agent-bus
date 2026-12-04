import { expect, test } from "bun:test";
import { askAILinkParts } from "../client/ask-ai-links.ts";

test("the panel links exactly the face-relative paths in an answer", () => {
  expect(askAILinkParts("Open /record-danger?name=%23ai%40parf.us. Then confirm.")).toEqual(
    ["Open ", { href: "/record-danger?name=%23ai%40parf.us" }, ". Then confirm."]);
  expect(askAILinkParts("(/runner?name=%23runner%2Fparf&key=echo&danger=open)")).toEqual(
    ["(", { href: "/runner?name=%23runner%2Fparf&key=echo&danger=open" }, ")"]);
  expect(askAILinkParts("See /docs.v2 or (/docs).")).toEqual(["See /docs.v2 or (", { href: "/docs" }, ")."]);
  expect(askAILinkParts("See /docs/a.b and /docs@archive.")).toEqual(["See /docs/a.b and /docs@archive."]);
  for (const text of ["https://evil.example/record-danger?name=x", "//evil.example/x", "javascript:alert(1)", "a/b?c", "see agent-bus/ls"])
    expect(askAILinkParts(text).every(p => typeof p === "string")).toBe(true);
});
