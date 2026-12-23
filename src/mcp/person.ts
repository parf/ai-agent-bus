// Ask AI's client MCP (T-78): this face as the signed-in person, on the
// account's own socket (personAddress), offering every tool that acts as the
// person. Never a session agent, an inbox, a push or a resource.
import { lstatSync, realpathSync, type Stats } from "node:fs";
import { dirname, join } from "node:path";
import { ASK_AI_POST_HINT, PERSON_CALL_WAIT } from "./ask-ai-instructions.ts";
import { accountName, DARWIN_SYSTEM_RUNTIME_DIR, socketDirs, SYSTEM_RUNTIME_DIR } from "./bus.ts";

/** The switch the Ask AI launcher sets; refused beside any other identity. */
export const PERSON_ENV = "AGENT_BUS_MCP_PERSON";

/** Every face tool, by whether person mode offers it; a tool not listed is refused. */
export const PERSON_TOOLS: Record<string, "offered" | "refused"> = {
  ab_ls: "offered", ab_lock: "offered", ab_lock_holders: "offered", ab_lock_extend: "offered",
  ab_kv_get: "offered", ab_kv_set: "offered", ab_kv_inc: "offered",
  ab_bigfile_ls: "offered", ab_schedule_list: "offered", ab_schedule_get: "offered",
  // A message as the person, to any agent; no inbox to read or acknowledge.
  // ab_consume only collects a late answer on one of this face's own call routes (callRoutes in server.ts):
  // never an open read, which would let any same-owner agent's message steer the session.
  ab_send: "offered", ab_call: "offered", ab_reply: "offered", ab_receipt: "refused", ab_consume: "offered",
  // Schedules, removals and big values: Ask AI is the person's admin tool, and confirms a destructive step first.
  ab_schedule_add: "offered", ab_schedule_edit: "offered", ab_schedule_enable: "offered", ab_schedule_disable: "offered",
  ab_schedule_run: "offered", ab_schedule_delete: "offered",
  ab_kv_delete: "offered", ab_kv_json: "offered", ab_lock_release: "offered",
  ab_bigfile_put: "offered", ab_bigfile_get: "offered", ab_bigfile_rm: "offered",
  // A session's own name and title: person mode has no session.
  ab_rename: "refused", ab_tab_title: "refused", ab_reset: "refused",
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

/** Why person mode may not start with this environment, or undefined. */
export function personRefusal(env: NodeJS.ProcessEnv, account = accountName()): string | undefined {
  const admitted = personAddress(env, account);
  return "refusal" in admitted ? admitted.refusal : undefined;
}

/**
 * The one socket person mode may speak on, or why there is none: the given
 * address, or else the first admitted login runtime or installed path. The face
 * hands Bus this exact path, so nothing is discovered again unchecked.
 */
export function personAddress(env: NodeJS.ProcessEnv, account = accountName(), host = personSocketHost()): { addr: string } | { refusal: string } {
  if (env[PERSON_ENV] !== "1") return { refusal: `${PERSON_ENV} takes only the value 1` };
  for (const key of ["AGENT_BUS_TOKEN", "AGENT_BUS_SESSION_FILE", "AGENT_BUS_NAME"]) {
    if (env[key]) return { refusal: `${PERSON_ENV} is refused beside ${key}: it runs only as the account itself` };
  }
  if ((env.AGENT_BUS_PUSH ?? "off").trim().toLowerCase() !== "off") return { refusal: `${PERSON_ENV} takes no push` };
  if (!account) return { refusal: `${PERSON_ENV} needs an account the daemon can name` };
  const candidates = env.AGENT_BUS_ADDR !== undefined ? [env.AGENT_BUS_ADDR] : personSocketDirs(env, host.platform).map(dir => join(dir, `user-${account}.sock`));
  let first: string | undefined;
  for (const addr of candidates) {
    const why = personSocketRefusal(addr, account, env.XDG_RUNTIME_DIR, host);
    if (!why) return { addr };
    first ??= why;
  }
  return { refusal: first! };
}

/** The installed daemon's account on Linux, which the Go CLI admits as its socket directory's owner (src/internal/api/socket.go). */
export const DAEMON_ACCOUNT = "agent-busd";
const DARWIN_DAEMON_ACCOUNT = "_agentbusd";

function personSocketDirs(env: NodeJS.ProcessEnv, platform: NodeJS.Platform): string[] {
  return socketDirs(env, platform === "darwin" ? DARWIN_SYSTEM_RUNTIME_DIR : SYSTEM_RUNTIME_DIR, platform);
}

const uidOfAccount = (name: string): number | undefined => {
  const found = Bun.spawnSync([process.platform === "darwin" ? "/usr/bin/id" : "id", "-u", name], { stdout: "pipe", stderr: "ignore" });
  const uid = found.exitCode === 0 ? Number(found.stdout.toString().trim()) : NaN;
  return Number.isInteger(uid) ? uid : undefined;
};

type PersonSocketHost = {
  platform: NodeJS.Platform;
  uid: number;
  uidOf: (name: string) => number | undefined;
  realpath: (path: string) => string;
  lstat: (path: string) => Stats;
};

function personSocketHost(): PersonSocketHost {
  return { platform: process.platform, uid: process.getuid!(), uidOf: uidOfAccount, realpath: realpathSync, lstat: lstatSync };
}

/**
 * Why addr is not the account's own daemon socket, or undefined. Bun cannot
 * read the peer's uid, so the place vouches for the daemon: the account's
 * socket at an admitted path, reached through no link, under a directory
 * chain only admitted accounts can change. The fixed Mac installation is
 * admitted by its socket entry alone, owned by the daemon's own UID.
 */
export function personSocketRefusal(addr: string, account: string, xdg?: string, host = personSocketHost()): string | undefined {
  const dirs = personSocketDirs({ XDG_RUNTIME_DIR: xdg, HOME: process.env.HOME, XDG_STATE_HOME: process.env.XDG_STATE_HOME }, host.platform);
  const candidates = dirs.map(dir => join(dir, `user-${account}.sock`));
  const at = candidates.indexOf(addr);
  if (at < 0 || !addr.startsWith("/")) return `${PERSON_ENV} speaks only on the account's own socket, ${candidates.join(" or ")}`;

  // An XDG setting that spells the same installed path must use the
  // installed Mac policy too, even with a redundant slash or ".".
  const dir = dirname(addr);
  const macInstalled = host.platform === "darwin" && dir === DARWIN_SYSTEM_RUNTIME_DIR;
  // The fixed Mac installation: its directory is root-made and the caller may
  // not resolve or read it (Bun's realpath of it fails with EACCES, J206). The
  // socket entry itself is the admission: a real socket, not a link, owned by
  // the installed daemon, writable by nobody else.
  if (macInstalled) return macInstalledSocketRefusal(addr, host);
  const daemonAccount = dirs[at] === SYSTEM_RUNTIME_DIR ? DAEMON_ACCOUNT : undefined;
  try {
    // Bun on macOS cannot realpath a socket. Resolve the directory and check
    // the socket entry without following links.
    if (host.realpath(dir) !== dir) return `${PERSON_ENV} refuses ${addr}: it passes through a link`;
    const socket = host.lstat(addr);
    if (socket.isSymbolicLink()) return `${PERSON_ENV} refuses ${addr}: it passes through a link`;
    if (!socket.isSocket()) return `${PERSON_ENV} refuses ${addr}: it is not a socket`;
  } catch (err) {
    return `${PERSON_ENV} refuses ${addr}: ${(err as Error).message}`;
  }
  const why = trustedSocketDir(dir, host.uid, daemonAccount, host.uidOf, host.lstat);
  return why && `${PERSON_ENV} refuses ${addr}: ${why}`;
}

function macInstalledSocketRefusal(addr: string, host: PersonSocketHost): string | undefined {
  let socket: Stats;
  try { socket = host.lstat(addr); } catch (err) { return `${PERSON_ENV} refuses ${addr}: ${(err as Error).message}`; }
  if (socket.isSymbolicLink()) return `${PERSON_ENV} refuses ${addr}: it passes through a link`;
  if (!socket.isSocket()) return `${PERSON_ENV} refuses ${addr}: it is not a socket`;
  const daemonUID = host.uidOf(DARWIN_DAEMON_ACCOUNT);
  if (daemonUID === undefined || daemonUID <= 0 || socket.uid !== daemonUID) {
    return `${PERSON_ENV} refuses ${addr}: socket is not owned by ${DARWIN_DAEMON_ACCOUNT} (owner uid ${socket.uid})`;
  }
  if ((socket.mode & 0o022) !== 0) return `${PERSON_ENV} refuses ${addr}: socket is group- or other-writable`;
  return undefined;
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
export const PERSON_INSTRUCTIONS = "AgentBus tools as the signed-in person, on their account's own socket: list records, read, set and delete " +
  "key-value entries, take, inspect and release locks, manage schedules and big values, send or call any agent as the person, " +
  "and collect a late answer to one of these calls with ab_consume and the topic and tag ab_call gave.";

/** The same in a session that can post in the person's panel. The tool comes first: Codex's guide has a server's
 *  first 512 characters stand on their own. */
export const PERSON_POST_INSTRUCTIONS = `${ASK_AI_POST_HINT} ${PERSON_INSTRUCTIONS}`;
