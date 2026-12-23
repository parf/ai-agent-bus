// One request to a Nextcloud server's Talk API (docs/agents/talk.md#limits-and-errors).
//
// The address comes from Configuration and the login from the record's Secret, never from the
// process environment, which is the runner's. The login travels in a header, so no error carries a
// header, a body or an address: a refusal is named by its status alone. A redirect is never
// followed, since that would hand the login to whatever it names.
//
// Every call stays inside one absolute deadline. A write is sent once, and once more only after a
// 429 that says how long to wait; a read is asked again once after a 5xx.
import { setTimeout as sleep } from "node:timers/promises";
import { assertTestLoopback } from "../shared/test-network.ts";

export type Login = { server: string; user: string; password: string };
/** An HTTP answer. `data` is Talk's own payload; undefined with a 2xx means it was not Talk's. */
export type Answer = { status: number; data?: any; given?: string; stamp?: string; retryAfter?: number; maintenance?: boolean };
export type Request = { method: "GET" | "POST"; path: string; params?: Record<string, string | number>; waitS?: number };

export const chatPath = (token: string) => `/ocs/v2.php/apps/spreed/api/v1/chat/${encodeURIComponent(token)}`;
export const roomPath = "/ocs/v2.php/apps/spreed/api/v4/room";
export const mePath = "/ocs/v2.php/cloud/user";
export const capabilitiesPath = "/ocs/v2.php/cloud/capabilities";

/** The caller stopped waiting: nothing more is begun on their behalf. */
export class DeadlinePassed extends Error {
  constructor() { super("the caller's deadline passed"); this.name = "DeadlinePassed"; }
}
/** No HTTP answer came. `reached` is whether the request may have arrived all the same. */
export class NoAnswer extends Error {
  constructor(readonly code: string, readonly reached: boolean) { super(`the server did not answer${code ? ` (${code})` : ""}`); this.name = "NoAnswer"; }
}
/** The server refused this very login a moment ago. */
export class LoginRefused extends Error {
  constructor() {
    super("the server refused the login (401); check TALK_USER and TALK_APP_PASSWORD in the Secret. The same login is tried again after a while, a changed one at once");
    this.name = "LoginRefused";
  }
}
/** The agent is stopping. */
export class Stopped extends Error {
  constructor() { super("stopping"); this.name = "Stopped"; }
}

const attemptMs = 15_000;
const longestRetryAfterS = 30;
// Failures before anything was sent: no connection, no such host, or a certificate not trusted here.
const neverSent = /^(ConnectionRefused|FailedToOpenSocket|ECONNREFUSED|ENOTFOUND|EAI_AGAIN|EHOSTUNREACH|ENETUNREACH)$|CERT|SIGNATURE|TLS/;

/** Talk answers `{"ocs":{"meta":…,"data":…}}`; anything else is not Talk's and has no data. */
function payload(text: string): any {
  try { return JSON.parse(text)?.ocs?.data; } catch { return undefined; }
}
const digits = (v: string | null): string | undefined => (v !== null && /^\d{1,19}$/.test(v) ? v : undefined);

async function attempt(login: Login, r: Request, deadline: number, signal?: AbortSignal): Promise<Answer> {
  if (signal?.aborted) throw new Stopped();
  const left = deadline - Date.now();
  if (left <= 0) throw new DeadlinePassed();
  assertTestLoopback(login.server);
  const params = new URLSearchParams(Object.entries(r.params ?? {}).map(([k, v]) => [k, String(v)]));
  const limit = AbortSignal.timeout(Math.min(left, attemptMs + (r.waitS ?? 0) * 1000));
  try {
    const response = await fetch(`${login.server}${r.path}${r.method === "GET" && params.size ? `?${params}` : ""}`, {
      method: r.method,
      redirect: "manual",
      headers: { "OCS-APIRequest": "true", accept: "application/json", authorization: `Basic ${Buffer.from(`${login.user}:${login.password}`).toString("base64")}` },
      ...(r.method === "GET" ? {} : { body: params }),
      signal: signal ? AbortSignal.any([signal, limit]) : limit,
    });
    const text = await response.text();
    const after = Number(response.headers.get("retry-after") ?? NaN);
    return {
      status: response.status,
      data: payload(text),
      given: digits(response.headers.get("x-chat-last-given")),
      stamp: digits(response.headers.get("x-nextcloud-talk-modified-before")),
      ...(Number.isFinite(after) && after >= 0 ? { retryAfter: after } : {}),
      ...(response.headers.get("x-nextcloud-maintenance-mode") === "1" ? { maintenance: true } : {}),
    };
  } catch (e) {
    if (signal?.aborted) throw new Stopped();
    // The error's own text can name the address; its code never does.
    const raw = (e as { code?: unknown })?.code;
    const code = typeof raw === "string" && /^[A-Za-z_]{1,60}$/.test(raw) ? raw : "";
    throw new NoAnswer(code, !neverSent.test(code));
  }
}

/** One call under the policy above. HTTP refusals are answers; only a missing answer throws. */
export async function talkCall(login: Login, r: Request, deadline = Date.now() + 60_000, signal?: AbortSignal): Promise<Answer> {
  const first = await attempt(login, r, deadline, signal);
  if (first.status === 429 && first.retryAfter !== undefined && first.retryAfter <= longestRetryAfterS && Date.now() + first.retryAfter * 1000 < deadline) {
    try { await sleep(first.retryAfter * 1000, undefined, { signal }); } catch { throw new Stopped(); }
    return attempt(login, r, deadline, signal);
  }
  if (first.status >= 500 && !first.maintenance && r.method === "GET") {
    try { return await attempt(login, r, deadline, signal); } catch (e) { if (e instanceof Stopped) throw e; return first; }
  }
  return first;
}

const firstRefusalMs = 60_000, longestRefusalMs = 30 * 60_000;
/** The calls of one agent. After a 401 the same login rests, longer each time: Nextcloud slows down and
 *  then blocks an address that keeps failing, and with it everybody else behind that address. */
export class Talk {
  private refused?: { login: Login; until: number; restMs: number };
  constructor(private readonly restMs = firstRefusalMs) {}
  async call(login: Login, r: Request, deadline?: number, signal?: AbortSignal): Promise<Answer> {
    const before = this.refused && sameLogin(this.refused.login, login) ? this.refused : undefined;
    if (before && Date.now() < before.until) throw new LoginRefused();
    const a = await talkCall(login, r, deadline, signal);
    if (a.status === 401) {
      // Only a try after the rest makes the next one longer; a request begun before it, and refused late,
      // leaves the rest as it is.
      const restMs = before ? Math.min(before.restMs * 2, longestRefusalMs) : this.restMs;
      if (!this.refused || Date.now() >= this.refused.until || !sameLogin(this.refused.login, login)) this.refused = { login, until: Date.now() + restMs, restMs };
      throw new LoginRefused();
    }
    if (before) this.refused = undefined;
    return a;
  }
}
export const sameLogin = (a: Login, b: Login): boolean => a.server === b.server && a.user === b.user && a.password === b.password;

export const noTalk = "Nextcloud Talk is not there for the account; install it on the server, or allow the account to use it";
/** The same for the list of conversations: only a server or an account without Talk has none. */
export const whyNoList = (a: Answer): string => (a.status === 403 || a.status === 404 ? noTalk : whyNot(a));
/** Why an answer is no success, in one line for a person: what the status means here and what to do. */
export function whyNot(a: Answer, where = "that conversation"): string {
  if (a.status >= 200 && a.status < 300) return "the server's answer was not Nextcloud Talk's; check server in the Configuration";
  if (a.status >= 300 && a.status < 400) return `the server redirects elsewhere (${a.status}); set server in the Configuration to the address it redirects to`;
  if (a.status === 403) return `the account may not do that in ${where} (403)`;
  if (a.status === 404) return `the account is not in ${where} (404)`;
  if (a.status === 412) return `the lobby of ${where} is closed to the account (412)`;
  if (a.status === 413) return "the message is too long for this server (413)";
  if (a.status === 429) return "the server limits requests now (429); try again later";
  if (a.maintenance) return "the server is in maintenance mode (503)";
  return a.status >= 500 ? `the server failed (${a.status})` : `the server refused the request (${a.status})`;
}
