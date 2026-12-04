import { expect, test } from "bun:test";
import { ASK_AI_CHANNEL_INSTRUCTIONS, ASK_AI_DESTRUCTIVE } from "../../mcp/ask-ai-instructions.ts";
import { aiOffered, capabilities } from "../capability-list.ts";
import { askAILinkParts } from "../client/ask-ai-links.ts";
import { match, paths } from "../router.ts";
import "../server.ts";

// Q450: a destructive action is answered with its Web Face page, never made.
test("every destructive capability the admin MCP offers has its face page or a terminal command", () => {
  const destructive = capabilities.filter(c => aiOffered(c) && c.destructive).map(c => c.id);
  expect(ASK_AI_DESTRUCTIVE.map(d => d.id).sort()).toEqual(destructive.sort());
  for (const d of ASK_AI_DESTRUCTIVE) {
    expect(!!d.link !== !!d.command).toBe(true);
    expect(ASK_AI_CHANNEL_INSTRUCTIONS).toContain(d.link ?? d.command!);
  }
  // No face form: the MCP-only mount removal and the token rotation the face never does.
  expect(ASK_AI_DESTRUCTIVE.filter(d => d.command).map(d => d.id)).toEqual(["credential.rotate", "mount.remove"]);
});

test("every mapped link is a page the face's router answers", () => {
  expect(paths().length).toBeGreaterThan(10);
  for (const d of ASK_AI_DESTRUCTIVE.filter(d => d.link)) {
    const path = d.link!.split("?")[0]!;
    expect({ id: d.id, page: !!match("GET", path).route }).toEqual({ id: d.id, page: true });
  }
});

test("the panel links exactly the face-relative paths in an answer", () => {
  expect(askAILinkParts("Open /record-danger?name=%23ai%40parf.us. Then confirm.")).toEqual(
    ["Open ", { href: "/record-danger?name=%23ai%40parf.us" }, ". Then confirm."]);
  expect(askAILinkParts("(/runner?name=%23runner%2Fparf&key=echo&danger=open)")).toEqual(
    ["(", { href: "/runner?name=%23runner%2Fparf&key=echo&danger=open" }, ")"]);
  expect(askAILinkParts("See /docs.v2 or (/docs).")).toEqual(["See /docs.v2 or (", { href: "/docs" }, ")."]);
  expect(askAILinkParts("See /docs/a.b and /docs@archive.")).toEqual(["See /docs/a.b and /docs@archive."]);
  for (const text of ["https://evil.example/record-danger?name=x", "//evil.example/x", "javascript:alert(1)", "a/b?c", "see agent-bus/ls"])
    expect(askAILinkParts(text).every(p => typeof p === "string")).toBe(true);
  for (const d of ASK_AI_DESTRUCTIVE.filter(d => d.link)) {
    const filled = d.link!.replace(/<[a-z]+>/g, "x");
    expect(askAILinkParts(`go to ${filled}`)).toEqual(["go to ", { href: filled }]);
  }
});
