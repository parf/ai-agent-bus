// Ask AI answers are markdown a model wrote, partly from page text it does not
// control. They are parsed into a small tree and built from DOM elements and
// text nodes only: there is no HTML sink, so raw HTML in an answer shows as
// the text it is. A link becomes an anchor only for a face-relative path or
// an http or https URL, the same rule as a bare one in the text
// (ask-ai-links.ts); any other target, such as //host, javascript:, data: or
// vbscript:, stays text. An external link opens in a new tab and shows its
// host beside a label that does not already say it.
import { askAIExternalHost, askAILinkParts, FACE_HREF } from "./ask-ai-links.ts";

export type AskAIInline =
  | string
  | { kind: "code"; text: string }
  | { kind: "strong" | "em"; parts: AskAIInline[] }
  // host is set for an external link; show names it beside the label.
  | { kind: "link"; href: string; parts: AskAIInline[]; host?: string; show?: boolean };

export type AskAIBlock =
  | { kind: "heading"; level: number; parts: AskAIInline[] }
  | { kind: "paragraph"; parts: AskAIInline[] }
  | { kind: "list"; ordered: boolean; items: AskAIInline[][] }
  | { kind: "quote"; blocks: AskAIBlock[] }
  | { kind: "code"; text: string };

// Inline patterns can retry within a line. Cap their input and use only the
// linear bare-link scan on longer lines.
const INLINE_LIMIT = 4096;
const INLINE = /`([^`\n]+)`|\*\*([^\n]+?)\*\*|\*([^*\s][^*\n]*?)\*|\[([^\]\n]+)\]\(((?:[^()\s]|\([^()\s]*\))+)\)/g;

function plain(text: string): AskAIInline[] {
  return askAILinkParts(text).map(part => typeof part === "string" ? part
    : part.host === undefined ? { kind: "link", href: part.href, parts: [part.href] }
    : { kind: "link", href: part.href, parts: [part.href], host: part.host });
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
    else {
      const host = askAIExternalHost(href!);
      // The label is the model's word for the target, so the host goes beside it unless the label is the target.
      if (host !== undefined) node = { kind: "link", href: href!, parts: [label!], host, show: label !== href && label !== host };
      // Neither a face page nor an http or https URL: the link stays as the text the model wrote.
      else node = whole;
    }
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
const QUOTE = /^\s*>\s?/;
// A quote inside a quote parses again; deeper marks stay text.
const QUOTE_DEPTH = 3;

export function askAIMarkdown(text: string, depth = 0): AskAIBlock[] {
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
    if (depth < QUOTE_DEPTH && QUOTE.test(line)) {
      flush();
      const quoted: string[] = [];
      for (; i < lines.length && QUOTE.test(lines[i]!); i++) quoted.push(lines[i]!.replace(QUOTE, ""));
      i--;
      blocks.push({ kind: "quote", blocks: askAIMarkdown(quoted.join("\n"), depth + 1) });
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
  return parts.flatMap((part): (Node | string)[] => {
    if (typeof part === "string") return [part];
    if (part.kind === "code") {
      const code = document.createElement("code");
      code.textContent = part.text;
      return [code];
    }
    const node = document.createElement(part.kind === "link" ? "a" : part.kind);
    node.append(...inlineNodes(part.parts));
    if (part.kind !== "link") return [node];
    // The target is a face-relative path or an http or https URL by construction
    // (FACE_HREF, askAIExternalHost), and reaches the anchor as an attribute only.
    node.setAttribute("href", part.href);
    if (part.host === undefined) return [node];
    node.setAttribute("target", "_blank");
    node.setAttribute("rel", "noopener noreferrer");
    if (!part.show) return [node];
    const host = document.createElement("span");
    host.className = "ask-ai-link-host";
    host.textContent = ` (${part.host})`;
    return [node, host];
  });
}

function blockNodes(blocks: AskAIBlock[]): Node[] {
  return blocks.map(block => {
    if (block.kind === "code") {
      const pre = document.createElement("pre");
      pre.textContent = block.text;
      return pre;
    }
    if (block.kind === "quote") {
      const quote = document.createElement("blockquote");
      quote.append(...blockNodes(block.blocks));
      return quote;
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

/** The answer as elements and text nodes; nothing here parses HTML. */
export function askAIMarkdownNodes(text: string): Node[] {
  return blockNodes(askAIMarkdown(text));
}
