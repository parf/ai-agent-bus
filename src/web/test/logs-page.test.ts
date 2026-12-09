// LOGW1: the Logs page reads the main #eventlog as the visitor, through the
// real handler and Ctx.call transport, against a fixture daemon.
import { afterAll, beforeAll, expect, test } from "bun:test";
import { makeHandler } from "../server.ts";
import { FRAME_WAIT_MS } from "../ui/frame.tsx";

const E = "#eventlog@fixture", X = "#eventlog/x@fixture";
// xonly holds a role on #eventlog/x alone.
const owner = "aaaaaaaa", reader = "dddddddd", stranger = "eeeeeeee", xonly = "ffffffff";
const now = "2026-12-09T10:10:00.000Z";
const LEVELS = ["alert", "warning", "notice"] as const;
// Entries as src/agents/shared/event_rings.py writes them: id, level, text, at, last_at, count.
const entry = (id: number, level: string, minute: number, count = 1) => {
  const at = `2026-12-09T10:0${minute}:00.000Z`;
  return { id, level, text: `<b>${level} ${id}</b>`, at, last_at: at, count };
};
type Logs = Record<string, ReturnType<typeof entry>[]>;
const stores: Record<string, Logs> = {
  [E]: {
    deploys: [entry(1, "alert", 1), entry(2, "warning", 2), entry(3, "notice", 3, 4)],
    ci: [entry(1, "alert", 4), entry(2, "warning", 5), entry(3, "notice", 6)],
  },
  [X]: {
    jobs: [entry(1, "alert", 7), entry(2, "warning", 8), entry(3, "notice", 9)],
    mail: [entry(1, "alert", 0), entry(2, "notice", 0)],
  },
};
const counts = (logs: Logs, log: string) => Object.fromEntries(LEVELS.map(l => [l, logs[log]!.filter(e => e.level === l).length]));
const summary = (logs: Logs, log: string) => ({ log, counts: counts(logs, log), latest_alert_at: logs[log]!.find(e => e.level === "alert")?.last_at ?? null });
// The answers of EventRings.read and EventRings.list: no other fields.
const answerOf = (logs: Logs, method: string, log?: string) => method === "list"
  ? { logs: Object.keys(logs).sort().map(l => summary(logs, l)), now }
  : { ...summary(logs, log!), rings: Object.fromEntries(LEVELS.map(l => [l, logs[log!]!.filter(e => e.level === l).reverse()])), now };
/** Each instance's own role check: Owner, Maintainers, read or write. */
const mayRead = (cred: string, to: string) => cred === owner || cred === reader || cred === xonly && to === X;

let visible = true;
// Slow paths: a send held this long, or a consume of a read of this log.
let slowSend = 0, slowRead = "";
// A daemon slow to answer the frame's own reads.
let slowStatus = 0, slowIdentity = 0;
const calls: { cred: string; to: string; method: string }[] = [];
const pending = new Map<string, unknown>();
let daemon: ReturnType<typeof Bun.serve>;
let handle: ReturnType<typeof makeHandler>;
beforeAll(() => {
  daemon = Bun.serve({ hostname: "127.0.0.1", port: 0, async fetch(req) {
    const url = new URL(req.url), cred = req.headers.get("X-Agent-Bus-Token") ?? "";
    const rec = (name: string) => ({ name, kind: "agent", owner: "owner@fixture", can_manage: cred === owner, readers: 1 });
    if (url.pathname === "/send") {
      const e = await req.json() as { to: string; body: string; tag: string };
      const call = JSON.parse(e.body) as { method: string; log?: string };
      calls.push({ cred, to: e.to, method: call.method });
      if (slowSend) await Bun.sleep(slowSend);
      if (call.log && call.log === slowRead) return Response.json({ id: "fixture" });
      // The instance's own role check: Owner, Maintainers, read or write.
      const answer = mayRead(cred, e.to) ? answerOf(stores[e.to]!, call.method, call.log) : { error: { code: "forbidden", text: "not allowed" } };
      pending.set(e.tag, answer);
      return Response.json({ id: "fixture" });
    }
    if (url.pathname === "/consume") {
      const tag = url.searchParams.get("tag")!;
      if (!pending.has(tag)) { await Bun.sleep(8000); return new Response(null, { status: 204 }); }
      const answer = pending.get(tag); pending.delete(tag);
      return Response.json({ body: JSON.stringify(answer) });
    }
    if (url.pathname === "/status" && slowStatus) await Bun.sleep(slowStatus);
    if (url.pathname === "/identity" && slowIdentity) await Bun.sleep(slowIdentity);
    const you = cred === owner ? "owner@fixture" : cred === reader ? "reader@fixture" : cred === xonly ? "xonly@fixture" : "stranger@fixture";
    const routes: Record<string, unknown> = {
      "/identity": { version: "fixture", owner: "daemon@fixture" },
      "/status": { you, daemon_owner: false },
      // Only the visitor's lookup of #eventlog finds the main instance; another
      // realm's #eventlog listed by /ls is never it.
      "/ls": visible ? [rec("#other@fixture"), rec("#eventlog@elsewhere"), rec("#eventlog/y@elsewhere"), rec(X), rec("#eventlog/a/b@fixture")] : [rec("#other@fixture")], "/inactive": [],
      "/users": [], "/names": [], "/groups": {}, "/holders": { locks: {} }, "/config": {},
    };
    if (url.pathname === "/lookup") return visible && url.searchParams.get("name") === "#eventlog" ? Response.json(rec(E)) : Response.json({ error: "no such name" }, { status: 404 });
    return url.pathname in routes ? Response.json(routes[url.pathname]) : Response.json({ error: "no fixture route" }, { status: 404 });
  } });
  handle = makeHandler({ daemon: daemon.url.toString(), listen: { hostname: "127.0.0.1", port: 0 }, dev: false });
});
afterAll(() => daemon?.stop(true));

async function page(query = "", cred = owner) {
  const response = await handle(new Request(`http://web.fixture/logs${query}`, { headers: { cookie: `agent_bus_session=${cred}` } }));
  expect(response.status).toBe(200);
  return response.text();
}
const shown = (html: string) => [...html.matchAll(/data-log-entry="([^"]+)"/g)].map(m => m[1]);
const tab = (html: string, text: string) => html.match(new RegExp(`>${text}<[^]*?class="count"[^>]*>(\\d+)<`))?.[1];

test("LOGW1 the Logs page lists the main #eventlog newest first, as the visitor, and only reads", async () => {
  calls.length = 0;
  const html = await page();
  expect(html).toContain('href="/logs" class="side-link " aria-current="page"');
  // The top bar names the visitor from the frame's own status read.
  expect(html).toMatch(/<a class="account-link" href="\/account">[^]*?<code>owner@fixture<\/code><\/a>/);
  expect(shown(html)).toEqual(["ci:3", "ci:2", "ci:1", "deploys:3", "deploys:2", "deploys:1"]);
  expect(html).toContain("&lt;b&gt;notice 3&lt;/b&gt;"); expect(html).not.toContain("<b>notice");
  expect(html).toMatch(/data-label="Repeats" class="num">4</);
  expect(tab(html, "All")).toBe("6"); expect(tab(html, "ci")).toBe("3"); expect(tab(html, "deploys")).toBe("3");
  expect(html).not.toContain("data-logs-fetched");
  expect(new Set(calls.map(c => c.method))).toEqual(new Set(["list", "read"]));
  expect(calls.every(c => c.cred === owner && (c.to === E || c.to === X))).toBe(true);
  expect(calls.filter(c => c.method === "read" && c.to === E)).toHaveLength(2);
});

test("LOGW1 level buttons are inclusive and the counts follow the other filters", async () => {
  const warn = await page("?level=warning%2B");
  expect(shown(warn)).toEqual(["ci:2", "ci:1", "deploys:2", "deploys:1"]);
  expect(tab(warn, "ci")).toBe("2"); expect(tab(warn, "All")).toBe("4");
  expect(warn).toContain(">warning+ (4)<"); expect(warn).toContain(">alert (2)<"); expect(warn).toContain(">notice+ (6)<");
  expect(warn).toContain("Counts from the last 6 entries fetched.");
  expect(shown(await page("?level=alert"))).toEqual(["ci:1", "deploys:1"]);
});

test("LOGW1 a log tag toggles its entries and search matches the text", async () => {
  const ci = await page("?log=ci");
  expect(shown(ci)).toEqual(["ci:3", "ci:2", "ci:1"]);
  expect(ci).toContain(">notice+ (3)<");
  expect(shown(await page())).toHaveLength(6);
  const found = await page("?q=WARNING");
  expect(shown(found)).toEqual(["ci:2", "deploys:2"]);
  expect(tab(found, "deploys")).toBe("1");
  // An unknown log is no filter.
  expect(shown(await page("?log=nope"))).toHaveLength(6);
});

test("LOGW1 a viewer without a role on #eventlog sees no log data", async () => {
  calls.length = 0;
  const html = await page("", stranger);
  expect(html).toContain("<p data-logs-not-allowed>Not allowed");
  expect(shown(html)).toEqual([]);
  expect(html).not.toContain("deploys"); expect(html).not.toContain("No live entries");
  expect(calls.map(c => c.method)).toEqual(["list", "list"]);
  expect(shown(await page("", reader))).toHaveLength(6);
  visible = false;
  try { expect(await page()).toContain("No #eventlog visible to you"); } finally { visible = true; }
});

test("LOGW1 an unknown or inherited level is no filter", async () => {
  for (const level of ["constructor", "toString", "__proto__", "x"]) expect(shown(await page(`?level=${level}`))).toHaveLength(6);
});

// The #eventlog requests share the 5 s bound: lookup, every send and every consume.
test("LOGW1 a slow #eventlog send ends within the 5 s bound", async () => {
  slowSend = 8000;
  const t = Date.now();
  try {
    const html = await page();
    expect(Date.now() - t).toBeLessThan(6500);
    expect(html).toContain("<p data-logs-unavailable>"); expect(shown(html)).toEqual([]);
  } finally { slowSend = 0; }
}, 15_000);

test("LOGW1 a log whose answer never comes is named, and the rest is shown in time", async () => {
  slowRead = "ci";
  const t = Date.now();
  try {
    const html = await page();
    expect(Date.now() - t).toBeLessThan(6500);
    expect(shown(html)).toEqual(["deploys:3", "deploys:2", "deploys:1"]);
    expect(html).toContain("Not read in time or refused: #eventlog ci.");
  } finally { slowRead = ""; }
}, 15_000);

// The frame's own waits for status and identity are bounded for every page.
test("a slow status or identity never holds the page past the frame's bound", async () => {
  for (const slow of ["status", "identity"] as const) {
    if (slow === "status") slowStatus = 8000; else slowIdentity = 8000;
    const t = Date.now();
    try {
      const html = await page();
      expect(Date.now() - t).toBeLessThan(FRAME_WAIT_MS + 1500);
      expect(shown(html)).toHaveLength(6);
      expect(html).toContain('<a href="/logs" class="side-link "');
    } finally { slowStatus = 0; slowIdentity = 0; }
  }
}, 30_000);

// LOGW1 instances: two instances, each with two logs at every level.
const inst = (html: string) => [...html.matchAll(/data-log-entry="([^"]+)" data-instance="([^"]+)"/g)].map(m => `${m[2]} ${m[1]}`);
const instTab = (html: string, name: string) => html.match(new RegExp(`<nav[^>]*aria-label="Instances"[^]*?>${name.replace("/", "\\/")}(?: \\([^)]*\\))?<[^]*?class="count"[^>]*>(\\d+)<`))?.[1];

test("LOGW1 the page opens on the main #eventlog; each instance is a tag counting its entries", async () => {
  const html = await page();
  expect(inst(html).every(e => e.startsWith("#eventlog "))).toBe(true);
  expect(inst(html)).toHaveLength(6);
  expect(html).toContain('aria-label="Instances"');
  expect(instTab(html, "#eventlog")).toBe("6"); expect(instTab(html, "#eventlog/x")).toBe("5");
  expect(html).not.toContain("elsewhere"); expect(html).not.toContain("#eventlog/a/b");
  // Selecting x adds its entries, each naming its instance, newest first.
  const both = await page("?inst=%23eventlog%2C%23eventlog%2Fx");
  expect(inst(both).slice(0, 3)).toEqual(["#eventlog/x jobs:3", "#eventlog/x jobs:2", "#eventlog/x jobs:1"]);
  expect(inst(both)).toHaveLength(11);
  expect(both).toContain('<td data-label="Instance"><code>#eventlog/x</code></td>');
  expect(tab(both, "All")).toBe("11"); expect(tab(both, "mail")).toBe("2");
  // The counts follow the other filters: warning+ hides notices.
  const warn = await page("?inst=%23eventlog%2Fx&level=warning%2B");
  expect(inst(warn)).toEqual(["#eventlog/x jobs:2", "#eventlog/x jobs:1", "#eventlog/x mail:1"]);
  expect(instTab(warn, "#eventlog/x")).toBe("3"); expect(instTab(warn, "#eventlog")).toBe("4");
  // A log tag toggles its entries across the selected instances.
  expect(inst(await page("?inst=%23eventlog%2C%23eventlog%2Fx&log=jobs"))).toEqual(["#eventlog/x jobs:3", "#eventlog/x jobs:2", "#eventlog/x jobs:1"]);
});

test("LOGW1 a role on one instance shows only that instance", async () => {
  const html = await page("", xonly);
  expect(html).toContain("<p data-logs-not-allowed>Not allowed: <code>#eventlog@fixture</code>");
  expect(inst(html)).toEqual([]);
  expect(html).toContain(">#eventlog (no access)<");
  expect(instTab(html, "#eventlog/x")).toBe("5");
  const x = await page("?inst=%23eventlog%2Fx", xonly);
  expect(inst(x)).toHaveLength(5);
  expect(inst(x).every(e => e.startsWith("#eventlog/x "))).toBe(true);
  expect(x).not.toContain("deploys"); expect(x).not.toContain("data-logs-not-allowed");
  // With no role anywhere: no log data at all.
  const none = await page("?inst=%23eventlog%2C%23eventlog%2Fx", stranger);
  expect(inst(none)).toEqual([]); expect(none).not.toContain("jobs"); expect(none).not.toContain("deploys");
});

test("LOGW1 an unselected instance sends only list, and its tag shows its live counts", async () => {
  calls.length = 0;
  const html = await page();
  // The main instance is read in full; #eventlog/x answers one list and no read.
  expect(calls.filter(c => c.to === X).map(c => c.method)).toEqual(["list"]);
  expect(calls.filter(c => c.to === E).map(c => c.method).sort()).toEqual(["list", "read", "read"]);
  expect(instTab(html, "#eventlog/x")).toBe("5");
  // Its count follows the level and log filters from list's totals.
  expect(instTab(await page("?level=alert"), "#eventlog/x")).toBe("2");
  // A search cannot narrow totals: the unselected tag is left uncounted.
  expect(await page("?q=alert")).toMatch(/>#eventlog\/x<\/a>/);
  // Selecting x reads it in full.
  calls.length = 0;
  await page("?inst=%23eventlog%2Fx");
  expect(calls.filter(c => c.to === X).map(c => c.method).sort()).toEqual(["list", "read", "read"]);
  expect(calls.filter(c => c.to === E).map(c => c.method)).toEqual(["list"]);
});
