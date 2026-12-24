import { afterEach, beforeEach, expect, spyOn, test } from "bun:test";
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
const SETUP_GUIDE = "https://github.com/parf/ai-agent-bus/blob/main/docs/runner/setup.md#a-persons-user-account-runner";
const contactAction = "Check that your user-account runner is running on its host, then try again.";
const noAnswer = `Your user-account runner did not answer.\n${contactAction}\n${SETUP_GUIDE}`;
const data = fileURLToPath(new URL("../../../tmp/", import.meta.url));
let dir: string;
let stop: () => void;
let handle: ReturnType<typeof makeHandler>;
let sent: { to: string; body: string; topic: string; tag: string; owner: string }[];
let runnerReply: AskAIReply;
let rawRunnerBody: string | undefined;
let statusLogin: string | undefined;
let lookupOwner: string | undefined;
let records: { name: string; owner: string; kind: string }[];
let decoy: boolean;
let refuse: string | undefined;
let withholdReply: ((wait: string | null) => void) | undefined;
let mutations: { owner: string; path: string; body: unknown }[];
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
  runnerReply = { state: "disabled", message: `Ask AI is not enabled on this runner.\nUse your own user-account runner on Linux or macOS.\n${SETUP_GUIDE}` };
  rawRunnerBody = undefined;
  statusLogin = undefined;
  lookupOwner = undefined;
  decoy = false;
  refuse = undefined;
  withholdReply = undefined;
  mutations = [];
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
        case "/status": return Response.json({ you: statusLogin ?? owner, realm: "here" });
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
          return Response.json({});
        case "/consume": {
          const call = sent.find(row => row.tag === url.searchParams.get("tag") && row.owner === owner);
          if (!call) return new Response(null, { status: 204 });
          if (withholdReply) {
            withholdReply(url.searchParams.get("wait"));
            return new Response(null, { status: 204 });
          }
          if (decoy) {
            decoy = false;
            return Response.json({ from: "#attacker@here", body: JSON.stringify({ state: "answer", message: "wrong session" }) });
          }
          const { action } = JSON.parse(call.body.slice("ask-ai ".length));
          let answer: unknown = runnerReply;
          if (action === "watch-job") {
            answer = watchFrames.shift() ?? { state: "watching" };
          } else if (action === "jobs") {
            answer = { state: "jobs", jobs: history };
          }
          return Response.json({ from: call.to, body: rawRunnerBody ?? JSON.stringify(answer) });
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
      // The client clears saved threads on a page with no sign-out form, and every page loads it. A page that
      // checks the session has none once the session is gone; an unknown address shown under a stale cookie is
      // framed from a well-formed cookie alone and keeps the form, so it clears nothing until the next page.
      expect(signedOut).toMatch(/<script defer src="[^"]+\.js"/);
      const staleOnUnknown = path === "/not-a-page" && cookie === "deadbeef";
      expect(signedOut.includes('action="/signout"')).toBe(staleOnUnknown);
    }
  }

  const signedIn = await (await request("/", ALICE)).text();
  expect(signedIn).toContain("data-ask-ai-open");
  expect(signedIn).toContain('data-ask-ai-principal="alice"');
  expect(signedIn).toContain('action="/signout"');
  expect(signedIn).toMatch(/<button[^>]*data-ask-ai-clear-history[^>]*>Clear history<\/button>/);
  expect(signedIn).toContain("List my agents.");
  expect(signedIn).toContain("Configure Telegram for me.");
  expect(signedIn).toContain('data-ask-ai-status role="status"');
  expect(signedIn).toContain('<label for="ask-ai-runtime">Runtime</label>');
  expect(signedIn).toMatch(/<select id="ask-ai-runtime" aria-describedby="ask-ai-runtime-hint">/);
  expect(signedIn).toContain("Your choice applies when you select Start or Restart.");
  const chooser = signedIn.match(/<select id="ask-ai-runtime"[^>]*>.*?<\/select>/s)?.[0];
  expect(chooser).toContain("Use saved choice (Claude Code by default)");
  expect(chooser?.match(/<option\b/g)).toHaveLength(1); // options arrive from the runner
  expect(sent).toHaveLength(0);
});

test("the panel is one thread, and its help is the web face's own help popup with the examples and the copyable terminal line", async () => {
  const page = await (await request("/", ALICE)).text();
  const panel = page.slice(page.indexOf('<dialog id="ask-ai"'), page.indexOf("</dialog>", page.indexOf('<dialog id="ask-ai"')));
  const at = (mark: string) => { const i = panel.indexOf(mark); expect(i, mark).toBeGreaterThan(-1); return i; };
  // The same help button as every other page: it opens the popup by its id, with no script of the panel's own.
  expect(panel).toMatch(/<button[^>]*class="help-button"[^>]*popovertarget="ask-ai-help"/);
  expect(panel).toMatch(/<div popover[^>]*id="ask-ai-help"[^>]*class="context-help"/);
  const popup = panel.slice(at('id="ask-ai-help"'), at("data-ask-ai-messages"));
  for (const example of ["List my agents.", "Why is this agent stopped?", "Configure Telegram for me."]) expect(popup).toContain(example);
  // agent-bus cli starts the session too, so the line holds before one exists and after a failure; its button copies it.
  expect(popup).toContain("Start or join this session in a terminal on the runner host:");
  expect(popup).toMatch(/<code>agent-bus cli<\/code><button[^>]*class="copy-btn"[^>]*data-copy="agent-bus cli"/);
  // Nothing of the help is inline in the thread any more.
  const threadArea = panel.slice(at("data-ask-ai-messages"), at("data-ask-ai-form"));
  for (const gone of ["List my agents.", "agent-bus cli", "data-ask-ai-help-message"]) expect(threadArea).not.toContain(gone);
  // The question box closes the panel and is never hidden; it starts disabled until the session is ready.
  expect(at("data-ask-ai-thread")).toBeLessThan(at("data-ask-ai-form"));
  expect(panel).toMatch(/<form[^>]*data-ask-ai-form[^>]*>/);
  expect(panel.match(/<form[^>]*data-ask-ai-form[^>]*>/)![0]).not.toContain("hidden");
  expect(panel).toMatch(/<textarea[^>]*disabled/);
  for (const gone of ["Recent questions", "New conversation", "data-ask-ai-audit"]) expect(panel).not.toContain(gone);
  const gear = panel.match(/<button[^>]*data-ask-ai-settings-toggle[^>]*>/)?.[0];
  expect(gear).toContain('aria-label="Ask AI settings"');
  expect(gear).toContain('aria-controls="ask-ai-settings"');
  expect(gear).toContain('aria-expanded="false"');
  const settings = panel.slice(at('id="ask-ai-settings"'), at("data-ask-ai-messages"));
  expect(settings).toMatch(/^id="ask-ai-settings" hidden>/);
  expect(settings).toContain('id="ask-ai-runtime"');
  expect(settings).toContain("data-ask-ai-health");
  expect(settings).toMatch(/<button[^>]*data-ask-ai-control="open"[^>]*>Start<\/button>/);
  expect(settings).toMatch(/<button[^>]*data-ask-ai-control="reset"[^>]*>Restart<\/button>/);
  expect(settings).not.toContain("Start again");
  // Every element the panel's script looks up for a stop and a restart is on the page, hidden until it applies.
  expect(panel).toMatch(/<button[^>]*data-ask-ai-stop[^>]*hidden[^>]*>Stop this question<\/button>/);
  expect(settings).toMatch(/<div[^>]*data-ask-ai-confirm(="[^"]*")? hidden/);
  for (const mark of ["data-ask-ai-confirm-text", "data-ask-ai-confirm-yes", "data-ask-ai-confirm-no"]) expect(settings).toContain(mark);
  // Start, Restart and Compact start hidden; the session state shows them.
  for (const control of ["open", "reset", "compact"]) expect(panel).toMatch(new RegExp(`<button[^>]*data-ask-ai-control="${control}"[^>]*hidden`));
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

test("Ask AI names the action for an account with no user runner", async () => {
  const response = await request("/ask-ai", BOB, { action: "status" });
  expect(await response.json()).toEqual({ state: "disabled", away: true,
    message: `Ask AI is not enabled yet. Your user-account runner is unavailable.\nAsk the node administrator to install or enable a user-account runner for your login.\n${SETUP_GUIDE}` });
  expect(sent).toHaveLength(0);
});

test("Ask AI names the action for an account with duplicate user runners", async () => {
  records.push({ name: "#runner/alice-user@here", owner: "alice", kind: "agent" });
  const response = await request("/ask-ai", ALICE, { action: "status" });
  expect(await response.json()).toEqual({ state: "failed",
    message: `More than one user-account runner is registered for this account.\nAsk the node administrator to keep one user-account runner record for your login and remove the duplicates.\n${SETUP_GUIDE}` });
  expect(sent).toHaveLength(0);
});

test("Ask AI names the login rule and action for an ineligible login", async () => {
  statusLogin = "Alice";
  const rule = process.platform === "darwin"
    ? "a login name of lowercase letters, digits, '.', '_' and '-', starting with a letter, at most 31 characters"
    : "a login name of lowercase letters, digits, '_' and '-', starting with a letter, at most 22 characters";
  const response = await request("/ask-ai", ALICE, { action: "status" });
  expect(await response.json()).toEqual({ state: "disabled",
    message: `Ask AI is not available for the login Alice. It needs ${rule}.\nUse an eligible local login and ask the node administrator to set up its user-account runner.\n${SETUP_GUIDE}` });
  expect(sent).toHaveLength(0);
});

test("Ask AI names the action when a runner gives no usable status", async () => {
  const message = `Your user-account runner did not return a usable Ask AI status.\nAsk the node administrator to check the runner logs and make sure the runner and the client use the same release.\n${SETUP_GUIDE}`;
  for (const [body, state] of [["old runner: unknown verb", "disabled"], ['{"state":"unsupported"}', "failed"]]) {
    rawRunnerBody = body;
    const response = await request("/ask-ai", ALICE, { action: "status" });
    expect(await response.json()).toEqual({ state, message });
  }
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

// The daemon took the question for the runner, then no usable reply came: the runner may have accepted it. That is
// "unconfirmed", never "failed", so the panel keeps the question pending and asks the runner what came of it.
test("a question the runner never confirms is unconfirmed, not failed, and sends the person back to the thread", async () => {
  let now = Date.now();
  const clock = spyOn(Date, "now").mockImplementation(() => now);
  const waits: (string | null)[] = [];
  // Return an empty consume answer at the end of the daemon's requested wait.
  const expireWait = (wait: string | null) => {
    waits.push(wait);
    now += 5000;
  };
  try {
    withholdReply = expireWait;
    const r = await request("/ask-ai", ALICE, { action: "prompt", job_id: jobID, prompt: "Explain this page", page: "/" });
    expect(await r.json()).toEqual({ state: "unconfirmed", message: "The runner did not confirm the question. Reopen Ask AI to see its result." });
    expect(sent).toHaveLength(1);
    withholdReply = undefined;
    runnerReply = { state: "starting" };
    const invalid = await request("/ask-ai", ALICE, { action: "prompt", job_id: jobID, prompt: "Explain this page", page: "/" });
    expect(await invalid.json()).toEqual({ state: "unconfirmed", message: "The user-account runner returned an invalid Ask AI response." });
    // The runner's own refusal is an answer: the question was not taken.
    runnerReply = { state: "failed", message: "The Ask AI session is busy." };
    const refused = await request("/ask-ai", ALICE, { action: "prompt", job_id: jobID, prompt: "Explain this page", page: "/" });
    expect(await refused.json()).toEqual({ state: "failed", message: "The Ask AI session is busy." });
    // Only a question is in doubt: a read the runner does not answer has simply failed.
    withholdReply = expireWait;
    const read = await request("/ask-ai", ALICE, { action: "jobs" });
    expect(await read.json()).toEqual({ state: "failed", away: true, message: noAnswer });
    expect(waits).toEqual(["5000ms", "5000ms"]);
  } finally {
    clock.mockRestore();
  }
});

// MACP1: a desktop runner whose person is logged out of the Mac holds no read. When it then does not answer, the
// panel says so, apart from a face failure; a runner between reads that still answers is unaffected.
test("a runner holding no read that does not answer is reported as not running", async () => {
  let now = Date.now();
  const clock = spyOn(Date, "now").mockImplementation(() => now);
  // Return an empty consume answer at the end of the daemon's requested wait.
  const expireWait = () => { now += 5000; };
  try {
    records[0] = { ...records[0]!, readers: 0 } as typeof records[0];
    withholdReply = expireWait;
    const r = await request("/ask-ai", ALICE, { action: "open" });
    expect(await r.json()).toEqual({ state: "disabled", away: true,
      message: `Your user-account runner is not running.\nStart your user-account runner on its host. On a Mac, log in at the desktop.\n${SETUP_GUIDE}` });
    records[0] = { ...records[0]!, readers: 1 } as typeof records[0];
    const live = await request("/ask-ai", ALICE, { action: "open" });
    expect(await live.json()).toEqual({ state: "failed", away: true, message: noAnswer });
    withholdReply = undefined;
    records[0] = { ...records[0]!, readers: 0 } as typeof records[0];
    runnerReply = { state: "ready" };
    const between = await request("/ask-ai", ALICE, { action: "open" });
    expect(await between.json()).toMatchObject({ state: "ready" });
  } finally {
    clock.mockRestore();
  }
});

// The daemon may have taken the send although its response never came: that too leaves the question in doubt.
test("a question whose send gets no response from the daemon is unconfirmed, while a refused send stays failed", async () => {
  refuse = "the runner takes no messages";
  const refused = await request("/ask-ai", ALICE, { action: "prompt", job_id: jobID, prompt: "Explain this page", page: "/" });
  expect(await refused.json()).toMatchObject({ state: "failed" });
  refuse = undefined;
  stall = "/send";
  const pending = request("/ask-ai", ALICE, { action: "prompt", job_id: jobID, prompt: "Explain this page", page: "/" });
  await Bun.sleep(300);
  stop(); // the connection drops while the send waits for its response
  expect(await (await pending).json()).toEqual({ state: "unconfirmed", message: "The runner did not confirm the question. Reopen Ask AI to see its result." });
}, 20_000);

test("the panel gets the daemon refusal in plain words without a job acknowledgement", async () => {
  refuse = '{"error":"the fixture runner does not allow this caller"}';
  const form = { action: "prompt", job_id: jobID, prompt: "Explain this page" };
  const r = await request("/ask-ai", ALICE, form);
  expect(JSON.parse(await r.text())).toEqual({ state: "failed", message: "the fixture runner does not allow this caller" });
  refuse = '{"diagnostic":{"internal":"raw shape"}}';
  expect(await (await request("/ask-ai", ALICE, form)).json()).toEqual({
    state: "failed", message: "The question could not be delivered to the Ask AI session.",
  });
  // The runner's own "I am shutting down" is not its last word; anything but a plain true is no such mark.
  refuse = undefined;
  runnerReply = { state: "failed", message: "Going.", away: true };
  expect(await (await request("/ask-ai", ALICE, { action: "status" })).json()).toEqual({ state: "failed", message: "Going.", away: true });
  runnerReply = { state: "failed", message: "No.", away: "yes" as unknown as boolean };
  expect(await (await request("/ask-ai", ALICE, { action: "status" })).json()).toEqual({ state: "failed", message: "No." });
  refuse = '{"diagnostic":{"internal":"raw shape"}}';
  // A status the bus does not pass on says nothing of the runner's own.
  expect(await (await request("/ask-ai", ALICE, { action: "status" })).json()).toMatchObject({ state: "failed", away: true });
});

test("session health and controls stay bound to the owner's existing runner", async () => {
  runnerReply = { state: "failed", runtime: "Claude Code", login: "Sign-in required", message: "Sign in to Claude: run `agent-bus cli` in a terminal on your runner host and finish signing in, then select Start again in the Ask AI panel." };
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

test("the Web Face passes the newest post's time and valid posts on, and a bad post never costs the answers", async () => {
  runnerReply = { state: "ready", latest_post: 7 };
  expect(await (await request("/ask-ai", ALICE, { action: "status" })).json()).toEqual({ state: "ready", latest_post: 7 });
  for (const latest_post of [0, -1, 1.5, "7"]) {
    rawRunnerBody = JSON.stringify({ state: "ready", latest_post });
    expect(await (await request("/ask-ai", ALICE, { action: "status" })).json()).toEqual({ state: "ready" });
  }
  const job = { ...acceptedJob, state: "answer", message: "kept", sequence: 2 };
  const good = { id: "P1", session: "s", time: 7, text: "<i>hi</i>" };
  const jobs = async (more: object) => {
    rawRunnerBody = JSON.stringify({ state: "jobs", jobs: [job], ...more });
    return (await request("/ask-ai", ALICE, { action: "jobs" })).json();
  };
  expect(await jobs({ posts: [good, { ...good, text: " " }, { ...good, id: "a b" }, { ...good, time: 0 }, { ...good, text: "x".repeat(16_001) }, null], session: "s" }))
    .toEqual({ state: "jobs", jobs: [job], posts: [good], session: "s" });
  expect(await jobs({ posts: "none", session: 4 })).toEqual({ state: "jobs", jobs: [job] });
  // A runner from before posts sends neither.
  expect(await jobs({})).toEqual({ state: "jobs", jobs: [job] });
  // The largest reply a runner may send, near the daemon's 1 MiB.
  const wide = "\u0001".repeat(16_000);
  const full = await jobs({ posts: Array.from({ length: 9 }, (_, i) => ({ ...good, id: `P${i}`, text: wide })), session: "s" }) as AskAIReply;
  expect([full.jobs?.length, full.posts?.length, full.posts?.at(-1)?.text === wide]).toEqual([1, 9, true]);
});

test("the panel sends the owner's runtime choice and shows the runner's named refusal and enabled list", async () => {
  runnerReply = { state: "starting", enabled_runtimes: ["claude"] };
  expect(await (await request("/ask-ai", ALICE, { action: "open", runtime: "claude", owner: "bob" })).json())
    .toEqual(runnerReply);
  expect(sent[0]).toMatchObject({ to: RUNNER, owner: "alice", body: 'ask-ai {"action":"open","runtime":"claude"}' });

  runnerReply = { state: "failed", message: "The saved Ask AI runtime is invalid. Choose a runtime again in the Ask AI panel.", enabled_runtimes: ["claude"] };
  expect(await (await request("/ask-ai", ALICE, { action: "status" })).json()).toEqual(runnerReply);
  runnerReply = { state: "starting", enabled_runtimes: ["claude"] };
  expect(await (await request("/ask-ai", ALICE, { action: "reset", runtime: "claude" })).json()).toEqual(runnerReply);
  expect(sent[2]).toMatchObject({ to: RUNNER, owner: "alice", body: 'ask-ai {"action":"reset","runtime":"claude"}' });
});

test("the Web Face forwards renew without a runtime and preserves the runner's Start again hint", async () => {
  runnerReply = { state: "failed", start_again: true, message: "Start again ends the previous session." };
  expect(await (await request("/ask-ai", ALICE, { action: "renew" })).json()).toEqual(runnerReply);
  expect(sent[0]).toMatchObject({ to: RUNNER, owner: "alice", body: 'ask-ai {"action":"renew"}' });
});

test("the face forwards only runtime IDs on starts and trusts only valid runtime lists", async () => {
  for (const form of [
    { action: "open", runtime: "/usr/bin/claude" },
    { action: "reset", runtime: "" },
    { action: "status", runtime: "claude" },
    { action: "renew", runtime: "claude" },
  ]) {
    const response = await request("/ask-ai", ALICE, form);
    expect(response.status).toBe(400);
    expect(await response.json()).toMatchObject({ state: "failed" });
  }
  expect(sent).toHaveLength(0);
  for (const enabled_runtimes of [["claude", "/usr/bin/claude"], ["codex", "codex"], "claude"]) {
    runnerReply = { state: "ready", enabled_runtimes } as AskAIReply;
    expect(await (await request("/ask-ai", ALICE, { action: "status" })).json()).toEqual({ state: "ready" });
  }
  runnerReply = { state: "ready", enabled_runtimes: ["claude", "opencode"] };
  expect(await (await request("/ask-ai", ALICE, { action: "status" })).json()).toEqual(runnerReply);
});

// RD220: a job carries no partial text. A runner that still sends the retired state or field is refused whole.
test("the Web Face refuses a job in the retired progress state or with a preview", async () => {
  for (const retired of [{ ...acceptedJob, sequence: 4, state: "progress" }, { ...acceptedJob, sequence: 4, preview: "partial text" }]) {
    history = [retired as AskAIJob];
    expect(await (await request("/ask-ai", ALICE, { action: "jobs" })).json()).toEqual({ state: "failed", message: "The user-account runner returned invalid Ask AI history." });
    runnerReply = { state: "job", job: retired as AskAIJob };
    const reply = await (await request("/ask-ai", ALICE, { action: "prompt", job_id: jobID, prompt: "Explain this page" })).json();
    expect(reply).toEqual({ state: "unconfirmed", message: "The user-account runner returned an invalid Ask AI job." });
  }
});

test("the Web Face serves numbered job updates and audit as the authenticated owner", async () => {
  const latest = { ...acceptedJob, sequence: 4 };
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

test("the Web Face passes a stop of one question on, and takes only that question's job for an answer", async () => {
  const ended = { ...acceptedJob, sequence: 3, state: "interrupted", message: "You stopped this question." };
  runnerReply = { state: "job", job: ended };
  expect(await (await request("/ask-ai", ALICE, { action: "stop", job_id: jobID })).json()).toEqual(runnerReply);
  expect(sent[0]).toMatchObject({ to: RUNNER, owner: "alice", body: `ask-ai {"action":"stop","job_id":"${jobID}"}` });
  runnerReply = { state: "failed", message: "The question could not be stopped." };
  expect(await (await request("/ask-ai", ALICE, { action: "stop", job_id: jobID })).json()).toEqual(runnerReply);
  runnerReply = { state: "job", job: { ...ended, id: "72300000-0000-4000-8000-000000000002" } };
  expect(await (await request("/ask-ai", ALICE, { action: "stop", job_id: jobID })).json()).not.toHaveProperty("job");
  const before = sent.length;
  expect((await request("/ask-ai", ALICE, { action: "stop", job_id: "x" })).status).toBe(400);
  expect(sent).toHaveLength(before);
  runnerReply = { state: "failed", message: "Ask AI stopped." };
  expect(await (await request("/ask-ai", ALICE, { action: "stop" })).json()).toEqual(runnerReply);
  expect(sent.at(-1)).toMatchObject({ body: 'ask-ai {"action":"stop"}' });
});

test("the runner's admission must name the exact submitted job", async () => {
  runnerReply = { state: "job", job: { ...acceptedJob, id: "72300000-0000-4000-8000-000000000002" } };
  const r = await request("/ask-ai", ALICE, { action: "prompt", job_id: jobID, prompt: "Explain this page" });
  // It admitted some job, not this one: whether this question was taken is unknown.
  expect(await r.json()).toMatchObject({ state: "unconfirmed", message: expect.stringContaining("invalid Ask AI job") });
});

test("a stalled Ask AI subscription fetches no backlog and another viewer still gets updates", async () => {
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

    const latest = { ...acceptedJob, sequence: 6 };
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

test("Ask AI builds no proposals: the retired confirm and dismiss actions reach no runner and write nothing", async () => {
  for (const action of ["confirm-proposal", "dismiss-proposal"]) {
    const response = await request("/ask-ai", ALICE, { action, proposal_id: "A".repeat(26), prompt: "Explain this page", job_id: jobID });
    expect(response.status, action).toBe(400);
    expect((await response.json()).state, action).toBe("failed");
  }
  expect(sent).toHaveLength(0);
  expect(mutations).toHaveLength(0);
  // A runner that still reports a proposal is not passed on to the panel.
  runnerReply = { state: "ready", proposal: { id: "A".repeat(26), action: "user-status", target: "bob", value: "inactive" } } as typeof runnerReply;
  expect(await (await request("/ask-ai", ALICE, { action: "status" })).json()).toEqual({ state: "ready" });
  expect(mutations).toHaveLength(0);
});

test("a mounted runner name is never taken for the person's runner", async () => {
  records.push(
    { name: "#g:runner/alice-user@previous", owner: "alice", kind: "agent" },
    { name: "#runner/alice-user@g:previous", owner: "alice", kind: "agent" },
  );
  expect((await request("/ask-ai", ALICE, { action: "open" })).status).toBe(200);
  expect(sent.map(row => row.to)).toEqual([RUNNER]);
});

// SN1: a person's runner registered bare is this node's, and is theirs.
test("a bare-named user runner is the person's runner", async () => {
  records = records.filter(r => r.name !== RUNNER);
  records.push({ name: "#runner/alice-user", owner: "alice", kind: "agent" }, { name: "#runner/alice-user2", owner: "alice", kind: "agent" });
  expect((await request("/ask-ai", ALICE, { action: "open" })).status).toBe(200);
  expect(sent.map(row => row.to)).toEqual(["#runner/alice-user"]);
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
  runnerReply = { state: "failed", message: "Ask AI stopped. Select Start or Start again in the Ask AI panel." };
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
