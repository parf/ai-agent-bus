import { expect, test } from "bun:test";
import { FakeTalk } from "./fake-talk.ts";
import { shapeFaults, type Acts, type Written } from "./shape.ts";
import { chatPath, talkCall } from "./talkapi.ts";
process.env.AGENT_TEST_LOOPBACK_ONLY = "1";

test("the fake server answers in the shape the agent relies on", async () => {
  const fake = new FakeTalk(), a = fake.account("agentbus", "AgentBus"), b = fake.account("ann", "Ann Lee");
  fake.room("team1234", ["agentbus", "ann"]);
  // Ids are the server's, not a conversation's: another one takes some in between.
  fake.room("other123", ["ann"]);
  fake.say("team1234", "ann", "the first");
  for (let i = 0; i < 3; i++) fake.say("other123", "ann", "elsewhere");
  try {
    const written: Written[] = [];
    const acts: Acts = {
      remove: async w => fake.remove("team1234", w.id, w.by.user), edit: async (w, message) => fake.edit("team1234", w.id, w.by.user, message),
      react: async (w, emoji) => fake.react("team1234", w.id, w.by.user, emoji), unreact: async (w, emoji) => fake.unreact("team1234", w.id, w.by.user, emoji),
      takeOut: async who => fake.people("team1234", a.user, "removed", who.user), putIn: async who => fake.people("team1234", a.user, "added", who.user),
    };
    expect(await shapeFaults(a, b, "team1234", written, acts)).toEqual([]);
    expect(written.length).toBe(8);
    // What a real server with a memory cache does as well: asked for the place itself, it does not see a reaction at once.
    const last = fake.say("team1234", "ann", "the last one").id, ask = async (from: number) => (await talkCall(a, { method: "GET", path: chatPath("team1234"), params: { lookIntoFuture: 1, lastKnownMessageId: from, timeout: 0 } })).data?.map((row: any) => row.systemMessage);
    expect(await ask(last)).toBeUndefined();
    fake.react("team1234", last, "ann", "👍");
    expect([await ask(last), await ask(last - 1), await ask(last)]).toEqual([undefined, ["", "reaction"], undefined]);
    fake.memoryMs = 0; fake.note("team1234", "ann", "renamed"); // … until another row comes or it forgets
    expect(await ask(last)).toEqual(["reaction", "renamed"]);
  } finally { fake.stop(); }
}, 20_000);
