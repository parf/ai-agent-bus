import { expect, spyOn, test } from "bun:test";
import { askAIMarkdown, askAIMarkdownNodes, type AskAIBlock, type AskAIInline } from "../client/ask-ai-markdown.ts";

function inlines(blocks: AskAIBlock[]): AskAIInline[] {
  const walk = (parts: AskAIInline[]): AskAIInline[] => parts.flatMap(p => typeof p === "string" || p.kind === "code" ? [p] : [p, ...walk(p.parts)]);
  return blocks.flatMap(b => b.kind === "code" ? [] : b.kind === "quote" ? inlines(b.blocks) : b.kind === "list" ? b.items.flatMap(walk) : walk(b.parts));
}
const links = (text: string) => inlines(askAIMarkdown(text)).flatMap(p => typeof p !== "string" && p.kind === "link" ? [p.href] : []);
const kinds = (text: string) => inlines(askAIMarkdown(text)).flatMap(p => typeof p === "string" ? [] : [p.kind]);

// The XSS line: an answer is model output. The tree has no node that carries
// markup or an attribute, and the builder makes elements and text nodes only.
test("an answer with a script tag, an onerror attribute and javascript:, data:, vbscript: and //host links renders inert", () => {
  const hostile = [
    "<script>alert(1)</script>",
    '<img src=x onerror="alert(1)">',
    "[click](javascript:alert(1)) [data](data:text/html,<script>alert(1)</script>)",
    "[vb](vbscript:msgbox(1)) [near](//evil.example/x) [up](../etc) [user](https://bank.example@evil.example/x) **<b onclick=alert(1)>bold</b>**",
    "javascript:alert(3) data:text/html,x vbscript:x //evil.example/y JAVASCRIPT:alert(4) [caps](JavaScript:alert(5))",
    "```\n<script>alert(2)</script>\n```",
  ].join("\n\n");
  const blocks = askAIMarkdown(hostile);
  expect(links(hostile)).toEqual([]);
  // Only the node kinds the builder knows, and every hostile fragment survives as plain text.
  for (const kind of kinds(hostile)) expect(["strong", "em", "code"]).toContain(kind);
  const text = JSON.stringify(blocks);
  for (const kept of ["<script>alert(1)</script>", "onerror=", "javascript:alert(1)", "vbscript:msgbox(1)", "//evil.example/x", "https://bank.example@evil.example/x", "onclick=alert(1)", "JavaScript:alert(5)"]) expect(text).toContain(kept);
  expect(blocks.map(b => b.kind)).toEqual(["paragraph", "paragraph", "paragraph", "paragraph", "paragraph", "code"]);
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

// T-84: the owner's "render links as links". Only http and https open, in a
// new tab, and a label that hides its target has the host beside it.
test("bare and markdown http links are clickable, and a label that is not the target shows the host", () => {
  const slack = "https://realmo.slack.com/archives/C0123ABCD/p1764800000123456";
  expect(askAIMarkdown(`See ${slack}.`)).toEqual([{ kind: "paragraph", parts: [
    "See ", { kind: "link", href: slack, parts: [slack], host: "realmo.slack.com" }, ".",
  ] }]);
  expect(askAIMarkdown("[the thread](https://realmo.slack.com/archives/C1) and [http://a.example](http://a.example) and [bank.example](https://evil.example/login)")).toEqual([{ kind: "paragraph", parts: [
    { kind: "link", href: "https://realmo.slack.com/archives/C1", parts: ["the thread"], host: "realmo.slack.com", show: true },
    " and ", { kind: "link", href: "http://a.example", parts: ["http://a.example"], host: "a.example", show: false },
    " and ", { kind: "link", href: "https://evil.example/login", parts: ["bank.example"], host: "evil.example", show: true },
  ] }]);
});

test("a bare URL ends before sentence punctuation and an unmatched bracket, and keeps balanced ones", () => {
  for (const [text, href] of [
    ["Read https://a.example/x.", "https://a.example/x"],
    ["Read https://a.example/x, then", "https://a.example/x"],
    ["Is it https://a.example/x?y=1;z=2?", "https://a.example/x?y=1;z=2"],
    ["Now: https://a.example/x!", "https://a.example/x"],
    ["at https://a.example/x: yes", "https://a.example/x"],
    ["(see https://a.example/x)", "https://a.example/x"],
    ["(see https://a.example/x).", "https://a.example/x"],
    ["https://en.wikipedia.org/wiki/Bus_(computing)", "https://en.wikipedia.org/wiki/Bus_(computing)"],
    ["(https://en.wikipedia.org/wiki/Bus_(computing)).", "https://en.wikipedia.org/wiki/Bus_(computing)"],
    ["https://a.example/x)_(y)", "https://a.example/x)_(y)"],
    ["(https://a.example/x)_(y)).", "https://a.example/x)_(y)"],
    ["https://a.example/(x", "https://a.example/(x"],
    ["<https://a.example/x>", undefined],
    ["HTTPS://A.example/x", "HTTPS://A.example/x"],
  ] as const) expect([text, links(text)]).toEqual([text, href === undefined ? [] : [href]]);
  expect(links("[a page](https://en.wikipedia.org/wiki/Bus_(computing))")).toEqual(["https://en.wikipedia.org/wiki/Bus_(computing)"]);
});

// A bare URL is trimmed on the long-line path too, where a line can be a whole answer.
test("trimming a bare URL is one pass, however many brackets close it", () => {
  const url = "https://a.example/x";
  const started = performance.now();
  expect(links(url + ")".repeat(400_000))).toEqual([url]);
  expect(links(url + "(" + ").".repeat(200_000))).toEqual([url + "()"]);
  expect(performance.now() - started).toBeLessThan(1_500);
}, 4_000);

test("a quote line renders as a blockquote with its own blocks, and deep nesting stays text", () => {
  expect(askAIMarkdown("He said:\n> quote one\n> - item\n\nafter")).toEqual([
    { kind: "paragraph", parts: ["He said:"] },
    { kind: "quote", blocks: [{ kind: "paragraph", parts: ["quote one"] }, { kind: "list", ordered: false, items: [["item"]] }] },
    { kind: "paragraph", parts: ["after"] },
  ]);
  const deep = askAIMarkdown(">".repeat(5000) + " x");
  let depth = 0;
  for (let b: AskAIBlock | undefined = deep[0]; b?.kind === "quote"; b = b.blocks[0]) depth++;
  expect(depth).toBe(3);
});

// The builder's only sinks: createElement, setAttribute, textContent, className and append.
// A write to innerHTML, outerHTML or the href property throws here.
class FakeElement {
  attrs = new Map<string, string>();
  children: (FakeElement | string)[] = [];
  text: string | undefined;
  className = "";
  constructor(readonly tag: string) {}
  setAttribute(name: string, value: string) { this.attrs.set(name, value); }
  append(...nodes: (FakeElement | string)[]) { this.children.push(...nodes); }
  set textContent(value: string) { this.text = value; }
  set innerHTML(_: string) { throw new Error("innerHTML is an HTML sink"); }
  set outerHTML(_: string) { throw new Error("outerHTML is an HTML sink"); }
  set href(_: string) { throw new Error("the href is set as an attribute only"); }
  insertAdjacentHTML() { throw new Error("insertAdjacentHTML is an HTML sink"); }
}
function render(text: string): FakeElement[] {
  const real = (globalThis as { document?: unknown }).document;
  (globalThis as { document?: unknown }).document = { createElement: (tag: string) => new FakeElement(tag) };
  try { return askAIMarkdownNodes(text) as unknown as FakeElement[]; } finally { (globalThis as { document?: unknown }).document = real; }
}
const flat = (nodes: (FakeElement | string)[]): (FakeElement | string)[] => nodes.flatMap(n => typeof n === "string" ? [n] : [n, ...flat(n.children)]);

test("a link reaches the page as an href attribute and text nodes, with no HTML sink", () => {
  const nodes = flat(render("Go to [the <b>thread</b>](https://realmo.slack.com/archives/C1?a=b&c=d) or /agents or https://a.example/x.\n\n> quoted <i>raw</i>\n\n[x](javascript:alert(1)) [y](https://a.example/?q=\"><script>) <img src=x onerror=alert(1)>"));
  const elements = nodes.filter((n): n is FakeElement => typeof n !== "string");
  expect(elements.map(e => e.tag)).toEqual(["p", "a", "span", "a", "a", "blockquote", "p", "p"]);
  const [external, face, bare] = elements.filter(e => e.tag === "a");
  // Raw HTML in a label is the label's text, not markup.
  expect(external!.children).toEqual(["the <b>thread</b>"]);
  expect([...external!.attrs]).toEqual([["href", "https://realmo.slack.com/archives/C1?a=b&c=d"], ["target", "_blank"], ["rel", "noopener noreferrer"]]);
  expect([...face!.attrs]).toEqual([["href", "/agents"]]);
  expect([...bare!.attrs]).toEqual([["href", "https://a.example/x"], ["target", "_blank"], ["rel", "noopener noreferrer"]]);
  // An external link with a label also has its host span; it is checked in the next test.
  expect(nodes.filter(n => typeof n === "string")).toEqual([
    "Go to ", "the <b>thread</b>", " or ", "/agents", " or ", "https://a.example/x", ".", "quoted <i>raw</i>", "[x](javascript:alert(1))", " ", "[y](https://a.example/?q=\"><script>)", " <img src=x onerror=alert(1)>",
  ]);
});

test("the host stands beside an external link whose label does not show it", () => {
  const [p] = render("[the thread](https://realmo.slack.com/archives/C1) https://a.example/x");
  expect(p!.children.map(c => typeof c === "string" ? c : [c.tag, c.className, c.text ?? c.children.join("")])).toEqual([
    ["a", "", "the thread"], ["span", "ask-ai-link-host", " (realmo.slack.com)"], " ", ["a", "", "https://a.example/x"],
  ]);
});
