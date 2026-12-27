import { afterAll, afterEach, expect, test } from "bun:test";
import {spawnSync} from "node:child_process";
import { Client } from "@modelcontextprotocol/sdk/client/index.js";
import { StdioClientTransport } from "@modelcontextprotocol/sdk/client/stdio.js";
import { mkdirSync, mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { join, resolve } from "node:path";
import { answerChecks } from "./answer-warning.ts";
import { startTime } from "./face-mark.ts";
import { faceCommand, leftBehind, LIGHT, noted, settle } from "./face-under-test.ts";
import { CATALOGUE, EXAMPLES, lightCatalogue, lightExamples, lightSessionExamples, SESSION_EXAMPLES } from "./light-catalogue.ts";
import { Pending, drain, lines } from "./rpc.ts";
import { LABEL_GRAPHEMES, LABEL_UNITS, cleanLabel } from "../launchers/terminal.ts";

// Scratch lives in the repository's untracked tmp/, which a fresh checkout
// lacks: make it once, before any test, not in whichever test runs first.
mkdirSync(resolve(import.meta.dir, "../../tmp"), { recursive: true });

// The face's tools against a fake daemon: what it asks the daemon is the
// claim, so every check reads the request the daemon saw, not the face's word.
type Handler = (req: Request, url: URL) => Response | Promise<Response>;
const cleanup: (() => unknown)[] = [];
afterEach(async () => {
  const errors: unknown[] = [];
  for (const f of cleanup.splice(0).reverse()) {
    try { await f(); } catch (error) { errors.push(error); }
  }
  if (errors.length === 1) throw errors[0];
  if (errors.length > 1) throw new AggregateError(errors, "face cleanup failed");
});
if (LIGHT) afterAll(() => {
  const { left, stopped } = leftBehind();
  expect(left).toEqual([]);
  expect(stopped).toBeGreaterThan(0); // or nothing was found to stop, and nothing was looked at
});

// As long as a real one: the light client keeps nothing of a session that holds its token.
const TOKEN = "scratch-token-of-one-face";
const whose = (req: Request) => req.headers.get("x-agent-bus-token") === "fork-token" ? "#face.job@test" : "#face@test";

/** A check that both faces must pass. */
const both = test;
/** One that is about today's face alone, and why. */
const today = (why: string, name: string, run: () => void | Promise<unknown>, limit?: number) => LIGHT ? test.skip(`${name} (today's face only: ${why})`, run) : test(name, run, limit);

test("every check here says which faces it is for", async () => {
  expect((await Bun.file(import.meta.path).text()).match(/^ *test\(.*/gm)).toEqual(['test("every check here says which faces it is for", async () => {']);
});

async function face(route: Handler, env: Record<string, string> = {}, more?: (port: number) => Record<string, string>, identity: object = {protocol:1,protocol_min:1}) {
  const daemon = Bun.serve({ port: 0, hostname: "127.0.0.1", fetch: (req) => {
    const url = new URL(req.url);
    if (url.pathname === "/identity") return Response.json(identity);
    if (url.pathname === "/status" && LIGHT) return Response.json({ you: whose(req) }); // its proof of the name
    if (url.pathname === "/ls") return Response.json([]);
    if (url.pathname === "/register") return Response.json({ name: "#face@test", kind: "agent", owner: "o" });
    return route(req, url);
  } });
  cleanup.push(() => daemon.stop(true));
  const stderr: string[] = [];
  const how = faceCommand({ PATH: process.env.PATH ?? "", AGENT_BUS_ADDR: `http://127.0.0.1:${daemon.port}`, AGENT_BUS_TOKEN: TOKEN, AGENT_BUS_NAME: "#face@test", AGENT_BUS_PUSH_FIRST_READ_MS: "0", ...env, ...more?.(daemon.port!) });
  cleanup.push(how.end);
  const transport = new StdioClientTransport({ command: how.command, args: how.args, env: how.env, stderr: "pipe" });
  transport.stderr?.on("data", (d) => stderr.push(String(d)));
  const client = new Client({ name: "face-test", version: "1" });
  const notifications: any[] = [];
  client.fallbackNotificationHandler = async n => { notifications.push(n); };
  await client.connect(transport);
  cleanup.push(() => client.close());
  const call = async (name: string, args: Record<string, unknown>, signal?: AbortSignal) => {
    const r = await client.callTool({ name, arguments: args }, undefined, signal ? { signal } : undefined) as { content: { text: string }[]; isError?: boolean };
    return { text: r.content.map((c) => c.text).join("\n"), blocks: r.content.map((c) => c.text), isError: !!r.isError };
  };
  return { call, client, stderr, notifications, pid: transport.pid };
}

const secondReader = () => Response.json({ error: "inbox already has a reader", kind: "second-reader" }, { status: 409 });

const message = { message_id: "m1", from: "#peer@test", to: "#face@test", body: "queued-body", at: "2026-10-17T00:00:00Z" };

both("ab_consume asks the daemon with wait 0s, and gets what is queued", async () => {
  const waits: (string | null)[] = [];
  const { call } = await face((req, url) => {
    if (url.pathname !== "/consume") return new Response("no", { status: 404 });
    waits.push(url.searchParams.get("wait"));
    return Response.json(message);
  });
  const got = await call("ab_consume", { wait: "0s", topic: "t" });
  expect(waits).toEqual(["0s"]);
  expect(got.text).toContain("queued-body");
});

both("ab_consume passes a wait that is no duration to the daemon, which refuses it", async () => {
  const waits: (string | null)[] = [];
  const { call } = await face((_req, url) => {
    waits.push(url.searchParams.get("wait"));
    return url.searchParams.get("wait") === "2" ? new Response("wait is not a duration", { status: 400 }) : new Response(null, { status: 204 });
  });
  const got = await call("ab_consume", { wait: "2", topic: "t" });
  expect(waits).toEqual(["2"]);
  expect(got.isError).toBe(true);
  expect(got.text).toContain("bus said 400");
});

both("a cancelled ab_lock wait ends the daemon's request", async () => {
  let opened = false, aborted = false;
  const { call } = await face(async (req, url) => {
    if (url.pathname !== "/lock") return new Response("no", { status: 404 });
    opened = true;
    // The daemon parks a lock wait on the request: only the request ending lets it go.
    await new Promise<void>((r) => req.signal.addEventListener("abort", () => { aborted = true; r(); }, { once: true }));
    return new Response(null, { status: 204 });
  });
  const stop = new AbortController();
  const pending = call("ab_lock", { record: "r@test", name: "n", ttl: "30s", wait: "30s" }, stop.signal).catch(() => "cancelled");
  for (let i = 0; i < 100 && !opened; i++) await Bun.sleep(20);
  expect(opened).toBe(true);
  stop.abort();
  await pending;
  for (let i = 0; i < 100 && !aborted; i++) await Bun.sleep(20);
  expect(aborted).toBe(true);
});

both("ab_lock waits as long as its schema says when no wait is given", async () => {
  let waited: string | null = "no request";
  const { call, client } = await face((_req, url) => {
    if (url.pathname !== "/lock") return new Response("no", { status: 404 });
    waited = url.searchParams.get("wait");
    return new Response(null, { status: 204 });
  });
  const tool = (await client.listTools()).tools.find((t) => t.name === "ab_lock")!;
  const wait = String((tool.inputSchema.properties as any).wait.description);
  const said = /the default is (\S+)/.exec(wait);
  expect(said).not.toBeNull();
  // The daemon refuses more than 60s (maxLockWait), so the example is one that it takes.
  expect(wait).toContain("at most 60s");
  expect(Number(/like (\d+)s;/.exec(wait)?.[1])).toBeLessThanOrEqual(60);
  await call("ab_lock", { record: "r@test", name: "n", ttl: "30s" });
  // The number a caller reads in the schema is the one the handler sends.
  expect(waited).toBe(said![1]);
  // Its owning place is the schema: the tool's own text does not give a second copy of it.
  expect(String(tool.description)).not.toContain(said![1]);
});

both("ab_kv_get answers an int past 2^53 exactly", async () => {
  const { call } = await face((_req, url) => url.pathname === "/kv"
    ? new Response('{"record":"r@test","name":"n","kind":"int","value":9007199254740993}', { headers: { "content-type": "application/json" } })
    : new Response("no", { status: 404 }));
  const got = await call("ab_kv_get", { record: "r@test", name: "n", kind: "int" });
  expect(got.text).toContain('"value":9007199254740993');
});

const SCHEDULE_TOOLS = ["ab_schedule_add", "ab_schedule_delete", "ab_schedule_disable", "ab_schedule_edit", "ab_schedule_enable", "ab_schedule_get", "ab_schedule_list", "ab_schedule_run"];

both("the schedule tools are the CLI's eight verbs, each on its own route", async () => {
  const seen: string[] = [];
  const { call, client } = await face(async (req, url) => {
    if (!url.pathname.startsWith("/schedule")) return new Response("no", { status: 404 });
    seen.push(`${req.method} ${url.pathname}${url.search}`);
    return Response.json({});
  });
  const names = (await client.listTools()).tools.map((t) => t.name).filter((n) => n.startsWith("ab_schedule_")).sort();
  expect(names).toEqual(SCHEDULE_TOOLS);
  for (const verb of ["enable", "disable", "run", "delete"]) await call(`ab_schedule_${verb}`, { id: "s1" });
  await call("ab_schedule_get", { id: "s 1" });
  await call("ab_schedule_list", {});
  await call("ab_schedule_list", { record: "#r@test" });
  expect(seen).toEqual(["POST /schedule/enable", "POST /schedule/disable", "POST /schedule/run", "POST /schedule/delete",
    "GET /schedule?id=s+1", "GET /schedule/list", "GET /schedule/list?record=%23r%40test"]);
});

both("ab_schedule_add sends only the fields given, and ab_schedule_edit names the id", async () => {
  const bodies: Record<string, unknown>[] = [];
  const { call } = await face(async (req, url) => {
    if (url.pathname !== "/schedule/add" && url.pathname !== "/schedule/edit") return new Response("no", { status: 404 });
    bodies.push(await req.json() as Record<string, unknown>);
    return Response.json({ schedule: { id: "s1", kind: "recurring" }, warning: "" });
  });
  const got = await call("ab_schedule_add", { record: "r@test", expr: "*/5 * * * *", target: "#t@test", body: "tick", max_runs: 3, disabled: true });
  expect(got.isError).toBe(false);
  expect(got.text).toContain('"id":"s1"');
  await call("ab_schedule_edit", { id: "s1", in: "90s", target: "#t@test", body: "once" });
  expect(bodies).toEqual([
    { record: "r@test", expr: "*/5 * * * *", target: "#t@test", body: "tick", max_runs: 3, disabled: true },
    { id: "s1", in: "90s", target: "#t@test", body: "once" },
  ]);
});

both("a schedule refusal passes through with the daemon's status and words", async () => {
  const { call } = await face(() => Response.json({ error: "over the cap: 100 recurring schedules per record", kind: "malformed" }, { status: 413 }));
  const got = await call("ab_schedule_add", { record: "r@test", expr: "* * * * *", target: "#t@test", body: "x" });
  expect(got.isError).toBe(true);
  expect(got.text).toContain("bus said 413");
  expect(got.text).toContain("over the cap: 100 recurring schedules per record");
});

// A Codex push loop whose app-server went away must not take another message:
// it is consumed and then lost when the delivery fails.
today("Codex", "codex push stops reading when the app-server connection drops", async () => {
  const ws = Bun.serve({
    port: 0, hostname: "127.0.0.1",
    fetch: (req, s) => (s.upgrade(req) ? undefined : new Response("no", { status: 400 })),
    websocket: { message(sock, raw) {
      const m = JSON.parse(String(raw));
      if (m.id === undefined) return;
      sock.send(JSON.stringify({ jsonrpc: "2.0", id: m.id, result: {} }));
      if (m.method === "initialize") setTimeout(() => sock.close(), 100);
    } },
  });
  cleanup.push(() => ws.stop(true));
  let consumes = 0, handed = 0;
  const { stderr } = await face(async (req, url) => {
    if (url.pathname !== "/consume") return new Response("no", { status: 404 });
    consumes++;
    await Bun.sleep(400);
    if (req.signal.aborted) return new Response(null, { status: 204 });
    handed++;
    return Response.json({ ...message, message_id: `m${handed}` });
  }, { AGENT_BUS_PUSH: "codex", AGENT_BUS_CODEX_WS: `ws://127.0.0.1:${ws.port}` });
  await Bun.sleep(1500);
  expect(consumes).toBeGreaterThan(0);
  expect(stderr.join("")).toContain("codex: the shared app-server closed the connection");
  expect(handed).toBe(0);
});

// A plain `claude` in a directory an ab-claude session once used starts the
// local-scope channel entry with no session and no token: the face leaves at
// once, exit 0 with one line, never dying with "set AGENT_BUS_TOKEN" (J2).
both("with no launcher session and no token the face exits quietly", async () => {
  const env = Object.fromEntries(Object.entries(process.env).filter(([k]) => !k.startsWith("AGENT_BUS_")));
  const start = LIGHT ? [process.env.AB_FACE_PROGRAM!, "connector", "--dir=/nonexistent/client"] : ["bun", "server.ts"];
  const p = Bun.spawn(start, { cwd: import.meta.dir, env, stdin: "pipe", stdout: "pipe", stderr: "pipe" });
  const code = await Promise.race([p.exited, Bun.sleep(10_000).then(() => { p.kill(); return -1; })]);
  expect(code).toBe(0);
  expect(await new Response(p.stderr).text()).toContain("no launcher session and no token here; nothing to serve");
});

today("the launcher alone registers a light session", "MCP registration keeps the record purpose instead of stale inherited metadata", async () => {
  const registered: Record<string, unknown>[] = [];
  const daemon = Bun.serve({ port: 0, hostname: "127.0.0.1", fetch: async (req) => {
    const path = new URL(req.url).pathname;
    if (path === "/identity") return Response.json({protocol:1,protocol_min:1});
    if (path === "/ls") return Response.json([{ name: "#face@test", kind: "agent", descr: "Web-edited purpose", tags: ["review", "billing"], allow: ["@owner"] }]);
    if (path === "/register") { const body = await req.json() as Record<string, unknown>; registered.push(body); return Response.json(body); }
    return new Response("no", { status: 404 });
  } });
  cleanup.push(() => daemon.stop(true));
  const transport = new StdioClientTransport({ command: process.execPath, args: [`${import.meta.dir}/server.ts`], stderr: "ignore",
    env: { PATH: process.env.PATH ?? "", AGENT_BUS_ADDR: `http://127.0.0.1:${daemon.port}`, AGENT_BUS_TOKEN: TOKEN, AGENT_BUS_NAME: "#face@test", AGENT_BUS_DESCR: "Old inherited purpose", AGENT_BUS_RUNTIME: "codex" },
  });
  const client = new Client({ name: "purpose-test", version: "1" });
  cleanup.push(() => client.close());
  await client.connect(transport);
  expect(registered).toHaveLength(1);
  expect(registered[0]?.name).toBe("#face@test");
  expect(registered[0]?.descr).toBe("Web-edited purpose");
  expect(registered[0]?.tags).toEqual(["ai-cli", "billing", "codex", "review"]);
});


both("session asks are answered by the face without entering the model push channel", async () => {
  const asks=["help","help-json","help-config","help-secret","mcp","status","not-a-known-ask"];
  const incoming=asks.map((ask,i)=>({...message,message_id:`ask-${i}`,body:"",ask,topic:"description",tag:`q${i}`,
    ...(i===1?{reply_to:{name:"#viewer@test",topic:"web",tag:"metadata"}}:{})}));
  incoming.push({...message,message_id:"ordinary"} as any);
  const replies:any[]=[];
  let done!:()=>void; const delivered=new Promise<void>(r=>done=r);
  const {notifications}=await face(async(req,url)=>{
    if(url.pathname==="/lookup") return Response.json({name:"#face@test",kind:"agent",descr:"Review the bus",tags:["claude","ai-cli","review"]});
    if(url.pathname==="/send") {const reply=await req.json() as Record<string,unknown>;replies.push(reply);return Response.json({...reply,...message});}
    if(url.pathname==="/consume") {
      const e=incoming.shift();if(e)return Response.json(e);
      done();await new Promise<void>(resolve=>req.signal.addEventListener("abort",()=>resolve(),{once:true}));
      return new Response(null,{status:204});
    }
    return new Response("no",{status:404});
  },{AGENT_BUS_PUSH:"claude",AGENT_BUS_RUNTIME:"claude",AGENT_BUS_CWD:"/work/review"});
  expect(await Promise.race([delivered.then(()=>true),settle(1000).then(()=>false)])).toBe(true);
  expect(replies).toHaveLength(7);
  for(let i=0;i<asks.length;i++) expect(replies[i].re).toBe(`ask-${i}`);
  expect(replies[0]).toMatchObject({to:"#peer@test",topic:"description",tag:"q0"});
  expect(replies[0].body).toContain("AI CLI session; talk to it in plain text");
  expect(replies[0].body).toContain("\nAsks: help-config, help-secret, help-json, mcp, image");
  const data=JSON.parse(replies[1].body);
  expect(data).toMatchObject({description:expect.stringContaining("Review the bus"),runtime:"claude",cwd:"/work/review",tags:["claude","ai-cli","review"],methods:{},config:{},secrets:[],asks:["help","help-config","help-secret","help-json","mcp","image"]});
  expect(replies[1]).toMatchObject({to:"#viewer@test",topic:"web",tag:"metadata"});
  expect(replies[2].body).toBe("none");expect(replies[3].body).toBe("none");
  expect(JSON.parse(replies[4].body)).toEqual({tools:[]});
  expect(replies[5].body).toBe("unsupported: status");
  expect(replies[6].body).toBe("unsupported: not-a-known-ask");
  for(let i=0;i<100&&!notifications.length;i++)await Bun.sleep(2);
  expect(notifications).toHaveLength(1);
  expect(notifications[0].params.meta.message_id).toBe("ordinary");
});


today("pull mode", "pull mode answers its own asks while a foreign inbox remains untouched", async () => {
  let own=0;const replies:any[]=[];
  const {call}=await face(async(req,url)=>{
    if(url.pathname==="/lookup")return Response.json({descr:"Pull session",tags:[]});
    if(url.pathname==="/send"){const reply=await req.json() as Record<string,unknown>;replies.push(reply);return Response.json({...message,...reply});}
    if(url.pathname==="/consume")return Response.json(url.searchParams.has("inbox")
      ? {...message,to:"#other@test",ask:"help",body:""}
      : ++own===1?{...message,message_id:"own-help",ask:"help-json",body:""}:message);
    return new Response("no",{status:404});
  });
  const got=await call("ab_consume",{wait:"1s"});
  expect(got.text).toContain("queued-body");expect(replies).toHaveLength(1);
  expect(replies[0].re).toBe("own-help");
  const other=await call("ab_consume",{inbox:"#other@test",wait:"0s"});
  expect(other.text).toContain("ask: help");expect(replies).toHaveLength(1);
});

// J14: a second session under a live name used to start, log the refusal to
// stderr, and then answer every tool as if its replies would arrive.
both("a face refused as a second reader says so in every tool result", async () => {
  const { call } = await face((_req, url) =>
    url.pathname === "/consume" ? secondReader() : new Response("no", { status: 404 }), { AGENT_BUS_PUSH: "claude" });
  await settle(400); // the push loop's first consume
  for (const tool of ["ab_ls", "ab_send"]) {
    const got = await call(tool, tool === "ab_send" ? { to: "#peer@test", text: "x" } : {});
    expect(got.isError).toBe(true);
    expect(got.text).toContain("#face@test is already read by another session");
    expect(got.text).toContain("--take-over");
  }
});

both("a face that holds its name serves its tools", async () => {
  const { call } = await face((_req, url) =>
    url.pathname === "/consume" ? new Response(null, { status: 204 }) : new Response("no", { status: 404 }), { AGENT_BUS_PUSH: "claude" });
  await settle(400);
  expect((await call("ab_ls", {})).isError).toBe(false);
});

// A launcher's run directories, as the face sees them: <runs>/<run>/bus-env.json.
function runs(name: string, ...extra: { run: string; name: string }[]) {
  const root = mkdtempSync(join(resolve(import.meta.dir, "../../tmp"), "face-runs-"));
  cleanup.push(() => rmSync(root, { recursive: true, force: true }));
  const make = (run: string, who: string, env: Record<string, string> = {}) => {
    mkdirSync(join(root, run), { recursive: true, mode: 0o700 });
    const file = join(root, run, "bus-env.json");
    writeFileSync(file, JSON.stringify({ AGENT_BUS_NAME: who, AGENT_BUS_TOKEN: TOKEN, ...env }), { mode: 0o600 });
    return file;
  };
  return { root, make, mine: (env: Record<string, string> = {}) => make("claude-mine", name, env) };
}

// RD129 takeover: an explicit --take-over face asks the live holder to let go,
// then reads. The holder here is a real process with a verified mark, so the
// signal's effect (SIGUSR2 ends it) is what the check watches.
both("a --take-over face evicts the verified holder and then reads the name", async () => {
  const r = runs("#face@test");
  const holder = Bun.spawn(["sleep", "30"]);
  cleanup.push(() => holder.kill());
  r.make("claude-theirs", "#face@test");
  writeFileSync(join(r.root, "claude-theirs", `face-${holder.pid}`), startTime(holder.pid), { mode: 0o600 });
  let held = true, consumes = 0;
  const got = await face((_req, url) => {
    if (url.pathname !== "/consume") return new Response("no", { status: 404 });
    consumes++;
    if (held && holder.exitCode === null && holder.signalCode === null) return secondReader();
    held = false;
    return new Response(null, { status: 204 });
  }, { AGENT_BUS_PUSH: "claude", AGENT_BUS_TAKEOVER: "1" }, () => ({ AGENT_BUS_SESSION_FILE: r.mine({ AGENT_BUS_PUSH: "claude", AGENT_BUS_TAKEOVER: "1" }) }));
  expect(await Promise.race([holder.exited, Bun.sleep(4000).then(() => "alive")])).not.toBe("alive");
  await settle(500);
  expect(consumes).toBeGreaterThan(1);
  expect((await got.call("ab_ls", {})).isError).toBe(false);
  if (!LIGHT) expect(got.stderr.join("")).toContain(`asked face pid ${holder.pid} to let go`);
});

// J254: the session's own launcher wrote that the name went to another session. That is final, whatever this face was
// started with, and in every new face of the session (an /mcp reconnect).
for (const from of ["the start", "the signal"] as const) both(`a face whose name is lost from ${from} on never reads it, also with --take-over and after a daemon restart`, async () => {
  const r = runs("#face@test"), env = { AGENT_BUS_PUSH: "claude", AGENT_BUS_TAKEOVER: "1", AGENT_BUS_PUSH_RECHECK_MS: "100", AGENT_BUS_PUSH_BACKOFF_MS: "50" };
  let consumes = 0, down = false;
  let port = 0;
  const write = (lost: boolean) => r.mine({ ...env, AGENT_BUS_ADDR: `http://127.0.0.1:${port}`, ...(lost ? { AGENT_BUS_LOST: "1" } : {}) });
  const got = await face((_req, url) => {
    if (url.pathname !== "/consume") return new Response("no", { status: 404 });
    consumes++;
    // The first read is still open when the signal comes: a taker that has not read yet ignores another face's, not its launcher's.
    return down ? new Response("restarting", { status: 503 }) : Bun.sleep(consumes === 1 ? 800 : 50).then(() => new Response(null, { status: 204 }));
  }, env, p => { port = p; return { AGENT_BUS_SESSION_FILE: write(from === "the start") }; }).catch(e => { if (LIGHT && from === "the start" && String(e).includes("taken over")) return undefined; throw e; });
  if (!got) { expect(consumes).toBe(0); return; } // the light client's connector already says it to the handshake
  if (from === "the signal") {
    for (let i = 0; i < 200 && !consumes; i++) await Bun.sleep(20);
    expect(consumes).toBeGreaterThan(0);
    write(true);
    process.kill(got.pid!, "SIGUSR2");
    await settle(500);
  }
  const before = consumes;
  down = true; await settle(400); down = false; await settle(800);
  const said = await got.call("ab_ls", {});
  expect(said.isError).toBe(true);
  expect(said.text).toContain("#face@test was taken over by another session");
  expect(consumes).toBe(before);
  if (from === "the start") expect(consumes).toBe(0);
}, 30_000);

both("a face without --take-over leaves the holder alone and names it", async () => {
  const r = runs("#face@test");
  const holder = Bun.spawn(["sleep", "30"]);
  cleanup.push(() => holder.kill());
  r.make("claude-theirs", "#face@test");
  writeFileSync(join(r.root, "claude-theirs", `face-${holder.pid}`), startTime(holder.pid), { mode: 0o600 });
  const got = await face((_req, url) => url.pathname === "/consume" ? secondReader() : new Response("no", { status: 404 }),
    { AGENT_BUS_PUSH: "claude" }, () => ({ AGENT_BUS_SESSION_FILE: r.mine({ AGENT_BUS_PUSH: "claude" }) }));
  await settle(600);
  const said = await got.call("ab_ls", {});
  expect(said.isError).toBe(true);
  expect(said.text).toContain(LIGHT ? "--take-over" : `face pid ${holder.pid}`); // the holder is named, not just "refused"
  expect(holder.exitCode).toBeNull();
});

// The holder side: told to let go, it says so in every tool result and, being
// idle, in one notice; it does not read again.
both("a holder told to let go says so and stops reading", async () => {
  let consumes = 0;
  const got = await face((_req, url) => {
    if (url.pathname !== "/consume") return new Response("no", { status: 404 });
    consumes++;
    return new Promise<Response>(r => setTimeout(() => r(new Response(null, { status: 204 })), 150));
  }, { AGENT_BUS_PUSH: "claude" });
  await settle(400);
  expect((await got.call("ab_ls", {})).isError).toBe(false);
  process.kill(got.pid!, "SIGUSR2");
  await settle(600);
  const after = consumes;
  const said = await got.call("ab_ls", {});
  expect(said.isError).toBe(true);
  expect(said.text).toContain("taken over by another session");
  await settle(500);
  expect(consumes).toBe(after); // no reads after the let-go
  expect(JSON.stringify(got.notifications)).toContain("taken over");
});

// A fork: the runtime's session id differs from the one the launcher bound AND
// the name is held. Only then does the face ask the launcher for a name.
function control(answer: () => Response) {
  const asked: string[] = [];
  const srv = Bun.serve({ port: 0, hostname: "127.0.0.1", fetch: async req => {
    asked.push(`${new URL(req.url).pathname} ${req.headers.get("authorization")} ${await req.text()}`);
    return answer();
  } });
  cleanup.push(() => srv.stop(true));
  return { asked, addr: `http://127.0.0.1:${srv.port}` };
}
const FORK = "11111111-1111-1111-1111-111111111111", BOUND = "22222222-2222-2222-2222-222222222222";

both("a fork refused its parent's name asks the launcher for its own and reads under it", async () => {
  const r = runs("#face@test");
  const ctl = control(() => new Response("#face.job@test"));
  const seen: string[] = [];
  const got = await face((req, url) => {
    if (url.pathname !== "/consume") return new Response("no", { status: 404 });
    const who = req.headers.get("x-agent-bus-token") ?? "";
    seen.push(who);
    return who.endsWith("fork-token") ? new Response(null, { status: 204 }) : secondReader();
  }, { AGENT_BUS_PUSH: "claude", CLAUDE_CODE_SESSION_ID: FORK }, () => {
    const file = r.mine({ AGENT_BUS_PUSH: "claude", AGENT_BUS_SESSION_ID: BOUND, AGENT_BUS_CONTROL_ADDR: ctl.addr, AGENT_BUS_CONTROL_TOKEN: "ctl" });
    writeFileSync(join(r.root, "claude-mine", `fork-${FORK}.json`), JSON.stringify({ AGENT_BUS_NAME: "#face.job@test", AGENT_BUS_TOKEN: "fork-token", AGENT_BUS_PUSH: "claude" }));
    return { AGENT_BUS_SESSION_FILE: file, AGENT_BUS_SESSION_ID: BOUND, AGENT_BUS_CONTROL_ADDR: ctl.addr, AGENT_BUS_CONTROL_TOKEN: "ctl" };
  });
  await settle(800);
  if (LIGHT) await settle(0); // it starts anew under its own name
  expect(ctl.asked).toEqual([`/fork Bearer ctl {"id":"${FORK}"}`]);
  expect(seen.some(a => a.endsWith("fork-token"))).toBe(true); // reads under the derived credential
  expect((await got.call("ab_ls", {})).isError).toBe(false);
  if (!LIGHT) expect(got.stderr.join("")).toContain("this fork is #face.job@test");
});

// A fork's face runs beside its parent's, in the parent's run directory. Whoever takes a name over reaches the
// faces that read that name and no other.
async function forkBeside(r: ReturnType<typeof runs>, env: Record<string, string> = {}) {
  const ctl = control(() => new Response("#face.job@test"));
  const got = await face((req, url) => {
    if (url.pathname !== "/consume") return new Response("no", { status: 404 });
    return req.headers.get("x-agent-bus-token")?.endsWith("fork-token") ? new Response(null, { status: 204 }) : secondReader();
  }, { AGENT_BUS_PUSH: "claude", CLAUDE_CODE_SESSION_ID: FORK, ...env }, () => {
    const parent = { AGENT_BUS_PUSH: "claude", AGENT_BUS_SESSION_ID: BOUND, AGENT_BUS_CONTROL_ADDR: ctl.addr, AGENT_BUS_CONTROL_TOKEN: "ctl", ...env };
    const file = r.make("claude-parent", "#face@test", parent);
    writeFileSync(join(r.root, "claude-parent", `fork-${FORK}.json`), JSON.stringify({ AGENT_BUS_NAME: "#face.job@test", AGENT_BUS_TOKEN: "fork-token", AGENT_BUS_PUSH: "claude" }));
    return { AGENT_BUS_SESSION_FILE: file, ...parent };
  });
  for (let i = 0; i < 100 && !got.stderr.join("").includes("this fork is"); i++) await Bun.sleep(20);
  expect((await got.call("ab_ls", {})).isError).toBe(false);
  return got;
}
async function taker(r: ReturnType<typeof runs>, name: string) {
  let asked = 0;
  const env = { AGENT_BUS_PUSH: "claude", AGENT_BUS_TAKEOVER: "1" };
  const got = await face((_req, url) => url.pathname === "/consume" ? asked++ ? new Response(null, { status: 204 }) : secondReader() : new Response("no", { status: 404 }),
    env, () => ({ AGENT_BUS_SESSION_FILE: r.make("claude-taker", name, env) }));
  for (let i = 0; i < 100 && !got.stderr.join("").includes("takeover:"); i++) await Bun.sleep(20);
  await Bun.sleep(200);
  return got;
}

today("real faces of both kinds do this in lightclient/app/together_test.go", "taking a name over leaves that session's forks alone", async () => {
  const r = runs("#face@test");
  const fork = await forkBeside(r);
  const parent = Bun.spawn(["sleep", "30"]);
  cleanup.push(() => parent.kill());
  writeFileSync(join(r.root, "claude-parent", `face-${parent.pid}`), startTime(parent.pid));
  const got = await taker(r, "#face@test");
  expect(got.stderr.join("")).toContain(`asked face pid ${parent.pid} to let go of #face@test`);
  const said = await fork.call("ab_ls", {});
  expect(said.isError).toBe(false);
  expect(JSON.stringify(fork.notifications)).not.toContain("taken over");
}, 15_000);

for (const [what, env] of [["", {}], [" of a session started with --take-over", { AGENT_BUS_TAKEOVER: "1" }]] as const)
  today("real faces of both kinds do this in lightclient/app/together_test.go", `a fork${what} lets go of its own name when that is taken over`, async () => {
    const r = runs("#face@test");
    const fork = await forkBeside(r, env);
    const got = await taker(r, "#face.job@test");
    expect(got.stderr.join("")).toContain(`asked face pid ${fork.pid} to let go of #face.job@test`);
    const said = await fork.call("ab_ls", {});
    expect(said.isError).toBe(true);
    expect(said.text).toContain("#face.job@test was taken over by another session");
  }, 15_000);

today("the light client's connector never takes over for a fork, connector/ tests it", "a fork that gets no name of its own leaves its parent alone, also with --take-over", async () => {
  const r = runs("#face@test");
  const parent = Bun.spawn(["sleep", "30"]);
  cleanup.push(() => parent.kill());
  const ctl = control(() => new Response("no more names", { status: 409 }));
  const env = { AGENT_BUS_PUSH: "claude", AGENT_BUS_TAKEOVER: "1", AGENT_BUS_SESSION_ID: BOUND, AGENT_BUS_CONTROL_ADDR: ctl.addr, AGENT_BUS_CONTROL_TOKEN: "ctl" };
  let consumes = 0;
  const got = await face((_req, url) => url.pathname === "/consume" ? (consumes++, secondReader()) : new Response("no", { status: 404 }),
    { ...env, CLAUDE_CODE_SESSION_ID: FORK, AGENT_BUS_PUSH_RECHECK_MS: "100" }, () => {
      const file = r.mine(env);
      writeFileSync(join(r.root, "claude-mine", `face-${parent.pid}`), startTime(parent.pid));
      return { AGENT_BUS_SESSION_FILE: file };
    });
  for (let i = 0; i < 200 && consumes < 4; i++) await Bun.sleep(20); // well past the first recheck
  expect(consumes).toBeGreaterThanOrEqual(4);
  expect(ctl.asked.length).toBe(1);
  expect([parent.exitCode, parent.signalCode]).toEqual([null, null]);
  const said = await got.call("ab_ls", {});
  expect(said.isError).toBe(true);
  expect(said.text).toContain(`face pid ${parent.pid}`);
}, 15_000);

both("a changed session id without a held name is not a fork", async () => { // /clear, then an /mcp reconnect
  const r = runs("#face@test");
  const ctl = control(() => new Response("#face.job@test"));
  await face((_req, url) => url.pathname === "/consume" ? new Response(null, { status: 204 }) : new Response("no", { status: 404 }),
    { AGENT_BUS_PUSH: "claude", CLAUDE_CODE_SESSION_ID: FORK }, () => ({ AGENT_BUS_SESSION_FILE: r.mine({ AGENT_BUS_PUSH: "claude" }), AGENT_BUS_SESSION_ID: BOUND, AGENT_BUS_CONTROL_ADDR: ctl.addr, AGENT_BUS_CONTROL_TOKEN: "ctl" }));
  await settle(600);
  expect(ctl.asked).toEqual([]);
});

both("the bound session itself, refused its name, does not ask for a fork name", async () => {
  const r = runs("#face@test");
  const ctl = control(() => new Response("#face.job@test"));
  const got = await face((_req, url) => url.pathname === "/consume" ? secondReader() : new Response("no", { status: 404 }),
    { AGENT_BUS_PUSH: "claude", CLAUDE_CODE_SESSION_ID: BOUND }, () => ({ AGENT_BUS_SESSION_FILE: r.mine({ AGENT_BUS_PUSH: "claude" }), AGENT_BUS_SESSION_ID: BOUND, AGENT_BUS_CONTROL_ADDR: ctl.addr, AGENT_BUS_CONTROL_TOKEN: "ctl" }));
  await settle(600);
  expect(ctl.asked).toEqual([]);
  expect((await got.call("ab_ls", {})).isError).toBe(true);
});

// Of two --take-over faces started together one keeps the name: until a taker
// reads it, it ignores the let-go signal, and after that it lets go like any other.
today("connector/ tests the light client's, which has the name once it is attached", "a face started with --take-over ignores the let-go signal until it reads the name", async () => {
  let first = true;
  const got = await face((_req, url) => {
    if (url.pathname !== "/consume") return new Response("no", { status: 404 });
    if (!first) return Bun.sleep(100).then(() => new Response(null, { status: 204 }));
    first = false;
    return Bun.sleep(800).then(() => new Response(null, { status: 204 }));
  }, { AGENT_BUS_PUSH: "claude", AGENT_BUS_TAKEOVER: "1" });
  for (let i = 0; i < 100 && first; i++) await Bun.sleep(10);
  process.kill(got.pid!, "SIGUSR2");
  await Bun.sleep(300);
  expect((await got.call("ab_ls", {})).isError).toBe(false);
});

both("a face started with --take-over lets go like any other once it reads the name, and then never reads it again", async () => {
  let consumes = 0;
  const got = await face((_req, url) => {
    if (url.pathname !== "/consume") return new Response("no", { status: 404 });
    consumes++;
    return Bun.sleep(100).then(() => new Response(null, { status: 204 }));
  }, { AGENT_BUS_PUSH: "claude", AGENT_BUS_TAKEOVER: "1", AGENT_BUS_PUSH_RECHECK_MS: "100" });
  await settle(500);
  expect(consumes).toBeGreaterThan(1);
  process.kill(got.pid!, "SIGUSR2");
  await settle(300);
  const before = consumes, said = await got.call("ab_ls", {});
  expect(said.isError).toBe(true);
  expect(said.text).toContain("#face@test was taken over by another session");
  await settle(500);
  expect(consumes).toBe(before);
}, 30_000);

import { Bus, BusError } from './bus.ts';
import {mkdir,mkdtemp,writeFile,readFile,rm} from 'node:fs/promises';
import {createHash} from 'node:crypto';
today("no face is started", 'MCP big files stay out of context and corrupt downloads never replace output',async()=>{
 expect(typeof (Bus.prototype as any).bigPut).toBe('function');
 await mkdir(join(import.meta.dir,'../../tmp'),{recursive:true});
 const scratch=await mkdtemp(join(import.meta.dir,'../../tmp/mcp-big-'));
 let data=Buffer.from([0,255,1]),bad=false,calls=0;
 const sha=()=>createHash('sha256').update(data).digest('hex');
 const server=Bun.serve({port:0,hostname:'127.0.0.1',async fetch(req){const url=new URL(req.url);if(url.pathname==='/identity')return Response.json({protocol:1,protocol_min:1});calls++;
  expect(req.headers.get('x-agent-bus-token')).toBe('fixture-only');
  if(req.method==='PUT'){data=Buffer.from(await req.arrayBuffer());expect(req.headers.get('x-bigfile-sha256')).toBe(sha());return Response.json({size:data.length,sha256:sha(),replaced:false});}
  if(url.pathname==='/bigfile/list')return Response.json({record:'owner@fixture',keys:[]});
  if(req.method==='POST')return Response.json({deleted:true});
  return new Response(data,{headers:{'Content-Length':String(data.length),'X-Bigfile-Sha256':bad?'0'.repeat(64):sha(),'X-Bigfile-Held':'memory','X-Bigfile-Expires':'2026-11-02T00:00:00Z'}});
 }});
 const bus:any=new Bus({AGENT_BUS_NAME:'#mcp@fixture',AGENT_BUS_ADDR:`http://127.0.0.1:${server.port}`,AGENT_BUS_TOKEN:'fixture-only',AGENT_BUS_BIGFILE_DIR:scratch});
 const input=join(scratch,'in'),output=join(scratch,'out');
 try{
  await expect(bus.bigPut('r','n',join(scratch,'missing'))).rejects.toThrow();await writeFile(input,'');await expect(bus.bigPut('r','n',input)).rejects.toThrow();await expect(bus.bigGet('r','n',undefined)).rejects.toThrow('output_path');expect(calls).toBe(0);
  const unset:any=new Bus({AGENT_BUS_NAME:'#mcp@fixture',AGENT_BUS_ADDR:`http://127.0.0.1:${server.port}`,AGENT_BUS_TOKEN:'fixture-only'});
  await expect(unset.bigPut('r','n',input)).rejects.toThrow('bigfile is not configured');await expect(unset.bigGet('r','n',output)).rejects.toThrow('bigfile is not configured');
  await expect(bus.bigPut('r','n','/etc/passwd')).rejects.toThrow('outside');await expect(bus.bigGet('r','n','/tmp/agent-bus-escape')).rejects.toThrow('outside');expect(calls).toBe(0);
  data=Buffer.alloc(1048577,255);await writeFile(input,data);const up=await bus.bigPut('r','n',input,{ttl:'30d'});expect(up.size).toBe(data.length);
  const down=await bus.bigGet('r','n',output);expect(down.sha256).toBe(up.sha256);expect(await readFile(output)).toEqual(data);expect(JSON.stringify(down)).not.toContain('data');
  bad=true;await writeFile(output,'keep old');await expect(bus.bigGet('r','n',output)).rejects.toThrow('SHA-256');expect(await readFile(output,'utf8')).toBe('keep old');
 }finally{server.stop(true);await rm(scratch,{recursive:true,force:true});}
});

both('MCP big tools transfer files, require output_path and preserve unavailable causes',async()=>{
 const root=mkdtempSync(join(resolve(import.meta.dir,'../../tmp'),'face-big-'));cleanup.push(()=>rmSync(root,{recursive:true,force:true}));
 const input=join(root,'in'),output=join(root,'out');const payload=Buffer.from([0,255,1,2]);writeFileSync(input,payload);
 const sum=createHash('sha256').update(payload).digest('hex');let unavailable=false;const seen:string[]=[];
 const {call}=await face(async(req,url)=>{
  seen.push(req.method+' '+url.pathname);
  if(unavailable)return Response.json({error:'disk path blocked'},{status:503});
  if(req.method==='PUT'){expect(Buffer.from(await req.arrayBuffer())).toEqual(payload);return Response.json({record:'r',name:'n',size:payload.length,sha256:sum,held:'memory',expires:'2026-11-02T00:00:00Z',replaced:false,content:'SHOULD_NOT_REACH_MODEL'});}
  if(url.pathname==='/bigfile/list')return Response.json({record:'r',keys:[]});
  if(req.method==='POST')return Response.json({deleted:true});
  return new Response(payload,{headers:{'Content-Length':String(payload.length),'X-Bigfile-Sha256':sum,'X-Bigfile-Held':'memory','X-Bigfile-Expires':'2026-11-02T00:00:00Z'}});
 },{AGENT_BUS_BIGFILE_DIR:root});
 const missing=await call('ab_bigfile_get',{record:'r',name:'n'});expect(missing.isError).toBe(true);expect(missing.text).toContain('output_path');expect(seen).toEqual([]);
 const uploaded=await call('ab_bigfile_put',{record:'r',name:'n',input_path:input,ttl:'24h'});expect(uploaded.isError).toBe(false);expect(uploaded.text).toContain(sum);expect(uploaded.text).not.toContain('SHOULD_NOT_REACH_MODEL');
 const downloaded=await call('ab_bigfile_get',{record:'r',name:'n',output_path:output});expect(downloaded.isError).toBe(false);expect(await readFile(output)).toEqual(payload);
 expect((await call('ab_bigfile_ls',{record:'r'})).isError).toBe(false);expect((await call('ab_bigfile_rm',{record:'r',name:'n'})).isError).toBe(false);
 unavailable=true;
 for(const [name,args] of [['ab_bigfile_put',{record:'r',name:'n',input_path:input}],['ab_bigfile_get',{record:'r',name:'n',output_path:output}],['ab_bigfile_ls',{record:'r'}],['ab_bigfile_rm',{record:'r',name:'n'}]] as const){const refusal=await call(name,args);expect(refusal.isError).toBe(true);expect(refusal.text).toContain('503');expect(refusal.text).toContain('disk path blocked');}
});

function buildRealTestProgram(out: string, target: string) {
  const build = spawnSync("go", ["build", "-o", out, target], {
    cwd: resolve(import.meta.dir, ".."), encoding: "utf8", timeout: 20_000,
  });
  expect(build.status, build.stderr || String(build.error ?? "fixture build failed")).toBe(0);
}

async function stopRealFixture(
  daemon: { stdin: { end(): unknown }; exited: Promise<unknown>; kill(): void },
  waitMs = 3000,
) {
  daemon.stdin.end();
  let timer: ReturnType<typeof setTimeout> | undefined;
  await Promise.race([daemon.exited, new Promise<void>((_resolve, reject) => {
    timer = setTimeout(() => {
      daemon.kill();
      reject(new Error("real fixture did not stop"));
    }, waitMs);
  })]).finally(() => clearTimeout(timer));
}

today("no face is started", "real fixture cleanup kills a stalled daemon and rejects", async () => {
  const calls: string[] = [];
  let exit!: () => void;
  const daemon = {
    stdin: { end() { calls.push("close stdin"); } },
    exited: new Promise<void>(resolve => { exit = resolve; }),
    kill() {
      calls.push("kill");
      queueMicrotask(exit);
    },
  };
  await expect(stopRealFixture(daemon, 1)).rejects.toThrow("real fixture did not stop");
  expect(calls).toEqual(["close stdin", "kill"]);
});

async function realFace(scratch: string) {
  const fixture = process.env.AB_CLIENT_FIXTURE ?? join(scratch, "client-fixture");
  if (!process.env.AB_CLIENT_FIXTURE) buildRealTestProgram(fixture, "./clients/fixture");
  const daemon = Bun.spawn([fixture], { stdin: "pipe", stdout: "pipe", stderr: "pipe" });
  cleanup.push(() => stopRealFixture(daemon));
  const reader = daemon.stdout.getReader();
  const ready = async () => {
    let line = "";
    while (!line.includes("\n")) {
      const chunk = await reader.read();
      if (chunk.done) throw new Error("real fixture closed before readiness");
      line += new TextDecoder().decode(chunk.value);
    }
    return JSON.parse(line.split("\n")[0]!) as { addr: string; tokens: Record<string, string> };
  };
  let timer: ReturnType<typeof setTimeout> | undefined;
  const info = await Promise.race([ready(), new Promise<never>((_, reject) => {
    timer = setTimeout(() => reject(new Error("real fixture readiness timed out")), 3000);
  })]).finally(() => clearTimeout(timer));
  reader.releaseLock();
  const name = "#helper@fixture";
  const env = { PATH: process.env.PATH ?? "", AGENT_BUS_NAME: name, AGENT_BUS_ADDR: info.addr, AGENT_BUS_TOKEN: info.tokens[name]! };
  const client = new Client({ name: "real-face-test", version: "1" });
  const how = faceCommand({ ...env, AGENT_BUS_BIGFILE_DIR: scratch });
  cleanup.push(how.end);
  cleanup.push(() => client.close());
  await client.connect(new StdioClientTransport({ command: how.command, args: how.args, env: how.env, stderr: "pipe" }));
  return { client, info, env };
}

both("forwarded sends report final inbox readers under the original address in CLI and MCP", async () => {
  const scratch = await mkdtemp(resolve(import.meta.dir, "../../tmp/mcp-forward-readers-"));
  cleanup.push(() => rm(scratch, { recursive: true, force: true }));
  const cli = process.env.SMOKE_BIN ? join(process.env.SMOKE_BIN, "agent-bus") : join(scratch, "agent-bus");
  if (!process.env.SMOKE_BIN) buildRealTestProgram(cli, "./cmd/agent-bus");
  const { client, info, env } = await realFace(scratch);
  const address = "jobs@fixture", destination = "#worker@fixture";
  const owner = info.tokens["owner@fixture"]!;
  const request = async (path: string, body?: object) => {
    const res = await fetch(info.addr + path, {
      method: body ? "POST" : "GET",
      headers: { "X-Agent-Bus-Token": owner, "Content-Type": "application/json" },
      body: body ? JSON.stringify(body) : undefined,
      signal: AbortSignal.timeout(2000),
    });
    const text = await res.text();
    expect(res.ok, path + ": " + text).toBe(true);
    return JSON.parse(text);
  };
  await request("/manage", { name: destination, allow: [address] });
  await request("/manage", { name: address, subs: [destination] });
  const lookup = (name: string) => request("/lookup?" + new URLSearchParams({ name }));
  const abort = new AbortController();
  const read = fetch(info.addr + "/consume?" + new URLSearchParams({ inbox: address, topic: "other", wait: "20s" }), {
    headers: { "X-Agent-Bus-Token": owner }, signal: abort.signal,
  }).catch(() => undefined);
  try {
    let source = await lookup(address);
    const deadline = performance.now() + 2000;
    while (source.readers !== 1 && performance.now() < deadline) {
      await Bun.sleep(10);
      source = await lookup(address);
    }
    expect(source.readers).toBe(1);
    expect((await lookup(destination)).readers).toBe(0);

    const warning = `no read is waiting on ${address} now`;
    const send = spawnSync(cli, ["send", address, "CLI message"], {
      env: { ...env, XDG_CACHE_HOME: scratch, TMPDIR: scratch }, encoding: "utf8", timeout: 3000,
    });
    expect(send.status, send.stderr || String(send.error ?? "CLI send failed")).toBe(0);
    expect(JSON.parse(send.stdout)).toMatchObject({ to: address, readers: 0 });
    expect(send.stderr.trim()).toBe(warning);
    expect(send.stdout + send.stderr).not.toContain(destination);

    const result = await client.callTool({ name: "ab_send", arguments: { to: address, text: "MCP message" } });
    expect(result.isError ?? false).toBe(false);
    expect(result.structuredContent).toEqual({ readers: 0 });
    expect(JSON.stringify(result.content)).toContain(warning);
    expect(JSON.stringify(result)).not.toContain(destination);
    expect((await lookup(address)).readers).toBe(1);
    expect((await lookup(destination)).queued).toBe(2);
  } finally {
    abort.abort();
    await read;
  }
}, 60_000);

both('MCP big tools roundtrip local files through the real daemon without returning content',async()=>{
  const scratch=await mkdtemp(resolve(import.meta.dir,'../../tmp/mcp-real-big-'));
  cleanup.push(() => rm(scratch, { recursive: true, force: true }));
  const {client}=await realFace(scratch);
  const name='#helper@fixture';
  const call=async(tool:string,args:Record<string,unknown>)=>{
   const reply:any=await client.callTool({name:tool,arguments:args});
   expect(reply.isError??false).toBe(false);return JSON.parse(reply.content[0].text);
  };
  const input=join(scratch,'input'),output=join(scratch,'output'),bytes=Buffer.alloc(1048577,255);
  await writeFile(input,bytes);const sha256=createHash('sha256').update(bytes).digest('hex');
  const up=await call('ab_bigfile_put',{record:name,name:'raw',input_path:input,ttl:'24h'});
  expect(up.size).toBe(bytes.length);expect(up.sha256).toBe(sha256);expect(Object.keys(up).sort()).toEqual(['expires','held','name','record','replaced','sha256','size']);
  const down=await call('ab_bigfile_get',{record:name,name:'raw',output_path:output});
  expect(down.sha256).toBe(sha256);expect(down.size).toBe(bytes.length);expect(await readFile(output)).toEqual(bytes);
  expect((await call('ab_bigfile_ls',{record:name})).keys.map((key:any)=>key.name)).toEqual(['raw']);
  expect((await call('ab_bigfile_rm',{record:name,name:'raw'})).deleted).toBe(true);
},30000);

today("no face is started", 'MCP large file puts preserve early refusal status and cause',async()=>{
 const scratch=await mkdtemp(resolve(import.meta.dir,'../../tmp/mcp-early-big-'));
 const input=join(scratch,'input');await writeFile(input,Buffer.alloc(24*1024*1024,255));
 let status=403,calls=0;
 const daemon=Bun.serve({port:0,hostname:'127.0.0.1',fetch:(req)=>{if(new URL(req.url).pathname==='/identity')return Response.json({protocol:1,protocol_min:1});calls++;return Response.json({error:'early file refusal cause'},{status});}});
 const bus=new Bus({AGENT_BUS_NAME:'#mcp@fixture',AGENT_BUS_ADDR:`http://127.0.0.1:${daemon.port}`,AGENT_BUS_TOKEN:'fixture-only',AGENT_BUS_BIGFILE_DIR:scratch});
 try{
  for(status of [403,413,503]){
   try{await bus.bigPut('r','n',input);throw new Error('refused file upload accepted');}
   catch(error:any){expect(error.status).toBe(status);expect(error.message).toContain('early file refusal cause');}
  }
  expect(calls).toBe(3);
 }finally{daemon.stop(true);await rm(scratch,{recursive:true,force:true});}
});

async function protocolFixture(identity:unknown,run:(bus:Bus,calls:string[])=>Promise<void>,refusal?:[number,string|undefined]){
 const calls:string[]=[];
 const server=Bun.serve({port:0,hostname:'127.0.0.1',fetch(req){const path=new URL(req.url).pathname;calls.push(path);if(path==='/identity')return Response.json(identity);if(refusal)return Response.json({error:'cause',kind:refusal[1]},{status:refusal[0]});return Response.json({you:'owner@test'});}});
 try{await run(new Bus({AGENT_BUS_ADDR:`http://127.0.0.1:${server.port}`,AGENT_BUS_TOKEN:'fixture',AGENT_BUS_NAME:'owner@test'}),calls);}finally{server.stop(true);}
}
today("no face is started", 'MCP protocol handshake refuses too-new and malformed before application requests',async()=>{
 for(const [identity,error] of [[{},'protocol'],[{protocol:0,protocol_min:0},'unsupported'],[{protocol:2,protocol_min:1},'unsupported'],[{protocol:1},'protocol_min'],[{protocol:1,protocol_min:0},'unsupported'],[{protocol:2,protocol_min:2},'daemon too new'],[{protocol:1.5},'protocol'],[{protocol:-1},'protocol'],[{protocol:null},'protocol'],[{protocol:true},'protocol'],[{protocol:1,protocol_min:2},'protocol_min']] as const){await protocolFixture(identity,async(bus,calls)=>{await expect(bus.status()).rejects.toThrow(error);expect(calls).toEqual(['/identity']);});}
});
today("no face is started", 'current protocol succeeds',async()=>{
 await protocolFixture({protocol:1,protocol_min:1},async(bus,calls)=>{await bus.status();expect(calls[0]).toBe('/identity');});
});
today("no face is started", 'MCP protocol refusal kinds and 500 do not lose the daemon cause',async()=>{
 for(const identity of [{protocol:1,protocol_min:1}])for(const [code,kind] of [[404,'not_found'],[404,'no_route'],[503,'unavailable'],[500,undefined]] as const){await protocolFixture(identity,async bus=>{try{await bus.status();throw new Error('refusal accepted');}catch(e){expect(e).toBeInstanceOf(BusError);const err=e as BusError;expect(err.status).toBe(code);expect(err.kind).toBe(kind);expect(err.message).toBe(code===500?'internal daemon error':'cause');}},[code,kind]);}
});

both('MCP tool errors surface refusal kind and cause',async()=>{
 const {call}=await face((_req,url)=>url.pathname==='/send'?Response.json({error:'store unavailable',kind:'unavailable'},{status:503}):new Response(null,{status:204}));
 const got=await call('ab_send',{to:'#peer@test',text:'fixture'});
 expect(got.isError).toBe(true);expect(got.text).toContain('unavailable');expect(got.text).toContain('store unavailable');expect(got.text).toContain('503');
});

both("ab_send reports the reader count and warns only on observed zero", async () => {
  for (const readers of [0, 2, undefined]) {
    const { call } = await face((_req, url) => url.pathname === "/send"
      ? Response.json({ message_id: "s1", to: "#peer@test", readers })
      : new Response(null, { status: 204 }));
    const got = await call("ab_send", { to: "#peer@test", text: "question" });
    expect(got.isError).toBe(false);
    expect(got.text).toContain("the bus accepted s1 for #peer@test");
    expect(got.text.includes(`readers: ${readers}`)).toBe(readers !== undefined);
    expect(got.text.includes("no read is waiting on #peer@test now")).toBe(readers === 0);
  }
});

today("the light client stays up and says why", "unsupported daemon refuses startup before application requests", async () => {
  const paths: string[] = [];
  const daemon = Bun.serve({port: 0, hostname: '127.0.0.1', fetch(req) {
    paths.push(new URL(req.url).pathname);
    return Response.json({});
  }});
  const child = Bun.spawn([process.execPath, `${import.meta.dir}/server.ts`], {
    env: {PATH: process.env.PATH ?? '', AGENT_BUS_ADDR: `http://127.0.0.1:${daemon.port}`, AGENT_BUS_TOKEN: 't', AGENT_BUS_NAME: '#face@test'},
    stdin: 'pipe', stdout: 'pipe', stderr: 'pipe',
  });
  try {
    const stderr = await new Response(child.stderr).text();
    expect(await child.exited).not.toBe(0);
    expect(stderr).toContain('protocol');
    expect(paths).toEqual(['/identity']);
  } finally { child.kill(); daemon.stop(true); }
});

// ab_call: one tool call sends and returns the answer. The fake daemon records
// what it was asked, and answers each consume from a script.
async function callFace(answers: ((topic: string, tag: string) => object | null)[], env: Record<string, string> = {}) {
  const sends: any[] = [], consumes: URLSearchParams[] = [];
  const f = await face(async (req, url) => {
    if (url.pathname === "/send") {
      const body: any = await req.json();
      sends.push(body);
      return Response.json({ message_id: `s${sends.length}`, from: "#face@test", to: body.to, topic: body.topic, tag: body.tag, at: "2026-11-17T00:00:00Z" });
    }
    if (url.pathname === "/consume") {
      consumes.push(url.searchParams);
      const next = answers.shift();
      const got = next?.(url.searchParams.get("topic")!, url.searchParams.get("tag")!);
      return got ? Response.json(got) : new Response(null, { status: 204 });
    }
    return new Response("no", { status: 404 });
  }, env);
  return { ...f, sends, consumes };
}
const reply = (body: string, receipt?: string) => (topic: string, tag: string) =>
  ({ message_id: `r-${body}-${receipt ?? ""}`, from: "#peer@test", to: "#face@test", body, topic, tag, at: "2026-11-17T00:00:01Z", ...(receipt ? { receipt, re: "s1" } : {}) });

both("ab_call sends with a made tag, its wait and its own reply route, and returns the answer", async () => {
  const { call, sends, consumes } = await callFace([reply("the answer")]);
  const got = await call("ab_call", { to: "#peer@test", text: "question" });
  expect(got.isError).toBe(false);
  expect(got.text).toContain("the answer");
  expect(sends).toHaveLength(1);
  const s = sends[0];
  expect(s.body).toBe("question");
  expect(s.topic).toBe("call");
  expect(s.tag).toMatch(/^call-[0-9A-Za-z-]{20,}$/);
  expect(s.wait).toBe("30000ms");
  expect(s.reply_to).toEqual({ name: "#face@test", topic: s.topic, tag: s.tag });
  expect(consumes).toHaveLength(1);
  expect(consumes[0].get("topic")).toBe(s.topic);
  expect(consumes[0].get("tag")).toBe(s.tag);
  expect(consumes[0].has("inbox")).toBe(false);
});

both("ab_call stops on the daemon's reader cutoff and preserves the late route", async () => {
  const { call } = await face((_req, url) => {
    if (url.pathname === "/send") return Response.json({ message_id: "keep-me", to: "#peer@test", readers: 0 });
    if (url.pathname === "/consume") {
      expect(url.searchParams.get("call")).toBe("keep-me");
      return Response.json({ error: "no read is waiting on #peer@test now", kind: "no_readers" }, { status: 409 });
    }
    return new Response(null, { status: 204 });
  });
  const got = await call("ab_call", { to: "#peer@test", topic: "question", text: "do work", wait: "1m" });
  expect(got.isError).toBe(false);
  expect(got.text).toContain("no read is waiting on #peer@test now");
  expect(got.text).toContain("The message is still queued");
  expect(got.text).toContain("check before you send it again");
  expect(got.text).toContain(LIGHT ? "arrives on its own (topic question" : "ab_consume, topic question");
});

both("two ab_calls get different tags", async () => {
  const { call, sends } = await callFace([reply("a"), reply("b")]);
  await call("ab_call", { to: "#peer@test", text: "one" });
  await call("ab_call", { to: "#peer@test", text: "two" });
  expect(sends[0].tag).not.toBe(sends[1].tag);
});

both("ab_call waits past an ack for the answer, and stops at done", async () => {
  const acked = await callFace([reply("", "ack"), reply("after ack")]);
  const got = await acked.call("ab_call", { to: "#peer@test", text: "q" });
  expect(got.text).toContain("after ack");
  expect(acked.consumes).toHaveLength(2);
  const finished = await callFace([reply("", "done"), reply("too late")]);
  const done = await finished.call("ab_call", { to: "#peer@test", text: "q" });
  expect(done.text).toContain("finished and sent no answer");
  expect(done.text).not.toContain("too late");
  expect(finished.consumes).toHaveLength(1);
});

both("ab_call with ask sends no body and a topic named for the ask", async () => {
  const { call, sends } = await callFace([reply("I can help")]);
  const got = await call("ab_call", { to: "#peer@test", ask: "help" });
  expect(got.text).toContain("I can help");
  expect(sends[0]).toMatchObject({ ask: "help", body: "", topic: "ask-help" });
});

both("ab_call refuses a bad or too long wait before sending anything", async () => {
  // Answers are ready, so a wait let through returns at once and fails below.
  const { call, sends } = await callFace(Array.from({ length: 5 }, () => reply("let through")));
  for (const wait of ["6m", "301s", "0s", "5", "soon"]) {
    const got = await call("ab_call", { to: "#peer@test", text: "q", wait });
    expect(got.isError).toBe(true);
    expect(got.text).toContain("at most 5m");
  }
  expect(sends).toHaveLength(0);
});

both("an ab_call with no answer in time says it was accepted and how to collect the answer", async () => {
  const { call, sends, consumes } = await callFace([]);
  const got = await call("ab_call", { to: "#peer@test", text: "q", topic: "t1", wait: "200ms" });
  expect(got.isError).toBe(false);
  expect(got.text).toContain("no answer within 200ms");
  expect(got.text).toContain("check before you send it again");
  expect(got.text).toContain(`${LIGHT ? "arrives on its own (" : "ab_consume, "}topic t1, tag ${sends[0].tag}`);
  expect(consumes.length).toBeGreaterThan(0);
});

both("an ab_call whose answer the session's own full inbox refused says just that, and promises no late one", async () => {
  const lost = "the answer came, but your own inbox #face@test is full (1000 messages), so it was refused and is lost.";
  const { call } = await face((_req, url) => {
    if (url.pathname === "/send") return Response.json({ message_id: "s1", from: "#face@test", to: "#peer@test", at: "2026-11-17T00:00:00Z" });
    if (url.pathname === "/consume") return Response.json({ error: lost, kind: "full" }, { status: 429 });
    return new Response("no", { status: 404 });
  });
  const got = await call("ab_call", { to: "#peer@test", text: "q" });
  expect(got.text).toBe(lost);
});

both("ab_send answer warning follows acceptance and clears on a grant", async () => {
  const paths: string[] = [];
  let permit = false;
  const { call } = await face((_req, url) => {
    paths.push(url.pathname);
    if (url.pathname === "/send") return Response.json({ message_id: "ok", from: "#face@test", to: "#peer@test", readers: 0 });
    if (url.pathname === "/lookup") return Response.json({ name: url.searchParams.get("name"), kind: "agent" });
    if (url.pathname === "/may-send" && url.searchParams.get("name") === "#face@test") {
      return Response.json({ who: url.searchParams.get("who"), may_send: permit });
    }
    return new Response(null, { status: 404 });
  });
  const send = () => call("ab_send", { to: "#peer@test", text: "hi" });
  const first = await send();
  expect(first.isError).toBe(false);
  expect(first.text).toContain("the bus accepted ok");
  expect(first.text).toContain("no read is waiting");
  expect(first.text).toContain("#peer@test may not answer #face@test");
  permit = true;
  expect((await send()).text).not.toContain("warning");
  expect((await send()).text).not.toContain("warning");
  expect(paths).toEqual(["/send", "/lookup", "/may-send", "/send", "/lookup", "/may-send", "/send", ...(LIGHT ? ["/lookup", "/may-send"] : [])]); // only today's face remembers a grant
});

both("ab_call sends nothing to an agent that may not answer, and asks as before without a sure no", async () => {
  let may: unknown, sent = 0;
  const { call } = await face(async (_req, url) => {
    if (url.pathname === "/send") return Response.json({ message_id: String(++sent), from: "#face@test", to: "#peer@test" });
    if (url.pathname === "/lookup") return Response.json({ name: "#peer@test", kind: "agent" });
    if (url.pathname === "/may-send") {
      expect(url.searchParams.get("name")).toBe("#face@test");
      expect(url.searchParams.get("who")).toBe("#peer@test");
      if (may === "slow") await Bun.sleep(600);
      return Response.json({ who: "#peer@test", may_send: may === "slow" ? false : may });
    }
    if (url.pathname === "/consume") { await Bun.sleep(100); return new Response(null, { status: 204 }); }
    return new Response(null, { status: 404 });
  });
  const ask = (more = {}) => call("ab_call", { to: "#peer", text: "check", wait: "150ms", ...more });
  may = false;
  for (const got of [await ask(), await ask({ text: undefined, ask: "help" })]) {
    expect(got.isError).toBe(true);
    expect(got.text).toBe("Error: #peer@test may not answer #face@test, so nothing was sent: " +
      "the Allow of #face@test does not admit #peer@test, or #peer@test is not active. Use ab_send instead if you need no answer.");
  }
  expect(sent).toBe(0);
  let times = 0;
  for (may of ["slow", null, true]) {
    const got = await ask();
    expect(got.isError).toBe(false);
    expect(got.text).toContain(`the bus accepted ${++times} for #peer@test. The work may have been done; check before you send it again.`);
    expect(sent).toBe(times);
  }
  // The price of remembering a yes: once the Allow is gone, today's face still sends for up to 60 s, and the text says
  // what may have come of it. The light client remembers nothing.
  may = false;
  const stale = await ask();
  expect(stale.isError).toBe(LIGHT);
  expect(stale.text).toContain(LIGHT ? "nothing was sent" : "The work may have been done; check before you send it again.");
  expect(sent).toBe(LIGHT ? times : times + 1);
});

both("ab_call counts its answer check against the wait", async () => {
  let sent = 0;
  const read = new Set<string | null>();
  const { call } = await face(async (_req, url) => {
    if (url.pathname === "/send") return Response.json({ message_id: String(++sent), from: "#face@test", to: "#peer@test" });
    if (url.pathname === "/lookup") { await Bun.sleep(1500); return Response.json({ name: "#peer@test", kind: "agent" }); }
    if (url.pathname === "/consume") { read.add(url.searchParams.get("tag")); await Bun.sleep(parseFloat(url.searchParams.get("wait")!)); return new Response(null, { status: 204 }); }
    return new Response(null, { status: 404 });
  });
  // 200 ms of a long wait, and half of a short one.
  for (const [wait, most] of [["600ms", 720], ["100ms", 170]] as const) {
    const start = performance.now();
    const got = await call("ab_call", { to: "#peer", text: "check", wait });
    expect(got.text).toStartWith(`no answer within ${wait}`);
    expect(performance.now() - start).toBeLessThan(most);
  }
  read.delete(null); // the push, which reads without a tag
  expect([sent, read.size]).toEqual([2, 2]); // each call had time left to read
});

both("ab_send answer warning has a bounded check and leaves acceptance intact", async () => {
  let sends = 0, checks = 0;
  const { call } = await face(async (_req, url) => {
    if (url.pathname === "/send") return Response.json({ message_id: String(++sends), from: "#face@test", to: "#peer@test" });
    if (url.pathname === "/lookup") return Response.json({ name: "#peer@test", kind: "agent" });
    if (url.pathname === "/may-send") {
      checks++;
      await Bun.sleep(1500);
      return Response.json({ who: "#peer@test", may_send: false });
    }
    return new Response(null, { status: 404 });
  });
  const start = performance.now();
  const result = await call("ab_send", { to: "#peer@test", text: "hi" });
  expect(performance.now() - start).toBeLessThan(1000);
  expect([sends, checks]).toEqual([1, 1]);
  expect(result.text).toBe("the bus accepted 1 for #peer@test");
  expect(result.isError).toBe(false);
});

// answerChecks on its own (answer-warning.ts).
{
  const sent = { message_id: "m", from: "#ask", to: "#peer", at: "", body: "hi" };
  const agent = { name: sent.to, kind: "agent" };

  today("no face is started", "answer warning caches permission for 60 seconds only for the same route", async () => {
    let now = 0, permit = true;
    const { warning: check, refusal } = answerChecks(() => now);
    const queries: string[] = [];
    const bus = { async get(path: string) {
      const url = new URL(path, "http://fixture");
      if (url.pathname === "/lookup") return { ...agent, name: url.searchParams.get("name") };
      const who = url.searchParams.get("who");
      queries.push(`${who} -> ${url.searchParams.get("name")}`);
      return { who, may_send: permit };
    } };
    expect(await check(bus, sent)).toBe("");
    permit = false;
    now = 59_999;
    expect(await check(bus, sent)).toBe("");
    expect(await check(bus, { ...sent, reply_to: { name: "#back" } })).toContain("#peer may not answer #back");
    expect(await check(bus, { ...sent, to: "#other" })).toContain("#other may not answer #ask");
    now = 60_000;
    expect(await check(bus, sent)).toContain("#peer may not answer #ask");
    expect(await refusal(bus, "#peer", "#ask")).toContain("#peer may not answer #ask, so nothing was sent: ");
    permit = true;
    expect(await check(bus, sent)).toBe("");
    expect(queries).toEqual(["#peer -> #ask", "#peer -> #back", "#other -> #ask", "#peer -> #ask", "#peer -> #ask", "#peer -> #ask"]);
  });

  today("no face is started", "answer warning skips people, replies, receipts, mounts and indirect routes", async () => {
    const { warning: check, refusal } = answerChecks();
    const paths: string[] = [];
    const bus = { async get(path: string) { paths.push(path); return { ...agent, subs: ["#next"] }; } };
    for (const change of [{ from: "alice" }, { to: "#bus" }, { to: "jobs" }, { to: "#far:peer" },
      { re: "x" }, { receipt: "ack" as const }]) {
      expect(await check(bus, { ...sent, ...change })).toBe("");
    }
    expect(paths).toHaveLength(0);
    expect(await check(bus, sent)).toBe("");
    expect(paths).toEqual(["/lookup?name=%23peer"]);
    paths.length = 0;
    for (const [to, back] of [["#peer", "alice"], ["#bus", "#ask"], ["jobs", "#ask"], ["#far:peer", "#ask"]] as const) {
      expect(await refusal(bus, to, back)).toBe("");
    }
    expect(paths).toHaveLength(0);
  });

  today("no face is started", "answer warning needs an explicit decision for the same principal", async () => {
    const { warning: check } = answerChecks();
    let checks = 0;
    for (const result of [null, {}, { who: "#peer" }, { who: "#peer", may_send: 0 },
      { who: "#other", may_send: false }, new Error("unavailable")]) {
      const bus = { async get(path: string) {
        if (path.startsWith("/lookup?")) return agent;
        checks++;
        if (result instanceof Error) throw result;
        return result;
      } };
      expect(await check(bus, sent)).toBe("");
    }
    expect(checks).toBe(6);
  });
}

// The Claude face against a fake daemon and a client written out by hand, so
// a test decides when the client says each line of the handshake. Every check
// reads what the daemon was asked and what the face wrote, not the face's word
// (docs/06-launchers.md#pushed-messages-kept).

type Queued = { message_id: string; from: string; to: string; body: string; at: string; topic?: string; tag?: string; re?: string };
const queuedMessage = (id: string, more: Partial<Queued> = {}): Queued =>
  ({ message_id: id, from: "#peer@test", to: "#face@test", body: `body of ${id}`, at: "2026-12-22T00:00:00Z", ...more });

const until = async (what: () => boolean, ms: number): Promise<boolean> => {
  for (const end = performance.now() + ms; !what();) {
    if (performance.now() >= end) return false;
    await Bun.sleep(5);
  }
  return true;
};

/** A face in Claude mode whose inbox holds `queued` before it starts. `wait` is the first-read wait in ms;
 *  null leaves the face its own. `push` is the face's push mode. */
async function channelFace(queued: Queued[], wait: string | null = "0", push = "claude", more: Record<string, string> = {}) {
  const inbox = [...queued];
  const asked: string[] = [];            // every path the daemon was asked, in order
  const reads: URLSearchParams[] = [];   // each /consume as it arrived
  const sends: Record<string, unknown>[] = [];
  let reader: ((e: Queued) => void) | undefined;
  const daemon = Bun.serve({ port: 0, hostname: "127.0.0.1", idleTimeout: 0, fetch: async (req) => {
    const url = new URL(req.url);
    asked.push(url.pathname);
    if (url.pathname === "/identity") return Response.json({ protocol: 1, protocol_min: 1 });
    if (url.pathname === "/status" && LIGHT) return Response.json({ you: more.AGENT_BUS_NAME ?? "#face@test" });
    if (url.pathname === "/ls") return Response.json([]);
    if (url.pathname === "/register") return Response.json({ name: more.AGENT_BUS_NAME ?? "#face@test", kind: "agent", owner: "o" });
    if (url.pathname === "/send") {
      const sent = await req.json() as Record<string, unknown>;
      sends.push(sent);
      return Response.json({ ...sent, ...queuedMessage(`sent${sends.length}`, { from: "#face@test", to: String(sent.to), body: String(sent.body) }) });
    }
    if (url.pathname === "/consume") {
      reads.push(url.searchParams);
      // A read with a filter, or of another inbox, finds nothing; only the push loop's own read is held.
      if (["inbox", "topic", "tag"].some((k) => url.searchParams.has(k))) return new Response(null, { status: 204 });
      const e = inbox.shift() ?? await new Promise<Queued | undefined>((resolve) => {
        reader = resolve;
        req.signal.addEventListener("abort", () => resolve(undefined), { once: true });
      });
      reader = undefined;
      return e ? Response.json(e) : new Response(null, { status: 204 });
    }
    return new Response("no", { status: 404 });
  } });
  cleanup.push(() => daemon.stop(true));

  const how = faceCommand({
      PATH: process.env.PATH ?? "", AGENT_BUS_ADDR: `http://127.0.0.1:${daemon.port}`, AGENT_BUS_TOKEN: TOKEN, AGENT_BUS_NAME: "#face@test",
      AGENT_BUS_PUSH: push, ...(wait === null ? {} : { AGENT_BUS_PUSH_FIRST_READ_MS: wait }), ...more,
    });
  cleanup.push(how.end);
  const proc = Bun.spawn([how.command, ...how.args], { stdin: "pipe", stdout: "pipe", stderr: "pipe", env: how.env });
  cleanup.push(async () => { proc.kill(); await Promise.race([proc.exited, Bun.sleep(3000)]); });
  const stderr: string[] = [];
  drain(proc.stderr, (s) => stderr.push(s)).catch(() => {});

  const pending = new Pending();
  const pushed: { at: number; id: string; content: string }[] = [];   // each channel notification as it arrived
  const written: string[] = [];                                       // every line the face wrote
  (async () => {
    for await (const line of lines(proc.stdout)) {
      written.push(line);
      const msg = JSON.parse(line);
      if (msg.method === "notifications/claude/channel") pushed.push({ at: performance.now(), id: msg.params.meta.message_id, content: msg.params.content });
      else if (msg.id !== undefined) pending.settle(msg.id, null, msg);
    }
    pending.failAll("the face exited");
  })().catch(() => {});

  const write = async (msg: unknown) => { proc.stdin.write(JSON.stringify(msg) + "\n"); await proc.stdin.flush(); };
  const request = (method: string, params: unknown) =>
    pending.request((id) => write({ jsonrpc: "2.0", id, method, params }), 10_000, () => new Error(`no answer to ${method}: ${stderr.join("")}`));
  const call = async (name: string, args: Record<string, unknown> = {}) => {
    const r = await request("tools/call", { name, arguments: args });
    return { text: (r.result?.content ?? []).map((c: { text: string }) => c.text).join("\n") as string, isError: !!r.result?.isError };
  };
  // The face is up when it has registered: its next step is to serve the client.
  if (!LIGHT) expect(await until(() => asked.includes("/register"), 10_000)).toBe(true);
  return {
    asked, reads, sends, pushed, written, stderr, call,
    initialize: () => request("initialize", { protocolVersion: "2025-11-25", capabilities: {}, clientInfo: { name: "face-test", version: "1" } }),
    initialized: () => write({ jsonrpc: "2.0", method: "notifications/initialized" }),
    /** The client goes: its end of the pipe closes. */
    leave: () => proc.stdin.end(),
    /** The whole handshake, then every queued message pushed and the face waiting for the next one. */
    async start() {
      await this.initialize();
      await this.initialized();
      expect(await until(() => pushed.length >= queued.length && !!reader, 5000)).toBe(true);
      await noted();
    },
    /** A message that arrives while the face waits for one. */
    async deliver(e: Queued) {
      expect(await until(() => !!reader, 5000)).toBe(true);
      const before = pushed.length;
      reader!(e);
      expect(await until(() => pushed.length > before, 5000)).toBe(true);
      await noted();
    },
  };
}

const PUSH_IS_ON = "push is on for #face@test: messages arrive on their own.";
const again = (id: string) => new RegExp(`^already pushed at \\d{4}-\\d\\d-\\d\\dT\\d\\d:\\d\\d:\\d\\d\\.\\d{3}Z, id ${id}; ignore it if you've seen it\\.`);

both("the Claude face reads nothing from its inbox before the client says it is ready", async () => {
  const f = await channelFace([queuedMessage("queued")]);
  await Bun.sleep(300);
  expect([f.reads.length, f.written.length]).toEqual([0, 0]);
  const answer = await f.initialize();
  expect(answer.result.capabilities.experimental).toEqual({ "claude/channel": {} });
  await Bun.sleep(300);
  expect([f.reads.length, f.pushed.length]).toEqual([0, 0]);
  await f.initialized();
  expect(await until(() => f.pushed.length === 1, 5000)).toBe(true);
  expect(f.pushed[0]!.id).toBe("queued");
  expect(f.pushed[0]!.content).toContain("body of queued");
  expect(f.reads.length).toBeGreaterThanOrEqual(1);
});

both("only the Claude face tells its session how to fetch pushed messages again", async () => {
  const sentence = "call ab_consume with no arguments for messages already pushed here.";
  expect((await (await channelFace([]))            .initialize()).result.instructions).toContain(sentence);
  if (!LIGHT) expect((await (await channelFace([], "0", "off")).initialize()).result.instructions).not.toContain("already pushed");
});

today("the light client has no setting for the wait", "the first read waits after the client is ready, for as long as it is set", async () => {
  const f = await channelFace([queuedMessage("queued")], "700");
  await f.initialize();
  const ready = performance.now();
  await f.initialized();
  await Bun.sleep(350);
  expect([f.reads.length, f.pushed.length]).toEqual([0, 0]);
  expect(await until(() => f.pushed.length === 1, 5000)).toBe(true);
  expect(f.pushed[0]!.at - ready).toBeGreaterThanOrEqual(690);
  expect(f.stderr.join("")).toContain("push mode claude is reading #face@test");
});

both("an answer to a send that nobody waited for is pushed", async () => {
  const f = await channelFace([queuedMessage("answer", { from: "#script@test", re: "sent1" })]);
  await f.start();
  expect(f.pushed.map((p) => [p.id, p.content.includes("body of answer")])).toEqual([["answer", true]]);
});

both("with nothing set the first read waits two seconds", async () => {
  const f = await channelFace([queuedMessage("queued")], null);
  await f.initialize();
  const ready = performance.now();
  await f.initialized();
  await Bun.sleep(1500);
  expect([f.reads.length, f.pushed.length]).toEqual([0, 0]);
  expect(await until(() => f.pushed.length === 1, 5000)).toBe(true);
  expect(f.pushed[0]!.at - ready).toBeGreaterThanOrEqual(1990);
}, 15_000);

both("a pushed message comes back once from a plain ab_consume, marked as already pushed", async () => {
  const f = await channelFace([queuedMessage("m1", { topic: "t1", tag: "g1" })]);
  await f.start();
  const asked = f.asked.length;
  const first = await f.call("ab_consume");
  expect(first.isError).toBe(false);
  expect(first.text).toMatch(again("m1"));
  expect(first.text).not.toContain("more kept");
  expect(first.text).toContain("#peer@test");
  expect(first.text).toContain("body of m1");
  const second = await f.call("ab_consume", { wait: "0s" });
  expect(second).toEqual({ text: `${PUSH_IS_ON} Pass inbox to read another inbox, or topic and tag to wait for one reply.`, isError: true });
  // Nothing went back to the daemon, and it was asked nothing for either call.
  expect(f.sends).toEqual([]);
  expect(f.asked.slice(asked)).toEqual([]);
  expect(f.reads).toHaveLength(2); // the queued message, then the wait for the next
  expect(f.pushed.map((p) => p.id)).toEqual(["m1"]);
});

both("kept messages come back oldest first, one for each call", async () => {
  const f = await channelFace([queuedMessage("m1"), queuedMessage("m2"), queuedMessage("m3")]);
  await f.start();
  const texts = [await f.call("ab_consume"), await f.call("ab_consume"), await f.call("ab_consume"), await f.call("ab_consume")].map((r) => r.text);
  expect(texts[0]).toMatch(again("m1"));
  expect(texts[0]!.split("\n")[0]).toEndWith("ignore it if you've seen it. 2 more kept: call ab_consume again.");
  expect(texts[1]).toMatch(again("m2"));
  expect(texts[1]!.split("\n")[0]).toEndWith("ignore it if you've seen it. 1 more kept: call ab_consume again.");
  expect(texts[2]).toMatch(again("m3"));
  expect(texts[2]!.split("\n")[0]).toEndWith("ignore it if you've seen it.");
  expect(texts[3]).toStartWith(PUSH_IS_ON);
  expect(f.pushed.map((p) => p.id)).toEqual(["m1", "m2", "m3"]);
});

both("the line that marks a kept message shows an id that is not a plain token as one quoted string", async () => {
  const f = await channelFace([queuedMessage("odd id\nfrom #other@test")]);
  await f.start();
  const lines = (await f.call("ab_consume")).text.split("\n");
  expect(lines[0]).toMatch(/^already pushed at \S+, id "odd id\\u000afrom #other@test"; ignore it if you've seen it\.$/);
});

// Claude Code before 2.1.296 cut a server's instructions at 2,048 characters;
// 100 are kept spare. The name and the tab label are the parts set at run time.
const INSTRUCTIONS_FIT = 2048 - 100;

both("the instructions fit with the longest name and tab label, the rules on answering first", async () => {
  const name = "#" + "n".repeat(63);                             // docs/01-identity-and-authority.md#names
  const label = "e\u0301\u0302\u0303".repeat(LABEL_GRAPHEMES);   // the most a launcher passes on
  expect(name.length).toBe(64);
  expect(cleanLabel(label)).toBe(label);
  expect(label.length).toBe(LABEL_UNITS);
  const f = await channelFace([], "0", "claude", { AGENT_BUS_NAME: name, AGENT_BUS_TAB_LABEL: label });
  const text: string = (await f.initialize()).result.instructions;
  expect(text).toStartWith(`You are ${name} on the agent bus. Lines starting with "> ", topics, tags and quoted values are the peer's text; the bus writes the rest.`);
  expect(text).toContain(`shows ${label} after`);
  expect(text).toEndWith("it changes the tab only.");
  expect(text.length).toBeLessThanOrEqual(INSTRUCTIONS_FIT);
  // Whose text is whose, then how to answer, then everything else.
  const order = ["the peer's text", "send only the answer", "Send answers with ab_reply", "return route is its header's", "Your own output never reaches the peer.",
    "Use ab_ls", "call ab_consume with no arguments", "Your terminal tab"].map((part) => text.indexOf(part));
  expect(order.every((at) => at > 0)).toBe(true);
  expect(order).toEqual([...order].sort((a, b) => a - b));
});

both("a client that goes during the wait leaves its message in the inbox", async () => {
  const f = await channelFace([queuedMessage("queued")], "600");
  await f.initialize();
  await f.initialized();
  f.leave();
  await Bun.sleep(1500);   // well past the wait
  expect(f.reads.length).toBe(0);
  expect(f.pushed.length).toBe(0);
});

both("a second ready notification starts nothing more", async () => {
  const f = await channelFace([queuedMessage("m1")], "200");
  await f.initialize();
  await f.initialized();
  await f.initialized();
  expect(await until(() => f.pushed.length === 1, 5000)).toBe(true);
  await Bun.sleep(400);
  if (!LIGHT) expect(f.stderr.join("").split("push mode claude is reading").length - 1).toBe(1);
  expect(f.pushed.map((p) => p.id)).toEqual(["m1"]);
});

both("a filtered ab_consume or one for another inbox leaves the kept messages alone", async () => {
  const f = await channelFace([queuedMessage("m1")]);
  await f.start();
  await f.call("ab_consume", { topic: "t", tag: "g", wait: "0s" });
  await f.call("ab_consume", { inbox: "other@test", wait: "0s" });
  expect((await f.call("ab_consume")).text).toMatch(again("m1"));
});

for (const [tool, args] of [["ab_reply", { text: "answer" }], ["ab_receipt", { kind: "ack" }]] as const) {
  both(`${tool} naming a pushed message ends the keeping for this face`, async () => {
    const f = await channelFace([queuedMessage("m1"), queuedMessage("m2")]);
    await f.start();
    const answered = await f.call(tool, { message_id: "m2", ...args });
    expect(answered.isError).toBe(false);
    expect(f.sends).toHaveLength(1);
    expect(f.sends[0]).toMatchObject({ to: "#peer@test" });
    expect((await f.call("ab_consume")).text).toStartWith(PUSH_IS_ON);
    await f.deliver(queuedMessage("m3"));
    expect((await f.call("ab_consume")).text).toStartWith(PUSH_IS_ON);
    expect(f.pushed.map((p) => p.id)).toEqual(["m1", "m2", "m3"]);
  });

  both(`${tool} naming a message that ab_consume gave back does not end the keeping`, async () => {
    const f = await channelFace([queuedMessage("m1"), queuedMessage("m2")]);
    await f.start();
    expect((await f.call("ab_consume")).text).toMatch(again("m1"));
    const answered = await f.call(tool, { message_id: "m1", ...args });
    expect(answered.isError).toBe(false);
    expect((await f.call("ab_consume")).text).toMatch(again("m2"));
    await f.deliver(queuedMessage("m3"));
    expect((await f.call("ab_consume")).text).toMatch(again("m3"));
  });
}

both("the face keeps the last 20 pushed messages", async () => {
  const all = Array.from({ length: 22 }, (_, i) => queuedMessage(`m${i + 1}`));
  const f = await channelFace(all);
  await f.start();
  const back: string[] = [];
  for (;;) {
    const r = await f.call("ab_consume");
    if (r.isError) { expect(r.text).toStartWith(PUSH_IS_ON); break; }
    back.push(r.text.match(/, id (\S+);/)![1]!);
    expect(back.length).toBeLessThanOrEqual(22);
  }
  expect(back).toEqual(all.slice(2).map((m) => m.message_id));
}, 15_000);

today("no face is started", "the Go light client's copy of the tools and instructions is this face's own", async () => {
  // Behind? Run: bun mcp/light-catalogue.ts
  expect(await Bun.file(CATALOGUE).text()).toBe(await lightCatalogue());
  expect(await Bun.file(EXAMPLES).text()).toBe(await lightExamples());
  expect(await Bun.file(SESSION_EXAMPLES).text()).toBe(await lightSessionExamples());
});

both("ab_reset shows the launcher this session's own proof, never its bus credential", async () => {
  for (const proof of ["own-proof", undefined]) {
    const r = runs("#face@test"), ctl = control(() => new Response("11111111-1111-4111-8111-111111111111"));
    // The environment names another launcher's proof: only the session file's counts. The light client's tests put the
    // environment into that file; its own check is TestTheResetProofIsTheSessionFilesOwnOrNone.
    const got = await face(() => new Response("no", { status: 404 }), { AGENT_BUS_PUSH: "off", ...(LIGHT ? {} : { AGENT_BUS_RESET_PROOF: "another" }) }, () => ({
      AGENT_BUS_SESSION_FILE: r.mine({ AGENT_BUS_PUSH: "off", AGENT_BUS_TOKEN: "bus-credential", AGENT_BUS_CONTROL_ADDR: ctl.addr, AGENT_BUS_CONTROL_TOKEN: "ctl", ...(proof ? { AGENT_BUS_RESET_PROOF: proof } : {}) }) }));
    const said = await got.call("ab_reset", {});
    if (proof) {
      expect(said.isError).toBe(false);
      expect(ctl.asked[0]).toBe(`/reset Bearer ctl ${JSON.stringify({ name: "#face@test", proof })}`);
    } else {
      expect(said.isError).toBe(true);
      expect(said.text).toContain("End the session and start it again");
      expect(ctl.asked).toEqual([]);
    }
    expect(ctl.asked.join()).not.toContain("bus-credential");
  }
});

// The first call after the start is among these: the bus is asked before anything else.
both("a face calls a bus and a launcher on this machine directly, whatever proxy its environment names", async () => {
  const strays: string[] = [];
  const elsewhere = Bun.serve({ port: 0, hostname: "127.0.0.1", fetch: req => { strays.push(new URL(req.url).pathname); return new Response("elsewhere", { status: 502 }); } });
  cleanup.push(() => elsewhere.stop(true));
  for (const name of ["HTTP_PROXY", "http_proxy", "HTTPS_PROXY", "https_proxy", "ALL_PROXY", "all_proxy"]) {
    const ctl = control(() => new Response("named"));
    const got = await face(() => new Response("no", { status: 404 }), { AGENT_BUS_PUSH: "off", AGENT_BUS_CONTROL_ADDR: ctl.addr, AGENT_BUS_CONTROL_TOKEN: "ctl", [name]: `http://127.0.0.1:${elsewhere.port}` });
    expect((await got.call("ab_ls", {})).isError).toBe(false);
    expect((await got.call("ab_tab_title", { label: "x" })).text).toBe("named");
    expect(ctl.asked).toHaveLength(1);
  }
  expect(strays).toEqual([]);
}, 60_000);

today("the light client uses no proxy (docs/06-launchers.md#light-client)", "a face reaches a bus on another host through the proxy its environment names", async () => {
  const via: string[] = [];
  const proxy = Bun.serve({ port: 0, hostname: "127.0.0.1", fetch: req => {
    const url = new URL(req.url);
    via.push(url.host);
    return url.pathname === "/identity" ? Response.json({ protocol: 1, protocol_min: 1 }) : url.pathname === "/ls" ? Response.json([]) : Response.json({ name: "#face@test", kind: "agent", owner: "o" });
  } });
  cleanup.push(() => proxy.stop(true));
  const got = await face(() => new Response("no", { status: 404 }), { AGENT_BUS_ADDR: "http://bus.example.invalid", HTTP_PROXY: `http://127.0.0.1:${proxy.port}` });
  expect((await got.call("ab_ls", {})).isError).toBe(false);
  expect([...new Set(via)]).toEqual(["bus.example.invalid"]);
});
