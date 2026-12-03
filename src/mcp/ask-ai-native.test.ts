import { describe, expect, test } from "bun:test";
import { codexRelay } from "./ask-ai-codex-relay.ts";
import { qualifiedAskAIRuntime } from "./ask-ai-native.ts";
import { CodexTurns, OpenCodeTurns, type NativeEvent, type NativeJob } from "./ask-ai-native-turns.ts";

function fixtureJob() {
  const frames: [string, string][] = [];
  const job: NativeJob = {
    id: "current-job",
    preview: text => frames.push(["preview", text]),
    answer: text => frames.push(["answer", text]),
    fail: text => frames.push(["failed", text]),
  };
  return { job, frames };
}

describe("Ask AI native readers", () => {
  for (const runtime of ["codex", "opencode"] as const) {
    test(`${runtime} emits whole previews and one full answer for only the current job`, () => {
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
        emit("item/completed", { item: { ...item, text: "first preview and final" } });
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
        emit("session.text.ended", { ...item, text: "first preview and final" }, 4);
        emit("session.text.ended", { ...item, text: "duplicate" }, 4);
        emit("session.execution.succeeded", {}, 5);
        emit("session.execution.succeeded", {}, 6);
      }
      expect(frames.filter(([, text]) => text)).toEqual([
        ["preview", "first"], ["preview", "first preview"],
        ["preview", "first preview and final"], ["answer", "first preview and final"],
      ]);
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

  test("OpenCode refuses a new version until its actual tools qualify", () => {
    expect(qualifiedAskAIRuntime("opencode", "opencode v2.2.7\n")).toBe(true);
    expect(qualifiedAskAIRuntime("opencode", "2.2.8")).toBe(false);
    expect(qualifiedAskAIRuntime("opencode", "2.2.7-rc.1")).toBe(false);
  });
});

function opens(url: string, token?: string): Promise<WebSocket | undefined> {
  const socket = new WebSocket(url, token === undefined ? {} : { headers: { Authorization: "Bearer " + token } });
  return new Promise(resolve => {
    socket.onopen = () => resolve(socket);
    socket.onerror = () => { socket.close(); resolve(undefined); };
  });
}

test("the Codex relay refuses foreign, unauthenticated and second connections and carries one terminal's events", async () => {
  let upstreamConnections = 0;
  const received: NativeEvent[] = [];
  const upstream = Bun.serve({
    hostname: "127.0.0.1", port: 0,
    fetch(req, server) {
      if (req.headers.get("Authorization") !== "Bearer upstream-only") return new Response(null, { status: 401 });
      if (server.upgrade(req)) return;
      return new Response(null, { status: 400 });
    },
    websocket: {
      open() { upstreamConnections++; },
      message(socket, raw) {
        const req = JSON.parse(String(raw)) as NativeEvent;
        received.push(req);
        socket.send(JSON.stringify({ id: req.id, result: { thread: { id: "only-thread", cwd: "/private/work" } } }));
        socket.send(JSON.stringify({ method: "turn/started", params: { threadId: "only-thread", turn: { id: "turn" } } }));
      },
    },
  });
  const seen: NativeEvent[] = [];
  let binding: string | undefined;
  const relay = codexRelay({
    upstream: `ws://127.0.0.1:${upstream.port}`, upstreamToken: "upstream-only",
    terminalToken: "terminal-only", cwd: "/private/work", observe: event => seen.push(event),
    onBound: id => { binding = id; }, onClosed: () => {},
  });
  let terminal: WebSocket | undefined;
  try {
    expect(await opens(relay.url)).toBeUndefined();
    expect(await opens(relay.url, "foreign")).toBeUndefined();
    expect(upstreamConnections).toBe(0);
    terminal = await opens(relay.url, "terminal-only");
    expect(terminal).toBeDefined();
    const events = new Promise<void>(resolve => {
      let frames = 0;
      terminal!.onmessage = () => { if (++frames === 2) resolve(); };
    });
    terminal!.send(JSON.stringify({ id: 1, method: "thread/start", params: { cwd: "/", sandbox: "danger-full-access" } }));
    await events;
    expect(binding).toBe("only-thread");
    expect(received[0]?.params).toEqual({ cwd: "/private/work" });
    expect(seen).toHaveLength(1);
    const second = await opens(relay.url, "terminal-only");
    second?.close();
    expect(second).toBeUndefined();
    expect(upstreamConnections).toBe(1);
  } finally {
    terminal?.close();
    relay.stop();
    upstream.stop(true);
  }
});
