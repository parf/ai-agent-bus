import { expect, test } from "bun:test";
import type { Envelope } from "./bus.ts";
import { BusError } from "./bus.ts";
import { QUIET_ATTEMPTS, startPush } from "./push.ts";
import { KEEP_BYTES, KEEP_MESSAGES, keepPushed } from "./pushed.ts";

// A push loop that keeps asking with a credential the daemon refuses costs one
// refusal per backoff for as long as the session runs, and delivers nothing.
// Success here is the loop *ending*, so every wait is bounded: a loop that did
// not stop must fail an assertion rather than hang the run.
const settled = async (done: Promise<void>, ms: number) =>
  await Promise.race([done.then(() => "stopped"), Bun.sleep(ms).then(() => "still running")]);

const refusing = (name: string, status: number, count: { calls: number }, message = "refused") => ({
  name,
  consume: async () => { count.calls++; throw new BusError(status, message); },
}) as any;
const SUSPENDED = '{"error":"user access is suspended"}';

for (const status of [401, 403]) { // a 403 that is not a suspension stays permanent
  test(`a ${status} refusal stops push after one attempt`, async () => {
    const count = { calls: 0 };
    const said: string[] = [];
    const push = startPush(refusing("#gone@srv1", status, count), async () => {}, (s) => said.push(s));
    expect(await settled(push.done, 500)).toBe("stopped");
    expect(count.calls).toBe(1);
    expect(push.running()).toBe(false);
    expect(said.join("\n")).toContain(`#gone@srv1 cannot read its inbox (${status}`);
  });
}

test("a transient failure is still retried", async () => {
  const count = { calls: 0 };
  const push = startPush(refusing("#busy@srv1", 503, count), async () => {}, () => {});
  expect(await settled(push.done, 300)).toBe("still running");
  expect(push.running()).toBe(true);
  expect(count.calls).toBe(1); // in its backoff, not stopped
  push.stop();
  await push.done;
});

// Suspension is reversible, so push waits and asks again instead of going off
// for the session's life; a stop during that long wait ends it at once.
test("a 403 suspension is retried after the long wait, and push resumes", async () => {
  const count = { calls: 0 };
  const said: string[] = [];
  let suspended = true;
  const delivered: string[] = [];
  const bus = {
    name: "#paused@srv1",
    consume: async () => {
      count.calls++;
      if (suspended) { suspended = false; throw new BusError(403, SUSPENDED); }
      if (count.calls === 2) return { message_id: "m1", from: "#a@srv1" };
      await Bun.sleep(50);
      return null;
    },
  } as any;
  const push = startPush(bus, async (e) => { delivered.push(e.message_id); }, (s) => said.push(s), 100);
  expect(await settled(push.done, 60)).toBe("still running");
  expect(count.calls).toBe(1); // waiting, not stopped
  expect(said.join("\n")).toContain("#paused@srv1 is suspended");
  await Bun.sleep(150);
  expect(delivered).toEqual(["m1"]);
  expect(said.join("\n")).toContain("#paused@srv1 reads its inbox again");
  push.stop();
  expect(await settled(push.done, 200)).toBe("stopped");
});

test("a stop during the suspension wait ends push at once", async () => {
  const count = { calls: 0 };
  const push = startPush(refusing("#paused@srv1", 403, count, SUSPENDED), async () => {}, () => {}, 60_000);
  await Bun.sleep(20);
  expect(push.running()).toBe(true); // waiting on the suspension, not stopped by it
  push.stop();
  expect(await settled(push.done, 200)).toBe("stopped");
  expect(count.calls).toBe(1);
});

test("a stop during the transient backoff ends push at once", async () => {
  const count = { calls: 0 };
  const push = startPush(refusing("#busy@srv1", 503, count), async () => {}, () => {});
  await Bun.sleep(20);
  push.stop();
  expect(await settled(push.done, 200)).toBe("stopped");
});

test("an unrelated reader is still refused without a rename handoff", async () => {
  const count = { calls: 0 }, said: string[] = [];
  const push = startPush(refusing("#other@srv1", 409, count), async () => {}, s => said.push(s));
  expect(await settled(push.done, 200)).toBe("stopped");
  expect(count.calls).toBe(1);
  expect(said.join("\n")).toContain("#other@srv1 already has a reader");
});

test("a held rename reader is retried, then the message is delivered once", async () => {
  const said: string[] = [], delivered: string[] = [];
  let calls = 0;
  const bus = {
    name: "#renamed@srv1",
    consume: async () => {
      if (++calls < 3) throw new BusError(409, "old read still held");
      return { message_id: "after-rename", from: "#a@srv1" };
    },
  } as any;
  const push = startPush(bus, async e => { delivered.push(e.message_id); push.stop(); }, s => said.push(s), undefined, 1_000);
  expect(await settled(push.done, 2_000)).toBe("stopped");
  expect(calls).toBe(3);
  expect(delivered).toEqual(["after-rename"]);
  expect(said.join("\n")).toContain("waiting for the previous reader after rename");
  expect(said.join("\n")).toContain("#renamed@srv1 reads its renamed inbox");
});

test("a rename handoff with a permanent competing reader stops within its bound", async () => {
  const count = { calls: 0 }, said: string[] = [];
  const push = startPush(refusing("#occupied@srv1", 409, count), async () => {}, s => said.push(s), undefined, 120);
  expect(await settled(push.done, 1_000)).toBe("stopped");
  expect(count.calls).toBeGreaterThan(1);
  expect(push.running()).toBe(false);
  expect(said.join("\n")).toContain("#occupied@srv1 still has a reader after 120ms following rename; push inactive");
});

test("stopping a rename handoff cancels its retry backoff", async () => {
  const count = { calls: 0 };
  const push = startPush(refusing("#stopping@srv1", 409, count), async () => {}, () => {}, undefined, 10_000);
  await Bun.sleep(20);
  expect(push.running()).toBe(true);
  push.stop();
  expect(await settled(push.done, 200)).toBe("stopped");
});

// J14: a second session under a live name used to log the refusal to stderr
// only and carry on as if it were reading. The refusal must reach the caller.
test("a refused second reader reports why, once, through onRefused", async () => {
  const count = { calls: 0 }, why: string[] = [];
  const push = startPush(refusing("#shared@srv1", 409, count), async () => {}, () => {}, undefined, 0, process.env, w => why.push(w));
  expect(await settled(push.done, 200)).toBe("stopped");
  expect(why).toHaveLength(1);
  expect(why[0]).toContain("#shared@srv1 is already read by another session");
});

test("a rename handoff that times out is reported, after its grace", async () => {
  const count = { calls: 0 }, why: string[] = [];
  const push = startPush(refusing("#moved@srv1", 409, count), async () => {}, () => {}, undefined, 60, process.env, w => why.push(w));
  expect(await settled(push.done, 1000)).toBe("stopped");
  expect(count.calls).toBeGreaterThan(1); // it waited for the old reader first
  expect(why).toHaveLength(1);
});

test("onReading fires once, at the first successful consume", async () => {
  let reads = 0, calls = 0;
  const bus = { name: "#free@srv1", consume: async () => { calls++; await Bun.sleep(5); return null; } } as any;
  const push = startPush(bus, async () => {}, () => {}, undefined, 0, process.env, undefined, () => reads++);
  await Bun.sleep(60);
  push.stop();
  await push.done;
  expect(calls).toBeGreaterThan(1);
  expect(reads).toBe(1);
});

// J15: a daemon restart resets the socket for a moment. That is one quiet line,
// not an error in every window; an outage that outlasts the restart is one.
const FAST = { ...process.env, AGENT_BUS_PUSH_BACKOFF_MS: "1" };
test("a reset socket during a restart is one quiet reconnecting line, then reconnected", async () => {
  const said: string[] = [];
  let calls = 0;
  const bus = { name: "#restarted@srv1", consume: async () => {
    if (++calls <= 3) throw new Error("ECONNRESET: The socket connection was closed unexpectedly");
    await Bun.sleep(5); return null;
  } } as any;
  const push = startPush(bus, async () => {}, s => said.push(s), undefined, 0, FAST);
  await Bun.sleep(80);
  push.stop(); await push.done;
  expect(said.filter(s => s.includes("reconnecting"))).toHaveLength(1);
  expect(said.filter(s => s.includes("reconnected"))).toHaveLength(1);
  expect(said.some(s => s.includes("consume failed"))).toBe(false);
});

test("an outage that outlasts the restart is an error, once", async () => {
  const said: string[] = [];
  const bus = { name: "#down@srv1", consume: async () => { throw new Error("ECONNREFUSED"); } } as any;
  const push = startPush(bus, async () => {}, s => said.push(s), undefined, 0, FAST);
  await Bun.sleep(150);
  push.stop(); await push.done;
  expect(said.filter(s => s.includes("consume failed"))).toHaveLength(1);
  expect(said.filter(s => s.includes("reconnecting"))).toHaveLength(1);
  expect(QUIET_ATTEMPTS).toBeGreaterThan(1);
});

test("a refusal the daemon answered is still said every time", async () => {
  const said: string[] = [];
  const count = { calls: 0 };
  const push = startPush(refusing("#busy@srv1", 503, count), async () => {}, s => said.push(s), undefined, 0, FAST);
  await Bun.sleep(60);
  push.stop(); await push.done;
  expect(said.filter(s => s.includes("503")).length).toBeGreaterThan(2);
});

// The pushed messages the Claude face keeps (pushed.ts).
const pushedMessage = (id: string, body = "b"): Envelope =>
  ({ message_id: id, from: "#peer@test", to: "#face@test", body, at: "2026-12-22T00:00:00Z" }) as Envelope;
// Bounded, so a list that never empties fails its check rather than running on.
const keptIds = (kept: ReturnType<typeof keepPushed>): string[] => {
  const out: string[] = [];
  for (let k = kept.take(); k && out.length < 100; k = kept.take()) out.push(k.message.message_id);
  return out;
};

test("the bounds are 20 messages and 256 KB", () => {
  expect([KEEP_MESSAGES, KEEP_BYTES]).toEqual([20, 262144]);
});

test("a kept message is given back once, oldest first, with its push time and what is left", () => {
  const kept = keepPushed();
  kept.add(pushedMessage("m1"), 1000);
  kept.add(pushedMessage("m2"), 2000);
  expect(kept.take()).toEqual({ message: pushedMessage("m1"), at: 1000, left: 1 });
  expect(kept.take()).toEqual({ message: pushedMessage("m2"), at: 2000, left: 0 });
  expect(kept.take()).toBeUndefined();
  expect([kept.count(), kept.bytes()]).toEqual([0, 0]);
});

test("the oldest make room for the newest", () => {
  const kept = keepPushed();
  for (let i = 1; i <= KEEP_MESSAGES + 3; i++) kept.add(pushedMessage(`m${i}`));
  expect(kept.count()).toBe(KEEP_MESSAGES);
  const left = keptIds(kept);
  expect(left).toHaveLength(KEEP_MESSAGES);
  expect([left[0], left.at(-1)]).toEqual(["m4", `m${KEEP_MESSAGES + 3}`]);
});

test("the bytes kept never pass the bound", () => {
  const kept = keepPushed(20, 1000);
  const size = Buffer.byteLength(JSON.stringify(pushedMessage("m1", "x".repeat(300))));
  for (let i = 1; i <= 5; i++) {
    kept.add(pushedMessage(`m${i}`, "x".repeat(300)));
    expect(kept.bytes()).toBeLessThanOrEqual(1000);
  }
  expect(Math.floor(1000 / size)).toBe(2);
  expect(kept.bytes()).toBe(2 * size);
  expect(keptIds(kept)).toEqual(["m4", "m5"]);
});

test("a message larger than the whole bound is not kept and pushes nothing out", () => {
  const kept = keepPushed(20, 1000);
  kept.add(pushedMessage("small"));
  kept.add(pushedMessage("large", "x".repeat(2000)));
  expect(keptIds(kept)).toEqual(["small"]);
});

test("the same id is kept once", () => {
  const kept = keepPushed();
  kept.add(pushedMessage("m1"), 1000);
  kept.add(pushedMessage("m1"), 2000);
  expect(kept.count()).toBe(1);
  expect(kept.take()?.at).toBe(2000);
});

test("an answer to a kept message empties the list, and nothing is kept after it", () => {
  const kept = keepPushed();
  kept.add(pushedMessage("m1"));
  kept.add(pushedMessage("m2"));
  kept.answered("m2");
  expect([kept.count(), kept.bytes()]).toEqual([0, 0]);
  kept.add(pushedMessage("m3"));
  expect(kept.take()).toBeUndefined();
});

test("an answer to a message already given back changes nothing", () => {
  const kept = keepPushed();
  kept.add(pushedMessage("m1"));
  kept.add(pushedMessage("m2"));
  expect(kept.take()?.message.message_id).toBe("m1");
  kept.answered("m1");
  kept.add(pushedMessage("m3"));
  expect(keptIds(kept)).toEqual(["m2", "m3"]);
});

test("an answer to an id that was never kept changes nothing", () => {
  const kept = keepPushed();
  kept.add(pushedMessage("m1"));
  kept.answered("other");
  expect(keptIds(kept)).toEqual(["m1"]);
});
