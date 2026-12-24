import { shareFixtureInbox } from "./smoke-access.ts";
// B.3 acceptance for the Claude push mode: the session stops polling and a
// message reaches it as notifications/claude/channel, with enough metadata to
// answer it. The peer here is the Bus class itself — no second process needed.
//
// The Codex mode has its own, smoke-codex.ts, against its own App Server.

import { ownBus } from "../launchers/bus-guard.ts";
import { Bus } from "./bus.ts";
import { version } from "./version.ts";
import { Pending, drain, lines } from "./rpc.ts";

delete process.env.AGENT_BUS_SESSION_FILE; // a session that starts this by hand is not the face under test
const me = process.env.PUSH_NAME!;         // the pushed session
const peer = new Bus();                    // AGENT_BUS_NAME is the peer here
const peerName = peer.name;

// The pushed session is a second principal, so it needs a second token; the
// owner is who may hand one out. See docs/02-access.md#getting-a-token.
const owner = new Bus({
  ...process.env,
  AGENT_BUS_NAME: process.env.AGENT_BUS_OWNER,
  AGENT_BUS_TOKEN: process.env.AGENT_BUS_OWNER_TOKEN,
});
const myToken = await owner.token(me);
// The first-read wait has its own test (face.test.ts); here it would only slow each face.
const asMe = ownBus({ ...process.env, AGENT_BUS_NAME: me, AGENT_BUS_TOKEN: myToken, AGENT_BUS_PUSH: "claude", AGENT_BUS_PUSH_FIRST_READ_MS: "0" });

const proc = Bun.spawn(["bun", "run", "server.ts"], {
  stdin: "pipe", stdout: "pipe", stderr: "pipe",
  env: asMe,
  cwd: import.meta.dir,
});

// Drained from the start: reading it only in the failure path turns a hang
// into a permanent hang.
let stderr = "";
const draining = drain(proc.stderr, (s) => { stderr += s; }).catch(() => "");

const pending = new Pending();
const channelled: any[] = [];
let onChannel: (() => void) | undefined;

async function send(msg: unknown) {
  proc.stdin.write(JSON.stringify(msg) + "\n");
  await proc.stdin.flush();
}
function request(method: string, params?: unknown): Promise<any> {
  return pending.request(
    (id) => send({ jsonrpc: "2.0", id, method, ...(params ? { params } : {}) }),
    20_000,
    () => new Error(`timeout on ${method}`),
  );
}
(async () => {
  for await (const line of lines(proc.stdout)) {
    const msg = JSON.parse(line);
    if (msg.method === "notifications/claude/channel") {
      channelled.push(msg.params);
      onChannel?.();
    } else if (msg.id !== undefined) {
      pending.settle(msg.id, null, msg);
    }
  }
  pending.failAll("server exited");
})().catch(() => {});

// Waits for the nth notification (1-based), so a check can assert how many
// arrived — a delivery accidentally run twice was invisible without this.
function waitForChannel(n: number, ms: number): Promise<any | undefined> {
  if (channelled.length >= n) return Promise.resolve(channelled[n - 1]);
  return new Promise((resolve) => {
    const t = setTimeout(() => { onChannel = undefined; resolve(undefined); }, ms);
    onChannel = () => {
      if (channelled.length < n) return;
      clearTimeout(t);
      onChannel = undefined;
      resolve(channelled[n - 1]);
    };
  });
}

let pass = 0, fail = 0;
const check = (label: string, cond: boolean, detail = "") => {
  if (cond) { console.log(`  ok   ${label}`); pass++; }
  else { console.log(`  FAIL ${label} ${detail}`); fail++; }
};
const call = async (name: string, args: Record<string, unknown> = {}) => {
  const r = await request("tools/call", { name, arguments: args });
  return { text: r.result?.content?.[0]?.text ?? "", isError: !!r.result?.isError };
};

try {
  const init = await request("initialize", {
    protocolVersion: "2025-06-18", capabilities: {},
    clientInfo: { name: "agent-bus-push-smoke", version },
  });
  check("initialize", init.result?.serverInfo?.name === "agent-bus");
  await send({ jsonrpc: "2.0", method: "notifications/initialized" });

  const refused = await call("ab_consume", { wait: "1s" });
  check("an unfiltered ab_consume steps aside for push", refused.isError && refused.text.includes("push is on"), refused.text);

  await peer.register({ name: peerName, kind: "agent", allow: ["*"] });
  await shareFixtureInbox(await owner.as(me));
  const otherAgent = "#push-shared@srv1";
  await peer.register({ name: otherAgent, kind: "agent", allow: [me, peerName] });
  const otherRefusal = await call("ab_consume", { inbox: otherAgent, wait: "0s" });
  check("Allow alone cannot read an Agent inbox",
    otherRefusal.isError && otherRefusal.text.includes("only the Agent, its Owner or its Maintainers may consume its inbox"),
    otherRefusal.text);
  await peer.send({ to: otherAgent, body: "read as the other agent" });
  const actingAsAgent = await owner.as(otherAgent);
  const otherMessage = await actingAsAgent.consume({ wait: "5s" });
  check("the other agent reads its own inbox", otherMessage?.body === "read as the other agent", String(otherMessage?.body));
  const otherInbox = "push-shared@srv1";
  await peer.register({ name: otherInbox, kind: "queue", allow: [me, peerName] });
  await peer.send({ to: otherInbox, body: "read beside own push" });
  const besidePush = await call("ab_consume", { inbox: otherInbox, wait: "5s" });
  check("an explicit Queue inbox can be read while push holds my own", !besidePush.isError && besidePush.text.includes("read beside own push"), besidePush.text);
  const ownBesidePush = await call("ab_consume", { inbox: me, wait: "1s" });
  check("an explicit own inbox reaches the core reader gate", ownBesidePush.isError && ownBesidePush.text.includes("bus said 409") && ownBesidePush.text.includes("already has a reader"), ownBesidePush.text);
  const sent = await peer.send({ to: me, body: "pushed hello", topic: "p1", tag: "q1" });

  const note = await waitForChannel(1, 10_000);
  check("the message arrived as notifications/claude/channel", !!note, "no notification in 10s");
  check("content carries the body and the sender", !!note?.content?.includes("pushed hello") && !!note?.content?.includes(peerName), String(note?.content).slice(0, 120));
  check("meta carries the id, topic and tag", note?.meta?.message_id === sent.message_id && note?.meta?.topic === "p1" && note?.meta?.tag === "q1", JSON.stringify(note?.meta));

  // A pushed message is one the session consumed, so it is replyable by id.
  const replied = await call("ab_reply", { message_id: sent.message_id, text: "pong from push" });
  check("ab_reply answers a pushed message", !replied.isError && replied.text.includes(peerName), replied.text);

  const back = await peer.consume({ wait: "5s" });
  check("the reply reaches the peer with the original topic and tag", back?.body === "pong from push" && back?.topic === "p1" && back?.tag === "q1", JSON.stringify(back));

  // Two distinct messages, in order, once each.
  const second = await peer.send({ to: me, body: "second message", topic: "p2", tag: "q2" });
  const note2 = await waitForChannel(2, 10_000);
  check("a second message arrives as its own notification", note2?.meta?.message_id === second.message_id, JSON.stringify(note2?.meta));
  await Bun.sleep(1500); // long enough for a duplicate to show up
  check(
    "each message is pushed exactly once, in order",
    channelled.length === 2 &&
      channelled[0].meta.message_id === sent.message_id &&
      channelled[1].meta.message_id === second.message_id,
    `${channelled.length} notifications: ${channelled.map((c) => c.meta.message_id).join(", ")}`,
  );
  // A receipt carries no body, so a push that hands over the body alone hands
  // over nothing: the session is shown an empty message and cannot tell an
  // "ack" that promises an answer from a "done" that says none is coming
  // (docs/04-messaging.md#receipts).
  {
    const chore = await peer.send({ to: me, body: "work to report on", topic: "p3", tag: "q3" });
    await waitForChannel(3, 10_000);
    await peer.send({ to: me, body: "", topic: "p3", tag: "q3", receipt: "ack", re: chore.message_id });
    const ack = await waitForChannel(4, 10_000);
    check("a pushed ack says it is an ack", !!ack?.content?.includes("receipt: ack"), `content: ${JSON.stringify(ack?.content)}`);
    check("a pushed ack names what it is about", !!ack?.content?.includes(chore.message_id), `content: ${JSON.stringify(ack?.content)}`);
    await peer.send({ to: me, body: "", topic: "p3", tag: "q3", receipt: "done", re: chore.message_id });
    const done = await waitForChannel(5, 10_000);
    check("a pushed done says no answer is coming", !!done?.content?.includes("receipt: done"), `content: ${JSON.stringify(done?.content)}`);
  }

  // ab_call under push: the answer comes back in the tool call, after an
  // ack, and push never shows it. The peer sends the ack and the answer back
  // to back, so the answer lands in the gap before the call's next filtered
  // read, where only the daemon's reply hold keeps it from push.
  {
    const before = channelled.length;
    const answering = (async () => {
      const q = await peer.consume({ topic: "push-call", wait: "15s" });
      if (!q) return "no request";
      await peer.send({ to: q.from, body: "", topic: q.topic, tag: q.tag, receipt: "ack", re: q.message_id });
      await peer.send({ to: q.from, body: "answer via ab_call", topic: q.topic, tag: q.tag });
      return q.tag ?? "";
    })();
    const called = await call("ab_call", { to: peerName, text: "question via ab_call", topic: "push-call", wait: "15s" });
    const tag = await answering;
    await Bun.sleep(1500); // long enough for a stray push to show up
    const pushed = channelled.slice(before).map((c) => String(c.content));
    check("ab_call under push returns the answer after an ack", !called.isError && called.text.includes("answer via ab_call") && tag.startsWith("call-"), `${called.text} / ${tag}`);
    check("push shows neither the ack nor the answer of an ab_call", pushed.length === 0, pushed.join(" | ").slice(0, 200));
  }

  // A push adapter that has given up must stop speaking for the inbox. A
  // second face on the same name loses the unfiltered read to the first
  // (409), so its push loop stops — and after that "messages arrive on
  // their own" is a lie that leaves the inbox unread until a restart.
  {
    const other = Bun.spawn(["bun", "run", "server.ts"], {
      stdin: "pipe", stdout: "pipe", stderr: "pipe",
      env: asMe,
      cwd: import.meta.dir,
    });
    const otherPending = new Pending();
    const otherErr: string[] = [];
    drain(other.stderr, (s) => otherErr.push(s)).catch(() => {});
    (async () => {
      for await (const line of lines(other.stdout)) {
        const msg = JSON.parse(line);
        if (msg.id !== undefined) otherPending.settle(msg.id, null, msg);
      }
      otherPending.failAll("second server exited");
    })().catch(() => {});
    const ask = (method: string, params?: unknown) =>
      otherPending.request(
        async (id) => {
          other.stdin.write(JSON.stringify({ jsonrpc: "2.0", id, method, ...(params ? { params } : {}) }) + "\n");
          await other.stdin.flush();
        },
        20_000,
        () => new Error(`timeout on ${method}`),
      );
    await ask("initialize", { protocolVersion: "2024-11-05", capabilities: {}, clientInfo: { name: "smoke", version } });
    other.stdin.write(JSON.stringify({ jsonrpc: "2.0", method: "notifications/initialized" }) + "\n");
    await other.stdin.flush();
    // Give its push loop time to lose the read and stop.
    await Bun.sleep(2000);
    const res = await ask("tools/call", { name: "ab_consume", arguments: { wait: "1s" } });
    const said = res?.result?.content?.[0]?.text ?? JSON.stringify(res);
    check(
      "a face whose push has stopped no longer claims messages arrive on their own",
      !said.includes("messages arrive on their own"),
      `${said.slice(0, 160)}${otherErr.join("").includes("push") ? "" : " (no push line on stderr)"}`,
    );
    other.kill();
    await Promise.race([other.exited, Bun.sleep(2000)]);
  }
} catch (e) {
  check("no exception", false, String(e));
} finally {
  proc.kill();
  await Promise.race([proc.exited, Bun.sleep(3000)]);
  await Promise.race([draining, Bun.sleep(1000)]);
  if (fail > 0 && stderr.trim()) console.log("stderr:", stderr.slice(0, 800));
}
console.log(`\npush: passed ${pass}, failed ${fail}`);
process.exit(fail === 0 ? 0 : 1);
