import { afterEach, expect, test } from "bun:test";
import { Client } from "@modelcontextprotocol/sdk/client/index.js";
import { StdioClientTransport } from "@modelcontextprotocol/sdk/client/stdio.js";
import { mkdirSync, mkdtempSync, readFileSync, rmSync } from "node:fs";
import { join, resolve } from "node:path";
import { accountName } from "./bus.ts";
import { PERSON_TOOLS, personOffers, personRefusal } from "./person.ts";

// Ask AI's client MCP: the face as the person, on the account's own socket,
// with only the tools that read or change as them (T-78).
const account = accountName()!;
const scratch = resolve(import.meta.dir, "../../tmp/person-face");
const cleanup: (() => unknown)[] = [];
afterEach(async () => { for (const f of cleanup.splice(0).reverse()) await f(); });

const OFFERED = ["ab_ls", "ab_lock", "ab_lock_holders", "ab_lock_extend", "ab_kv_get", "ab_kv_set", "ab_kv_inc", "ab_bigfile_ls",
  "ab_schedule_list", "ab_schedule_get", "ab_send", "ab_call", "ab_reply"];

test("every face tool is offered or refused in person mode, and only reads, changes and messages are offered", () => {
  const served = [...readFileSync(join(import.meta.dir, "server.ts"), "utf8").matchAll(/name: ?"(ab_[a-z_]+)"/g)].map(m => m[1]!);
  expect(served.length).toBeGreaterThan(25);
  expect(Object.keys(PERSON_TOOLS).sort()).toEqual([...new Set(served)].sort());
  expect(Object.keys(PERSON_TOOLS).filter(personOffers).sort()).toEqual([...OFFERED].sort());
  // No inbox, no schedule sent later, the session's own name, and what removes, replaces or reaches host files.
  for (const t of ["ab_receipt", "ab_consume", "ab_schedule_add", "ab_schedule_edit", "ab_schedule_run",
    "ab_rename", "ab_kv_delete", "ab_kv_json", "ab_bigfile_put", "ab_bigfile_get", "ab_bigfile_rm", "ab_lock_release"]) expect(personOffers(t), t).toBe(false);
});

test("person mode starts only as the account itself: never beside a token, a session file, a name or a push", () => {
  const ok = { AGENT_BUS_MCP_PERSON: "1" };
  expect(personRefusal(ok, "alice")).toBeUndefined();
  expect(personRefusal({ ...ok, AGENT_BUS_ADDR: "/run/agent-bus/user-alice.sock" }, "alice")).toBeUndefined();
  expect(personRefusal({ AGENT_BUS_MCP_PERSON: "yes" }, "alice")).toContain("takes only the value 1");
  for (const key of ["AGENT_BUS_TOKEN", "AGENT_BUS_SESSION_FILE", "AGENT_BUS_NAME"]) expect(personRefusal({ ...ok, [key]: "x" }, "alice")).toContain(`refused beside ${key}`);
  expect(personRefusal({ ...ok, AGENT_BUS_PUSH: "claude" }, "alice")).toContain("takes no push");
  for (const addr of ["/run/agent-bus/bus.sock", "/run/agent-bus/user-bob.sock", "http://127.0.0.1:1", "user-alice.sock"]) {
    expect(personRefusal({ ...ok, AGENT_BUS_ADDR: addr }, "alice"), addr).toContain("only on the account's own socket");
  }
  expect(personRefusal(ok, "")).toContain("needs an account");
});

async function personFace(env: Record<string, string> = {}) {
  mkdirSync(scratch, { recursive: true });
  const dir = mkdtempSync(join(scratch, "face-"));
  cleanup.push(() => rmSync(dir, { recursive: true, force: true }));
  const seen: { path: string; auth: string | null }[] = [];
  const sent: { to: string; reply_to?: { name: string } }[] = [];
  const socket = join(dir, `user-${account}.sock`);
  const daemon = Bun.serve({ unix: socket, fetch: async (req) => {
    const url = new URL(req.url), q = url.searchParams;
    seen.push({ path: url.pathname, auth: req.headers.get("x-agent-bus-token") });
    if (url.pathname === "/identity") return Response.json({ protocol: 1, protocol_min: 1 });
    if (url.pathname === "/status") return Response.json({ you: account });
    // The registry resolves a name as the daemon does, case and all: any #runner/ spelling is the person's runner.
    if (url.pathname === "/lookup") {
      const name = q.get("name")!.toLowerCase();
      if (name.startsWith("#runner/")) return Response.json({ name: `#runner/${account}-user@test`, kind: "agent" });
      if (name === "#helper@test" || name === "#relay@test") return Response.json({ name, kind: "agent" });
      if (name === "#broken@test") return new Response("down", { status: 503 });
      return Response.json({ error: "not_found", message: `no such name: ${name}` }, { status: 404 });
    }
    if (url.pathname === "/send") {
      const body = await req.json() as { to: string; reply_to?: { name: string } };
      sent.push(body);
      return Response.json({ message_id: `m${sent.length}`, to: body.to });
    }
    if (url.pathname === "/consume") {
      // A relay's answer comes from a runner: replying to it would message the runner.
      const relayed = sent.at(-1)?.to === "#relay@test";
      return Response.json({ message_id: relayed ? "r2" : "r1", from: relayed ? "#runner/me" : "#helper@test", to: account, body: "pong", topic: q.get("topic"), tag: q.get("tag") });
    }
    // An Agent-backed card, a Service-backed template and its Service: a resource read would send, consume or fetch a secret.
    if (url.pathname === "/ls") return Response.json([{ name: "#helper@test", kind: "agent", owner: account },
      { name: "docs@test", kind: "resource", owner: account, resource: { uri: "bus://docs/a", source: "#helper@test" } },
      { name: "files@test", kind: "resource", owner: account, resource: { uri: "bus://files/{+p}", template: true, source: "svc@test" } },
      { name: "svc@test", kind: "service", owner: account, protocol: "mcp", addr: "http://127.0.0.1:9/mcp" }]);
    // Answered, so a face that registers is seen doing it rather than dying.
    if (url.pathname === "/register") return Response.json({ name: "#helper@test" });
    return new Response("unexpected", { status: 500 });
  } });
  cleanup.push(() => daemon.stop(true));
  const transport = new StdioClientTransport({
    command: process.execPath, args: [`${import.meta.dir}/server.ts`], stderr: "pipe",
    env: { PATH: process.env.PATH ?? "", HOME: dir, AGENT_BUS_MCP_PERSON: "1", AGENT_BUS_ADDR: socket, ...env },
  });
  const client = new Client({ name: "person-test", version: "1" });
  await client.connect(transport);
  cleanup.push(() => client.close());
  return { client, seen, sent };
}

type Result = { content: { text: string }[]; isError?: boolean };

test("the person-mode face lists and serves only its offered tools, as the account, and binds no push or channel", async () => {
  const { client, seen } = await personFace();
  expect(client.getServerCapabilities()?.experimental).toBeUndefined();
  expect(client.getInstructions()).toContain("as the signed-in person");
  const listed = (await client.listTools()).tools.map(t => t.name).sort();
  expect(listed).toEqual([...OFFERED].sort());
  const ls = await client.callTool({ name: "ab_ls", arguments: { all: true } }) as { content: { text: string }[]; isError?: boolean };
  expect(ls.isError).toBeFalsy();
  expect(ls.content[0]!.text).toContain("#helper@test");
  for (const name of ["ab_consume", "ab_receipt", "ab_rename", "ab_kv_delete", "ab_schedule_add"]) {
    const r = await client.callTool({ name, arguments: { to: "#runner/x@test", body: "stop", record: "r", key: "k" } }) as { content: { text: string }[]; isError?: boolean };
    expect(r.isError, name).toBe(true);
    expect(r.content[0]!.text).toBe(`${name} is not offered in Ask AI's person mode`);
  }
  // No resources: a read would message an Agent or forward a Service's secret, outside the tool rules.
  expect(client.getServerCapabilities()?.resources).toBeUndefined();
  for (const ask of [() => client.listResources(), () => client.listResourceTemplates(), () => client.readResource({ uri: "bus://docs/a" }),
    () => client.readResource({ uri: "bus://files/x" })]) {
    expect(await ask().then(() => "answered", (e: Error) => e.message)).toContain("Method not found");
  }
  await Bun.sleep(300);
  expect(seen.filter(s => /^\/(send|consume|secret)/.test(s.path))).toEqual([]);
  // The account socket names the caller: no credential rides on any request, and nothing reads an inbox.
  expect(seen.every(s => !s.auth)).toBe(true);
  expect(seen.map(s => s.path).filter(p => p !== "/identity" && p !== "/status")).toEqual(["/ls"]);
});

test("the person-mode face messages any agent as the account, and refuses a runner by the record its name resolves to", async () => {
  const { client, sent } = await personFace();
  const call = await client.callTool({ name: "ab_call", arguments: { to: "#helper@test", text: "status?" } }) as Result;
  expect(call.isError).toBeFalsy();
  expect(call.content[0]!.text).toContain("pong");
  // The answer comes back on the account's own route, not a session's.
  expect(sent[0]).toMatchObject({ to: "#helper@test", reply_to: { name: account } });
  const reply = await client.callTool({ name: "ab_reply", arguments: { message_id: "r1", text: "thanks" } }) as Result;
  expect(reply.isError).toBeFalsy();
  expect((await client.callTool({ name: "ab_send", arguments: { to: "#helper@test", text: "fyi" } }) as Result).isError).toBeFalsy();
  expect(sent.map(s => s.to)).toEqual(["#helper@test", "#helper@test", "#helper@test"]);
  // A runner in any spelling the registry resolves, and a target that cannot be checked: nothing is sent.
  for (const [name, to] of [["ab_send", "#RUNNER/Me"], ["ab_call", "#runner/me"], ["ab_send", `#Runner/${account}-user@test`], ["ab_call", "#broken@test"]] as const) {
    const r = await client.callTool({ name, arguments: { to, text: "stop" } }) as Result;
    expect(r.isError, to).toBe(true);
    expect(r.content[0]!.text, to).toMatch(to === "#broken@test" ? /^could not check whether #broken@test is a runner/ : new RegExp(`^#runner/${account}-user@test is a runner`));
  }
  expect(sent).toHaveLength(3);
  // A reply goes to whoever sent the answer: one from a runner is refused too.
  expect((await client.callTool({ name: "ab_call", arguments: { to: "#relay@test", text: "ask" } }) as Result).isError).toBeFalsy();
  const back = await client.callTool({ name: "ab_reply", arguments: { message_id: "r2", text: "stop" } }) as Result;
  expect(back.isError).toBe(true);
  expect(back.content[0]!.text).toMatch(new RegExp(`^#runner/${account}-user@test is a runner`));
  expect(sent.map(s => s.to)).toEqual(["#helper@test", "#helper@test", "#helper@test", "#relay@test"]);
});

test("the switch beside any other identity or a push stops the face before it serves", () => {
  for (const env of [{ AGENT_BUS_TOKEN: "t" }, { AGENT_BUS_SESSION_FILE: "/s.json" }, { AGENT_BUS_NAME: "#x@test" }, { AGENT_BUS_PUSH: "claude" },
    { AGENT_BUS_ADDR: "/run/agent-bus/bus.sock" }]) {
    const run = Bun.spawnSync([process.execPath, `${import.meta.dir}/server.ts`], {
      env: { PATH: process.env.PATH ?? "", AGENT_BUS_MCP_PERSON: "1", ...env }, stdin: "ignore", stdout: "pipe", stderr: "pipe", timeout: 15_000,
    });
    expect(run.exitCode, JSON.stringify(env)).toBe(2);
    expect(run.stdout.toString()).toBe("");
    expect(run.stderr.toString()).toContain("agent-bus-mcp: AGENT_BUS_MCP_PERSON");
  }
});
