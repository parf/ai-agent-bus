// The admin MCP's read slice (Plans/R1.1/admin-mcp.md#acceptance): a token on
// every request, none in the URL, each caller as themselves, the daemon's
// refusal carried back, no rebinding, and a tool for every read capability an
// AI may be offered. A fake daemon stands in, with fake principals.
import { afterAll, expect, test } from "bun:test";
import { chmodSync, mkdirSync, mkdtempSync, rmSync } from "node:fs";
import { join, resolve } from "node:path";
import { capabilities, aiOffered } from "../web/capability-list.ts";
import { Daemon } from "../web/daemon.ts";
import { adminConfig, daemonAddress, demandsToken, IDLE_SECONDS, makeAdminHandler, MAX_BODY, PATH, readTools, serveOptions, SHARED_SOCKET, toolName } from "./admin-mcp.ts";

const PEOPLE: Record<string, string> = { "alice-token": "alice@test", "bob-token": "bob@test" };
type Seen = { method: string; path: string; token: string | null; query: string; body?: any };
const seen: Seen[] = [];
let consumeAnswer: { from: string; body: string } | undefined;
const sent: { to: string; body: string; ask?: string }[] = [];

const fake = Bun.serve({
  hostname: "127.0.0.1", port: 0,
  async fetch(req) {
    const url = new URL(req.url);
    const token = req.headers.get("x-agent-bus-token");
    const text = req.method === "POST" ? await req.text() : "";
    seen.push({ method: req.method, path: url.pathname, token, query: url.search, ...(text ? { body: JSON.parse(text) } : {}) });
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
      const b = JSON.parse(text) as { to: string; body: string; ask?: string; tag: string; topic: string };
      sent.push(b);
      consumeAnswer = { from: b.to, body: `${b.ask ? `ask ${b.ask}` : b.body} answered for ${who}` };
      return Response.json({ id: "1" });
    }
    if (url.pathname === "/consume") {
      const a = consumeAnswer; consumeAnswer = undefined;
      return a ? Response.json(a) : new Response("", { status: 200 });
    }
    if (url.pathname === "/token") return Response.json({ name: JSON.parse(text).name, token: "issued-fixture-token" });
    if (url.pathname === "/secret") return Response.json({ name: JSON.parse(text).name, set: true });
    if (req.method === "POST") return new Response("", { status: 200 });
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

test("every capability an AI may be offered is a tool, and every tool is one", async () => {
  // The faces leg's MCP half (capabilities.go): no capability the MCP face offers lacks its tool.
  const want = capabilities.filter(c => aiOffered(c)).map(c => toolName(c.id)).sort();
  const listed = (await result(await rpc("tools/list", {}, { token: "alice-token" }))).tools as { name: string; inputSchema: any }[];
  expect(listed.map(t => t.name).sort()).toEqual(want);
  for (const name of ["record_lookup", "runner_status", "record_deactivate", "credential_issue", "agent_stop", "mount_token"]) expect(want).toContain(name);
  // Each takes its route's own query parameters or body, or a runner's words, and invents no field.
  for (const t of listed) {
    const c = capabilities.find(x => toolName(x.id) === t.name)!;
    const body = c.route && !c.route.startsWith("GET ");
    if (!body) { expect(t.inputSchema, t.name).toEqual({ type: "object", additionalProperties: { type: "string" } }); continue; }
    // A body declares every field it takes, a dotted one inside its object, so no client has to guess a type.
    expect(t.inputSchema.type, t.name).toBe("object");
    expect(t.inputSchema.properties, t.name).toBeObject();
    const fields = (c.allow ?? []).map(f => f.split(".")[0]!);
    const marks = Object.entries(c.marks ?? {}).filter(([, v]) => v === null).map(([k]) => k);
    expect(Object.keys(t.inputSchema.properties).sort(), t.name).toEqual([...new Set([...fields, ...marks, ...(c.destructive ? ["confirm"] : [])])].sort());
    for (const f of c.allow ?? []) {
      const [head, field] = f.split(".");
      const s = field ? t.inputSchema.properties[head!].properties[field] : t.inputSchema.properties[head!];
      expect(s, `${t.name} ${f}`).toBeDefined();
      if (field) expect(t.inputSchema.properties[head!].type).toBe("object");
    }
  }
  // The list and object fields are typed as themselves: a string of JSON is what the daemon refused.
  const save = listed.find(t => t.name === "record_save")!.inputSchema;
  const list = { type: "array", items: { type: "string" } };
  for (const op of ["add", "add_to_set", "remove"]) expect(save.properties[op]).toEqual({ type: "object", properties: { tags: list, allow: list, maintainers: list, subs: list } });
  for (const f of ["tags", "allow", "roles", "subs", "maintainers"]) expect(save.properties[f]).toEqual(list);
  expect(save.properties.bound).toEqual({ type: "integer" });
  expect(save.properties.name).toEqual({ type: "string" });
  const resource = listed.find(t => t.name === "record_register")!.inputSchema.properties.resource;
  expect(resource.type).toBe("object");
  expect(resource.properties.template).toEqual({ type: "boolean" });
  for (const f of ["uri", "name", "title", "mimeType", "source"]) expect(resource.properties[f]).toEqual({ type: "string" });
  expect(listed.find(t => t.name === "group_administrators")!.inputSchema.properties.members).toEqual(list);
  expect(listed.find(t => t.name === "record_transfer")!.inputSchema.required).toEqual(["owner", "confirm"]);
  // Nothing that only the Web Face offers, and nothing that changes the bus.
  for (const t of readTools()) expect(t.capability.route?.startsWith("GET ") || t.capability.verb === "status").toBe(true);
  expect(readTools().some(t => t.capability.verb === "read")).toBe(false);
});

const skillNames = ["add-agent", "create-mount", "diagnose-offline-agent", "rotate-secret", "set-up-bundled-agent"];

test("the MCP prompts deliver the five plugin skills and cite only offered tools", async () => {
  const auth = { token: "alice-token" };
  const listedTools = (await result(await rpc("tools/list", {}, auth))).tools as { name: string }[];
  const offered = new Set(capabilities.filter(aiOffered).map(c => toolName(c.id)));
  const from = seen.length;
  const init = await result(await rpc("initialize", {
    protocolVersion: "2025-06-18", capabilities: {}, clientInfo: { name: "fixture", version: "1" },
  }, auth));
  expect(init.capabilities.prompts).toEqual({});
  const listed = (await result(await rpc("prompts/list", {}, auth))).prompts as { name: string; description: string }[];
  expect(listed.map(p => p.name).sort()).toEqual(skillNames);
  for (const { name, description } of listed) {
    const source = await Bun.file(new URL(`../plugin/skills/${name}/SKILL.md`, import.meta.url)).text();
    expect(source, name).toContain(`\nname: ${name}\ndescription: ${description}\n`);
    const prompt = await result(await rpc("prompts/get", { name }, auth));
    expect(prompt, name).toEqual({ description, messages: [{ role: "user", content: { type: "text", text: source } }] });
    // Inline code with a tool-shaped name is a tool reference. Web Face
    // actions and CLI commands are prose or literals with spaces.
    const cited = [...source.matchAll(/`([a-z][a-z0-9-]*(?:_[a-z0-9-]+)+)`/g)].map(m => m[1]!);
    expect(cited.length, `${name} must cite a tool`).toBeGreaterThan(0);
    for (const tool of cited) {
      expect(offered.has(tool), `${name}: ${tool} is not offered to the admin MCP`).toBe(true);
      expect(listedTools.some(t => t.name === tool), `${name}: ${tool} is missing from tools/list`).toBe(true);
    }
  }
  expect(toolsAfter(from)).toEqual([]);
});

test("admin prompts require authentication and take no arguments", async () => {
  for (const token of [undefined, "wrong-token", "revoked-token"]) {
    expect((await rpc("prompts/list", {}, { token })).status).toBe(401);
    expect((await rpc("prompts/get", { name: "add-agent" }, { token })).status).toBe(401);
  }
  const from = seen.length;
  for (const params of [{ name: "unknown" }, { name: "add-agent", arguments: { name: "#injected@test" } }]) {
    const response = await rpc("prompts/get", params, { token: "alice-token" });
    expect(response.status).toBe(200);
    expect((await response.json() as { error: { code: number } }).error.code).toBe(-32602);
  }
  expect(toolsAfter(from)).toEqual([]);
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
  // Each platform's installed shared socket, and only its own: the Mac's fixed install (MACP1).
  expect(daemonAddress(undefined, "darwin")).toBe("/usr/local/var/run/agent-bus/bus.sock");
  expect(daemonAddress("/usr/local/var/run/agent-bus/bus.sock", "darwin")).toBe("/usr/local/var/run/agent-bus/bus.sock");
  expect(daemonAddress(undefined, "linux")).toBe("/run/agent-bus/bus.sock");
  expect(() => daemonAddress("/usr/local/var/run/agent-bus/bus.sock", "linux")).toThrow("account socket");
  expect(() => daemonAddress("/run/agent-bus/bus.sock", "darwin")).toThrow("account socket");
  for (const addr of ["/usr/local/var/run/agent-bus/user-ann.sock", "/usr/local/var/run/agent-bus/user-_agentbusd.sock"]) {
    expect(() => daemonAddress(addr, "darwin"), addr).toThrow("account socket");
  }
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

test("a daemon answer that redirects is refused, and the caller's token goes nowhere else", async () => {
  const elsewhere: (string | null)[] = [];
  const other = Bun.serve({ hostname: "127.0.0.1", port: 0, fetch: req => { elsewhere.push(req.headers.get("x-agent-bus-token")); return Response.json({ you: "alice@test" }); } });
  const redirecting = Bun.serve({ hostname: "127.0.0.1", port: 0, fetch: req => {
    const url = new URL(req.url);
    if (url.pathname === "/status" && !req.headers.get("x-agent-bus-token")?.startsWith("moved")) return Response.json({ you: "alice@test" });
    return new Response("", { status: 302, headers: { location: `http://localhost:${other.port}${url.pathname}` } });
  } });
  try {
    const h = makeAdminHandler(new Daemon(`http://127.0.0.1:${redirecting.port}`), bound);
    const ask = (token: string, method: string, params: unknown) => h(new Request(ORIGIN + PATH, { method: "POST", headers: { host: "127.0.0.1:6782", authorization: `Bearer ${token}`, "content-type": "application/json", accept: "application/json, text/event-stream" }, body: JSON.stringify({ jsonrpc: "2.0", id: 1, method, params }) }));
    // A tool's call: the redirect is the daemon's refusal.
    const r = await result(await ask("alice-token", "tools/call", { name: "record_list", arguments: {} }));
    expect(r.isError).toBe(true);
    expect(r.content[0].text).toStartWith("the daemon refused: 302");
    // The token check itself: a redirect is no caller.
    expect((await ask("moved-token", "tools/list", {})).status).toBe(502);
    expect(elsewhere).toEqual([]);
  } finally { redirecting.stop(true); other.stop(true); }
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

// A CA-less self-signed certificate for the names a node would use.
function tlsFixture(): string {
  const base = resolve(import.meta.dir, "../../tmp");
  mkdirSync(base, { recursive: true });
  const dir = mkdtempSync(join(base, "admin-mcp-tls-"));
  const r = Bun.spawnSync(["openssl", "req", "-x509", "-newkey", "ec", "-pkeyopt", "ec_paramgen_curve:P-256", "-nodes", "-days", "2",
    "-subj", "/CN=node.test", "-addext", "subjectAltName=DNS:node.test,DNS:*.wild.test", "-keyout", join(dir, "key.pem"), "-out", join(dir, "cert.pem")]);
  if (r.exitCode !== 0) throw new Error(r.stderr.toString());
  chmodSync(join(dir, "key.pem"), 0o600);
  return dir;
}

test("off loopback it answers only over TLS, and to the names its certificate covers", async () => {
  expect(adminConfig({})).toMatchObject({ hostname: "127.0.0.1", port: 6782, tls: undefined });
  expect(adminConfig({ AGENT_BUS_ADMIN_MCP_ADDR: "[::1]:7000" })).toMatchObject({ hostname: "::1", port: 7000 });
  expect(adminConfig({ AGENT_BUS_ADMIN_MCP_ADDR: "localhost:7000" })).toMatchObject({ hostname: "localhost" });
  for (const addr of ["0.0.0.0:6782", "192.168.1.5:6782", "[::]:6782", "example.com:6782"]) {
    expect(() => adminConfig({ AGENT_BUS_ADMIN_MCP_ADDR: addr }), addr).toThrow("AGENT_BUS_ADMIN_MCP_TLS_DIR");
  }
  const dir = tlsFixture();
  try {
    const cfg = adminConfig({ AGENT_BUS_ADMIN_MCP_ADDR: "0.0.0.0:6782", AGENT_BUS_ADMIN_MCP_TLS_DIR: dir });
    expect(cfg.tls?.cert).toContain("BEGIN CERTIFICATE");
    expect(cfg.cert?.checkHost("node.test")).toBe("node.test");
    // A key anybody may read is refused, as the Web Face refuses it.
    chmodSync(join(dir, "key.pem"), 0o644);
    expect(() => adminConfig({ AGENT_BUS_ADMIN_MCP_ADDR: "0.0.0.0:6782", AGENT_BUS_ADMIN_MCP_TLS_DIR: dir })).toThrow("readable by everyone");
    chmodSync(join(dir, "key.pem"), 0o600);

    // Bound on port 0, as the wildcard address it serves: the listener's own port is the one it checks.
    const server = Bun.serve(serveOptions({ ...cfg, port: 0 }, new Daemon(`http://127.0.0.1:${fake.port}`)));
    try {
      // A refused connection is status 0, so a listener that does not speak TLS fails on the status.
      const ask = (url: string, host: string) => fetch(url, {
        method: "POST", tls: { rejectUnauthorized: false },
        headers: { host, authorization: "Bearer alice-token", "content-type": "application/json", accept: "application/json, text/event-stream" },
        body: JSON.stringify({ jsonrpc: "2.0", id: 1, method: "tools/list", params: {} }),
      } as RequestInit).then(r => r.status, () => 0);
      const url = `https://127.0.0.1:${server.port}${PATH}`;
      expect(await ask(url, `node.test:${server.port}`)).toBe(200);
      expect(await ask(url, `a.wild.test:${server.port}`)).toBe(200);
      // Only what the certificate covers: not the bind address, not a loopback name it leaves out.
      for (const host of ["other.test", "localhost", "127.0.0.1", "0.0.0.0", "[::1]"]) {
        expect(await ask(url, `${host}:${server.port}`), host).toBe(403);
      }
      // No plain port: a token sent in the clear is never answered.
      await expect(fetch(`http://127.0.0.1:${server.port}${PATH}`, { method: "POST", headers: { authorization: "Bearer alice-token" } })).rejects.toThrow();
    } finally { server.stop(true); }
    // A Host with no port is on the scheme's own: 443 over TLS.
    const on443 = makeAdminHandler(new Daemon(`http://127.0.0.1:${fake.port}`), { hostname: "0.0.0.0", port: 443, cert: cfg.cert });
    const at = (host: string) => on443(new Request(`https://${host}${PATH}`, {
      method: "POST", headers: { host, authorization: "Bearer alice-token", "content-type": "application/json", accept: "application/json, text/event-stream" },
      body: JSON.stringify({ jsonrpc: "2.0", id: 1, method: "tools/list", params: {} }),
    })).then(r => r.status);
    expect(await at("node.test")).toBe(200);
    expect(await at("node.test:443")).toBe(200);
    expect(await at("localhost")).toBe(403);
  } finally { rmSync(dir, { recursive: true, force: true }); }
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

// ---- AM3: the change tools ----

const posts = (from: number, path?: string) => seen.slice(from).filter(s => s.method === "POST" && s.path !== "/send" && (!path || s.path === path));

test("a destructive change needs its target's name repeated exactly, and confirm never reaches the daemon", async () => {
  for (const confirm of [undefined, "", "Q@test", "q@test ", "other@test"]) {
    const from = seen.length;
    const r = await result(await call("record_remove", { name: "q@test", ...(confirm === undefined ? {} : { confirm }) }, "alice-token"));
    expect(r.isError, `${confirm}`).toBe(true);
    expect(r.content[0].text).toContain("repeat the target's name in confirm; nothing was changed");
    expect(posts(from), `${confirm}`).toEqual([]);
  }
  const from = seen.length;
  const ok = await result(await call("record_remove", { name: "q@test", confirm: "q@test" }, "alice-token"));
  expect(ok.isError).toBeUndefined();
  expect(posts(from)).toEqual([{ method: "POST", path: "/unregister", token: "alice-token", query: "", body: { name: "q@test" } }]);
});

test("a destructive runner verb repeats its target too, and goes only to a runner", async () => {
  const sends = sent.length;
  expect((await result(await call("agent_stop", { runner: "#runner/alice@test", args: "hello" }, "alice-token"))).isError).toBe(true);
  expect((await result(await call("agent_stop", { runner: "#ai@test", args: "hello", confirm: "hello" }, "alice-token"))).content[0].text).toContain("is not a runner; nothing was sent");
  expect(sent.slice(sends)).toEqual([]);
  const r = await result(await call("agent_stop", { runner: "#runner/alice@test", args: "hello", confirm: "hello" }, "alice-token"));
  expect(r.content[0].text).toBe("stop hello answered for alice@test");
  expect(sent.slice(sends)).toMatchObject([{ to: "#runner/alice@test", body: "stop hello" }]);
});

test("a plain change cannot carry a destructive sibling's mark, and a state change cannot carry the other state", async () => {
  for (const [tool, args] of [["record_save", { name: "q@test", status: "inactive" }], ["record_save", { name: "q@test", owner: "bob" }], ["user_reactivate", { name: "bob", status: "inactive" }], ["record_transfer", { name: "q@test", confirm: "q@test" }]] as const) {
    const from = seen.length;
    const r = await result(await call(tool, args as Record<string, string>, "alice-token"));
    expect(r.isError, `${tool} ${JSON.stringify(args)}`).toBe(true);
    expect(r.content[0].text).toContain("nothing was changed");
    expect(posts(from)).toEqual([]);
  }
  const from = seen.length;
  await result(await call("record_deactivate", { name: "q@test", confirm: "q@test" }, "alice-token"));
  expect(posts(from).map(p => p.body)).toEqual([{ name: "q@test", status: "down" }]);
});

test("record_retire sends status retired only with the name repeated, and record_reactivate brings it back as active", async () => {
  for (const args of [{ name: "q@test" }, { name: "q@test", confirm: "#other@test" }, { name: "q@test", confirm: "q@test", status: "down" }] as Record<string, string>[]) {
    const from = seen.length;
    const r = await result(await call("record_retire", args, "alice-token"));
    expect(r.isError, JSON.stringify(args)).toBe(true);
    expect(posts(from)).toEqual([]);
  }
  const from = seen.length;
  await result(await call("record_retire", { name: "q@test", confirm: "q@test" }, "alice-token"));
  await result(await call("record_reactivate", { name: "q@test" }, "alice-token"));
  expect(posts(from).map(p => p.body)).toEqual([{ name: "q@test", status: "retired" }, { name: "q@test", status: "active" }]);
});

test("no plain change deactivates, transfers or rotates by a field its route's handler would act on", async () => {
  // POST /user acts on status (manage.go user), and only /user/state is destructive:
  // user_save and user_create must not deactivate around the repeated name.
  for (const [tool, args] of [
    ["user_save", { name: "bob", status: "inactive" }], ["user_create", { name: "carol", status: "inactive" }],
    ["user_save", { name: "bob", create: true }], ["user_create", { name: "carol", create: false }],
    ["record_reactivate", { name: "q@test", owner: "bob" }], ["group_save", { name: "g@test", status: "inactive" }],
    ["credential_issue", { name: "#helper@test", rotate: true }], ["credential_issue", { name: "#helper@test", rotate: "yes" }],
    ["user_add-key", { name: "bob", key: "ssh-ed25519 AAAA", replace: true }],
  ] as const) {
    const from = seen.length;
    const r = await result(await call(tool, args as unknown as Record<string, string>, "alice-token"));
    expect(r.isError, `${tool} ${JSON.stringify(args)}`).toBe(true);
    expect(r.content[0].text).toContain("nothing was changed");
    expect(posts(from)).toEqual([]);
  }
  // A plain save still saves, and a create is a create.
  let from = seen.length;
  await result(await call("user_save", { name: "bob", email: "b@example.com" }, "alice-token"));
  await result(await call("user_create", { name: "carol" }, "alice-token"));
  expect(posts(from, "/user").map(p => p.body)).toEqual([{ name: "bob", email: "b@example.com" }, { name: "carol", create: true }]);
  // A rotation is its own destructive tool: the name again, then rotate:true.
  for (const confirm of [undefined, "#other@test"]) {
    from = seen.length;
    const r = await result(await call("credential_rotate", { name: "#helper@test", ...(confirm ? { confirm } : {}) }, "alice-token"));
    expect(r.isError).toBe(true);
    expect(posts(from)).toEqual([]);
  }
  from = seen.length;
  const rotated = await result(await call("credential_rotate", { name: "#helper@test", confirm: "#helper@test" }, "alice-token"));
  expect(rotated.isError, rotated.content[0].text).toBeUndefined();
  expect(JSON.parse(rotated.content[0].text)).toEqual({ name: "#helper@test", token: "issued-fixture-token" });
  expect(posts(from, "/token").map(p => p.body)).toEqual([{ name: "#helper@test", rotate: true }]);
  // A key over the one a user has is a replacement: its own destructive
  // tool, the name again, then replace:true; adding never replaces.
  for (const confirm of [undefined, "carol"]) {
    from = seen.length;
    const r = await result(await call("user_replace-key", { name: "bob", key: "ssh-ed25519 AAAA", ...(confirm ? { confirm } : {}) }, "alice-token"));
    expect(r.isError).toBe(true);
    expect(posts(from)).toEqual([]);
  }
  from = seen.length;
  await result(await call("user_add-key", { name: "bob", key: "ssh-ed25519 AAAA" }, "alice-token"));
  const replaced = await result(await call("user_replace-key", { name: "bob", key: "ssh-ed25519 BBBB", confirm: "bob" }, "alice-token"));
  expect(replaced.isError, replaced.content[0].text).toBeUndefined();
  expect(posts(from, "/user/key").map(p => p.body)).toEqual([{ name: "bob", key: "ssh-ed25519 AAAA" }, { name: "bob", key: "ssh-ed25519 BBBB", replace: true }]);
});

test("a token is issued into the answer, and a Secret goes in but never comes back", async () => {
  const issued = await result(await call("credential_issue", { name: "#helper@test" }, "alice-token"));
  expect(issued.isError).toBeUndefined();
  expect(JSON.parse(issued.content[0].text)).toEqual({ name: "#helper@test", token: "issued-fixture-token" });
  const value = "fixture-secret-value-7f3a";
  const from = seen.length;
  const set = await result(await call("record_secret", { name: "#helper@test", secret: value }, "alice-token"));
  expect(set.isError).toBeUndefined();
  expect(posts(from, "/secret").map(p => p.body)).toEqual([{ name: "#helper@test", secret: value }]);
  expect(JSON.stringify(set)).not.toContain(value);
});

test("the host's files and an agent's logs are never a tool", async () => {
  const names = ((await result(await rpc("tools/list", {}, { token: "alice-token" }))).tools as { name: string }[]).map(t => t.name);
  for (const name of ["runner_read", "runner_write", "agent_logs"]) expect(names).not.toContain(name);
});

test("each change both faces offer reaches the same operation with the same body, or both refuse it", async () => {
  // The Web Face's own perform and verbCall. Named through a variable so this
  // package's typecheck, which has no JSX, does not follow it into the face's pages.
  const face = "../web/capabilities.ts";
  const { perform, verbCall, DANGER_FIELD } = await import(face) as typeof import("../web/capability-list.ts") & {
    perform: (ctx: unknown, id: string, o: { body?: unknown }) => Promise<unknown>;
    verbCall: (ctx: unknown, id: string, args: string) => string;
    DANGER_FIELD: string;
  };
  const both = capabilities.filter(c => aiOffered(c) && c.faces === undefined && !(c.route?.startsWith("GET ")) && c.id !== "runner.status");
  expect(both.length).toBeGreaterThan(20);
  for (const c of both) {
    const required = Object.fromEntries(Object.entries(c.marks ?? {}).filter(([, v]) => v === null).map(([k]) => [k, "someone"]));
    // A body of its own fields, which both faces send.
    const own = { [c.allow?.includes("name") ? "name" : c.allow?.[0] ?? "name"]: "hello", ...required };
    const bodies: [Record<string, unknown>, boolean][] = [[own, true], [{ ...own, unclassified_field: "x" }, false]];
    // Every field a sibling on its route may send or marks, which this one must refuse in both faces.
    for (const sib of capabilities.filter(x => x.route && x.route === c.route && x.id !== c.id)) {
      for (const k of [...(sib.allow ?? []), ...Object.keys(sib.marks ?? {})]) {
        if (!c.allow?.includes(k) && !(c.marks && k in c.marks)) bodies.push([{ ...own, [k]: sib.marks?.[k] ?? "inactive" }, false]);
      }
    }
    for (const [body, admits] of c.route ? bodies : [[{}, true] as [Record<string, unknown>, boolean]]) {
      const web: string[] = [];
      const ctx = { f: (k: string) => (k === DANGER_FIELD && c.destructive ? "1" : ""), bus: async (m: string, p: string, o: { body?: unknown }) => { web.push(`${m} ${p} ${JSON.stringify(o.body)}`); return {}; } } as any;
      let webSent: string | undefined;
      try {
        if (c.route) { await perform(ctx, c.id, { body }); webSent = web[0]; }
        else webSent = verbCall(ctx, c.id, "hello");
      } catch { webSent = undefined; }
      const from = seen.length, sends = sent.length;
      const args = c.route ? { ...body, ...(c.destructive ? { confirm: "hello" } : {}) } : { runner: "#runner/alice@test", args: "hello", ...(c.destructive ? { confirm: "hello" } : {}) };
      const r = await result(await call(toolName(c.id), args as Record<string, string>, "alice-token"));
      const mcpSent = c.route
        ? posts(from).map(p => `${p.method} ${p.path} ${JSON.stringify(p.body)}`)[0]
        : sent.slice(sends).map(s => s.body)[0];
      expect(mcpSent ?? "refused", `${c.id} ${JSON.stringify(body)}: ${r.content[0].text}`).toBe(webSent ?? "refused");
      expect(webSent !== undefined, `${c.id} ${JSON.stringify(body)} sent: ${webSent}`).toBe(admits);
    }
  }
});

// The Mac's admin MCP job (MACP1 slice 3) reaches the daemon on the shared
// socket and holds no token of its own: a probe with none is refused before
// the daemon is asked anything, and a caller reaches it as that caller alone,
// even when the face's own environment carries a token.
test("on a shared socket, a tokenless probe is 401 and a caller gets only their own authority", async () => {
  const base = resolve(import.meta.dir, "../../tmp");
  mkdirSync(base, { recursive: true });
  const dir = mkdtempSync(join(base, "admin-mcp-unix-"));
  const path = join(dir, "bus.sock");
  const asked: (string | null)[] = [];
  const daemon = Bun.serve({
    unix: path,
    fetch(req) {
      const token = req.headers.get("x-agent-bus-token");
      asked.push(token);
      const who = token ? PEOPLE[token] : undefined;
      if (!who) return Response.json({ error: "no token" }, { status: 401 });
      return Response.json({ you: who });
    },
  });
  const own = process.env.AGENT_BUS_TOKEN;
  process.env.AGENT_BUS_TOKEN = "face-token";
  try {
    const mac = makeAdminHandler(new Daemon(path), bound);
    const ask = (token?: string) => mac(new Request(ORIGIN + PATH, {
      method: "POST",
      headers: { "content-type": "application/json", accept: "application/json, text/event-stream", host: `${bound.hostname}:${bound.port}`, ...(token ? { authorization: `Bearer ${token}` } : {}) },
      body: JSON.stringify({ jsonrpc: "2.0", id: 1, method: "tools/list", params: {} }),
    }));
    const probe = await ask();
    expect(probe.status).toBe(401);
    expect(probe.headers.get("www-authenticate")).toBe("Bearer");
    expect(asked).toEqual([]);
    expect((await ask("alice-token")).status).toBe(200);
    expect(asked).toEqual(["alice-token"]);
    expect((await ask("wrong-token")).status).toBe(401);
    expect(asked).toEqual(["alice-token", "wrong-token"]);
  } finally {
    if (own === undefined) delete process.env.AGENT_BUS_TOKEN; else process.env.AGENT_BUS_TOKEN = own;
    daemon.stop(true);
    rmSync(dir, { recursive: true, force: true });
  }
});
