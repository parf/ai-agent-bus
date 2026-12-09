// Push into a live Antigravity CLI (agy) session via its local Language Server.
//
// Interactive agy runs its own Language Server on loopback with a per-launch
// CSRF token. Neither hooks nor MCP servers inherit ANTIGRAVITY_LS_ADDRESS or
// ANTIGRAVITY_CSRF_TOKEN in agy cli-1.5.25; only run_command tool calls do.
// ab-agy therefore bootstraps the session with a one-line -i prompt that runs
// the plugin's bind script to POST {conversationId, lsAddress, csrfToken} to
// the launcher's bearer-protected control endpoint. Once bound:
// - deliver() pushes bus envelopes via `agy agentapi send-message` (agent
//   message, never --as-user), waking an idle session or queuing when busy;
// - title() and rename() call ConversationService over Connect HTTP+JSON.
// agy gives plugin MCP tools only from a conversation's second turn, so the
// bootstrap turn that runs the bind script has no bus tools. deliver() holds a
// push that arrives before that turn goes idle and sends it afterwards, as a
// turn of its own that has them (T-114).

import { spawn } from "node:child_process";
import { randomUUID } from "node:crypto";
import { mkdirSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";

export type AgyBinding = {
  conversationId: string;
  lsAddress: string;
  csrfToken: string;
};

// Linux MAX_ARG_STRLEN is 128 KiB per argv element; spill larger bodies to a
// private file well below that ceiling so spawn never fails with E2BIG.
export const AGY_MAX_ARG_BYTES = 100 * 1024;

const UUID = /^[0-9a-f-]{36}$/i;
const LOOPBACK = /^(?:localhost|127\.0\.0\.1):(\d{1,5})$/;
// The longest a push waits for the bootstrap turn, and the polls between.
export const AGY_BOOTSTRAP_HOLD_MS = 60_000;
export const AGY_BOOTSTRAP_POLL_MS = [500, 1000, 2000];
// Only this state opens the hold. Any other, a missing one included, counts as busy: delivering into a first turn
// that is still running would leave the message without bus tools.
const IDLE = "RUN_STATE_IDLE";
const BUSY = new Set(["RUN_STATE_RUNNING", "RUN_STATE_CANCELLING"]);

export type AgyHoldOptions = {
  /** The bound conversation's run state; default: ConversationService GetConversation. */
  runState?: () => Promise<string | undefined>;
  /** Shown in the terminal when the hold ends without seeing the turn go idle. */
  warn?: (s: string) => void;
  holdMs?: number;
  pollMs?: number[];
  sleep?: (ms: number, signal: AbortSignal) => Promise<void>;
  now?: () => number;
};

export function abortableSleep(ms: number, signal: AbortSignal): Promise<void> {
  return new Promise((r) => {
    if (signal.aborted) return r();
    const t = setTimeout(r, ms);
    signal.addEventListener("abort", () => { clearTimeout(t); r(); }, { once: true });
  });
}
// Errors known to happen before the Language Server accepted the message.
const PRE_ACCEPT_TRANSIENT = /\b(?:Error while dialing|connection refused|ECONNREFUSED)\b/i;

export function validateAgyBinding(input: Record<string, unknown>): AgyBinding {
  const { conversationId, lsAddress, csrfToken } = input;
  if (typeof conversationId !== "string" || !UUID.test(conversationId)) {
    throw new Error("conversationId must be a UUID");
  }
  if (typeof lsAddress !== "string") throw new Error("lsAddress must be a loopback host:port");
  const match = LOOPBACK.exec(lsAddress);
  const port = match ? Number(match[1]) : 0;
  if (!match || port < 1 || port > 65535) {
    throw new Error("lsAddress must be a loopback host:port");
  }
  if (typeof csrfToken !== "string" || !csrfToken.trim()) {
    throw new Error("csrfToken must be a non-empty string");
  }
  return { conversationId, lsAddress, csrfToken: csrfToken.trim() };
}

export class AgyError extends Error {
  constructor(readonly status: number, message: string, readonly retryable = false) {
    super(message);
  }
}

/** Whether a failed agy delivery happened before the Language Server accepted
 *  the message. Timeouts and post-dial errors are NOT retryable because the LS
 *  may already have accepted and queued the message. */
export function agyTransientDelivery(err: unknown): boolean {
  return err instanceof AgyError && err.retryable;
}

export type AgyExec = (binary: string[], args: string[], env: NodeJS.ProcessEnv, timeoutMs: number) => Promise<{ status: number; stderr: string; stdout?: string }>;

function defaultExec(binary: string[], args: string[], env: NodeJS.ProcessEnv, timeoutMs: number): Promise<{ status: number; stderr: string; stdout: string }> {
  return new Promise((resolve, reject) => {
    const proc = spawn(binary[0]!, [...binary.slice(1), ...args], {
      env,
      stdio: ["ignore", "pipe", "pipe"],
    });
    const outChunks: Buffer[] = [];
    const errChunks: Buffer[] = [];
    let outBytes = 0;
    let errBytes = 0;
    proc.stdout?.on("data", (chunk: Buffer) => {
      if (outBytes < 4096) {
        outChunks.push(chunk.subarray(0, 4096 - outBytes));
        outBytes += chunk.length;
      }
    });
    proc.stderr?.on("data", (chunk: Buffer) => {
      if (errBytes < 4096) {
        errChunks.push(chunk.subarray(0, 4096 - errBytes));
        errBytes += chunk.length;
      }
    });
    const timer = setTimeout(() => {
      try { proc.kill("SIGTERM"); } catch { /* already exited */ }
      // Timeout may have fired after the LS accepted the message: never retry.
      reject(new AgyError(124, `agy agentapi timed out after ${timeoutMs}ms`, false));
    }, timeoutMs);
    proc.once("error", (err) => {
      clearTimeout(timer);
      reject(err);
    });
    proc.once("exit", (code, signal) => {
      clearTimeout(timer);
      resolve({
        status: code ?? (signal ? 128 : 1),
        stdout: Buffer.concat(outChunks).toString("utf8").trim(),
        stderr: Buffer.concat(errChunks).toString("utf8").trim(),
      });
    });
  });
}

function formatAgyErrorDetail(res: { status: number; stderr: string; stdout?: string }): string {
  if (res.stderr) return res.stderr;
  if (res.stdout) {
    try {
      const parsed = JSON.parse(res.stdout) as { error?: unknown };
      if (typeof parsed.error === "string" && parsed.error.trim()) return parsed.error.trim();
    } catch { /* not JSON */ }
    return res.stdout;
  }
  return `agy agentapi send-message exited ${res.status}`;
}

export class Agy {
  readonly #binary: string[];
  readonly #log: (s: string, ok?: boolean) => void;
  readonly #baseEnv: NodeJS.ProcessEnv;
  readonly #exec: AgyExec;
  readonly #spillDir?: string;
  readonly #hold: AgyHoldOptions;
  #bound?: AgyBinding;
  // The conversation whose bootstrap turn has gone idle, and the wait for it.
  #open?: string;
  #waiting?: { conversationId: string; done: Promise<void> };
  #abort = new AbortController();

  constructor(
    binary: string[],
    log: (s: string, ok?: boolean) => void,
    baseEnv: NodeJS.ProcessEnv = process.env,
    exec: AgyExec = defaultExec,
    spillDir?: string,
    hold: AgyHoldOptions = {},
  ) {
    this.#hold = hold;
    this.#binary = binary;
    this.#log = log;
    this.#baseEnv = baseEnv;
    this.#exec = exec;
    this.#spillDir = spillDir;
  }

  bind(info: AgyBinding): void {
    const valid = validateAgyBinding(info);
    this.#bound = valid;
    this.#log(`agy: bound conversation ${valid.conversationId} on ${valid.lsAddress}`, true);
  }

  get bound(): AgyBinding | undefined {
    return this.#bound;
  }

  get session(): string | undefined {
    return this.#bound?.conversationId;
  }

  stop(): void {
    this.#bound = undefined;
    this.#abort.abort();
  }

  /** The bound conversation's run state, such as RUN_STATE_RUNNING or RUN_STATE_IDLE. */
  async runState(timeoutMs = 3000): Promise<string | undefined> {
    const conv = await this.#rpc<{ state?: { runState?: string } }>("GetConversation", {
      conversationId: this.#bound?.conversationId,
    }, timeoutMs);
    return conv?.state?.runState;
  }

  // Resolves once the bound conversation's bootstrap turn is idle. Only a push that arrives before then waits;
  // after it, the conversation stays open and every push goes straight through. The wait ends early, with one
  // warning, when the state cannot be read or the hold cap passes; it ends at once when the session stops.
  #ready(conversationId: string): Promise<void> {
    if (this.#open === conversationId) return Promise.resolve();
    if (this.#waiting?.conversationId === conversationId) return this.#waiting.done;
    const done = this.#waitIdle(conversationId).finally(() => {
      if (this.#waiting?.conversationId === conversationId) this.#waiting = undefined;
    });
    this.#waiting = { conversationId, done };
    return done;
  }

  async #waitIdle(conversationId: string): Promise<void> {
    const o = this.#hold;
    const state = o.runState ?? (() => this.runState());
    const warn = o.warn ?? ((s: string) => this.#log(s));
    const sleep = o.sleep ?? abortableSleep;
    const now = o.now ?? Date.now;
    const holdMs = o.holdMs ?? AGY_BOOTSTRAP_HOLD_MS;
    const polls = o.pollMs ?? AGY_BOOTSTRAP_POLL_MS;
    const signal = this.#abort.signal;
    const deadline = now() + holdMs;
    let odd = false, last: string | undefined;
    for (let i = 0; ; i++) {
      if (signal.aborted) throw new AgyError(0, "agy: the session is stopping", true);
      let run: string | undefined;
      try {
        run = await state();
      } catch (err) {
        warn(`agy: cannot read whether the first turn is still running (${err instanceof Error ? err.message : err}); delivering bus messages now`);
        break;
      }
      last = run;
      if (run === IDLE) break;
      if (!BUSY.has(run ?? "") && !odd) {
        odd = true;
        warn(`agy: the first turn reports ${run ? `an unknown run state ${run}` : "no run state"}; holding bus messages as if it were running, for at most ${Math.round(holdMs / 1000)}s`);
      }
      const left = deadline - now();
      if (left <= 0) {
        const where = BUSY.has(last ?? "") ? "is still running" : "has not reported idle";
        warn(`agy: the first turn ${where} after ${Math.round(holdMs / 1000)}s; delivering bus messages now, and the session may have no bus tools until its next turn`);
        break;
      }
      await sleep(Math.min(polls[Math.min(i, polls.length - 1)]!, left), signal);
    }
    if (signal.aborted) throw new AgyError(0, "agy: the session is stopping", true);
    if (this.#bound?.conversationId === conversationId) this.#open = conversationId;
  }

  #preparePayload(text: string, id: string): string {
    const bytes = Buffer.byteLength(text, "utf8");
    if (bytes <= AGY_MAX_ARG_BYTES) return text;
    const dir = this.#spillDir || join(tmpdir(), "agent-bus-agy");
    mkdirSync(dir, { recursive: true, mode: 0o700 });
    const safeId = id.replace(/[^a-zA-Z0-9._-]/g, "_").slice(0, 48) || "msg";
    const filePath = join(dir, `msg-${safeId}-${randomUUID().slice(0, 8)}.txt`);
    writeFileSync(filePath, text, { mode: 0o600 });
    const lines = text.split("\n");
    const head = lines[0]?.trim() || "";
    const tail = lines.length > 1 ? lines[lines.length - 1]?.trim() || "" : "";
    const parts = [
      head,
      `Message body (${bytes} bytes) exceeds CLI argument limit; read the full message from: ${filePath}`,
      tail && tail !== head ? tail : "",
    ].filter(Boolean);
    return parts.join("\n\n");
  }

  async deliver(text: string, id: string, title = "agent-bus message", timeoutMs = 15_000): Promise<void> {
    const held = this.#bound;
    if (!held) throw new AgyError(0, "agy: no session bound yet", true);
    await this.#ready(held.conversationId);
    // The binding is read again after the hold: a rebind during it would send this into a conversation it was
    // not held for, so the push gets it back to deliver again (a stop leaves no binding, the same way).
    const b = this.#bound;
    if (b?.conversationId !== held.conversationId) {
      throw new AgyError(0, `agy: the session was ${b ? "bound to another conversation" : "unbound"} while this message waited`, true);
    }
    const payload = this.#preparePayload(text, id);
    const env: NodeJS.ProcessEnv = {
      ...this.#baseEnv,
      ANTIGRAVITY_LS_ADDRESS: b.lsAddress,
      ANTIGRAVITY_CSRF_TOKEN: b.csrfToken,
    };
    const res = await this.#exec(
      this.#binary,
      ["agentapi", "send-message", `--title=${title}`, "--", b.conversationId, payload],
      env,
      timeoutMs,
    );
    if (res.status !== 0) {
      const detail = formatAgyErrorDetail(res);
      throw new AgyError(res.status, detail, PRE_ACCEPT_TRANSIENT.test(detail));
    }
  }

  async title(timeoutMs = 3000): Promise<string | undefined> {
    const b = this.#bound;
    if (!b) return undefined;
    const conv = await this.#rpc<{ annotations?: { title?: string } }>("GetConversation", {
      conversationId: b.conversationId,
    }, timeoutMs);
    const t = conv?.annotations?.title?.trim();
    return t || undefined;
  }

  async rename(title: string, timeoutMs = 5000): Promise<void> {
    const b = this.#bound;
    if (!b) throw new Error("agy: no session bound yet");
    await this.#rpc("UpdateConversation", {
      conversationId: b.conversationId,
      annotations: { title },
    }, timeoutMs);
  }

  async #rpc<T = unknown>(method: string, body: Record<string, unknown>, timeoutMs: number): Promise<T> {
    const b = this.#bound;
    if (!b) throw new Error("agy: no session bound yet");
    const res = await fetch(`http://${b.lsAddress}/product.v1.ConversationService/${method}`, {
      method: "POST",
      headers: {
        "Content-Type": "application/json",
        "Connect-Protocol-Version": "1",
        "x-antigravity-csrf-token": b.csrfToken,
      },
      body: JSON.stringify(body),
      signal: AbortSignal.timeout(timeoutMs),
    });
    if (!res.ok) {
      const detail = (await res.text().catch(() => "")).trim().slice(0, 200);
      throw new AgyError(res.status, `agy ${method}: ${res.status}${detail ? ` ${detail}` : ""}`);
    }
    return await res.json() as T;
  }
}
