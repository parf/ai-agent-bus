import { checkProtocol } from "./protocol.ts";
import { fencedInput, fencedOutput } from "./bigfile-fence.ts";
import { PIN_ENV, pinnedCertificate } from "./pin.ts";
import os from "node:os";
import {createHash} from "node:crypto";
import {open,mkdtemp,rename,rm,stat} from "node:fs/promises";
import {dirname,join} from "node:path";
import { realpathSync, statSync } from "node:fs";

export const ownerACL = "@owner";
export function runtimeTags(runtime?: string): string[] {
  return runtime && ["claude","codex","opencode","agy"].includes(runtime) ? ["ai-cli", runtime] : [];
}

// ab-* identities always admit the Owner's other Agents. Keep
// explicit grants an owner already added; registration is a merge, not a
// reason to erase them on launcher restart or rename.
export function withOwnerACL(allow: string[] | undefined): string[] {
  return [...new Set([...(allow ?? []), ownerACL])];
}

// The daemon, as seen from TypeScript. Every call carries a token and nothing
// else, as any other client does — docs/02-access.md#what-a-call-carries.
// HTTP+JSON over a unix socket or loopback TCP: bun's fetch speaks both.

export type Envelope = {
  message_id: string;
  from: string;
  to: string;
  topic?: string;
  tag?: string;
  body: string;
  /** What the sender holds toward the record it addressed, worked out by the daemon (Plans/R1.0-Release/roles.md#roles-are-for-agents). */
  roles?: string[];
  at: string;
  // A receipt is an ordinary message that says "got it" or "finished", not
  // an answer — a face that cannot tell the two apart hands a model an empty
  // body and leaves the real answer queued
  // (docs/04-messaging.md#receipts).
  receipt?: "ack" | "done";
  re?: string;
  // An ask is about the receiver itself, with no body: help for what it can
  // do, mcp for its tools (docs/constitution.md#agent-self-description).
  ask?: "help" | "help-config" | "help-secret" | "help-json" | "image" | "mcp" | "status";
  reply_to?: { name: string; topic?: string; tag?: string };
  /** When the sender stops waiting for an answer (docs/04-messaging.md#request-and-reply). */
  deadline?: string;
};

export type SendResult = Envelope & { readers?: number };

// A 📚 card's MCP descriptor (docs/03-records-resource.md#what-a-resource-is).
export type ResourceCard = { uri: string; template?: boolean; name?: string; title?: string; mimeType?: string;
  size?: number; icons?: unknown[]; annotations?: Record<string, unknown>; source?: string };

export type Record_ = { name: string; kind: string; addr?: string; descr?: string; owner: string;
  status?: string; // active, or declared down or retired (Plans/R1.2/records.md#down-and-retired)
  script?: string; // what agent-bus run serves an agent with (docs/06-dedicated-runner.md#script-agents)
  resource?: ResourceCard;
  maintainers?: string[];
  // Who may see and use it. A listing already leaves out what its caller may
  // not, so this is what a record says about itself, not a filter to apply
  // here (docs/02-access.md#acl).
  allow?: string[];
  // Personal records admit only their owner's cohort (docs/03-records.md#personal-and-shared).
  tags?: string[];
  // How to call it, and whether anything is actually serving it. A registry
  // entry says a name exists; these say whether a call through the bus will
  // reach anyone (docs/05-discovery.md#what-a-listing-answers).
  protocol?: string; readers?: number; queued?: number; last_used?: string;
  // The digest of a configuration, never the configuration itself: it is
  // how a caller sees that a record is configured, and that its setup
  // still matches the one it knew (docs/03-records-agent.md#why-a-digest-at-all).
  config_sha?: string };

/** The daemon's TCP port, plain or TLS, rather than a unix socket path. */
export function isTCP(addr: string): boolean {
  return addr.startsWith("http://") || addr.startsWith("https://");
}

export class BusError extends Error {
  constructor(readonly status: number, message: string, readonly kind?: string) {
    super(status === 500 ? "internal daemon error" : message);
  }
}

export class Bus {
  readonly name: string;
  readonly #token: string;
  readonly #addr: string;
  readonly #tried: string;
  readonly #explicit: boolean;
  readonly #env: Record<string, string | undefined>;
  #ca?: Promise<string>;
  #protocolFlight?: Promise<void>;
  /** True once the daemon's identity said its protocol is older than this client's. */

  constructor(env = process.env, allowLocal = false) {
    this.name = (env.AGENT_BUS_NAME || defaultName(env)).trim().toLowerCase();
    this.#token = env.AGENT_BUS_TOKEN ?? "";
    this.#addr = env.AGENT_BUS_ADDR ?? defaultSocket(env);
    this.#tried = triedSockets(socketDirs(env), env.AGENT_BUS_TOKEN ? undefined : accountName());
    this.#explicit = env.AGENT_BUS_ADDR !== undefined;
    this.#env = env;
    if (!this.#token && !(allowLocal && !isTCP(this.#addr))) throw new Error("set AGENT_BUS_TOKEN");
  }

  /** A principal's credential, asked for with this one's. The daemon allows
   *  it for a name you own, or for anyone if you are the daemon's owner.
   *  See docs/02-access.md#getting-a-token. */
  async token(name: string): Promise<string> {
    const got = await this.#call("POST", "/token", { name });
    return got.token;
  }

  /** A client for another principal. The token is the identity, so becoming
   *  somebody else means holding their credential — which a caller cannot do
   *  without being allowed to. */
  async as(name: string): Promise<Bus> {
    return new Bus({ ...this.#env, AGENT_BUS_NAME: name, AGENT_BUS_TOKEN: await this.token(name) });
  }

  async #call(method: string, path: string, body?: unknown, signal?: AbortSignal, headers: Record<string, string> = {}, raw = false, binaryBody?: ReturnType<typeof Bun.file>, binaryReply = false): Promise<any> {
    const protocolSignal = signal ?? AbortSignal.timeout(30000);
    if (path.split('?')[0] !== '/identity') {
      if (!this.#protocolFlight) {
        const flight = this.#call('GET','/identity',undefined,AbortSignal.timeout(30000)).then(identity => {
          checkProtocol(identity);
        });
        this.#protocolFlight = flight;
        flight.catch(() => { if (this.#protocolFlight === flight) this.#protocolFlight = undefined; });
      }
      await new Promise<void>((resolve,reject) => {
        const aborted = () => reject(protocolSignal.reason);
        protocolSignal.addEventListener('abort',aborted,{once:true});
        this.#protocolFlight!.then(resolve,reject).finally(()=>protocolSignal.removeEventListener('abort',aborted));
        if(protocolSignal.aborted)aborted();
      });
      protocolSignal.throwIfAborted();
    }
    const overTCP = isTCP(this.#addr);
    const url = (overTCP ? this.#addr.replace(/\/$/, "") : "http://localhost") + path;
    // A pinned https:// daemon: its certificate, once checked against the
    // pin, is the only one trusted (docs/02-access-remote.md#over-https).
    const pin = this.#env[PIN_ENV];
    let ca: string | undefined;
    if (this.#addr.startsWith("https://") && pin) {
      this.#ca ??= pinnedCertificate(this.#addr, pin).catch((err) => { this.#ca = undefined; throw err; });
      ca = await this.#ca;
    }
    const res = await fetch(url, {
      method,
      ...(signal ? { signal } : {}),
      ...(overTCP ? {} : { unix: this.#addr }),
      ...(ca ? { tls: { ca } } : {}),
      headers: {
        "X-Agent-Bus-Token": this.#token,
        "Content-Type": "application/json",
        ...headers,
      },
      ...(binaryBody !== undefined ? {body:binaryBody} : body === undefined ? {} : { body: JSON.stringify(body) }),
    }).catch((err: Error) => {
      if (signal?.aborted) throw err;
      // Nothing listening at a unix path is said as the Go CLI says it.
      const where = !overTCP && ["FailedToOpenSocket", "ENOENT"].includes((err as { code?: string }).code ?? "") ? "no daemon found at" : "failed at";
      if (where === "no daemon found at" && this.#explicit)
        throw new Error(`agent-bus ${method} ${path.split("?")[0]}: ${explicitSocketMissing(this.#addr, this.#tried)}`, { cause: err });
      const tried = where === "no daemon found at" ? `; tried: ${this.#tried}` : "";
      throw new Error(`agent-bus ${method} ${path.split("?")[0]} ${where} ${this.#addr}: ${err.message}${tried}`, { cause: err });
    });
    if (res.status === 204) return null; // nothing arrived before the deadline

    if (binaryReply && res.ok) return res;
    const text = await res.text();
    if (!res.ok) {
      let message = text.trim() || res.statusText, kind: string | undefined;
      try { const refusal = JSON.parse(text); if (typeof refusal.error === 'string') message = refusal.error; if (typeof refusal.kind === 'string') kind = refusal.kind; } catch {}
      throw new BusError(res.status, message, kind);
    }
    return raw ? text : text ? JSON.parse(text, exact) : null;
  }

  /** Local-file big transfers never expose value bytes to model context. */
  async bigPut(record:string,name:string,input_path:string,options:{ttl?:string;memory?:boolean}={}):Promise<any> {
    if(typeof input_path!=="string"||!input_path.trim())throw new Error("input_path is required");
    bigKey(name);
    const ttl=bigSeconds(options.ttl??"24h");
    if(options.memory!==undefined&&typeof options.memory!=="boolean")throw new Error("memory must be boolean");
    input_path=await fencedInput(this.#env,input_path);
    const source=Bun.file(input_path), details=await stat(input_path);
    if(!details.isFile()||details.size<1||details.size>BIG_CAP)throw new Error("input_path must name a nonempty file of at most 33554432 bytes");
    const hash=createHash('sha256');let size=0;
    for await(const chunk of source.stream()){size+=chunk.length;if(size>BIG_CAP)throw new Error("input_path exceeds 33554432 bytes");hash.update(chunk);}
    if(size!==details.size)throw new Error("input_path changed while reading");
    const sha256=hash.digest('hex');
    const query=new URLSearchParams({record,name,ttl:String(ttl),memory:String(options.memory??false)});
    const info=await this.#call('PUT','/bigfile?'+query,undefined,AbortSignal.timeout(30000),{'Content-Type':'application/octet-stream','X-Bigfile-Sha256':sha256},false,source);
    if(info?.sha256!==sha256||info?.size!==size)throw new Error("bigfile put size or SHA-256 mismatch; upload may have completed");
    return {record,name,size,sha256,held:info.held,expires:info.expires,replaced:info.replaced};
  }
  async bigGet(record:string,name:string,output_path:string):Promise<any> {
    if(typeof output_path!=="string"||!output_path.trim())throw new Error("output_path is required; MCP cannot download to stdout");
    bigKey(name);
    output_path=await fencedOutput(this.#env,output_path);
    const query=new URLSearchParams({record,name});
    const res:Response=await this.#call('GET','/bigfile?'+query,undefined,AbortSignal.timeout(30000),{},false,undefined,true);
    const expected=res.headers.get('Content-Length'),sum=res.headers.get('X-Bigfile-Sha256');
    if(!expected||!/^\d+$/.test(expected)||Number(expected)<1||Number(expected)>BIG_CAP||!sum||!/^[a-f0-9]{64}$/.test(sum)){
      await res.body?.cancel();throw new Error("big download has invalid size or SHA-256 metadata");
    }
    let directory:string|undefined;
    try {
      directory=await mkdtemp(join(dirname(output_path),'.agent-bus-big-'));
      const path=join(directory,'value'),file=await open(path,'wx',0o600),hash=createHash('sha256');let size=0;
      try {
        if(!res.body)throw new Error("big download has no body");
        for await(const chunk of res.body){size+=chunk.length;if(size>Number(expected))throw new Error("big size or SHA-256 mismatch");hash.update(chunk);await file.writeFile(chunk);}
        if(size!==Number(expected)||hash.digest('hex')!==sum)throw new Error("big size or SHA-256 mismatch; discard the download");
        await file.sync();
      }finally{await file.close();}
      await rename(path,output_path);
      return {record,name,size,sha256:sum,held:res.headers.get('X-Bigfile-Held'),expires:res.headers.get('X-Bigfile-Expires')};
    }finally{if(directory)await rm(directory,{recursive:true,force:true});await res.body?.cancel().catch(()=>{});}
  }
  async bigList(record:string):Promise<any>{const result=await this.#call('GET','/bigfile/list?'+new URLSearchParams({record}));return {record:result.record,keys:result.keys.map((k:any)=>({name:k.name,size:k.size,sha256:k.sha256,held:k.held,expires:k.expires}))};}
  async bigDelete(record:string,name:string):Promise<any>{bigKey(name);const result=await this.#call('POST','/bigfile/delete',{record,name});return {record,name,deleted:result.deleted};}

  register(rec: { name: string; kind?: string; addr?: string; descr?: string; allow?: string[]; tags?: string[] }, createOnly = false): Promise<Record_> {
    return this.#call("POST", "/register", rec, undefined, createOnly ? { "If-None-Match": "*" } : {});
  }

  ls(kind?: string): Promise<Record_[]> {
    return this.#call("GET", "/ls" + (kind ? `?kind=${encodeURIComponent(kind)}` : ""));
  }

  unregister(name: string): Promise<null> { return this.#call("POST", "/unregister", { name }); }

  status(): Promise<{ you: string; realm?: string }> { return this.#call("GET", "/status"); }

  /** The record a name resolves to, if the caller may see it; a BusError 404 otherwise. */
  lookup(name: string): Promise<{ name: string; kind: string }> { return this.#call("GET", `/lookup?name=${encodeURIComponent(name)}`); }

  /** One POST the face passes through, answered as the daemon said it. */
  async post(path: string, body?: unknown, signal?: AbortSignal): Promise<unknown> { return this.#call("POST", path, body, signal); }

  /** A record's secret, as the plain text it is stored as (docs/03-records-service.md#secrets). */
  secret(name: string): Promise<string> {
    return this.#call("GET", `/secret?name=${encodeURIComponent(name)}`, undefined, undefined, {}, true);
  }

  /** One GET the face passes through, answered as the daemon said it. */
  async get(path: string, signal?: AbortSignal): Promise<unknown> { return this.#call("GET", path, undefined, signal); }

  // A send that fails after the request left is not a send that did not
  // happen. The daemon does not deduplicate, so the caller is told the
  // outcome is unknown rather than invited to resend: there are no retries
  // here, and a resend would be a second message.
  async send(msg: { to: string; body: string; topic?: string; tag?: string; receipt?: string; re?: string; ask?: string; wait?: string; reply_to?: { name: string; topic?: string; tag?: string } }): Promise<SendResult> {
    try {
      return await this.#call("POST", "/send", msg);
    } catch (err) {
      if (err instanceof BusError) throw err; // the daemon answered: it did not accept
      throw new Error(`delivery outcome unknown, do not automatically resend: ${err}`);
    }
  }

  consume(
    opts: { inbox?: string; topic?: string; tag?: string; wait?: string; call?: string } = {},
    signal?: AbortSignal,
  ): Promise<Envelope | null> {
    const q = new URLSearchParams();
    for (const [k, v] of Object.entries(opts)) if (v) q.set(k, v);
    return this.#call("GET", "/consume" + (q.size ? `?${q}` : ""), undefined, signal);
  }
}

// A session that was launched by a plugin manifest cannot be told its own
// name, so it derives one: runtime plus where it is working, which is how a
// human refers to a session anyway. The NATS version names channels the same way.
// The rule is docs/01-identity-and-authority.md#names — a-z0-9._- either side, 64 total,
// and an Agent's name begins with "#", which counts toward the 64.
// It is bare: on one node the realm is only a hint (Plans/R1.2/short-names.md#shape),
// and the daemon finds the record from either spelling. Only an explicit
// AGENT_BUS_REALM still adds one.
export function defaultName(env: NodeJS.ProcessEnv = process.env): string {
  return build(env.AGENT_BUS_REALM ? slug(env.AGENT_BUS_REALM) : "", env);
}

// The same name in a realm kept exactly as given (a realm the daemon has
// already validated: slug would turn `team_` into `team`, a different realm).
// It refuses, rather than return a name the bus would reject, when the runtime
// and the realm leave no room for any instance.
export function defaultNameIn(realm: string, env: NodeJS.ProcessEnv): string {
  return build(realm, env, true);
}

function build(realm: string, env: NodeJS.ProcessEnv, strict = false): string {
  const runtime = slug(env.AGENT_BUS_RUNTIME || "agent");
  const where = slug(env.AGENT_BUS_CWD || process.cwd());
  // Trim from the front: the tail of a path is the part that identifies it.
  const ending = realm ? `@${realm}` : "";
  const room = MAX_NAME - AGENT_PREFIX.length - ending.length - runtime.length - 1;
  if (strict && room < 1) throw new Error(`the realm ${realm} leaves no room in a ${MAX_NAME}-character name for ${AGENT_PREFIX}${runtime}/<session>@${realm}; automatic naming is refused`);
  const tail = where.length > room ? where.slice(where.length - room) : where;
  return `${AGENT_PREFIX}${runtime}/${trimEdges(tail)}${ending}`;
}

// AGENT_PREFIX begins every Agent's name (docs/constitution.md#actors-and-ascii-textarea-syntax).
export const AGENT_PREFIX = "#";

const MAX_NAME = 64;

function slug(s: string): string {
  return trimEdges(
    s.normalize("NFKD").replace(/[^\x20-\x7e]/g, "").toLowerCase().replace(/[^a-z0-9._-]+/g, "-"),
  );
}

// The first character must be a letter or a digit.
function trimEdges(s: string): string {
  return s.replace(/^[^a-z0-9]+/, "").replace(/[^a-z0-9]+$/, "") || "x";
}

function hostname(): string {
  return os.hostname() || "localhost";
}

// A key-value int reaches ±2^62, past what a JS number holds exactly: an
// integer that does not fit stays its own digits, and JSON.stringify writes
// them back unrounded (docs/03-records-kv.md#rules).
function exact(_key: string, v: unknown, ctx?: { source?: string }): unknown {
  return typeof v === "number" && !Number.isSafeInteger(v) && ctx?.source && /^-?\d+$/.test(ctx.source)
    ? (JSON as unknown as { rawJSON(s: string): unknown }).rawJSON(ctx.source) : v;
}

// Installed runtime directories in the Go CLI.
export const SYSTEM_RUNTIME_DIR = "/run/agent-bus";
export const DARWIN_SYSTEM_RUNTIME_DIR = "/usr/local/var/run/agent-bus";

// The account this process runs as, from its uid, as the daemon names its
// socket and the Go CLI finds it. Bun's userInfo() reports $USER instead, or
// "unknown" without it, and a caller may unset or change that at will.
export function accountName(uid = process.getuid!()): string | undefined {
  const found = Bun.spawnSync([process.platform === "darwin" ? "/usr/bin/id" : "id", "-nu", String(uid)], { stdout: "pipe", stderr: "ignore" });
  return (found.exitCode === 0 && found.stdout.toString().trim()) || undefined;
}

/** The installed (system) runtime directory for a platform. */
export const installedRuntimeDir = (platform: NodeJS.Platform = process.platform) =>
  platform === "darwin" ? DARWIN_SYSTEM_RUNTIME_DIR : SYSTEM_RUNTIME_DIR;

/** A macOS user install's socket directory: $XDG_STATE_HOME/agent-bus, else
 *  ~/.local/state/agent-bus (docs/platforms/macos.md), as the Go CLI finds it. */
export function userStateSocketDir(env: NodeJS.ProcessEnv, platform: NodeJS.Platform = process.platform): string | undefined {
  if (platform !== "darwin") return undefined;
  const home = env.HOME ?? process.env.HOME;
  const base = env.XDG_STATE_HOME || (home?.startsWith("/") ? join(home, ".local/state") : undefined);
  return base?.startsWith("/") ? join(base, "agent-bus") : undefined;
}

/** Whether this program runs from a user install: its script or, compiled,
 *  its executable, links resolved, lies under ~/.local/lib/agent-bus. */
export function runningFromUserInstall(env: NodeJS.ProcessEnv = process.env, programs = [process.argv[1] ?? "", process.execPath]): boolean {
  const home = env.HOME ?? process.env.HOME;
  if (!home) return false;
  const roots = [join(home, ".local/lib/agent-bus") + "/"];
  try { roots.push(join(realpathSync(home), ".local/lib/agent-bus") + "/"); } catch { /* no resolved home */ }
  return programs.filter(Boolean).some(program => {
    let path = program;
    try { path = realpathSync(program); } catch { /* keep the given path */ }
    return roots.some(root => path.startsWith(root));
  });
}

// The Go CLI's discovery (docs/02-access.md#local-socket): the login's
// directory, then the installed one and a Mac user install's state directory,
// the user install's own programs trying theirs first; bus.sock with a token,
// the account's own socket without. With nothing listening it answers the last
// path, never a guess in world-writable /tmp, where a socket anyone made would
// be handed the token; the call then fails naming every path tried.
export function defaultSocket(env: NodeJS.ProcessEnv): string {
  return clientSocket(socketDirs(env), env.AGENT_BUS_TOKEN ? undefined : accountName());
}
export function socketDirs(env: NodeJS.ProcessEnv, installedDir = installedRuntimeDir(), platform: NodeJS.Platform = process.platform, fromUserInstall = runningFromUserInstall(env)): string[] {
  const user = userStateSocketDir(env, platform);
  const rest = !user ? [installedDir] : fromUserInstall ? [user, installedDir] : [installedDir, user];
  return [...(env.XDG_RUNTIME_DIR ? [`${env.XDG_RUNTIME_DIR}/agent-bus`] : []), ...rest];
}
export function clientSocket(dirs: string[], account?: string): string {
  const paths = dirs.map(dir => `${dir}/${account ? `user-${account}.sock` : "bus.sock"}`);
  return paths.find(path => { try { return statSync(path).isSocket(); } catch { return false; } }) ?? paths.at(-1)!;
}
/** A missing explicit socket: where it came from and the search unsetting it
 *  would run, as the Go CLI says it. An explicit address is never replaced. */
export function explicitSocketMissing(addr: string, search: string): string {
  return `AGENT_BUS_ADDR=${addr} (from the environment) not found; unset it to search: ${search}`;
}
/** Every path discovery would try, for a not-found message. */
export function triedSockets(dirs: string[], account?: string): string {
  return dirs.map(dir => `${dir}/${account ? `user-${account}.sock` : "bus.sock"}`).join(", ");
}

const BIG_CAP=32*1024*1024;
function bigKey(name:string):void{if(typeof name!=="string"||Buffer.byteLength(name)<1||Buffer.byteLength(name)>256)throw new Error("big name must be 1..256 UTF-8 bytes");}
function bigSeconds(value:string):number{
 let rest=value,total=0;
 while(rest){const m=/^(\d+)([dhms])/.exec(rest);if(!m)throw new Error("ttl must use whole s/m/h/d");total+=Number(m[1])*({d:86400,h:3600,m:60,s:1}[m[2] as 'd'|'h'|'m'|'s']);rest=rest.slice(m[0].length);}
 if(!Number.isSafeInteger(total)||total<1||total>2592000)throw new Error("ttl must be whole seconds in 1s..30d");return total;
}
