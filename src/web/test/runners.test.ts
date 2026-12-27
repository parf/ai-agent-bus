// The Runners pages against a disposable daemon and a fake runner that answers
// `status` and `reload` from its own inbox, as agent-bus-runner does
// (Plans/R1.0-Release/runner/web-face.md#acceptance-checklist).
import { createHash } from "node:crypto";
import { afterAll, beforeAll, expect, test } from "bun:test";
import { mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync, existsSync } from "node:fs";
import { join, resolve } from "node:path";
import { tmpdir, userInfo } from "node:os";
import { makeHandler } from "../server.ts";
import { waits, currentRunnerAnswer, isRunner, bundledPack, packDir } from "../pages/runners.tsx";
import { fixtureEnv } from "./fixture-env.ts";
import { PAGE_SIZE } from "../pagination.ts";

const ORIGIN = "http://127.0.0.1:6782";
const A = "#runner/alpha@test", B = "#runner/beta@test", C = "#runner/gamma@test", D = "#runner/delta@test";
let dir = "", daemon: ReturnType<typeof Bun.spawn> | undefined;
let handle: (r: Request) => Promise<Response>;
let owner = "", bob = "", carol = "", newerVersion = "";
let serving = true;
let refuseStop = false;
let statusRefusal = "";
let responseAgents: unknown[] | undefined;
const asked: { runner: string; body: string }[] = [];
/** The verbs the fake actually carried out: only a managing verb from the runner's Owner. */
const ran: string[] = [];
/** The verbs only the runner's Owner and Maintainers may send: agent-bus-runner's runnerVerbs table, kept in step by a test below. */
const MANAGING = ["reload", "start", "stop", "restart", "enable", "disable", "logs", "read", "write", "create", "delete", "install", "remove", "backup"];
/** The host's files the fake runner holds; any other is absent. */
const files: Record<string, string> = { "agent.d/hello/agent.json": '{"command":"./hello.sh"}', "agent.d/hello/env.dist": "GREETING=hi\nNAME=\n", "runner/hello/env": "NAME=rd105-file-sentinel\nBUS=rd105-bus-sentinel\n" };

async function api(path: string, body: unknown, token = owner, method = "POST") {
  const r = await fetch(`http://unix${path}`, { method, body: method === "POST" ? JSON.stringify(body) : undefined, headers: { "X-Agent-Bus-Token": token }, unix: join(dir, "bus.sock") } as RequestInit);
  const t = await r.text();
  if (!r.ok) throw new Error(`${path} ${r.status} ${t}`);
  return t ? JSON.parse(t) : null;
}

/** A runner that answers: its status names one visible and one hidden agent. */
async function fakeRunner(name: string, token: string, delay = 0) {
  while (serving) {
    let e: any;
    try { e = await api("/consume?wait=500ms", undefined, token, "GET"); } catch { await Bun.sleep(50); continue; }
    if (!e || e.receipt) continue;
    asked.push({ runner: name, body: e.body });
    if (delay) await Bun.sleep(delay);
    const verb = String(e.body).split(/\s/)[0];
    const file = String(e.body).split("\n")[0]!.slice(verb.length + 1);
    // As the runner does: what reaches the host's files is for its Owner and Maintainers.
    const managing = MANAGING.includes(verb);
    if (managing && e.from === "owner@test") ran.push(verb);
    const answer = statusRefusal && e.body === "status" ? statusRefusal
      : managing && e.from !== "owner@test" ? `error: ${verb} is for the runner's Owner and Maintainers: it reaches the host's files and their secrets`
      : refuseStop && verb === "stop" ? "error: fixture refuses stop"
      : delay ? JSON.stringify({ runner: name, version: newerVersion, agent_dir: "/var/lib/agent-bus/agent.d", agents: responseAgents ?? [{ name: "#late@test", key: "late", enabled: true, state: "idle" }] })
      : verb === "read" ? JSON.stringify(file in files ? { file, exists: true, content: files[file], ...(file.endsWith("/env") ? {sha256:createHash("sha256").update(files[file]!).digest("hex"), size:files[file]!.length, names:["NAME","BUS"]} : {}) } : { file, exists: false, content: "" })
      : verb === "logs" ? (file === "secretive" ? `error: unavailable: ${file} fetches its own Secret, so its stderr can't be masked`
        : JSON.stringify({ agent: file, stderr: file === "hello" ? "started <b>bold</b>\nAPI_KEY=***\n" : file === "looks" ? "error: written by the agent\n" : "" }))
      : verb === "write" && String(e.body).includes("bad") ? `error: ${file}: line 1: not KEY=value`
      : verb === "install" && String(e.body).includes("refused") ? "error: fixture refuses this install"
      // As a fetch failure may: the address repeated in the refusal.
      : verb === "install" && String(e.body).includes("echo") ? `error: could not fetch ${String(e.body).split(" ").find(w => w.startsWith("https://"))}`
      : e.body === "status" || e.body === "reload" || ["start", "stop", "restart", "enable", "disable", "write", "create", "delete", "install", "remove"].includes(verb)
      ? JSON.stringify({ runner: name, version: newerVersion, agents: responseAgents ?? [
          { name: "#hello@test", key: "hello", agent_dir: "/var/lib/agent-bus/agent.d/hello", enabled: true, state: "idle", processes: { running: 0, min: 0, max: 1 }, serves: "runner", sandbox: "on", limits: { memory_bytes: 512 << 20, processes: 64, files: 1024, disk_bytes: 1 << 30 } },
          { name: "#secretive@test", key: "secretive", agent_dir: "/usr/share/agent-bus/agents/slack", enabled: true, state: "unconfigured", reason: "exited 78: SLACK_BOT_TOKEN is not set", serves: "itself", sandbox: "off", last_exit: { code: 78, at: new Date().toISOString(), reason: "slack: SLACK_BOT_TOKEN is not set" } },
          // A current row may have no observed protection or lifecycle yet.
          { name: "#plain@test", key: "plain", enabled: true, state: "idle" },
        ], started_at: new Date(Date.now() - 7200_000).toISOString(), agent_dir: "/var/lib/agent-bus/agent.d", runner_dir: "/var/lib/agent-bus/runner/runner" }) + (verb === "remove" ? "\nkept work data, tokens and bus records" : "")
      : `unknown command ${e.body}; use status or reload`;
    // A late answer may come after the fixture is torn down: it goes nowhere.
    try { await api("/send", { to: e.from, topic: e.topic, tag: e.tag, body: answer, re: e.id }, token); } catch { if (serving) throw new Error("the fake runner could not answer"); }
  }
}

beforeAll(async () => {
  dir = mkdtempSync(join(process.env.AGENT_BUS_TMP ?? tmpdir(), "web-runners-"));
  let bin = process.env.AGENT_BUS_BIN_DIR ?? "";
  if (!bin) {
    bin = join(dir, "bin");
    const b = Bun.spawnSync(["go", "build", "-o", bin + "/", "./cmd/agent-busd", "./cmd/agent-bus"], { cwd: join(import.meta.dir, "../.."), stderr: "pipe" });
    if (b.exitCode) throw new Error(b.stderr.toString());
  }
  // SSH key storage needs a valid program path; this fixture never executes it.
  const sshToken = join(dir, "agent-bus-token");
  writeFileSync(sshToken, "#!/bin/sh\nexit 1\n", { mode: 0o700 });
  daemon = Bun.spawn([join(bin, "agent-busd"), "--addr", "127.0.0.1:0", "--socket", join(dir, "bus.sock"), "--owner", "owner@test", "--db", join(dir, "bus.db"), "--create", "--flush-every", "0", "--dashboard", "", "--ssh-keys", join(dir, "ssh", "authorized_keys"), "--ssh-token", sshToken], { env: fixtureEnv(), stdout: "ignore", stderr: "ignore" });
  const user = join(dir, `user-${userInfo().username}.sock`);
  for (let i = 0; i < 100 && !existsSync(user); i++) await Bun.sleep(50);
  owner = Bun.spawnSync([join(bin, "agent-bus"), "token", "owner@test"], { env: { ...fixtureEnv(), AGENT_BUS_ADDR: user } }).stdout.toString().trim();
  const current = (await api("/identity", undefined, owner, "GET")).version.split(".").map(Number);
  newerVersion = `${current[0]}.${current[1]}.${current[2] + 1}`;
  for (const u of ["bob", "carol"]) await api("/user", { name: u, person_name: u, create: true });
  bob = (await api("/token", { name: "bob" })).token;
  carol = (await api("/token", { name: "carol" })).token;
  // alpha answers and admits bob; beta answers nobody; gamma is hidden from bob.
  await api("/register", { name: A, kind: "agent", descr: "alpha's runner", allow: ["bob"] });
  await api("/register", { name: B, kind: "agent", descr: "silent" });
  await api("/register", { name: C, kind: "agent" });
  await api("/register", { name: D, kind: "agent", descr: "answers late" });
  // Not runners: a runner-tagged task, and a look-alike name.
  await api("/register", { name: "#tasker@test", kind: "agent", tags: ["runner"], allow: ["bob", "carol"] });
  await api("/register", { name: "#runner-x@test", kind: "agent", allow: ["carol"] });
  await api("/register", { name: "#hello@test", kind: "agent", descr: "Hello agent", tags:["messaging"] });
  await api("/register", { name: "#secretive@test", kind: "agent" });
  void fakeRunner(A, (await api("/token", { name: A })).token);
  void fakeRunner(C, (await api("/token", { name: C })).token);
  void fakeRunner(D, (await api("/token", { name: D })).token, 1500);
  waits.status = 2000; waits.chooser = 1000; waits.reload = 2000; waits.control = 2000; waits.file = 2000;
  handle = makeHandler({ daemon: join(dir, "bus.sock"), listen: { hostname: "127.0.0.1", port: 6782 }, dev: false });
}, 120_000);

afterAll(async () => {
  serving = false;
  await Bun.sleep(600);
  daemon?.kill(); await daemon?.exited;
  if (dir) rmSync(dir, { recursive: true, force: true });
});

function req(path: string, cookie: string, form?: Record<string, string>) {
  const headers: Record<string, string> = { host: "127.0.0.1:6782", cookie: `agent_bus_session=${cookie}` };
  if (form) { headers.origin = ORIGIN; headers["content-type"] = "application/x-www-form-urlencoded"; }
  return handle(new Request(ORIGIN + path, { method: form ? "POST" : "GET", headers, body: form ? new URLSearchParams(form).toString() : undefined }));
}

async function signIn(token: string): Promise<string> {
  const r = await handle(new Request(ORIGIN + "/signin", { method: "POST", headers: { host: "127.0.0.1:6782", origin: ORIGIN, "content-type": "application/x-www-form-urlencoded" }, body: new URLSearchParams({ token }).toString() }));
  expect(r.status).toBe(303);
  return /agent_bus_session=([^;]+)/.exec(r.headers.get("set-cookie")!)![1]!;
}

const rows = (t: string, attr: string) => [...t.matchAll(new RegExp(`<tr data-${attr}="([^"]+)"`, "g"))].map(m => m[1]!.replace(/&#x2F;|&#47;/g, "/"));

test("several runners: a chooser of exactly the visitor's runners, each asked, none by tag or look-alike name", async () => {
  const r = await req("/runners", await signIn(owner));
  expect(r.status).toBe(200);
  const t = await r.text();
  expect(rows(t, "runner")).toEqual([A, B, D, C]);
  expect(t).toContain(`answering · v${newerVersion}`);
  expect(t).toContain("no answer"); // beta is silent, and is not shown as answering
});

test("exactly one runner: a 301 to it, not stored, though others exist", async () => {
  const r = await req("/runners", await signIn(bob));
  expect(r.status).toBe(301);
  expect(r.headers.get("location")).toBe(`/runner?name=${encodeURIComponent(A)}`);
  expect(r.headers.get("cache-control")).toBe("no-store");
});

// RW19 HTTP coverage: one client cookie jar and one handler throughout.
// Real browser caching remains separate. no-store is this face's contract;
// it does not rely on private/Vary to partition a reusable cache entry.
test("RW19 current caller set and no-store on every revocation, user-switch and second-runner hop", async () => {
  let cookie = "";
  const extra = "#runner/rw19-new@test";
  let added = false;
  const removeExtra = async () => {
    const token = (await api("/token", { name: extra })).token;
    // The chooser queued one status ask to this deliberately silent runner.
    await api("/consume?wait=1ms", undefined, token, "GET");
    await api("/unregister", { name: extra });
  };
  const fresh = (response: Response, status: number) => {
    expect(response.status).toBe(status);
    expect(response.headers.get("cache-control")).toBe("no-store");
    return response;
  };
  const login = async (token: string) => {
    const response = fresh(await req("/signin", cookie, { token }), 303);
    cookie = /agent_bus_session=([^;]+)/.exec(response.headers.get("set-cookie")!)![1]!;
    const landing = fresh(await req(response.headers.get("location")!, cookie), 200);
    await landing.text();
  };
  const one = async () => {
    const response = fresh(await req("/runners", cookie), 301);
    expect(response.headers.get("location")).toBe(`/runner?name=${encodeURIComponent(A)}`);
    const page = fresh(await req(response.headers.get("location")!, cookie), 200);
    expect(rows(await page.text(), "agent")).toEqual(["#hello@test", "#secretive@test", "#plain@test"]);
  };
  const none = async () => {
    const response = fresh(await req("/runners", cookie), 200);
    const page = await response.text();
    expect(rows(page, "runner")).toEqual([]);
    expect(page).toContain("No runners you can see");
    for (const hidden of [A, B, C, D, extra]) expect(page).not.toContain(hidden);
    const denied = fresh(await req(`/runner?name=${encodeURIComponent(A)}`, cookie), 404);
    await denied.text();
  };
  try {
    await login(bob);
    await one();
    await api("/manage", { name: A, allow: [] });
    await none();
    // Restore bob before switching users: a stale bob session would now
    // expose alpha, while carol's current accessible set must remain empty.
    await api("/manage", { name: A, allow: ["bob"] });
    await one();
    const out = fresh(await req("/signout", cookie, {}), 303);
    expect(out.headers.get("set-cookie")).toContain("Max-Age=0");
    cookie = "";
    fresh(await req(out.headers.get("location")!, cookie), 200);
    await login(carol);
    await none();
    await login(bob);
    await one();
    await api("/register", { name: extra, kind: "agent", allow: ["bob"] });
    added = true;
    const multiple = fresh(await req("/runners", cookie), 200);
    const chooser = await multiple.text();
    expect(rows(chooser, "runner")).toEqual([A, extra]);
    for (const hidden of [B, C, D]) expect(chooser).not.toContain(hidden);
    await removeExtra();
    added = false;
    await one();
  } finally {
    await api("/manage", { name: A, allow: ["bob"] });
    if (added) await removeExtra();
  }
}, 15_000);

test("no runner: the empty state, and a runner tag or a look-alike name does not make one", async () => {
  const r = await req("/runners", await signIn(carol));
  expect(r.status).toBe(200);
  const t = await r.text();
  expect(t).toContain("No runners you can see");
  expect(rows(t, "runner")).toEqual([]);
});

test("an agent that starts on demand and is off is shown as fine, in the runner's own words", async () => {
  responseAgents = [{ name: "#hello@test", key: "hello", enabled: true, state: "on demand", serves: "itself", processes: { running: 0, min: 0, max: 2 } }];
  try {
    const s = await signIn(owner);
    expect(await (await req(`/runner?name=${encodeURIComponent(A)}`, s)).text()).toContain('<span class="pill tone-ok">on demand</span>');
    const state = await (await req(`/runner-agent-state?name=${encodeURIComponent(A)}&key=hello`, s)).text();
    expect(state).toContain('<span class="pill tone-ok">on demand</span>');
    expect(state).toContain("data-settled");
  } finally { responseAgents = undefined; }
});

test("a limit the runner does not report is not shown, never as zero", async () => {
  responseAgents = [{ name: "#hello@test", key: "hello", enabled: true, state: "idle", serves: "runner", sandbox: "on", limits: { memory_bytes: 512 << 20, processes: 64 } }];
  try {
    const t = await (await req(`/runner?name=${encodeURIComponent(A)}`, await signIn(owner))).text();
    expect(t).toContain("<span data-limits>512 MiB memory · 64 processes</span>");
    expect(t).not.toContain("open files");
  } finally { responseAgents = undefined; }
});

test("a runner's page lists its agents as it answered, linked back to it, a hidden one unlinked", async () => {
  const before = asked.filter(a => a.runner === A).length;
  const t = await (await req(`/runner?name=${encodeURIComponent(A)}`, await signIn(bob))).text();
  expect(asked.filter(a => a.runner === A && a.body === "status").length).toBe(before + 1);
  expect(rows(t, "agent")).toEqual(["#hello@test", "#secretive@test", "#plain@test"]);
  expect(t).not.toContain("exited 78: SLACK_BOT_TOKEN is not set");
  // bob sees neither record: both rows say so, and neither is a link.
  expect(t).not.toContain(`href="/agent?name=${encodeURIComponent("#hello@test")}`);
  expect(t.match(/its record is not visible to you/g)?.length).toBe(3);
  const own = await (await req(`/runner?name=${encodeURIComponent(A)}`, await signIn(owner))).text();
  const link = `/agent?name=${encodeURIComponent("#hello@test")}&amp;return=${encodeURIComponent(`/runner?name=${encodeURIComponent(A)}`)}`;
  expect(own).toContain(`<div class="rec-title"><a href="${link}"><strong><code>#hello@test</code></strong></a><span class="record-tags" aria-label="Tags"><a class="record-tag" href="/agents?tag=messaging">messaging</a></span></div>`); // as the agents list draws it
  expect(own).toMatch(/<tr data-agent="#hello@test">(?:(?!<tr\b)[\s\S])*<\/tr><tr class="descr-row"><td colspan="7">Hello agent<\/td><\/tr>/);
  // The summary, the inbox from the visitor's own records, and a runner
  // newer than the node named as such.
  expect(own).toContain("<span data-counts>1 unconfigured · 1 idle</span>");
  expect(own).toMatch(/<td data-label="Inbox" data-inbox>0 reading<\/td>/); // nothing queued: not said
  expect(own).toContain("newer than this node&#39;s"); // the fake is one patch ahead of the actual fixture daemon
  // What the runner reports of itself (RD99), each field as it said.
  // The held limits in plain text, not only on hover; the disk limit apart,
  // since the runner only measures it at start and after each run (RW12).
  expect(own).toContain('<td data-label="Protection" data-protection><span class="pill tone-ok">sandbox</span> <span class="muted"><span data-limits>512 MiB memory · 64 processes · 1,024 open files</span></span> <span class="muted"><span data-disk>1 GiB disk, soft: checked at start and after each run</span></span></td>');
  expect(own).not.toMatch(/<span data-limits>[^<]*disk/);
  expect(own).toMatch(/<td data-label="Protection" data-protection><span class="pill tone-warn">sandbox off<\/span><\/td>/);
  expect(own).not.toContain('data-label="Reason and last exit"'); // on the agent's own page
  expect(own).toContain("<th>Last used</th><th>Manage</th></tr></thead>"); // Manage last, no reason column
  expect(own).toContain("serves itself");
  expect(own).toMatch(/<tr data-agent="#plain@test">.*?<td data-label="Protection" data-protection><span class="muted">—<\/span><\/td>/);
  expect(own).toContain("a script per message");
  expect(own).toContain("<dt>Up since</dt><dd><span title=");
  expect(own).toMatch(/<div class="runner-paths" data-paths>Agent code: <code>\/var\/lib\/agent-bus\/agent.d<\/code> · Host settings: <code>\/var\/lib\/agent-bus\/runner\/runner<\/code>/);
  expect(own).toMatch(/<button[^>]*aria-describedby="runner-path-info"[^>]*title="[^"]*holds its description/);
  const tooltip=own.match(/<div popover id="runner-path-info"[^>]*>[\s\S]*?<\/div>/)![0]!;
  expect(tooltip).toContain("holds its description, access list and Maintainers.");
  const withoutTooltip=own.replace(tooltip,"").replace(/<[^>]*>/g,"");
  expect(withoutTooltip).not.toContain("holds its description, access list and Maintainers.");
  expect(own).not.toContain("<dt>Asked</dt>"); // the moment the page asked: no news
  expect(own).toContain("2h ago");
  expect(t).toMatch(/<td data-label="Inbox" data-inbox><span class="muted">—<\/span><\/td>/); // bob sees no record, so no inbox
});

test("RW10 counts and filters only records the visitor can see", async () => {
  const openlyRun = "#rw10-open@test", hidden = "#rw10-hidden@test", peer = "#runner/rw10-peer@test";
  const added: string[] = [];
  try {
    for (const record of [
      { name: openlyRun, allow: ["bob"], tags: ["rw10-shared"] },
      { name: hidden, tags: ["rw10-private-tag"] },
      { name: peer, allow: ["bob"] },
    ]) {
      await api("/register", { kind: "agent", ...record });
      added.push(record.name);
    }
    responseAgents = [
      { name: hidden, key: "rw10-hidden", enabled: true, state: "rw10-hidden-state", reason: "hidden reason marker" },
      { name: openlyRun, key: "rw10-open", enabled: false, state: "refused", reason: "Missing fixture cable" },
    ];
    const cookie = await signIn(bob);
    const path = `/runner?name=${encodeURIComponent(A)}`;
    const page = async (filters = "") => {
      const response = await req(path + filters, cookie);
      expect(response.status).toBe(200);
      return response.text();
    };
    const unfiltered = await page();
    expect(rows(unfiltered, "agent")).toEqual([hidden, openlyRun]); // The runner's own diagnostics are still present.
    expect(unfiltered).toContain("<span data-counts>1 refused</span>");
    expect(unfiltered).toContain("<span data-runner-matches>1 matching agent</span>");
    expect(unfiltered).toContain('<option value="rw10-shared">rw10-shared</option>');
    expect(unfiltered).toContain('<option value="refused">refused</option>');
    for (const value of ["rw10-private-tag", "rw10-hidden-state", "no-tags"]) {
      expect(unfiltered).not.toContain(`<option value="${value}"`);
    }
    const ownerPage = await (await req(path, await signIn(owner))).text();
    expect(ownerPage).toContain('<option value="rw10-private-tag">rw10-private-tag</option>');
    expect(ownerPage).toContain('<option value="rw10-hidden-state">rw10-hidden-state</option>');

    for (const filters of ["&q=RW10-OPEN", "&q=FIXTURE+CABLE&tag=rw10-shared&state=refused"]) {
      const filtered = await page(filters);
      expect(rows(filtered, "agent")).toEqual([openlyRun]);
      expect(filtered).toContain("<span data-runner-matches>1 matching agent</span>");
    }
    for (const filters of ["&q=hidden+reason+marker", "&tag=rw10-private-tag", "&state=rw10-hidden-state",
      "&q=fixture+cable&tag=rw10-shared&state=idle"]) {
      const filtered = await page(filters);
      expect(rows(filtered, "agent")).toEqual([]);
      expect(filtered).toContain("<span data-runner-matches>0 matching agents</span>");
      expect(filtered).not.toContain('<option value="rw10-private-tag"');
      expect(filtered).not.toContain('<option value="rw10-hidden-state"');
    }

    const chooser = await (await req("/runners", cookie)).text();
    const alpha = chooser.match(/<tr data-runner="[^"]*alpha@test">[\s\S]*?<\/tr>/)?.[0];
    expect(alpha).toContain('<td data-label="Visible agents">1</td>');

    responseAgents = responseAgents.slice(0, 1);
    const hiddenOnly = await page();
    expect(rows(hiddenOnly, "agent")).toEqual([hidden]);
    expect(hiddenOnly).not.toContain("data-runner-matches");
    expect(hiddenOnly).not.toContain('id="runner-tag"');
    expect(hiddenOnly).not.toContain('id="runner-state"');
    const hiddenOnlyFiltered = await page("&q=rw10");

    responseAgents = [];
    const empty = await page();
    const emptyFiltered = await page("&q=rw10");
    for (const html of [hiddenOnly, empty]) {
      expect(html).toContain('<span class="muted">No visible agents.</span>');
    }
    for (const html of [hiddenOnlyFiltered, emptyFiltered]) {
      expect(html).toContain('<span class="muted">No visible agents match these filters.</span>');
      expect(rows(html, "agent")).toEqual([]);
    }
  } finally {
    responseAgents = undefined;
    if (added.includes(peer)) {
      const token = (await api("/token", { name: peer })).token;
      await api("/consume?wait=1ms", undefined, token, "GET");
    }
    for (const name of added) await api("/unregister", { name });
  }
});

test("RW10 counts matching agents before pagination", async () => {
  const names = Array.from({ length: PAGE_SIZE + 1 }, (_, i) => `#rw10-work-${String(i).padStart(3, "0")}@test`);
  const added: string[] = [];
  try {
    for (const [i, name] of names.entries()) {
      const tags = i === PAGE_SIZE ? ["rw10-pool", "rw10-last-page"] : ["rw10-pool"];
      await api("/register", { kind: "agent", name, allow: ["bob"], tags });
      added.push(name);
    }
    responseAgents = names.map((name, i) => ({ name, key: `rw10-work-${i}`, enabled: true, state: "idle" }));
    const cookie = await signIn(bob);
    const path = `/runner?name=${encodeURIComponent(A)}`;
    const selection = path + "&q=rw10-work&tag=rw10-pool&state=idle";
    const first = await (await req(selection, cookie)).text();
    expect(rows(first, "agent")).toEqual(names.slice(0, PAGE_SIZE));
    expect(first).toContain(`<span data-runner-matches>${names.length} matching agents</span>`);
    expect(first).toContain('<option value="rw10-last-page">rw10-last-page</option>');
    const next = first.match(/href="([^"]+)" rel="next"/)?.[1]?.replaceAll("&amp;", "&");
    expect(next).toBe(selection + "&page=2");
    const second = await (await req(next!, cookie)).text();
    expect(rows(second, "agent")).toEqual(names.slice(PAGE_SIZE));
    expect(second).toContain(`<span data-runner-matches>${names.length} matching agents</span>`);
    const lastTag = await (await req(path + "&tag=rw10-last-page", cookie)).text();
    expect(rows(lastTag, "agent")).toEqual(names.slice(PAGE_SIZE));
    expect(lastTag).toContain("<span data-runner-matches>1 matching agent</span>");
  } finally {
    responseAgents = undefined;
    for (const name of added) await api("/unregister", { name });
  }
});

test("RW11 runner telemetry uses only the visitor's visible agents", async () => {
  const working = "#rw11-working@test", hidden = "#rw11-hidden@test", missing = "#rw11-missing@test";
  const registered: { name: string; queued: number }[] = [];
  try {
    for (const [name, queued] of [[working, 2], [hidden, 7], [missing, 0]] as const) {
      await api("/register", { name, kind: "agent", allow: name === hidden ? [] : ["bob"] });
      registered.push({ name, queued });
      for (let i = 0; i < queued; i++) await api("/send", { to: name, body: "fixture work" });
    }
    responseAgents = [
      { name: working, key: "rw11-working", enabled: true, state: "running", processes: { running: 2, min: 1, max: 4 },
        last_exit: { code: 17, at: new Date().toISOString(), reason: "visible failure marker" } },
      { name: hidden, key: "rw11-hidden", enabled: true, state: "refused", reason: "hidden refusal marker",
        processes: { running: 8, min: 1, max: 37 }, sandbox: "off",
        last_exit: { code: 86, at: new Date().toISOString(), reason: "hidden failure marker" } },
      { name: missing, key: "rw11-missing", enabled: true, state: "idle", last_exit: { code: 0 } },
    ];
    const path = `/runner?name=${encodeURIComponent(A)}`;
    const cookie = await signIn(bob);
    const before = Date.now();
    const response = await req(path, cookie);
    expect(response.status).toBe(200);
    const page = await response.text();
    const refreshed = Date.parse(page.match(/<time data-status-refreshed datetime="([^"]+)"/)?.[1] ?? "");
    expect(refreshed).toBeGreaterThanOrEqual(before);
    expect(refreshed).toBeLessThanOrEqual(Date.now());
    expect(page).toContain("<span data-runner-processes>2 of 4</span>");
    expect(page).toContain("<span data-runner-queued>2</span>");
    expect(page).toContain("visible failure marker");
    expect(page).not.toContain("hidden refusal marker");
    expect(page).not.toContain("hidden failure marker");
    expect(page).not.toContain("exit 0");
    const row = (html: string, name: string) => html.split(`<tr data-agent="${name}">`)[1]?.split("</tr>")[0] ?? "";
    expect(row(page, working)).toContain('>2 of 4</span>');
    expect(row(page, working)).toContain("2 queued");
    expect(row(page, missing)).toContain('<td data-label="Processes"><span class="muted">—</span></td>');
    const hiddenRow = row(page, hidden);
    expect(hiddenRow).toContain("its record is not visible to you");
    for (const detail of ["refused", "8 of 37", "7 queued", "sandbox off"]) expect(hiddenRow).not.toContain(detail);

    const ownerPage = await (await req(path, await signIn(owner))).text();
    expect(ownerPage).toContain("<span data-runner-processes>10 of 41</span>");
    expect(ownerPage).toContain("<span data-runner-queued>9</span>");
    expect(ownerPage).toContain("hidden refusal marker");
    expect(ownerPage).toContain("hidden failure marker");
    expect(row(ownerPage, hidden)).toContain("7 queued");

    // A visible record outside the runner's reported set contributes nothing.
    responseAgents = [responseAgents[2]];
    const unobserved = await (await req(path, cookie)).text();
    expect(unobserved).toContain("<span data-runner-queued>0</span>");
    expect(unobserved).not.toContain("data-runner-processes");
    expect(unobserved).not.toContain("visible failure marker");
  } finally {
    responseAgents = undefined;
    for (const { name, queued } of registered) {
      if (queued) {
        const token = (await api("/token", { name })).token;
        for (let i = 0; i < queued; i++) await api("/consume?wait=1ms", undefined, token, "GET");
      }
      await api("/unregister", { name });
    }
  }
});

test("RW11 a refusal supplies no refresh timestamp or telemetry", async () => {
  const cookie = await signIn(owner);
  const path = `/runner?name=${encodeURIComponent(A)}`;
  const first = await (await req(path, cookie)).text();
  expect(first).toContain("data-status-refreshed");
  try {
    statusRefusal = "error: fixture declines status";
    const refused = await (await req(path, cookie)).text();
    expect(refused).not.toContain("data-status-refreshed");
    expect(refused).not.toContain("data-runner-processes");
    expect(refused).not.toContain("data-runner-queued");
    expect(refused).toContain("The runner answered: error: fixture declines status");
  } finally {
    statusRefusal = "";
  }
});

test("a runner that does not answer is identified, not shown with no agents", async () => {
  const t = await (await req(`/runner?name=${encodeURIComponent(B)}`, await signIn(owner))).text();
  expect(t).toContain('data-runner-problem>No answer within 2 s');
  expect(t).not.toContain("data-status-refreshed");
  expect(t).not.toContain("data-runner-processes");
  expect(t).not.toContain("data-runner-queued");
  expect(t).not.toContain("No visible agents.");
  expect(rows(t, "agent")).toEqual([]);
});

test("a runner hidden from the visitor, or a name that is no runner, is not found", async () => {
  const bobs = await signIn(bob);
  expect((await req(`/runner?name=${encodeURIComponent(C)}`, bobs)).status).toBe(404);
  expect((await req(`/runner?name=${encodeURIComponent("#tasker@test")}`, bobs)).status).toBe(404);
  expect((await req("/runner-reload", bobs, { name: C })).status).toBe(404);
  expect(asked.filter(a => a.runner === C && a.body === "reload").length).toBe(0);
});

test("reload is the runner's answer; a silent runner's reload is uncertain, not success", async () => {
  const s = await signIn(owner);
  const before = asked.filter(a => a.runner === A && a.body === "reload").length;
  const ok = await (await req("/runner-reload", s, { name: A })).text();
  expect(asked.filter(a => a.runner === A && a.body === "reload").length).toBe(before + 1);
  expect(ok).toContain("Reloaded: the runner answered");
  expect(ok).toContain("<title>Host settings"); // reload answers on the host's settings page
  const back = await (await req("/runner-reload", s, { name: A, key: "hello" })).text();
  expect(back).toContain("<title>Manage hello"); // reload from an agent's page returns to it
  expect(back).toContain("Reloaded: the runner answered");
  const silent = await (await req("/runner-reload", s, { name: B })).text();
  expect(silent).toContain("data-runner-warning>The reload was sent and its outcome is not known");
  expect(silent).not.toContain("Reloaded:");
});

test("an agent's page opened from a runner returns to it; a forged return does not", async () => {
  const s = await signIn(owner);
  const back = `/runner-settings?name=${encodeURIComponent(A)}&key=hello`;
  const t = await (await req(`/agent?name=${encodeURIComponent("#hello@test")}&return=${encodeURIComponent(back)}`, s)).text();
  expect(t).toContain(`class="back-link" href="${back.replace("&", "&amp;")}"`);
  const forged = await (await req(`/agent?name=${encodeURIComponent("#hello@test")}&return=${encodeURIComponent("//evil.example/runner")}`, s)).text();
  expect(forged).not.toContain("evil.example");
});

// RW25 follows the links and hidden return field actually rendered by the
// detail/edit pages, then checks both successful save and local validation.
const unescapeHTML = (value: string) => value.replace(/&amp;/g, "&").replace(/&#x2F;|&#47;/g, "/");
function editReturn(page: string): string {
  const field = /<input type="hidden" name="return" value="([^"]*)"/.exec(page);
  expect(field).not.toBeNull();
  return unescapeHTML(field![1]!);
}

test("RW25 runner return survives detail, edit, save and validation failure", async () => {
  const session = await signIn(owner);
  const name = "#hello@test";
  const back = `/runner-settings?name=${encodeURIComponent(A)}&key=hello`;
  const detail = `/agent?${new URLSearchParams({ name, return: back })}`;
  const page = await (await req(detail, session)).text();
  const editLink = [...page.matchAll(/href="([^"]+)"/g)].map(m => unescapeHTML(m[1]!))
    .find(href => href.startsWith("/agent/edit?") && new URL(href, ORIGIN).searchParams.get("name") === name);
  expect(editLink).toBeDefined();
  expect(new URL(editLink!, ORIGIN).searchParams.get("return")).toBe(back);
  const edit = await req(editLink!, session);
  expect(edit.status).toBe(200);
  const form = await edit.text();
  expect(editReturn(form)).toBe(back);
  expect(form).toContain(`href="${detail.replaceAll("&", "&amp;")}"`);
  const values = { action: "save", name, return: editReturn(form), descr: "RW25 saved description" };
  try {
    const invalid = await req("/record", session, { ...values, bound: "not-a-number" });
    expect(invalid.status).toBe(400);
    const errorPage = await invalid.text();
    expect(errorPage).toContain("Queue capacity must be a whole number.");
    expect(editReturn(errorPage)).toBe(back);
    expect(errorPage).toContain(`href="${detail.replaceAll("&", "&amp;")}"`);
    expect((await api(`/lookup?name=${encodeURIComponent(name)}`, undefined, owner, "GET")).descr).toBe("Hello agent");
    const saved = await req("/record", session, { ...values, return: editReturn(errorPage) });
    expect(saved.status).toBe(303);
    const location = saved.headers.get("location")!;
    const destination = new URL(location, ORIGIN);
    expect(destination.pathname).toBe("/agent");
    expect(destination.searchParams.get("name")).toBe(name);
    expect(destination.searchParams.get("return")).toBe(back);
    expect((await api(`/lookup?name=${encodeURIComponent(name)}`, undefined, owner, "GET")).descr).toBe(values.descr);
    const after = await (await req(location, session)).text();
    expect(after).toContain(`class="back-link" href="${back.replaceAll("&", "&amp;")}"`);
    expect(after).toContain(values.descr);
  } finally {
    await api("/manage", { name, descr: "Hello agent" });
  }
});

test("RW25 forged external return stays out of edit, validation and save", async () => {
  const session = await signIn(owner);
  const name = "#hello@test";
  for (const forged of ["https://evil.example/runner", "//evil.example/runner"]) {
    const edit = await req(`/agent/edit?${new URLSearchParams({ name, return: forged })}`, session);
    expect(edit.status).toBe(200);
    const form = await edit.text();
    expect(form).not.toContain("evil.example");
    expect(form).not.toContain('name="return"');
    for (const bound of ["not-a-number", ""]) {
      const result = await req("/record", session, { action: "save", name, return: forged, descr: "Hello agent", ...(bound ? { bound } : {}) });
      if (bound) {
        expect(result.status).toBe(400);
        const error = await result.text();
        expect(error).not.toContain("evil.example");
        expect(error).not.toContain('name="return"');
      } else {
        expect(result.status).toBe(303);
        const location = result.headers.get("location")!;
        expect(location).not.toContain("evil.example");
        expect(new URL(location, ORIGIN).searchParams.has("return")).toBe(false);
        const after = await (await req(location, session)).text();
        expect(after).toContain('class="back-link" href="/agents"');
      }
    }
  }
});

test("a reload sent and then unanswerable is uncertain, never 'not carried out'", async () => {
  // In front of the daemon: every /consume fails, as a daemon going away
  // after it accepted the send would.
  const path = join(dir, "proxy.sock");
  const proxy = Bun.serve({ unix: path, async fetch(r) {
    const u = new URL(r.url);
    if (u.pathname === "/consume") return new Response("going away", { status: 503 });
    return fetch(`http://unix${u.pathname}${u.search}`, { method: r.method, headers: r.headers, body: r.body, unix: join(dir, "bus.sock") } as RequestInit);
  } });
  try {
    const via = makeHandler({ daemon: path, listen: { hostname: "127.0.0.1", port: 6782 }, dev: false });
    const s = await signIn(owner);
    const before = asked.filter(a => a.runner === A && a.body === "reload").length;
    const r = await via(new Request(ORIGIN + "/runner-reload", { method: "POST", headers: { host: "127.0.0.1:6782", origin: ORIGIN, cookie: `agent_bus_session=${s}`, "content-type": "application/x-www-form-urlencoded" }, body: new URLSearchParams({ name: A }).toString() }));
    const t = await r.text();
    for (let i = 0; i < 40 && asked.filter(a => a.runner === A && a.body === "reload").length === before; i++) await Bun.sleep(50);
    expect(asked.filter(a => a.runner === A && a.body === "reload").length).toBe(before + 1); // it was sent
    expect(t).toContain("data-runner-warning>The reload was sent and its outcome is not known");
    expect(t).not.toContain("The reload was not carried out");
  } finally {
    proxy.stop(true);
  }
});

test("a late answer stays with the call that asked: the next call never takes it", async () => {
  // delta answers after the chooser stopped waiting; its answer arrives in
  // the visitor's inbox while alpha's page is being asked. Only a tag of each
  // call's own keeps it out of alpha's.
  const s = await signIn(owner);
  await (await req("/runners", s)).text();
  const t = await (await req(`/runner?name=${encodeURIComponent(A)}`, s)).text();
  await Bun.sleep(1200);
  const again = await (await req(`/runner?name=${encodeURIComponent(A)}`, s)).text();
  for (const page of [t, again]) expect(rows(page, "agent")).toEqual(["#hello@test", "#secretive@test", "#plain@test"]);
});

const askedOf = (body: string) => asked.filter(a => a.runner === A && a.body === body).length;

test("the runner's page only informs and alerts; each agent's Manage, last in its row, holds its controls, stop and disable in the danger zone", async () => {
  const s = await signIn(owner);
  const info = await (await req(`/runner?name=${encodeURIComponent(A)}`, s)).text();
  expect(info).not.toContain('action="/runner-control"');
  expect(info).not.toContain('action="/runner-reload"');
  expect(info).toContain(`href="/runner-settings?name=${encodeURIComponent(A)}" data-host-settings`);
  expect(info).toMatch(new RegExp(`<tr data-agent="#hello@test">.*<td data-label="Manage"><a href="/runner-settings\\?name=${encodeURIComponent(A)}&amp;key=hello" data-manage>Manage</a></td></tr>`, "s")); // the limits' tooltip spans lines
  expect(info).toMatch(/<tr data-agent="#plain@test">.*?<td data-label="Manage"><a [^>]*key=plain" data-manage>Manage<\/a><\/td><\/tr>/s);
  expect(info).toMatch(/<ul class="alerts" data-alerts>.*<code>#secretive@test<\/code> is unconfigured: exited 78: SLACK_BOT_TOKEN is not set/);
  expect(info).toMatch(/<ul class="alerts" data-alerts>.*<code>#secretive@test<\/code> has its sandbox off/);
  expect((await req(`/runner-manage?name=${encodeURIComponent(A)}`, s)).status).toBe(404); // no page managing them all
  const host = await (await req(`/runner-settings?name=${encodeURIComponent(A)}`, s)).text();
  expect(host).toContain('action="/runner-reload"');
  expect(host).not.toContain('action="/runner-control"');
  const m = await (await req(`/runner-settings?name=${encodeURIComponent(A)}&key=hello`, s)).text();
  expect(m).toContain("<title>Manage hello");
  // Headed as the agent's Edit page: back to the runner, kind, name, Owner; no access sentence.
  expect(m).toContain(`Back to ${A}</a>`);
  expect(m).toMatch(/<span class="title-text">Manage Agent <[^>]+>#hello@test<\/[a-z]+><span class="muted small"> \(owner: (?:(?!<\/h1>).)*owner@test(?:(?!<\/h1>).)*<\/h1>/s);
  expect(m).not.toContain("Only its Owner and Maintainers");
  expect(m).toContain("data-precedence"); // which file wins and when a change applies (RW13)
  // One line: its state, then Restart and Reload; no sentence about how long each lasts.
  expect(m).toMatch(/<div class="agent-status" data-agent="#hello@test"><span class="muted">Status<\/span><span data-agent-state><span class="pill tone-ok">idle<\/span><span hidden data-settled><\/span><\/span><span class="sep" aria-hidden="true"><\/span><span data-control><form[^]*?value="restart"[^]*?<\/form><\/span><form method="post" action="\/runner-reload" class="inline-form" data-reload><input type="hidden" name="name" value="#runner\/alpha@test"><input type="hidden" name="key" value="hello">/);
  expect(m).not.toContain("Start and Restart last");
  // Stop and Disable look different: stop is a pause of hours, disable lasts.
  expect(m).toMatch(/<button type="submit" class="btn btn-warn" name="verb" value="stop"><i class="ic " data-lucide="square"/);
  expect(m).toMatch(/<button type="submit" class="btn btn-danger" name="verb" value="disable"><i class="ic " data-lucide="power-off"/);
  // In the status line, after Reload.
  expect(m).toMatch(/<div class="agent-status" data-agent="#hello@test">(?:(?!<\/div>).)*data-reload>(?:(?!<\/div>).)*<\/form><details class="danger-inline" data-danger-zone>/s);
  expect(m).toMatch(/<section class="card  " id="control"><div class="card-body">/); // no heading: the page title names the agent
  const zone = m.indexOf('<details class="danger-inline" data-danger-zone><summary>');
  expect(zone).toBeGreaterThan(0); // one closed expand
  expect(m).toMatch(/data-danger-zone><summary>[^]{0,600}?<\/(?:svg|span|i)> Danger zone \(Stop, Disable, Remove\)<\/summary>/); // naming what it holds
  const before = m.slice(0, zone), after = m.slice(zone);
  expect(before).toMatch(/<span data-control><form method="post" action="\/runner-control" class="inline-form">.*?<input type="hidden" name="agent" value="hello">.*?value="restart"/);
  for (const v of ["stop", "disable"]) {
    expect(before).not.toContain(`value="${v}"`);
    // Each its own row, holding only its own verb.
    const one = after.match(new RegExp(`<span class="danger-action" data-danger="${v}" title="[^"]+">(.*?)</form></span>`, "s"));
    expect(one?.[1]).toContain('<input type="hidden" name="agent" value="hello">');
    expect([...one![1]!.matchAll(/name="verb" value="(\w+)"/g)].map(x => x[1])).toEqual([v]);
  }
  expect(m).not.toContain("data-exit"); // nothing to say: nothing said
  const sec = await (await req(`/runner-settings?name=${encodeURIComponent(A)}&key=secretive`, s)).text();
  expect(sec).toContain('<dt>Reason</dt><dd data-reason>exited 78: SLACK_BOT_TOKEN is not set</dd>');
  expect(sec).toMatch(/<dt>Last exit<\/dt><dd data-last-exit><span title="[0-9TZ:.-]+">exit 78, now<\/span>: <code>slack: SLACK_BOT_TOKEN is not set<\/code><\/dd>/);
  const unknown = await (await req(`/runner-settings?name=${encodeURIComponent(A)}&key=nobody`, s)).text();
  expect(unknown).toContain("The runner names no agent nobody");
  expect(unknown).not.toContain('action="/runner-control"');
});

// RW17: an action that leaves an agent short of its processes marks the state
// for a recheck; the recheck is a fresh status read as the visitor, marked
// settled once the agent is, and shows nothing of an agent the visitor cannot see.
test("RW17 after an action an unsettled agent is rechecked until it settles", async () => {
  const s = await signIn(owner);
  const starting = [{ name: "#hello@test", key: "hello", enabled: true, state: "idle", processes: { running: 0, min: 1, max: 1 } }];
  const state = `/runner-agent-state?name=${encodeURIComponent(A)}&key=hello`;
  try {
    responseAgents = starting;
    const t = await (await req("/runner-control", s, { name: A, verb: "restart", agent: "hello" })).text();
    expect(t).toContain(`<span data-agent-state data-recheck="${state.replace(/&/g, "&amp;")}">`);
    expect(t).not.toContain("data-settled");
    // A plain view is not an action: nothing is rechecked.
    expect(await (await req(`/runner-settings?name=${encodeURIComponent(A)}&key=hello`, s)).text()).not.toContain("data-recheck");
    const before = askedOf("status");
    const still = await (await req(state, s)).text();
    expect(askedOf("status")).toBe(before + 1);
    expect(still).toContain('<span class="pill tone-ok">idle</span>');
    expect(still).not.toContain("data-settled");
    responseAgents = [{ ...starting[0], processes: { running: 1, min: 1, max: 1 } }];
    expect(await (await req(state, s)).text()).toContain("data-settled");
    // An agent the visitor's records do not show is never shown here.
    responseAgents = [{ name: "#hidden-agent@test", key: "hidden-agent", enabled: true, state: "idle" }];
    expect(await (await req(`/runner-agent-state?name=${encodeURIComponent(A)}&key=hidden-agent`, s)).text()).toBe("");
  } finally { responseAgents = undefined; }
  expect((await req(`/runner-agent-state?name=${encodeURIComponent(A)}&key=a%20b`, s)).status).toBe(400);
});

// RW15: the agent page shows the runner's recent stderr for that agent, escaped
// as text, says when there is none, and shows nothing to a visitor it refuses.
test("RW15 an agent's page shows its recent stderr, or says there is none", async () => {
  const before = askedOf("logs hello");
  const t = await (await req(`/runner-settings?name=${encodeURIComponent(A)}&key=hello`, await signIn(owner))).text();
  expect(askedOf("logs hello")).toBe(before + 1);
  expect(t).toContain('<pre class="file-view" data-logs>started &lt;b&gt;bold&lt;/b&gt;\nAPI_KEY=***\n</pre>');
  const none = await (await req(`/runner-settings?name=${encodeURIComponent(A)}&key=plain`, await signIn(owner))).text();
  expect(none).toContain("Nothing written on stderr since the runner started.");
  expect(none).not.toContain("data-logs>");
  // Stderr that reads like a refusal is content; a refusal is shown as one, without content.
  const looks = await (await req(`/runner-settings?name=${encodeURIComponent(A)}&key=looks`, await signIn(owner))).text();
  expect(looks).toContain('<pre class="file-view" data-logs>error: written by the agent\n</pre>');
  const itself = await (await req(`/runner-settings?name=${encodeURIComponent(A)}&key=secretive`, await signIn(owner))).text();
  expect(itself).toContain("The runner answered: error: unavailable: secretive fetches its own Secret, so its stderr can&#39;t be masked");
  expect(itself).not.toContain("data-logs>");
  const host = await (await req(`/runner-settings?name=${encodeURIComponent(A)}`, await signIn(owner))).text();
  expect(host).not.toContain('id="logs"'); // the host's settings have no agent
  const visitor = await (await req(`/runner-settings?name=${encodeURIComponent(A)}&key=hello`, await signIn(bob))).text();
  expect(visitor).toContain("data-denied");
  expect(visitor).not.toContain("started &lt;b&gt;");
  expect(visitor).not.toContain('id="logs"');
});

test("a control is the runner's answer; an unknown verb is never sent", async () => {
  const s = await signIn(owner);
  const before = askedOf("stop hello");
  const t = await (await req("/runner-control", s, { name: A, verb: "stop", agent: "hello", danger: "1" })).text();
  expect(askedOf("stop hello")).toBe(before + 1);
  expect(t).toContain("Stop hello: the runner answered");
  expect(t).toContain("<title>Manage hello"); // back on the agent's own page
  const n = asked.length;
  expect((await req("/runner-control", s, { name: A, verb: "frobnicate", agent: "hello" })).status).toBe(400);
  expect((await req("/runner-control", s, { name: A, verb: "stop", agent: "hello world", danger: "1" })).status).toBe(400);
  expect(asked.length).toBe(n);
  const silent = await (await req("/runner-control", s, { name: B, verb: "stop", agent: "hello", danger: "1" })).text();
  expect(silent).toContain("data-runner-warning>Stop hello was sent and its outcome is not known");
}, 15_000);

test("settings show the author's files read only and the host's in forms, absent said as absent", async () => {
  const t = await (await req(`/runner-settings?name=${encodeURIComponent(A)}&key=hello`, await signIn(owner))).text();
  expect(t).toContain('<div class="runner-file" data-file="agent.d/hello/env.dist"><h3 class="file-head"><code>agent.d/hello/env.dist</code> <span class="muted">— read only, from the agent&#39;s code</span></h3><pre class="file-view">GREETING=hi\nNAME=\n</pre></div>');
  expect(t).not.toMatch(/<form[^>]*data-file="agent\.d/);
  expect(t).not.toContain("rd105-file-sentinel");
  expect(t).toContain("Values stay on this host; a write in flight passes through the bus.");
  expect(t).not.toContain("rd105-bus-sentinel");
  expect(t).toContain(`stored: sha256:${createHash("sha256").update(files["runner/hello/env"]!).digest("hex")} (NAME, BUS)`);
  expect(t).toContain("/var/lib/agent-bus/runner/runner/hello/env");
  expect(t).toContain("#f-secret");
  expect(t).toMatch(/<form method="post" action="\/runner-file" class="runner-file" data-file="runner\/hello\/env">.*?<textarea name="content"[^>]*>\n<\/textarea>/s);
  expect(t).toMatch(/<form method="post" action="\/runner-file" class="runner-file" data-file="runner\/hello\/agent.json"><h3 class="file-head"><code>runner\/hello\/agent.json<\/code> <span class="muted">— overrides processes, deadline, idle, depends, start · absent<\/span><span data-sample>/); // one line: file, what, absent, sample
  const none = await (await req(`/runner-settings?name=${encodeURIComponent(A)}&key=plain`, await signIn(owner))).text();
  expect(none).toContain('<div class="runner-file" data-file="agent.d/plain/env.dist"><h3 class="file-head"><code>agent.d/plain/env.dist</code> <span class="muted">— absent</span></h3></div>');
  const inv = await (await req(`/runner-settings?name=${encodeURIComponent(A)}`, await signIn(owner))).text();
  expect(inv).toContain('data-file="runner/agents.json"');
  expect(inv).toMatch(/data-file="runner\/agents.json">.*?<span data-sample><a class="docs-link" href="https:\/\/github.com\/parf\/ai-agent-bus\/blob\/main\/docs\/runner\/agents.json.dist"/s);
  expect(t).toMatch(/data-file="runner\/hello\/agent.json">.*?<span data-sample><a class="docs-link" href="https:\/\/github.com\/parf\/ai-agent-bus\/blob\/main\/docs\/runner\/agent.json.dist"/s);
  expect(t).not.toMatch(/data-file="runner\/hello\/env">(?:(?!<\/form>).)*data-sample/s); // an env has no sample
  expect(t).toContain('<h3 class="file-head"><code>runner/hello/env</code> <span class="muted">— KEY=value per line; holds secrets</span></h3>'); // present: no absent
  expect(t).not.toContain("Shipped with the agent");
  expect(inv).not.toContain("agent.d/");
});

test("a visitor who may see the runner but not manage it is told so once, and offered nothing", async () => {
  const s = await signIn(bob);
  for (const page of [`/runner-settings?name=${encodeURIComponent(A)}&key=hello`, `/runner-settings?name=${encodeURIComponent(A)}`]) {
    const t = await (await req(page, s)).text();
    expect(t).toContain('<p class="warn" role="alert" data-denied>Access denied: only the runner&#39;s Owner and Maintainers manage it.</p>');
    for (const offered of ['action="/runner-control"', 'action="/runner-reload"', 'action="/runner-file"', 'action="/runner-instance"', "data-danger-zone"]) expect(t).not.toContain(offered);
    // The shared Ask AI dialog has a textarea outside the runner settings.
    const main = /<main\b[^>]*>[\s\S]*?<\/main>/.exec(t)?.[0];
    expect(main).toContain("data-denied");
    expect(main).not.toContain("<textarea");
    expect(t).not.toContain("rd105-file-sentinel");
    expect(t).not.toContain("rd105-bus-sentinel"); // the host's env stays the runner's
  }
  const own = await (await req(`/runner-settings?name=${encodeURIComponent(A)}&key=hello`, await signIn(owner))).text();
  expect(own).not.toContain("data-denied"); // the Owner is not told it
});

test("a runner that does not answer is not a refusal: no Access denied, the silence said", async () => {
  const s = await signIn(owner);
  for (const page of [`/runner-settings?name=${encodeURIComponent(B)}&key=hello`, `/runner-settings?name=${encodeURIComponent(B)}`]) {
    const t = await (await req(page, s)).text();
    expect(t).not.toContain("data-denied");
    expect(t).toContain("No answer within 2 s.");
  }
}, 15_000);

test("a save sends the file whole; a refusal clears private text; the author's files are not a target", async () => {
  const s = await signIn(owner);
  const ok = await (await req("/runner-file", s, { name: A, key: "hello", file: "runner/hello/env", content: "\r\n\r\nNAME=you\r\n" })).text();
  // A first blank line, as the browser sends it after dropping the opening newline, stays.
  expect(askedOf("write runner/hello/env\n\n\nNAME=you\n")).toBe(1);
  expect(ok).toContain("Saved runner/hello/env: the runner checked and applied it.");
  const bad = await (await req("/runner-file", s, { name: A, key: "hello", file: "runner/hello/env", content: "bad line rd105-file-sentinel" })).text();
  expect(bad).toContain("data-runner-warning>Saving runner/hello/env was not carried out. The runner answered: error: runner/hello/env: line 1");
  expect(bad).toMatch(/data-file="runner\/hello\/env">.*?<textarea name="content"[^>]*>\n<\/textarea>/s);
  expect(bad).not.toContain("rd105-file-sentinel");
  const n = asked.length;
  expect((await req("/runner-file", s, { name: A, key: "hello", file: "agent.d/hello/env.dist", content: "X=1" })).status).toBe(400);
  expect((await req("/runner-file", s, { name: A, key: "hello", file: "runner/tokens/x", content: "X=1" })).status).toBe(400);
  expect(asked.length).toBe(n);
});

test("an instance is created and deleted by the runner's own calls", async () => {
  const s = await signIn(owner);
  const made = await (await req("/runner-instance", s, { name: A, verb: "create", key: "hello/work" })).text();
  expect(askedOf("create hello/work")).toBe(1);
  expect(made).toContain("Created hello/work: configure its env below.");
  expect(made).toContain('data-file="runner/hello/work/env"');
  const confirm = await (await req(`/runner-instance-delete?name=${encodeURIComponent(A)}&key=hello/work`, s)).text();
  expect(confirm).toContain("<code>runner/hello/work/env</code>, with the secrets in it");
  expect(confirm).toContain("its record on the bus, with its inbox, bus secret and configuration");
  expect(made).toMatch(new RegExp(`Danger zone \\(Delete\\)</summary>.*?<span class="danger-action" data-danger="delete" title="[^"]+"><a class="btn btn-danger" href="/runner-instance-delete\\?name=${encodeURIComponent(A)}&amp;key=hello%2Fwork" data-delete`, "s"));
  const unconfirmed = await (await req("/runner-instance", s, { name: A, verb: "delete", key: "hello/work", confirm: "hello/wor", danger: "1" })).text();
  expect(unconfirmed).toContain("data-runner-warning>Type hello/work to delete it; nothing was deleted.");
  expect(unconfirmed).toContain('name="confirm" value="hello/wor"');
  expect(unconfirmed).toContain("danger=open");
  expect(askedOf("delete hello/work")).toBe(0);
  const gone = await (await req("/runner-instance", s, { name: A, verb: "delete", key: "hello/work", confirm: "hello/work", danger: "1" })).text();
  expect(askedOf("delete hello/work")).toBe(1);
  expect(gone).toContain("Deleting hello/work: the runner answered");
  expect((await req("/runner-instance", s, { name: A, verb: "delete", key: "hello" })).status).toBe(400);
});

test("runner danger stays open after a refused action", async () => {
 const s=await signIn(owner);refuseStop=true;
 try {
  const page=await (await req("/runner-control",s,{name:A,agent:"hello",verb:"stop",danger:"1"})).text();
  expect(page).toContain("fixture refuses stop");
  expect(page).toMatch(/<details class="danger-inline" data-danger-zone open><summary>/);
  expect(page).toContain('data-danger="stop"');
 } finally {refuseStop=false;}
});

// The fake above copies the real runner's rule; a verb added to one and not the other would let a test pass
// against a runner that does not exist.
test("the fake runner's managing verbs are the real runner's", () => {
  const go = Bun.file(join(import.meta.dir, "../../cmd/agent-bus-runner/verbs.go"));
  return go.text().then(src => {
    const block = /^var runnerVerbs = \[\]runnerVerb\{([\s\S]*?)^\}/m.exec(src);
    expect(block).not.toBeNull();
    const real = block![1]!.split("\n").filter(row => /\bmanaging:\s*true\b/.test(row))
      .map(row => {
        const name = /\bname:\s*"([^"]+)"/.exec(row)?.[1];
        if (!name) throw new Error(`Managing runner verb needs a literal name: ${row.trim()}`);
        return name;
      }).sort();
    expect(real.length).toBeGreaterThan(5);
    expect([...MANAGING].sort()).toEqual(real);
  });
});

// RW21: bob may see alpha and send it status (the daemon admits him), but start, stop and reload are for the
// runner's Owner and Maintainers, and the runner refuses everyone else. A forged post reaches the runner as bob,
// is refused there, changes nothing, and the page never says it worked. The refusal here is the fake's copy of the
// runner's rule; the real runner's is checked in smoke (the runner section, a non-Maintainer caller).
test("RW21 a visitor who may see the runner but not manage it cannot start, stop or reload through forged posts", async () => {
  const s = await signIn(bob);
  const ranBefore = [...ran];
  const forged: [string, Record<string, string>][] = [
    ...["start", "stop", "restart", "enable", "disable"].map(verb => ["/runner-control", { name: A, verb, agent: "hello", ...(verb === "stop" || verb === "disable" ? { danger: "1" } : {}) }] as [string, Record<string, string>]),
    ["/runner-reload", { name: A }], ["/runner-reload", { name: A, key: "hello" }],
  ];
  for (const [path, form] of forged) {
    const sent = asked.length;
    const page = await (await req(path, s, form)).text();
    const what = `${path} ${form.verb ?? "reload"}`;
    // The page around the refusal asks for more (status, files); the verb itself went once, to alpha, as the visitor.
    const verbBody = form.verb ? `${form.verb} ${form.agent}` : "reload";
    expect(asked.slice(sent).filter(a => a.runner === A && a.body === verbBody).length, `${what} reached the runner`).toBe(1);
    expect(page, what).toContain("was not carried out");
    expect(page, what).toContain("is for the runner&#39;s Owner and Maintainers");
    expect(page, what).not.toContain("the runner answered");
    expect(page, what).not.toContain("Reloaded:");
  }
  expect(ran, "a forged post made the runner do something").toEqual(ranBefore);
  // The agent is still served: alpha still lists it, as before.
  const list = await (await req(`/runner?name=${encodeURIComponent(A)}`, s)).text();
  expect(rows(list, "agent")).toContain("#hello@test");
  // The positive control: the same posts as the Owner do reach the verb.
  const owned = await signIn(owner);
  await (await req("/runner-reload", owned, { name: A })).text();
  for (const verb of ["stop", "start", "restart", "enable", "disable"]) await (await req("/runner-control", owned, { name: A, verb, agent: "hello", ...(verb === "stop" || verb === "disable" ? { danger: "1" } : {}) })).text();
  // (The pages after them read the host's files as the Owner, which also counts as carried out.)
  const ownerRan = ran.slice(ranBefore.length);
  for (const verb of ["reload", "stop", "start", "restart", "enable", "disable"]) expect(ownerRan, `the Owner's ${verb} reaches the runner`).toContain(verb);
}, 20_000);

test("runner status requires current identity and control fields", () => {
 const row = {name:"#worker@test",key:"worker",state:"refused",enabled:true};
 expect(currentRunnerAnswer({agents:[row]})).toBe(true);
 expect(currentRunnerAnswer({agents:[]})).toBe(true);
 for (const key of ["name","key","state","enabled"]) {
   const missing: Record<string,unknown> = {...row}; delete missing[key];
   expect(currentRunnerAnswer({agents:[missing]})).toBe(false);
   expect(currentRunnerAnswer({agents:[{...row,[key]:null}]})).toBe(false);
 }
 for (const bad of [null,[],{}, {agents:[false]}, {agents:[{...row,key:""}]}, {agents:[{...row,enabled:"true"}]}]) expect(currentRunnerAnswer(bad)).toBe(false);
});

test("unsupported runner rows cannot expose agent controls", async () => {
 const session = await signIn(owner);
 const row: Record<string,unknown> = {name:"#hello@test",key:"hello",state:"idle",enabled:true};
 try {
  for (const field of ["key","name","state","enabled"]) {
   const bad = {...row}; delete bad[field]; responseAgents = [bad];
   const page = await (await req(`/runner?name=${encodeURIComponent(A)}`,session)).text();
   expect(page).toContain("unsupported status response");
   expect(page).not.toContain('data-manage');
   expect(page).not.toContain('data-agent="#hello@test"');
  }
 } finally {responseAgents = undefined;}
});

test("a package the runner is installing is counted as installing, not as other", async () => {
 const session = await signIn(owner);
 try {
  responseAgents = [{name:"#hello@test",key:"hello",state:"installing",reason:"an install of hello is under way",enabled:true}];
  const page = await (await req(`/runner?name=${encodeURIComponent(A)}`,session)).text();
  expect(page).toContain("<span data-counts>1 installing</span>");
 } finally {responseAgents = undefined;}
});

test("the host runner's bare #runner is a runner; a look-alike name or another kind is not", () => {
  for (const name of ["#runner@test", "#runner/alpha@test", "#runner/parf-user@parf.us", "#runner", "#runner/alpha", "#runner/parf-user"]) expect(isRunner({ name, kind: "agent" })).toBe(true);
  for (const name of ["#runners", "#runner/", "#runners@test", "#runner-x@test", "#hello/runner@test", "#runner@a@test", "#runner/a/b@test", "runner@test"]) expect(isRunner({ name, kind: "agent" })).toBe(false);
  expect(isRunner({ name: "#runner@test", kind: "queue" })).toBe(false);
});

// RW13: the settings page names an agent's files in the order the runner
// applies them. The order is read from the runner's own documentation, its one
// home, so the page cannot drift from it unseen.
test("an agent's settings say which file wins, in the documented order, and when a change applies", async () => {
  const doc = readFileSync(resolve(import.meta.dir, "../../../docs/runner/configuration.md"), "utf8");
  const order = (lead: string) => doc.match(new RegExp(`${lead} apply in order: (.*?)(?:; each later one wins)?\\.\n`))![1]!.split(/, (?:then )?/);
  const s = await signIn(owner);
  const page = async (key: string) => (await (await req(`/runner-settings?name=${encodeURIComponent(A)}&key=${key}`, s)).text());
  const inOrder = (html: string, data: string, want: string[]) => {
    const li = html.match(new RegExp(`<li ${data}>(.*?)</li>`, "s"))![1]!;
    let at = -1;
    for (const w of want) {
      const i = li.indexOf(w);
      expect(i, `${data}: ${w} after the one before it`).toBeGreaterThan(at);
      at = i;
    }
    return li;
  };
  for (const [key, instance] of [["hello", false], ["hello/work", true]] as const) {
    const html = await page(key);
    // Each documented layer as this page names it, for this agent.
    const env = order("Env layers").filter(l => instance || !l.includes("<instance>")).map(l =>
      l.startsWith("`") ? `<code>${l.slice(1, -1).replace("<agent>/<instance>", key).replace("<agent>", "hello")}</code>` : l.replace("'", "’"));
    const options = order("Option overrides").filter(l => instance || !l.includes("instance")).map(l =>
      l.includes("author") ? "the author’s <code>agent.json</code>" : l.includes("agent-wide") ? "<code>runner/hello/agent.json</code>" : `<code>runner/${key}/agent.json</code>`);
    expect(env.length).toBe(instance ? 4 : 3);
    expect(options.length).toBe(instance ? 3 : 2);
    const envLi = inOrder(html, "data-env-order", env);
    inOrder(html, "data-option-order", options);
    if (!instance) expect(envLi).not.toContain("hello/work");
    expect(html).toContain("Each later one wins.");
    expect(html).toContain("runner/configuration.md#technical-details");
    expect(html).toMatch(/data-applies>A Save here applies at once: a script run per message uses it on its next message; a kept process is restarted when its environment or launch changed, and otherwise told by SIGHUP\. A hand edit on the host, or a change of the record’s Secret, waits for Reload or Restart\./);
  }
  // An agent that serves itself gets only the host's env layers: no env.dist,
  // no bus Secret in its environment (serve.go environmentWithSecrets).
  const own = await page("secretive");
  const ownEnv = inOrder(own, "data-env-order", order("Env layers").filter(l => l.startsWith("`runner/<agent>/env")).map(l => `<code>${l.slice(1, -1).replace("<agent>", "secretive")}</code>`));
  expect(ownEnv).not.toContain("env.dist");
  expect(ownEnv).not.toContain("Secret");
  expect(own).toContain("data-applies>A Save here applies at once: the agent is restarted when its environment or launch changed, and otherwise told by SIGHUP. A hand edit on the host waits for Reload or Restart.");
  // The host's own settings have no layers: one reload applies them.
  const host = await (await req(`/runner-settings?name=${encodeURIComponent(A)}`, s)).text();
  expect(host).not.toContain("data-precedence");
  expect(host).toContain("Reload the runner to apply changes.");
});

// SN1: a runner registered bare is this node's: listed, opened, its Host the
// node's realm, and an agent with no status row named bare, never "#key@#runner".
test("SN1 a bare-named runner is listed and opened, its host and agents this node's", async () => {
  const E = "#runner/eps";
  await api("/register", { name: E, kind: "agent", descr: "bare runner" });
  void fakeRunner(E, (await api("/token", { name: E })).token);
  const s = await signIn(owner);
  expect(await (await req("/runners", s)).text()).toContain(`<code>${E}</code>`);
  const page = await (await req(`/runner?name=${encodeURIComponent(E)}`, s)).text();
  // The node's realm from the visitor's status, never the runner's own name.
  const realm = (await api("/status", undefined, owner, "GET")).realm;
  expect(page.match(/<dt>Host<\/dt><dd>([^]*?)<\/dd>/)?.[1]).toBe(realm ? `<code>${realm}</code>` : '<span class="muted">this node</span>');
  expect(page).not.toContain("<code>#runner/eps</code></dd>");
  const settings = await (await req(`/runner-settings?name=${encodeURIComponent(E)}&key=nobody`, s)).text();
  expect(settings).toContain('<code class="name">#nobody</code>');
  expect(settings).not.toContain("#nobody@");
});

// RW16: packages installed, updated and removed from the web. The face asks
// first that the visitor manages the runner; the runner decides again.
const COMMIT40 = "0123456789abcdef0123456789abcdef01234567";
const sentTo = (verb: string) => asked.filter(a => a.runner === A && a.body.split(/\s/)[0] === verb).map(a => a.body);

test("a manager installs a bundled package, updates one from a pinned commit with its name typed again, and removes a writable one", async () => {
  const s = await signIn(owner);
  const host = await (await req(`/runner-settings?name=${encodeURIComponent(A)}`, s)).text();
  expect(host).toContain('data-install="new"');
  const page = await (await req(`/runner-settings?name=${encodeURIComponent(A)}&key=hello`, s)).text();
  expect(page).toContain('data-install="update"');
  expect(page).toContain(`href="/runner-remove?name=${encodeURIComponent(A)}&amp;key=hello" data-remove`);
  // A bundled package is never offered Remove: the runner would refuse it.
  expect(await (await req(`/runner-settings?name=${encodeURIComponent(A)}&key=secretive`, s)).text()).not.toContain("data-remove");

  const bundled = await (await req("/runner-install", s, { name: A, agent: "newpkg" })).text();
  expect(sentTo("install")).toContain("install newpkg");
  expect(bundled).toContain("Installing newpkg: the runner answered.");

  // From a repository: nothing is sent until the name is typed again.
  const before = sentTo("install").length;
  const unconfirmed = await (await req("/runner-install", s, { name: A, agent: "hello", replace: "1", url: "https://example.org/hello.git", commit: COMMIT40, confirm: "hell" })).text();
  expect(unconfirmed).toContain("Type hello again to install code from a repository; nothing was installed.");
  const short = await (await req("/runner-install", s, { name: A, agent: "hello", replace: "1", url: "https://example.org/hello.git", commit: "0123abc", confirm: "hello" })).text();
  expect(short).toContain("The commit must be the full 40- or 64-hex id");
  expect(sentTo("install").length).toBe(before);
  const updated = await (await req("/runner-install", s, { name: A, agent: "hello", replace: "1", url: "https://example.org/hello.git", commit: COMMIT40, confirm: "hello" })).text();
  expect(sentTo("install")).toContain(`install --replace hello git https://example.org/hello.git ${COMMIT40}`);
  expect(updated).toContain("Updating hello: the runner answered.");
  const refused = await (await req("/runner-install", s, { name: A, agent: "refused" })).text();
  expect(refused).toContain("Installing refused was not carried out. The runner answered: error: fixture refuses this install");

  // Remove: the next page asks for the name again; only then is it sent.
  expect(await (await req(`/runner-remove?name=${encodeURIComponent(A)}&key=hello`, s)).text()).toContain("Type <code>hello</code> to confirm");
  const wrong = await (await req("/runner-remove", s, { name: A, key: "hello", danger: "1", confirm: "hell" })).text();
  expect(wrong).toContain("Type hello to remove it; nothing was removed.");
  expect(sentTo("remove")).toEqual([]);
  const removed = await (await req("/runner-remove", s, { name: A, key: "hello", danger: "1", confirm: "hello" })).text();
  expect(sentTo("remove")).toEqual(["remove hello"]);
  expect(removed).toContain("Removed hello: kept work data, tokens and bus records");
});

test("a repository address with a credential is neither sent nor shown again", async () => {
  const s = await signIn(owner);
  const before = asked.length;
  for (const url of ["https://someone:hunter2-sentinel@example.org/r.git", "https://hunter2-sentinel@example.org/r.git", "https://example.org/r.git?token=hunter2-sentinel"]) {
    const t = await (await req("/runner-install", s, { name: A, agent: "hello", replace: "1", url, commit: COMMIT40, confirm: "hello" })).text();
    expect(t).toContain("Nothing was installed.");
    expect(t).not.toContain("hunter2-sentinel");
  }
  expect(asked.slice(before).some(a => a.body.includes("hunter2-sentinel"))).toBe(false);
});

test("a visitor who does not manage the runner, or a form from another site, sends no install or remove", async () => {
  const before = asked.length;
  const b = await signIn(bob);
  const install = await req("/runner-install", b, { name: A, agent: "newpkg" });
  expect(install.status).toBe(403);
  const remove = await req("/runner-remove", b, { name: A, key: "hello", danger: "1", confirm: "hello" });
  expect(remove.status).toBe(403);
  // The owner's own session, posted from another origin.
  const s = await signIn(owner);
  const forged = await handle(new Request(ORIGIN + "/runner-install", { method: "POST", headers: { host: "127.0.0.1:6782", cookie: `agent_bus_session=${s}`, origin: "https://evil.example", "content-type": "application/x-www-form-urlencoded" }, body: new URLSearchParams({ name: A, agent: "newpkg" }).toString() }));
  expect(forged.status).toBe(403);
  expect(asked.slice(before).filter(a => /^(install|remove)\b/.test(a.body))).toEqual([]);
});

test("Removed is said only on the remove's own answer; an outcome not known says so over a fresh status", async () => {
  const s = await signIn(owner);
  const before = { control: waits.control, status: waits.status };
  responseAgents = [{ name: "#late@test", key: "late", agent_dir: "/var/lib/agent-bus/agent.d/late", enabled: true, state: "idle" }];
  try {
    // The late runner answers each call 1.5 s after the one before: the remove
    // times out, and the fresh status after it, queued behind it, does not.
    waits.control = 500; waits.status = 5000;
    const t = await (await req("/runner-remove", s, { name: D, key: "late", danger: "1", confirm: "late" })).text();
    expect(t).not.toContain("Removed late");
    expect(t).toContain("Removing late was sent and its outcome is not known");
    expect(t).toContain('data-agent="#late@test"'); // the agent's page, from the fresh status
  } finally { waits.control = before.control; waits.status = before.status; responseAgents = undefined; }
}, 20_000);

test("one rule decides Remove: never a bundled name, a package outside the runner's directory, or a visitor who does not manage it", async () => {
  const s = await signIn(owner);
  // A bundled name, even for a writable copy: hello is made bundled here.
  const pack = mkdtempSync(join(dir, "pack-")), was = bundledPack.dir;
  mkdirSync(join(pack, "hello")); writeFileSync(join(pack, "hello", "agent.json"), "{}");
  bundledPack.dir = pack;
  try {
    expect(await (await req(`/runner-settings?name=${encodeURIComponent(A)}&key=hello`, s)).text()).not.toContain("data-remove");
    expect((await req(`/runner-remove?name=${encodeURIComponent(A)}&key=hello`, s)).status).toBe(400);
    expect((await req("/runner-remove", s, { name: A, key: "hello", danger: "1", confirm: "hello" })).status).toBe(400);
  } finally { bundledPack.dir = was; }
  // Outside the runner's own agent directory.
  expect((await req(`/runner-remove?name=${encodeURIComponent(A)}&key=secretive`, s)).status).toBe(400);
  expect((await req("/runner-remove", s, { name: A, key: "secretive", danger: "1", confirm: "secretive" })).status).toBe(400);
  // Not a manager: not even the confirmation page.
  expect((await req(`/runner-remove?name=${encodeURIComponent(A)}&key=hello`, await signIn(bob))).status).toBe(403);
  expect(asked.filter(a => a.runner === A && a.body.startsWith("remove ") && a.body !== "remove hello")).toEqual([]);
});

test("a refusal that repeats the repository address shows it cut out", async () => {
  const s = await signIn(owner);
  const t = await (await req("/runner-install", s, { name: A, agent: "hello", replace: "1", url: "https://example.org/echo-sentinel.git", commit: COMMIT40, confirm: "hello" })).text();
  expect(t).toContain("Updating hello was not carried out. The runner answered: error: could not fetch [the repository address]");
  expect(t).not.toContain("echo-sentinel");
  // Longer than the 500 characters shown of a refusal: hidden before the cut.
  const long = `https://example.org/${"private-sentinel/".repeat(40)}echo.git`;
  const cut = await (await req("/runner-install", s, { name: A, agent: "hello", replace: "1", url: long, commit: COMMIT40, confirm: "hello" })).text();
  expect(cut).toContain("The runner answered: error: could not fetch [the repository address]");
  expect(cut).not.toContain("private-sentinel");
});

test("the bundled pack is src/agents from the source tree and agents beside a compiled binary", () => {
  expect(packDir("/opt/ab/src/web/pages", "/usr/bin/bun")).toBe("/opt/ab/src/agents");
  expect(packDir("/$bunfs/root/pages", "/opt/agent-bus/1.1.7/agent-bus-ts")).toBe("/opt/agent-bus/1.1.7/agents");
});
