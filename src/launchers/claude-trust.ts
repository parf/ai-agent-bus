// ab-claude trusts the folder it starts in, so Claude never stops on its trust
// question: projects[<folder>].hasTrustDialogAccepted in the account's
// .claude.json. Live sessions rewrite that file, so only this key changes, the
// write replaces the file whole, and a change made meanwhile is never lost.
import { existsSync, readFileSync, realpathSync, renameSync, statSync, unlinkSync, writeFileSync } from "node:fs";
import { homedir } from "node:os";
import { dirname, join } from "node:path";
import { randomUUID } from "node:crypto";

/** The account's Claude config: inside a set CLAUDE_CONFIG_DIR (-2 to -5 set one), else ~/.claude.json. */
export function claudeConfigFile(env: NodeJS.ProcessEnv): string {
  const dir = env.CLAUDE_CONFIG_DIR?.replace(/\/+$/, "");
  return dir ? join(dir, ".claude.json") : join(env.HOME || homedir(), ".claude.json");
}

/** What happened: trusted now, trusted already, no config yet (Claude's first run writes it), a file
 *  that is not a JSON object (left as is), or a file that kept changing under the write. */
export type Trust = "trusted" | "already" | "missing" | "corrupt" | "busy";

const TRIES = 3;

export function trustClaudeFolder(cwd: string, env: NodeJS.ProcessEnv, beforeRename?: (attempt: number) => void): { result: Trust; file: string } {
  const named = claudeConfigFile(env);
  if (!existsSync(named)) return { result: "missing", file: named };
  // A linked config is written where the link points; the link stays.
  const file = realpathSync(named);
  for (let attempt = 0; attempt < TRIES; attempt++) {
    const before = statSync(file);
    let config: any;
    try { config = JSON.parse(readFileSync(file, "utf8")); } catch { return { result: "corrupt", file }; }
    if (!config || typeof config !== "object" || Array.isArray(config)) return { result: "corrupt", file };
    const projects = config.projects ?? {};
    if (typeof projects !== "object" || Array.isArray(projects)) return { result: "corrupt", file };
    if (projects[cwd]?.hasTrustDialogAccepted === true) return { result: "already", file };
    projects[cwd] = { ...projects[cwd], hasTrustDialogAccepted: true };
    config.projects = projects;
    const temp = join(dirname(file), `.claude.json.ab-trust-${randomUUID()}`);
    try {
      writeFileSync(temp, JSON.stringify(config, null, 2), { mode: 0o600, flag: "wx" });
      beforeRename?.(attempt);
      // A session wrote meanwhile: start again from its version rather than lose it.
      const now = statSync(file);
      if (now.mtimeMs !== before.mtimeMs || now.size !== before.size || now.ino !== before.ino) continue;
      renameSync(temp, file);
      return { result: "trusted", file };
    } finally { if (existsSync(temp)) unlinkSync(temp); }
  }
  return { result: "busy", file };
}
