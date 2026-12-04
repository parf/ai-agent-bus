// Ask AI's client MCP (T-78): this face as the signed-in person, on the
// account's own socket, offering only the tools that read, change or message
// as the person. Never a session agent, an inbox, a push, a resource, or a
// message to a runner (RD227).
import { basename } from "node:path";
import { isRunner } from "../web/agent-call.ts";
import { accountName, BusError } from "./bus.ts";

/** The switch the Ask AI launcher sets; refused beside any other identity. */
export const PERSON_ENV = "AGENT_BUS_MCP_PERSON";

/** Every face tool, by whether person mode offers it; a tool not listed is refused. */
export const PERSON_TOOLS: Record<string, "offered" | "refused"> = {
  ab_ls: "offered", ab_lock: "offered", ab_lock_holders: "offered", ab_lock_extend: "offered",
  ab_kv_get: "offered", ab_kv_set: "offered", ab_kv_inc: "offered",
  ab_bigfile_ls: "offered", ab_schedule_list: "offered", ab_schedule_get: "offered",
  // A message as the person, to any agent but a runner (RD227); no inbox to read or acknowledge.
  ab_send: "offered", ab_call: "offered", ab_reply: "offered", ab_receipt: "refused", ab_consume: "refused",
  // A schedule is sent later with its creator's roles.
  ab_schedule_add: "refused", ab_schedule_edit: "refused", ab_schedule_enable: "refused", ab_schedule_disable: "refused",
  ab_schedule_run: "refused", ab_schedule_delete: "refused",
  // A session's own name and title: person mode has no session.
  ab_rename: "refused", ab_tab_title: "refused",
  // What removes or replaces (Q450), and big values to or from the host.
  ab_kv_delete: "refused", ab_kv_json: "refused", ab_lock_release: "refused",
  ab_bigfile_put: "refused", ab_bigfile_get: "refused", ab_bigfile_rm: "refused",
};

export const personOffers = (tool: string) => PERSON_TOOLS[tool] === "offered";

/**
 * Why person mode may not message target, or undefined: a runner, by the
 * record the registry resolves the name to, so a short, cased or other
 * spelling of a runner's name is still one. An unknown name is the daemon's
 * to refuse; a failed check refuses.
 */
export async function personTargetRefusal(lookup: (name: string) => Promise<{ name: string; kind: string }>, target: string): Promise<string | undefined> {
  let rec: { name: string; kind: string };
  try {
    rec = await lookup(target);
  } catch (err) {
    if (err instanceof BusError && err.status === 404) return undefined;
    return `could not check whether ${target} is a runner (${(err as Error).message}); nothing was sent`;
  }
  return isRunner(rec) ? `${rec.name} is a runner: a message could stop, disable or delete its agents, so Ask AI does not send it. ` +
    "Give the person the Web Face link, or the exact agent-bus command to run in their own terminal; nothing was sent" : undefined;
}

/** Why person mode may not start with this environment, or undefined. */
export function personRefusal(env: NodeJS.ProcessEnv, account = accountName()): string | undefined {
  if (env[PERSON_ENV] !== "1") return `${PERSON_ENV} takes only the value 1`;
  for (const key of ["AGENT_BUS_TOKEN", "AGENT_BUS_SESSION_FILE", "AGENT_BUS_NAME"]) {
    if (env[key]) return `${PERSON_ENV} is refused beside ${key}: it runs only as the account itself`;
  }
  if ((env.AGENT_BUS_PUSH ?? "off").trim().toLowerCase() !== "off") return `${PERSON_ENV} takes no push`;
  if (!account) return `${PERSON_ENV} needs an account the daemon can name`;
  const addr = env.AGENT_BUS_ADDR;
  if (addr !== undefined && !(addr.startsWith("/") && basename(addr) === `user-${account}.sock`)) {
    return `${PERSON_ENV} speaks only on the account's own socket, user-${account}.sock`;
  }
  return undefined;
}

/** What the person-mode face tells its client. */
export const PERSON_INSTRUCTIONS = "AgentBus tools as the signed-in person, on their account's own socket: list records, read and set " +
  "their key-value stores, take and inspect locks, read schedules and big-value listings, and send or call any agent but a runner as the person.";
