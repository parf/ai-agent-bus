// The admin capability list (src/internal/capabilities/capabilities.json,
// Plans/R1.1/admin-mcp.md#one-capability-list): every admin action this face
// takes names its capability here, and the route or runner verb it calls
// comes from the list, never from the page. A packaged tree carries the list
// beside internal/version/VERSION, so this import resolves the same there.
import list from "../internal/capabilities/capabilities.json" with { type: "json" };
import { LocalProblem, type Ctx } from "./ctx.ts";
import type { CallOptions } from "./daemon.ts";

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

/** The form field a danger-zone or confirmation form posts. */
export const DANGER_FIELD = "danger";

/**
 * Check a change this face is about to make: the web face offers it, and the
 * form came from a danger zone exactly when the capability is destructive.
 *
 * The danger check keeps the list and the forms consistent; it is not
 * authority. The daemon, or the runner, authorizes every call as the visitor,
 * and nothing may rely on this check to refuse one.
 */
function admit(ctx: Ctx, c: Capability) {
  if (!offered(c, "web")) throw new Error(`capability ${c.id} is not offered by the Web Face`);
  const danger = ctx.f(DANGER_FIELD) === "1";
  if (!!c.destructive !== danger) {
    throw new LocalProblem(400, c.destructive
      ? "That change is made from its Danger Zone."
      : "That change is not made from a Danger Zone.");
  }
}

/** The one way an admin form changes the bus through a daemon route. */
export async function perform<T = any>(ctx: Ctx, id: string, o: CallOptions = {}): Promise<T> {
  const c = capability(id);
  admit(ctx, c);
  const [method, path] = (c.route ?? "").split(" ");
  if (!method || !path || method === "GET") throw new Error(`capability ${id} is not a daemon change`);
  return ctx.bus<T>(method, path, o);
}

/** The runner call for a verb capability, `<verb> <args>`, once admitted.
 *  Reads such as status and read are admitted without a danger check. */
export function verbCall(ctx: Ctx, id: string, args = ""): string {
  const c = capability(id);
  if (!c.verb) throw new Error(`capability ${id} is not a runner verb`);
  if (id !== "runner.status" && id !== "runner.read") admit(ctx, c);
  else if (!offered(c, "web")) throw new Error(`capability ${id} is not offered by the Web Face`);
  return args ? `${c.verb} ${args}` : c.verb;
}
