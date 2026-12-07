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

import { spawn } from "node:child_process";

export type AgyBinding = {
  conversationId: string;
  lsAddress: string;
  csrfToken: string;
};

const UUID = /^[0-9a-f-]{36}$/i;
const LOOPBACK = /^(?:localhost|127\.0\.0\.1):(\d{1,5})$/;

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
  constructor(readonly status: number, message: string) {
    super(message);
  }
}

export type AgyExec = (binary: string[], args: string[], env: NodeJS.ProcessEnv, timeoutMs: number) => Promise<{ status: number; stderr: string }>;

function defaultExec(binary: string[], args: string[], env: NodeJS.ProcessEnv, timeoutMs: number): Promise<{ status: number; stderr: string }> {
  return new Promise((resolve, reject) => {
    const proc = spawn(binary[0]!, [...binary.slice(1), ...args], {
      env,
      stdio: ["ignore", "ignore", "pipe"],
    });
    const chunks: Buffer[] = [];
    let bytes = 0;
    proc.stderr?.on("data", (chunk: Buffer) => {
      if (bytes < 4096) {
        chunks.push(chunk.subarray(0, 4096 - bytes));
        bytes += chunk.length;
      }
    });
    const timer = setTimeout(() => {
      try { proc.kill("SIGTERM"); } catch { /* already exited */ }
      reject(new Error(`agy agentapi timed out after ${timeoutMs}ms`));
    }, timeoutMs);
    proc.once("error", (err) => {
      clearTimeout(timer);
      reject(err);
    });
    proc.once("exit", (code, signal) => {
      clearTimeout(timer);
      resolve({
        status: code ?? (signal ? 128 : 1),
        stderr: Buffer.concat(chunks).toString("utf8").trim(),
      });
    });
  });
}

export class Agy {
  readonly #binary: string[];
  readonly #log: (s: string, ok?: boolean) => void;
  readonly #baseEnv: NodeJS.ProcessEnv;
  readonly #exec: AgyExec;
  #bound?: AgyBinding;

  constructor(
    binary: string[],
    log: (s: string, ok?: boolean) => void,
    baseEnv: NodeJS.ProcessEnv = process.env,
    exec: AgyExec = defaultExec,
  ) {
    this.#binary = binary;
    this.#log = log;
    this.#baseEnv = baseEnv;
    this.#exec = exec;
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
  }

  async deliver(text: string, _id: string, title = "agent-bus message", timeoutMs = 15_000): Promise<void> {
    const b = this.#bound;
    if (!b) throw new Error("agy: no session bound yet");
    const env: NodeJS.ProcessEnv = {
      ...this.#baseEnv,
      ANTIGRAVITY_LS_ADDRESS: b.lsAddress,
      ANTIGRAVITY_CSRF_TOKEN: b.csrfToken,
    };
    const res = await this.#exec(
      this.#binary,
      ["agentapi", "send-message", `--title=${title}`, b.conversationId, text],
      env,
      timeoutMs,
    );
    if (res.status !== 0) {
      throw new AgyError(res.status, res.stderr || `agy agentapi send-message exited ${res.status}`);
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
