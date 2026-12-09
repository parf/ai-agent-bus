// What ab-claude adds to a Claude start so it asks nothing: quiet defaults in
// the environment, and per launch the project's MCP servers approved. A value
// the user set wins, and the user's own files are never written here.
import { mergeSettings, userSettings } from "./claude-hooks.ts";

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

/** Claude takes one --settings, the last given, whole. So every --settings the user gave is merged
 *  (userSettings, as the state hooks read them) over the launch's settings into one inline value:
 *  the user's keys win. A value that is missing or not a JSON object fails the start. */
export function withLaunchSettings(args: string[], read?: (path: string) => string): string[] {
  const { rest, user } = userSettings(args, read);
  return [...rest, "--settings", JSON.stringify(mergeSettings(LAUNCH_SETTINGS, user))];
}
