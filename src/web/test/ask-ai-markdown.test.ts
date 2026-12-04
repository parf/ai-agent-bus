import { expect, spyOn, test } from "bun:test";
import { askAIMarkdown, type AskAIBlock, type AskAIInline } from "../client/ask-ai-markdown.ts";

function inlines(blocks: AskAIBlock[]): AskAIInline[] {
  const walk = (parts: AskAIInline[]): AskAIInline[] => parts.flatMap(p => typeof p === "string" || p.kind === "code" ? [p] : [p, ...walk(p.parts)]);
  return blocks.flatMap(b => b.kind === "code" ? [] : b.kind === "list" ? b.items.flatMap(walk) : walk(b.parts));
}
const links = (text: string) => inlines(askAIMarkdown(text)).flatMap(p => typeof p !== "string" && p.kind === "link" ? [p.href] : []);
const kinds = (text: string) => inlines(askAIMarkdown(text)).flatMap(p => typeof p === "string" ? [] : [p.kind]);

// The XSS line: an answer is model output. The tree has no node that carries
// markup or an attribute, and the builder makes elements and text nodes only.
test("an answer with a script tag, an onerror attribute and a javascript: link renders inert", () => {
  const hostile = [
    "<script>alert(1)</script>",
    '<img src=x onerror="alert(1)">',
    "[click](javascript:alert(1)) [data](data:text/html,<script>alert(1)</script>)",
    "[out](https://evil.example/x) [near](//evil.example/x) [up](../etc) **<b onclick=alert(1)>bold</b>**",
    "```\n<script>alert(2)</script>\n```",
  ].join("\n\n");
  const blocks = askAIMarkdown(hostile);
  expect(links(hostile)).toEqual([]);
  // Only the node kinds the builder knows, and every hostile fragment survives as plain text.
  for (const kind of kinds(hostile)) expect(["strong", "em", "code"]).toContain(kind);
  const text = JSON.stringify(blocks);
  for (const kept of ["<script>alert(1)</script>", "onerror=", "javascript:alert(1)", "https://evil.example/x", "onclick=alert(1)"]) expect(text).toContain(kept);
  expect(blocks.map(b => b.kind)).toEqual(["paragraph", "paragraph", "paragraph", "paragraph", "code"]);
  expect(blocks.at(-1)).toEqual({ kind: "code", text: "<script>alert(2)</script>" });
});

test("headings, bold, lists, code and face-relative links render, and a face page link stays clickable", () => {
  const blocks = askAIMarkdown("# Agents\n\nAs **parf** I see `#mail/parf`:\n\n- one\n- *two*\n\n1. first\n2) second\n\nRemove it at [the danger page](/record-danger?name=%23mail) or /agents.");
  expect(blocks.map(b => b.kind)).toEqual(["heading", "paragraph", "list", "list", "paragraph"]);
  expect(blocks[0]).toEqual({ kind: "heading", level: 1, parts: ["Agents"] });
  expect(blocks[1]).toEqual({ kind: "paragraph", parts: ["As ", { kind: "strong", parts: ["parf"] }, " I see ", { kind: "code", text: "#mail/parf" }, ":"] });
  expect(blocks[2]).toMatchObject({ ordered: false, items: [["one"], [{ kind: "em", parts: ["two"] }]] });
  expect(blocks[3]).toMatchObject({ ordered: true, items: [["first"], ["second"]] });
  expect(links("Remove it at [the danger page](/record-danger?name=%23mail) or /agents.")).toEqual(["/record-danger?name=%23mail", "/agents"]);
});

test("inline matching stays bounded even for a line as long as a whole answer", () => {
  const long = "x".repeat(15_920) + " **literal**";
  const short = "**short**";
  const matchAll = RegExp.prototype[Symbol.matchAll];
  const scans: { pattern: RegExp; text: string }[] = [];
  const calls = spyOn(RegExp.prototype, Symbol.matchAll).mockImplementation(function (this: RegExp, text: string) {
    scans.push({ pattern: this, text });
    return matchAll.call(this, text);
  });
  let heading: AskAIBlock[];
  let paragraph: AskAIBlock[];
  try {
    heading = askAIMarkdown(`## ${long} ###  `);
    paragraph = askAIMarkdown(`${long}\n${short}\n/agents`);
  } finally {
    calls.mockRestore();
  }
  // The Markdown pattern sees the emphasis markup. The bare-link scan sees
  // only its content and can also scan a full long line.
  const inline = scans.find(scan => scan.text === short)?.pattern;
  expect(inline).toBeDefined();
  const lengths = scans.filter(scan => scan.pattern === inline).map(scan => scan.text.length);
  expect(Math.max(...lengths)).toBeLessThanOrEqual(4096);
  expect(heading).toEqual([{ kind: "heading", level: 2, parts: [long] }]);
  expect(paragraph).toEqual([{ kind: "paragraph", parts: [
    long, "\n", { kind: "strong", parts: ["short"] }, "\n", { kind: "link", href: "/agents", parts: ["/agents"] },
  ] }]);
});

test("long lines keep bare confirmation links and leave inline markup literal", () => {
  const prefix = "x".repeat(4_096) + " **bold** and `code`. Remove it at ";
  const href = "/record-danger?name=%23mail%2Fparf%40parf.us";
  expect(askAIMarkdown(prefix + href + ".")).toEqual([{ kind: "paragraph", parts: [
    prefix, { kind: "link", href, parts: [href] }, ".",
  ] }]);
  expect(kinds("x".repeat(1_140) + " **bold** and `code`")).toEqual(["strong", "code"]);
});

test("headings keep a trailing hash attached to the title", () => {
  expect(askAIMarkdown("## Using C#\n## Using C# ###\n## ###")).toEqual([
    { kind: "heading", level: 2, parts: ["Using C#"] },
    { kind: "heading", level: 2, parts: ["Using C#"] },
    { kind: "heading", level: 2, parts: [] },
  ]);
});
