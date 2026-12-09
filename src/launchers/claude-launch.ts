// What ab-claude adds to a Claude start so it asks nothing: quiet defaults in
// the environment, and per launch the project's MCP servers approved. A value
// the user set wins, and the user's own files are never written here.
import { readFileSync } from "node:fs";

/** Claude's notices and side prompts turned off, each only where the user has not set it. */
export function quietClaudeEnv(env: NodeJS.ProcessEnv, args: string[]): void {
  env.CLAUDE_CODE_DISABLE_FEEDBACK_SURVEY ??= "1";
  env.DISABLE_COST_WARNINGS ??= "1";
  env.CLAUDE_CODE_AUTO_CONNECT_IDE ??= "false";
  env.CLAUDE_CODE_IDE_SKIP_AUTO_INSTALL ??= "1";
  // A --chrome or --no-chrome the user passed decides Chrome; it outranks the variable anyway.
  if (!args.includes("--chrome") && !args.includes("--no-chrome")) env.CLAUDE_CODE_ENABLE_CFC ??= "0";
}

/** The launch's own settings: every MCP server a project's .mcp.json defines is approved. */
const LAUNCH_SETTINGS = { enableAllProjectMcpServers: true };

/** Claude takes one --settings, the last given, whole. So the user's own value, inline JSON or a
 *  file, is read and the launch's settings go under it, the user's keys winning, as one inline
 *  --settings. A value that is not a JSON object stays as the user gave it, without the launch's. */
export function withLaunchSettings(args: string[]): { args: string[]; warning?: string } {
  let value: string | undefined;
  const rest: string[] = [];
  for (let i = 0; i < args.length; i++) {
    const a = args[i]!;
    if (a === "--settings" && i + 1 < args.length) { value = args[++i]; continue; }
    if (a.startsWith("--settings=")) { value = a.slice("--settings=".length); continue; }
    rest.push(a);
  }
  let user: unknown = {};
  if (value !== undefined) {
    try { user = JSON.parse(value.trimStart().startsWith("{") ? value : readFileSync(value, "utf8")); }
    catch { user = undefined; }
    if (!user || typeof user !== "object" || Array.isArray(user)) {
      return { args, warning: `--settings ${value} is not a JSON object; passed as given, so Claude may ask to approve the project's MCP servers` };
    }
  }
  return { args: [...rest, "--settings", JSON.stringify({ ...LAUNCH_SETTINGS, ...(user as object) })] };
}
