// What a call answers: it worked (a line of text, and the fields of the JSON form) or it did not (why).
export type Result = { ok: true; text: string; fields: Record<string, unknown> } | { ok: false; error: string };

export const ok = (text: string, fields: Record<string, unknown> = {}): Result => ({ ok: true, text, fields });
export const fail = (error: string): Result => ({ ok: false, error });

/** The one way out: the text line or `error: why`, or for a JSON call the same as an object. */
export function render(json: boolean, r: Result): string {
  if (json) return JSON.stringify(r.ok ? { ok: true, ...r.fields } : { ok: false, error: r.error });
  return r.ok ? r.text : `error: ${r.error}`;
}
