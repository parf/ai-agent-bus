import { timingSafeEqual } from "node:crypto";
import { Server } from "@modelcontextprotocol/sdk/server/index.js";
import { StdioServerTransport } from "@modelcontextprotocol/sdk/server/stdio.js";
import { CallToolRequestSchema, ListToolsRequestSchema } from "@modelcontextprotocol/sdk/types.js";
import { ProposalForwarder, proposalTool, toolError } from "./ask-ai-propose.ts";
import { version } from "./version.ts";

export function sameToken(expected: string, actual: string | null) {
  if (!actual) return false;
  const left = Buffer.from(expected);
  const right = Buffer.from(actual);
  return left.length === right.length && timingSafeEqual(left, right);
}

export function nativeProposalListener(proposals: ProposalForwarder, isReady: () => boolean) {
  const token = "Bearer " + crypto.randomUUID();
  const listener = Bun.serve({
    hostname: "127.0.0.1", port: 0, maxRequestBodySize: 12 * 1024,
    async fetch(request) {
      if (!sameToken(token, request.headers.get("Authorization"))) return new Response(null, { status: 401 });
      if (new URL(request.url).pathname !== "/propose" || request.method !== "POST") return new Response(null, { status: 404 });
      if (!isReady()) return Response.json(toolError("The Ask AI session is not ready."));
      const args = await request.json().catch(() => undefined);
      if (!args || typeof args !== "object" || Array.isArray(args)) return new Response(null, { status: 400 });
      return Response.json(await proposals.propose(args as Record<string, unknown>));
    },
  });
  return {
    url: `http://127.0.0.1:${listener.port}/propose`,
    token,
    stop: () => listener.stop(true),
  };
}

export async function serveNativeProposal() {
  const url = process.env.ASK_AI_PROPOSAL_URL;
  const token = process.env.ASK_AI_PROPOSAL_AUTH;
  if (!url || !/^http:\/\/127\.0\.0\.1:[0-9]+\/propose$/.test(url) || !token) {
    throw new Error("The Ask AI proposal tool requires its private adapter.");
  }
  const server = new Server({ name: "ask-ai", version }, { capabilities: { tools: {} } });
  server.setRequestHandler(ListToolsRequestSchema, async () => ({ tools: [proposalTool] }));
  server.setRequestHandler(CallToolRequestSchema, async ({ params }) => {
    if (params.name !== proposalTool.name) return toolError("Unknown Ask AI tool.");
    try {
      const response = await fetch(url, {
        method: "POST", headers: { Authorization: token, "Content-Type": "application/json" },
        body: JSON.stringify(params.arguments ?? {}), signal: AbortSignal.timeout(7000),
      });
      if (response.ok) return await response.json() as ReturnType<typeof toolError>;
    } catch {
      // The model only needs the outcome, never the control URL or token.
    }
    return toolError("The proposal could not be delivered to the Ask AI runner.");
  });
  const close = new Promise<void>(resolve => { server.onclose = resolve; });
  await server.connect(new StdioServerTransport());
  await close;
}
