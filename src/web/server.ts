// agent-bus web face: a stateless renderer over the daemon's shared socket.
// Every page is built from daemon answers fetched for that request with the
// visitor's own session; the face holds no credential, session map or cache.
import { isLoopbackBind, load, type Config } from "./config.ts";
import { accountSocketRefusal, Daemon } from "./daemon.ts";
import { InvalidTag } from "../mcp/tags.ts";
import { loopbackDirect } from "../agents/shared/loopback.ts";
import { canonicalInput } from "./canonical.ts";
import { Ctx, LocalProblem, SignInRequired } from "./ctx.ts";
import { VERSION, versionOutput } from "./version.ts";
import { buildLocal } from "./assets.ts";
import { setAssets } from "./ui/frame.tsx";
import { secure, text, html } from "./http.ts";
import { sameOrigin } from "./http.ts";
import { match } from "./router.ts";
import { problemPage } from "./problem.tsx";
import { notFoundPage, methodPage } from "./pages/errors.tsx";
import "./pages/index.ts";
import * as proctitle from "./proctitle.ts";
import { dualFront } from "./listen.ts";
import { rmSync } from "node:fs";

const BODY_LIMIT = 1 << 20;

// Requests received, refusals and failures included: the ps line's Calls.
export let calls = 0;

export function makeHandler(cfg: Config) {
  const daemon = new Daemon(cfg.daemon);
  // Only the listener decides. The TLS front redirects HTTP before dispatch,
  // and proxy headers cannot turn a plaintext bind into a secure transport.
  const askAITransport = !!cfg.tls || isLoopbackBind(cfg.listen.hostname);
  const local = buildLocal();
  setAssets(local);
  const statics = new Map([local.css, local.js, local.hero, local.placeholder, local.favicon, local.lucide, local.uplot, ...local.fonts].map(a => [a.path, a]));

  return async function handle(req: Request): Promise<Response> {
    calls++;
    const url = new URL(req.url);
    const head = req.method === "HEAD";
    let res: Response;
    try {
      res = await dispatch(req, url);
    } catch (e) {
      console.error("web: unhandled", e);
      res = text("internal error", 500);
    }
    const immutable = res.headers.get("X-Immutable") === "1";
    res.headers.delete("X-Immutable");
    secure(res, immutable);
    return head ? new Response(null, { status: res.status, headers: res.headers }) : res;
  };

  async function dispatch(req: Request, url: URL): Promise<Response> {
    const path = url.pathname;
    if (req.method === "GET" || req.method === "HEAD") {
      if (path === "/healthz") return new Response(null, { status: 200 });
      if (path === "/favicon.ico") return text("404 page not found", 404);
      const a = statics.get(path);
      if (a) {
        const r = new Response(a.body as BodyInit, { headers: { "Content-Type": a.type } });
        if (a.path !== "/favicon.svg") r.headers.set("X-Immutable", "1");
        return r;
      }
    }
    const ctx = new Ctx(req, daemon, !!cfg.tls, askAITransport);
    // Liveness and assets answer GET only; any other method is the framed 405.
    if (path === "/healthz" || path === "/favicon.ico" || statics.has(path)) return methodPage(ctx);
    if (req.method === "POST") {
      // Every POST, sign-in and sign-out included, must come from a page of this face.
      if (!sameOrigin(req, !!cfg.tls)) return text("403 same-origin form required", 403);
      const len = Number(req.headers.get("content-length") ?? 0);
      if (len > BODY_LIMIT) return text("413 request body too large", 413);
      const buf = await req.arrayBuffer();
      if (buf.byteLength > BODY_LIMIT) return text("413 request body too large", 413);
      ctx.form = new URLSearchParams(new TextDecoder().decode(buf));
    }
    if (path === "/_styleguide" && !cfg.dev) return notFoundPage(ctx);
    const m = match(req.method, path);
    try {
      if (!m.known) return await notFoundPage(ctx);
      if (!m.route) return await methodPage(ctx);
      try { canonicalInput(url.searchParams, ctx.form); } catch (error) { throw new LocalProblem(400, (error as Error).message); }
      if (m.route.auth && !ctx.signedIn) throw new SignInRequired("sign in to open this page");
      return await m.route.handler(ctx);
    } catch (e) {
      return problemPage(ctx, e instanceof InvalidTag ? new LocalProblem(400, e.message) : e);
    }
  }
}

// Run directly from source, or by the release binary (ts-main.ts), which
// imports this module and so is never import.meta.main here.
export function webArguments(args: string[]): "version" | "start" {
  if (args.length === 1 && args[0] === "--version") return "version";
  if (args.length) throw new Error(`Unknown web option: ${args[0]}; use environment configuration`);
  return "start";
}

export async function main(): Promise<void> {
  if (webArguments(process.argv.slice(2)) === "version") {
    console.log(versionOutput());
    process.exit(0);
  }
  loopbackDirect();
  const cfg = load();
  const refusal = await accountSocketRefusal(new Daemon(cfg.daemon));
  if (refusal) {
    console.error(`agent-bus-web: ${refusal}`);
    process.exit(2);
  }
  const handler = makeHandler(cfg);
  const common = {
    fetch: handler,
    maxRequestBodySize: 2 << 20,
    idleTimeout: 150, // longer than the daemon client's own 120 s wait
    ...(cfg.tls ? { tls: { cert: cfg.tls.cert, key: cfg.tls.key } } : {}),
  };
  let where: string;
  if (cfg.tls) {
    // TLS and plain HTTP on the one port, only when TLS is on: the app's
    // server listens behind the front on a unix socket (docs/08-processes.md#the-web-face).
    const inner = cfg.inner!;
    rmSync(inner, { force: true });
    // idleTimeout is honoured on a unix socket too; Bun's types omit it there.
    Bun.serve({ ...common, unix: inner } as any);
    const front = await dualFront({ hostname: cfg.listen.hostname, port: cfg.listen.port, inner });
    const a = front.address() as { address: string; port: number };
    where = `https://${a.address}:${a.port}/ (plain HTTP there is redirected)`;
  } else {
    const server = Bun.serve({ ...common, hostname: cfg.listen.hostname, port: cfg.listen.port });
    where = `${cfg.tls ? "https" : "http"}://${server.hostname}:${server.port}/`;
  }
  proctitle.start("agent-bus-web", VERSION, () => calls);
  console.log(`agent-bus-web ${VERSION} listening on ${where} (daemon ${cfg.daemon})`);
}

if (import.meta.main) await main();
