import { realpathSync } from "node:fs";
import { join } from "node:path";
import { CLAUDE_TOOL_PREFIX } from "../mcp/tool-access.ts";

// An Ask AI start (Plans/R1.1/TODO.md T-78): the person's runner hands the
// launcher its private bridge socket and the session id it chose, and the
// session's channel serves the bridge instead of the bus face. ab-claude only
// so far.

/** The bridge of an Ask AI start, or undefined for an ordinary start; refuses a start it cannot serve. */
export function askAIStart(runtime: string, bridge: string | undefined, sessionID: string | undefined): string | undefined {
  if (bridge === undefined) return undefined;
  if (!bridge.startsWith("/")) throw new Error("AGENT_BUS_ASK_AI_BRIDGE must be an absolute socket path");
  if (runtime !== "claude") throw new Error(`an Ask AI start runs ab-claude only; ab-${runtime} does not take AGENT_BUS_ASK_AI_BRIDGE yet`);
  if (!sessionID) throw new Error("an Ask AI start needs --session-id <uuid>");
  return bridge;
}

/**
 * What the plugin's channel process gets on top of the session's face
 * environment: the bridge, and in a checkout the bridge channel as its entry.
 * A release's channel entry switches on the variable itself (src/ts-main.ts).
 */
export function askAIFace(bridge: string, compiled: boolean, launchers: string): Record<string, string> {
  const env: Record<string, string> = { AGENT_BUS_ASK_AI_BRIDGE: bridge };
  if (!compiled) env.AGENT_BUS_MCP_ENTRY = realpathSync(join(launchers, "../mcp/ask-ai-channel.ts"));
  return env;
}

/** The bridge channel's tools: a detached session has nobody to answer a permission prompt. */
export const askAITools = ["reply", "propose"].map(n => CLAUDE_TOOL_PREFIX + n);
