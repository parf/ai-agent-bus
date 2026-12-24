import { shareFixtureInbox } from "./smoke-access.ts";
// B.1/B.2 acceptance: drive the MCP server over stdio exactly as a client
// does — initialize, tools/list, tools/call — and check the tools work
// against a real daemon. Run by src/smoke.sh, which starts that daemon.
//
// The peer on the other side is the Bus class in this process, not a
// backgrounded shell: no start-order race, and the reply can be checked field
// by field. Asserting only that ab_reply *said* it replied passed happily
// with the routing mutated to nonsense.

import { ownBus } from "../launchers/bus-guard.ts";
import { Bus } from "./bus.ts";
import { version } from "./version.ts";

import { Pending, drain, lines } from "./rpc.ts";
delete process.env.AGENT_BUS_SESSION_FILE; // a session that starts this by hand is not the face under test
const proc = Bun.spawn(["bun", "run", "server.ts"], {
  stdin: "pipe", stdout: "pipe", stderr: "pipe",
  env: ownBus({ ...process.env }),
  cwd: import.meta.dir,
});

// stderr is drained from the start: a harness that only reads it in the
// failure path waits forever on a server that has not exited.
let stderr = "";
const draining = drain(proc.stderr, (s) => { stderr += s; }).catch(() => "");

const pending = new Pending();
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
const reading = (async () => {
  for await (const line of lines(proc.stdout)) {
    const msg = JSON.parse(line);
    if (msg.id !== undefined) pending.settle(msg.id, null, msg);
  }
  // The server is gone; nothing in flight will be answered.
  pending.failAll("server exited");
})().catch(() => {});

let pass = 0, fail = 0;
const check = (label: string, cond: boolean, detail = "") => {
  if (cond) { console.log(`  ok   ${label}`); pass++; }
  else { console.log(`  FAIL ${label} ${detail}`); fail++; }
};
const call = async (name: string, args: Record<string, unknown> = {}) => {
  const r = await request("tools/call", { name, arguments: args });
  // A JSON-RPC error is not an empty successful result; saying so hid a
  // failing tool behind "".
  if (r.error) return { text: `jsonrpc error ${r.error.code}: ${r.error.message}`, isError: true };
  const body = r.result?.content?.[0]?.text;
  if (typeof body !== "string") return { text: `malformed result: ${JSON.stringify(r.result)}`, isError: true };
  return { text: body, isError: !!r.result?.isError };
};

try {
  const init = await request("initialize", {
    protocolVersion: "2025-06-18",
    capabilities: {},
    clientInfo: { name: "agent-bus-smoke", version },
  });
  check("initialize", init.result?.serverInfo?.name === "agent-bus", JSON.stringify(init).slice(0, 120));
  check("MCP advertises the shared version", init.result?.serverInfo?.version === version, JSON.stringify(init.result?.serverInfo));
  const general = Bun.YAML.parse(await Bun.file(new URL("instructions.yaml", import.meta.url)).text()) as { instructions: string };
  check("initialize sends the YAML instructions", init.result?.instructions === general.instructions.replaceAll("{{name}}", process.env.AGENT_BUS_NAME!));
  // The session is told to ask an agent it does not know, and to answer an
  // ask itself (docs/constitution.md#agent-self-description).
  check("the instructions say to ask an unknown agent what it can do", String(init.result?.instructions).includes("Before calling an agent you do not know, ask it what it can do: ab_call with ask help"));
  check("and to answer an ask", String(init.result?.instructions).includes("A message that asks you (ask help) wants to know what you can do for its sender: answer it."));
  await send({ jsonrpc: "2.0", method: "notifications/initialized" });

  const list = await request("tools/list");
  const names = (list.result?.tools ?? []).map((t: any) => t.name).sort();
  const expected = ["ab_bigfile_get", "ab_bigfile_ls", "ab_bigfile_put", "ab_bigfile_rm", "ab_call", "ab_consume", "ab_kv_delete", "ab_kv_get", "ab_kv_inc", "ab_kv_json", "ab_kv_set", "ab_lock", "ab_lock_extend", "ab_lock_holders", "ab_lock_release", "ab_ls", "ab_receipt", "ab_rename", "ab_reply", "ab_reset", "ab_schedule_add", "ab_schedule_delete", "ab_schedule_disable", "ab_schedule_edit", "ab_schedule_enable", "ab_schedule_get", "ab_schedule_list", "ab_schedule_run", "ab_send", "ab_tab_title"];
  check("exactly the ab_ tools", JSON.stringify(names) === JSON.stringify(expected), names.join(","));
  const descriptions = Bun.YAML.parse(await Bun.file(new URL("tools.yaml", import.meta.url)).text()) as Record<string, string>;
  check("tools/list sends the YAML descriptions", JSON.stringify(Object.keys(descriptions).sort()) === JSON.stringify(names) &&
    list.result.tools.every((tool: any) => typeof descriptions[tool.name] === "string" && descriptions[tool.name].trim().length > 0 && tool.description === descriptions[tool.name]));
  const consumeTool = (list.result?.tools ?? []).find((t: any) => t.name === "ab_consume");
  check("ab_consume advertises a non-empty explicit inbox", consumeTool?.inputSchema?.properties?.inbox?.minLength === 1, JSON.stringify(consumeTool));
  const emptyInbox = await call("ab_consume", { inbox: "" });
  check("ab_consume refuses an empty explicit inbox", emptyInbox.isError && emptyInbox.text.includes("non-empty"), emptyInbox.text);

  const me = process.env.AGENT_BUS_NAME!;
  const ls = await call("ab_ls", { all: true });
  check("registered itself on start", ls.text.includes(me), ls.text);
  check("catalogue renders the reader count", ls.text.includes("readers: 0 outstanding"), ls.text);
  // With no argument, ab_ls lists the agents being read now; this face is
  // not reading, so it is left out until a kind is asked for.
  const live = await call("ab_ls");
  check("ab_ls with no argument leaves out an agent nobody reads", !live.isError && !live.text.includes(me), live.text);
  const agents = await call("ab_ls", { kind: "agent" });
  check("and kind lists every agent of that kind", agents.text.includes(me), agents.text);

  const peerName = process.env.SMOKE_PEER!;
  // The harness mints the credentials it needs as the daemon's owner: a name
  // is bound to its token now, so a second principal is a second token.
  const owner = new Bus({
    ...process.env,
    AGENT_BUS_NAME: process.env.AGENT_BUS_OWNER,
    AGENT_BUS_TOKEN: process.env.AGENT_BUS_OWNER_TOKEN,
  });
  const peer = await owner.as(peerName);
  await peer.register({ name: peerName, kind: "agent", allow: ["*"] });
  await shareFixtureInbox(await owner.as(me));

  // The session's own record: an Agent uses its own record's locks
  // (docs/01-identity-and-authority.md#shared-locks).
  const lockArgs = { record: me, name: "deploy" };
  const taken = await call("ab_lock", { ...lockArgs, ttl: "30s", try: true });
  check("ab_lock takes the MCP fixture lock", !taken.isError && JSON.parse(taken.text).holder === me, taken.text);
  const extended = await call("ab_lock_extend", { ...lockArgs, ttl: "1m" });
  check("ab_lock_extend extends the held lock", !extended.isError && JSON.parse(extended.text).holder === me, extended.text);
  const holders = await call("ab_lock_holders", { record: lockArgs.record });
  check("ab_lock_holders lists the held lock", !holders.isError && JSON.parse(holders.text).locks.deploy?.holder === me, holders.text);
  const released = await call("ab_lock_release", lockArgs);
  const afterRelease = await call("ab_lock_holders", { record: lockArgs.record });
  check("ab_lock_release removes the hold", !released.isError && !afterRelease.isError && !JSON.parse(afterRelease.text).locks.deploy, released.text);

  // The session's own record holds a store too (Plans/R1.0-Release/done/kv.md#per-record-storage).
  const set = await call("ab_kv_set", { record: me, name: "stage", value: "built" });
  const read = await call("ab_kv_get", { record: me, name: "stage" });
  check("ab_kv_set writes what ab_kv_get reads", !set.isError && !read.isError && JSON.parse(read.text).value === "built", read.text);
  const added = await call("ab_kv_set", { record: me, name: "stage", value: "again", how: "add" });
  check("an add over a present name is refused", added.isError && (await call("ab_kv_get", { record: me, name: "stage" })).text.includes('"built"'), added.text);
  await call("ab_kv_inc", { record: me, name: "runs" });
  const inc = await call("ab_kv_inc", { record: me, name: "runs", n: 4 });
  check("ab_kv_inc counts from zero and adds", !inc.isError && JSON.parse(inc.text).value === 5, inc.text);
  const pushed = await call("ab_kv_json", { record: me, name: "work", ops: [{ op: "push", key: "jobs", value: "a" }, { op: "push", key: "jobs", value: "b" }] });
  const shifted = await call("ab_kv_json", { record: me, name: "work", ops: [{ op: "shift", key: "jobs" }] });
  check("ab_kv_json shift answers the first element pushed", !pushed.isError && !shifted.isError && JSON.parse(shifted.text).results[0].value === "a", shifted.text);
  const deleted = await call("ab_kv_delete", { record: me, name: "stage" });
  const gone = await call("ab_kv_get", { record: me, name: "stage" });
  check("ab_kv_delete removes the value", !deleted.isError && JSON.parse(deleted.text).deleted === true && gone.isError, gone.text);

  // And its schedules (docs/09-daemon-api.md#schedules): one far enough off never fires here.
  const sched = await call("ab_schedule_add", { record: me, in: "1h", target: peerName, body: "mcp-schedule-fixture" });
  const sid = sched.isError ? "" : JSON.parse(sched.text).schedule.id;
  const listed = await call("ab_schedule_list", { record: me });
  check("ab_schedule_add keeps what ab_schedule_list lists", !sched.isError && !listed.isError && JSON.parse(listed.text).schedules.some((x: any) => x.id === sid && x.kind === "once"), listed.text);
  const off = await call("ab_schedule_disable", { id: sid });
  check("ab_schedule_disable leaves it kept and not enabled", !off.isError && JSON.parse(off.text).schedule.enabled === false, off.text);
  const dropped = await call("ab_schedule_delete", { id: sid });
  const schedGone = await call("ab_schedule_get", { id: sid });
  check("ab_schedule_delete removes it, and a get then says not found", !dropped.isError && schedGone.isError && schedGone.text.includes("404"), schedGone.text);

  // The catalog is per caller, because the daemon is what filters and the
  // face only asks. Two principals, one registry, different answers — and
  // each one matching what that principal may actually call.
  // See docs/05-discovery.md#audience.
  const hidden = "#peers-only@srv1";
  await peer.register({ name: hidden, kind: "agent", descr: "for the peer alone", allow: [peerName] });
  const mine = await call("ab_ls", { all: true });
  check("the catalog leaves out what its caller may not use", !mine.text.includes(hidden), mine.text);
  const theirs = await peer.ls();
  check("while the principal it is for sees it", theirs.some((r) => r.name === hidden), JSON.stringify(theirs.map((r) => r.name)));
  const refused = await call("ab_send", { to: hidden, text: "not for me" });
  check("and the catalog matches what a send would do", refused.isError, refused.text);

  const sent = await call("ab_send", { to: peerName, text: "ping from mcp", topic: "t1", tag: "g1" });
  check("ab_send", !sent.isError && sent.text.includes(peerName), sent.text);

  const atPeer = await peer.consume({ wait: "5s" });
  check(
    "the peer gets the body and routing it was sent",
    atPeer?.body === "ping from mcp" && atPeer?.from === me && atPeer?.topic === "t1" && atPeer?.tag === "g1",
    JSON.stringify(atPeer),
  );

  await peer.send({ to: me, body: "pong from the peer", topic: "t1", tag: "g1" });
  const got = await call("ab_consume", { wait: "5s" });
  check("ab_consume reads its own inbox", got.text.includes("from " + peerName), got.text.slice(0, 120));

  const id = got.text.match(/id ([0-9a-f]+)/)?.[1] ?? "";
  const replied = await call("ab_reply", { message_id: id, text: "answer from mcp" });
  check("ab_reply answers by id", !replied.isError && replied.text.includes(peerName), replied.text);

  // The claim above is only worth what the peer actually receives.
  const back = await peer.consume({ wait: "5s" });
  check(
    "the reply reaches the peer with the original sender, topic and tag",
    back?.body === "answer from mcp" && back?.from === me && back?.topic === "t1" && back?.tag === "g1",
    JSON.stringify(back),
  );

  // The face's own refusal, before any call: the daemon would refuse an
  // empty body too, so an error alone does not show the face checked it.
  const missing = await call("ab_send", { to: peerName });
  check("ab_send without a body is refused, not sent empty",
    missing.isError && missing.text.includes("text is required"), missing.text);
  check("and nothing reached the peer", (await peer.consume({ wait: "0s" })) === null, "");

  // An ask is the envelope's field, with no body; text beside it is refused
  // by the face before anything is sent.
  const asked = await call("ab_send", { to: peerName, ask: "help" });
  const atAsk = await peer.consume({ wait: "5s" });
  check("ab_send with ask sends the field and no body", !asked.isError && atAsk?.ask === "help" && atAsk?.body === "", JSON.stringify(atAsk));
  for (const ask of ["help-config", "help-secret", "help-json"]) {
    const sent = await call("ab_send", { to: peerName, ask });
    const delivered = await peer.consume({ wait: "5s" });
    check(`ab_send carries ${ask} without body`, !sent.isError && delivered?.ask === ask && delivered?.body === "", JSON.stringify(delivered));
  }
  const askText = await call("ab_send", { to: peerName, ask: "help", text: "--help" });
  check("an ask with text is refused before it is sent", askText.isError && askText.text.includes("an ask carries no text"), askText.text);
  check("and no ask with text reached the peer", (await peer.consume({ wait: "0s" })) === null, "");

  const bogus = await call("ab_reply", { message_id: "deadbeef", text: "x" });
  check("ab_reply refuses an id it did not consume", bogus.isError, bogus.text);

  for (const kind of ["ack", "done"]) {
    const receiptArgs = { message_id: "cafebabecafebabe", kind, to: peerName, topic: "t-sidecar", tag: kind };
    const sent = await call("ab_receipt", receiptArgs);
    const delivered = await peer.consume({ topic: receiptArgs.topic, tag: kind, wait: "1s" });
    check(`ab_receipt routes a pushed ${kind} without local consume context`, !sent.isError &&
      delivered?.receipt === kind && delivered?.re === receiptArgs.message_id && delivered?.from === me, sent.text);
  }

  // A face that can only answer cannot say "finished, nothing to send back".
  // Checking what the tool *said* is not enough: the peer is what proves the
  // receipt was routed and carried the right kind.
  await peer.send({ to: me, body: "work with no answer", topic: "t-done", tag: "g3" });
  const chore = await call("ab_consume", { topic: "t-done", tag: "g3", wait: "5s" });
  const choreId = chore.text.match(/id ([0-9a-f]+)/)?.[1] ?? "";
  const said = await call("ab_receipt", { message_id: choreId, kind: "done" });
  check("ab_receipt reports the done it sent", !said.isError && said.text.includes("done"), said.text);
  const receipt = await peer.consume({ topic: "t-done", tag: "g3", wait: "5s" });
  check(
    "the peer gets a done, not an answer",
    receipt?.receipt === "done" && receipt?.re === choreId && receipt?.from === me,
    JSON.stringify(receipt),
  );
  // The face is a client like any other: when a request names a third party,
  // ab_reply must answer there and not to whoever asked.
  {
    const third = `${peerName.split("@")[0]}.third@${peerName.split("@")[1]}`;
    const bystander = await owner.as(third);
    await bystander.register({ name: third, kind: "agent", allow: ["*"] });
    await peer.send({ to: me, body: "answer elsewhere", topic: "t-rt", tag: "g5", reply_to: { name: third, topic: "t-rt", tag: "g5" } } as any);
    const chore = await call("ab_consume", { topic: "t-rt", tag: "g5", wait: "5s" });
    const rtId = chore.text.match(/id ([0-9a-f]+)/)?.[1] ?? "";
    await call("ab_reply", { message_id: rtId, text: "sent to the third party" });
    const atThird = await bystander.consume({ topic: "t-rt", tag: "g5", wait: "5s" });
    check("ab_reply answers the third party the request named", atThird?.body === "sent to the third party", JSON.stringify(atThird));
    const atAsker = await peer.consume({ topic: "t-rt", tag: "g5", wait: "1s" });
    check("and not the asker", atAsker === null, JSON.stringify(atAsker));
  }

  // Same for the face: a filtered wait must end on the done, not run out its
  // deadline. The tool description promises exactly this.
  {
    setTimeout(() => {
      void peer.send({ to: me, body: "", topic: "t-fin", tag: "g4", receipt: "done", re: "whatever" } as any);
    }, 400);
    const t0 = Date.now();
    const fin = await call("ab_consume", { topic: "t-fin", tag: "g4", wait: "8s" });
    const took = Date.now() - t0;
    check("a filtered wait ends on done, not at the deadline", took < 4000, `waited ${took} ms of 8s`);
    check(
      "and does not tell the model an answer is still coming",
      fin.text.includes("sent no answer") && !fin.text.includes("still to come"),
      fin.text.slice(0, 200),
    );
  }

  // A refusal is never reported as silence: the daemon owns the closed set,
  // and the face's job is to hand its words to the model rather than swallow
  // them into a cheerful success.
  const notAReceipt = await call("ab_receipt", { message_id: choreId, kind: "maybe" });
  check(
    "a refused receipt reaches the model in the daemon's words",
    // the daemon's words arrive JSON-escaped, so match the sentence, not the quoting
    notAReceipt.isError && notAReceipt.text.includes("a receipt is") && notAReceipt.text.includes("maybe"),
    notAReceipt.text,
  );

  // A receipt is not an answer. The CLI has always known this; the face did
  // not, and handed the model an ack with an empty body while the answer
  // stayed queued (docs/04-messaging.md#receipts).
  await peer.send({ to: me, body: "", topic: "t-receipt", tag: "g1", receipt: "ack", re: "deadbeef" });
  await peer.send({ to: me, body: "the actual answer", topic: "t-receipt", tag: "g1" });
  const answered = await call("ab_consume", { topic: "t-receipt", tag: "g1", wait: "5s" });
  check("a filtered ab_consume returns the answer, not the ack", answered.text.includes("the actual answer"), answered.text.slice(0, 160));

  // Asking again after a receipt must use what is LEFT of the deadline. It
  // asked for the whole wait again, so a caller who said 2s waited 3.5s;
  // the margin here is wide enough not to be a timing test.
  {
    setTimeout(() => { void peer.send({ to: me, body: "", topic: "t-late", tag: "g2", receipt: "ack", re: "x" } as any); }, 800);
    const t0 = Date.now();
    await call("ab_consume", { topic: "t-late", tag: "g2", wait: "2s" });
    const took = Date.now() - t0;
    check("a receipt does not extend the caller's deadline", took < 2600, `asked 2s, returned after ${took} ms`);
  }

  const badSend = await call("ab_send", { to: "ghost@nowhere", text: "x" });
  check("a send to nobody is an error, not a lie", badSend.isError && badSend.text.includes("404"), badSend.text);

  // A cancelled long poll must let go of the inbox. Without the abort signal
  // the wait ran on, took the next message and threw the answer away.
  const cancelled = pending.reserve();
  await send({ jsonrpc: "2.0", id: cancelled, method: "tools/call", params: { name: "ab_consume", arguments: { wait: "20s" } } });
  await Bun.sleep(400);
  await send({ jsonrpc: "2.0", method: "notifications/cancelled", params: { requestId: cancelled, reason: "smoke" } });
  await Bun.sleep(400);
  await peer.send({ to: me, body: "survives a cancelled read" });
  await Bun.sleep(600);
  const after = await call("ab_consume", { wait: "5s" });
  check("a cancelled ab_consume does not eat the next message", after.text.includes("survives a cancelled read"), after.text.slice(0, 120));

  // ab_tab_title is the launcher's terminal label; without one it is refused.
  {
    const label = await call("ab_tab_title", { label: "smoke" });
    check("ab_tab_title without a launcher is refused and says why",
      label.isError && label.text.includes("needs an ab-* launcher"), label.text.slice(0, 160));
  }

  // ab_reset without a launcher: no control endpoint, so nothing restarts and the face says why.
  {
    const refused = await call("ab_reset", { reason: "smoke" });
    check("ab_reset without a launcher is refused and resets nothing",
      refused.isError && refused.text.includes("needs an ab-* launcher") && refused.text.includes("Nothing was reset"), refused.text.slice(0, 160));
  }

  // ab_rename. Address changes are register-then-unregister, so the failure
  // that matters is the one where the old address still holds something.
  {
    // Nothing to rename from: no session file here, so the face must say how
    // to get a title rather than invent one or fail silently.
    const nothing = await call("ab_rename");
    check("ab_rename with nothing to rename says how to get a title",
      nothing.isError && nothing.text.includes("/rename"), nothing.text.slice(0, 160));

    // A named rename without a launcher: the new address would be a record
    // the User owns, whose credential this agent-token face cannot take
    // (docs/06-launchers.md#explicit-session-rename, Q105). It says so and changes nothing.
    const refused = await call("ab_rename", { name: "Smoke renamed session" });
    check("ab_rename without a launcher is refused and says why",
      refused.isError && refused.text.includes("needs an ab-* launcher") && refused.text.includes("No address was changed"), refused.text.slice(0, 200));
    const listed = await call("ab_ls", { all: true });
    check("and registers nothing", !listed.isError && listed.text.includes(me) && !listed.text.includes("smoke-renamed-session"), listed.text.slice(0, 200));
    await call("ab_send", { to: peerName, text: "after the refused rename", topic: "t-rn", tag: "g9" });
    const still = await peer.consume({ topic: "t-rn", tag: "g9", wait: "5s" });
    check("the session still sends from its own address",
      still?.body === "after the refused rename" && still?.from === me,
      JSON.stringify({ from: still?.from, body: still?.body }));
  }
  // 📚 Resources (docs/03-records-resource.md#what-a-resource-is): cards on the bus,
  // listed one to one and read through their source — here the peer, which
  // answers each read over the bus the way any agent does.
  {
    await peer.post("/register", { name: "notes@srv1", kind: "resource", allow: ["*"], descr: "smoke notes",
      resource: { uri: "md://smoke/{+path}", template: true, source: peerName, mimeType: "text/markdown" } });
    await peer.post("/register", { name: "readme@srv1", kind: "resource", allow: ["*"],
      resource: { uri: "md://smoke/README.md", source: peerName, title: "Readme" } });
    check("the face declares the resources capability", init.result?.capabilities?.resources !== undefined, JSON.stringify(init.result?.capabilities));
    const listed = await request("resources/list");
    const plain = (listed.result?.resources ?? []).map((r: any) => r.uri);
    check("resources/list carries the concrete card, and not the template", plain.includes("md://smoke/README.md") && !plain.includes("md://smoke/{+path}"), JSON.stringify(listed.result));
    const tmpl = await request("resources/templates/list");
    const t = (tmpl.result?.resourceTemplates ?? []).find((r: any) => r.uriTemplate === "md://smoke/{+path}");
    check("resources/templates/list names the template as MCP does", t?.name === "notes@srv1" && t?.description === "smoke notes" && t?.mimeType === "text/markdown", JSON.stringify(tmpl.result));
    // The source answers one read: the uri comes in, the contents go back.
    const answering = (async () => {
      const q = await peer.consume({ topic: "resources/read", wait: "10s" });
      if (q) await peer.send({ to: q.from, body: `content of ${q.body}`, topic: q.topic, tag: q.tag });
    })();
    const got = await request("resources/read", { uri: "md://smoke/docs/a.md" });
    await answering;
    const c = got.result?.contents?.[0];
    check("resources/read is answered by the card's source", c?.text === "content of md://smoke/docs/a.md" && c?.mimeType === "text/markdown", JSON.stringify(got).slice(0, 200));
    check("and a card open to everyone is cacheable publicly", got.result?.cacheScope === "public", JSON.stringify(got.result));
    const missing = await request("resources/read", { uri: "md://elsewhere/x" });
    check("a uri no card covers is -32602", missing.error?.code === -32602, JSON.stringify(missing));
    const ls = await request("tools/call", { name: "ab_ls", arguments: { kind: "resource" } });
    const link = (ls.result?.content ?? []).find((x: any) => x.type === "resource_link");
    check("ab_ls hands the model a resource_link to the concrete card", link?.uri === "md://smoke/README.md" && link?.title === "Readme", JSON.stringify(ls.result).slice(0, 300));
  }
} catch (e) {
  check("no exception", false, String(e));
} finally {
  proc.kill();
  await Promise.race([proc.exited, Bun.sleep(3000)]);
  await Promise.race([draining, Bun.sleep(1000)]);
  if (fail > 0 && stderr.trim()) console.log("stderr:", stderr.slice(0, 800));
}
console.log(`\nmcp: passed ${pass}, failed ${fail}`);
process.exit(fail === 0 ? 0 : 1);
