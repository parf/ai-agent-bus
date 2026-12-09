// ab-claude answers Claude's start-up questions before they are asked, in the
// selected account's own files: the launch folder is trusted and a logged-in
// account's onboarding is complete (.claude.json), and the auto-mode notice is
// skipped (settings.json). Live sessions rewrite these files, so only the named
// keys change, each write replaces the file whole, and a change made meanwhile
// is never lost.
import { existsSync, linkSync, readFileSync, realpathSync, renameSync, statSync, unlinkSync, writeFileSync } from "node:fs";
import { homedir } from "node:os";
import { basename, dirname, join } from "node:path";
import { randomUUID } from "node:crypto";

/** The account's configuration home: a set CLAUDE_CONFIG_DIR (-2 to -5 set one), else ~/.claude. */
export function claudeConfigDir(env: NodeJS.ProcessEnv): string {
  return env.CLAUDE_CONFIG_DIR?.replace(/\/+$/, "") || join(env.HOME || homedir(), ".claude");
}

/** The account's Claude config: inside a set CLAUDE_CONFIG_DIR, else ~/.claude.json. */
export function claudeConfigFile(env: NodeJS.ProcessEnv): string {
  const dir = env.CLAUDE_CONFIG_DIR?.replace(/\/+$/, "");
  return dir ? join(dir, ".claude.json") : join(env.HOME || homedir(), ".claude.json");
}

/** The account's user settings: settings.json in its configuration home. */
export function claudeSettingsFile(env: NodeJS.ProcessEnv): string {
  return join(claudeConfigDir(env), "settings.json");
}

/** What a merge did: changed the file, found nothing to change, found no file (or, when it may
 *  create one, no folder for it), found something that is not a JSON object (left as is), or
 *  gave up on a file that kept changing under the write. */
export type Merge = "changed" | "already" | "missing" | "corrupt" | "busy";

const TRIES = 3;
type Json = Record<string, any>;

/** Change keys of a JSON object file in place. `apply` edits the object and says whether it
 *  changed anything, or returns "corrupt" for a shape it will not touch. `create` writes a missing
 *  file, 0600, from an empty object, when its folder exists; it never makes the folder. */
export function mergeJsonFile(named: string, apply: (config: Json) => boolean | "corrupt", create = false,
  beforeRename?: (attempt: number) => void): { result: Merge; file: string } {
  for (let attempt = 0; attempt < TRIES; attempt++) {
    if (!existsSync(named)) {
      if (!create || !existsSync(dirname(named))) return { result: "missing", file: named };
      const config: Json = {};
      if (apply(config) !== true) return { result: "already", file: named };
      // Written whole beside it, then linked in: the name appears complete or not at all, and never replaces a file.
      const temp = join(dirname(named), `.${basename(named)}.ab-${randomUUID()}`);
      try {
        writeFileSync(temp, JSON.stringify(config, null, 2), { mode: 0o600, flag: "wx" });
        beforeRename?.(attempt);
        linkSync(temp, named);
        return { result: "changed", file: named };
      } catch (e) {
        if ((e as NodeJS.ErrnoException).code === "EEXIST") continue; // a session wrote it first: merge into it
        throw e;
      } finally { if (existsSync(temp)) unlinkSync(temp); }
    }
    // A linked file is written where the link points; the link stays.
    const file = realpathSync(named);
    const before = statSync(file);
    let config: unknown;
    try { config = JSON.parse(readFileSync(file, "utf8")); } catch { return { result: "corrupt", file }; }
    if (!config || typeof config !== "object" || Array.isArray(config)) return { result: "corrupt", file };
    const changed = apply(config as Json);
    if (changed === "corrupt") return { result: "corrupt", file };
    if (!changed) return { result: "already", file };
    const temp = join(dirname(file), `.${basename(file)}.ab-${randomUUID()}`);
    try {
      writeFileSync(temp, JSON.stringify(config, null, 2), { mode: 0o600, flag: "wx" });
      beforeRename?.(attempt);
      // A session wrote meanwhile: start again from its version rather than lose it.
      const now = statSync(file);
      if (now.mtimeMs !== before.mtimeMs || now.size !== before.size || now.ino !== before.ino) continue;
      renameSync(temp, file);
      return { result: "changed", file };
    } finally { if (existsSync(temp)) unlinkSync(temp); }
  }
  return { result: "busy", file: existsSync(named) ? realpathSync(named) : named };
}

/** Trust the launch folder and, for an account that is logged in, mark onboarding complete: one
 *  write to .claude.json. A missing file is a fresh account; Claude's own first run writes it. */
export function trustClaudeFolder(cwd: string, env: NodeJS.ProcessEnv, beforeRename?: (attempt: number) => void): { result: Merge; file: string; trusted: boolean } {
  let trusted = false;
  const merged = mergeJsonFile(claudeConfigFile(env), config => {
    trusted = false;
    const projects = config.projects ?? {};
    if (typeof projects !== "object" || Array.isArray(projects)) return "corrupt";
    let changed = false;
    if (projects[cwd]?.hasTrustDialogAccepted !== true) {
      projects[cwd] = { ...projects[cwd], hasTrustDialogAccepted: true };
      config.projects = projects;
      changed = trusted = true;
    }
    if (config.oauthAccount && config.hasCompletedOnboarding !== true) {
      config.hasCompletedOnboarding = true;
      changed = true;
    }
    return changed;
  }, false, beforeRename);
  return { ...merged, trusted: merged.result === "changed" && trusted };
}

/** Skip the one-time auto-mode notice: Claude reads this key only from user or managed settings. */
export function skipAutoModeNotice(env: NodeJS.ProcessEnv, beforeRename?: (attempt: number) => void): { result: Merge; file: string } {
  return mergeJsonFile(claudeSettingsFile(env), config => {
    if (config.skipAutoPermissionPrompt === true) return false;
    config.skipAutoPermissionPrompt = true;
    return true;
  }, true, beforeRename);
}
