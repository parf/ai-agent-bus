import { describe, expect, test } from "bun:test";
import { CodexTurns, OpenCodeTurns, type NativeEvent, type NativeJob } from "./ask-ai-native-turns.ts";

function fixtureJob() {
  const frames: [string, string][] = [];
  const job: NativeJob = {
    id: "current-job",
    answer: text => frames.push(["answer", text]),
    fail: text => frames.push(["failed", text]),
  };
  return { job, frames };
}

describe("Ask AI native readers", () => {
  for (const runtime of ["codex", "opencode"] as const) {
    // A turn sends nothing until it ends (RD220): text as it streams reaches no sink, and the sink has no way to take it.
    test(`${runtime} emits one whole answer and nothing before it, for only the current job`, () => {
      const { job, frames } = fixtureJob();
      if (runtime === "codex") {
        const turns = new CodexTurns("thread");
        const emit = (method: string, params: NativeEvent = {}, threadId = "thread") =>
          turns.observe({ method, params: { threadId, turnId: "turn", ...params } });
        const item = { type: "agentMessage", id: "visible" };
        turns.begin(job, "turn");
        emit("item/agentMessage/delta", { itemId: item.id, delta: "old turn text" });
        emit("item/started", { item: { type: "userMessage", clientId: "old-job" } });
        emit("item/started", { item });
        emit("item/agentMessage/delta", { itemId: item.id, delta: "wrong input" });
        emit("item/started", { item: { type: "userMessage", clientId: job.id } }, "foreign");
        emit("item/started", { item: { type: "userMessage", clientId: job.id } });
        emit("item/started", { item });
        emit("item/agentMessage/delta", { itemId: item.id, delta: "foreign text" }, "foreign");
        emit("item/agentMessage/delta", { itemId: item.id, delta: "first" });
        emit("item/agentMessage/delta", { itemId: item.id, delta: " preview" });
        expect(frames, "streamed text must not leave the reader").toEqual([]);
        emit("item/completed", { item: { ...item, text: "first preview and final" } });
        expect(frames, "an ended part is not the answer yet").toEqual([]);
        emit("turn/completed", { turn: { id: "older", status: "completed" }, turnId: "older" });
        emit("turn/completed", { turn: { id: "turn", status: "completed" } });
        emit("turn/completed", { turn: { id: "turn", status: "completed" } });
      } else {
        const turns = new OpenCodeTurns("session");
        const emit = (type: string, data: NativeEvent, seq?: number, sessionID = "session") =>
          turns.observe({ type, data: { sessionID, ...data }, durable: seq === undefined ? undefined : { seq } });
        const item = { assistantMessageID: "answer", ordinal: 0 };
        turns.begin(job);
        emit("session.inbox.enqueued", { inboxID: "own", item: { payload: { metadata: { source: "agent-bus", message_id: job.id } } } }, 1);
        emit("session.text.delta", { ...item, delta: "pre-delivery" });
        expect(frames).toEqual([]);
        emit("session.inbox.delivered", { inboxID: "wrong" }, 2);
        emit("session.inbox.delivered", { inboxID: "own" }, 3);
        emit("session.text.started", item);
        emit("session.text.delta", { ...item, delta: "foreign text" }, undefined, "foreign");
        emit("session.text.delta", { ...item, delta: "first" });
        emit("session.text.delta", { ...item, delta: " preview" });
        expect(frames, "streamed text must not leave the reader").toEqual([]);
        emit("session.text.ended", { ...item, text: "first preview and final" }, 4);
        expect(frames, "an ended part is not the answer yet").toEqual([]);
        emit("session.text.ended", { ...item, text: "duplicate" }, 4);
        emit("session.execution.succeeded", {}, 5);
        emit("session.execution.succeeded", {}, 6);
      }
      expect(frames).toEqual([["answer", "first preview and final"]]);
      expect(Object.keys(job).sort()).toEqual(["answer", "fail", "id"]);
    });
  }

  test("OpenCode can recover the exact completed answer across a dropped stream", () => {
    const { job, frames } = fixtureJob();
    const turns = new OpenCodeTurns("session");
    turns.begin(job);
    const assistant = (id: string, text: string) => ({ id, type: "assistant", time: { completed: 1 },
      content: [{ type: "text", text }], finish: "stop" });
    turns.recover([
      { type: "idle", outcome: "succeeded" },
      assistant("foreign", "other answer"),
      { type: "user", metadata: { source: "agent-bus", message_id: "other" } },
      assistant("intended", "complete on reconnect"),
      { type: "user", metadata: { source: "agent-bus", message_id: job.id } },
      assistant("previous", "ignore prior answer"),
    ]);
    expect(frames).toEqual([["answer", "complete on reconnect"]]);
  });
});
