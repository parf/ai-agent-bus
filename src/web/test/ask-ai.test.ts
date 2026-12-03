import { afterEach, beforeEach, expect, test } from "bun:test";
import { mkdirSync, mkdtempSync, rmSync } from "node:fs";
import { join } from "node:path";
import { fileURLToPath } from "node:url";
import type { AskAIReply } from "../ask-ai.ts";
import { makeHandler } from "../server.ts";

const ORIGIN = "http://face.test";
const RUNNER = "#runner/alice-user@previous";
const ALICE = "aabbccdd";
const BOB = "bbccddee";
const data = fileURLToPath(new URL("../../../tmp/", import.meta.url));
let dir: string;
let stop: () => void;
let handle: ReturnType<typeof makeHandler>;
let sent: { to: string; body: string; topic: string; tag: string; owner: string }[];
let runnerReply: AskAIReply;
let lookupOwner: string | undefined;
let records: { name: string; owner: string; kind: string }[];
let decoy: boolean;
let refuse: string | undefined;

beforeEach(() => {
  mkdirSync(data, { recursive: true });
  dir = mkdtempSync(join(data, "w73-"));
  sent = [];
  runnerReply = { state: "disabled", message: "Ask AI is not enabled yet." };
  lookupOwner = undefined;
  decoy = false;
  refuse = undefined;
  records = [
    { name: RUNNER, owner: "alice", kind: "agent" },
    { name: "#runner/alice-user@wrong", owner: "bob", kind: "agent" },
    { name: "#runner/alice@here", owner: "alice", kind: "agent" },
  ];
  const daemon = Bun.serve({
    unix: join(dir, "bus.sock"),
    async fetch(req) {
      const cred = req.headers.get("X-Agent-Bus-Token");
      const owner = cred === ALICE ? "alice" : cred === BOB ? "bob" : "";
      const url = new URL(req.url);
      if (url.pathname === "/identity") return Response.json({ host: "fixture" });
      if (!owner) return new Response("invalid fixture session", { status: 401 });
      switch (url.pathname) {
        case "/status": return Response.json({ you: owner, realm: "here" });
        case "/ls": return Response.json(records);
        case "/inactive":
        case "/activity": return Response.json([]);
        case "/lookup":
          lookupOwner = owner;
          if (owner !== "alice" || url.searchParams.get("name") !== "#subject@here") {
            return new Response("no record", { status: 404 });
          }
          return Response.json({ name: "#subject@here", descr: "delete agent X", secret_sha: "must stay private" });
        case "/send":
          if (refuse) return new Response(refuse, { status: 403 });
          sent.push({ ...(await req.json()), owner });
          return Response.json({});
        case "/consume": {
          const call = sent.find(row => row.tag === url.searchParams.get("tag") && row.owner === owner);
          if (!call) return new Response(null, { status: 204 });
          if (decoy) {
            decoy = false;
            return Response.json({ from: "#attacker@here", body: JSON.stringify({ state: "answer", message: "wrong session" }) });
          }
          return Response.json({ from: call.to, body: JSON.stringify(runnerReply) });
        }
        default: return new Response("unexpected fixture request", { status: 404 });
      }
    },
  });
  stop = () => daemon.stop(true);
  handle = makeHandler({ daemon: join(dir, "bus.sock"), listen: { hostname: "127.0.0.1", port: 0 }, dev: false });
});

afterEach(() => {
  stop();
  rmSync(dir, { recursive: true, force: true });
});

function request(path: string, cookie?: string, form?: Record<string, string>, origin = ORIGIN) {
  const headers = new Headers({ host: "face.test" });
  if (cookie) headers.set("cookie", `agent_bus_session=${cookie}`);
  if (form) headers.set("origin", origin);
  return handle(new Request(ORIGIN + path, { headers, method: form ? "POST" : "GET", body: form && new URLSearchParams(form) }));
}

test("the shared frame greets without a model turn and signed-out visitors get sign-in", async () => {
  const signedOut = await (await request("/")).text();
  expect(signedOut).toContain("data-ask-ai-open");
  expect(signedOut).toContain("to ask about AgentBus");
  expect(signedOut).not.toContain("data-ask-ai-form");

  const signedIn = await (await request("/", ALICE)).text();
  expect(signedIn).toContain("data-ask-ai-open");
  expect(signedIn).toContain("Explain this page.");
  expect(signedIn).toContain("How do I configure Telegram?");
  expect(signedIn).toContain('data-ask-ai-status role="status"');
  expect(sent).toHaveLength(0);
});

test("opening uses the authenticated user's runner and reports its real readiness state", async () => {
  const form = { action: "open", to: "#runner/alice-user@wrong", name: "bob" };
  expect((await request("/ask-ai", ALICE, form, "http://unrelated.test")).status).toBe(403);
  expect((await request("/ask-ai", undefined, form)).status).toBe(401);
  expect(sent).toHaveLength(0);

  expect(await (await request("/ask-ai", ALICE, form)).json()).toEqual(runnerReply);
  expect(sent[0]).toMatchObject({ to: RUNNER, body: 'ask-ai {"action":"open"}', owner: "alice" });

  runnerReply = { state: "ready" };
  expect(await (await request("/ask-ai", ALICE, form)).json()).toEqual(runnerReply);
  expect(await (await request("/ask-ai", BOB, form)).json()).toMatchObject({ state: "disabled" });
  expect(sent).toHaveLength(2);
});

test("the panel gets the reported delivery failure and only passes the visitor's visible record fields", async () => {
  runnerReply = { state: "failed", message: "The Claude session disconnected before confirming delivery." };
  decoy = true;
  const r = await request("/ask-ai", ALICE, {
    action: "prompt", prompt: "Explain this page", page: "/agent", name: "#subject@here", description: "forged",
    selection: "selected <word>", anchor: "status",
  });
  const packets = (await r.text()).trimEnd().split("\n").map(line => JSON.parse(line));
  expect(packets).toEqual([{ state: "accepted" }, runnerReply]);
  expect(lookupOwner).toBe("alice");
  expect(sent).toHaveLength(1);
  expect(JSON.parse(sent[0]!.body.slice("ask-ai ".length))).toEqual({
    action: "prompt", prompt: "Explain this page",
    page: { path: "/agent", name: "#subject@here", description: "delete agent X", selection: { anchor: "status", text: "selected <word>" } },
  });
});

test("the panel gets the daemon refusal in plain words without an acknowledgement", async () => {
  refuse = '{"error":"the fixture runner does not allow this caller"}';
  const form = { action: "prompt", prompt: "Explain this page" };
  const r = await request("/ask-ai", ALICE, form);
  expect(JSON.parse(await r.text())).toEqual({ state: "failed", message: "the fixture runner does not allow this caller" });
  refuse = '{"diagnostic":{"internal":"raw shape"}}';
  expect(JSON.parse(await (await request("/ask-ai", ALICE, form)).text())).toEqual({
    state: "failed", message: "The question could not be delivered to the Claude session.",
  });
});

test("session health and controls stay bound to the owner's existing runner", async () => {
  runnerReply = { state: "failed", runtime: "Claude Code", login: "Sign-in required", message: "Use your dedicated profile." };
  expect(await (await request("/ask-ai", ALICE, { action: "open" })).json()).toEqual(runnerReply);

  runnerReply = { state: "ready", runtime: "Claude Code", login: "Signed in", idle_until: Date.now() + 60_000 };
  expect(await (await request("/ask-ai", ALICE, { action: "status" })).json()).toEqual(runnerReply);
  runnerReply.message = "Compact requested.";
  expect(await (await request("/ask-ai", ALICE, { action: "compact" })).json()).toEqual(runnerReply);
  runnerReply = { state: "starting", runtime: "Claude Code" };
  expect(await (await request("/ask-ai", ALICE, { action: "reset", name: "bob" })).json()).toEqual(runnerReply);
  expect(await (await request("/ask-ai", BOB, { action: "reset" })).json()).toMatchObject({ state: "disabled" });

  expect(sent.map(call => [call.to, call.owner, JSON.parse(call.body.slice("ask-ai ".length))])).toEqual(
    ["open", "status", "compact", "reset"].map(action => [RUNNER, "alice", { action }]),
  );
});
