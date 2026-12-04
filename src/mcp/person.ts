// Ask AI's client MCP (T-78): this face as the signed-in person, on the
// account's own socket (personSocketRefusal), offering only the tools that read, change or message
// as the person. Never a session agent, an inbox, a push, a resource, or a
// message to a runner (RD227).
import { lstatSync, realpathSync, type Stats } from "node:fs";
import { dirname, join } from "node:path";
import { isRunner } from "../web/agent-call.ts";
import { PERSON_CALL_WAIT } from "./ask-ai-instructions.ts";
import { accountName, BusError, socketDirs, SYSTEM_RUNTIME_DIR } from "./bus.ts";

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
  const admitted = personAddress(env, account);
  return "refusal" in admitted ? admitted.refusal : undefined;
}

/**
 * The one socket person mode may speak on, or why there is none: the given
 * address, or else the first of the CLI's two places that passes. The face
 * hands Bus this exact path, so nothing is discovered again unchecked.
 */
export function personAddress(env: NodeJS.ProcessEnv, account = accountName()): { addr: string } | { refusal: string } {
  if (env[PERSON_ENV] !== "1") return { refusal: `${PERSON_ENV} takes only the value 1` };
  for (const key of ["AGENT_BUS_TOKEN", "AGENT_BUS_SESSION_FILE", "AGENT_BUS_NAME"]) {
    if (env[key]) return { refusal: `${PERSON_ENV} is refused beside ${key}: it runs only as the account itself` };
  }
  if ((env.AGENT_BUS_PUSH ?? "off").trim().toLowerCase() !== "off") return { refusal: `${PERSON_ENV} takes no push` };
  if (!account) return { refusal: `${PERSON_ENV} needs an account the daemon can name` };
  const candidates = env.AGENT_BUS_ADDR !== undefined ? [env.AGENT_BUS_ADDR] : socketDirs(env).map(dir => join(dir, `user-${account}.sock`));
  let first: string | undefined;
  for (const addr of candidates) {
    const why = personSocketRefusal(addr, account, env.XDG_RUNTIME_DIR);
    if (!why) return { addr };
    first ??= why;
  }
  return { refusal: first! };
}

/** The installed daemon's account on Linux, which the Go CLI admits as its socket directory's owner (src/internal/api/socket.go). */
export const DAEMON_ACCOUNT = "agent-busd";

const uidOfAccount = (name: string): number | undefined => {
  const found = Bun.spawnSync(["id", "-u", name], { stdout: "pipe", stderr: "ignore" });
  const uid = found.exitCode === 0 ? Number(found.stdout.toString().trim()) : NaN;
  return Number.isInteger(uid) ? uid : undefined;
};

/**
 * Why addr is not the account's own daemon socket, or undefined. Bun cannot
 * read the peer's uid, so the place vouches for the daemon: the account's
 * socket at one of the two paths the CLI discovers, reached through no link,
 * under a directory chain only admitted accounts can change, as the Go CLI
 * checks it (trustedSocketDir): the installed directory is root's or the
 * daemon's, the login's runtime directory is the login's own.
 */
export function personSocketRefusal(addr: string, account: string, xdg?: string, uid = process.getuid!(), uidOf = uidOfAccount): string | undefined {
  const dirs = socketDirs({ XDG_RUNTIME_DIR: xdg });
  const at = dirs.map(dir => join(dir, `user-${account}.sock`)).indexOf(addr);
  if (at < 0 || !addr.startsWith("/")) return `${PERSON_ENV} speaks only on the account's own socket, ${dirs.map(dir => join(dir, `user-${account}.sock`)).join(" or ")}`;
  try {
    if (realpathSync(addr) !== addr) return `${PERSON_ENV} refuses ${addr}: it passes through a link`;
    if (!lstatSync(addr).isSocket()) return `${PERSON_ENV} refuses ${addr}: it is not a socket`;
  } catch (err) {
    return `${PERSON_ENV} refuses ${addr}: ${(err as Error).message}`;
  }
  const why = trustedSocketDir(dirname(addr), uid, dirs[at] === SYSTEM_RUNTIME_DIR ? DAEMON_ACCOUNT : undefined, uidOf);
  return why && `${PERSON_ENV} refuses ${addr}: ${why}`;
}

/**
 * Why a socket directory is not one only admitted accounts can change, or
 * undefined: every component from it up to /, a real directory, owned by the
 * caller, or for the installed directory by root or the daemon's account, any
 * ancestor by root too; none writable by group or others, but for a sticky
 * ancestor whose child is the caller's or root's. The Go CLI's checkSocketDir.
 */
export function trustedSocketDir(path: string, uid: number, systemAccount: string | undefined, uidOf: (name: string) => number | undefined,
  lstat: (p: string) => Stats = lstatSync): string | undefined {
  let child = -1;
  for (let c = path; ; c = dirname(c)) {
    let st: Stats;
    try { st = lstat(c); } catch (err) { return `${c}: ${(err as Error).message}`; }
    if (st.isSymbolicLink()) return `${c}: not a real directory (symlink)`;
    if (!st.isDirectory()) return `${c}: not a real directory`;
    const admitted = st.uid === uid || (systemAccount !== undefined && (st.uid === 0 || st.uid === uidOf(systemAccount)));
    if (!admitted && (c === path || st.uid !== 0)) return `${c}: directory is not owned by an admitted account (owner uid ${st.uid})`;
    const sticky = c !== path && (st.mode & 0o1000) !== 0 && (child === uid || child === 0);
    if ((st.mode & 0o022) !== 0 && !sticky) return `${c}: directory is group- or other-writable`;
    if (c === dirname(c)) return undefined;
    child = st.uid;
  }
}

/** What the person-mode face tells its client. */
export const PERSON_INSTRUCTIONS = "AgentBus tools as the signed-in person, on their account's own socket: list records, read and set " +
  "their key-value stores, take and inspect locks, read schedules and big-value listings, send or call any agent but a runner as the person, " +
  "and collect a late answer to one of these calls with ab_consume and the topic and tag ab_call gave.";
