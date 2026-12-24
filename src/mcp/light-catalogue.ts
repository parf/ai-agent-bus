// The Go light client offers this face's tools under the same names, texts and
// schemas. They keep their one source here: tools.yaml, instructions.yaml and
// the schemas in server.ts. Go embeds the copy this writes, taken from what a
// running face answers. face.test.ts fails when the copy is behind.
// It also records how this face answers a set of calls, which the Go tools must
// answer alike. After changing a tool: bun mcp/light-catalogue.ts
import { ownBus } from "../launchers/bus-guard.ts";
import { createHash } from "node:crypto";
import { mkdirSync, mkdtempSync, readFileSync, rmSync, symlinkSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { fileURLToPath } from "node:url";
import general from "./instructions.yaml";

const go = (path: string) => fileURLToPath(new URL(`../internal/lightclient/${path}`, import.meta.url));
export const CATALOGUE = go("mcp/catalogue.json");
export const EXAMPLES = go("tools/stores/testdata/examples.json");
export const SESSION_EXAMPLES = go("tools/session/testdata/examples.json");

type Reply = { status?: number; body?: string; headers?: Record<string, string>; wait?: number };
type Replies = Record<string, Reply | Reply[]>; // several are given one after the other, the last one again and again
type Asked = { method: string; path: string; query?: Record<string, string>; body?: unknown; auth?: string };

/** This face, against a daemon that answers what replies says and notes what it was asked. */
async function face(dir: string, launcher?: (addr: string) => Record<string, string>) {
  const at: { replies: Replies; asked: Asked[]; inbox: string[] } = { replies: {}, asked: [], inbox: [] };
  const daemon = Bun.serve({ port: 0, hostname: "127.0.0.1", fetch: async (req) => {
    const url = new URL(req.url), path = url.pathname;
    if (path === "/identity") return Response.json({ protocol: 1, protocol_min: 1 });
    const query = Object.fromEntries(url.searchParams), body = await req.text();
    let sent: any = body;
    try { sent = JSON.parse(body); } catch { /* a bigfile's bytes */ }
    if (launcher && path === "/consume" && !query.inbox && !query.topic && !query.tag) { // the push, not a tool
      const next = at.inbox.shift();
      if (!next) await Bun.sleep(20);
      return new Response(next ?? null, { status: next ? 200 : 204 });
    }
    // Made anew for every read, and time left: neither can be compared.
    if (path === "/consume" && (!launcher || /^\d+(\.\d+)?ms$/.test(query.wait ?? ""))) delete query.wait;
    if (query.tag && !launcher) query.tag = "TAG";
    if (sent?.tag && !launcher) sent.tag = "TAG";
    const auth = req.headers.get("authorization");
    at.asked.push({ ...(auth ? { auth } : {}), method: req.method, path, ...(Object.keys(query).length ? { query } : {}), ...(body ? { body: sent } : {}) });
    const given = at.replies[path + (url.search && at.replies[path + url.search] ? url.search : "")];
    const r = Array.isArray(given) ? given.length > 1 ? given.shift() : given[0] : given;
    if (r?.wait) await Bun.sleep(r.wait);
    if (!r) return path === "/ls" ? Response.json([]) : path === "/register" ? Response.json({}) : new Response("unexpected", { status: 500 });
    return new Response(r.status === 204 ? null : r.body ?? "", { status: r.status ?? 200, headers: r.headers });
  } });
  const proc = Bun.spawn([process.execPath, fileURLToPath(new URL("server.ts", import.meta.url))], {
    env: ownBus({ PATH: process.env.PATH ?? "", AGENT_BUS_ADDR: `http://127.0.0.1:${daemon.port}`, AGENT_BUS_TOKEN: "t", AGENT_BUS_NAME: "#face@test", AGENT_BUS_BIGFILE_DIR: dir, ...launcher?.(`http://127.0.0.1:${daemon.port}`) }),
    stdin: "pipe", stdout: "pipe", stderr: "ignore",
  });
  const lines = proc.stdout.pipeThrough(new TextDecoderStream()).getReader();
  let seen = "", id = 0;
  const say = (message: object) => { proc.stdin.write(JSON.stringify({ jsonrpc: "2.0", ...message }) + "\n"); proc.stdin.flush(); };
  const until = async (wanted: (line: any) => boolean) => {
    for (;;) {
      for (let end; (end = seen.indexOf("\n")) >= 0;) {
        const answer = JSON.parse(seen.slice(0, end));
        seen = seen.slice(end + 1);
        if (wanted(answer)) return answer;
      }
      const { value, done } = await lines.read();
      if (done) throw new Error("the face ended without an answer");
      seen += value;
    }
  };
  const ask = (method: string, params: object) => {
    const mine = ++id;
    say({ id: mine, method, params });
    return until((line) => line.id === mine);
  };
  // push has one message pushed, and returns once the runtime has it.
  const push = (message: { message_id: string }) => {
    at.inbox.push(JSON.stringify(message));
    return until((line) => line.params?.meta?.message_id === message.message_id);
  };
  await ask("initialize", { protocolVersion: "2025-11-25", capabilities: {}, clientInfo: { name: "catalogue", version: "1" } });
  if (launcher) say({ method: "notifications/initialized" });
  return { ask, push, at, stop: async () => { proc.kill(); await proc.exited; daemon.stop(true); } };
}

export async function lightCatalogue(): Promise<string> {
  const f = await face("");
  try {
    return JSON.stringify({ instructions: general, tools: (await f.ask("tools/list", {})).result.tools }, null, 1) + "\n";
  } finally { await f.stop(); }
}

const L = { record: "r@h", name: "n" }, ok = (body: string): Reply => ({ body });
const no = (status: number, error: string, kind?: string): Reply => ({ status, body: JSON.stringify({ error, kind }) });
const value = "value\n", sum = createHash("sha256").update(value).digest("hex");
const row = (more = "") => ok(`{"record":"r@h","name":"n","size":6,"sha256":"${sum}","held":"disk","expires":"2026-12-23T00:00:00Z"${more}}`);
const got: Reply = { body: value, headers: { "X-Bigfile-Sha256": sum, "X-Bigfile-Held": "disk", "X-Bigfile-Expires": "2026-12-23T00:00:00Z" } };
const cards = (...resources: object[]) => ok(JSON.stringify(resources.map((r: any, i) => ({ name: `card${i}`, kind: "resource", owner: "o", ...r }))));
const mail = (more: object) => ok(JSON.stringify({ message_id: "m", from: "#r@h", to: "#face@test", topic: "resources/read", tag: "TAG", body: "", at: "2026-12-22T00:00:00Z", ...more }));
const sent = ok('{"message_id":"m","from":"#face@test","to":"#r@h","body":"","at":"2026-12-22T00:00:00Z"}');

// A name is a tool; one with a slash is an MCP method. DIR stands for the allowed directory.
const calls: [string, Record<string, unknown>, Record<string, Reply>?][] = [
  ["ab_lock", { ...L, ttl: "30s" }, { "/lock": ok('{"granted":true,"holder":"#face@test","left":"30s"}') }],
  ["ab_lock", { ...L, ttl: "30s", wait: "5s" }, { "/lock": { status: 204 } }],
  ["ab_lock", { ...L, ttl: "30s", try: true, wait: 5 }, { "/try-lock": ok('{ "granted": false, "note": "\\u003cbusy\\u003e \\u2028" }') }],
  ["ab_lock", { ...L, ttl: "30s", try: "true" }, { "/lock": no(409, "held by #x@h", "held") }],
  ["ab_lock", { ...L }], ["ab_lock", { ...L, ttl: 30 }], ["ab_lock", { ...L, ttl: "1s", wait: 5 }], ["ab_lock", { record: " ", name: "n", ttl: "1s" }],
  ["ab_lock_release", L, { "/release": ok('{"released":true}') }],
  ["ab_lock_release", { ...L, force: true }, { "/release-force": no(403, "not yours", "acl") }],
  ["ab_lock_release", { record: "r@h" }],
  ["ab_lock_holders", { record: "r&x=1@h" }, { "/holders": ok("[]") }], ["ab_lock_holders", {}],
  ["ab_lock_extend", { ...L, ttl: "9s" }, { "/extend": { status: 500, body: "a stack" } }], ["ab_lock_extend", L],
  ["ab_kv_get", L, { "/kv": ok('{"record":"r@h","name":"n","value":9007199254740993}') }],
  ["ab_kv_get", { ...L, kind: "json" }, { "/kv": ok('{"value":{"b":1.50,"a":[1e3,-0,null,"\\u00e9\\t"]}}') }],
  ["ab_kv_get", { ...L, kind: 7 }], ["ab_kv_get", { name: "n" }], ["ab_kv_get", L, { "/kv": { status: 404, body: "no such name" } }],
  ["ab_kv_set", { ...L, value: "<v>" }, { "/kv/set": ok('{"written":true}') }],
  ["ab_kv_set", { ...L, value: { z: 1, a: null }, kind: "json", how: "add" }, { "/kv/set": ok('{"written":false}') }],
  ["ab_kv_set", { ...L, value: null }, { "/kv/set": no(400, "a value is a string") }],
  ["ab_kv_set", L, { "/kv/set": no(400, "a value is a string") }], ["ab_kv_set", { ...L, value: 1, how: 1 }],
  ["ab_kv_delete", { ...L, kind: "int" }, { "/kv/delete": ok('{"deleted":true}') }], ["ab_kv_delete", {}],
  ["ab_kv_inc", L, { "/kv/inc": ok('{"value":1}') }], ["ab_kv_inc", { ...L, n: -5 }, { "/kv/inc": ok('{"value":-4}') }],
  ["ab_kv_inc", { ...L, n: "x" }, { "/kv/inc": no(400, "n is an integer") }], ["ab_kv_inc", { ...L, name: "" }],
  ["ab_kv_json", { ...L, ops: [{ op: "push", key: "q", value: [1] }] }, { "/kv/json": ok('{"taken":[]}') }],
  ["ab_kv_json", L, { "/kv/json": no(400, "ops is a list") }],
  ["ab_schedule_add", { record: "r@h", in: "5m", target: "#x@h", body: "hi", max_runs: 3, disabled: false, extra: 1 }, { "/schedule/add": ok('{"id":"s1"}') }],
  ["ab_schedule_add", { record: "r@h", target: "#x@h", body: "" }, { "/schedule/add": no(400, "give one of expr, in, at", "schedule") }],
  ["ab_schedule_add", { record: "r@h", expr: 5 }], ["ab_schedule_add", {}],
  ["ab_schedule_list", {}, { "/schedule/list": ok("[]") }], ["ab_schedule_list", { record: "r@h" }, { "/schedule/list": ok("[]") }], ["ab_schedule_list", { record: 1 }],
  ["ab_schedule_get", { id: "s/1" }, { "/schedule": no(404, "no schedule s/1", "unknown") }], ["ab_schedule_get", {}],
  ["ab_schedule_edit", { id: "s1", at: "10:00", target: "#x@h", body: "b", until: "2027-01-01T00:00:00Z", max_late: "5m" }, { "/schedule/edit": ok('{"id":"s1"}') }],
  ...["enable", "disable", "run", "delete"].map((v): [string, Record<string, unknown>, Record<string, Reply>] => [`ab_schedule_${v}`, { id: "s1" }, { [`/schedule/${v}`]: ok('{"id":"s1"}') }]),
  ["ab_schedule_run", { id: "" }],
  ["ab_bigfile_ls", { record: "r@h" }, { "/bigfile/list": ok(`{"record":"r@h","more":1,"keys":[{"name":"n","size":6,"sha256":"${sum}","held":"disk","expires":"x","by":"y"}]}`) }],
  ["ab_bigfile_ls", { record: "r@h" }, { "/bigfile/list": no(403, "not admitted", "acl") }], ["ab_bigfile_ls", {}],
  ["ab_bigfile_rm", L, { "/bigfile/delete": ok('{"record":"r@h","name":"n","deleted":false,"more":1}') }], ["ab_bigfile_rm", { record: "r@h", name: "é".repeat(129) }],
  ["ab_bigfile_put", { ...L, input_path: "in" }, { "/bigfile": row(',"replaced":true') }],
  ["ab_bigfile_put", { ...L, input_path: "DIR/link-in", ttl: "1d12h", memory: true }, { "/bigfile": row(',"replaced":false') }],
  ["ab_bigfile_put", { ...L, input_path: "in" }, { "/bigfile": no(409, "over the cap", "big") }],
  ...["1.5h", "0s", "31d", "10", "99999999999999999999d"].map((ttl): [string, Record<string, unknown>] => ["ab_bigfile_put", { ...L, input_path: "in", ttl }]),
  ["ab_bigfile_put", { ...L, input_path: "in", memory: "yes" }], ["ab_bigfile_put", L],
  ...["empty", "missing", "link-out", "dir-out/secret", "DIR/../outside/secret", "DIR/sub/../in", "..\\in", "/etc/passwd", "DIR-outside/secret", "sub", "fifo", " "].map((input_path): [string, Record<string, unknown>] => ["ab_bigfile_put", { ...L, input_path }]),
  ["ab_bigfile_get", { ...L, output_path: "new" }, { "/bigfile": got }], ["ab_bigfile_get", { ...L, output_path: "DIR/sub/new" }, { "/bigfile": got }],
  ["ab_bigfile_get", { ...L, output_path: "new" }, { "/bigfile": no(404, "no bigfile n", "unknown") }],
  ...["link-in", "link-out", "dir-out/new", "missing/new", "sub", "fifo", "../new", "/etc/new", "DIR"].map((output_path): [string, Record<string, unknown>] => ["ab_bigfile_get", { ...L, output_path }]),
  ["ab_bigfile_get", L],
  ["resources/list", {}, { "/ls": cards({ descr: "a <note>", resource: { uri: "md://n/a.md", mimeType: "text/markdown", size: 3, title: "A", icons: [{ src: "x" }], annotations: { priority: 1 } } }, { resource: { uri: "md://n/{+p}", template: true, name: "All" } }, {}) }],
  ["resources/templates/list", {}, { "/ls": cards({ resource: { uri: "md://n/a.md" } }, { descr: "d", resource: { uri: "md://n/{+p}", template: true, name: "All" } }) }],
  ["resources/list", {}, { "/ls": no(403, "no", "acl") }],
  ["resources/read", { uri: "md://n/zz" }, { "/ls": cards({ resource: { uri: "md://n/a.md", source: "#r@h" } }, { resource: { uri: "md://n/{p}.md", template: true, source: "#r@h" } }) }],
  ["resources/read", { uri: "md://n/a/b.md" }, { "/ls": cards({ allow: ["*"], resource: { uri: "md://n/{+p}", template: true, source: "#r@h", mimeType: "text/markdown" } }), "/send": sent, "/consume": mail({ body: "# <plain>" }) }],
  ["resources/read", { uri: "md://a" }, { "/ls": cards({ resource: { uri: "md://a", source: "#r@h" } }), "/send": sent, "/consume": mail({ body: '{"contents":[{"uri":"md://a","blob":"AA=="}],"ttlMs":500,"cacheScope":"public","more":1}' }) }],
  ["resources/read", { uri: "md://a" }, { "/ls": cards({ allow: ["*"], resource: { uri: "md://a", source: "#r@h" } }), "/send": sent, "/consume": mail({ body: '{"contents":[{"uri":"md://a","text":""}],"cacheScope":"private"}' }) }],
  ["resources/read", { uri: "md://a" }, { "/ls": cards({ resource: { uri: "md://a", source: "#r@h" } }), "/send": sent, "/consume": mail({ body: '{"contents":[]}' }) }],
  ["resources/read", { uri: "md://a" }, { "/ls": cards({ resource: { uri: "md://a", source: "#r@h" } }), "/send": sent, "/consume": mail({ receipt: "done" }) }],
  ["resources/read", { uri: "md://a" }, { "/ls": cards({ resource: { uri: "md://a", source: "#r@h" } }), "/send": no(403, "not admitted", "acl") }],
  ["resources/read", { uri: "md://a" }, { "/ls?kind=resource": cards({ resource: { uri: "md://a", source: "up@h" } }), "/ls?kind=service": ok('[{"name":"up@h","kind":"service","owner":"o","protocol":"http","addr":"x"}]') }],
  ["resources/read", { uri: "md://a" }, { "/ls?kind=resource": cards({ resource: { uri: "md://a", source: "up@h" } }), "/ls?kind=service": ok('[{"name":"up@h","kind":"service","owner":"o","protocol":"MCP","addr":"http://127.0.0.1:1/"}]'), "/secret": no(403, "private", "private") }],
];

/** The allowed directory the examples speak of; the Go test lays out the same. */
function layout(top: string): string {
  const dir = join(top, "allowed"), outside = join(top, "allowed-outside");
  mkdirSync(join(dir, "sub"), { recursive: true });
  mkdirSync(outside);
  writeFileSync(join(outside, "secret"), "s");
  writeFileSync(join(dir, "in"), value);
  writeFileSync(join(dir, "empty"), "");
  symlinkSync(join(dir, "in"), join(dir, "link-in"));
  symlinkSync(join(outside, "secret"), join(dir, "link-out"));
  symlinkSync(outside, join(dir, "dir-out"));
  if (Bun.spawnSync(["mkfifo", join(dir, "fifo")]).exitCode !== 0) throw new Error("mkfifo failed");
  return dir;
}

export async function lightExamples(): Promise<string> {
  const base = fileURLToPath(new URL("../../tmp", import.meta.url));
  mkdirSync(base, { recursive: true });
  const top = mkdtempSync(join(base, "light-")), out: unknown[] = [];
  const dir = layout(top), f = await face(dir);
  try {
    for (const [name, args, replies = {}] of calls) {
      f.at.replies = replies;
      f.at.asked = [];
      const given = JSON.parse(JSON.stringify(args).replaceAll("DIR", dir));
      const a = name.includes("/") ? await f.ask(name, given) : await f.ask("tools/call", { name, arguments: given });
      out.push({ name, args, replies, asked: f.at.asked, answer: JSON.parse(JSON.stringify(a.error ? { error: a.error } : a.result).replaceAll(dir, "DIR")) });
      if (name === "ab_bigfile_get" && !a.result.isError && readFileSync(given.output_path.startsWith("/") ? given.output_path : join(dir, given.output_path), "utf8") !== value) throw new Error("not downloaded");
    }
  } finally {
    await f.stop();
    rmSync(top, { recursive: true, force: true });
  }
  return `[\n${out.map((x) => JSON.stringify(x)).join(",\n")}\n]\n`;
}

// What a session does as itself. One face answers all of them in this order, as a launcher's Claude session has it:
// the inbox is pushed, and the launcher's control endpoint is the same fake.
const to = (name: string, more: object = {}) => ok(JSON.stringify({ message_id: "5e4d", from: "#face@test", to: name, body: "", at: "2026-12-22T00:00:00Z", ...more }));
const note = (id: string, more: object = {}) => ok(JSON.stringify({ message_id: id, from: "#w@h", to: "#face@test", topic: "t", tag: "g", body: "hi\nthere", at: "2026-12-22T00:00:00Z", deadline: "0001-01-01T00:00:00Z", ...more }));
const none: Reply = { status: 204 }, armed = "0b0b0b0b-1111-2222-3333-444444444444";
const records = ok(JSON.stringify([
  { name: "#a@h", kind: "agent", owner: "o", descr: "does <a>  ", readers: 2, queued: 3, script: "run.py", last_used: "2999-01-01T00:00:00Z", config_sha: "0123456789abcdef" },
  { name: "#b@h", kind: "agent", owner: "o", readers: 0 }, { name: "#c@h", kind: "agent", owner: "o", descr: "" },
  { name: "#d@h", kind: "agent", owner: "o", readers: 1, status: "down", descr: "off" }, { name: "#e@h", kind: "agent", owner: "o", readers: 1, status: "active" },
  { name: "s@h", kind: "service", owner: "o", protocol: "https", addr: "h:1", descr: "S", readers: 1, queued: 1 }, { name: "z@h", kind: "service", owner: "o", protocol: "ssh", status: "retired" },
  { name: "q@h", kind: "queue", owner: "o", readers: 1, queued: 0 },
  { name: "k@h", kind: "resource", owner: "o", descr: "a card", resource: { uri: "md://k", mimeType: "text/markdown", source: "#a@h", size: 4, icons: [{ src: "x" }] } },
  { name: "l@h", kind: "resource", owner: "o", resource: { uri: "md://l/{+p}", template: true } },
]));
const pushed = (id: string, more?: object) => JSON.parse(note(id, more).body!);
// A name, its arguments, what the bus answers, and what is pushed before.
const session: [string, Record<string, unknown>, Replies?, { message_id: string }[]?][] = [
  ["ab_ls", {}, { "/ls": records }], ["ab_ls", { all: true }, { "/ls": records }], ["ab_ls", { kind: "resource" }, { "/ls": records }], ["ab_ls", { all: "true" }, { "/ls": records }],
  ["ab_ls", {}, { "/ls": ok("[]") }], ["ab_ls", { all: true }, { "/ls": ok("[]") }], ["ab_ls", { kind: 5 }], ["ab_ls", { kind: "nope" }, { "/ls": no(400, "no such kind", "kind") }],
  ["ab_send", { to: "o", text: "hi <there>" }, { "/send": to("o@h") }],
  ["ab_send", { to: "o", text: "x", topic: "a topic", tag: "t1" }, { "/send": to("o@h", { readers: 1 }) }],
  ["ab_send", { to: "q", text: "x", topic: "only" }, { "/send": to("q@h", { readers: 0 }) }], ["ab_send", { to: "q", text: " y", tag: "only" }, { "/send": to("q@h") }],
  ["ab_send", { to: "#a", text: "x" }, { "/send": to("#a@h", { readers: 1 }), "/lookup": ok('{"name":"#a@h","kind":"agent"}'), "/may-send": ok('{"who":"#a@h","may_send":false}') }],
  ["ab_send", { to: "#b", text: "x" }, { "/send": to("#b@h", { readers: 0 }), "/lookup": ok('{"name":"#b@h","kind":"agent"}'), "/may-send": ok('{"who":"#b@h","may_send":true}') }],
  ["ab_send", { to: "#c", ask: "help" }, { "/send": to("#c@h"), "/lookup": no(404, "no such name") }],
  ["ab_send", { to: "#c", ask: "help", text: "x" }], ["ab_send", { to: "#c", ask: "image" }], ["ab_send", { to: "#c", ask: 1 }], ["ab_send", { to: "#c", ask: "help", text: 1 }], ["ab_send", { ask: "mcp" }],
  ["ab_send", { to: "o" }], ["ab_send", { to: "o", text: " " }], ["ab_send", { text: "x" }], ["ab_send", { to: "o", text: "x", topic: 1 }], ["ab_send", { to: "o", text: "x", tag: [] }],
  ["ab_send", { to: "x", text: "x" }, { "/send": no(404, "no such name x", "unknown") }], ["ab_send", { to: "x", text: "x" }, { "/send": { status: 403, body: "not admitted" } }],
  ["ab_call", { to: "o", text: "q?" }, { "/send": to("o@h", { readers: 1 }), "/consume": note("a1", { body: "the answer" }) }],
  ["ab_call", { to: "o", text: "q?", topic: "mine", wait: "1.5s" }, { "/send": to("o@h"), "/consume": [none, note("a2", { receipt: "ack", body: "", re: "5e4d" }), note("a3")] }],
  ["ab_call", { to: "o", ask: "help-json", wait: " 2m " }, { "/send": to("o@h"), "/consume": note("a4", { from: "odd name", receipt: "done", body: "", re: "0123456789abcdef" }) }],
  ["ab_call", { to: "o", text: "q?" }, { "/send": to("o@h", { readers: 0 }), "/consume": no(409, "nobody reads o@h", "no_readers") }],
  ["ab_call", { to: "o", text: "q?", wait: "60ms" }, { "/send": to("o@h"), "/consume": [{ ...none, wait: 80 }] }],
  ["ab_call", { to: "o", text: "q?" }, { "/send": to("o@h"), "/consume": [note("a5", { ask: "status", body: "", from: "o" }), note("a6")] }],
  ["ab_call", { to: "#a", text: "q?" }, { "/lookup": ok('{"name":"#a@h","kind":"agent"}'), "/may-send": ok('{"who":"#a@h","may_send":false}') }],
  ["ab_call", { to: "o", text: "q?" }, { "/send": no(403, "not admitted", "acl") }],
  ...["0", "0s", "2m30s", "5.1m", "10", "1h", "-1s", "soon"].map((wait): [string, Record<string, unknown>] => ["ab_call", { to: "o", text: "x", wait }]),
  ["ab_call", { to: "o" }], ["ab_call", { text: "x" }], ["ab_call", { to: "o", text: "x", wait: 5 }], ["ab_call", { to: "o", text: "x", topic: 5 }], ["ab_call", { to: "o", ask: "nope" }],
  ["ab_consume", {}, {}, [pushed("p1"), pushed("p2", { topic: "" })]], ["ab_consume", {}],
  ["ab_consume", {}], ["ab_consume", { inbox: null, topic: "", wait: 5 }],
  ["ab_consume", { topic: "t", tag: "g" }, { "/consume": note("c1") }], ["ab_consume", { tag: "g", wait: "0s" }, { "/consume": none }], ["ab_consume", { inbox: "q@h", wait: "soon" }, { "/consume": no(400, "wait is a duration", "wait") }],
  ["ab_consume", { inbox: "q@h" }, { "/consume": note("c2", { receipt: "ack", body: "", re: "x y" }) }],
  ["ab_consume", { topic: "t" }, { "/consume": [note("c3", { receipt: "ack", body: "" }), note("c4", { roles: ["owner", "a b"], deadline: "2026-12-22T10:00:00.1239Z", reply_to: { name: "#z@h", topic: "zt" } })] }],
  ["ab_consume", { topic: "t" }, { "/consume": note("c5", { receipt: "done", body: "", re: "x" }) }], ["ab_consume", { topic: "t" }, { "/consume": [note("c6", { receipt: "ack", body: "" }), none] }],
  ["ab_consume", { inbox: "q@h" }, { "/consume": note("c7", { ask: "help", body: "", to: "q@h" }) }],
  ["ab_consume", { inbox: " " }], ["ab_consume", { inbox: 1 }], ["ab_consume", { topic: 1 }], ["ab_consume", { tag: 1 }], ["ab_consume", { tag: "x", wait: 1 }],
  ["ab_reply", { message_id: "c1", text: "yes" }, { "/send": to("#w@h") }], ["ab_reply", { message_id: "c4", text: "yes" }, { "/send": to("#z@h") }], ["ab_reply", { message_id: "a1", text: "x" }, { "/send": no(403, "not admitted", "acl") }],
  ["ab_reply", { message_id: "never", text: "x" }], ["ab_reply", { message_id: "c1" }], ["ab_reply", { text: "x" }], ["ab_reply", { message_id: 1, text: "x" }],
  ["ab_receipt", { message_id: "c1", kind: "ack" }, { "/send": to("#w@h") }], ["ab_receipt", { message_id: "p1", kind: "done", to: "#p@h", topic: "pt", tag: "pg" }, { "/send": to("#p@h") }],
  ["ab_receipt", { message_id: "p1", kind: "done", to: "#p@h", topic: "" }, { "/send": to("#p@h") }], ["ab_receipt", { message_id: "p1", kind: "seen", to: "#p@h" }, { "/send": no(400, "a receipt is ack or done", "receipt") }],
  ["ab_receipt", { message_id: "never", kind: "ack" }], ["ab_receipt", { message_id: "c1" }], ["ab_receipt", { message_id: "c1", kind: "ack", to: "" }], ["ab_receipt", { message_id: "c1", kind: "ack", to: "#p@h", tag: 1 }],
  ["ab_tab_title", {}, { "/label": ok('{"current":"a","recommended":"b"}') }], ["ab_tab_title", { label: "W1B <T>" }, { "/label": ok('{"current":"W1B <T>","recommended":"b"}') }],
  ["ab_tab_title", { label: "x" }, { "/label": { status: 400, body: "request body too large" } }], ["ab_tab_title", { label: 1 }], ["ab_tab_title", { label: "" }, { "/label": ok('{"current":"a","recommended":"b"}') }],
  ["ab_reset", { reason: "a new task" }, { "/reset": ok(armed + "\n") }], ["ab_reset", { account: 3 }, { "/reset": ok(armed) }], ["ab_reset", {}, { "/reset": { status: 409, body: "a rename is under way" } }],
  ...[0, 6, 1.5, "2", "3", null, true].map((account): [string, Record<string, unknown>] => ["ab_reset", { account }]), ["ab_reset", { reason: 1 }],
  ["ab_rename", { name: "New Title" }, { "/rename": ok("now #claude/new-title@h") }], ["ab_rename", {}, { "/rename": { status: 400, body: "Rename the session first, or pass a name to ab_rename" } }],
];

export async function lightSessionExamples(): Promise<string> {
  const base = fileURLToPath(new URL("../../tmp", import.meta.url));
  mkdirSync(base, { recursive: true });
  const dir = mkdtempSync(join(base, "light-")), file = join(dir, "bus-env.json"), out: unknown[] = [];
  const f = await face("", (addr) => {
    writeFileSync(file, JSON.stringify({ AGENT_BUS_NAME: "#face@test", AGENT_BUS_TOKEN: "t", AGENT_BUS_ADDR: addr, AGENT_BUS_PUSH: "claude", AGENT_BUS_RUNTIME: "claude", AGENT_BUS_CWD: "/w", AGENT_BUS_CONTROL_ADDR: addr, AGENT_BUS_CONTROL_TOKEN: "control", AGENT_BUS_RESET_PROOF: "proof" }), { mode: 0o600 });
    return { AGENT_BUS_SESSION_FILE: file, AGENT_BUS_RESET_ACCOUNT: "1", AGENT_BUS_PUSH_FIRST_READ_MS: "0" };
  });
  try {
    for (const [name, args, replies = {}, before = []] of session) {
      for (const m of before) await f.push(m);
      f.at.replies = structuredClone(replies);
      f.at.asked = [];
      const a = await f.ask("tools/call", { name, arguments: args });
      // The commit of a reset follows its answer.
      for (let i = 0; name === "ab_reset" && !a.result.isError && f.at.asked.length < 2; i++) { if (i > 200) throw new Error("no commit"); await Bun.sleep(10); }
      out.push(JSON.parse(JSON.stringify({ name, args, replies, pushed: before, asked: f.at.asked, answer: a.result })
        .replace(/call-[0-9a-f-]{36}/g, "TAG").replace(/(already pushed at )[^,]+/g, "$1TIME")));
    }
  } finally {
    await f.stop();
    rmSync(dir, { recursive: true, force: true });
  }
  return `[\n${out.map((x) => JSON.stringify(x)).join(",\n")}\n]\n`;
}

if (import.meta.main) {
  await Bun.write(CATALOGUE, await lightCatalogue());
  await Bun.write(EXAMPLES, await lightExamples());
  await Bun.write(SESSION_EXAMPLES, await lightSessionExamples());
}
