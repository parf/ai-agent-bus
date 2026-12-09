// The faces leg of the capability list's drift check
// (Plans/R1.1/admin-mcp.md#how-drift-is-caught): every capability this face
// offers has a form, every capability a page names exists and is this face's,
// no page reaches an admin route or runner verb except through the list, every
// other daemon write is a route the list names as not exposed or an exception
// named below, and a destructive change is made only from a danger zone.
import { expect, test } from "bun:test";
import { readdirSync, readFileSync, statSync } from "node:fs";
import { join, relative } from "node:path";
import { capabilities, aiOffered, offered, perform, verbCall, withMarks, MarkRefused, capability, DANGER_FIELD, type Capability } from "../capabilities.ts";
import { LocalProblem, type Ctx } from "../ctx.ts";
import list from "../../internal/capabilities/capabilities.json" with { type: "json" };

const web = join(import.meta.dir, "..");

function sources(dir = web): string[] {
  const out: string[] = [];
  for (const name of readdirSync(dir)) {
    const path = join(dir, name);
    if (["node_modules", "test", "assets", "style", "web-face"].includes(name)) continue;
    if (statSync(path).isDirectory()) out.push(...sources(path));
    else if (/\.tsx?$/.test(name) && name !== "capabilities.ts") out.push(path);
  }
  return out;
}

const files = sources().map(path => ({ path: relative(web, path), src: readFileSync(path, "utf8") }));
const ids = new Set(capabilities.map(c => c.id));

/** Every quoted capability id a page names: in perform, verbCall or pathOf, or a map of them. */
function named(): Map<string, string[]> {
  const prefixes = [...new Set(capabilities.map(c => c.id.split(".")[0]))].join("|");
  const literal = new RegExp(`"((?:${prefixes})\\.[a-z][a-z-]*)"`, "g");
  const out = new Map<string, string[]>();
  // Only lines that name capabilities: perform, verbCall, pathOf, or a map of them.
  for (const { path, src } of files) for (const line of src.split("\n")) {
    if (!/\b(perform|verbCall|pathOf)\b|_CAPABILITY\b/.test(line)) continue;
    for (const m of line.matchAll(literal)) out.set(m[1]!, [...(out.get(m[1]!) ?? []), path]);
  }
  return out;
}

test("every capability this face offers has a form, and every one a page names is this face's", () => {
  const seen = named();
  for (const id of seen.keys()) {
    expect(ids.has(id), `${seen.get(id)} names ${id}, which the capability list does not have`).toBe(true);
    expect(offered(capabilities.find(c => c.id === id)!, "web"), `${seen.get(id)} names ${id}, which the Web Face does not offer`).toBe(true);
  }
  const missing = capabilities.filter(c => offered(c, "web") && !seen.has(c.id)).map(c => c.id);
  expect(missing, "capabilities the Web Face offers with no form or read naming them").toEqual([]);
});

test("no page reaches an admin route or runner verb except through the list", () => {
  const routes = new Set(capabilities.filter(c => c.route).map(c => c.route!));
  const paths = new Set([...routes].map(r => r.split(" ")[1]!));
  const verbs = capabilities.filter(c => c.verb).map(c => c.verb!).join("|");
  const direct = /\b(?:bus|get|call)(?:<[^()]*>)?\(\s*(?:"(GET|POST|PUT|DELETE)",\s*)?"(\/[^"?]*)"/g;
  const runnerBody = new RegExp(`\\b(?:observe|act|call)\\([^;]*?, [\`"](?:${verbs})\\b`, "g");
  const found: string[] = [];
  for (const { path, src } of files) {
    for (const m of src.matchAll(direct)) {
      const method = m[1] ?? "GET";
      if (routes.has(`${method} ${m[2]}`) || (!m[1] && paths.has(m[2]!) && routes.has(`GET ${m[2]}`))) found.push(`${path}: ${method} ${m[2]}`);
    }
    if (path.startsWith("pages/runners")) for (const m of src.matchAll(runnerBody)) found.push(`${path}: ${m[0]}`);
  }
  expect(found, "admin calls that bypass the capability list").toEqual([]);
});

/** Daemon writes whose route is not a literal, so neither the list nor its
 *  not_exposed routes can vouch for them. Each is named with its reason; any
 *  other variable-route write fails the check below. */
const VARIABLE_WRITES: Record<string, string> = {
};

/** The routes a route expression can be: one literal, or a condition whose
 *  every alternative is a literal. Anything else, even with a literal in it,
 *  is a variable route (undefined). */
function routeLiterals(expr: string): string[] | undefined {
  const lit = String.raw`"(\/[^"?\\]*)"`;
  const one = new RegExp(`^${lit}$`).exec(expr);
  if (one) return [one[1]!];
  const either = new RegExp(String.raw`^[\w.!()\s=<>&|]+\?\s*${lit}\s*:\s*${lit}$`).exec(expr);
  return either ? [either[1]!, either[2]!] : undefined;
}

test("a route expression counts only when every route it can be is a literal", () => {
  expect(routeLiterals('"/kv/set"')).toEqual(["/kv/set"]);
  expect(routeLiterals('force ? "/release-force" : "/release"')).toEqual(["/release-force", "/release"]);
  for (const expr of ['on ? "/schedule/enable" : path', 'path ?? "/kv/set"', '"/kv/" + op', "`/schedule/${op}`", "change.path"]) {
    expect(routeLiterals(expr), expr).toBeUndefined();
  }
});

test("every other daemon write is a route the list names as not exposed, or a named exception", () => {
  const capabilityRoutes = new Set(capabilities.filter(c => c.route).map(c => c.route!));
  const notExposed = new Set((list.not_exposed as { routes?: string[] }[]).flatMap(r => r.routes ?? []));
  const write = /\b(?:bus|call)(?:<[^()]*>)?\(\s*"(POST|PUT|DELETE)",\s*([^,)]+)/g;
  const found: string[] = [];
  const used = new Set<string>();
  for (const { path, src } of files) for (const m of src.matchAll(write)) {
    const expr = m[2]!.trim();
    const literals = routeLiterals(expr);
    if (!literals) {
      const key = `${path}: ${expr}`;
      if (key in VARIABLE_WRITES) used.add(key);
      else found.push(`${key} (a variable route nobody vouches for)`);
      continue;
    }
    for (const route of literals.map(l => `${m[1]} ${l}`)) {
      if (capabilityRoutes.has(route)) found.push(`${path}: ${route} (a capability's route, not taken through the list)`);
      else if (!notExposed.has(route)) found.push(`${path}: ${route} (in neither the list nor not_exposed)`);
    }
  }
  expect(found, "daemon writes outside the list").toEqual([]);
  expect(Object.keys(VARIABLE_WRITES).filter(k => !used.has(k)), "named exceptions no page makes any more").toEqual([]);
});

/** A visitor's request as perform sees it: its form, and every daemon call it would make. */
function fakeCtx(form: Record<string, string>) {
  const calls: string[] = [];
  const ctx = { f: (k: string) => form[k] ?? "", bus: async (method: string, path: string) => { calls.push(`${method} ${path}`); return {}; } } as unknown as Ctx;
  return { ctx, calls };
}

test("a destructive change needs its danger zone, and a plain one refuses it; neither calls the daemon when refused", async () => {
  const destructive = capabilities.filter(c => c.route && c.destructive && offered(c, "web"));
  const plain = capabilities.filter(c => c.route && !c.route.startsWith("GET ") && !c.destructive && offered(c, "web"));
  expect(destructive.length).toBeGreaterThan(3);
  for (const c of destructive) {
    const without = fakeCtx({});
    expect(perform(without.ctx, c.id), c.id).rejects.toBeInstanceOf(LocalProblem);
    expect(without.calls, c.id).toEqual([]);
    const from = fakeCtx({ [DANGER_FIELD]: "1" });
    // A body its marks admit: each field it must send.
    const body = Object.fromEntries(Object.entries(c.marks ?? {}).filter(([, v]) => v === null).map(([k]) => [k, "someone"]));
    await perform(from.ctx, c.id, { body });
    expect(from.calls, c.id).toEqual([c.route!]);
  }
  for (const c of plain) {
    const forged = fakeCtx({ [DANGER_FIELD]: "1" });
    expect(perform(forged.ctx, c.id), c.id).rejects.toBeInstanceOf(LocalProblem);
    expect(forged.calls, c.id).toEqual([]);
  }
  expect(() => verbCall(fakeCtx({}).ctx, "agent.stop", "hello")).toThrow(LocalProblem);
  expect(verbCall(fakeCtx({ [DANGER_FIELD]: "1" }).ctx, "agent.stop", "hello")).toBe("stop hello");
  expect(() => verbCall(fakeCtx({ [DANGER_FIELD]: "1" }).ctx, "agent.start", "hello")).toThrow(LocalProblem);
});

test("a plain change cannot carry a destructive sibling's mark, and each change keeps its own", async () => {
  // A save that would deactivate or transfer is refused before the daemon.
  for (const body of [{ name: "q@test", status: "inactive" }, { name: "q@test", owner: "bob" }]) {
    const f = fakeCtx({});
    expect(perform(f.ctx, "record.save", { body }), JSON.stringify(body)).rejects.toBeInstanceOf(LocalProblem);
    expect(f.calls).toEqual([]);
  }
  // The other state through a state change is refused, not quietly turned around.
  expect(() => withMarks(capability("user.reactivate"), { name: "bob", status: "inactive" })).toThrow(MarkRefused);
  expect(() => withMarks(capability("user.deactivate"), { name: "bob", status: "active" })).toThrow(MarkRefused);
  // A change sets its own mark, and a transfer must name the new owner.
  expect(withMarks(capability("record.deactivate"), { name: "q@test" })).toEqual({ name: "q@test", status: "down" });
  expect(withMarks(capability("record.retire"), { name: "q@test" })).toEqual({ name: "q@test", status: "retired" });
  expect(() => withMarks(capability("record.retire"), { name: "q@test", status: "down" })).toThrow(MarkRefused);
  expect(() => withMarks(capability("record.transfer"), { name: "q@test" })).toThrow(MarkRefused);
  expect(withMarks(capability("record.transfer"), { name: "q@test", owner: "bob" })).toEqual({ name: "q@test", owner: "bob" });
  // A save of the record's own fields passes untouched.
  expect(withMarks(capability("record.save"), { name: "q@test", descr: "d" })).toEqual({ name: "q@test", descr: "d" });
  // A user's profile save or create never deactivates: /user acts on status, and only /user/state is destructive.
  for (const id of ["user.save", "user.create"]) {
    const f = fakeCtx({});
    await expect(perform(f.ctx, id, { body: { name: "bob", status: "inactive", create: id === "user.create" } }), id).rejects.toBeInstanceOf(LocalProblem);
    expect(f.calls).toEqual([]);
  }
  expect(withMarks(capability("user.create"), { name: "bob" })).toEqual({ name: "bob", create: true });
  expect(() => withMarks(capability("user.save"), { name: "bob", create: true })).toThrow(MarkRefused);
});

test("a change sends only the fields its allow list and marks name, a written body included", async () => {
  // A field no one classified, or another capability's, is refused before the daemon.
  for (const [id, body] of [["user.save", { name: "bob", photo_png: "x" }], ["record.save", { name: "q@test", script: "x" }], ["group.administrators", { name: "@ops", members: [], remove: true }]] as const) {
    const f = fakeCtx({});
    await expect(perform(f.ctx, id, { body }), id).rejects.toBeInstanceOf(LocalProblem);
    expect(f.calls).toEqual([]);
  }
  // A configuration keeps its own bytes, and is held to the same list.
  const ok = fakeCtx({});
  await perform(ok.ctx, "record.configure", { bodyJSON: '{"name":"q@test","config":{"a": 1}}' });
  expect(ok.calls.length).toBe(1);
  for (const bodyJSON of ['{"name":"q@test","config":{},"secret":"x"}', '"q@test"']) {
    const f = fakeCtx({});
    await expect(perform(f.ctx, "record.configure", { bodyJSON }), bodyJSON).rejects.toBeInstanceOf(LocalProblem);
    expect(f.calls).toEqual([]);
  }
  // A member inside a member is held to the list too, by its dotted name.
  expect(withMarks(capability("record.save"), { name: "q@test", add_to_set: { allow: ["bob"] } })).toEqual({ name: "q@test", add_to_set: { allow: ["bob"] } });
  // A key is a name, never a path: "add.tags" spelled as one key is refused.
  // Nested lists and nulls in a list are refused, stricter than the decoder.
  for (const body of [{ name: "q@test", add: { owner: "bob" } }, { name: "q@test", add: "allow" }, { name: "q@test", add: [{ allow: ["x"] }, { status: "inactive" }] },
    { name: "q@test", "add.tags": ["x"] }, { name: "q@test", add: [[{ tags: ["x"] }]] }, { name: "q@test", add: [null] }]) {
    expect(() => withMarks(capability("record.save"), body), JSON.stringify(body)).toThrow(MarkRefused);
  }
  expect(withMarks(capability("record.register"), { name: "r@test", kind: "resource", resource: { uri: "file:///x", template: false } })).toBeDefined();
  expect(() => withMarks(capability("record.register"), { name: "r@test", kind: "resource", resource: { uri: "file:///x", size: 1 } })).toThrow(MarkRefused);
  // A name the list does not hold is refused, an inherited one included.
  for (const field of ["toString", "constructor", "__proto__", "hasOwnProperty"]) {
    expect(() => withMarks(capability("user.save"), JSON.parse(`{"name":"bob","${field}":"x"}`)), field).toThrow(MarkRefused);
    expect(() => withMarks(capability("record.unsubscribe"), JSON.parse(`{"channel":"n@test","${field}":"x"}`)), field).toThrow(MarkRefused);
  }
  // An unsubscribe is always off: its mark, not the caller's choice.
  expect(withMarks(capability("record.unsubscribe"), { channel: "news@test" })).toEqual({ channel: "news@test", off: true });
  expect(() => withMarks(capability("record.unsubscribe"), { channel: "news@test", off: false })).toThrow(MarkRefused);
});

test("the host's files and an agent's logs reach the person's browser and never an AI", () => {
  const hostFiles = capabilities.filter(c => c.verb === "read" || c.verb === "write" || c.verb === "logs");
  expect(hostFiles.map(c => c.id).sort()).toEqual(["agent.logs", "runner.read", "runner.write"]);
  for (const c of hostFiles) {
    expect(aiOffered(c), `${c.id} is offered to an AI`).toBe(false);
    expect(offered(c, "web"), `${c.id} is not the Web Face's`).toBe(true);
  }
  const both: Capability = { id: "x", route: "GET /x" };
  expect(aiOffered(both)).toBe(true);
});

test("a packaged tree carries the list where the web face imports it", () => {
  const build = readFileSync(join(web, "../build.sh"), "utf8");
  const pack = readFileSync(join(web, "../package.sh"), "utf8");
  const module = readFileSync(join(web, "capability-list.ts"), "utf8");
  // build.sh puts web/ and internal/ side by side under $out.
  expect(module).toContain('from "../internal/capabilities/capabilities.json"');
  expect(build).toContain('install -m 0644 internal/capabilities/capabilities.json "$out/internal/capabilities/capabilities.json"');
  expect(build).toContain('cp -pR "$web_stage/." "$out/web/"');
  expect(pack).toContain("internal/capabilities/capabilities.json");
});
