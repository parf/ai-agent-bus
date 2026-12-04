// Ask AI answers name a destructive action's Web Face page as a bare relative
// path (Q450); the panel makes exactly those clickable, on this face's origin.
// Nothing else becomes a link: no scheme, no host, no protocol-relative path.

/** A run of answer text, or one face-relative link in it. */
export type AskAIPart = string | { href: string };

export const FACE_HREF = /^\/[a-z][a-z0-9/_-]*(?:\?[^\s)<>"'`]*)?$/;
const BARE_TOKEN = /(^|[\s(])(\/[^\s]+)/g;
const SENTENCE_PUNCTUATION = ".,;:!?)";

export function askAILinkParts(text: string): AskAIPart[] {
  const parts: AskAIPart[] = [];
  let at = 0;
  for (const m of text.matchAll(BARE_TOKEN)) {
    const token = m[2]!;
    // Look at the whole token so an invalid suffix cannot leave a clickable prefix.
    let end = token.length;
    while (end > 0 && SENTENCE_PUNCTUATION.includes(token[end - 1]!)) end--;
    const href = token.slice(0, end);
    if (!FACE_HREF.test(href)) continue;
    const start = m.index! + m[1]!.length;
    if (start > at) parts.push(text.slice(at, start));
    parts.push({ href });
    at = start + href.length;
  }
  if (at < text.length) parts.push(text.slice(at));
  return parts;
}
