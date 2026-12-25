import { spawnSync } from "node:child_process";
import { readFileSync } from "node:fs";
import { join } from "node:path";
import { version } from "../mcp/version.ts";

/**
 * Whether this one start gets the light client: AGENT_BUS_LIGHT=1, an
 * agent-bus of this launcher's own version to run it, and a plugin (in its
 * marketplace directory, where Claude reads it) whose start line knows it. That
 * line reads AGENT_BUS_FACE, which the launcher sets for this session alone: an
 * ab-claude started inside it does not get the light client too.
 */
export function lightClient(asked: string, env: Record<string, string | undefined>, plugins: string | undefined, warn: (text: string) => void): boolean {
  if (asked !== "1") {
    warn(`AGENT_BUS_LIGHT takes only 1, not ${JSON.stringify(asked)}; this session uses the usual client`);
    return false;
  }
  const found = spawnSync("agent-bus", ["--version"], { env: env as NodeJS.ProcessEnv, encoding: "utf8", timeout: 5_000 });
  const has = found.status === 0 ? found.stdout.split("\n")[0]!.trim() : "";
  if (has !== version) {
    warn(`the light client needs agent-bus ${version} on PATH, found ${has || "none"}; this session uses the usual client`);
    return false;
  }
  const manifest = join(plugins ?? "", "plugin/.claude-plugin/plugin.json");
  try { if (readFileSync(manifest, "utf8").includes("exec agent-bus connector")) return true; } catch { /* as one that does not know it */ }
  warn(`the installed agent-bus plugin (${manifest}) does not know the light client; this session uses the usual client`);
  return false;
}

/** What a light session's environment says. The release is this launcher's for as long as the session runs: by it
 *  all the session's connectors, a fork's too, find one background process, also after an update. */
export const LIGHT_ENV = { AGENT_BUS_FACE: "light", AGENT_BUS_LIGHT_RELEASE: version };

/** Why a session's face is not running, when that is plain to see: the program
 *  the plugin's start line runs is not there. Else nothing. */
export function missingFace(compiled: boolean, face: string | undefined, path: string | undefined): string {
  const program = face === "light" ? "agent-bus" : compiled ? "agent-bus-mcp" : "bun";
  return Bun.which(program, { PATH: path ?? "" }) ? "" : ` (there is no ${program} on PATH that can run)`;
}
