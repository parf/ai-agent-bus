// The admin MCP (Plans/R1.1/admin-mcp.md): a person's AI client administers
// the bus over MCP's Streamable HTTP transport, with that person's bus token
// and exactly their rights. Its tools come from the capability list; this file
// adds no admin action of its own. A destructive change needs its target's
// name repeated; a change carries its capability's marks (withMarks), as the
// Web Face's forms do.
//
// Authority: every request carries the caller's token in its Authorization
// header. The token is checked with the daemon before any MCP message is read,
// lives only in that request's closure, rides on each daemon call it makes,
// and is never stored or logged. The server is stateless: each request gets a
// fresh MCP server and transport, so no session outlives its request and none
// can be taken over by another token.
import { Server } from "@modelcontextprotocol/sdk/server/index.js";
import { WebStandardStreamableHTTPServerTransport } from "@modelcontextprotocol/sdk/server/webStandardStreamableHttp.js";
import { CallToolRequestSchema, ListToolsRequestSchema } from "@modelcontextprotocol/sdk/types.js";
import { aiOffered, capabilities, MarkRefused, withMarks, type Capability } from "../web/capability-list.ts";
import { callAgent, isRunner } from "../web/agent-call.ts";
import { Daemon, Refusal, type CallOptions } from "../web/daemon.ts";
import { tlsDir } from "../web/config.ts";
import { X509Certificate } from "node:crypto";
import { isIP } from "node:net";
import { addAdminPrompts } from "./admin-skills.ts";
import { loopbackDirect } from "../agents/shared/loopback.ts";
import { version } from "./version.ts";
import { runningFromUserInstall, userStateSocketDir } from "./bus.ts";
import { statSync } from "node:fs";
import { join } from "node:path";

export const PATH = "/mcp";
/** The daemon's own JSON request limit (protocol.MaxJSONRequestBytes): no
 *  admin call needs a larger body than the daemon will take. */
export const MAX_BODY = 1 << 20;
/** The longest a tool waits on the daemon or a runner. */
const DAEMON_WAIT_MS = 30_000;
const RUNNER_WAIT_MS = 10_000;
/** Seconds a quiet connection is kept: longer than a tool's longest wait, so a
 *  slow answer is not cut off. */
export const IDLE_SECONDS = 40;
/** How long a request's body may take to arrive once its headers have: a
 *  caller that stops sending mid-body is answered 408, not waited on. */
export const BODY_MS = 10_000;

type Bus = <T = any>(method: string, path: string, o?: Omit<CallOptions, "cred">) => Promise<T>;

/** A tool: one capability offered to an AI, a read or a change. */
export type Tool = { name: string; capability: Capability; description: string; change: boolean };

export const toolName = (id: string) => id.replace(/\./g, "_");

const reads = (c: Capability) => c.route?.startsWith("GET ") || c.id === "runner.status";

/** The read tools: every capability an AI may be offered that reads. */
export function readTools(list: readonly Capability[] = capabilities): Tool[] {
  return list.filter(c => aiOffered(c) && reads(c)).map(c => ({
    name: toolName(c.id),
    capability: c,
    change: false,
    description: c.route
      ? `The daemon's ${c.route}, as the caller. Arguments are that route's query parameters, by name (docs/09-daemon-api.md#every-route-and-its-class). Answers the daemon's JSON.`
      : `A runner's ${c.verb}, as the caller. Argument: runner, the runner's bus name. Answers the runner's reply.`,
  }));
}

/** A destructive change names its target twice: confirm repeats it. */
const CONFIRM = "confirm";

/** The change tools: every other capability an AI may be offered. */
export function changeTools(list: readonly Capability[] = capabilities): Tool[] {
  return list.filter(c => aiOffered(c) && !reads(c)).map(c => {
    const required = Object.entries(c.marks ?? {}).filter(([, v]) => v === null).map(([k]) => k);
    const fields = c.allow?.length ? ` Takes only ${[...c.allow, ...required].join(", ")}${required.length ? `; ${required.join(", ")} required` : ""}; any other field is refused${c.allow.some(f => f.includes(".")) ? "; a dotted name is a field inside an object, such as {\"add\":{\"allow\":[…]}}" : ""}.` : "";
    const recheck = c.destructive ? ` Destructive: ${CONFIRM} must repeat the target's name exactly (${c.route ? "the body's name" : "the first word of args"}), or nothing changes.` : "";
    return {
      name: toolName(c.id),
      capability: c,
      change: true,
      description: (c.route
        ? `The daemon's ${c.route}, as the caller. Arguments are that route's JSON body, by name (docs/09-daemon-api.md#every-route-and-its-class). Answers the daemon's JSON.`
        : `A runner's ${c.verb}, as the caller. Arguments: runner, the runner's bus name, and args, the words after ${c.verb}. Answers the runner's reply.`) + fields + recheck,
    };
  });
}

/** Every tool the admin MCP offers. */
export const adminTools = (list: readonly Capability[] = capabilities) => [...readTools(list), ...changeTools(list)];

/** Any string properties, no fields of its own: a route's existing query
 *  parameters, or a runner verb's runner and args, pass through as they are. */
const stringArgs = { type: "object" as const, additionalProperties: { type: "string" } };
type Schema = { type?: string; items?: Schema; properties?: Record<string, Schema>; required?: string[]; description?: string };
const strings: Schema = { type: "array", items: { type: "string" } };
/** A body field's JSON type, by name; any other field is a string. A client
 *  reads these to send a list or an object as itself, never as a string of
 *  JSON, which the daemon refuses. */
export const FIELD_TYPES: Record<string, Schema> = {
  tags: strings, allow: strings, maintainers: strings, subs: strings, roles: strings, members: strings,
  bound: { type: "integer" },
  profile_details_set: { type: "boolean" },
  // resource.template: whether the resource URI is a template (protocol.ResourceCard).
  template: { type: "boolean" },
  config: { description: "the configuration, any JSON value, sent as itself" },
};
const fieldSchema = (f: string): Schema => FIELD_TYPES[f] ?? { type: "string" };

/** A change route's arguments: its JSON body's fields, a dotted name nested as
 *  a field of its object, the marks the caller names, and confirm when destructive. */
export function bodySchemaOf(c: Capability): Schema {
  const properties: Record<string, Schema> = {};
  for (const f of c.allow ?? []) {
    const [head, field] = f.split(".") as [string, string?];
    if (field === undefined) { properties[head] = fieldSchema(head); continue; }
    const parent = properties[head] ??= { type: "object", properties: {} };
    parent.properties![field] = fieldSchema(field);
  }
  const required = Object.entries(c.marks ?? {}).filter(([, v]) => v === null).map(([k]) => k);
  for (const k of required) properties[k] = fieldSchema(k);
  if (c.destructive) properties[CONFIRM] = { type: "string", description: "the target's name again" };
  return { type: "object", properties, ...(required.length || c.destructive ? { required: [...required, ...(c.destructive ? [CONFIRM] : [])] } : {}) };
}
export const inputSchemaOf = (t: Tool): Schema => t.change && t.capability.route ? bodySchemaOf(t.capability) : stringArgs;

async function runChange(bus: Bus, tool: Tool, args: Record<string, unknown>) {
  const c = tool.capability;
  const { [CONFIRM]: confirm, ...rest } = args ?? {};
  try {
    if (c.route) {
      if (c.destructive && (typeof confirm !== "string" || !confirm || confirm !== rest.name)) return failure(`${tool.name} is destructive: repeat the target's name in ${CONFIRM}; nothing was changed`);
      const [method, path] = c.route.split(" ");
      const answered = await bus(method!, path!, { body: withMarks(c, rest), timeoutMs: DAEMON_WAIT_MS });
      return answer(answered === undefined ? "done" : JSON.stringify(answered, null, 2));
    }
    const { runner: named, args: words = "" } = rest;
    if (typeof named !== "string" || typeof words !== "string") return failure("arguments runner and args must be strings");
    if (c.destructive && (typeof confirm !== "string" || !confirm || confirm !== words.trim().split(/\s+/)[0])) return failure(`${tool.name} is destructive: repeat the target's name in ${CONFIRM}; nothing was changed`);
    // A verb goes as a body, so only to a runner: to any other agent it is work.
    const runner = await runnerNamed(bus, named);
    if (typeof runner !== "string") return runner;
    const r = await callAgent(bus, runner, words.trim() ? `${c.verb} ${words.trim()}` : c.verb!, DAEMON_WAIT_MS);
    if (r.kind === "answer") return answer(r.body);
    if (r.kind === "done") return answer("done");
    return failure(r.kind === "lost" ? r.why : `${runner} did not answer in ${DAEMON_WAIT_MS / 1000} s; it may still be working: ask runner_status`);
  } catch (e) {
    if (e instanceof MarkRefused) return failure(`${e.message}; nothing was changed`);
    return failure(e instanceof Refusal ? `the daemon refused: ${e.status} ${e.detail}` : "the daemon did not answer");
  }
}

async function runTool(bus: Bus, tool: Tool, args: Record<string, unknown>) {
  if (tool.change) return runChange(bus, tool, args);
  const strings: Record<string, string> = {};
  for (const [k, v] of Object.entries(args ?? {})) {
    if (typeof v !== "string") return failure(`argument ${k} must be a string`);
    strings[k] = v;
  }
  try {
    if (tool.capability.route) {
      const path = tool.capability.route.split(" ")[1]!;
      return answer(JSON.stringify(await bus("GET", path, { query: strings, timeoutMs: DAEMON_WAIT_MS }), null, 2));
    }
    const runner = await runnerNamed(bus, strings.runner);
    if (typeof runner !== "string") return runner;
    // A state read is the status ask, never a body: a body is work to an agent.
    const r = await callAgent(bus, runner, "", RUNNER_WAIT_MS, "status");
    if (r.kind === "answer") return answer(r.body);
    return failure(r.kind === "lost" ? r.why : r.kind === "timeout" ? `${runner} did not answer in ${RUNNER_WAIT_MS / 1000} s` : `${runner} answered with no reply`);
  } catch (e) {
    return failure(e instanceof Refusal ? `the daemon refused: ${e.status} ${e.detail}` : "the daemon did not answer");
  }
}

/** The runner a tool names, looked up as the caller: an error result unless
 *  it is a runner the caller can see. Nothing is sent to any other agent. */
async function runnerNamed(bus: Bus, name: string | undefined) {
  if (!name) return failure("argument runner is required: the runner's bus name");
  const rec = await bus<{ name: string; kind: string }>("GET", "/lookup", { query: { name }, timeoutMs: DAEMON_WAIT_MS });
  if (!rec || !isRunner(rec)) return failure(`${name} is not a runner; nothing was sent`);
  return rec.name;
}

const answer = (text: string) => ({ content: [{ type: "text" as const, text }] });
const failure = (text: string) => ({ content: [{ type: "text" as const, text }], isError: true });

function mcpServer(bus: Bus, tools: Tool[]): Server {
  const server = new Server({ name: "agent-bus-admin", version }, { capabilities: { tools: {}, prompts: {} } });
  addAdminPrompts(server);
  server.setRequestHandler(ListToolsRequestSchema, async () => ({
    tools: tools.map(t => ({ name: t.name, description: t.description, inputSchema: inputSchemaOf(t) })),
  }));
  server.setRequestHandler(CallToolRequestSchema, async req => {
    const tool = tools.find(t => t.name === req.params.name);
    if (!tool) return failure(`no tool ${req.params.name}`);
    return runTool(bus, tool, (req.params.arguments ?? {}) as Record<string, unknown>);
  });
  return server;
}

const refuse = (status: number, text: string, headers: Record<string, string> = {}) =>
  new Response(text + "\n", { status, headers: { "Content-Type": "text/plain; charset=utf-8", ...headers } });

const LOOPBACK_HOST = /^(localhost|127(?:\.\d{1,3}){3}|\[::1\])$/i;

/** Whether a host name is a loopback address. */
export function loopback(hostname: string): boolean {
  return LOOPBACK_HOST.test(hostname) || hostname === "::1";
}

/** Where the server answers: its bound address and port, and with TLS its
 *  certificate, whose names are then its only names. */
export type Bound = { hostname: string; port: number; cert?: X509Certificate };

/** The MCP transport's rule against DNS rebinding: an Origin, when sent, is a
 *  loopback page, and the Host is on the port the server listens on (the
 *  scheme's own when it names none). Without TLS the Host is the bound address
 *  or a loopback name; with TLS it is a name or address the certificate
 *  covers, and nothing else: a client checking the certificate could reach it
 *  by no other. */
function sameHost(req: Request, bound: Bound, port: number): boolean {
  const origin = req.headers.get("origin");
  if (origin !== null) {
    let u: URL;
    try { u = new URL(origin); } catch { return false; }
    if (!loopback(u.hostname)) return false;
  }
  const host = req.headers.get("host") ?? "";
  const m = /^(\[[^\]]+\]|[^:]+)(?::(\d+))?$/.exec(host);
  if (!m || Number(m[2] ?? (bound.cert ? 443 : 80)) !== port) return false;
  const name = m[1]!.toLowerCase();
  if (bound.cert) {
    const address = name.replace(/^\[|\]$/g, "");
    return isIP(address) ? bound.cert.checkIP(address) !== undefined : bound.cert.checkHost(name) !== undefined;
  }
  const own = bound.hostname.includes(":") ? `[${bound.hostname}]` : bound.hostname;
  return name === own.toLowerCase() || loopback(name);
}

/** The credential a request carries: the bearer token, and nothing else. */
function bearer(req: Request): string | undefined {
  const m = /^Bearer\s+(\S+)\s*$/i.exec(req.headers.get("authorization") ?? "");
  return m?.[1];
}

class BodyLate extends Error {}
class BodyLarge extends Error {}

/** The body as JSON, read whole within ms; the listener has already refused
 *  one over MAX_BODY. */
async function readBody(req: Request, ms: number): Promise<unknown> {
  let timer: ReturnType<typeof setTimeout> | undefined;
  const late = new Promise<never>((_, reject) => { timer = setTimeout(() => reject(new BodyLate()), ms); });
  try {
    const text = await Promise.race([req.text(), late]);
    if (Buffer.byteLength(text) > MAX_BODY) throw new BodyLarge();
    return JSON.parse(text);
  } finally { clearTimeout(timer); }
}

/** The admin MCP's request handler, for one daemon and the address it is bound to. */
export function makeAdminHandler(daemon: Daemon, bound: Bound, tools: Tool[] = adminTools(), bodyMs = BODY_MS) {
  // The listener's own port where it has one: a bind to port 0 learns it there.
  return async (req: Request, listener?: { port?: number }): Promise<Response> => {
    const url = new URL(req.url);
    if (url.pathname !== PATH) return refuse(404, `the admin MCP answers at ${PATH}`);
    if (!sameHost(req, bound, listener?.port || bound.port)) return refuse(403, "the request's Origin or Host is not this server's own");
    // A credential in a URL ends up in logs and histories: none is read there.
    if (url.search) return refuse(400, "the admin MCP takes no query string; send the token in the Authorization header");
    if (req.method !== "POST") return refuse(405, "the admin MCP is stateless: POST each request", { Allow: "POST" });
    const token = bearer(req);
    if (!token) return refuse(401, "send the caller's bus token as Authorization: Bearer <token>", { "WWW-Authenticate": "Bearer" });
    const bus: Bus = (method, path, o = {}) => daemon.call(method, path, { ...o, cred: token });
    try {
      // Every token the daemon does not accept, absent, wrong or revoked,
      // is refused here, before any MCP message is read. The daemon address
      // demands a token (daemonAddress, demandsToken), so the caller the
      // answer names is the token's own.
      const st = await bus<{ you?: unknown }>("GET", "/status", { timeoutMs: 5000 });
      if (typeof st?.you !== "string" || !st.you) return refuse(502, "the daemon's status names no caller");
    } catch (e) {
      if (e instanceof Refusal && e.status === 401) return refuse(401, "the daemon does not accept that token", { "WWW-Authenticate": "Bearer" });
      return refuse(502, "the daemon did not answer");
    }
    let parsedBody: unknown;
    try {
      parsedBody = await readBody(req, bodyMs);
    } catch (e) {
      if (e instanceof BodyLate) return refuse(408, "the request body did not arrive in time", { Connection: "close" });
      if (e instanceof BodyLarge) return refuse(413, `the request body is over ${MAX_BODY} bytes`);
      return refuse(400, "the request body is not JSON");
    }
    const transport = new WebStandardStreamableHTTPServerTransport({ sessionIdGenerator: undefined, enableJsonResponse: true });
    const server = mcpServer(bus, tools);
    await server.connect(transport);
    try {
      return await transport.handleRequest(req, { parsedBody });
    } finally {
      void server.close();
    }
  };
}

/** The shared socket of an installed daemon, which takes each request's own
 *  token: Linux's, or the Mac's under its fixed install (docs/platforms/macos.md). */
export const sharedSocket = (platform: NodeJS.Platform = process.platform) =>
  platform === "darwin" ? "/usr/local/var/run/agent-bus/bus.sock" : "/run/agent-bus/bus.sock";
export const SHARED_SOCKET = sharedSocket();

/** The shared sockets in discovery order: a Mac user install's bus.sock beside
 *  the installed one (src/mcp/bus.ts socketDirs). The first listening one is
 *  the default; with none listening, the installed one. */
export function sharedSockets(platform: NodeJS.Platform = process.platform, env: NodeJS.ProcessEnv = process.env): string[] {
  const shared = sharedSocket(platform);
  const user = userStateSocketDir(env, platform);
  if (!user) return [shared];
  return runningFromUserInstall(env) ? [join(user, "bus.sock"), shared] : [shared, join(user, "bus.sock")];
}
const listening = (path: string) => { try { return statSync(path).isSocket(); } catch { return false; } };

/** The daemon address: the shared socket, or a daemon listener where a
 *  request is its token's caller: over https://, or plain http:// only on
 *  loopback, since the caller's token rides in every request. An account's
 *  own socket answers as its account whatever token is sent
 *  (docs/02-access.md#local-socket), so it would lend that account's rights to
 *  any token: it is never used. */
export function daemonAddress(addr: string | undefined, platform: NodeJS.Platform = process.platform): string {
  const sockets = sharedSockets(platform);
  const shared = sockets.find(listening) ?? sharedSocket(platform);
  const a = addr || shared;
  if (sockets.includes(a) || a.startsWith("https://")) return a;
  if (a.startsWith("http://")) {
    let host: string;
    try { host = new URL(a).hostname; } catch { host = ""; }
    if (loopback(host)) return a;
    throw new Error(`AGENT_BUS_ADDR=${a}: plain http:// would carry each caller's token in the clear off loopback; use https:// there`);
  }
  throw new Error(`AGENT_BUS_ADDR=${a}: the admin MCP needs ${sockets.join(" or ")}, an https:// daemon listener, or http:// on loopback, where every request carries its own token; an account socket answers as its account`);
}

/** Whether the daemon refuses a request with no token, as a token-taking
 *  listener does; one that answers it speaks for a socket's account. */
export async function demandsToken(daemon: Daemon): Promise<boolean> {
  try { await daemon.call("GET", "/status", { timeoutMs: 5000 }); return false; }
  catch (e) { if (e instanceof Refusal && e.status === 401) return true; throw e; }
}

/** Where to listen and which daemon to use. Off loopback the caller's token
 *  crosses the network, so the server answers there only over TLS, from a
 *  directory as setup writes it (cert.pem, chain.pem, key.pem). */
export function adminConfig(env: NodeJS.ProcessEnv = process.env) {
  const addr = env.AGENT_BUS_ADMIN_MCP_ADDR || "127.0.0.1:6782";
  const m = /^(\[[^\]]+\]|[^:]+):(\d{1,5})$/.exec(addr);
  if (!m) throw new Error(`AGENT_BUS_ADMIN_MCP_ADDR=${addr}: give host:port`);
  const hostname = m[1]!.replace(/^\[|\]$/g, "");
  const dir = env.AGENT_BUS_ADMIN_MCP_TLS_DIR;
  const tls = dir ? tlsDir(dir) : undefined;
  if (!loopback(hostname) && !tls) throw new Error(`AGENT_BUS_ADMIN_MCP_ADDR=${addr}: off loopback the admin MCP answers only over TLS; set AGENT_BUS_ADMIN_MCP_TLS_DIR`);
  const daemon = daemonAddress(env.AGENT_BUS_ADDR);
  return { hostname, port: Number(m[2]), daemon, tls, cert: tls ? new X509Certificate(tls.cert) : undefined };
}

/** The listener: a body over the daemon's own limit is refused before it is
 *  read whole, and a connection that goes quiet is closed. With TLS it
 *  answers only over TLS: no plain port, so no token ever arrives in the clear. */
export function serveOptions(bound: Bound & { tls?: { cert: string; key: string } }, daemon: Daemon, idleTimeout = IDLE_SECONDS) {
  const { tls, ...own } = bound;
  return {
    hostname: own.hostname, port: own.port, maxRequestBodySize: MAX_BODY, idleTimeout, fetch: makeAdminHandler(daemon, own),
    ...(tls ? { tls: { cert: tls.cert, key: tls.key } } : {}),
  };
}

export async function main(): Promise<void> {
  loopbackDirect();
  let cfg: ReturnType<typeof adminConfig>;
  try { cfg = adminConfig(); } catch (e) {
    console.error(`agent-bus-admin-mcp: ${(e as Error).message}`);
    process.exit(2);
  }
  const daemon = new Daemon(cfg.daemon);
  let demanded: boolean;
  try { demanded = await demandsToken(daemon); } catch {
    console.error(`agent-bus-admin-mcp: the daemon at ${cfg.daemon} did not answer`);
    process.exit(1);
  }
  if (!demanded) {
    console.error(`agent-bus-admin-mcp: the daemon at ${cfg.daemon} answers without a token, as an account socket does; it would lend that account's rights to every caller`);
    process.exit(2);
  }
  const server = Bun.serve(serveOptions(cfg, daemon));
  console.log(`agent-bus-admin-mcp ${version} listening on ${cfg.tls ? "https" : "http"}://${server.hostname}:${server.port}${PATH} (daemon ${cfg.daemon})`);
}
