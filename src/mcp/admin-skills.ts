import type { Server } from "@modelcontextprotocol/sdk/server/index.js";
import { ErrorCode, GetPromptRequestSchema, ListPromptsRequestSchema, McpError } from "@modelcontextprotocol/sdk/types.js";
import addAgent from "../plugin/skills/add-agent/SKILL.md" with { type: "text" };
import createMount from "../plugin/skills/create-mount/SKILL.md" with { type: "text" };
import diagnoseOfflineAgent from "../plugin/skills/diagnose-offline-agent/SKILL.md" with { type: "text" };
import rotateSecret from "../plugin/skills/rotate-secret/SKILL.md" with { type: "text" };
import setUpBundledAgent from "../plugin/skills/set-up-bundled-agent/SKILL.md" with { type: "text" };

// The plugin and the compiled admin MCP use the same Markdown. The first two
// front-matter fields supply the MCP listing, and get returns the whole file.
const skills = [addAgent, createMount, diagnoseOfflineAgent, rotateSecret, setUpBundledAgent].map(text => {
  const fields = /^---\nname: ([a-z][a-z0-9-]*)\ndescription: ([^\n]+)\n---\n/.exec(text);
  if (!fields) throw new Error("an admin SKILL.md needs name and description front matter");
  return { name: fields[1]!, description: fields[2]!, text };
});

export function addAdminPrompts(server: Server): void {
  server.setRequestHandler(ListPromptsRequestSchema, async () => ({
    prompts: skills.map(({ name, description }) => ({ name, description })),
  }));
  server.setRequestHandler(GetPromptRequestSchema, async ({ params }) => {
    const skill = skills.find(({ name }) => name === params.name);
    if (!skill) throw new McpError(ErrorCode.InvalidParams, "unknown admin skill");
    if (Object.keys(params.arguments ?? {}).length) throw new McpError(ErrorCode.InvalidParams, "admin skills take no arguments");
    return { description: skill.description, messages: [{ role: "user", content: { type: "text", text: skill.text } }] };
  });
}
