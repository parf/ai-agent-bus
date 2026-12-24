// Whose a runtime session is, as the launcher saves it beside its other session state: the bus name an ordinary
// start bound it to, or Ask AI's label. The Codex face reads it too, so that it leaves Ask AI's threads alone (J185).
import { createHash } from "node:crypto";
import { readFileSync } from "node:fs";
import { homedir } from "node:os";
import { join } from "node:path";

export const ASK_AI_LABEL = "Ask AI";
export type SessionMark = { name: string; base: string };
export const sessionStateDir = (env: NodeJS.ProcessEnv = process.env) =>
  join(env.XDG_STATE_HOME || join(homedir(), ".local/state"), "agent-bus/sessions");
export const sessionMarkFile = (dir: string, runtime: string, id: string) =>
  join(dir, `${createHash("sha256").update(`${runtime}:${id}`).digest("hex")}.json`);

/** A session's saved mark, or undefined when it has none. A mark that cannot be read or parsed refuses, naming its
 *  file: corrupt session state never launches by guess. */
export function readSessionMark(dir: string, runtime: string, id: string): SessionMark | undefined {
  const file = sessionMarkFile(dir, runtime, id);
  let saved: SessionMark;
  try { saved = JSON.parse(readFileSync(file, "utf8")); }
  catch (e: any) {
    if (e.code === "ENOENT") return undefined;
    throw new Error(`invalid session binding ${file}: ${e.message}; remove it to continue`);
  }
  if (!saved || typeof saved !== "object" || Array.isArray(saved) ||
      Object.keys(saved).some(key => key !== "name" && key !== "base") ||
      typeof saved.name !== "string" || typeof saved.base !== "string" || !saved.name || !saved.base)
    throw new Error(`invalid session binding ${file}: name and base are required; remove it to continue`);
  return saved;
}

/** Whether Ask AI opened this session: its Codex and OpenCode sessions carry the label, its Claude sessions the
 *  person's one Ask AI name (askai.SessionName). */
export function askAISession(dir: string, runtime: string, id: string): boolean {
  const name = readSessionMark(dir, runtime, id)?.name;
  return name === ASK_AI_LABEL || !!name?.startsWith("#bus/ask-ai-");
}
