import { expect, test } from "bun:test";
import { once } from "node:events";
import { mkdirSync, mkdtempSync, rmSync } from "node:fs";
import { createServer, type Socket } from "node:net";
import { join, resolve } from "node:path";
import { createInterface } from "node:readline";
import { AskAIBridge, Refusal, type Controls } from "./ask-ai-bridge.ts";
import type { NativeJob } from "./ask-ai-native-turns.ts";

const scratch = resolve(import.meta.dir, "../../tmp/ask-ai-bridge");
const first = "A".repeat(26), second = "B".repeat(26);

// The runner's side: a listening socket, its one connection and its rows.
async function runner() {
  mkdirSync(scratch, { recursive: true });
  const dir = mkdtempSync(join(scratch, "run-"));
  const path = join(dir, "bridge.sock");
  const listener = createServer().listen(path);
  await once(listener, "listening");
  const connected = once(listener, "connection").then(([s]) => s as Socket);
  const bridge = new AskAIBridge(path);
  const socket = await connected;
  const rows = createInterface({ input: socket })[Symbol.asyncIterator]();
  const next = async () => JSON.parse((await rows.next()).value!);
  const write = (packet: object) => socket.write(JSON.stringify(packet) + "\n");
  const close = () => { socket.destroy(); listener.close(); rmSync(dir, { recursive: true, force: true }); };
  return { bridge, next, write, close };
}

test("the bridge says ready with the runtime's session id and returns a turn's whole answer, with no packet before it", async () => {
  const r = await runner();
  let job: NativeJob | undefined;
  const controls: Controls = {
    id: "thread-1",
    async deliver(j) { job = j; },
    async compact() {},
    async stop() {},
  };
  const served = r.bridge.serve(async () => controls, "unused");
  try {
    expect(await r.next()).toEqual({ kind: "ready", id: "thread-1" });
    r.write({ kind: "prompt", id: first, text: "the question" });
    // A turn sends its whole answer only (RD220): the job offers the runtime no way to send partial text.
    await Bun.sleep(5);
    expect(Object.keys(job!).sort()).toEqual(["answer", "fail", "id"]);
    // One question at a time.
    r.write({ kind: "prompt", id: second, text: "another" });
    expect(await r.next()).toEqual({ kind: "failed", id: second, text: "The selected Ask AI session is still processing the previous question." });
    job!.answer("the answer");
    expect(await r.next()).toEqual({ kind: "answer", id: first, text: "the answer" });
    r.write({ kind: "compact", id: second });
    expect(await r.next()).toEqual({ kind: "compact-result", id: second });
  } finally { r.close(); await served; }
});

test("a runtime that cannot open says unavailable, with the sign-in mark for a missing login", async () => {
  for (const [err, want] of [
    [new Refusal("Sign in to Codex.", "Sign-in required"), { kind: "unavailable", text: "Sign in to Codex.", login: "Sign-in required" }],
    [new Error("internal detail"), { kind: "unavailable", text: "Codex could not open." }],
  ] as const) {
    const r = await runner();
    const served = r.bridge.serve(async () => { throw err; }, "Codex could not open.");
    try { expect(await r.next()).toEqual(want); }
    finally { await served; r.close(); }
  }
});

test("a stop ends only the question it names, and only once the runtime is idle", async () => {
  const r = await runner();
  let job: NativeJob | undefined, stops = 0;
  let idle = Promise.withResolvers<void>();
  const controls: Controls = {
    async deliver(j) { job = j; },
    async compact() {},
    stop() { stops++; return idle.promise; },
  };
  const served = r.bridge.serve(async () => controls, "unused");
  try {
    await r.next();
    r.write({ kind: "stop", id: first }); // nothing in flight
    r.write({ kind: "prompt", id: first, text: "one" });
    r.write({ kind: "stop", id: second }); // another question
    r.write({ kind: "stop", id: first });
    // The bridge still serves: a refused second question is the marker that the stop was read.
    r.write({ kind: "prompt", id: second, text: "early" });
    expect(await r.next()).toMatchObject({ kind: "failed", id: second });
    expect(stops).toBe(1);
    idle.resolve();
    expect(await r.next()).toEqual({ kind: "failed", id: first, text: "The question was stopped." });
    job!.answer("late");
    r.write({ kind: "prompt", id: second, text: "two" });
    await Bun.sleep(5);
    job!.answer("the answer to two");
    expect(await r.next()).toEqual({ kind: "answer", id: second, text: "the answer to two" });
  } finally { r.close(); await served; }
});

test("a stop that overtakes the delivery waits for it, so the turn cannot start after it", async () => {
  const r = await runner();
  const taken = Promise.withResolvers<void>(), order: string[] = [];
  const served = r.bridge.serve(async () => ({
    async deliver() { await taken.promise; order.push("delivered"); },
    async compact() {},
    async stop() { order.push("stopped"); },
  }), "unused");
  try {
    await r.next();
    r.write({ kind: "prompt", id: first, text: "one" });
    r.write({ kind: "stop", id: first });
    await Bun.sleep(10);
    expect(order).toEqual([]);
    taken.resolve();
    expect(await r.next()).toMatchObject({ kind: "failed", id: first });
    expect(order).toEqual(["delivered", "stopped"]);
  } finally { r.close(); await served; }
});

// The turn running by then is somebody else's: the person's own in the terminal, or the next question's.
for (const why of ["ended", "is told as not stopped"] as const) test(`a stop still waiting when its question ${why} interrupts nothing`, async () => {
  const r = await runner(), real = Date.now;
  const taken = Promise.withResolvers<void>();
  let job: NativeJob | undefined, stops = 0;
  const served = r.bridge.serve(async () => ({
    async deliver(j) { job = j; await taken.promise; },
    async compact() {},
    async stop() { stops++; },
  }), "unused");
  try {
    await r.next();
    r.write({ kind: "prompt", id: first, text: "one" });
    r.write({ kind: "stop", id: first });
    await Bun.sleep(10);
    if (why === "ended") job!.answer("the answer");
    else { const at = real(); Date.now = () => at + 3_000; }
    taken.resolve();
    await Bun.sleep(10);
    expect(stops).toBe(0);
    if (why !== "ended") job!.answer("the answer");
    expect(await r.next()).toEqual({ kind: "answer", id: first, text: "the answer" });
  } finally { Date.now = real; r.close(); await served; }
});

test("a stop the runtime refuses leaves the question in flight, and its answer still arrives", async () => {
  const r = await runner();
  let job: NativeJob | undefined;
  const controls: Controls = {
    async deliver(j) { job = j; },
    async compact() {},
    async stop() { throw new Error("did not stop"); },
  };
  const served = r.bridge.serve(async () => controls, "unused");
  try {
    await r.next();
    r.write({ kind: "prompt", id: first, text: "one" });
    r.write({ kind: "stop", id: first });
    await Bun.sleep(5);
    job!.answer("the answer");
    expect(await r.next()).toEqual({ kind: "answer", id: first, text: "the answer" });
  } finally { r.close(); await served; }
});

test("the bridge ends for good when its runner goes, so a new runner never meets an old launcher", async () => {
  const r = await runner();
  const served = r.bridge.serve(async () => ({ async deliver() {}, async compact() {}, async stop() {} }), "unused");
  await r.next();
  r.close();
  await served;
  expect(r.bridge.ready).toBe(false);
  expect(r.bridge.stop.signal.aborted).toBe(true);
});
