// The shared vectors, run against the TypeScript twin. The Python engine runs
// the same file; a case that passes here and fails there is a parity bug.
import { afterAll, expect, test } from "bun:test";
import vectors from "../../testdata/subscriptions.json";
import { checkText, compileFilter, FilterWorker, MATCH_MS, PATTERN_MS, SubscriptionError, Subscriptions, type Admission, type Options, type Port, type Row, type SendOutcome, type WarningCode } from "./subscriptions.ts";
import { ChatSubscriptions, KINDS, subscriptionList, type Kind, type SelectorCaps } from "./subscription-port.ts";
import { caller, fixture, owner, row } from "../slack/b29-fixture.ts";

const code = (fn: () => unknown): string | undefined => {
  try {
    fn();
  } catch (err) {
    return err instanceof SubscriptionError ? err.code : `not a SubscriptionError: ${err}`;
  }
  return undefined;
};

test("filter vectors: the common grammar and JS semantics", () => {
  expect(vectors.filters.length).toBeGreaterThan(0);
  for (const row of vectors.filters as { filter: string; text?: string; match?: boolean; error?: string }[]) {
    if (row.error) {
      expect({ filter: row.filter, code: code(() => { compileFilter(row.filter); if (row.text !== undefined) checkText(row.text); }) }).toEqual({ filter: row.filter, code: row.error });
      continue;
    }
    const re = compileFilter(row.filter);
    checkText(row.text!);
    expect({ filter: row.filter, text: row.text, match: re ? re.test(row.text!) : true }).toEqual({ filter: row.filter, text: row.text, match: row.match });
  }
});

type Step = Record<string, any>;

/** A port that answers from the step: its admission answers in order, its send outcome. */
function fake(initial: Row[]) {
  const store = new Map<string, unknown>(initial.map(r => [`sub.${r.id}`, structuredClone(r)]));
  const state = { checks: [] as unknown[], send: "must-not-send" as string, queries: [] as { who: string; target: string }[], writes: 0, attempts: 0,
    kind: "queue", store: "ok", counterStore: "ok" };
  const port: Port = {
    async admits(who, target): Promise<Admission> {
      state.queries.push({ who, target });
      if (!state.checks.length) throw new Error(`unscripted admission question ${who} -> ${target}`);
      const answer = state.checks.shift();
      return answer === true ? "yes" : answer === false || answer === "404" ? "no" : "unavailable";
    },
    async kind() { return state.kind; },
    async load() { return new Map(store); },
    async create(key, row) {
      state.writes++;
      if (store.has(key)) return false;
      store.set(key, structuredClone(row));
      // Applied, but the answer is lost: the engine must read the store again.
      if (state.store === "unknown_after") throw new Error("outcome unknown");
      return true;
    },
    // A write is a stored row or a counter write, as the Python harness counts.
    async remove(key) { return store.delete(key); },
    async counts(key, sent, dropped) {
      state.writes++;
      if (state.counterStore === "unknown") throw new Error("outcome unknown");
      Object.assign(store.get(key) as Row, { sent, dropped });
    },
    async send(): Promise<SendOutcome> {
      state.attempts++;
      if (state.send === "must-not-send") throw new Error("a send that must not happen");
      return state.send as SendOutcome;
    },
  };
  return { port, state, store };
}

// A creation-only case pins engines that check the author's reach to the source only
// when a subscription is made (Q326); this engine asks again before every send.
const cases = (vectors.cases as Record<string, any>[]).filter((c) => c.profile !== "creation-only");
let ran = 0;
afterAll(() => expect(ran).toBe(33)); // every case but the creation-only ones, counted as each one runs
for (const c of cases) {
  test(`case ${c.name}`, async () => {
    ran++;
    const { port, state } = fake(c.initial ?? []);
    const ids = [...(c.ids ?? [])];
    const warnings: WarningCode[] = [];
    const subs = new Subscriptions(port, c.source, {
      validateSelector: s => { if (typeof s !== "object" || s === null || Array.isArray(s)) throw new Error("selector"); },
      selectorMatches: (s, e) => Object.entries(s).every(([k, v]) => e[k] === v),
      warning: w => warnings.push(w),
      clock: () => new Date(c.now ?? "2026-01-01T00:00:00.000Z"),
      idFactory: () => ids.shift() ?? "ffffffffffff",
      ...(c.limits?.max_per_creator !== undefined ? { maxPerCreator: c.limits.max_per_creator } : {}),
      ...(c.limits?.max_subscriptions !== undefined ? { maxSubscriptions: c.limits.max_subscriptions } : {}),
    });
    await subs.reload();
    for (const [n, step] of (c.steps as Step[]).entries()) {
      const where = `${c.name} step ${n} ${step.op}`;
      state.checks = [...(step.checks ?? [])];
      state.send = step.send ?? "must-not-send";
      state.queries = [];
      state.writes = 0;
      state.attempts = 0;
      state.kind = step.kind ?? "queue";
      state.store = step.store ?? "ok";
      state.counterStore = step.counter_store ?? "ok";
      warnings.length = 0;
      const caller = { from: step.author, roles: step.roles ?? [], ...(step.original_to ? { original_to: step.original_to } : {}) };
      const want = step.expect;
      let got: Record<string, unknown> = {};
      try {
        if (step.op === "add") got.row = await subs.add(caller, step.target, step.selector, step.filter);
        else if (step.op === "list") got.rows = subs.list(caller);
        else if (step.op === "delete") got.deleted = await subs.delete(caller, step.id);
        else if (step.op === "deliver") {
          const deadline = step.deadline === "expired" ? Date.now() - 1000 : undefined;
          got = await subs.deliver(step.event, step.event.text, step.event.text, deadline === undefined ? {} : { deadline });
        } else throw new Error(`unknown op ${step.op}`);
      } catch (err) {
        if (!(err instanceof SubscriptionError)) throw err;
        got = { error: err.code };
      }
      const seen: Record<string, unknown> = { queries: state.queries, attempts: state.attempts, warnings: [...warnings], writes: state.writes };
      for (const field of Object.keys(seen)) if (field in want) got[field] = seen[field];
      expect({ where, ...got }).toEqual({ where, ...want });
      // Every scripted admission answer was asked for: none left over.
      expect({ where, unasked: state.checks }).toEqual({ where, unasked: [] });
    }
  });
}

const objectSelector: Options["validateSelector"] = s => { if (typeof s !== "object" || s === null || Array.isArray(s)) throw new Error("selector"); };

/** An engine over raw stored values, for what the vectors cannot hold. */
async function engine(stored: Record<string, unknown>, options: Partial<Options> = {}) {
  const { port, state, store } = fake([]);
  for (const [key, value] of Object.entries(stored)) store.set(key, structuredClone(value));
  const warnings: WarningCode[] = [];
  const subs = new Subscriptions(port, "#source@fixture.test", {
    validateSelector: objectSelector,
    selectorMatches: () => true,
    warning: w => warnings.push(w),
    idFactory: () => "0000000000ff",
    ...options,
  });
  await subs.reload();
  return { subs, port, state, store, warnings };
}

const good: Row = { id: "000000000001", target: "events@fixture.test", selector: {}, filter: "", created_by: "#writer@fixture.test",
  created_at: "2026-10-29T00:00:00.000Z", sent: 0, dropped: 0 };
const writer = { from: "#writer@fixture.test", roles: [] };
const manager = { from: "#manager@fixture.test", roles: ["maintainer"] };

test("damaged stored rows are listed to managers only, inert, and repaired only by a manager", async () => {
  const shapes: Record<string, unknown> = {
    "not an object": "text",
    "an array": [good],
    "a missing field": (({ dropped, ...r }) => r)(good),
    "an extra field": { ...good, paused: true },
    "a negative count": { ...good, sent: -1 },
    "an unsafe count": { ...good, dropped: 2 ** 53 },
    "a fractional count": { ...good, sent: 1.5 },
    "a local creation time": { ...good, created_at: "2026-10-29T00:00:00.000+01:00" },
    "an impossible creation time": { ...good, created_at: "2026-13-40T00:00:00.000Z" },
    "a filter that is not text": { ...good, filter: 7 },
    "a bad target": { ...good, target: "Events Queue" },
    "a creator that is no name": { ...good, created_by: null },
    "a refused selector": { ...good, selector: [] },
  };
  for (const [shape, value] of Object.entries(shapes)) {
    const v = typeof value === "object" && value !== null && !Array.isArray(value) ? { ...value, id: "000000000002" } : value;
    const { subs, state, warnings } = await engine({ "sub.000000000001": good, "sub.000000000002": v });
    const ids = (rows: { id: string }[]) => rows.map(r => r.id);
    expect({ shape, writer: ids(subs.list(writer)) }).toEqual({ shape, writer: ["000000000001"] });
    expect({ shape, manager: subs.list(manager) }).toEqual({ shape, manager: [good, { id: "000000000002", reason: "invalid_state" }] });
    // Delivery never reads it: only the good row asks and sends.
    state.checks = [true, true];
    state.send = "ok";
    expect({ shape, got: await subs.deliver({}, "x", "x") }).toEqual({ shape, got: { matched: 1, sent: 1, dropped: 0 } });
    expect({ shape, warnings, queries: state.queries.map(q => q.target) }).toEqual({ shape, warnings: [], queries: ["events@fixture.test", "#source@fixture.test"] });
    expect({ shape, code: await subs.delete(writer, "000000000002").catch(e => e.code) }).toEqual({ shape, code: "not_author" });
    expect({ shape, deleted: await subs.delete(manager, "000000000002") }).toEqual({ shape, deleted: true });
    expect({ shape, after: ids(subs.list(manager)) }).toEqual({ shape, after: ["000000000001"] });
  }
});

test("a damaged row still takes a place under the subscription limit", async () => {
  const { subs } = await engine({ "sub.000000000001": good, "sub.000000000002": "text" }, { maxSubscriptions: 2 });
  expect(await subs.add(writer, "events@fixture.test", {}).catch(e => e.code)).toBe("limit");
});

test("an expired deadline drops each selector candidate before its filter is tested", async () => {
  let tested = 0;
  const { subs, state, warnings } = await engine({ "sub.000000000001": { ...good, filter: "/nomatch/" } },
    { matcher: async () => { tested++; return "miss"; } });
  expect(await subs.deliver({}, "x", "x", { deadline: Date.now() - 1 })).toEqual({ matched: 1, sent: 0, dropped: 1 });
  expect({ tested, warnings, queries: state.queries, attempts: state.attempts }).toEqual({ tested: 0, warnings: ["deadline"], queries: [], attempts: 0 });
});

// Exponential backtracking inside the common grammar: seconds natively.
const slow = "(a|aa)+$";
const slowText = "a".repeat(60) + "b";

test("a pathological filter runs out of time in the worker; the next filter gets a fresh worker", async () => {
  const { subs, state, warnings } = await engine({
    "sub.000000000001": { ...good, filter: slow },
    "sub.000000000002": { ...good, id: "000000000002", filter: "/b$/" },
  });
  state.checks = [true, true];
  state.send = "ok";
  const started = Date.now();
  const got = await subs.deliver({}, slowText, "x");
  const took = Date.now() - started;
  expect({ got, attempts: state.attempts, warnings }).toEqual({ got: { matched: 2, sent: 1, dropped: 1 }, attempts: 1, warnings: ["filter_timeout"] });
  expect(subs.list(writer).map(r => [r.id, (r as Row).sent, (r as Row).dropped])).toEqual([["000000000001", 0, 1], ["000000000002", 1, 0]]);
  expect(took).toBeLessThan(MATCH_MS);
});

test("one delivery's matching stops at its budget however many filters are slow", async () => {
  const count = Math.ceil((2 * MATCH_MS) / PATTERN_MS);
  const stored: Record<string, unknown> = {};
  for (let i = 1; i <= count; i++) {
    const id = i.toString(16).padStart(12, "0");
    stored[`sub.${id}`] = { ...good, id, filter: `${slow}|z${i}` };
  }
  const { subs, warnings } = await engine(stored, { maxSubscriptions: count });
  const started = Date.now();
  await subs.deliver({}, slowText, "x");
  const took = Date.now() - started;
  expect({ warnings: warnings.length, every: new Set(warnings) }).toEqual({ warnings: count, every: new Set(["filter_timeout"]) });
  expect(took).toBeGreaterThanOrEqual(MATCH_MS - PATTERN_MS);
  expect(took).toBeLessThan(MATCH_MS + 5 * PATTERN_MS);
});

test("a closed worker answers every later test slow at once and starts no worker", async () => {
  const worker = new FilterWorker();
  worker.close();
  const spawned: unknown[] = [];
  const Real = globalThis.Worker;
  globalThis.Worker = class extends Real { constructor(...args: ConstructorParameters<typeof Worker>) { super(...args); spawned.push(this); } } as typeof Worker;
  try {
    const started = Date.now();
    expect(await worker.test(/a/, "a", Date.now() + MATCH_MS)).toBe("slow");
    expect({ spawned: spawned.length, quick: Date.now() - started < PATTERN_MS }).toEqual({ spawned: 0, quick: true });
  } finally {
    globalThis.Worker = Real;
    for (const w of spawned) (w as Worker).terminate();
  }
});

test("close during a worker's start answers at once, not at the batch's end", async () => {
  const worker = new FilterWorker();
  const verdict = worker.test(/a/, "a", Date.now() + MATCH_MS);
  // Before the new worker can have said it is ready.
  await Promise.resolve();
  const started = Date.now();
  worker.close();
  expect(await verdict).toBe("slow");
  expect(Date.now() - started).toBeLessThan(PATTERN_MS);
});

test("close terminates a test in flight; the worker answers nothing after", async () => {
  const worker = new FilterWorker();
  const verdict = worker.test(new RegExp(slow), slowText, Date.now() + MATCH_MS);
  await Bun.sleep(10);
  const started = Date.now();
  worker.close();
  expect(await verdict).toBe("slow");
  expect(Date.now() - started).toBeLessThan(PATTERN_MS);
  expect(await worker.test(/a/, "a", Date.now() + MATCH_MS)).toBe("slow");
});

test("a send never starts once close has returned, and a later delivery is refused", async () => {
  const { subs, port, state, warnings } = await engine({ "sub.000000000001": good });
  const ask = port.admits;
  // The engine closes while a copy waits on its admission answer.
  port.admits = async (who, target) => { subs.close(); return ask(who, target); };
  state.checks = [true, true];
  state.send = "ok";
  expect(await subs.deliver({}, "x", "x")).toEqual({ matched: 1, sent: 0, dropped: 1 });
  expect({ attempts: state.attempts, warnings }).toEqual({ attempts: 0, warnings: ["deadline"] });
  state.queries = [];
  expect(await subs.deliver({}, "x", "x").catch(e => e.code)).toBe("store_unknown");
  expect(state.queries).toEqual([]);
});

test("subscription name vectors match protocol", async () => {
  const { targetText } = await import("./subscriptions.ts");
  const vectors = await Bun.file(new URL("../../testdata/client-conformance/subscription-names.json", import.meta.url)).json() as { accept: { name: string; canonical: string }[]; reject: string[] };
  expect(vectors.accept.length).toBeGreaterThan(0); expect(vectors.reject.length).toBeGreaterThan(0);
  for (const row of vectors.accept) {
    expect({ name: row.name, canonical: targetText(row.name) }).toEqual({ name: row.name, canonical: row.canonical });
    const { port, state } = fake([]);
    const subs = new Subscriptions(port, row.name, { validateSelector() {}, selectorMatches() { return true; }, warning() {} });
    try {
      expect(subs.source).toBe(row.canonical);
      state.checks = [true, true];
      const caller = { from: row.name, roles: [] };
      const added = await subs.add(caller, row.name, {});
      expect({ target: added.target, created_by: added.created_by }).toEqual({ target: row.canonical, created_by: row.canonical });
      expect(subs.list(caller).map(r => r.id)).toEqual([added.id]);
      expect(await subs.delete(caller, added.id)).toBe(true);
    } finally { subs.close(); }
  }
  for (const name of vectors.reject) expect({ name, error: code(() => targetText(name)) }).toEqual({ name, error: "invalid_target" });
});

test("unsupported subscription ids refuse the whole reload without writes", async()=>{
  for(const key of ["sub.1","sub.00000000000A","sub.0000000000000"]){
    const {port,state,store}=fake([]);
    store.set(key,{...good});
    const subs=new Subscriptions(port,"#source@fixture.test",{
      validateSelector:()=>{},selectorMatches:()=>true,warning:()=>{}
    });
    await expect(subs.reload()).rejects.toThrow("invalid_id");
    expect(state.writes).toBe(0);
    expect(store.has(key)).toBe(true);
  }
});

// The chat agents' port (subscription-port.ts): which kinds of events a subscription carries.

/** The subscriptions of an agent that offers `selectors`, over rows that are stored already. */
function chat(selectors: SelectorCaps | undefined, stored: Row[] = []) {
  const f = fixture(Object.fromEntries(stored.map(r => [`json:sub.${r.id}`, r])));
  const subs = new ChatSubscriptions(f.port, { resolve: async c => c, warning: (w, id) => f.warnings.push(`${id}:${w}`), selectors });
  return { ...f, subs, add: (kinds?: string[], filter = "") => subs.add(caller, "C1", "#target", filter, undefined, undefined, undefined, kinds) };
}

test("a subscription takes the kinds it names, and messages alone when it names none", async () => {
  const { subs, sent } = chat({ kinds: KINDS }, [
    row("000000000001", { target: "#none" }),
    row("000000000002", { target: "#edits", selector: { channel: "C1", kinds: ["edits"] } }),
    row("000000000003", { target: "#both", selector: { channel: "C1", kinds: ["messages", "edits"] } }),
    row("000000000004", { target: "#all", selector: { channel: "C1", kinds: [...KINDS] } }),
  ]);
  const takers = async (kind?: Kind) => {
    sent.length = 0;
    await subs.deliver("C1", "U1", "x", "x", "chat", kind && { kind });
    return sent.map(s => s.target);
  };
  expect(await takers()).toEqual(["#none", "#both", "#all"]);
  expect(await takers("messages")).toEqual(["#none", "#both", "#all"]);
  expect(await takers("edits")).toEqual(["#edits", "#both", "#all"]);
  for (const kind of ["deletions", "reactions", "members"] as const) expect({ kind, takers: await takers(kind) }).toEqual({ kind, takers: ["#all"] });
  subs.close();
});

test("a copy's tag is the channel's id, unless the agent writes it in its own way", async () => {
  for (const [tag, written] of [[undefined, "C1"], [(id: string) => `#${id}`, "#C1"]] as const) {
    const f = fixture({ "json:sub.000000000001": row() }), subs = new ChatSubscriptions(f.port, { resolve: async c => c, warning: () => {}, tag });
    await subs.deliver("C1", "U1", "x", "x", "chat");
    expect(f.sent.map(s => [s.options.topic, s.options.tag])).toEqual([["chat", written]]);
    subs.close();
  }
});

test("one choice of kinds is stored in one form, and messages alone as no choice", async () => {
  const { subs, add, values } = chat({ kinds: KINDS });
  for (const [given, stored] of [
    [["edits", "messages", "edits"], ["messages", "edits"]],
    [[...KINDS].reverse(), [...KINDS]],
    [["members"], ["members"]],
    [["messages"], undefined],
    [["messages", "messages"], undefined],
    [undefined, undefined],
  ] as [string[] | undefined, string[] | undefined][]) {
    const { id } = await add(given);
    expect({ given, selector: values.get(`json:sub.${id}`).selector }).toStrictEqual({ given, selector: { channel: "C1", ...(stored && { kinds: stored }) } });
  }
  subs.close();
});

test("an unknown kind, one the agent does not offer and an empty list are refused, and nothing is stored", async () => {
  const { subs, add, writes } = chat({ kinds: ["messages", "edits"] });
  for (const kinds of [["edits", "renames"], ["edit"], ["members"], ["messages", "members"], [""], []])
    expect({ kinds, why: await add(kinds).then(() => "stored", e => e.message) }).toEqual({ kinds, why: "invalid kinds" });
  expect(writes()).toBe(0);
  subs.close();
});

test("stored kinds are damaged at an agent that offers none; the others go on, and nothing rewrites them", async () => {
  const plain = row("000000000001"), edits = row("000000000002", { selector: { channel: "C1", kinds: ["edits"] } });
  const without = chat(undefined, [plain, edits]);
  expect(await without.subs.list(caller)).toEqual([plain]);
  expect(await without.subs.list(owner)).toEqual([plain, { id: edits.id, reason: "invalid_state" }]);
  expect(await without.subs.deliver("C1", "U1", "x", "x", "chat")).toEqual({ matched: 1, sent: 1, dropped: 0 });
  without.subs.close();
  const again = chat({ kinds: KINDS }, [...without.values.values()]);
  expect(await again.subs.list(caller)).toEqual([{ ...plain, sent: 1 }, edits]);
  again.subs.close();
});

const noKinds = "kinds= is not supported by this agent";

test("an agent that offers no kinds refuses them by name, and the code says it all", async () => {
  const { subs, add, sent, writes } = chat(undefined);
  const why = (kinds?: string[], filter?: string) => add(kinds, filter).then(() => "stored", e => (e instanceof SubscriptionError ? e.code : `not a SubscriptionError: ${e}`));
  // A JSON call can have white space in front, and capitals are a slip.
  for (const filter of ["kinds=edits", "kinds=messages,edits /x/", "kinds=", " kinds=edits", "\n\tkinds=edits", "Kinds=edits", " KINDS=edits"]) expect({ filter, why: await why(undefined, filter) }).toEqual({ filter, why: noKinds });
  expect(await why(["edits"])).toBe(noKinds);
  expect(writes()).toBe(0);
  // Whoever looks for the words themselves still can.
  for (const filter of ["/kinds=/", "/Kinds=/i", "we use kinds="]) expect({ filter, why: await why(undefined, filter) }).toEqual({ filter, why: "stored" });
  await subs.deliver("C1", "U1", "we use kinds=edits", "x", "chat");
  expect(sent).toHaveLength(3);
  subs.close();
});

test("where an agent offers kinds, a filter that starts with kinds= is left for it to judge", async () => {
  const { subs, add, values } = chat({ kinds: KINDS });
  const stored = await add(undefined, "kinds=edits").then(({ id }) => values.get(`json:sub.${id}`), e => ({ refused: e.code }));
  expect(stored).toMatchObject({ selector: { channel: "C1" }, filter: "kinds=edits" });
  subs.close();
});

test("a filter kinds=… from before stays what it is, and its creator can delete it", async () => {
  const old = row("000000000001", { filter: "kinds=edits" });
  const { subs, values } = chat(undefined, [old]);
  expect(await subs.list(caller)).toEqual([old]);
  expect(await subs.deliver("C1", "U1", "kinds=edits", "x", "chat")).toEqual({ matched: 1, sent: 1, dropped: 0 });
  expect(await subs.delete(caller, old.id)).toBe(true);
  expect(values.size).toBe(0);
  subs.close();
});

test("the list names the kinds of a subscription that has some, and is the same as ever for the rest", () => {
  const rows = [
    row("000000000001"),
    row("000000000002", { selector: { channel: "C1", from_users: ["U1", "U2"] }, filter: "/error/i", sent: 3, dropped: 1 }),
    row("000000000003", { selector: { channel: "#dev", from_users: [], mentions: ["U9"], thread_reply: ["BBOT", "U8"] }, filter: "kinds=edits" }),
    row("000000000004", { selector: { channel: "-100123" }, filter: "(a+)+", reason: "invalid_filter" }),
    { id: "000000000005", reason: "invalid_state" as const },
    row("000000000006", { selector: { channel: "#team", kinds: ["messages", "edits"] }, filter: "/x/" }),
  ];
  expect(subscriptionList(rows).text).toBe(`000000000001 C1 #target filter="" by=author@fixture at=2026-10-30T00:00:00.000Z sent=0 dropped=0
000000000002 C1 #target from=U1,U2 filter="/error/i" by=author@fixture at=2026-10-30T00:00:00.000Z sent=3 dropped=1
000000000003 #dev #target mentions=U9 thread-reply=BBOT,U8 filter="kinds=edits" by=author@fixture at=2026-10-30T00:00:00.000Z sent=0 dropped=0
000000000004 -100123 #target filter="(a+)+" by=author@fixture at=2026-10-30T00:00:00.000Z sent=0 dropped=0 reason=invalid_filter
000000000005 reason=invalid_state
000000000006 #team #target kinds=messages,edits filter="/x/" by=author@fixture at=2026-10-30T00:00:00.000Z sent=0 dropped=0`);
  expect(subscriptionList([]).text).toBe("(no subscriptions)");
});
