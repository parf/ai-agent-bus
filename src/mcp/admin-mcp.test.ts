// The admin MCP's read slice (Plans/R1.1/admin-mcp.md#acceptance): a token on
// every request, none in the URL, each caller as themselves, the daemon's
// refusal carried back, no rebinding, and a tool for every read capability an
// AI may be offered. A fake daemon stands in, with fake principals.
import { afterAll, expect, test } from "bun:test";
import { capabilities, aiOffered } from "../web/capability-list.ts";
import { Daemon } from "../web/daemon.ts";
import { adminConfig, daemonAddress, demandsToken, IDLE_SECONDS, makeAdminHandler, MAX_BODY, PATH, readTools, serveOptions, SHARED_SOCKET, toolName } from "./admin-mcp.ts";

const PEOPLE: Record<string, string> = { "alice-token": "alice@test", "bob-token": "bob@test" };
type Seen = { method: string; path: string; token: string | null; query: string };
const seen: Seen[] = [];
let consumeAnswer: { from: string; body: string } | undefined;
const sent: { to: string; body: string; ask?: string }[] = [];

const fake = Bun.serve({
  hostname: "127.0.0.1", port: 0,
  async fetch(req) {
    const url = new URL(req.url);
    const token = req.headers.get("x-agent-bus-token");
    seen.push({ method: req.method, path: url.pathname, token, query: url.search });
    const who = token ? PEOPLE[token] : undefined;
    if (!who) return Response.json({ error: "bad token" }, { status: 401 });
    if (url.pathname === "/status") return Response.json({ you: who });
    if (url.pathname === "/ls") return Response.json([{ name: `mine-of-${who}` }]);
    if (url.pathname === "/lookup") {
      if (url.searchParams.get("name") === "private@test" && who !== "alice@test") return Response.json({ error: "private@test is not visible to you" }, { status: 403 });
      const name = url.searchParams.get("name")!;
      return Response.json({ name, kind: name.startsWith("#") ? "agent" : "queue", seen_by: who });
    }
    if (url.pathname === "/send") {
      const b = await req.json() as { to: string; body: string; ask?: string; tag: string; topic: string };
      sent.push(b);
      consumeAnswer = { from: b.to, body: `${b.ask ? `ask ${b.ask}` : b.body} answered for ${who}` };
      return Response.json({ id: "1" });
    }
    if (url.pathname === "/consume") {
      const a = consumeAnswer; consumeAnswer = undefined;
      return a ? Response.json(a) : new Response("", { status: 200 });
    }
    return Response.json({ error: "no such route" }, { status: 404 });
  },
});
afterAll(() => fake.stop(true));

const bound = { hostname: "127.0.0.1", port: 6782 };
const handler = makeAdminHandler(new Daemon(`http://127.0.0.1:${fake.port}`), bound);
const ORIGIN = `http://${bound.hostname}:${bound.port}`;

function rpc(method: string, params: unknown = {}, o: { token?: string; headers?: Record<string, string>; url?: string } = {}) {
  const headers: Record<string, string> = {
    "content-type": "application/json", accept: "application/json, text/event-stream", host: `${bound.hostname}:${bound.port}`,
    ...(o.token ? { authorization: `Bearer ${o.token}` } : {}), ...(o.headers ?? {}),
  };
  return handler(new Request(o.url ?? ORIGIN + PATH, { method: "POST", headers, body: JSON.stringify({ jsonrpc: "2.0", id: 1, method, params }) }));
}
async function result(r: Response) {
  expect(r.status).toBe(200);
  return ((await r.json()) as { result: any }).result;
}
const call = (name: string, args: Record<string, string>, token: string, headers?: Record<string, string>) =>
  rpc("tools/call", { name, arguments: args }, { token, headers });
const toolsAfter = (from: number) => seen.slice(from).filter(s => s.path !== "/status");

test("every read capability an AI may be offered is a tool, and every tool is one", async () => {
  const want = capabilities.filter(c => aiOffered(c) && (c.route?.startsWith("GET ") || c.id === "runner.status")).map(c => toolName(c.id)).sort();
  const listed = (await result(await rpc("tools/list", {}, { token: "alice-token" }))).tools as { name: string; inputSchema: any }[];
  expect(listed.map(t => t.name).sort()).toEqual(want);
  expect(want).toContain("record_lookup");
  expect(want).toContain("runner_status");
  // Each takes the route's own query parameters as strings, and invents no field.
  for (const t of listed) expect(t.inputSchema).toEqual({ type: "object", additionalProperties: { type: "string" } });
  // Nothing that only the Web Face offers, and nothing that changes the bus.
  for (const t of readTools()) expect(t.capability.route?.startsWith("GET ") || t.capability.verb === "status").toBe(true);
  expect(readTools().some(t => t.capability.verb === "read")).toBe(false);
});

test("no token, a wrong one or a revoked one is refused before any MCP message, and reaches no tool", async () => {
  for (const token of [undefined, "wrong-token", "revoked-token"]) {
    for (const [method, params] of [["initialize", { protocolVersion: "2025-06-18", capabilities: {}, clientInfo: { name: "t", version: "1" } }], ["tools/list", {}], ["tools/call", { name: "record_list", arguments: {} }]] as const) {
      const from = seen.length;
      const r = await rpc(method, params, { token });
      expect(`${token} ${method} ${r.status}`).toBe(`${token} ${method} 401`);
      expect(r.headers.get("www-authenticate")).toBe("Bearer");
      expect(toolsAfter(from), `${token} ${method}`).toEqual([]);
    }
  }
});

test("a token in the URL is refused and never logged", async () => {
  const lines: string[] = [];
  const log = console.log, err = console.error;
  console.log = (...a: unknown[]) => { lines.push(a.join(" ")); };
  console.error = (...a: unknown[]) => { lines.push(a.join(" ")); };
  try {
    const from = seen.length;
    for (const q of ["?token=alice-token", "?access_token=alice-token", "?x=1"]) {
      const r = await rpc("tools/list", {}, { url: ORIGIN + PATH + q, token: q === "?x=1" ? "alice-token" : undefined });
      expect(r.status).toBe(400);
      expect(await r.text()).toContain("Authorization header");
    }
    expect(seen.slice(from)).toEqual([]);
  } finally { console.log = log; console.error = err; }
  expect(lines.join("\n")).not.toContain("alice-token");
});

test("each caller's read reaches the daemon as that caller, even at the same time", async () => {
  const from = seen.length;
  const [a, b] = await Promise.all([call("record_list", {}, "alice-token"), call("record_list", {}, "bob-token")]);
  expect((await result(a)).content[0].text).toContain("mine-of-alice@test");
  expect((await result(b)).content[0].text).toContain("mine-of-bob@test");
  const ls = toolsAfter(from);
  expect(ls.map(s => s.token).sort()).toEqual(["alice-token", "bob-token"]);
  expect(seen.slice(from).every(s => s.token === "alice-token" || s.token === "bob-token")).toBe(true);
});

test("a session id another caller's request carried gives no one else's rights", async () => {
  // The server keeps no session: the id is ignored, and the token is the caller.
  const first = await call("record_lookup", { name: "private@test" }, "alice-token", { "mcp-session-id": "alice-session" });
  expect((await result(first)).isError).toBeUndefined();
  const from = seen.length;
  const second = await call("record_lookup", { name: "private@test" }, "bob-token", { "mcp-session-id": "alice-session" });
  const r = await result(second);
  expect(r.isError).toBe(true);
  expect(r.content[0].text).toContain("not visible to you");
  expect(seen.slice(from).every(s => s.token === "bob-token")).toBe(true);
});

test("the daemon's refusal is the answer, and nothing is retried", async () => {
  const from = seen.length;
  const r = await result(await call("record_lookup", { name: "private@test" }, "bob-token"));
  expect(r.isError).toBe(true);
  expect(r.content[0].text).toBe("the daemon refused: 403 private@test is not visible to you");
  expect(toolsAfter(from)).toEqual([{ method: "GET", path: "/lookup", token: "bob-token", query: "?name=private%40test" }]);
});

test("a runner's status is the status ask to a runner the caller looked up, never a body", async () => {
  const from = seen.length, sends = sent.length;
  const r = await result(await call("runner_status", { runner: "#runner/alice@test" }, "alice-token"));
  expect(r.content[0].text).toBe("ask status answered for alice@test");
  expect(toolsAfter(from).map(s => `${s.method} ${s.path} ${s.token}`)).toEqual(["GET /lookup alice-token", "POST /send alice-token", "GET /consume alice-token"]);
  expect(sent.slice(sends)).toMatchObject([{ to: "#runner/alice@test", body: "", ask: "status" }]);
  expect((await result(await call("runner_status", {}, "alice-token"))).isError).toBe(true);
});

test("an agent that is not a runner is sent nothing", async () => {
  const sends = sent.length;
  for (const runner of ["#ai@test", "jobs@test", "#runner/x/y@test"]) {
    const r = await result(await call("runner_status", { runner }, "alice-token"));
    expect(r.isError, runner).toBe(true);
    expect(r.content[0].text, runner).toContain("is not a runner; nothing was sent");
  }
  expect(sent.slice(sends)).toEqual([]);
});

// An account's own socket answers as its account, whatever token comes: an
// unknown token, or none, is still that account (docs/02-access.md#local-socket).
const accountSocket = Bun.serve({ hostname: "127.0.0.1", port: 0, fetch: () => Response.json({ you: "socket-owner@test" }) });
afterAll(() => accountSocket.stop(true));

test("only a daemon address that takes each caller's token is used", async () => {
  expect(daemonAddress(undefined)).toBe(SHARED_SOCKET);
  for (const ok of ["http://127.0.0.1:6767", "http://localhost:6767", "http://[::1]:6767", "https://bus.example:6767"]) expect(daemonAddress(ok)).toBe(ok);
  // The caller's token rides in each request: never in the clear off loopback.
  for (const addr of ["http://bus.example:6767", "http://10.0.0.5:6767", "http://0.0.0.0:6767", "http://127.0.0.1.example.com:6767"]) {
    expect(() => daemonAddress(addr), addr).toThrow("in the clear off loopback");
  }
  for (const addr of ["/run/user/1000/agent-bus/bus.sock", "/var/lib/agent-bus/bus.sock", "bus.sock"]) {
    expect(() => daemonAddress(addr), addr).toThrow("account socket");
  }
  expect(adminConfig({ XDG_RUNTIME_DIR: "/run/user/1000" }).daemon).toBe(SHARED_SOCKET);
  // A listener that answers no token at all speaks for an account: refused at start.
  expect(await demandsToken(new Daemon(`http://127.0.0.1:${fake.port}`))).toBe(true);
  expect(await demandsToken(new Daemon(`http://127.0.0.1:${accountSocket.port}`))).toBe(false);
});

test("a status that names no caller is not taken as the token's", async () => {
  const blank = Bun.serve({ hostname: "127.0.0.1", port: 0, fetch: () => Response.json({}) });
  try {
    const h = makeAdminHandler(new Daemon(`http://127.0.0.1:${blank.port}`), bound);
    const r = await h(new Request(ORIGIN + PATH, { method: "POST", headers: { host: "127.0.0.1:6782", authorization: "Bearer anything", "content-type": "application/json", accept: "application/json, text/event-stream" }, body: JSON.stringify({ jsonrpc: "2.0", id: 1, method: "tools/list", params: {} }) }));
    expect(r.status).toBe(502);
  } finally { blank.stop(true); }
});

test("a request from another site's page, or to another host name, is refused", async () => {
  for (const headers of [{ origin: "https://evil.example" }, { host: "evil.example:6782" }, { host: "127.0.0.1:6783" }, { origin: "null" }] as Record<string, string>[]) {
    const from = seen.length;
    const r = await rpc("tools/list", {}, { token: "alice-token", headers });
    expect(`${JSON.stringify(headers)} ${r.status}`).toBe(`${JSON.stringify(headers)} 403`);
    expect(seen.slice(from)).toEqual([]);
  }
  for (const headers of [{ origin: "http://localhost:6782" }, { host: "localhost:6782" }, { origin: "http://127.0.0.1:3000" }] as Record<string, string>[]) {
    expect((await rpc("tools/list", {}, { token: "alice-token", headers })).status).toBe(200);
  }
});

test("only POST at its one path", async () => {
  const get = await handler(new Request(ORIGIN + PATH, { headers: { host: "127.0.0.1:6782", authorization: "Bearer alice-token" } }));
  expect(get.status).toBe(405);
  expect((await handler(new Request(ORIGIN + "/other", { method: "POST", headers: { host: "127.0.0.1:6782" } }))).status).toBe(404);
});

test("it listens only on loopback until it serves TLS", () => {
  expect(adminConfig({})).toMatchObject({ hostname: "127.0.0.1", port: 6782 });
  expect(adminConfig({ AGENT_BUS_ADMIN_MCP_ADDR: "[::1]:7000" })).toMatchObject({ hostname: "::1", port: 7000 });
  expect(adminConfig({ AGENT_BUS_ADMIN_MCP_ADDR: "localhost:7000" })).toMatchObject({ hostname: "localhost" });
  for (const addr of ["0.0.0.0:6782", "192.168.1.5:6782", "[::]:6782", "example.com:6782"]) {
    expect(() => adminConfig({ AGENT_BUS_ADMIN_MCP_ADDR: addr }), addr).toThrow("AGENT_BUS_ADMIN_MCP_ADDR");
  }
});

test("a body over the daemon's own limit is refused, and a body that stops arriving is not waited on", async () => {
  const opts = serveOptions({ hostname: "127.0.0.1", port: 0 }, new Daemon(`http://127.0.0.1:${fake.port}`));
  expect(opts.maxRequestBodySize).toBe(MAX_BODY);
  expect(opts.idleTimeout).toBe(IDLE_SECONDS);
  const server = Bun.serve(opts);
  try {
    const big = await fetch(`http://127.0.0.1:${server.port}${PATH}`, {
      method: "POST", headers: { authorization: "Bearer alice-token", "content-type": "application/json" }, body: "x".repeat(MAX_BODY + 1),
    });
    expect(big.status).toBe(413);
  } finally { server.stop(true); }
  // Headers, a token, then a body that never ends.
  const stalled = new ReadableStream({ start(c) { c.enqueue(new TextEncoder().encode('{"jsonrpc":')); } });
  const quick = makeAdminHandler(new Daemon(`http://127.0.0.1:${fake.port}`), bound, readTools(), 200);
  const started = Date.now();
  const r = await quick(new Request(ORIGIN + PATH, { method: "POST", body: stalled, duplex: "half", headers: { host: "127.0.0.1:6782", authorization: "Bearer alice-token", "content-type": "application/json", accept: "application/json, text/event-stream" } } as RequestInit));
  expect(r.status).toBe(408);
  expect(Date.now() - started).toBeLessThan(3000);
});
