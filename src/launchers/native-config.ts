import { codexPrompted, CODEX_TOOL_TIMEOUT_SEC } from "../mcp/tool-access.ts";

/**
 * Codex's trust in the launch directory, per run, for every ab-codex start, so
 * Codex never stops to ask: its documented config override, so the person's
 * config.toml is never edited and nothing wider than that one directory is
 * trusted. The inline-table form, because Codex reads a dotted `-c` key path
 * without its quotes and refuses a directory whose name holds a dot.
 */
export function codexTrustArgs(cwd: string): string[] {
  return ["-c", `projects={${JSON.stringify(cwd)}={trust_level="trusted"}}`];
}

const toml = (v: string) => JSON.stringify(v);

export function codexFaceArgs(faceCommand: string[], envFile: string): string[] {
  // Left to itself, Codex waits for the first call before it starts a server whose tools it already knows, also after a
  // reload. The launcher holds messages back while the face is away, so that call would never come. The person's own -c
  // comes before this one, so this one wins.
  return ["-c", `mcp_servers.agent-bus={command=${toml(faceCommand[0]!)},args=[${faceCommand.slice(1).map(toml).join(",")}],env={AGENT_BUS_SESSION_FILE=${toml(envFile)},AGENT_BUS_WAIT_FOR_SESSION_FILE="1"},enabled=true,tool_timeout_sec=${CODEX_TOOL_TIMEOUT_SEC},default_tools_approval_mode="approve",${codexPrompted()}}`,
    "-c", "features.mcp_lazy_stdio_startup=false"];
}

export function shellIdentity(envFile: string, address: string | undefined): Record<string, string> {
  return { AGENT_BUS_SESSION_FILE: envFile, ...(address ? { AGENT_BUS_ADDR: address } : {}) };
}

export function opencodeFaceServers(faceCommand: string[], envFile: string): Record<string, unknown> {
  return { "agent-bus": { type: "local", command: faceCommand, environment: { AGENT_BUS_SESSION_FILE: envFile } } };
}
