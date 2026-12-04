import { expect, test } from "bun:test";
import { fixture, row, caller } from "./b29-fixture.ts";
import { makeValidateSelector } from "../shared/subscription-port.ts";

// The shared matcher is generic: the delivering agent supplies the facts
// (mentioned ids, thread-parent authors). These pin the audience selectors
// (mentions=, thread-reply=) added for T-87 at the ChatSubscriptions level.

const sub = (selector: Record<string, unknown>) => ({ "json:sub.000000000001": row("000000000001", { selector }) });

test("mentions= forwards only when a mentioned id is one of the selector's", async () => {
  const f = fixture(sub({ channel: "C1", mentions: ["U9"] })), s = f.make();
  expect(await s.deliver("C1", "U1", "hi <@U9>", "body", "slack", { mentioned: ["U9"] })).toMatchObject({ sent: 1 });
  expect(await s.deliver("C1", "U1", "hi <@U8>", "body", "slack", { mentioned: ["U8"] })).toMatchObject({ sent: 0 });
  expect(await s.deliver("C1", "U1", "nobody", "body", "slack", { mentioned: [] })).toMatchObject({ sent: 0 });
  s.close();
});

test("thread-reply= forwards a reply whose parent author is one of the selector's, bot_id included", async () => {
  const f = fixture(sub({ channel: "C1", thread_reply: ["BBOT"] })), s = f.make();
  // A foreign bot-posted parent carries only its bot id.
  expect(await s.deliver("C1", "U1", "re", "body", "slack", { parents: async () => ["BBOT"] })).toMatchObject({ sent: 1 });
  expect(await s.deliver("C1", "U1", "re", "body", "slack", { parents: async () => ["BOTHER"] })).toMatchObject({ sent: 0 });
  s.close();
});

test("a bot parent named by its user id matches a selector holding both ids", async () => {
  // resolveMentionables stores a bot as both its user id and bot id; a parent
  // reported by parent_user_id (the user id) still matches.
  const f = fixture(sub({ channel: "C1", thread_reply: ["UBOT", "BBOT"] })), s = f.make();
  expect(await s.deliver("C1", "U1", "re", "body", "slack", { parents: async () => ["UBOT"] })).toMatchObject({ sent: 1 });
  s.close();
});

test("mentions= and thread-reply= on one row are OR, and forward at most one copy", async () => {
  const both = sub({ channel: "C1", mentions: ["U9"], thread_reply: ["BBOT"] });
  for (const facts of [
    { mentioned: ["U9"], parents: async () => [] as string[] },        // mentions arm only
    { mentioned: [] as string[], parents: async () => ["BBOT"] },      // thread arm only
    { mentioned: ["U9"], parents: async () => ["BBOT"] },              // both arms
  ]) {
    const f = fixture(both), s = f.make();
    const r = await s.deliver("C1", "U1", "x", "body", "slack", facts);
    expect(r).toEqual({ matched: 1, sent: 1, dropped: 0 }); // one copy, never two
    expect(f.sent).toHaveLength(1);
    expect(f.values.get("json:sub.000000000001")).toMatchObject({ sent: 1 });
    s.close();
  }
});

test("a parent lookup that fails forwards nothing by thread-reply, but a mentions hit on the same row still forwards", async () => {
  const f = fixture(sub({ channel: "C1", mentions: ["U9"], thread_reply: ["BBOT"] })), s = f.make();
  // Lookup failure => parents undefined; thread arm cannot match, mentions still can.
  expect(await s.deliver("C1", "U1", "<@U9>", "body", "slack", { mentioned: ["U9"], parents: async () => undefined })).toMatchObject({ sent: 1 });
  expect(await s.deliver("C1", "U1", "re", "body", "slack", { mentioned: [], parents: async () => undefined })).toMatchObject({ sent: 0 });
  s.close();
});

test("the audience result is ANDed with from=: a wrong author never forwards", async () => {
  const f = fixture(sub({ channel: "C1", from_users: ["U2"], mentions: ["U9"] })), s = f.make();
  expect(await s.deliver("C1", "U1", "<@U9>", "body", "slack", { mentioned: ["U9"] })).toMatchObject({ sent: 0 }); // author U1 != U2
  expect(await s.deliver("C1", "U2", "<@U9>", "body", "slack", { mentioned: ["U9"] })).toMatchObject({ sent: 1 });
  s.close();
});

test("a parent lookup is asked only when a channel's row carries thread-reply", async () => {
  let asked = 0;
  const parents = async () => { asked++; return ["BBOT"]; };
  // mentions-only row: the supplier must not be consulted.
  const f1 = fixture(sub({ channel: "C1", mentions: ["U9"] })), s1 = f1.make();
  await s1.deliver("C1", "U1", "<@U9>", "body", "slack", { mentioned: ["U9"], parents });
  expect(asked).toBe(0); s1.close();
  // thread-reply row: consulted once.
  const f2 = fixture(sub({ channel: "C1", thread_reply: ["BBOT"] })), s2 = f2.make();
  await s2.deliver("C1", "U1", "re", "body", "slack", { parents });
  expect(asked).toBe(1); s2.close();
});

test("an agent that supplies no audience facts refuses mentions= and thread-reply= by name", () => {
  const telegramLike = makeValidateSelector(); // no caps
  expect(() => telegramLike({ channel: "C1", mentions: ["U9"] })).toThrow(/mentions= is not supported/);
  expect(() => telegramLike({ channel: "C1", thread_reply: ["U9"] })).toThrow(/thread-reply= is not supported/);
  // channel and from= stay accepted.
  expect(() => telegramLike({ channel: "C1", from_users: ["U9"] })).not.toThrow();
  // A mentions-capable agent accepts mentions but still names an unsupported thread-reply.
  const mentionsOnly = makeValidateSelector({ mentions: true });
  expect(() => mentionsOnly({ channel: "C1", mentions: ["U9"] })).not.toThrow();
  expect(() => mentionsOnly({ channel: "C1", thread_reply: ["U9"] })).toThrow(/thread-reply= is not supported/);
});

test("the engine masks a validator message, so ChatSubscriptions names the unsupported selector before storage", async () => {
  const f = fixture(), s = f.make({}); // an agent with no audience capabilities
  await expect(s.add(caller, "C1", "#target", "", undefined, ["U9"])).rejects.toThrow(/mentions= is not supported/);
  expect(f.writes()).toBe(0);
  await expect(s.add(caller, "C1", "#target", "", undefined, undefined, ["U9"])).rejects.toThrow(/thread-reply= is not supported/);
  expect(f.writes()).toBe(0);
  s.close();
});

test("an empty audience list is rejected, never treated as no restriction", () => {
  const v = makeValidateSelector({ mentions: true, thread_reply: true });
  expect(() => v({ channel: "C1", mentions: [] })).toThrow(/invalid mentions/);
  expect(() => v({ channel: "C1", thread_reply: [] })).toThrow(/invalid thread-reply/);
});
