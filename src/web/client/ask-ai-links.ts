// Ask AI answers are text a model wrote. The panel makes two kinds of target
// clickable and nothing else: a Web Face page named as a bare relative path
// (Q450), on this face's origin, and an http or https URL, which opens in a
// new tab. Any other scheme, a protocol-relative //host and a URL that carries
// a user name stay the text they are.

/** A run of answer text, or one link in it: a face-relative path, or an external URL with its host. */
export type AskAIPart = string | { href: string; host?: string };

export const FACE_HREF = /^\/[a-z][a-z0-9/_-]*(?:\?[^\s)<>"'`]*)?$/;
const BARE_TOKEN = /(^|[\s(])((?:https?:\/\/|\/)[^\s]+)/gi;
const SENTENCE_PUNCTUATION = ".,;:!?)";
const URL_END = ".,;:!?";
// The host starts right after the two slashes: a browser reads `https:///x` and `https:\\x` as other hosts.
const EXTERNAL = /^https?:\/\/[^\s\/<>"'`\\][^\s<>"'`\\]*$/i;

/**
 * The host of an http or https URL the panel may link, or undefined for any
 * other target. The scheme is checked on the text and again on the parsed
 * URL, so nothing a browser would read as another scheme passes. A URL with
 * a user name or password is refused: `https://bank.example@evil.example/`
 * shows one host and opens another.
 */
export function askAIExternalHost(href: string): string | undefined {
  if (!EXTERNAL.test(href)) return undefined;
  let url: URL;
  try { url = new URL(href); } catch { return undefined; }
  if (url.protocol !== "http:" && url.protocol !== "https:") return undefined;
  if (!url.host || url.username || url.password) return undefined;
  return url.host;
}

// A bare URL ends before sentence punctuation and before a ")" that closes a
// bracket opened outside it; a ")" that closes a "(" inside the URL stays.
// One pass: the URL ends after the last character that is neither.
function bareURL(token: string): string {
  let open = 0, end = 0;
  for (let i = 0; i < token.length; i++) {
    const c = token[i]!;
    if (`<>"'\``.includes(c)) break;
    if (c === ")") {
      // Closes a bracket of the sentence, unless one is open inside the URL.
      if (open === 0) continue;
      open--;
    } else if (URL_END.includes(c)) continue;
    else if (c === "(") open++;
    end = i + 1;
  }
  return token.slice(0, end);
}

export function askAILinkParts(text: string): AskAIPart[] {
  const parts: AskAIPart[] = [];
  let at = 0;
  for (const m of text.matchAll(BARE_TOKEN)) {
    const token = m[2]!;
    let part: AskAIPart;
    if (token[0] === "/") {
      // Look at the whole token so an invalid suffix cannot leave a clickable prefix.
      let end = token.length;
      while (end > 0 && SENTENCE_PUNCTUATION.includes(token[end - 1]!)) end--;
      const href = token.slice(0, end);
      if (!FACE_HREF.test(href)) continue;
      part = { href };
    } else {
      const href = bareURL(token);
      const host = askAIExternalHost(href);
      if (host === undefined) continue;
      part = { href, host };
    }
    const start = m.index! + m[1]!.length;
    if (start > at) parts.push(text.slice(at, start));
    parts.push(part);
    at = start + part.href.length;
  }
  if (at < text.length) parts.push(text.slice(at));
  return parts;
}
