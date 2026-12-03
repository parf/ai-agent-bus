// The capability list itself, read by both faces: no face code, so the admin
// MCP shares it with the Web Face (Plans/R1.1/admin-mcp.md#one-capability-list).
// A packaged tree carries the list beside internal/version/VERSION, so this
// import resolves the same there.
import list from "../internal/capabilities/capabilities.json" with { type: "json" };

export type Face = "web" | "mcp";
export type Capability = {
  id: string; route?: string; verb?: string; cli?: string;
  destructive?: boolean; faces?: Face[]; reason?: string;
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

