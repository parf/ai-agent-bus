import { expect, test } from "bun:test";
import { FakeTalk } from "./fake-talk.ts";
import { shapeFaults, type Written } from "./shape.ts";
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
    expect(await shapeFaults(a, b, "team1234", written, async w => fake.remove("team1234", w.id), async (w, message) => fake.edit("team1234", w.id, w.by.user, message))).toEqual([]);
    expect(written.length).toBe(6);
  } finally { fake.stop(); }
}, 20_000);
