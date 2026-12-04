// The one way the face reaches the daemon. A refusal carries the daemon's own
// sentence; a transport failure never carries its text anywhere a visitor
// sees, because that text names the socket or the address.

import { pathOf } from "./capability-list.ts";

// Every answer is parsed with `exact`: an integer past 2^53 arrives as its
// digit string, not a rounded number, so code reading a daemon number that
// may be that large must treat it as text.
export class Refusal extends Error {
  constructor(readonly status: number, readonly detail: string) { super(`${status} ${detail}`); }
}
export class Unreachable extends Error {
  constructor(readonly cause: unknown) { super("the daemon did not answer"); }
}

export type CallOptions = {
  raw?: boolean;
  bodyJSON?: string;
  cred?: string;                          // a typed token or a session id
  query?: Record<string, string | undefined>;
  body?: unknown;
  headers?: Record<string, string>;
  timeoutMs?: number;
  signal?: AbortSignal;
};

export class Daemon {
  constructor(readonly addr: string) {}

  async call<T = any>(method: string, path: string, o: CallOptions = {}): Promise<T> {
    const q = new URLSearchParams();
    for (const [k, v] of Object.entries(o.query ?? {})) if (v != null) q.set(k, v);
    const qs = q.size ? `?${q}` : "";
    const headers: Record<string, string> = { ...(o.headers ?? {}) };
    if (o.cred) headers["X-Agent-Bus-Token"] = o.cred;
    let body: string | undefined;
    if (o.body !== undefined) { body = JSON.stringify(o.body); headers["Content-Type"] = "application/json"; }
    if (o.bodyJSON !== undefined) { body = o.bodyJSON; headers["Content-Type"] = "application/json"; }
    const socket = !/^https?:\/\//.test(this.addr);
    const url = socket ? `http://unix${path}${qs}` : `${this.addr.replace(/\/$/, "")}${path}${qs}`;
    const timeout = AbortSignal.timeout(o.timeoutMs ?? 120_000);
    let res: Response;
    try {
      res = await fetch(url, {
        // No daemon route answers a redirect, and following one would carry
        // the caller's token to wherever it points: a 3xx is the refusal.
        method, headers, body, redirect: "manual",
        signal: o.signal ? AbortSignal.any([timeout, o.signal]) : timeout,
        ...(socket ? { unix: this.addr } : {}),
      } as RequestInit);
    } catch (e) {
      if (!o.signal?.aborted) console.error(`daemon ${method} ${path}: ${e}`);
      throw new Unreachable(e);
    }
    const text = await res.text();
    if (!res.ok) {
      let detail = text.trim();
      try { const j = JSON.parse(text); if (typeof j?.error === "string") detail = j.error; } catch {}
      throw new Refusal(res.status, detail);
    }
    if (o.raw) return text as T;
    if (!text) return undefined as T;
    try { return JSON.parse(text, exact) as T; } catch { return text as T; }
  }
}

/** A key-value int reaches ±2^62, past what a JS number holds exactly: an
 *  integer that does not fit is kept as its digits, never rounded. */
function exact(_key: string, v: unknown, ctx?: { source?: string }): unknown {
  return typeof v === "number" && !Number.isSafeInteger(v) && ctx?.source && /^-?\d+$/.test(ctx.source) ? ctx.source : v;
}

/** Why the face must not serve from this daemon address, or undefined. Every
 *  visitor's request carries that visitor's own session; an account socket
 *  answers as its account whatever is sent (docs/02-access.md#local-socket),
 *  so a daemon that answers a request with no credential would lend that
 *  account to every visitor. Only that answer refuses: a daemon not up yet is
 *  asked again by each request, as before. */
export async function accountSocketRefusal(daemon: Daemon): Promise<string | undefined> {
  try {
    await daemon.call("GET", pathOf("node.status"), { timeoutMs: 5000 });
  } catch (e) {
    return undefined; // a 401 is a token-taking daemon; anything else is not proof either way
  }
  return `the daemon at ${daemon.addr} answers without a token, as an account socket does; it would lend that account's rights to every visitor. Use the shared socket`;
}
