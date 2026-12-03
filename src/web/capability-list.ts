// The capability list itself, read by both faces: no face code, so the admin
// MCP shares it with the Web Face (Plans/R1.1/admin-mcp.md#one-capability-list).
// A packaged tree carries the list beside internal/version/VERSION, so this
// import resolves the same there.
import list from "../internal/capabilities/capabilities.json" with { type: "json" };

export type Face = "web" | "mcp";
export type Capability = {
  id: string; route?: string; verb?: string; cli?: string;
  destructive?: boolean; faces?: Face[]; reason?: string;
  /** Body fields that tell apart capabilities sharing a route: a value is
   *  set by this one, null is a field its caller must send. */
  marks?: Record<string, string | true | null>;
  deny?: string[];
};

export const capabilities: readonly Capability[] = list.capabilities as Capability[];

/** Whether a face offers the capability: both, unless it names one. */
export const offered = (c: Capability, face: Face) => !c.faces?.length || c.faces.includes(face);

/** Whether an AI may be offered the capability, as an admin MCP tool or an Ask
 *  AI proposal the Web Face executes: only when the MCP face offers it. A
 *  web-only capability, such as reading the host's files, never reaches an AI.
 *  The same rule as Capability.AIOffered in Go. */
export const aiOffered = (c: Capability) => offered(c, "mcp");

export function capability(id: string): Capability {
  const c = capabilities.find(x => x.id === id);
  if (!c) throw new Error(`no capability ${id} in the capability list`);
  return c;
}

/** A read capability's path, for a GET the face makes. */
export function pathOf(id: string): string {
  const c = capability(id);
  const [method, path] = (c.route ?? "").split(" ");
  if (method !== "GET" || !path) throw new Error(`capability ${id} is not a read`);
  return path;
}


/** A body a capability may not send: it carries a sibling's mark, overrides
 *  its own, or lacks a field it must send. */
export class MarkRefused extends Error {}

/** The body a capability sends, with its marks applied: the one place both
 *  faces enforce marks (capabilities.go, Marks). A sibling on the same route
 *  whose mark the body carries refuses it, so a plain save never deactivates
 *  or transfers around the danger zone. */
export function withMarks(c: Capability, body: unknown): unknown {
  const siblings = capabilities.filter(x => x.route && x.route === c.route && x.id !== c.id && x.marks);
  if (!c.marks && !c.deny && !siblings.length) return body;
  const b: Record<string, unknown> = body && typeof body === "object" && !Array.isArray(body) ? { ...(body as Record<string, unknown>) } : {};
  for (const field of c.deny ?? []) {
    if (b[field] !== undefined) throw new MarkRefused(`${c.id} does not change ${field}`);
  }
  for (const [field, value] of Object.entries(c.marks ?? {})) {
    if (value === null) {
      if (b[field] === undefined || b[field] === "") throw new MarkRefused(`${c.id} needs ${field}`);
    } else if (b[field] !== undefined && b[field] !== value) {
      throw new MarkRefused(`${c.id} sets ${field} to ${JSON.stringify(value)}, not ${JSON.stringify(b[field])}`);
    } else b[field] = value;
  }
  for (const sib of siblings) for (const [field, value] of Object.entries(sib.marks!)) {
    if (c.marks && field in c.marks) continue;
    if (b[field] !== undefined && (value === null || b[field] === value)) {
      throw new MarkRefused(`${field} ${value === null ? "" : `${JSON.stringify(value)} `}is ${sib.id}'s, not ${c.id}'s`.replace("  ", " "));
    }
  }
  return b;
}
