// Entry point for agy's agent-bus plugin MCP server.
// Outside an ab-agy session AGENT_BUS_MCP_ENTRY is unset; answer minimal
// empty-tool MCP JSON-RPC until stdin closes so plain agy sessions see no error.
const entry = process.env.AGENT_BUS_MCP_ENTRY;
if (!entry) {
  let buf = "";
  process.stdin.setEncoding("utf8");
  process.stdin.on("data", (chunk: string) => {
    buf += chunk;
    for (let nl = buf.indexOf("\n"); nl >= 0; nl = buf.indexOf("\n")) {
      const line = buf.slice(0, nl).trim();
      buf = buf.slice(nl + 1);
      if (!line) continue;
      try {
        const msg = JSON.parse(line) as { id?: unknown; method?: string; params?: { protocolVersion?: string } };
        if (msg.id === undefined) continue;
        if (msg.method === "initialize") {
          process.stdout.write(JSON.stringify({
            jsonrpc: "2.0",
            id: msg.id,
            result: {
              protocolVersion: msg.params?.protocolVersion || "2024-11-05",
              capabilities: { tools: {} },
              serverInfo: { name: "agent-bus", version: "0.0.0" },
            },
          }) + "\n");
        } else if (msg.method === "tools/list") {
          process.stdout.write(JSON.stringify({ jsonrpc: "2.0", id: msg.id, result: { tools: [] } }) + "\n");
        } else if (msg.method === "ping") {
          process.stdout.write(JSON.stringify({ jsonrpc: "2.0", id: msg.id, result: {} }) + "\n");
        } else {
          process.stdout.write(JSON.stringify({ jsonrpc: "2.0", id: msg.id, error: { code: -32601, message: "not in an ab-agy session" } }) + "\n");
        }
      } catch { /* ignore malformed line */ }
    }
  });
  process.stdin.on("end", () => process.exit(0));
  process.stdin.resume();
} else if (/\.[cm]?[jt]s$/.test(entry)) {
  await import(entry);
} else {
  const face = Bun.spawn([entry, "mcp"], { stdio: ["inherit", "inherit", "inherit"] });
  for (const signal of ["SIGINT", "SIGTERM", "SIGHUP"] as const) process.on(signal, () => face.kill(signal));
  process.exit(await face.exited);
}
export {};
