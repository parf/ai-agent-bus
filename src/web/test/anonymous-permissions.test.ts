import { afterAll, beforeAll, expect, test } from "bun:test";
import { mkdirSync, mkdtempSync, rmSync } from "node:fs";
import { join } from "node:path";
import { fileURLToPath } from "node:url";
import { buildLocal } from "../assets.ts";
import { match, paths } from "../router.ts";
import { makeHandler } from "../server.ts";

const origin = "http://face.test";
const privateGets = [
  // The Agent page, image and status routes can ask an agent. Runner pages can
  // ask for status and read files. The other private reads confirm the same
  // rule for admin views and forms, including those with no side effects.
  "/activity", "/diagnostics", "/agents", "/services", "/queues", "/pubsub", "/resources",
  "/agents/new", "/services/new", "/queues/new", "/pubsub/new", "/resources/new",
  "/agent", "/agent-image", "/agent-status", "/service", "/queue", "/pubsub/channel", "/resource",
  "/agent/edit", "/service/edit", "/queue/edit", "/pubsub/channel/edit", "/resource/edit",
  "/record-deactivate", "/record-retire", "/record-danger", "/users", "/users/new", "/user", "/user/edit",
  "/user-danger", "/user-deactivate", "/credential-remove", "/groups", "/groups/new", "/group",
  "/group/edit", "/locks", "/kv", "/kv/record", "/kv/value", "/crons", "/ats", "/schedule",
  "/account", "/palette.json", "/logs", "/runners", "/runner", "/runner-settings", "/runner-agent-state", "/runner-instance-delete", "/runner-remove",
];
const privatePosts = [
  "/ask-ai", "/agent-subscription", "/record", "/record-confirm", "/user", "/groups", "/release-lock",
  "/kv-set", "/kv-inc", "/kv-delete", "/bigfile-delete", "/schedule-add", "/schedule-edit",
  "/schedule-switch", "/schedule-run", "/schedule-delete", "/runner-reload", "/runner-control",
  "/runner-file", "/runner-instance", "/runner-install", "/runner-remove",
];
const publicRoutes = [
  { method: "GET", path: "/", status: 200, reason: "the sign-in landing page" },
  { method: "GET", path: "/_styleguide", status: 200, reason: "development-only presentation samples" },
  { method: "POST", path: "/signin", status: 401, reason: "credential bootstrap, tested without a login credential" },
  { method: "POST", path: "/signout", status: 303, reason: "idempotent browser-cookie clearing" },
];
const assets = buildLocal();
const publicServerGets = [
  { path: "/healthz", status: 200, reason: "web process liveness" },
  { path: "/favicon.ico", status: 404, reason: "unsupported favicon format" },
  ...[assets.css, assets.js, assets.hero, assets.placeholder, assets.favicon,
    assets.lucide, assets.uplot, ...assets.fonts].map(({ path }) => ({ path, status: 200, reason: "public static asset" })),
];
const protectedRoutes = [
  ...privateGets.map(path => ({ method: "GET", path })),
  ...privatePosts.map(path => ({ method: "POST", path })),
];
const protectedRequests = [
  ...protectedRoutes,
  ...privateGets.map(path => ({ method: "HEAD", path })),
];
const askAIActions = ["open", "status", "prompt", "compact", "reset", "jobs", "watch-job"];

let dir: string;
let stop: () => void;
let handle: ReturnType<typeof makeHandler>;
const publicIdentity = { method: "GET", path: "/identity", authorization: false, cookie: false, token: false };
const daemonCalls: (typeof publicIdentity)[] = [];

beforeAll(() => {
  const scratch = fileURLToPath(new URL("../../../tmp/", import.meta.url));
  mkdirSync(scratch, { recursive: true });
  dir = mkdtempSync(join(scratch, "t77-"));
  const socket = join(dir, "bus.sock");
  const daemon = Bun.serve({
    unix: socket,
    fetch(req) {
      const url = new URL(req.url);
      daemonCalls.push({
        method: req.method,
        path: url.pathname + url.search,
        authorization: req.headers.has("Authorization"),
        cookie: req.headers.has("Cookie"),
        token: req.headers.has("X-Agent-Bus-Token"),
      });
      if (url.pathname === "/identity") return Response.json({ host: "fixture" });
      return Response.json({ error: "no authorized fixture session" }, { status: 401 });
    },
  });
  stop = () => daemon.stop(true);
  handle = makeHandler({ daemon: socket, listen: { hostname: "127.0.0.1", port: 0 }, dev: true });
});

afterAll(() => {
  stop?.();
  if (dir) rmSync(dir, { recursive: true, force: true });
});

function request(method: string, path: string, fields: Record<string, string> = {}) {
  const headers = { host: "face.test", origin, "sec-fetch-site": "same-origin" };
  return handle(new Request(origin + path, {
    method, headers, body: method === "POST" ? new URLSearchParams(fields) : undefined,
  }));
}

function expectOnlyPublicIdentity() {
  // The sign-in and public frames can render node identity. That one exact
  // unauthenticated request is the only daemon traffic permitted here.
  if (daemonCalls.length) expect(daemonCalls).toEqual([publicIdentity]);
}

test("every registered route belongs to the anonymous permission inventory", () => {
  // HEAD shares the GET handler. Health and assets are handled before the router.
  const methods = ["GET", "POST", "PUT", "PATCH", "DELETE", "OPTIONS", "CONNECT", "TRACE"];
  const registered = paths().flatMap(path => methods.filter(method => match(method, path).route)
    .map(method => `${method} ${path}`));
  const classified = [
    ...protectedRoutes.map(({ method, path }) => `${method} ${path}`),
    ...publicRoutes.map(({ method, path }) => `${method} ${path}`),
  ];
  expect(classified.sort()).toEqual(registered.sort());
});

test.each(protectedRequests.map(({ method, path }) => [method, path] as const))(
  "%s %s refuses an anonymous visitor and makes no daemon command", async (method, path) => {
    daemonCalls.length = 0;
    const response = await request(method, path, path === "/ask-ai" ? { action: "open" } : {});
    expect([401, 403], `${method} ${path} returned ${response.status}`).toContain(response.status);
    expectOnlyPublicIdentity();
  },
);

test.each(askAIActions)("Ask AI anonymous %s is refused without a daemon call", async action => {
  daemonCalls.length = 0;
  const response = await request("POST", "/ask-ai", {
    action, job_id: "72300000-0000-4000-8000-000000000001", prompt: "Explain this page",
  });
  expect(response.status).toBe(401);
  expect(await response.json()).toEqual({ state: "failed", message: "Sign in to use Ask AI." });
  expect(daemonCalls).toEqual([]);
});

test.each(publicRoutes.map(({ method, path, reason, status }) => [method, path, reason, status] as const))(
  "%s %s is public for %s", async (method, path, _reason, status) => {
    daemonCalls.length = 0;
    expect((await request(method, path)).status).toBe(status);
    expectOnlyPublicIdentity();
  },
);

test.each(publicServerGets.map(({ path, status, reason }) => [path, status, reason] as const))(
  "GET %s returns %i for %s without contacting the daemon", async (path, status) => {
    daemonCalls.length = 0;
    expect((await request("GET", path)).status).toBe(status);
    expect(daemonCalls).toEqual([]);
  },
);
