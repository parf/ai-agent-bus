// Ask AI answers name a destructive action's Web Face page as a bare relative
// path (Q450); the panel makes exactly those clickable, on this face's origin.
// Nothing else becomes a link: no scheme, no host, no protocol-relative path.

/** A run of answer text, or one face-relative link in it. */
export type AskAIPart = string | { href: string };

const FACE_PATH = /(^|[\s(])(\/[a-z][a-z0-9/_-]*(?:\?[^\s)<>"'`]*)?)/g;

export function askAILinkParts(text: string): AskAIPart[] {
  const parts: AskAIPart[] = [];
  let at = 0;
  for (const m of text.matchAll(FACE_PATH)) {
    let href = m[2]!;
    // Sentence punctuation after a link is not part of it.
    href = href.replace(/[.,;:!?]+$/, "");
    const start = m.index! + m[1]!.length;
    if (start > at) parts.push(text.slice(at, start));
    parts.push({ href });
    at = start + href.length;
  }
  if (at < text.length) parts.push(text.slice(at));
  return parts;
}
