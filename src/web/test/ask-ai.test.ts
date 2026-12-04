import { afterEach, beforeEach, expect, test } from "bun:test";
import { mkdirSync, mkdtempSync, rmSync } from "node:fs";
import { join } from "node:path";
import { fileURLToPath } from "node:url";
import type { AskAIJob, AskAIReply } from "../ask-ai.ts";
import { match, paths } from "../router.ts";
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
let silent: boolean;
type Draft = { id: string; action: string; target: string; value: unknown };
let pendingProposal: Draft | undefined;
let proposeDuringPrompt: Draft | undefined;
let mutations: { owner: string; path: string; body: unknown }[];
let mutationStatus: number;
const proposalID = "A".repeat(26);
const jobID = "72300000-0000-4000-8000-000000000001";
const acceptedJob: AskAIJob = {
  id: jobID, owner: "alice", session: "test-session", started: 1, sequence: 1,
  question: "Explain this page", state: "accepted",
};
let watchFrames: unknown[];
let history: AskAIJob[];
let ended: { owner: string; afterSends: number }[];
let stall: string | undefined;

beforeEach(() => {
  mkdirSync(data, { recursive: true });
  dir = mkdtempSync(join(data, "w73-"));
  sent = [];
  runnerReply = { state: "disabled", message: "Ask AI is not enabled yet." };
  lookupOwner = undefined;
  decoy = false;
  refuse = undefined;
  silent = false;
  pendingProposal = undefined;
  proposeDuringPrompt = undefined;
  mutations = [];
  mutationStatus = 200;
  watchFrames = [];
  history = [];
  ended = [];
  stall = undefined;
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
      if (url.pathname === stall) await new Promise(resolve => setTimeout(resolve, 10_000));
      switch (url.pathname) {
        case "/status": return Response.json({ you: owner, realm: "here" });
        case "/session":
          if (req.method !== "DELETE") return new Response("unexpected fixture request", { status: 404 });
          ended.push({ owner, afterSends: sent.length });
          return Response.json({ ended: true });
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
        case "/manage":
        case "/user/state":
          mutations.push({ owner, path: url.pathname, body: await req.json() });
          return mutationStatus === 200 ? Response.json({}) : Response.json({ error: "group membership is not yours to change" }, { status: mutationStatus });
        case "/consume": {
          const call = sent.find(row => row.tag === url.searchParams.get("tag") && row.owner === owner);
          if (!call || silent) return new Response(null, { status: 204 });
          if (decoy) {
            decoy = false;
            return Response.json({ from: "#attacker@here", body: JSON.stringify({ state: "answer", message: "wrong session" }) });
          }
          const { action, proposal_id: id } = JSON.parse(call.body.slice("ask-ai ".length));
          let answer: unknown = runnerReply;
          if (action === "take-proposal" || action === "dismiss-proposal") {
            if (pendingProposal && pendingProposal.id === id) {
              answer = action === "take-proposal" ? { state: "taken", proposal: pendingProposal } : { state: "dismissed" };
              pendingProposal = undefined;
            } else {
              answer = { state: "failed", message: "This Ask AI proposal is no longer available." };
            }
          } else if (action === "watch-job") {
            answer = watchFrames.shift() ?? { state: "watching" };
          } else if (action === "jobs") {
            answer = { state: "jobs", jobs: history };
          } else if (action === "status" && pendingProposal) {
            answer = { state: "ready", proposal: pendingProposal };
          } else if (action === "prompt" && proposeDuringPrompt) {
            pendingProposal = proposeDuringPrompt;
          }
          return Response.json({ from: call.to, body: JSON.stringify(answer) });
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

test("only signed-in visitors see Ask AI, which greets without a model turn", async () => {
  for (const path of ["/", "/not-a-page"]) {
    for (const cookie of [undefined, "bad-cookie", "deadbeef"]) {
      const signedOut = await (await request(path, cookie)).text();
      expect(signedOut).not.toContain("data-ask-ai-open");
      expect(signedOut).not.toContain('id="ask-ai"');
    }
  }

  const signedIn = await (await request("/", ALICE)).text();
  expect(signedIn).toContain("data-ask-ai-open");
  expect(signedIn).toContain("Explain this page.");
  expect(signedIn).toContain("How do I configure Telegram?");
  expect(signedIn).toContain('data-ask-ai-status role="status"');
  expect(sent).toHaveLength(0);
});

test("the panel is one thread: the help and its terminal line are the first message, and the question box is under it", async () => {
  const page = await (await request("/", ALICE)).text();
  const panel = page.slice(page.indexOf('<dialog id="ask-ai"'), page.indexOf("</dialog>", page.indexOf('<dialog id="ask-ai"')));
  const at = (mark: string) => { const i = panel.indexOf(mark); expect(i, mark).toBeGreaterThan(-1); return i; };
  // The help scrolls with the thread: it sits inside the scrolling area, ahead of the questions.
  expect(at("data-ask-ai-messages")).toBeLessThan(at("data-ask-ai-help-message"));
  expect(at("data-ask-ai-help-message")).toBeLessThan(at("Explain this page."));
  expect(at("Explain this page.")).toBeLessThan(at("data-ask-ai-thread"));
  // The terminal line is part of the help, so it shows in every session state, not only with a ready form.
  expect(at("<code>agent-bus cli</code>")).toBeGreaterThan(at("data-ask-ai-help-message"));
  expect(at("<code>agent-bus cli</code>")).toBeLessThan(at("data-ask-ai-thread"));
  expect(panel.match(/agent-bus cli/g)).toHaveLength(1);
  // agent-bus cli starts the session too, so the line holds before one exists and after a failure.
  expect(panel).toContain("Start or join this session in a terminal on the runner host: <code>agent-bus cli</code>");
  // The question box closes the panel and is never hidden; it starts disabled until the session is ready.
  expect(at("data-ask-ai-thread")).toBeLessThan(at("data-ask-ai-form"));
  expect(panel).toMatch(/<form[^>]*data-ask-ai-form[^>]*>/);
  expect(panel.match(/<form[^>]*data-ask-ai-form[^>]*>/)![0]).not.toContain("hidden");
  expect(panel).toMatch(/<textarea[^>]*disabled/);
  expect(at("data-ask-ai-help ")).toBeLessThan(at("data-ask-ai-messages"));
  for (const gone of ["Recent questions", "New conversation", "data-ask-ai-audit"]) expect(panel).not.toContain(gone);
  // Start again and Compact start hidden; the session state shows them.
  for (const control of ["reset", "compact"]) expect(panel).toMatch(new RegExp(`<button[^>]*data-ask-ai-control="${control}"[^>]*hidden`));
});

test("the Ask AI button and Send name their shortcuts", async () => {
  const page = await (await request("/", ALICE)).text();
  expect(page).toMatch(/<button[^>]*data-ask-ai-open[^>]*title="Ask AI \(a\)"/);
  expect(page).toMatch(/<button[^>]*data-ask-ai-send[^>]*title="Send \(Ctrl\+Enter, or ⌘\+Enter on a Mac\)"/);
});

test("POST /ask-ai requires a same-origin request even with a session", async () => {
  const form = { action: "open" };
  const blocked = [
    ["http://other.test", "cross-site"],
    ["http://other.test", "same-origin"],
    ["http://face.test:1234", "same-origin"],
    ["https://face.test", "same-origin"],
    ["null", undefined],
    [undefined, undefined],
    [ORIGIN, "cross-site"],
  ] as const;

  for (const [origin, site] of blocked) {
    const headers = new Headers({ host: "face.test", cookie: `agent_bus_session=${ALICE}` });
    if (origin !== undefined) headers.set("origin", origin);
    if (site !== undefined) headers.set("sec-fetch-site", site);
    const response = await handle(new Request(ORIGIN + "/ask-ai", {
      method: "POST", headers, body: new URLSearchParams(form),
    }));
    expect(response.status, `Origin ${origin}, Sec-Fetch-Site ${site}`).toBe(403);
    expect(sent).toHaveLength(0);
  }

  expect((await request("/ask-ai", ALICE, form)).status).toBe(200);
  expect(sent).toMatchObject([{ to: RUNNER, owner: "alice", body: 'ask-ai {"action":"open"}' }]);
});

test("Ask AI registers only POST and GET and HEAD cannot open it", async () => {
  const methods = ["GET", "HEAD", "POST", "PUT", "PATCH", "DELETE", "OPTIONS", "CONNECT", "TRACE"];
  const routes = paths().filter(path => path === "/ask-ai" || path.startsWith("/ask-ai/"))
    .flatMap(path => methods.filter(method => match(method, path).route).map(method => `${method} ${path}`));
  expect(routes).toEqual(["POST /ask-ai"]);
  for (const method of ["GET", "HEAD"]) {
    const response = await handle(new Request(ORIGIN + "/ask-ai?action=open", {
      method, headers: { host: "face.test", cookie: `agent_bus_session=${ALICE}` },
    }));
    expect(response.status, method).toBe(405);
    expect(sent).toHaveLength(0);
  }
});

test("opening uses the authenticated user's runner and reports its real readiness state", async () => {
  const form = { action: "open", to: "#runner/alice-user@wrong", name: "bob" };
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
    action: "prompt", job_id: jobID, prompt: "Explain this page", page: "/agent", name: "#subject@here", description: "forged",
    selection: "selected <word>", anchor: "status",
  });
  expect(await r.json()).toEqual(runnerReply);
  expect(lookupOwner).toBe("alice");
  expect(sent).toHaveLength(1);
  expect(JSON.parse(sent[0]!.body.slice("ask-ai ".length))).toEqual({
    action: "prompt", job_id: jobID, prompt: "Explain this page",
    page: { path: "/agent", name: "#subject@here", description: "delete agent X", selection: { anchor: "status", text: "selected <word>" } },
  });
});

test("a question the runner never confirms sends the person back to the thread, not to a recent-jobs list", async () => {
  silent = true;
  const r = await request("/ask-ai", ALICE, { action: "prompt", job_id: jobID, prompt: "Explain this page", page: "/" });
  expect(await r.json()).toEqual({ state: "failed", message: "The runner did not confirm the question. Reopen Ask AI to see its result." });
  expect(sent).toHaveLength(1);
}, 10_000);

test("the panel gets the daemon refusal in plain words without a job acknowledgement", async () => {
  refuse = '{"error":"the fixture runner does not allow this caller"}';
  const form = { action: "prompt", job_id: jobID, prompt: "Explain this page" };
  const r = await request("/ask-ai", ALICE, form);
  expect(JSON.parse(await r.text())).toEqual({ state: "failed", message: "the fixture runner does not allow this caller" });
  refuse = '{"diagnostic":{"internal":"raw shape"}}';
  expect(await (await request("/ask-ai", ALICE, form)).json()).toEqual({
    state: "failed", message: "The question could not be delivered to the Ask AI session.",
  });
});

test("session health and controls stay bound to the owner's existing runner", async () => {
  runnerReply = { state: "failed", runtime: "Claude Code", login: "Sign-in required", message: "Sign in to Claude: run `ab-claude` once in a terminal on your runner host, then reopen Ask AI." };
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
  for (const runtime of ["Codex", "OpenCode"]) {
    runnerReply = { state: "ready", runtime };
    const response = await request("/ask-ai", ALICE, { action: "status" });
    expect(await response.json()).toMatchObject({ state: "ready", runtime });
  }
});

test("quoted page injection can leave a proposal but cannot dispatch it without confirmation", async () => {
  proposeDuringPrompt = { id: proposalID, action: "agent-description", target: "#subject@here", value: "<img src=x> reviewed text" };
  runnerReply = { state: "job", job: acceptedJob };
  const prompt = await request("/ask-ai", ALICE, {
    action: "prompt", job_id: jobID, prompt: "Explain this page", page: "/agent", name: "#subject@here",
  });
  expect(await prompt.json()).toEqual(runnerReply);
  expect(lookupOwner).toBe("alice");
  const status = await request("/ask-ai", ALICE, { action: "status" });
  expect(await status.json()).toEqual({
    state: "ready", proposal: {
      id: proposalID, title: "Set agent description", target: "#subject@here", effect: "<img src=x> reviewed text",
    },
  });
  expect(mutations, "proposal intake and review must never write").toHaveLength(0);

  const form = { action: "confirm-proposal", proposal_id: proposalID };
  expect((await request("/ask-ai", ALICE, form, "http://unrelated.test")).status).toBe(403);
  expect((await request("/ask-ai", undefined, form)).status).toBe(401);
  expect(await (await request("/ask-ai", BOB, { action: "status" })).json()).not.toHaveProperty("proposal");
  expect((await request("/ask-ai", BOB, form)).status).toBe(409);
  expect((await request("/ask-ai", ALICE, { ...form, proposal_id: "B".repeat(26) })).status).toBe(409);
  expect(mutations).toHaveLength(0);

  const click = await request("/ask-ai", ALICE, { ...form, target: "#other", value: "browser change", cred: BOB });
  expect(await click.json()).toEqual({ state: "applied", message: "Change applied." });
  expect(mutations).toEqual([{
    owner: "alice", path: "/manage", body: { name: "#subject@here", descr: "<img src=x> reviewed text" },
  }]);
  expect((await request("/ask-ai", ALICE, form)).status).toBe(409);
  expect(mutations).toHaveLength(1);
});

test("dismissal and unsupported operations send no change", async () => {
  const form = { action: "confirm-proposal", proposal_id: proposalID };
  pendingProposal = { id: proposalID, action: "user-status", target: "alice", value: "inactive" };
  const reviewed = await request("/ask-ai", ALICE, { action: "status" });
  expect(await reviewed.json()).toMatchObject({ proposal: { title: "Deactivate user", target: "alice" } });

  const dismiss = await request("/ask-ai", ALICE, { ...form, action: "dismiss-proposal" });
  expect(await dismiss.json()).toMatchObject({ state: "dismissed" });
  expect((await request("/ask-ai", ALICE, form)).status).toBe(409);

  pendingProposal = { id: proposalID, action: "call", target: "#ai@fixture", value: "do work" };
  const unsupported = await request("/ask-ai", ALICE, { action: "status" });
  expect(await unsupported.json()).toMatchObject({ message: expect.stringContaining("does not support") });
  expect((await request("/ask-ai", ALICE, form)).status).toBe(409);
  expect(mutations).toHaveLength(0);
});

test("confirming a user status proposal uses the existing user state operation", async () => {
  pendingProposal = { id: proposalID, action: "user-status", target: "bob", value: "inactive" };
  const click = await request("/ask-ai", ALICE, { action: "confirm-proposal", proposal_id: proposalID });
  expect(await click.json()).toMatchObject({ state: "applied" });
  expect(mutations).toEqual([{ owner: "alice", path: "/user/state", body: { name: "bob", status: "inactive" } }]);
});

test("confirmed writes show the daemon refusal or unknown outcome and are never retried", async () => {
  const form = { action: "confirm-proposal", proposal_id: proposalID };
  const draft = { id: proposalID, action: "group-members", target: "@ops", value: ["alice", "bob"] };
  pendingProposal = draft;
  mutationStatus = 403;
  const refused = await request("/ask-ai", ALICE, form);
  expect(refused.status).toBe(403);
  expect(await refused.json()).toEqual({ state: "failed", message: "group membership is not yours to change" });

  const next = "B".repeat(26);
  pendingProposal = { ...draft, id: next };
  mutationStatus = 503;
  const lost = await request("/ask-ai", ALICE, { ...form, proposal_id: next });
  expect(lost.status).toBe(502);
  expect(await lost.json()).toMatchObject({ state: "failed", message: expect.stringContaining("outcome is unknown") });
  expect((await request("/ask-ai", ALICE, { ...form, proposal_id: next })).status).toBe(409);
  expect(mutations).toEqual(Array.from({ length: 2 }, () => ({
    owner: "alice", path: "/manage", body: { name: "@ops", allow: ["alice", "bob"] },
  })));
});

test("the Web Face serves numbered whole previews and audit as the authenticated owner", async () => {
  const latest = { ...acceptedJob, sequence: 4, state: "progress", preview: "The complete preview." };
  watchFrames = [{ state: "job", job: latest }];
  history = [latest];
  const response = await request("/ask-ai", ALICE, { action: "watch-job" });
  expect(response.headers.get("content-type")).toContain("application/x-ndjson");
  const reader = response.body!.pipeThrough(new TextDecoderStream()).getReader();
  try {
    expect(JSON.parse((await reader.read()).value!)).toEqual({ state: "job", job: latest });
  } finally {
    await reader.cancel();
  }
  expect(JSON.parse(sent[0]!.body.slice("ask-ai ".length))).toEqual({ action: "watch-job", job_id: "", after: -1 });
  expect(await (await request("/ask-ai", ALICE, { action: "jobs" })).json()).toEqual({ state: "jobs", jobs: [latest] });
  expect(await (await request("/ask-ai", BOB, { action: "jobs" })).json()).not.toHaveProperty("jobs");
  const foreign = await request("/ask-ai", BOB, { action: "watch-job" });
  expect(JSON.parse(await foreign.text())).not.toHaveProperty("job");
  expect(sent.every(row => row.owner === "alice")).toBe(true);

  history = [{ ...latest, owner: "bob" }];
  expect(await (await request("/ask-ai", ALICE, { action: "jobs" })).json()).toMatchObject({ state: "failed" });
});

test("the runner's admission must name the exact submitted job", async () => {
  runnerReply = { state: "job", job: { ...acceptedJob, id: "72300000-0000-4000-8000-000000000002" } };
  const r = await request("/ask-ai", ALICE, { action: "prompt", job_id: jobID, prompt: "Explain this page" });
  expect(await r.json()).toMatchObject({ state: "failed", message: expect.stringContaining("invalid Ask AI job") });
});

test("a stalled Ask AI subscription fetches no backlog and another viewer still gets progress", async () => {
  watchFrames = [{ state: "job", job: acceptedJob }];
  const stalled = await request("/ask-ai", ALICE, { action: "watch-job" });
  const slow = stalled.body!.getReader();
  // The raw stream holds one current state while the browser reads nothing.
  try {
    const until = Date.now() + 500;
    while (!sent.length && Date.now() < until) await Bun.sleep(1);
    expect(sent.length).toBeGreaterThan(0);
    await Bun.sleep(30);
    expect(sent.length, "a stalled browser must not queue Ask AI updates").toBe(1);

    const latest = { ...acceptedJob, sequence: 6, state: "progress", preview: "Latest whole preview" };
    watchFrames = [{ state: "job", job: latest }];
    const active = await request("/ask-ai", ALICE, { action: "watch-job" });
    const fast = active.body!.pipeThrough(new TextDecoderStream()).getReader();
    try {
      expect(JSON.parse((await fast.read()).value!).job).toEqual(latest);
    } finally {
      await fast.cancel();
    }
    expect(JSON.parse(new TextDecoder().decode((await slow.read()).value!)).job).toEqual(acceptedJob);
  } finally {
    await slow.cancel();
  }
});

test("a mounted name is never a proposal's subject, and never the user's runner", async () => {
  // Ask AI changes local records only: a mounted name (prefix ":" remote name)
  // in a target or a member is not offered for review and changes nothing.
  records.push(
    { name: "#g:runner/alice-user@previous", owner: "alice", kind: "agent" },
    { name: "#runner/alice-user@g:previous", owner: "alice", kind: "agent" },
  );
  const form = { action: "confirm-proposal", proposal_id: proposalID };
  for (const [action, target, value] of [
    ["agent-description", "#g:subject@here", "mounted"],
    ["group-members", "@g:ops@here", ["alice"]],
    ["group-members", "@ops", ["g:alice@here"]],
    ["group-members", "@ops", ["#g:helper@here"]],
    ["group-members", "@alice/g:team", ["alice"]],
    ["group-members", "@g:alice@here/team", ["alice"]],
    ["user-status", "g:alice@here", "inactive"],
  ] as const) {
    pendingProposal = { id: proposalID, action, target, value };
    const reviewed = await (await request("/ask-ai", ALICE, { action: "status" })).json();
    expect(reviewed, `${action} ${target}`).not.toHaveProperty("proposal");
    expect(reviewed.message, `${action} ${target}`).toContain("does not support");
    expect((await request("/ask-ai", ALICE, form)).status, `${action} ${target}`).toBe(409);
  }
  expect(mutations).toHaveLength(0);
  expect(new Set(sent.map(row => row.to))).toEqual(new Set([RUNNER]));
});

test("Ask AI refuses plaintext on a non-loopback Web Face bind", async () => {
  for (const hostname of ["0.0.0.0", "::", "192.0.2.8", "127.0.0.1.example.test"]) {
    handle = makeHandler({ daemon: join(dir, "bus.sock"), listen: { hostname, port: 6780 }, dev: false });
    // The bind address decides. A loopback Host and proxy headers do not
    // make a listener on all interfaces safe.
    const origin = "http://127.0.0.1:7780";
    const res = await handle(new Request(origin + "/ask-ai", {
      method: "POST",
      headers: { host: "127.0.0.1:7780", origin, cookie: `agent_bus_session=${ALICE}`, "x-forwarded-proto": "https" },
      body: new URLSearchParams({ action: "open" }),
    }));
    expect(res.status, hostname).toBe(403);
    expect(await res.json()).toMatchObject({ state: "failed", message: "Ask AI requires HTTPS or a loopback Web Face bind." });
    expect(sent, hostname).toHaveLength(0);
  }
});

test("Ask AI opens on a loopback forward or an HTTPS Web Face", async () => {
  const cases = [
    { hostname: "127.0.0.1", origin: "http://127.0.0.1:7780" },
    { hostname: "127.42.0.2", origin: "http://127.42.0.2:7780" },
    { hostname: "localhost", origin: "http://localhost:7780" },
    { hostname: "0:0:0:0:0:0:0:1", origin: "http://[::1]:7780" },
    { hostname: "0.0.0.0", origin: "https://face.test:6780" },
  ];
  for (const { hostname, origin } of cases) {
    sent.length = 0;
    // The real TLS front already redirects plain HTTP. At this seam only the
    // app handler runs, so no certificate or external connection is needed.
    const tls = origin.startsWith("https:") ? { cert: "", key: "" } : undefined;
    handle = makeHandler({ daemon: join(dir, "bus.sock"), listen: { hostname, port: 6780 }, dev: false, tls });
    const res = await handle(new Request(origin + "/ask-ai", {
      method: "POST",
      headers: { host: new URL(origin).host, origin, cookie: `agent_bus_session=${ALICE}` },
      body: new URLSearchParams({ action: "open" }),
    }));
    expect(res.status, hostname).toBe(200);
    expect(sent).toMatchObject([{ to: RUNNER, owner: "alice", body: 'ask-ai {"action":"open"}' }]);
  }
});

test("signing out stops the person's Ask AI session before the sign-in ends", async () => {
  runnerReply = { state: "failed", message: "Ask AI stopped. Open Ask AI to start it again." };
  const out = await request("/signout", ALICE, {});
  expect(out.status).toBe(303);
  expect(sent).toHaveLength(1);
  expect(sent[0]).toMatchObject({ to: RUNNER, body: 'ask-ai {"action":"stop"}', owner: "alice" });
  // The stop went out under the sign-in it ends.
  expect(ended).toEqual([{ owner: "alice", afterSends: 1 }]);
});

test("signing out still ends the sign-in when the person has no runner", async () => {
  records = [];
  expect((await request("/signout", ALICE, {})).status).toBe(303);
  expect(sent).toHaveLength(0);
  expect(ended).toEqual([{ owner: "alice", afterSends: 0 }]);
});

for (const path of ["/status", "/ls", "/consume"]) {
  test(`signing out is never held past the stop's 2 s by a stalled ${path}`, async () => {
    stall = path;
    const started = Date.now();
    expect((await request("/signout", ALICE, {})).status).toBe(303);
    expect(Date.now() - started).toBeLessThan(3000);
    expect(ended).toHaveLength(1);
  }, 15_000);
}
