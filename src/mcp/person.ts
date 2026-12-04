// Ask AI's client MCP (T-78): this face as the signed-in person, on the
// account's own socket (personSocketRefusal), offering only the tools that read, change or message
// as the person. Never a session agent, an inbox, a push, a resource, or a
// message to a runner (RD227).
import { lstatSync, realpathSync } from "node:fs";
import { dirname, join } from "node:path";
import { isRunner } from "../web/agent-call.ts";
import { PERSON_CALL_WAIT } from "./ask-ai-instructions.ts";
import { accountName, BusError, clientSocket, socketDirs } from "./bus.ts";

/** The switch the Ask AI launcher sets; refused beside any other identity. */
export const PERSON_ENV = "AGENT_BUS_MCP_PERSON";

/** Every face tool, by whether person mode offers it; a tool not listed is refused. */
export const PERSON_TOOLS: Record<string, "offered" | "refused"> = {
  ab_ls: "offered", ab_lock: "offered", ab_lock_holders: "offered", ab_lock_extend: "offered",
  ab_kv_get: "offered", ab_kv_set: "offered", ab_kv_inc: "offered",
  ab_bigfile_ls: "offered", ab_schedule_list: "offered", ab_schedule_get: "offered",
  // A message as the person, to any agent but a runner (RD227); no inbox to read or acknowledge.
  // ab_consume only collects a late answer on one of this face's own call routes (callRoutes in server.ts):
  // never an open read, which would let any same-owner agent's message steer the session.
  ab_send: "offered", ab_call: "offered", ab_reply: "offered", ab_receipt: "refused", ab_consume: "offered",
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

export { PERSON_CALL_WAIT };

/** The most call routes person mode remembers for a late answer; the oldest goes first. */
export const PERSON_CALL_ROUTES = 64;

/** Why person mode may not consume with these arguments, or undefined: only one of its own call routes, exactly. */
export function personConsumeRefusal(routes: Map<string, string>, args: Record<string, unknown>): string | undefined {
  const { inbox, topic, tag } = args;
  if (inbox === undefined && typeof topic === "string" && typeof tag === "string" && routes.get(tag) === topic) return undefined;
  return "ab_consume in Ask AI's person mode collects only a late answer to one of this session's calls: pass the topic and tag ab_call gave, and no inbox";
}

/**
 * Why person mode may not message target, or undefined: a runner, by the
 * record the registry resolves the name to, so a short, cased or other
 * spelling of a runner's name is still one. A name the person cannot see,
 * and a failed check, refuse too: the send resolves the name again, and a
 * runner hidden or missing now may be live by then.
 */
export async function personTargetRefusal(lookup: (name: string) => Promise<{ name: string; kind: string }>, target: string): Promise<string | undefined> {
  let rec: { name: string; kind: string };
  try {
    rec = await lookup(target);
  } catch (err) {
    if (err instanceof BusError && err.status === 404) return `${target} is not a name you can see, so Ask AI cannot check it is not a runner; nothing was sent`;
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
  return personSocketRefusal(env.AGENT_BUS_ADDR ?? clientSocket(socketDirs(env), account), account, env.XDG_RUNTIME_DIR);
}

/**
 * Why addr is not the account's own daemon socket, or undefined. Bun cannot
 * read the peer's uid, so the place vouches for the daemon: the account's
 * socket at one of the two paths the CLI discovers, reached through no link,
 * in a directory only its owner can write (the daemon's, under root's /run;
 * or the login's own runtime directory), so only that owner made it.
 */
export function personSocketRefusal(addr: string, account: string, xdg?: string): string | undefined {
  const own = socketDirs({ XDG_RUNTIME_DIR: xdg }).map(dir => join(dir, `user-${account}.sock`));
  if (!own.includes(addr)) return `${PERSON_ENV} speaks only on the account's own socket, ${own.join(" or ")}`;
  try {
    if (realpathSync(addr) !== addr) return `${PERSON_ENV} refuses ${addr}: it passes through a link`;
    if (!lstatSync(addr).isSocket()) return `${PERSON_ENV} refuses ${addr}: it is not a socket`;
    const dir = lstatSync(dirname(addr));
    if (!dir.isDirectory() || (dir.mode & 0o022) !== 0) return `${PERSON_ENV} refuses ${addr}: its directory is writable by others than its owner`;
  } catch (err) {
    return `${PERSON_ENV} refuses ${addr}: ${(err as Error).message}`;
  }
  return undefined;
}

/** What the person-mode face tells its client. */
export const PERSON_INSTRUCTIONS = "AgentBus tools as the signed-in person, on their account's own socket: list records, read and set " +
  "their key-value stores, take and inspect locks, read schedules and big-value listings, send or call any agent but a runner as the person, " +
  "and collect a late answer to one of these calls with ab_consume and the topic and tag ab_call gave.";
