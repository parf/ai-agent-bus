import type { Envelope } from "./bus.ts";

// A message is a frame, a blank line, then the body. The frame is ours and
// comes first; every body line starts with MARK, so a line without it is
// never the sender's (docs/06-launchers.md#message-layout).
const MARK = "> ";
const FIELD = " · ";

// Controls, the other Unicode line breaks and bidi marks, shown as \uXXXX. A
// body keeps its LF and tab, so code still reads.
const HIDDEN = /[\x00-\x08\x0b-\x1f\x7f-\x9f\u061c\u200e\u200f\u2028-\u202e\u2066-\u2069]/g;
const escape = (c: string) => `\\u${c.charCodeAt(0).toString(16).padStart(4, "0")}`;

// A value of these alone needs no quotes: none is a space or a separator. In quotes only printable ASCII
// stands for itself, without the quote and the backslash.
const PLAIN = /^[A-Za-z0-9._:@#/+=-]+$/;
const ID = /^[0-9a-f]{16}$/;

/** A value as one line of printable ASCII, for a field that has its own bounds. */
export const ascii = (s: string): string => s.replace(/[^\x20-\x7e]|["\\]/g, escape);
const quoted = (s: string): string => `"${ascii(s)}"`;

/** A name, topic, tag or id as one field of one line: a plain token, or quoted. */
export const label = (s: string): string => PLAIN.test(s) ? s : quoted(s);

const marked = (body: string): string =>
  body.replace(/\r\n/g, "\n").replace(HIDDEN, escape).split("\n").map((line) => MARK + line).join("\n");

const fields = (...all: (string | false | 0 | undefined)[]): string => all.filter(Boolean).join(FIELD);

// The daemon writes a send without a wait as year 1, not as an absent field.
function deadline(e: Envelope): string | undefined {
  const at = new Date(e.deadline ?? "");
  return at.getTime() > 0 ? `deadline ${at.toISOString()}` : undefined;
}

// The bus's own values come before the sender's on the line.
function render(e: Envelope, route?: string): string {
  const from = label(e.from);
  const frame = [
    fields(`from ${from}`, e.roles?.length && `roles ${e.roles.map(label).join(", ")}`, `id ${label(e.message_id)}`, e.topic && `topic ${label(e.topic)}`, e.tag && `tag ${label(e.tag)}`),
    route,
    !e.receipt && deadline(e),
  ].filter(Boolean).join("\n");
  return `${frame}\n\n${content(e, from)}`;
}

export const describe = (e: Envelope): string => render(e);

function content(e: Envelope, from: string): string {
  // A receipt carries no body: saying so beats handing over a blank one,
  // which reads as an empty answer (docs/04-messaging.md#receipts).
  if (e.receipt) {
    const what = !e.re ? "your message" : ID.test(e.re) ? e.re : quoted(e.re);
    // The two say opposite things about what happens next, and telling the
    // model "the answer is still to come" after a `done` is a lie that costs
    // it a pointless wait (docs/04-messaging.md#receipts).
    return e.receipt === "done"
      ? `receipt: done — ${from} finished ${what} and sent no answer. Nothing further is coming; do not wait for it.`
      : `receipt: ack — ${from} received ${what}. Not an answer; the answer is still to come.`;
  }
  // An ask has no body: it asks this session about itself
  // (docs/constitution.md#agent-self-description).
  if (e.ask === "help-json") return `ask: help-json — ${from} asks for the whole agent description as JSON: agent fields, methods, Configuration keys and environment key declarations. Never send secret values.`;
  if (e.ask === "help-config") return `ask: help-config — ${from} asks for Configuration keys, types and descriptions. Answer from your package metadata.`;
  if (e.ask === "help-secret") return `ask: help-secret — ${from} asks for environment key names, comments and whether required. Never send values.`;
  if (e.ask === "help") return `ask: help — ${from} asks what you can do. Answer it with a description for an AI reader: what you are for, what you can do for this sender, and how to ask you.`;
  if (e.ask === "mcp") return `ask: mcp — ${from} asks for your MCP tools. Answer with a JSON tools/list result, {"tools": [...]}, or {"tools": []} if you have none.`;
  return marked(e.body);
}

// The launcher and standalone pusher share one rendering and reply route.
// A pushed session may not share the sidecar's consumed-message context.
// Spell out the whole return route even when it matches the header
// (docs/06-launchers.md#adapters).
export function sidecarMessage(e: Envelope): string {
  if (e.receipt) return describe(e);
  const to = e.reply_to ?? { name: e.from, topic: e.topic, tag: e.tag };
  return render(e, fields(`Reply to ${label(to.name)}`, to.topic && `topic ${label(to.topic)}`, to.tag && `tag ${label(to.tag)}`));
}

// The name this was born with, kept for the Codex pusher's call sites.
export const codexMessage = sidecarMessage;
