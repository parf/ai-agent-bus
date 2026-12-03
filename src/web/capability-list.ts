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
  /** Every other body field it may send (capabilities.go, Allow). */
  allow?: string[];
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


/** Whether a capability's route takes a JSON body: every method but GET. */
export const hasBody = (c: Capability) => !!c.route && !c.route.startsWith("GET ");

/** A body a capability may not send: a field outside its allow list and its
 *  marks, a mark overridden, or a field it must send missing. */
export class MarkRefused extends Error {}

/** The body a capability sends, with its marks applied: the one place both
 *  faces enforce what a capability may send (capabilities.go, Marks and
 *  Allow). A field outside the capability's allow list and its own marks is
 *  refused, so a plain save never deactivates, transfers or rotates around
 *  the danger zone, and a field a handler gains later is refused until the
 *  list classifies it. */
/** Refuses a field of object at prefix that c's allow list does not name.
 *  A field allowed member by member ("add.allow") takes an object, or a list
 *  of them, whose own fields are held to the same list. A key with a dot is
 *  refused: paths are joined with dots, so a literal "add.tags" key would
 *  pass as the member add.tags. A list nested in a list, or a null in a
 *  list, is refused too; the daemon's decoder may take them, and the faces
 *  are stricter on purpose. */
function admitted(c: Capability, object: Record<string, unknown>, prefix: string, marked: (field: string) => boolean): void {
  const allow = c.allow ?? [];
  for (const [field, value] of Object.entries(object)) {
    if (value === undefined) continue;
    const path = prefix + field;
    if (field.includes(".")) throw new MarkRefused(`${c.id} does not send ${JSON.stringify(path)}: a field name has no dot`);
    if (allow.includes(path) || (!prefix && marked(field))) continue;
    if (!allow.some(a => a.startsWith(path + "."))) throw new MarkRefused(`${c.id} does not send ${path}`);
    if (value === null) continue;
    for (const item of Array.isArray(value) ? value : [value]) {
      if (item === null || typeof item !== "object" || Array.isArray(item)) throw new MarkRefused(`${c.id} sends ${path} as an object`);
      admitted(c, item as Record<string, unknown>, path + ".", marked);
    }
  }
}

export function withMarks(c: Capability, body: unknown): unknown {
  if (!hasBody(c)) return body;
  if (body !== undefined && (body === null || typeof body !== "object" || Array.isArray(body))) {
    throw new MarkRefused(`${c.id} sends a JSON object`);
  }
  const b: Record<string, unknown> = { ...(body as Record<string, unknown> | undefined) };
  const marks = c.marks ?? {};
  admitted(c, b, "", field => Object.hasOwn(marks, field));
  for (const [field, value] of Object.entries(marks)) {
    if (value === null) {
      if (b[field] === undefined || b[field] === "") throw new MarkRefused(`${c.id} needs ${field}`);
    } else if (b[field] !== undefined && b[field] !== value) {
      throw new MarkRefused(`${c.id} sets ${field} to ${JSON.stringify(value)}, not ${JSON.stringify(b[field])}`);
    } else b[field] = value;
  }
  return b;
}
