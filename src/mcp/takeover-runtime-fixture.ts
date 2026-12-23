// A stand-in Claude that does what a test tells it, for launchers/takeover-smoke.ts: each line appended to
// $TEST_EVENTS.do is one order, answered by one row of $TEST_EVENTS. Bus, launcher and face are real.
import { appendFileSync, existsSync, mkdirSync, readFileSync } from "node:fs";
import { join } from "node:path";
import { Client } from "@modelcontextprotocol/sdk/client/index.js";
import { StdioClientTransport } from "@modelcontextprotocol/sdk/client/stdio.js";

if (process.argv[2] === "plugin") { await import("./launcher-runtime-fixture.ts"); }
const args = process.argv.slice(2), file = process.env.TEST_EVENTS!;
const event = (kind: string, data: unknown = {}) => appendFileSync(file, JSON.stringify({ kind, data, pid: process.pid, at: Date.now() }) + "\n");
event("begins");
const id = args[Math.max(args.indexOf("--session-id"), args.indexOf("--resume")) + 1]!;
const transcripts = join(process.env.CLAUDE_CONFIG_DIR!, "projects", process.cwd().replace(/[^a-zA-Z0-9]/g, "-"));
mkdirSync(transcripts, { recursive: true });
appendFileSync(join(transcripts, `${id}.jsonl`), JSON.stringify({ type: "user" }) + "\n");
const plugin = JSON.parse(readFileSync(new URL("../plugin/.claude-plugin/plugin.json", import.meta.url), "utf8")).mcpServers["agent-bus"];
const env = JSON.parse(readFileSync(process.env.AGENT_BUS_SESSION_FILE!, "utf8"));

// As Claude does at /mcp: a new face process, with this process's own environment.
const connect = async (session = id) => {
  const client = new Client({ name: "takeover-test", version: "1" });
  client.fallbackNotificationHandler = async n => { if (n.method === "notifications/claude/channel") event("shown", String((n.params as any).content)); };
  await client.connect(new StdioClientTransport({ command: plugin.command, stderr: "ignore",
    args: plugin.args.map((a: string) => a.replaceAll("${CLAUDE_PLUGIN_ROOT}", join(import.meta.dir, "../plugin"))),
    env: { AGENT_BUS_PUSH_FIRST_READ_MS: "0", ...process.env, ...plugin.env, CLAUDE_CODE_SESSION_ID: session } as Record<string, string> }));
  return client;
};
let main = await connect(), fork: Client | undefined;
event("started", { id, name: env.AGENT_BUS_NAME, takeover: process.env.AGENT_BUS_TAKEOVER ?? null });
for (let done = 0; ; await Bun.sleep(20)) {
  const orders = existsSync(file + ".do") ? readFileSync(file + ".do", "utf8").split("\n").slice(0, -1) : [];
  for (; done < orders.length; done++) {
    const [run, order, ...rest] = JSON.parse(orders[done]!) as string[];
    if (run !== id) continue;
    if (order === "exit") process.exit(Number(rest[0]));
    if (order === "disconnect") await main.close();
    if (order === "reconnect") { await main.close(); main = await connect(); }
    if (order === "fork") fork = await connect(rest[0]);
    let said = "";
    if (order === "tool" || order === "fork-tool") {
      const answer = await (order === "tool" ? main : fork!).callTool({ name: rest[0]!, arguments: JSON.parse(rest[1] ?? "{}") }) as any;
      said = `${answer.isError ? "error" : "ok"}: ${answer.content?.[0]?.text}`;
    }
    event("done", { n: done, said });
  }
}
