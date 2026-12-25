// Push into a live Codex session, through the App Server.
//
// **Which App Server matters more than the protocol.** Spawning our own gets
// a JSON-RPC connection that can resume a thread's saved history — but that
// is a second process, and steering it does not reach the session a person is
// typing in. Legacy-V1 solved this by topology, not by cleverness
// (`/rd/bin/ai-codex`): a launcher starts one App Server, the TUI attaches to
// it with `--remote`, and the notifier attaches to the same one. Steering
// then reaches the live turn.
//
// So this attaches when it is told where (`AGENT_BUS_CODEX_WS`), and spawns
// its own only as a fallback — which is honest about being a headless thread.
//
// | Transport | What it is |
// |---|---|
// | `ws://127.0.0.1:PORT` or `ws+unix:///path` | the shared server, connected through Bun's WebSocket client |
// | stdio | our own `codex app-server`, NDJSON (B.0) |
//
// The launcher uses a private Unix socket inside Herdr on Linux. On TCP it
// uses a per-run bearer capability to isolate sessions from other local accounts.
//
// The call sequence is Legacy-V1's, minus the JetStream parts: initialize →
// thread/list newest for this cwd → thread/resume, else thread/start → per
// message turn/steer if a turn is running, else turn/start.

import { askAISession, sessionStateDir } from "./session-marks.ts";
import { resolve } from "node:path";

import { Pending, drain, lines } from "./rpc.ts";
import { version } from "./version.ts";
import { FILE_TOOLS } from "./tool-access.ts";
// The only MCP server this face will approve a tool call for: its own.
const MCP_SERVER_NAME = "agent-bus";

type Rpc = {
  jsonrpc?: "2.0";
  id?: number | string;
  method?: string;
  params?: unknown;
  result?: any;
  error?: { code: number; message: string; data?: unknown };
};
type Turn = { id: string; status?: unknown; items?: unknown[] };
export type Thread = { id: string; cwd?: string; name?: string | null; turns?: Turn[] };

export class AppServerError extends Error {
  constructor(readonly code: number, message: string, readonly data?: unknown) {
    super(message);
  }
}

/** The App Server's answer to a turn/steer or turn/start while the active turn
 *  cannot take one: a manual /compact or /review (`activeTurnNotSteerable` in
 *  its protocol). The turn ends by itself, so the message waits for it. */
export function notSteerable(err: unknown): boolean {
  return err instanceof AppServerError && (carries(err.data, "activeTurnNotSteerable", 4) || REAL_TEXT.test(err.message));
}

// A live /compact answered with no structured data: the Rust variant's name in the error text,
// `failed to submit turn input: ActiveTurnNotSteerable { turn_kind: ... }`, whatever its turn_kind
// (J60b, seen on 0.9.239). Only an App Server error carries it, so a plain Error that says so is not one.
/** Whether a failed delivery to the thread may succeed later: a turn that ends (`notSteerable`), an overloaded
 *  server, or no answer at all (a timeout, a connection that dropped). An App Server error that rejects the input
 *  itself is permanent: asking again cannot change it (J60b). */
export function transientDelivery(err: unknown): boolean {
  return !(err instanceof AppServerError) || notSteerable(err) || err.code === -32001;
}

const REAL_TEXT = /\bActiveTurnNotSteerable\b/;

// The structured discriminator, wherever the App Server nests it: a key of that name.
function carries(value: unknown, key: string, depth: number): boolean {
  if (depth < 0 || typeof value !== "object" || value === null) return false;
  if (Object.hasOwn(value, key)) return true;
  return Object.values(value).some((inner) => carries(inner, key, depth - 1));
}

export type CodexTiming = { steerWaitMs: number; retryMs: number };

// Only what both transports need: a line out, lines in, and an end.
type Wire = {
  write(line: string): Promise<void>;
  close(): void;
};

/** The face's own Codex connection, run without a launcher: it never picks a thread Ask AI opened (J185). */
export function faceCodex(cwd: string, log: (s: string, ok?: boolean) => void, env: NodeJS.ProcessEnv = process.env): Codex {
  const codex = new Codex(cwd, log, env.AGENT_BUS_CODEX_WS, env.AGENT_BUS_CODEX_AUTH_TOKEN);
  const marks = sessionStateDir(env);
  codex.exclude = id => askAISession(marks, "codex", id);
  return codex;
}

export class Codex {
  #wire?: Wire;
  #proc?: ReturnType<typeof Bun.spawn>;
  #pending = new Pending();
  #thread?: string;
  #subscribed = false;
  #activeTurn?: string;
  // Bumped by every notification that changes the active turn, so a slow RPC
  // response cannot resurrect a turn that has already completed.
  #turnEpoch = 0;
  #closed = false;
  readonly #cwd: string;
  readonly #url?: string;
  readonly #token?: string;
  // ok marks a status line rather than a problem; the launcher colours it.
  readonly #log: (s: string, ok?: boolean) => void;
  // Approvals go to the person in the TUI, never to us. Without this the App
  // Server asks *the client that started the turn* — this face — and a face
  // that approves nothing turns every tool call the session makes into "user
  // rejected". Observed live: it killed the session's own ab_reply.
  // `approvalPolicy` matches what the session is already configured for; it
  // is not a way to switch protections off, which is why it is read and not
  // assumed.
  #policy: Record<string, unknown> = {
    approvalPolicy: (process.env.AGENT_BUS_CODEX_APPROVAL ?? "on-request") as "never" | "on-request",
    approvalsReviewer: "user" as const,
  };

  // How long a delivery waits for a turn that cannot be steered, and how often
  // it tries again: five minutes covers a /compact.
  readonly #timing: CodexTiming;

  constructor(cwd: string, log: (s: string, ok?: boolean) => void, url = process.env.AGENT_BUS_CODEX_WS, token = process.env.AGENT_BUS_CODEX_AUTH_TOKEN, timing: CodexTiming = { steerWaitMs: 300_000, retryMs: 1_000 }) {
    this.#timing = timing;
    this.#cwd = resolve(cwd);
    this.#log = log;
    this.#url = url?.trim() || undefined;
    this.#token = token;
  }

  get thread(): string | undefined {
    return this.#thread;
  }

  // Only thread/start and thread/resume subscribe a connection to a thread's
  // turn and item events. A thread found with thread/read, such as one a
  // fresh TUI started, sends this connection its status changes and no more.
  get subscribed(): boolean {
    return this.#subscribed;
  }

  /** A thread this connection never picks by itself: the face, run without a launcher, leaves Ask AI's alone (J185). */
  exclude: (id: string) => boolean = () => false;

  /** Subscribe to the bound thread's events and return it with its turns, so
   *  a caller can catch up on what it missed. A thread another client started
   *  has no rollout until its first turn begins, and cannot be resumed before
   *  then: retry within `waitMs`, every request and pause bounded by what is left of it, then give up. */
  async subscribe(waitMs = 5_000): Promise<Thread | undefined> {
    if (!this.#thread) throw new Error("codex: no session bound yet");
    const until = Date.now() + waitMs;
    const left = () => Math.max(0, until - Date.now());
    for (;;) {
      if (!left()) {
        this.#log(`codex: could not subscribe to thread ${this.#thread} within ${waitMs} ms`);
        return undefined;
      }
      try {
        const thread = await this.#resume({ threadId: this.#thread }, left(), "full");
        this.#setThread(thread, true);
        return thread;
      } catch (err) {
        if (!(err instanceof AppServerError)) {
          this.#log(`codex: could not subscribe to thread ${this.#thread}: ${err}`);
          return undefined;
        }
      }
      await sleepMs(Math.min(100, left()));
    }
  }

  get shared(): boolean {
    return !!this.#url;
  }

  // A launcher owns the selected thread. It must not rediscover another
  // session by cwd or replace that session's configured permissions.
  async threads(): Promise<Thread[]> {
    const result = await this.#request<{ data: Thread[] }>("thread/list", {
      cwd: this.#cwd, limit: 100, sortKey: "recency_at", sortDirection: "desc", archived: false,
    });
    if (!Array.isArray(result?.data)) throw new Error("codex: thread/list expected a data array");
    return result.data.filter(t => t.cwd && resolve(t.cwd) === this.#cwd);
  }

  async openThread(id?: string): Promise<Thread> {
    this.#policy = {};
    const thread = id ? await this.#resume({ threadId: id }, 60_000)
      : (await this.#request<{ thread: Thread }>("thread/start", { cwd: this.#cwd }, 60_000)).thread;
    this.#setThread(thread, true);
    return thread;
  }

  /** Restart the App Server's MCP servers from its configuration: the one
   *  in-place recovery for a face that died under it. */
  async reloadMcp(): Promise<void> {
    await this.#request("config/mcpServer/reload");
  }

  /** Compact the bound thread's conversation: an Ask AI compact request. */
  async compact(): Promise<void> {
    if (!this.#thread) throw new Error("codex: no session bound yet");
    await this.#request("thread/compact/start", { threadId: this.#thread });
  }

  async rename(title: string): Promise<void> {
    if (!this.#thread) throw new Error("codex: no session bound yet");
    await this.#request("thread/name/set", { threadId: this.#thread, name: title });
  }

  async threadName(): Promise<string | undefined> {
    const result = await this.#request<{ thread: Thread }>("thread/read", { threadId: this.#thread });
    return result.thread.name || undefined;
  }

  // A fresh TUI creates its own thread. An empty thread created by another
  // client has no saved rollout yet and cannot be resumed by the TUI. A
  // skipped thread, such as one a reset retired, is never picked.
  async loadedThread(skip: (id: string) => boolean = () => false): Promise<Thread | undefined> {
    const loaded = await this.#request<{ data: string[] }>("thread/loaded/list", {});
    for (const id of loaded.data) {
      if (skip(id)) continue;
      const result = await this.#request<{ thread: Thread }>("thread/read", { threadId: id });
      if (result.thread.cwd && resolve(result.thread.cwd) === this.#cwd) {
        this.#policy = {};
        this.#setThread(result.thread, false);
        return result.thread;
      }
    }
  }

  // Connect and handshake only. The thread is chosen at the first delivery,
  // not here: this face is Codex's own MCP server, so it starts *before* the
  // session has a thread, and picking one now would pick the wrong one — our
  // own, headless, instead of the one the person is typing in.
  async start(): Promise<void> {
    this.#wire = this.#url ? await this.#connect(this.#url) : this.#spawn();

    await this.#request("initialize", {
      clientInfo: { name: "agent-bus", title: "agent-bus", version },
      // The deltas are a token stream; only turn boundaries matter here.
      capabilities: {
        experimentalApi: false,
        optOutNotificationMethods: [
          "item/agentMessage/delta",
          "item/commandExecution/outputDelta",
          "item/reasoning/summaryTextDelta",
          "item/reasoning/textDelta",
        ],
      },
    });
    this.#notify("initialized");
    this.#log(
      `codex: attached to ${this.#url ? `the shared app-server ${this.#url}` : "its own app-server"}` +
        `; the thread for ${this.#cwd} is chosen at the first message`,
      true,
    );
  }

  // Newest thread for this directory, or a fresh one. Chosen once and kept:
  // following a person who opens a *new* session in the same directory would
  // need re-selection machinery nobody has asked for. Restart the face.
  async #ensureThread(): Promise<void> {
    if (this.#thread) return;
    const listed = await this.#request<{ data?: Thread[] }>("thread/list", {
      cwd: this.#cwd,
      limit: 100,
      sortKey: "recency_at",
      sortDirection: "desc",
      sourceKinds: ["cli", "vscode"],
      archived: false,
    });
    const found = (listed.data ?? []).find((t) => t.cwd && resolve(t.cwd) === this.#cwd && !this.exclude(t.id));
    const thread = found
      ? await this.#resume({ threadId: found.id, ...this.#policy }, 60_000)
      : (await this.#request<{ thread: Thread }>("thread/start", { cwd: this.#cwd, ...this.#policy })).thread;
    this.#setThread(thread, true);
    this.#log(
      `codex: ${found ? "attached to the session's thread" : "no session here yet, started a thread"} ` +
        `${this.#thread} in ${this.#cwd}${this.#activeTurn ? `, turn ${this.#activeTurn} already running` : ""}`,
      true,
    );
  }

  // Put text in front of the session: steer the turn it is running, or start
  // one. `id` becomes clientUserMessageId so the message is identifiable.
  async deliver(text: string, id: string): Promise<"turn/steer" | "turn/start"> {
    await this.#ensureThread();
    if (!this.#thread) throw new Error("codex: no thread");
    const common = {
      threadId: this.#thread,
      clientUserMessageId: `agent-bus:${id}`,
      input: [{ type: "text", text, text_elements: [] }],
    };

    if (this.#activeTurn) {
      const epoch = this.#turnEpoch;
      try {
        const r = await this.#request<{ turnId: string }>("turn/steer", {
          ...common,
          expectedTurnId: this.#activeTurn,
        });
        this.#setActiveTurn(r.turnId, epoch);
        return "turn/steer";
      } catch (err) {
        // A rejection is not a licence to start a second turn: the steer may
        // have landed. Only a *protocol* rejection means our idea of the
        // active turn was wrong, and even then only after the server has
        // confirmed no turn is running. Overload and timeouts propagate.
        if (!(err instanceof AppServerError)) throw err;
        if (notSteerable(err)) return this.#startWhenIdle(common, id);
        if (err.code === -32001) throw err; // overload: retrying is not the fix
        this.#log(`codex: steer rejected (${err.code} ${err.message}); asking the server what is running`);
        await this.#refresh(common.threadId);
        if (this.#activeTurn) throw err; // a turn *is* running — do not add another
      }
    }
    const epoch = this.#turnEpoch;
    let r: { turn: Turn };
    try {
      r = await this.#request<{ turn: Turn }>("turn/start", { ...common, ...this.#policy });
    } catch (err) {
      if (notSteerable(err)) return this.#startWhenIdle(common, id);
      throw err;
    }
    this.#setActiveTurn(r.turn.id, epoch);
    return "turn/start";
  }

  // The active turn is a /compact or /review that takes no steering: wait for
  // it to end, trying turn/start again, so a compacted session keeps its push
  // and the message is delivered. Only this rejection waits; any other fails at
  // once. After the bound the message fails as before, and is named in the log
  // because it was already consumed from the inbox (J60).
  async #startWhenIdle(common: Record<string, unknown>, id: string): Promise<"turn/start"> {
    const until = Date.now() + this.#timing.steerWaitMs;
    this.#log(`codex: the active turn takes no steering (a /compact or /review); message ${id} waits for it to end`);
    for (;;) {
      await sleepMs(Math.min(this.#timing.retryMs, Math.max(0, until - Date.now())));
      const epoch = this.#turnEpoch;
      try {
        const r = await this.#request<{ turn: Turn }>("turn/start", { ...common, ...this.#policy });
        this.#setActiveTurn(r.turn.id, epoch);
        this.#log(`codex: message ${id} delivered after waiting; bus push resumed`, true);
        return "turn/start";
      } catch (err) {
        if (!notSteerable(err)) throw err;
        if (Date.now() >= until) {
          this.#log(`codex: message ${id} was not delivered: the turn was still not steerable after ${Math.round(this.#timing.steerWaitMs / 1000)}s`);
          throw err;
        }
      }
    }
  }

  stop(): void {
    if (this.#closed) return;
    this.#closed = true;
    this.#pending.failAll("codex: closed");
    this.#wire?.close();
    this.#proc?.kill();
  }

  // Ask the server what is actually running, rather than guessing from a
  // rejection — Legacy-V1's lesson, in one call.
  async #refresh(threadId: string): Promise<void> {
    try {
      this.#setThread(await this.#resume({ threadId, ...this.#policy }, 60_000), true);
    } catch (err) {
      this.#log(`codex: could not refresh the thread: ${err}`);
    }
  }

  // A long session's whole history, in one reply, is larger than a WebSocket
  // message may be: the client drops the connection and the start fails. So a
  // resume returns no turns, and the newest few come from one bounded page,
  // oldest first, as a full resume listed them.
  async #resume(params: { threadId: string }, timeoutMs: number, itemsView: "notLoaded" | "full" = "notLoaded"): Promise<Thread> {
    const r = await this.#request<{ thread: Thread }>("thread/resume", { ...params, excludeTurns: true }, timeoutMs);
    const page = await this.#request<{ data?: Turn[] }>("thread/turns/list",
      { threadId: r.thread.id, limit: RECENT_TURNS, sortDirection: "desc", itemsView }, timeoutMs);
    return { ...r.thread, turns: [...(page.data ?? [])].reverse() };
  }

  /** Interrupts a thread's running turns and returns once the App Server reports it idle (or not loaded) with
   *  no turn in progress among its latest. Reads the status and a small page of turns without their items, never
   *  the history. Throws when idleness cannot be shown within waitMs: a missing status or systemError is not idle. */
  async quiesce(threadId: string, waitMs = 10_000): Promise<void> {
    const end = Date.now() + waitMs;
    const asked = new Set<string>();
    for (;;) {
      const read = await this.#request<{ thread?: { status?: { type?: unknown } } }>("thread/read", { threadId });
      const page = await this.#request<{ data?: Turn[] }>("thread/turns/list", { threadId, limit: 5, sortDirection: "desc", itemsView: "notLoaded" });
      if (!Array.isArray(page?.data)) throw new Error("codex: thread/turns/list expected a data array");
      const running = page.data.filter(t => !["completed", "failed", "aborted", "interrupted"].includes(String(t.status)));
      const status = read?.thread?.status?.type;
      if (!running.length && (status === "idle" || status === "notLoaded")) return;
      for (const turn of running) {
        if (asked.has(turn.id)) continue;
        asked.add(turn.id);
        await this.#request("turn/interrupt", { threadId, turnId: turn.id });
      }
      if (Date.now() >= end) throw new Error(`codex: thread ${threadId} did not stop within ${Math.round(waitMs / 1000)}s`);
      await sleepMs(100);
    }
  }

  /** Let go of the bound thread, so the next fresh TUI's thread can be bound: a session reset. */
  unbind(): void {
    this.#thread = undefined;
    this.#subscribed = false;
    this.#turnEpoch++;
    this.#activeTurn = undefined;
  }

  #setThread(thread: Thread, subscribed: boolean): void {
    this.#thread = thread.id;
    this.#subscribed = subscribed;
    // A resumed thread may already be mid-turn; treating it as idle would
    // start a second one.
    this.#turnEpoch++;
    this.#activeTurn = latestActiveTurn(thread.turns)?.id;
  }

  // A response only sets the active turn if no notification has changed it
  // since the request went out.
  #setActiveTurn(id: string, epoch: number): void {
    if (epoch !== this.#turnEpoch) return;
    this.#activeTurn = id;
  }

  #request<T = any>(method: string, params?: unknown, timeoutMs = 30_000): Promise<T> {
    return this.#pending.request(
      (id) => this.#write(JSON.stringify({ jsonrpc: "2.0", id, method, params }) + "\n"),
      timeoutMs,
      () => new Error(`codex: ${method} timed out after ${timeoutMs}ms`),
    ) as Promise<T>;
  }

  #notify(method: string, params?: unknown): void {
    this.#write(JSON.stringify({ jsonrpc: "2.0", method, params }) + "\n").catch((e) =>
      this.#log(`codex: could not send ${method}: ${e}`),
    );
  }

  #respond(id: number | string, body: { result: unknown } | { error: { code: number; message: string } }): void {
    this.#write(JSON.stringify({ jsonrpc: "2.0", id, ...body }) + "\n").catch((e) =>
      this.#log(`codex: could not answer request ${id}: ${e}`),
    );
  }

  #write(line: string): Promise<void> {
    if (!this.#wire) return Promise.reject(new Error("codex: not started"));
    return this.#wire.write(line);
  }

  // --- transports -------------------------------------------------------

  async #connect(url: string): Promise<Wire> {
    const ws = new WebSocket(url, this.#token ? { headers: { Authorization: `Bearer ${this.#token}` } } : undefined);
    await new Promise<void>((ok, fail) => {
      const t = setTimeout(() => fail(new Error(`codex: ${url} did not open in 15s`)), 15_000);
      ws.onopen = () => { clearTimeout(t); ok(); };
      ws.onerror = () => { clearTimeout(t); fail(new Error(`codex: cannot reach the app-server at ${url}`)); };
    });
    ws.onmessage = (e) => {
      // A frame may carry more than one line.
      for (const line of String(e.data).split("\n")) if (line.trim()) this.#dispatch(line.trim());
    };
    ws.onclose = () => this.#gone("the shared app-server closed the connection");
    ws.onerror = () => this.#gone("the shared app-server connection failed");
    return {
      write: async (line) => ws.send(line),
      close: () => ws.close(),
    };
  }

  #spawn(): Wire {
    const proc = Bun.spawn(["codex", "app-server"], { stdin: "pipe", stdout: "pipe", stderr: "pipe" });
    this.#proc = proc;
    const stdin = proc.stdin as import("bun").FileSink;
    void this.#readLines(proc.stdout);
    void this.#drainStderr(proc.stderr);
    return {
      // Bun buffers a FileSink; without the flush the app-server never sees
      // the line and every request times out (B.0).
      write: async (line) => { stdin.write(line); await stdin.flush(); },
      close: () => stdin.end(),
    };
  }

  async #readLines(stream: ReadableStream<Uint8Array>): Promise<void> {
    try {
      for await (const line of lines(stream)) this.#dispatch(line);
      this.#gone("the app-server exited");
    } catch (err) {
      this.#gone(`the app-server connection failed: ${err}`);
    }
  }

  async #drainStderr(stream: ReadableStream<Uint8Array>): Promise<void> {
    try {
      await drain(stream, (s) => {
        const line = s.trim();
        if (line) this.#log(`codex stderr: ${line}`);
      });
    } catch { /* the process is gone; #gone has already been said */ }
  }

  // Nobody is going to answer what is in flight.
  #gone(why: string): void {
    if (this.#closed) return;
    this.#closed = true;
    this.#log(`codex: ${why}`);
    this.#pending.failAll(`codex: ${why}`);
    this.#onGone?.();
  }

  /** Called once when the server goes away: a push loop stops here, before
   *  it takes a message nothing can deliver. */
  onGone(f: () => void): void { this.#onGone = f; }
  #onGone?: () => void;

  #dispatch(line: string): void {
    let msg: Rpc;
    try {
      msg = JSON.parse(line) as Rpc;
    } catch {
      this.#log(`codex: unparsable line: ${line.slice(0, 200)}`);
      return;
    }
    if (msg.id !== undefined && (msg.result !== undefined || msg.error)) {
      this.#pending.settle(
        msg.id,
        msg.error ? new AppServerError(msg.error.code, msg.error.message, msg.error.data) : null,
        msg.result,
      );
      return;
    }
    // A message with both an id and a method is a *request*: the server is
    // waiting for us, and silence hangs the turn.
    if (msg.id !== undefined && msg.method) {
      this.#serverRequest(msg.id, msg.method, msg.params);
      return;
    }
    if (msg.method) this.#notification(msg.method, msg.params);
  }

  /** The person's own terminal is in this session too. Codex asks every client of the thread and takes the first
   *  answer, so what it asks the person is left unanswered here. Codex shows the question there, also to a terminal
   *  that comes later (0.180.0: app-server/src/request_processors/thread_lifecycle.rs, replay_requests_to_connection).
   *  It is told the method of each such question. */
  terminal?: (method: string) => void;

  // A turn started by a bus message may have no human at the keyboard, and the
  // App Server asks *us* to approve what the session wants to do. Approving
  // in general would be handing a remote peer the user's permissions. The
  // one thing this face will approve is **a tool call into the agent-bus MCP
  // server itself**, excluding file tools: those require a person. Unknown
  // tool identity is declined too. The launcher pre-approves non-file tools
  // by name, so they normally do not elicit at all.
  // Without a person's terminal everything else is declined and shows up in
  // the session as such.
  #serverRequest(id: number | string, method: string, params: unknown): void {
    const elicitation = method === "mcpServer/elicitation/request";
    const p = (params ?? {}) as { serverName?: unknown; _meta?: { codex_approval_kind?: unknown; tool_name?: unknown } };
    // Only identifiers go into the log, never tool arguments, paths or an
    // arbitrary display message from the elicitation.
    const identifier = (v: unknown): string | undefined => typeof v === "string" && /^[A-Za-z0-9_-]{1,128}$/.test(v) ? v : undefined;
    const tool = identifier(p._meta?.tool_name);
    const ours = elicitation && p.serverName === MCP_SERVER_NAME && p._meta?.codex_approval_kind === "mcp_tool_call"
      && tool !== undefined && !Object.hasOwn(FILE_TOOLS, tool);
    if (this.terminal && !ours) return this.terminal(method);
    if (!elicitation) {
      this.#log(`codex: refusing server request ${method}`);
      this.#respond(id, { error: { code: -32601, message: `agent-bus does not implement ${method}` } });
      return;
    }
    this.#log(`codex: ${ours ? "approving" : "declining"} an approval for ${identifier(p.serverName) ?? "unknown"} tool ${tool ?? "unknown"}`);
    this.#respond(id, { result: { action: ours ? "accept" : "decline", content: {} } });
  }

  // Every notification of the bound thread, for the launcher's tab marker.
  onEvent?: (method: string, params: Record<string, unknown>) => void;

  // Only turn boundaries matter: they decide steer vs start.
  #notification(method: string, params: unknown): void {
    const p = (params ?? {}) as { threadId?: string; turn?: { id?: string } };
    if (p.threadId === this.#thread && this.#thread) this.onEvent?.(method, p as Record<string, unknown>);
    if (p.threadId !== this.#thread || typeof p.turn?.id !== "string") return;
    if (method === "turn/started") {
      this.#turnEpoch++;
      this.#activeTurn = p.turn.id;
    } else if (method === "turn/completed" && this.#activeTurn === p.turn.id) {
      this.#turnEpoch++;
      this.#activeTurn = undefined;
    }
  }
}

/** How many of a resumed thread's newest turns are read: enough to find the
 *  one still running and what an Ask AI subscriber missed, never its history. */
export const RECENT_TURNS = 5;

const sleepMs = (ms: number) => new Promise<void>((done) => setTimeout(done, ms));

function latestActiveTurn(turns?: Turn[]): Turn | undefined {
  if (!turns?.length) return undefined;
  for (let i = turns.length - 1; i >= 0; i--) {
    const t = turns[i]!;
    // The App Server sends a turn's status as a plain string ("inProgress").
    const status = typeof t.status === "string" ? t.status : undefined;
    // Anything that is not finished is a turn we must steer, not race.
    if (status && !["completed", "failed", "aborted", "interrupted"].includes(status)) {
      return t;
    }
  }
  return undefined;
}
