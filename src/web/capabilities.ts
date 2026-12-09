// The Web Face's side of the admin capability list (capability-list.ts,
// Plans/R1.1/admin-mcp.md#one-capability-list): every admin action this face
// takes names its capability here, and the route or runner verb it calls
// comes from the list, never from the page.
import { LocalProblem, type Ctx } from "./ctx.ts";
import type { CallOptions } from "./daemon.ts";
import { capability, MarkRefused, offered, withMarks, type Capability } from "./capability-list.ts";

export * from "./capability-list.ts";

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
  let body: unknown;
  try {
    // A body kept as written, such as a configuration's own bytes, is held
    // to the same list; it carries its marks itself, since none is added.
    if (o.bodyJSON !== undefined) {
      const parsed: unknown = JSON.parse(o.bodyJSON);
      const checked = withMarks(c, parsed);
      if (JSON.stringify(Object.keys(checked as object)) !== JSON.stringify(Object.keys(parsed as object))) {
        throw new MarkRefused(`${c.id} sets a mark the written body lacks`);
      }
      return ctx.bus<T>(method, path, o);
    }
    body = withMarks(c, o.body);
  } catch (e) {
    if (e instanceof MarkRefused) throw new LocalProblem(400, `That change is not this form's: ${e.message}.`);
    throw e;
  }
  return ctx.bus<T>(method, path, { ...o, body });
}

/** The runner's reads: status, a host file and an agent's logs. */
const READS = new Set(["runner.status", "runner.read", "agent.logs"]);

/** The runner call for a verb capability, `<verb> <args>`, once admitted.
 *  Reads are admitted without a danger check. */
export function verbCall(ctx: Ctx, id: string, args = ""): string {
  const c = capability(id);
  if (!c.verb) throw new Error(`capability ${id} is not a runner verb`);
  if (!READS.has(id)) admit(ctx, c);
  else if (!offered(c, "web")) throw new Error(`capability ${id} is not offered by the Web Face`);
  return args ? `${c.verb} ${args}` : c.verb;
}
