// The actual page, cookie transport and shared subscription authorization.
// The private daemon fixture handles only local calls, with no mail or Slack service.
import { afterAll, beforeAll, expect, test } from "bun:test";
import { Subscriptions, SubscriptionError, type Row } from "../../agents/shared/subscriptions.ts";
import { makeHandler } from "../server.ts";

const IMAP = "#imap/work@fixture", SLACK = "#slack/work@fixture", DISCORD = "#discord/work@fixture", TALK = "#nc-talk/work@fixture";
const BARE = "#bare@fixture", LEGACY = "#legacy@fixture", BUS = "#bus";
const alice = "aaaaaaaa", maintainer = "bbbbbbbb", empty = "cccccccc";
const principal: Record<string, string> = { [alice]: "alice@fixture", [maintainer]: "maintainer@fixture", [empty]: "empty@fixture" };
const mine = "000000000001", foreign = "000000000002", invalid = "000000000003";
const created = "2026-12-09T20:00:00.000Z";
const makeRow = (id: string, owner: string, selector: Row["selector"]): Row => ({
  id, target: "inbox@fixture", selector, created_by: owner, created_at: created,
  filter: "<img src=x>", sent: 15, dropped: 3,
});
function fixture(name: string) {
  const rows = new Map<string, unknown>([
    [`sub.${mine}`, makeRow(mine, principal[alice]!, name === IMAP ? { folder: "Other Box" } : { channel: "C23" })],
    [`sub.${foreign}`, makeRow(foreign, "other@fixture", {})],
    [`sub.${invalid}`, { broken: true }],
  ]);
  const core = new Subscriptions({
    admits: async (_who, target) => target === "refused@fixture" ? "no" : "yes",
    kind: async () => "queue", load: async () => rows, counts: async () => {}, send: async () => "ok",
    create: async (key, row) => { rows.set(key, row); return true; },
    remove: async key => rows.delete(key),
  }, name, {
    validateSelector: () => {}, selectorMatches: () => true, warning: () => {},
    idFactory: () => "000000000004", clock: () => new Date(created),
  });
  return core;
}
const instances = new Map([IMAP, SLACK, DISCORD, TALK, LEGACY, BUS].map(name => [name, fixture(name)]));
const pending = new Map<string, { body: string; from: string; cred: string }>();
const calls: { cred: string; to: string; ask?: string; body: string }[] = [];
let daemon: ReturnType<typeof Bun.serve>;
let page: ReturnType<typeof makeHandler>;

beforeAll(async () => {
  await Promise.all([...instances.values()].map(agent => agent.reload()));
  daemon = Bun.serve({ hostname: "127.0.0.1", port: 0, async fetch(req) {
    const url = new URL(req.url), cred = req.headers.get("X-Agent-Bus-Token") ?? "";
    const you = principal[cred], managed = cred === maintainer;
    if (url.pathname === "/send") {
      const e = await req.json() as { to: string; ask?: string; body: string; tag: string };
      calls.push({ cred, to: e.to, ask: e.ask, body: e.body });
      const core = instances.get(e.to);
      let body: string;
      if (e.ask === "help") {
        body = e.to === BARE ? "A help-only agent."
          : e.to === LEGACY ? "sub list: show your subscriptions"
          : "Asks: help-json\nsub list: show your subscriptions";
      } else if (e.ask === "help-json") {
        const args = [{ name: "target" }, e.to === IMAP ? { name: "folder", optional: true } : { name: "channel" },
          ...(e.to === SLACK ? [{ name: "mentions", optional: true }] : e.to === TALK ? [{ name: "kinds", type: "list", optional: true }] : []), { name: "filter", optional: true }];
        body = JSON.stringify({
          description: "Fixture",
          config: { label: { help: "A setting." } },
          methods: e.to === IMAP || e.to === BUS
            ? { "sub list": {}, "sub add": e.to === BUS ? { args: [{ name: "args" }] } : { args }, "sub delete": {} }
            : { "sub.list": {}, "sub.add": { args }, "sub.delete": {} },
        });
      } else if (e.to === BUS && e.body.startsWith("read ")) {
        return new Response(null, { status: 404 });
      } else if (core && you) {
        const call = JSON.parse(e.body);
        const caller = { from: you, roles: managed ? ["maintainer"] : [], original_to: e.to };
        try {
          if (call.method === "sub.list") {
            const rows = core.list(caller);
            body = JSON.stringify(e.to === SLACK ? { ok: true, subs: rows }
              : e.to === DISCORD ? { ok: true, result: rows } : { subscriptions: rows });
          } else if (call.method === "sub.add") {
            const { method: _, target, filter, ...selector } = call;
            const { id } = await core.add(caller, target, selector, filter);
            body = e.to === IMAP ? `added ${id} -> ${target}` : JSON.stringify({ ok: true, id });
          } else if (call.method === "sub.delete") {
            await core.delete(caller, call.id);
            body = e.to === IMAP ? "deleted" : JSON.stringify({ ok: true, id: call.id });
          } else return new Response("unknown fixture method", { status: 400 });
        } catch (error) {
          if (!(error instanceof SubscriptionError)) throw error;
          body = JSON.stringify({ ok: false, error: error.code });
        }
      } else return new Response("no fixture agent", { status: 404 });
      pending.set(e.tag, { body, from: e.to, cred });
      return Response.json({ message_id: e.tag });
    }
    if (url.pathname === "/consume") {
      const tag = url.searchParams.get("tag")!;
      const reply = pending.get(tag);
      pending.delete(tag);
      return reply?.cred === cred ? Response.json({ body: reply.body, from: reply.from }) : new Response(null, { status: 204 });
    }
    const name = url.searchParams.get("name");
    const routes: Record<string, unknown> = {
      "/identity": { version: "fixture", owner: "owner@fixture" },
      "/status": { you, realm: "fixture" },
      "/lookup": { name, kind: "agent", owner: "owner@fixture", readers: 1, can_manage: managed },
      "/inactive": [], "/users": [], "/activity": [], "/activity/days": [],
      "/holders": { locks: {} }, "/config": {},
    };
    return url.pathname in routes ? Response.json(routes[url.pathname]) : new Response(null, { status: 404 });
  } });
  page = makeHandler({ daemon: daemon.url.toString(), listen: { hostname: "127.0.0.1", port: 0 }, dev: false });
});
afterAll(() => { daemon?.stop(true); for (const core of instances.values()) core.close(); });

const origin = "http://127.0.0.1:6781";
async function get(name: string, cred = alice) {
  const response = await page(new Request(`${origin}/agent?${new URLSearchParams({ name })}`, {
    headers: { cookie: `agent_bus_session=${cred}` },
  }));
  expect(response.status).toBe(200);
  return response.text();
}
function post(name: string, fields: Record<string, string>, cred = alice) {
  return page(new Request(origin + "/agent-subscription", {
    method: "POST", headers: { cookie: `agent_bus_session=${cred}`, host: "127.0.0.1:6781", origin },
    body: new URLSearchParams({ name, ...fields }),
  }));
}
const block = (html: string) => /<section [^>]*id="subscriptions">[\s\S]*?<\/section>/.exec(html)?.[0];

test("SUBW1 IMAP and Slack show only the viewer's rows and accent only an active listing", async () => {
  for (const [name, selector, field] of [[IMAP, "Other Box", "folder"], [SLACK, "C23", "channel"]]) {
    const html = await get(name!);
    expect(html.indexOf("Package settings")).toBeLessThan(html.indexOf("Status &amp; Policy"));
    expect(html).toMatch(/id="status">[\s\S]*?<\/section>\s*<section [^>]*id="subscriptions">/);
    const view = block(html);
    expect(view).toContain("subscriptions-active");
    for (const value of [mine, "inbox@fixture", selector, "alice@fixture", created, ">15<", ">3<", "&lt;img src=x&gt;", `name="sub-${field}"`]) {
      expect(view).toContain(value!);
    }
    expect(view).not.toContain(foreign);
    expect(view).not.toContain("other@fixture");
    expect(view).toContain(`aria-label="Delete subscription ${mine}"`);
    expect(block(await get(name!, empty))).toContain("No subscriptions to show.");
    expect(block(await get(name!, empty))).not.toContain("subscriptions-active");
    const managed = block(await get(name!, maintainer));
    expect(managed).toContain(`aria-label="Delete subscription ${foreign}"`);
    expect(managed).toContain("invalid_state");
  }
  const reads = calls.filter(call => call.body === '{"method":"sub.list"}');
  for (const name of [IMAP, SLACK]) expect(reads.filter(call => call.to === name).map(call => call.cred)).toEqual([alice, empty, empty, maintainer]);
});

test("SUBW1 a help-only agent has no block and gets only help, while plain help can offer sub.list", async () => {
  expect(block(await get(BARE))).toBeUndefined();
  expect(calls.filter(call => call.to === BARE).map(call => call.ask)).toEqual(["help"]);
  expect(block(await get(LEGACY))).toContain(mine);
  expect(calls.filter(call => call.to === LEGACY).map(call => call.ask)).toEqual(["help", undefined]);
  expect(block(await get(DISCORD))).toContain(mine);
});

test("SUBW1 uses the viewer for delete and leaves an agent's refusal visible", async () => {
  const denied = await post(IMAP, { action: "delete", id: foreign, roles: "owner" });
  expect(denied.status).toBe(403);
  expect(block(await denied.text())).toContain("not_author");
  expect((await post(IMAP, { action: "delete", id: mine })).status).toBe(303);
  expect(block(await get(IMAP))).not.toContain(mine);
  const repair = await post(IMAP, { action: "delete", id: foreign }, maintainer);
  expect(repair.status).toBe(303);
  expect(calls.filter(call => call.to === IMAP && call.body.includes("sub.delete")).map(call => call.cred))
    .toEqual([alice, alice, maintainer]);
  const damagedOnly = block(await get(IMAP, maintainer));
  expect(damagedOnly).toContain("invalid_state");
  expect(damagedOnly).not.toContain("subscriptions-active");
});

test("SUBW1 validates the add form and leaves destination admission to the agent", async () => {
  const add = { action: "add", "sub-target": "new@fixture", "sub-channel": "C23", "sub-mentions": "U1, U2", "sub-filter": "^a  b$" };
  for (const bad of [{ "sub-channel": "" }, { "sub-target": "https://bad.example" }, { "sub-mentions": "U1,,U2" }]) {
    expect((await post(SLACK, { ...add, ...bad })).status).toBe(400);
  }
  expect(calls.filter(call => call.to === SLACK && call.body.includes("sub.add"))).toHaveLength(0);
  const refused = await post(SLACK, { ...add, "sub-target": "refused@fixture" });
  expect(refused.status).toBe(400);
  expect(block(await refused.text())).toContain("admission_refused");
  const success = await post(SLACK, add);
  expect(success.status).toBe(303);
  expect(success.headers.get("Location")).toContain("#subscriptions");
  const last = calls.findLast(call => call.to === SLACK && call.body.includes("sub.add"))!;
  expect(last.cred).toBe(alice);
  expect(JSON.parse(last.body)).toEqual({ method: "sub.add", target: "new@fixture", channel: "C23", mentions: ["U1", "U2"], filter: "^a  b$" });
  expect(block(await get(SLACK))).toContain("new@fixture");
});

test("SUBW1 the kinds of a chat subscription have a field, and go to the agent as a list", async () => {
  expect(block(await get(TALK))).toContain('<label for="sub-kinds">Kinds (comma-separated)</label>');
  expect((await post(TALK, { action: "add", "sub-target": "new@fixture", "sub-channel": "C23", "sub-kinds": "edits, reactions" })).status).toBe(303);
  expect(JSON.parse(calls.findLast(call => call.to === TALK && call.body.includes("sub.add"))!.body))
    .toEqual({ method: "sub.add", target: "new@fixture", channel: "C23", kinds: ["edits", "reactions"] });
});

test("SUBW1 the implicit bus agent add names the log and uses the same section", async () => {
  const html = block(await get(BUS));
  expect(html).toContain('name="sub-log"');
  const result = await post(BUS, { action: "add", "sub-target": "inbox@fixture", "sub-log": "#watch@fixture" });
  expect(result.status).toBe(303);
  expect(calls.findLast(call => call.to === BUS && call.body.includes("sub.add"))?.body)
    .toBe('{"method":"sub.add","target":"inbox@fixture","log":"#watch@fixture"}');
});
