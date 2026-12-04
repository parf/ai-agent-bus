// Whose a runtime session is, as the launcher saves it beside its other session state: the bus name an ordinary
// start bound it to, or Ask AI's label. The Codex face reads it too, so that it leaves Ask AI's threads alone (J185).
import { createHash } from "node:crypto";
import { readFileSync } from "node:fs";
import { homedir } from "node:os";
import { join } from "node:path";

export const ASK_AI_LABEL = "Ask AI";
export const sessionStateDir = (env: NodeJS.ProcessEnv = process.env) =>
  join(env.XDG_STATE_HOME || join(homedir(), ".local/state"), "agent-bus/sessions");
export const sessionMarkFile = (dir: string, runtime: string, id: string) =>
  join(dir, `${createHash("sha256").update(`${runtime}:${id}`).digest("hex")}.json`);

/** Whether Ask AI opened this session. A missing or unreadable mark is not Ask AI's: it never fails a start. */
export function askAISession(dir: string, runtime: string, id: string): boolean {
  try { return JSON.parse(readFileSync(sessionMarkFile(dir, runtime, id), "utf8"))?.name === ASK_AI_LABEL; }
  catch { return false; }
}
