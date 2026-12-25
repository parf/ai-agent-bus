// One request to a Nextcloud server's Talk API (docs/agents/nc-talk.md#limits-and-errors).
//
// The address comes from Configuration and the login from the record's Secret, never from the
// process environment, which is the runner's. The login travels in a header, so no error carries a
// header, a body or an address: a refusal is named by its status alone. A redirect is never
// followed, since that would hand the login to whatever it names.
//
// Every call stays inside one absolute deadline. A write is sent once, and once more only after a
// 429 that says how long to wait; a read is asked again once after a 5xx, unless it tries a login.
import { setTimeout as sleep } from "node:timers/promises";
import { VERSION } from "../../clients/typescript/src/index.js";
import { assertTestLoopback } from "../shared/test-network.ts";

/** Where to ask and as whom, and the SHA-256 of the whole Secret: by it the agent knows that the Secret changed. */
export type Login = { server: string; user: string; password: string; secret_sha: string };
/** An HTTP answer. `data` is Talk's own payload; undefined with a 2xx means it was not Talk's. */
export type Answer = { status: number; data?: any; given?: string; stamp?: string; retryAfter?: number; maintenance?: boolean };
export type Request = { method: "GET" | "POST" | "PUT" | "DELETE"; path: string; params?: Record<string, string | number>; waitS?: number };

export const chatPath = (token: string) => `/ocs/v2.php/apps/spreed/api/v1/chat/${encodeURIComponent(token)}`;
export const messagePath = (token: string, id: string) => `${chatPath(token)}/${id}`;
export const reactionPath = (token: string, id: string) => `/ocs/v2.php/apps/spreed/api/v1/reaction/${encodeURIComponent(token)}/${id}`;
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
/** The server refused this very login. After the `last` time it is not tried again. */
export class LoginRefused extends Error {
  constructor(readonly at: number, readonly last: boolean) {
    super(`the server refused the login (401) at ${new Date(at).toISOString().slice(0, 16).replace("T", " ")} UTC; ${last
      ? "check TALK_USER and create a new app password. It is not tried again until the Secret or server changes"
      : "check TALK_USER and TALK_APP_PASSWORD in the Secret. It is tried once more after a minute"}`);
    this.name = "LoginRefused";
  }
}
/** A refusal as it is stored for the time after a restart: of which Secret and where, with nothing of the login. */
export type Refusal = { secret_sha: string; server: string; at: number; last: boolean };
/** … as it is found there; undefined when that is none. */
export const readRefusal = (x: any): Refusal | undefined =>
  typeof x?.secret_sha === "string" && typeof x.server === "string" && typeof x.at === "number" && !Number.isNaN(new Date(x.at).getTime()) && typeof x.last === "boolean"
    ? { secret_sha: x.secret_sha, server: x.server, at: x.at, last: x.last } : undefined;
/** The agent is stopping. */
export class Stopped extends Error {
  constructor() { super("stopping"); this.name = "Stopped"; }
}

/** The name an administrator finds in the server's logs, with the version of the bus the agent was built with. */
const userAgent = `agent-bus-nc-talk/${VERSION}`;
// answer: for so long an answer is waited for. pause: for so long at most after a 429, before the second try.
// reread: whether a read is asked again after a 5xx.
const usual = { answerMs: 15_000, pauseMs: 30_000, reread: true };
// Failures before anything was sent: no connection, no such host, or a certificate not trusted here.
const neverSent = /^(ConnectionRefused|FailedToOpenSocket|ECONNREFUSED|ENOTFOUND|EAI_AGAIN|EHOSTUNREACH|ENETUNREACH)$|CERT|SIGNATURE|TLS/;

/** Talk answers `{"ocs":{"meta":…,"data":…}}`; anything else is not Talk's and has no data. */
function payload(text: string): any {
  try { return JSON.parse(text)?.ocs?.data; } catch { return undefined; }
}
const digits = (v: string | null): string | undefined => (v !== null && /^\d{1,19}$/.test(v) ? v : undefined);

async function attempt(login: Login, r: Request, deadline: number, signal: AbortSignal | undefined, answerMs: number): Promise<Answer> {
  if (signal?.aborted) throw new Stopped();
  const left = deadline - Date.now();
  if (left <= 0) throw new DeadlinePassed();
  assertTestLoopback(login.server);
  const params = new URLSearchParams(Object.entries(r.params ?? {}).map(([k, v]) => [k, String(v)]));
  const limit = AbortSignal.timeout(Math.min(left, answerMs + (r.waitS ?? 0) * 1000));
  try {
    const response = await fetch(`${login.server}${r.path}${r.method === "GET" && params.size ? `?${params}` : ""}`, {
      method: r.method,
      redirect: "manual",
      headers: { "OCS-APIRequest": "true", accept: "application/json", "user-agent": userAgent, authorization: `Basic ${Buffer.from(`${login.user}:${login.password}`).toString("base64")}` },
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
export async function talkCall(login: Login, r: Request, deadline = Date.now() + 60_000, signal?: AbortSignal, { answerMs, pauseMs, reread } = usual): Promise<Answer> {
  const ask = () => attempt(login, r, deadline, signal, answerMs), first = await ask(), after = (first.retryAfter ?? Infinity) * 1000;
  if (first.status === 429 && after <= pauseMs && Date.now() + after < deadline) {
    try { await sleep(after, undefined, { signal }); } catch { throw new Stopped(); }
    return ask();
  }
  if (reread && first.status >= 500 && !first.maintenance && r.method === "GET") {
    try { return await ask(); } catch (e) { if (e instanceof Stopped) throw e; return first; }
  }
  return first;
}

/** The account's own page, which only an accepted login is given. */
export const signedIn = (a: Answer): boolean => a.status === 200 && typeof a.data?.id === "string" && a.data.id !== "";

type Same = { server: string; secret_sha: string };
export const sameLogin = (a: Same, b: Same): boolean => a.server === b.server && a.secret_sha === b.secret_sha;
/** What comes of `work`, or that no answer came in time; `work` goes on then. */
async function within<T>(work: Promise<T>, ms: number): Promise<T> {
  let late: ReturnType<typeof setTimeout> | undefined;
  try { return await Promise.race([work, new Promise<never>((_, fail) => { late = setTimeout(() => fail(new NoAnswer("", false)), ms); })]); }
  finally { clearTimeout(late); }
}

// again: between the two tries of a refused login. delay: for so long at most Nextcloud up to 31 holds back what it
// says to a login after refusals from the same address, and whoever does not hear that it is refused tries on.
export type LoginTiming = { againMs: number; answerMs: number; delayMs: number };
const usualLogin: LoginTiming = { againMs: 60_000, answerMs: usual.answerMs, delayMs: 25_000 };
/** The calls of one agent. Nextcloud counts every refused login against the whole address, and with it against
 *  everybody else behind that address. So one request alone tries a new login, for everybody who waits. A
 *  refused one is tried once more after a minute, and then, over a restart as well (`refusal`), no more until the
 *  Secret or the server changes. That makes a new login, which is another object (./nc-talk.ts login). Only the last
 *  refusal is kept, so a Secret from before is a new one too. */
export class Talk {
  /** The refusal that stands for the login tried last. The receiver stores it, and gives it back at the start. */
  refusal?: Refusal;
  private readonly accepted = new WeakSet<Login>();
  private readonly refused = new WeakMap<Login, LoginRefused>();
  private readonly trying = new WeakMap<Login, Promise<Answer>>();
  private tried?: Login;
  private readonly timing: LoginTiming;
  /** `store` is called when there is another `refusal`, or none any more; it ends when that is stored, and never
   *  fails. */
  constructor(private readonly stop?: AbortSignal, private readonly store: () => Promise<void> = async () => {}, timing: Partial<LoginTiming> = {}) { this.timing = { ...usualLogin, ...timing }; }

  async call(login: Login, r: Request, deadline?: number, signal?: AbortSignal): Promise<Answer> {
    if (!this.accepted.has(login)) {
      let trying = this.trying.get(login);
      if (!trying) this.trying.set(login, trying = this.try(login).finally(() => this.trying.delete(login)));
      const a = await within(trying, this.timing.answerMs);
      // A server that fails now would fail this request as well, so it is not sent.
      if (r.path === mePath || !signedIn(a)) return a;
    }
    let a: Answer;
    try { a = await talkCall(login, r, deadline, signal, { ...usual, answerMs: this.timing.answerMs }); }
    catch (e) {
      // It can be a refusal that comes later than an answer is waited for, so the login is asked about again.
      if (e instanceof NoAnswer) this.accepted.delete(login);
      throw e;
    }
    if (a.status !== 401) return a;
    // Several requests can be under way when the login ends; the first refusal begins the minute.
    this.accepted.delete(login);
    throw this.refused.get(login) ?? this.refuse(login, false);
  }

  private async try(login: Login): Promise<Answer> {
    const { againMs, answerMs, delayMs } = this.timing;
    if (!this.refused.has(login) && this.refusal && sameLogin(this.refusal, login)) this.refused.set(login, new LoginRefused(this.refusal.at, this.refusal.last));
    const before = this.refused.get(login);
    // The clock can have been set back since a stored refusal.
    if (before && (before.last || Math.abs(Date.now() - before.at) < againMs)) throw before;
    this.tried = login;
    // An agent that ends during the second try does not hear a refusal. So it counts as the last one before it is
    // sent, and nothing is sent until the bus has stored that.
    if (before) try { await within(this.stands(login, { at: before.at, last: true }), answerMs / 2); } catch { throw before; }
    let a: Answer;
    // After a 429 it is asked again, when those who wait are still there then. Not after a 5xx: what stands in
    // front of the server says that as well, while the server holds back a refusal.
    try { a = await talkCall(login, { method: "GET", path: mePath, waitS: delayMs / 1000 }, Date.now() + 2 * answerMs + delayMs, this.stop, { answerMs, pauseMs: answerMs / 2, reread: false }); }
    catch (e) {
      if (before && !(e instanceof Stopped)) void this.stands(login, before);
      // What those who wait wanted to send was not sent.
      throw e instanceof NoAnswer ? new NoAnswer(e.code, false) : e;
    }
    if (a.status === 401) throw this.refuse(login, before !== undefined);
    if (signedIn(a)) { this.accepted.add(login); this.refused.delete(login); void this.stands(login); }
    else if (before) void this.stands(login, before);
    return a;
  }

  private refuse(login: Login, last: boolean): LoginRefused {
    const refused = new LoginRefused(Date.now(), last);
    this.refused.set(login, refused); void this.stands(login, refused);
    return refused;
  }
  /** What stands for a login now; ends when it is stored. An older login can still be answered after a changed one
   *  was tried. */
  private async stands(login: Login, refused?: Pick<LoginRefused, "at" | "last">): Promise<void> {
    if (login !== this.tried || (!refused && !this.refusal)) return;
    this.refusal = refused && { secret_sha: login.secret_sha, server: login.server, at: refused.at, last: refused.last };
    await this.store();
  }
}

export const noTalk = "Nextcloud Talk is not there for the account; install it on the server, or allow the account to use it";
/** The same for the list of conversations: only a server or an account without Talk has none. */
export const whyNoList = (a: Answer): string => (a.status === 403 || a.status === 404 ? noTalk : whyNot(a));
/** Why the list came without the time it was made: from the server's capabilities, or from why they could not be
 *  read. Talk says that time in a header since 16, and its version in the capabilities since 15. */
export function whyNoStamp(a: Answer | string): string {
  const header = "the header X-Nextcloud-Talk-Modified-Before";
  if (typeof a === "string" || a.status !== 200)
    return `the list lacks ${header}, and Talk's version could not be read: ${typeof a === "string" ? a : `the server answered ${a.status}`}`;
  const version = Number(/^\d{1,4}(?=\.)/.exec(String(a.data?.capabilities?.spreed?.version))?.[0]);
  return version >= 16 ? `something in front of the server removes ${header}, which its Talk ${version} sends`
    : version > 0 ? `the server's Talk ${version} is too old: 16 or later is needed`
    : "the server's Talk is too old (16 or later is needed), or something in front of the server removes its headers";
}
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
