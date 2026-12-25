import { BusError } from "../mcp/bus.ts";
import { expect, test } from "bun:test";
import { accountDescription, accountValue, armWithBus, claudeAccountDir, claudeHomes, restartOption, RestartBackoff, ResetGate, resetAccount, resetReason, withoutPrompt, RESET_ARM_MS, RESET_REASON_MAX } from "./restart.ts";
import { serveControl } from "./control.ts";
import { Codex } from "../mcp/codex.ts";
import { Opencode } from "../mcp/opencode.ts";
import { rowsOf } from "./smoke-rows.ts";
test("restart accepts only bounded seconds or minutes and removes its flag", () => {
 expect(restartOption(["a"])).toEqual({args:["a"],delay:undefined});
 expect(restartOption(["--restart","a"])).toEqual({args:["a"],delay:30000});
 expect(restartOption(["--restart=10"] ).delay).toBe(10000);
 expect(restartOption(["--restart=2m"]).delay).toBe(120000);
 for(const bad of ["", "0", "-1", "1s", "1h", "0.1", "Infinity", "999999999999"])
  expect(()=>restartOption([`--restart=${bad}`])).toThrow();
 expect(()=>restartOption(["--restart","--restart=2"])).toThrow();
});
test("restart leaves everything after the separator untouched", () => {
 expect(restartOption(["--", "--restart=0", "--restart"])).toEqual({args:["--", "--restart=0", "--restart"],delay:undefined});
 expect(restartOption(["--restart=2", "--", "--restart=10"])).toEqual({args:["--", "--restart=10"],delay:2000});
});
test("crash backoff doubles, caps, stops at ten, and resets only after a stable TUI", () => {
 let now = 0;
 const policy = new RestartBackoff(30_000, () => now);
 const delays = [30_000,60_000,120_000,240_000,300_000,300_000,300_000,300_000,300_000];
 for (let i=0; i<delays.length; i++) {
   const started = policy.started(); now += 1000;
   expect(policy.failed(started)).toEqual({delay:delays[i],attempt:i+1});
   now += delays[i]!; // waits must not reset the short-lived failure count
 }
 expect(() => policy.failed(policy.started())).toThrow("10 consecutive");
 const started = policy.started(); now += 60_000;
 expect(policy.failed(started)).toEqual({delay:30_000,attempt:1});
 expect(new RestartBackoff(600_000).failed(performance.now())).toEqual({delay:300_000,attempt:1});
});
test("smoke event rows leave a torn last append for the next read and keep every finished row (J189)", () => {
 const a = JSON.stringify({kind:"identity",data:{name:"#x"}}), b = JSON.stringify({kind:"argv",data:["y"]});
 expect(() => rowsOf(`${a}\n${b}\n${b.slice(0, 12)}`)).not.toThrow();
 expect(rowsOf(`${a}\n${b}\n${b.slice(0, 12)}`)).toEqual([JSON.parse(a), JSON.parse(b)]);
 expect(rowsOf(`${a}\n${b}\n`)).toEqual([JSON.parse(a), JSON.parse(b)]);
 expect(rowsOf("")).toEqual([]);
});

const me = { name: "#claude/w6@node", proof: "secret-proof" };
const live = (over: Partial<Parameters<ResetGate["arm"]>[2]> = {}) => ({ current: me, stopping: false, generation: 3, ...over });
test("a reset is armed only by the session's own name and credential, while its TUI runs", () => {
 const gate = new ResetGate(() => 0);
 expect(() => gate.arm({ ...me, proof: "fork-proof" }, undefined, live())).toThrow("only the session itself");
 expect(() => gate.arm({ ...me, name: "#claude/w6.job@node" }, undefined, live())).toThrow("only the session itself");
 expect(() => gate.arm({ name: "", proof: "" }, undefined, live({ current: { name: "", proof: "" }, refusal: "no credential" }))).toThrow("no credential");
 expect(() => gate.arm(me, undefined, live({ stopping: true }))).toThrow("stopping");
 expect(() => gate.arm(me, undefined, live({ refusal: "an Ask AI session is not reset" }))).toThrow("Ask AI");
 expect(() => gate.arm(me, undefined, live({ generation: undefined }))).toThrow("no session is running");
 expect(gate.busy).toBe(false);
 expect(gate.arm(me, "fresh start", live())).toMatch(/^[0-9a-f-]{36}$/);
 expect(gate.busy).toBe(true);
 expect(() => gate.arm(me, undefined, live())).toThrow("already under way");
});
test("a reset commits once, for the TUI it was armed for, before it expires", () => {
 let now = 0;
 const gate = new ResetGate(() => now);
 const id = gate.arm(me, "why", live());
 expect(() => gate.commit("00000000-0000-4000-8000-000000000000", 3)).toThrow("no such reset");
 expect(gate.commit(id, 3)).toEqual({ generation: 3, reason: "why" });
 expect(() => gate.commit(id, 3)).toThrow("no such reset");
 expect(gate.busy).toBe(true);
 expect(gate.take(4)).toBeUndefined(); // a successor's exit never takes it
 const again = gate.arm(me, undefined, live());
 expect(() => gate.commit(again, 4)).toThrow("restarted since");
 expect(gate.take(3)).toBeUndefined(); // nothing committed
 const late = gate.arm(me, undefined, live());
 now += RESET_ARM_MS;
 expect(gate.busy).toBe(false);
 expect(() => gate.commit(late, 3)).toThrow("expired");
 const ok = gate.arm(me, undefined, live());
 gate.commit(ok, 3);
 expect(gate.take(3)).toEqual({ reason: undefined });
 expect(gate.busy).toBe(false);
 expect(gate.take(3)).toBeUndefined();
});
test("a reset is armed only when the bus answers in time, and by what holds then (J292)", async () => {
 const gone = new Error("agent-bus GET /lookup failed at /x:\nconnection refused");
 const sentence = (why: string) => `the bus cannot be used now (${why}), and a new conversation would have no bus tools; nothing was reset, try again once it is back`;
 for (const [what, ask, refusal] of [
  ["answers", async () => ({}), undefined],
  ["has no such record", async () => { throw new BusError(404, "no such record"); }, undefined],
  ["is gone", async () => { throw gone; }, sentence("agent-bus GET /lookup failed at /x: connection refused")],
  ["refuses", async () => { throw new BusError(503, "starting"); }, sentence("starting")],
  ["is silent", () => new Promise(() => {}), sentence("no answer within 0.05s")],
  ["answers too late", () => Bun.sleep(120), sentence("no answer within 0.05s")],
 ] as [string, (signal: AbortSignal) => Promise<unknown>, string | undefined][]) {
  const gate = new ResetGate(() => 0);
  let state = live(), aborted = false;
  const reset = () => armWithBus({ waitMs: 50, may: async () => gate.may(me, state), ask: signal => { signal.addEventListener("abort", () => { aborted = true; }); return ask(signal); }, arm: async () => gate.arm(me, "why", state) });
  if (refusal) await expect(reset(), what).rejects.toThrow(new Error(refusal));
  else expect(await reset(), what).toMatch(/^[0-9a-f-]{36}$/);
  await Bun.sleep(100); // the late answer is there by now
  expect([what, gate.busy, aborted]).toEqual([what, !refusal, true]);
 }
 // Who may not reset is refused before the bus is asked, as every ab-agy session is; what changed meanwhile counts.
 const gate = new ResetGate(() => 0);
 let state = live({ refusal: "ab-agy does not reset a session yet" }), asked = 0;
 const reset = (ask = async () => { asked++; }) => armWithBus({ may: async () => gate.may(me, state), ask, arm: async () => gate.arm(me, undefined, state) });
 await expect(reset()).rejects.toThrow("ab-agy does not reset");
 expect(asked).toBe(0);
 state = live();
 await expect(reset(async () => { state = live({ stopping: true }); })).rejects.toThrow("the launcher is stopping");
 expect(gate.busy).toBe(false);
});
test("a reset carries its account from the arm to the TUI that ends", () => {
 const gate = new ResetGate(() => 0);
 const id = gate.arm(me, "move", live(), 2);
 expect(gate.commit(id, 3)).toEqual({ generation: 3, reason: "move", account: 2 });
 expect(gate.take(3)).toEqual({ reason: "move", account: 2 });
 const plain = gate.arm(me, undefined, live());
 gate.commit(plain, 3);
 expect(gate.take(3)?.account).toBeUndefined();
});
test("a reset account is an integer from 1 to 5", () => {
 expect(resetAccount(undefined)).toBeUndefined();
 for (const n of [1, 2, 5]) expect(resetAccount(n)).toBe(n);
 for (const bad of [0, 6, -1, 2.5, NaN, Infinity, "2", null, true, [2]]) expect(() => resetAccount(bad)).toThrow("integer from 1 to 5");
});
test("an account home comes from the original home, never from a suffixed one", () => {
 const home = "/h";
 // ab-claude -4 on the default home: account 1 is the default again, with no CLAUDE_CONFIG_DIR.
 const plain = claudeHomes(undefined, 4, home);
 expect(plain).toEqual({ base: undefined, account: 4 });
 expect([1, 2, 5].map(n => claudeAccountDir(plain, n, home))).toEqual([undefined, "/h/.claude2", "/h/.claude5"]);
 // An inherited ~/.claude4 is the default home's account 4.
 const inherited = claudeHomes("/h/.claude4/", undefined, home);
 expect(inherited).toEqual({ base: undefined, account: 4 });
 expect([1, 2].map(n => claudeAccountDir(inherited, n, home))).toEqual([undefined, "/h/.claude2"]);
 // Another parent keeps its own original: the digit replaces the account's, never adds to it.
 const custom = claudeHomes("/x/.claude3", undefined, home);
 expect(custom).toEqual({ base: "/x/.claude", account: 3 });
 expect([1, 2].map(n => claudeAccountDir(custom, n, home))).toEqual(["/x/.claude", "/x/.claude2"]);
 // -N suffixes whatever home was set; that home is the original.
 const flagged = claudeHomes("/x/conf/", 2, home);
 expect(flagged).toEqual({ base: "/x/conf", account: 2 });
 expect([1, 3].map(n => claudeAccountDir(flagged, n, home))).toEqual(["/x/conf", "/x/conf3"]);
 expect(claudeHomes("/x/conf", undefined, home)).toEqual({ base: "/x/conf", account: 1 });
 expect(claudeHomes("/x/.claude1", undefined, home)).toEqual({ base: "/x/.claude1", account: 1 });
});
test("the scripts' account variables and the description suffix follow the account; anything else is kept", () => {
 expect(accountValue("claude-4", 2)).toBe("claude-2");
 expect(accountValue("claude-1", 5)).toBe("claude-5");
 for (const other of [undefined, "", "codex", "claude-6", "claude-4 ", "my claude-4"]) expect(accountValue(other, 2)).toBe(other);
 expect(accountDescription("realty worker 6 — implementation, account claude-4", 2)).toBe("realty worker 6 — implementation, account claude-2");
 expect(accountDescription("RG worker, account claude-1", 3)).toBe("RG worker, account claude-3");
 for (const other of [undefined, "", "my own purpose", "account claude-4", "x, account claude-4 ", "x, account claude-4, more", "x, account codex", "x, account claude-9"])
  expect(accountDescription(other, 2)).toBe(other);
});
test("a TUI that ends while armed drops the arm", () => {
 const gate = new ResetGate(() => 0);
 const id = gate.arm(me, undefined, live());
 expect(gate.take(3)).toBeUndefined();
 expect(() => gate.commit(id, 3)).toThrow("no such reset");
});
test("a reset reason is one bounded line without control or direction characters", () => {
 expect(resetReason(undefined)).toBeUndefined();
 expect(resetReason("  ")).toBeUndefined();
 expect(resetReason("a\x1b]0;evil\x07b\n\u202ec")).toBe("a ]0;evil b c");
 expect([...resetReason("é".repeat(500))!].length).toBe(RESET_REASON_MAX);
 expect(() => resetReason(7)).toThrow("string");
});
test("the control endpoint arms and commits a reset only with its control token and exact shapes", async () => {
 const calls: unknown[] = [];
 const control = serveControl(async () => "", undefined, undefined, undefined, undefined, {
  arm: async (caller, reason, account) => { calls.push({ caller, reason, ...(account !== undefined ? { account } : {}) }); if (caller.proof !== me.proof) throw new Error("only the session itself may reset it"); return "11111111-1111-4111-8111-111111111111"; },
  commit: async (id) => { calls.push({ commit: id }); },
 });
 const post = (body: unknown, auth = true) => fetch(control.env.AGENT_BUS_CONTROL_ADDR + "/reset", { method: "POST",
  headers: auth ? { authorization: `Bearer ${control.env.AGENT_BUS_CONTROL_TOKEN}` } : {}, body: JSON.stringify(body) });
 try {
  expect((await post({ ...me }, false)).status).toBe(401);
  expect((await post([1])).status).toBe(400);
  // A face from before the reset proof is told what to do, and its body arms nothing.
  for (const body of [{ name: me.name }, { name: me.name, token: "a-credential" }, { name: me.name, proof: 1 }]) {
   const old = await post(body), said = await old.text();
   expect([old.status, said.includes("end the session and start it again. A light session (AGENT_BUS_LIGHT=1) needs all light sessions of this user ended first, and then a minute's wait"), said.includes("a-credential")]).toEqual([400, true, false]);
  }
  expect((await post({ ...me, token: "a-credential" })).status).toBe(400);
  expect((await post({ commit: "not-an-id" })).status).toBe(400);
  expect((await post({ commit: "11111111-1111-4111-8111-111111111111", name: me.name })).status).toBe(400);
  expect(calls).toEqual([]);
  const refused = await post({ name: me.name, proof: "other" });
  expect([refused.status, await refused.text()]).toEqual([409, "only the session itself may reset it"]);
  const armed = await post({ ...me, reason: "new task\x1b[2J" });
  expect([armed.status, await armed.text()]).toEqual([200, "11111111-1111-4111-8111-111111111111"]);
  expect(calls[1]).toEqual({ caller: me, reason: "new task [2J" });
  expect((await post({ commit: "11111111-1111-4111-8111-111111111111" })).status).toBe(204);
  expect(calls[2]).toEqual({ commit: "11111111-1111-4111-8111-111111111111" });
  // An account reaches the arm as a number; a bad one or a field this launcher does not know arms nothing.
  for (const bad of [0, 6, 2.5, "2", null]) {
   const r = await post({ ...me, account: bad });
   expect([r.status, await r.text()]).toEqual([400, "account must be an integer from 1 to 5; nothing was reset"]);
  }
  const unknown = await post({ ...me, home: "/tmp/x" });
  expect([unknown.status, await unknown.text()]).toEqual([400, "this launcher does not take home in a reset; nothing was reset"]);
  expect(calls.length).toBe(3);
  expect((await post({ ...me, account: 2 })).status).toBe(200);
  expect(calls[3]).toEqual({ caller: me, reason: undefined, account: 2 });
 } finally { control.stop(); }
});
test("a reset drops the startup prompt and keeps every option with its values", () => {
 const claude = ["--session-id", "11111111-1111-4111-8111-111111111111", "--model", "opus", "read your role", "--allowedTools", "a,b",
  "--add-dir", "x", "y", "--verbose", "--settings", "{\"a\":1}", "--permission-mode", "auto", "--name=Worker", "--append-system-prompt", "-be brief"];
 expect(withoutPrompt("claude", claude)).toEqual(["--session-id", "11111111-1111-4111-8111-111111111111", "--model", "opus", "--allowedTools", "a,b",
  "--add-dir", "x", "y", "--verbose", "--settings", "{\"a\":1}", "--permission-mode", "auto", "--name=Worker", "--append-system-prompt", "-be brief"]);
 expect(withoutPrompt("claude", ["--resume", "id", "--", "--model", "prompt"])).toEqual(["--resume", "id"]);
 // The launcher's own channel option takes one value: the prompt after it is still the prompt.
 expect(withoutPrompt("claude", ["--channels", "plugin:agent-bus@agent-bus-local", "restart prompt"])).toEqual(["--channels", "plugin:agent-bus@agent-bus-local"]);
 expect(withoutPrompt("claude", ["--debug", "--verbose", "go"])).toEqual(["--debug", "--verbose"]);
 expect(withoutPrompt("codex", ["-m", "gpt", "-i", "a.png", "--search", "fix the bug"])).toEqual(["-m", "gpt", "-i", "a.png", "--search"]);
 // Codex would take a second argument after -i as an image too: it may be the prompt, so nothing is guessed.
 expect(() => withoutPrompt("codex", ["-i", "a.png", "fix the bug"])).toThrow("--image=<value>".replace("--image", "-i"));
 expect(withoutPrompt("opencode", ["--server", "http://x", "--session", "s", "--prompt", "hi", "--model", "m", "--prompt=again"]))
  .toEqual(["--server", "http://x", "--session", "s", "--model", "m"]);
 expect(withoutPrompt("claude", ["--future-flag=1", "--future-switch"])).toEqual(["--future-flag=1", "--future-switch"]);
 let refusal = "";
 try { withoutPrompt("claude", ["--future-flag", "secret value or prompt"]); } catch (e) { refusal = String(e); }
 expect(refusal).toContain("--future-flag=<value>");
 expect(refusal).not.toContain("secret"); // the argument itself is never echoed
});

test("OpenCode 2.6.3 short prompts never reach the next session", () => {
 const keep = ["--server", "http://x", "--session", "s", "--auto"];
 for (const prompt of ["-p", "-cp"]) {
  expect(withoutPrompt("opencode", [...keep, prompt, "hello"])).toEqual(keep);
  expect(withoutPrompt("opencode", [prompt + "=hello", ...keep])).toEqual(keep);
  expect(withoutPrompt("opencode", [prompt, "--print-logs", ...keep])).toEqual(keep);
 }
 expect(withoutPrompt("opencode", ["--session", "-p", "--auto"])).toEqual(["--session", "-p", "--auto"]);
});

// A fake App Server: thread/read answers what state() says; every request is recorded.
function fakeCodex(state: (seen: string[]) => unknown) {
 const seen: string[] = [];
 const server = Bun.serve({ port: 0, hostname: "127.0.0.1",
  fetch: (req, s) => (s.upgrade(req) ? undefined : new Response("no", { status: 400 })),
  websocket: { message(ws, raw) {
   const m = JSON.parse(String(raw));
   if (m.id === undefined) return;
   seen.push(m.method === "turn/interrupt" ? `interrupt ${m.params.threadId} ${m.params.turnId}` : m.params?.includeTurns ? "full history" : m.method);
   const now = state(seen) as { status?: unknown; turns: unknown[] };
   const result = m.method === "thread/read" ? { thread: { id: m.params.threadId, ...(now.status ? { status: now.status } : {}) } }
    : m.method === "thread/turns/list" ? { data: now.turns } : {};
   ws.send(JSON.stringify({ jsonrpc: "2.0", id: m.id, result }));
  } } });
 return { url: `ws://127.0.0.1:${server.port}`, seen, stop: () => server.stop(true) };
}
test("a reset interrupts the retired Codex thread's running turn and waits until the thread is idle", async () => {
 const f = fakeCodex(seen => seen.some(m => m.startsWith("interrupt"))
  ? { status: { type: "idle" }, turns: [{ id: "u1", status: "interrupted" }] }
  : { status: { type: "active", activeFlags: [] }, turns: [{ id: "u1", status: "inProgress" }] });
 const c = new Codex("/tmp", () => {}, f.url, "t");
 try {
  await c.start();
  await c.quiesce("old-thread", 2000);
  expect(f.seen.filter(m => m.startsWith("interrupt"))).toEqual(["interrupt old-thread u1"]);
  expect(f.seen).not.toContain("full history");
 } finally { c.stop(); f.stop(); }
});
test("a Codex thread that cannot be shown idle fails the reset closed", async () => {
 for (const state of [
  { status: { type: "active", activeFlags: [] }, turns: [{ id: "u1", status: "inProgress" }] }, // interrupt ignored
  { turns: [] }, // no status: unknown is not idle
  { status: { type: "active", activeFlags: [] }, turns: [] }, // active with no turn to interrupt
  { status: { type: "systemError" }, turns: [] }, // broken is not idle
 ]) {
  const f = fakeCodex(() => state);
  const c = new Codex("/tmp", () => {}, f.url, "t");
  try {
   await c.start();
   await expect(c.quiesce("old-thread", 300)).rejects.toThrow("did not stop");
   expect(f.seen.filter(m => m.startsWith("interrupt")).length).toBe(state.turns.length); // each running turn asked once
  } finally { c.stop(); f.stop(); }
 }
});
test("a reset interrupts the retired OpenCode session without resuming it, and needs the server to say idle", async () => {
 for (const wait of [204, 503]) {
  const seen: string[] = [];
  const server = Bun.serve({ port: 0, hostname: "127.0.0.1", fetch(req) {
   const url = new URL(req.url);
   seen.push(`${req.method} ${url.pathname}${url.search}`);
   return new Response(null, { status: url.pathname.endsWith("/wait") ? wait : 204 });
  } });
  const o = new Opencode("/tmp", () => {}, `http://127.0.0.1:${server.port}`, "pw");
  try {
   const done = o.quiesce("old-session", 1000);
   if (wait === 204) await done; else await expect(done).rejects.toThrow("503");
   expect(seen).toEqual(["POST /api/session/old-session/interrupt?resume=false", "POST /api/experimental/session/old-session/wait"]);
  } finally { server.stop(true); }
 }
});
