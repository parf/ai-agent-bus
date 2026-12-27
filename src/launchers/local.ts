import { spawnSync } from "node:child_process";
import { createHash } from "node:crypto";
import { statSync } from "node:fs";
import { homedir } from "node:os";
import { join } from "node:path";
import { accountName, installedRuntimeDir, socketDirs, triedSockets } from "../mcp/bus.ts";

// Shell functions are invisible to Bun.which. Prefer OpenCode's user wrapper
// so a system binary earlier in PATH does not bypass its runtime settings.
export function runtimeBinary(runtime: string, env: NodeJS.ProcessEnv, home = homedir()): string | null {
  const override = env[`${runtime.toUpperCase()}_BIN`];
  if (override) return Bun.which(override, { PATH: env.PATH });
  if (runtime === "opencode") {
    const local = Bun.which(join(home, ".local/bin/opencode"));
    if (local) return local;
  }
  return Bun.which(runtime, { PATH: env.PATH });
}

// One account lookup and one installed directory, shared with the face.
export { accountName };

// The same order as discovery (src/mcp/bus.ts socketDirs): a per-login daemon,
// then the installed daemon and a Mac user install. Explicit addresses
// always win, including failures: never silently connect to a different bus.
export function localAddress(env: NodeJS.ProcessEnv, systemDir = installedRuntimeDir()): string | undefined {
  if (env.AGENT_BUS_ADDR) return env.AGENT_BUS_ADDR;
  const dirs = socketDirs(env, systemDir);
  const account = env.AGENT_BUS_TOKEN ? "" : accountName();
  if (account === undefined) return undefined;
  const filename = env.AGENT_BUS_TOKEN ? "bus.sock" : `user-${account}.sock`;
  return dirs.map(dir => join(dir, filename)).find(path => {
    try { return statSync(path).isSocket(); } catch { return false; }
  });
}

/** The bus that a session's token is for, which the client libraries check (docs/06-launchers.md#a-program-with-a-client-library). */
export function tokenBus({ AGENT_BUS_TOKEN: token, AGENT_BUS_ADDR: addr }: Record<string, string | undefined>): Record<string, string> {
  return token && addr ? { AGENT_BUS_TOKEN_BUS: `${createHash("sha256").update(token).digest("hex")} ${addr}` } : {};
}

/** Refuses a session's token at another address than its bus's, as the client libraries do. */
export function checkTokenBus(env: NodeJS.ProcessEnv): void {
  const bus = env.AGENT_BUS_TOKEN_BUS?.replace(/^\S+ /, ""), addr = env.AGENT_BUS_ADDR;
  if (!bus || bus === addr || tokenBus({ ...env, AGENT_BUS_ADDR: bus }).AGENT_BUS_TOKEN_BUS !== env.AGENT_BUS_TOKEN_BUS) return;
  if (!addr) throw new Error(`no daemon found; tried: ${triedSockets(socketDirs(env))}`);
  throw new Error(`this token is for the session's bus "${bus}", not for "${addr}"; nothing was sent. Use the session's address exactly as shown, or give the other bus's own token`);
}

// Claude keeps a directory's local MCP servers under the project it counts the
// directory in, which is the enclosing Git repository when there is one: a
// server added in /rd/tmp inside the repository /rd is written under "/rd".
export function gitRoot(cwd: string): string | undefined {
  const r = spawnSync("git", ["rev-parse", "--show-toplevel"], { cwd, encoding: "utf8" });
  return r.status === 0 ? r.stdout.trim() || undefined : undefined;
}

/** Whether Claude's configuration names the agent-bus server for cwd. */
export function channelRegistered(config: any, cwd: string, root = gitRoot(cwd)): boolean {
  return [cwd, root].some(key => !!key && !!config?.projects?.[key]?.mcpServers?.["agent-bus"]);
}
