// Ask AI answers are markdown a model wrote, partly from page text it does not
// control. They are parsed into a small tree and built from DOM elements and
// text nodes only: there is no HTML sink, so raw HTML in an answer shows as
// the text it is. A link becomes an anchor only for a face-relative path, the
// same rule as a bare path in the text (ask-ai-links.ts); any other target,
// such as https:, //host, javascript: or data:, stays text.
import { askAILinkParts, FACE_HREF } from "./ask-ai-links.ts";

export type AskAIInline =
  | string
  | { kind: "code"; text: string }
  | { kind: "strong" | "em"; parts: AskAIInline[] }
  | { kind: "link"; href: string; parts: AskAIInline[] };

export type AskAIBlock =
  | { kind: "heading"; level: number; parts: AskAIInline[] }
  | { kind: "paragraph"; parts: AskAIInline[] }
  | { kind: "list"; ordered: boolean; items: AskAIInline[][] }
  | { kind: "code"; text: string };

// Inline patterns can retry within a line. Cap their input and use only the
// linear bare-link scan on longer lines.
const INLINE_LIMIT = 4096;
const INLINE = /`([^`\n]+)`|\*\*([^\n]+?)\*\*|\*([^*\s][^*\n]*?)\*|\[([^\]\n]+)\]\(([^)\s]+)\)/g;

function plain(text: string): AskAIInline[] {
  return askAILinkParts(text).map(part => typeof part === "string" ? part : { kind: "link", href: part.href, parts: [part.href] });
}

export function askAIInline(text: string): AskAIInline[] {
  if (text.length > INLINE_LIMIT) return plain(text);
  const parts: AskAIInline[] = [];
  let at = 0;
  for (const m of text.matchAll(INLINE)) {
    const [whole, code, strong, em, label, href] = m;
    let node: AskAIInline;
    if (code !== undefined) node = { kind: "code", text: code };
    else if (strong !== undefined) node = { kind: "strong", parts: askAIInline(strong) };
    else if (em !== undefined) node = { kind: "em", parts: askAIInline(em) };
    else if (FACE_HREF.test(href!)) node = { kind: "link", href: href!, parts: [label!] };
    // Not a face page: the link stays as the text the model wrote.
    else node = whole;
    if (m.index! > at) parts.push(...plain(text.slice(at, m.index)));
    // Text kept as written is still only text: no link is made inside it.
    parts.push(node);
    at = m.index! + whole.length;
  }
  if (at < text.length) parts.push(...plain(text.slice(at)));
  return parts;
}

const ITEM = /^\s*(?:([-*+])|\d{1,9}[.)])\s+(.*)$/;
const HEADING = /^(#{1,6})\s+/;

export function askAIMarkdown(text: string): AskAIBlock[] {
  const blocks: AskAIBlock[] = [];
  let paragraph: string[] = [];
  const flush = () => {
    if (paragraph.length) {
      const parts = paragraph.flatMap((line, i) => i === 0 ? askAIInline(line) : ["\n", ...askAIInline(line)]);
      blocks.push({ kind: "paragraph", parts });
    }
    paragraph = [];
  };
  const lines = text.replace(/\r\n?/g, "\n").split("\n");
  for (let i = 0; i < lines.length; i++) {
    const line = lines[i]!;
    if (/^\s*```/.test(line)) {
      flush();
      const code: string[] = [];
      // An unclosed fence takes the rest of the answer.
      for (i++; i < lines.length && !/^\s*```\s*$/.test(lines[i]!); i++) code.push(lines[i]!);
      blocks.push({ kind: "code", text: code.join("\n") });
      continue;
    }
    const heading = HEADING.exec(line);
    if (heading) {
      flush();
      const title = line.slice(heading[0].length).trimEnd();
      let end = title.length;
      while (title[end - 1] === "#") end--;
      // A closing run needs whitespace before it. If it starts the title,
      // the heading prefix already consumed that whitespace.
      const closes = end !== title.length && (end === 0 || /\s/.test(title[end - 1]!));
      const content = closes ? title.slice(0, end).trimEnd() : title;
      blocks.push({ kind: "heading", level: heading[1]!.length, parts: askAIInline(content) });
      continue;
    }
    const item = ITEM.exec(line);
    if (item) {
      flush();
      const ordered = item[1] === undefined;
      const last = blocks.at(-1);
      const list = last?.kind === "list" && last.ordered === ordered && lines[i - 1]?.trim() !== ""
        ? last : { kind: "list" as const, ordered, items: [] };
      if (list !== last) blocks.push(list);
      list.items.push(askAIInline(item[2]!));
      continue;
    }
    if (line.trim() === "") flush();
    else paragraph.push(line);
  }
  flush();
  return blocks;
}

function inlineNodes(parts: AskAIInline[]): (Node | string)[] {
  return parts.map(part => {
    if (typeof part === "string") return part;
    if (part.kind === "code") {
      const code = document.createElement("code");
      code.textContent = part.text;
      return code;
    }
    const node = document.createElement(part.kind === "link" ? "a" : part.kind);
    // The href is a face-relative path by construction (FACE_HREF, askAILinkParts).
    if (part.kind === "link") (node as HTMLAnchorElement).href = part.href;
    node.append(...inlineNodes(part.parts));
    return node;
  });
}

/** The answer as elements and text nodes; nothing here parses HTML. */
export function askAIMarkdownNodes(text: string): Node[] {
  return askAIMarkdown(text).map(block => {
    if (block.kind === "code") {
      const pre = document.createElement("pre");
      pre.textContent = block.text;
      return pre;
    }
    if (block.kind === "list") {
      const list = document.createElement(block.ordered ? "ol" : "ul");
      for (const item of block.items) {
        const li = document.createElement("li");
        li.append(...inlineNodes(item));
        list.append(li);
      }
      return list;
    }
    // A bubble is small: answer headings start at h3.
    const node = document.createElement(block.kind === "heading" ? "h" + Math.min(6, block.level + 2) : "p");
    node.append(...inlineNodes(block.parts));
    return node;
  });
}
