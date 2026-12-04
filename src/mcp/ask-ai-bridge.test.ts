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
