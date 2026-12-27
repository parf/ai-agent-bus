import { checkProtocol } from './protocol.js';
import { createHash, randomUUID } from 'node:crypto';
import { Transport, BusError, type BinaryOptions, type Operation, budget, remaining, duration, noWait, discoverSocket, IdentityMismatch, UnexpectedAnswer, BusTimeout, BusClosed, ReaderInUse, DrainTimeout, abortError } from './transport.js';
import { Message, bindings, type Envelope } from './message.js';
import { RecordHandle, type Schedule } from './record.js';
/** Lookup answers that say a name is not the caller's record: malformed,
 *  forbidden, or absent or invisible. Any other failure is the daemon's and is thrown. */
const NOT_THIS_RECORD = new Set([400, 403, 404]);

export interface ConnectOptions { addr?: string | null; token?: string; expectName?: string; timeout?: number; fingerprint?: string }
export interface SendOptions extends Operation { topic?: string; tag?: string; ttl?: string | number; wait?: string | number; reply_to?: { name?: string; topic?: string; tag?: string }; ask?: 'help' | 'help-config' | 'help-secret' | 'help-json' | 'image' | 'mcp' | 'status' }
export type SendResult = { message_id: string; readers?: number };
export interface CallOptions extends Omit<SendOptions,'tag'|'wait'> { timeout: number; onAck?: (message: Message) => void }
/** `asks: 'only'` takes only messages that carry an ask and leaves the rest queued; it may wait beside the unfiltered reader of the same inbox. */
export interface ConsumeOptions extends Operation { inbox?: string; topic?: string; tag?: string; wait?: string | number; share?: boolean; asks?: 'only' }
export interface ServeOptions { inbox?: string; topic?: string; share?: boolean; workers?: number; signal?: AbortSignal; drainTimeout?: number; matchesReply?: (message: Message) => boolean | Promise<boolean>; onReply?: (message: Message) => void | Promise<void>; 
  /** Told instead of the console: a handler that failed, or one of serve's own responses that did not get through, which `response` describes. */
  onError?: (id: string, errorType: string, response?: string) => void }
export type CallOutcome = { kind: 'answer'; message: Message } | { kind: 'done' } | { kind: 'timeout'; acked: boolean };
const units: {[unit:string]:number} = {h:3_600_000,m:60_000,s:1000,ms:1,us:1e-3,'µs':1e-3,ns:1e-6};
/** A request the daemon holds open (consume, lock) gets its wait, up to 60 s, on top of the budget; as Go, an unreadable wait adds nothing. */
function held(path: string, wait: unknown): number {
  if (!['/consume','/lock','/try-lock'].includes(path) || typeof wait !== 'string') return 0;
  let total = 0, rest = wait;
  while (rest) { const m = /^(\d+(?:\.\d*)?)(ms|us|µs|ns|h|m|s)/.exec(rest); if (!m) return 0; total += Number(m[1]) * units[m[2]!]!; rest = rest.slice(m[0].length); }
  return total > 0 && total <= 60_000 ? total : 0;
}
/** Refuses a session's token at another address than its bus's (docs/06-launchers.md#a-program-with-a-client-library). */
function checkTokenBus(token: string, addr: string): void {
  const [, digest, bus] = /^(\S+) (.+)$/.exec(process.env.AGENT_BUS_TOKEN_BUS ?? '') ?? [];
  if (bus && bus !== addr && digest === createHash('sha256').update(token).digest('hex')) {
    throw new TypeError(`this token is for the session's bus "${bus}", not for "${addr}"; nothing was sent. Use the session's address exactly as shown, or give the other bus's own token`);
  }
}
type Pending = { inbox: string; topic: string; tag: string; sent?: string; early: Message[]; request?: Message; acked: boolean; settled?: boolean; finish: (outcome: CallOutcome) => void; fail: (error: unknown) => void; onAck?: (message: Message) => void; deadline: number };
type Serving = { handler: (message: Message) => string | null | Promise<string | null>; options: ServeOptions; inbox: string; workers: number; active: Set<Promise<void>>; accepting: boolean; polling: number; error?: unknown; reading?: AbortController; wake?: () => void; stopped?: () => void };
const pause = (ms = 10) => new Promise<void>(resolve => setTimeout(resolve, ms));
/** How long one read waits at the daemon: a pending call or a serving loop holds one long read, never a poll. */
const LONG_WAIT = 25_000;
export class Bus {
  private readonly transport: Transport;
  private readonly timeout: number;
  private readonly expected?: string;
  private name?: string;
  private identityFlight?: Promise<void>;
  private closed = false;
  private raw = false;
  private readonly pending = new Map<string,Pending>();
  private serving?: Serving;
  private readonly prefix = `call-${randomUUID()}-`;
  private readonly handles = new Map<string,RecordHandle>();
  static connect(options: ConnectOptions = {}): Bus { return new Bus(options); }
  constructor(options: ConnectOptions = {}) {
    const token = options.token ?? process.env.AGENT_BUS_TOKEN ?? '';
    this.timeout = options.timeout ?? 30_000; budget(this.timeout);
    this.expected = (options.expectName ?? process.env.AGENT_BUS_NAME)?.trim().toLowerCase();
    const addr = options.addr ?? process.env.AGENT_BUS_ADDR ?? discoverSocket(token);
    checkTokenBus(token, addr);
    this.transport = new Transport(addr, token, options.fingerprint ?? process.env.AGENT_BUS_TLS_FINGERPRINT);
  }
  check(): void { if (this.closed) throw new BusClosed(); }
  private async ensureIdentity(deadline: number, signal?: AbortSignal): Promise<void> {
    this.check(); signal?.throwIfAborted(); if (this.name) return;
    if (!this.identityFlight) {
      const flight = this.transport.request('GET','/identity',undefined,{ timeout: remaining(deadline) }).then(identity => {
        this.checkProtocol(identity);
        return this.transport.request('GET','/status',undefined,{ timeout: remaining(deadline) });
      }).then(async result => {
        if (typeof result?.you !== 'string') throw new TypeError('status has no caller identity');
        if (this.expected && result.you !== this.expected && !await this.sameRecord(this.expected,result.you,deadline)) throw new IdentityMismatch(result.you,this.expected);
        this.name = result.you;
      });
      this.identityFlight = flight;
      flight.finally(() => { if (this.identityFlight === flight) this.identityFlight = undefined; }).catch(() => {});
    }
    await this.bounded(this.identityFlight, deadline, signal);
  }
  /** Whether `expected` names the caller's own record `you`, as the daemon
   *  resolves it with this credential: a name and its other spelling in the
   *  bus's own realm are one record only where the daemon pairs them
   *  (src/internal/core/spelling.go). Anything but that record's name is no. */
  private async sameRecord(expected: string, you: string, deadline: number): Promise<boolean> {
    try {
      const rec = await this.transport.request('GET',`/lookup?name=${encodeURIComponent(expected)}`,undefined,{ timeout: remaining(deadline) });
      return typeof rec?.name === 'string' && rec.name === you;
    } catch (e) { if (e instanceof BusError && !(e instanceof UnexpectedAnswer) && NOT_THIS_RECORD.has(e.status)) return false; throw e; }
  }
  private async bounded<T>(promise: Promise<T>, deadline: number, signal?: AbortSignal): Promise<T> {
    signal?.throwIfAborted(); const left = remaining(deadline);
    return new Promise((resolve,reject) => {
      const finish = (error: unknown, value?: T) => { clearTimeout(timer); signal?.removeEventListener('abort',cancelled); error ? reject(error) : resolve(value as T); };
      const cancelled = () => finish(abortError());
      const timer = setTimeout(() => finish(new BusTimeout()),left);
      signal?.addEventListener('abort',cancelled,{ once:true }); promise.then(value => finish(undefined,value),finish);
    });
  }
  async request(method: string, path: string, body?: unknown, options: Operation & BinaryOptions & { query?: {[key:string]: unknown}; raw?: boolean; headers?: {[key:string]:string}; destructive?: boolean } = {}): Promise<any> {
    this.check(); const deadline = budget(options.timeout ?? this.timeout) + held(path,options.query?.wait);
    if (path !== '/identity') await this.ensureIdentity(deadline,options.signal);
    this.check();
    if (options.query) { const query = new URLSearchParams(); for (const [key,value] of Object.entries(options.query)) if (value !== undefined && value !== null) query.set(key,String(value)); path += `?${query}`; }
    return await this.transport.request(method,path,body,{ ...options,timeout: remaining(deadline) });
  }
  async whoami(options: Operation = {}): Promise<{you:string}> { const deadline = budget(options.timeout ?? this.timeout); await this.ensureIdentity(deadline,options.signal); return { you:this.name! }; }
  status(options: Operation = {}): Promise<any> { return this.request('GET','/status',undefined,options); }
  private checkProtocol(identity: unknown): void {
    checkProtocol(identity);
  }
  async identity(options: Operation = {}): Promise<any> { const identity = await this.request('GET','/identity',undefined,options); this.checkProtocol(identity); return identity; }
  records(filters: {kind?:string} = {},options:Operation = {}): Promise<any> { return this.request('GET','/ls',undefined,{ ...options,query:filters }); }
  /** Whether `who` may manage the record `name`, by the daemon's own rule; asked only about a record this caller may see. */
  async manages(who: string, name: string, options: Operation = {}): Promise<boolean> { return (await this.request('GET','/manages',undefined,{ ...options,query:{who,name} }))?.manages === true; }
  /** Whether the daemon's Send rule admits `who` sending to `name` now, asked as this caller about a target it can see. `who` and `name` are trimmed and lower-cased as the daemon reads them; the daemon must echo exactly that `who`. A target it cannot see rejects with BusError 404; a transport failure rejects as itself; an answer that is not well formed for this `who` rejects with UnexpectedAnswer; it never resolves false. It goes stale at once: ask again before each send. */
  async maySend(who: string, name: string, options: Operation = {}): Promise<boolean> {
    if (typeof who !== 'string' || !who.trim() || typeof name !== 'string' || !name.trim()) throw new TypeError('maySend wants who and a target name');
    const asked = who.trim().toLowerCase();
    const got = await this.request('GET','/may-send',undefined,{ ...options,query:{who:asked,name:name.trim()} });
    const echoed = got?.who;
    if (typeof echoed !== 'string' || typeof got.may_send !== 'boolean' || echoed !== asked) throw new UnexpectedAnswer('may-send answered for another name or in an unknown shape');
    return got.may_send;
  }
  /** Every schedule on a record the caller manages (docs/09-daemon-api.md#schedules). */
  async schedules(options:Operation = {}): Promise<Schedule[]> { return (await this.request('GET','/schedule/list',undefined,options)).schedules; }
  record(name: string): RecordHandle { this.check(); if (!name.trim()) throw new TypeError('record name required'); const normalized = name.trim().toLowerCase(); if (!this.handles.has(normalized)) this.handles.set(normalized,new RecordHandle(this,normalized)); return this.handles.get(normalized)!; }
  register(record: {name:string;[key:string]:unknown}, options: Operation & {createOnly?: boolean} = {}): Promise<any> { return this.request('POST','/register',record,{ ...options,headers:options.createOnly === false ? {} : {'If-None-Match':'*'} }); }
  private payload(to:string,body:string,options:SendOptions): {[key:string]:unknown} {
    if (typeof body !== 'string' || !to) throw new TypeError('send needs destination and text body');
    const allowed = new Set(['topic','tag','ttl','wait','reply_to','ask','signal','timeout','onAck']);
    if (Object.keys(options).some(key => !allowed.has(key))) throw new TypeError('unsupported send option');
    return { to,body,topic:options.topic,tag:options.tag,ttl:options.ttl === undefined ? undefined : duration(options.ttl),wait:options.wait === undefined || noWait(options.wait) ? undefined : duration(options.wait),reply_to:options.reply_to,ask:options.ask };
  }
  async sendResult(to: string, body: string, options: SendOptions = {}): Promise<SendResult> {
    const { message_id, readers } = await this.request('POST', '/send', this.payload(to, body, options), options);
    return readers === undefined ? { message_id } : { message_id, readers };
  }
  async send(to: string, body: string, options: SendOptions = {}): Promise<string> {
    return (await this.sendResult(to, body, options)).message_id;
  }
  publish(channel:string,body:string,options:SendOptions = {}): Promise<string> { return this.send(channel,body,options); }
  unsubscribe(channel:string,options:Operation = {}): Promise<any> { return this.request('POST','/subscribe',{channel,off:true},options); }
  private async respond(message:Message,body:string,receipt?:string,options:Operation = {}): Promise<string> {
    const binding = bindings.get(message);
    if (!binding || binding.bus !== this || message.receipt) throw new TypeError('response needs a non-receipt received by this Bus');
    if (typeof body !== 'string') throw new TypeError('reply body must be text');
    if (receipt !== 'ack') { if (binding.terminal) throw new TypeError('message already has a terminal response'); binding.terminal = true; }
    const route = message.reply_to;
    return (await this.request('POST','/send',{to:route?.name ?? message.from,topic:route?.topic ?? message.topic,tag:route?.tag ?? message.tag,body,re:message.message_id,receipt},options)).message_id;
  }
  reply(message:Message,body:string,options:Operation = {}): Promise<string> { return this.respond(message,body,undefined,options); }
  ack(message:Message,options:Operation = {}): Promise<string> { return this.respond(message,'','ack',options); }
  done(message:Message,options:Operation = {}): Promise<string> { return this.respond(message,'','done',options); }
  private key(inbox:string,topic:string,tag:string): string { return JSON.stringify([inbox,topic,tag]); }
  private async read(options:ConsumeOptions): Promise<Message|null> {
    const result = await this.request('GET','/consume',undefined,{ signal:options.signal,timeout:options.timeout,destructive:true,query:{inbox:options.inbox,topic:options.topic,tag:options.tag,wait:duration(options.wait ?? 50),share:options.share ? '1' : undefined,asks:options.asks === 'only' ? 'only' : undefined} });
    return result === null ? null : new Message(result as Envelope,this);
  }
  async consume(options:ConsumeOptions = {}): Promise<Message|null> {
    this.check(); if (this.raw || this.serving || this.pending.size) throw new ReaderInUse(); this.raw = true;
    try { const deadline = budget(options.timeout ?? this.timeout); await this.ensureIdentity(deadline,options.signal); return await this.read({ ...options,inbox:options.inbox ?? this.name,wait:options.wait ?? '30s',timeout:remaining(deadline) }); } finally { this.raw = false; }
  }
  async call(to:string,body:string,options:CallOptions): Promise<CallOutcome> {
    const deadline = budget(options.timeout);
    try { await this.ensureIdentity(deadline,options.signal); } catch (error) { if (error instanceof BusTimeout) return {kind:'timeout',acked:false}; throw error; }
    if (this.raw) throw new ReaderInUse();
    const tag = this.prefix + randomUUID(); const route = options.reply_to;
    const inbox = route?.name ?? this.name!; const topic = route?.topic ?? options.topic ?? ''; const key = this.key(inbox,topic,tag);
    let timer: ReturnType<typeof setTimeout> | undefined;
    let cancelled: (() => void) | undefined;
    let entry!: Pending;
    const result = new Promise<CallOutcome>((resolve,reject) => {
      entry = {inbox,topic,tag,early:[],acked:false,deadline,onAck:options.onAck,finish:outcome => { entry.settled = true; resolve(outcome); },fail:error => { entry.settled = true; reject(error); }};
      timer = setTimeout(() => resolve({kind:'timeout',acked:entry.acked}),remaining(deadline));
      cancelled = () => reject(abortError()); options.signal?.addEventListener('abort',cancelled,{once:true});
    });
    // Avoid an unhandled early timeout/abort while the POST is in flight.
    result.catch(() => {});
    this.pending.set(key,entry);
    const following = new AbortController();
    try {
      const payload = this.payload(to,body,{...options,tag,wait:remaining(deadline),reply_to:route ? {...route,topic,tag} : undefined});
      const sent = await this.request('POST','/send',payload,{timeout:remaining(deadline),signal:options.signal});
      entry.sent = sent.message_id;
      for (const message of entry.early) this.deliver(entry,message); entry.early = [];
      if (this.serving && entry.request) this.takeRetained(this.serving);
      if (!entry.settled) void this.follow(entry,following.signal);
      return await result;
    } catch (error) { if (error instanceof BusTimeout) return {kind:'timeout',acked:entry.acked}; throw error; }
    finally { following.abort(); if (timer) clearTimeout(timer); if (cancelled) options.signal?.removeEventListener('abort',cancelled); this.pending.delete(key); }
  }
  private deliver(entry:Pending,message:Message): void {
    if (performance.now() >= entry.deadline) { entry.finish({kind:'timeout',acked:entry.acked}); return; }
    if (!entry.sent) { entry.early.push(message); return; }
    if (!message.receipt && !message.re && message.message_id === entry.sent) { entry.request = message; return; }
    if (message.receipt && message.re !== entry.sent) return;
    if (message.receipt === 'ack') { entry.acked = true; try { entry.onAck?.(message); } catch (error) { entry.fail(error); } }
    else if (message.receipt === 'done') entry.finish({kind:'done'});
    else if (!message.receipt) entry.finish({kind:'answer',message});
  }
  // Only an already-taken self request is retained here, one per live call.
  private retained(server:Serving): Pending | undefined {
    return [...this.pending.values()].find(entry => entry.request?.envelope.to === server.inbox);
  }
  /** One pending call's own filtered read, held at the daemon for up to LONG_WAIT and renewed until the call settles. */
  private async follow(entry:Pending,stop:AbortSignal): Promise<void> {
    while (!entry.settled && !stop.aborted && !this.closed) {
      const left = entry.deadline - performance.now();
      if (left <= 0) { entry.finish({kind:'timeout',acked:entry.acked}); return; }
      let message: Message | null;
      try { message = await this.read({inbox:entry.inbox,topic:entry.topic,tag:entry.tag,wait:Math.max(1,Math.min(LONG_WAIT,Math.floor(left))),timeout:5000,signal:stop}); }
      catch (error) { if (stop.aborted || this.closed || entry.settled) return; if (error instanceof BusTimeout || performance.now() >= entry.deadline) entry.finish({kind:'timeout',acked:entry.acked}); else entry.fail(error); return; }
      if (message) this.route(message,entry.inbox);
    }
  }
  /** Hands a message to the pending call it answers; false when it belongs to none. */
  private route(message:Message,inbox:string): boolean {
    let routed = this.pending.get(this.key(inbox,message.topic ?? '',message.tag ?? ''));
    if (!routed && !message.receipt && !message.re && message.from === this.name)
      routed = [...this.pending.values()].find(entry => entry.tag === message.tag);
    if (!routed) return false;
    this.deliver(routed,message);
    // A call to our own name: its request is work for a free serving worker.
    if (routed.request && this.serving) this.takeRetained(this.serving);
    return true;
  }
  private spawn(server:Serving,task:Promise<void>): void {
    server.active.add(task);
    void task.finally(() => { server.active.delete(task); server.wake?.(); }).catch(() => {});
  }
  private takeRetained(server:Serving): void {
    let deferred: Pending | undefined;
    // The serving read is not counted: it holds no message yet, and what it brings waits for a free worker.
    while (server.active.size < server.workers && (deferred = this.retained(server))) {
      const message = deferred.request!; deferred.request = undefined;
      // Its accepted request ID already proves this is work, even though
      // its tag has our call prefix. Do not run reply-classification hooks.
      this.spawn(server,this.handle(server,message));
    }
  }
  /** Stopping cancels the waiting serving read; the daemon hands a cancelled read nothing and keeps the message queued (docs/04-messaging.md#one-reader-per-inbox). */
  private halt(server:Serving): void { server.accepting = false; server.reading?.abort(); server.wake?.(); server.stopped?.(); }
  private async freeWorker(server:Serving): Promise<void> {
    while (server.active.size >= server.workers && !this.closed) await new Promise<void>(resolve => { server.wake = resolve; if (server.active.size < server.workers || this.closed) resolve(); });
    server.wake = undefined;
  }
  /** The serving loop: one unfiltered read held at the daemon while a worker is free; it waits for a worker otherwise. */
  private async serveLoop(server:Serving): Promise<void> {
    while (server.accepting && !this.closed) {
      this.takeRetained(server);
      if (server.active.size >= server.workers) { await this.freeWorker(server); continue; }
      const reading = new AbortController(); server.reading = reading; server.polling++;
      try {
        const message = await this.read({inbox:server.inbox,topic:server.options.topic,share:server.options.share,wait:LONG_WAIT,timeout:5000,signal:reading.signal});
        if (message && !this.route(message,server.inbox) && !message.receipt) {
          await this.freeWorker(server);
          // Classification can await application work too: it belongs to a serving worker.
          if (!this.closed) this.spawn(server,this.work(server,message));
        }
      } catch (error) { if (!reading.signal.aborted && !this.closed) { server.error = error; this.halt(server); } }
      finally { server.polling--; if (server.reading === reading) server.reading = undefined; }
    }
  }
  private async work(server:Serving,message:Message): Promise<void> {
    try {
      // A late answer to this Bus's own call carries its private prefix: it is never an answer for onReply.
      if (server.options.onReply && !message.tag?.startsWith(this.prefix) && (message.re || await server.options.matchesReply?.(message))) {
        // Already an answer: no automatic ack or reply.
        await server.options.onReply(message);
      } else if (!message.re && !message.tag?.startsWith(this.prefix)) {
        await this.handle(server,message);
      }
    } catch (error) {
      const type = error instanceof Error ? error.name : 'Error';
      if (server.options.onError) { try { server.options.onError(message.message_id,type); } catch {} }
      else console.error(`agent-bus serving worker failed for message ${message.message_id} (${type})`);
    }
  }
  private expired(message:Message): boolean {
    const value = message.deadline;
    if (value === undefined || value === null || value === '0001-01-01T00:00:00Z') return false;
    if (typeof value !== 'string') throw new TypeError('invalid message deadline');
    const at = Date.parse(value);
    if (!Number.isFinite(at)) throw new TypeError('invalid message deadline');
    return Date.now() >= at;
  }
  private async handle(server:Serving,message:Message): Promise<void> {
    try { if (this.expired(message)) return; await this.told(server,'ack',message,() => this.ack(message)); const answer = await server.handler(message); if (!bindings.get(message)!.terminal && !this.closed) { if (answer === null) await this.told(server,'done',message,() => this.done(message)); else await this.told(server,'answer',message,() => this.reply(message,answer)); } }
    catch (error) { const type = error instanceof Error ? error.name : 'Error'; if (server.options.onError) { try { server.options.onError(message.message_id,type); } catch {} } else console.error(`agent-bus handler failed for message ${message.message_id} (${type})`); }
  }
  /** Sends one of serve's own responses. The message is already taken, so one that fails is told and never thrown. */
  private async told(server:Serving,what:string,message:Message,send:() => Promise<string>): Promise<void> {
    try { await send(); }
    catch (error) {
      const type = error instanceof Error ? error.name : 'Error';
      // Names and the type only: a message may carry the request or a private value.
      const why = error instanceof BusError && error.status === 403 && error.kind === 'acl'
        ? `refused; to allow it, add ${this.name} to the Allow of ${message.reply_to?.name ?? message.from}` : type;
      const response = `could not send the ${what}: ${why}`;
      if (server.options.onError) { try { server.options.onError(message.message_id,type,response); } catch {} } else console.error(`agent-bus ${response} (message ${message.message_id})`);
    }
  }
  async serve(handler:Serving['handler'],options:ServeOptions = {}): Promise<void> {
    this.check(); const workers = options.workers ?? 1; const drain = options.drainTimeout ?? 30_000;
    if (!Number.isInteger(workers) || workers < 1 || !Number.isFinite(drain) || drain < 0) throw new TypeError('positive workers and nonnegative drainTimeout required');
    if (this.serving || this.raw) throw new ReaderInUse();
    await this.ensureIdentity(budget(this.timeout),options.signal); if (this.serving || this.raw) throw new ReaderInUse();
    const server:Serving = {handler,options,inbox:options.inbox ?? this.name!,workers,active:new Set(),accepting:true,polling:0}; this.serving = server;
    const stop = () => this.halt(server); options.signal?.addEventListener('abort',stop,{once:true}); if (options.signal?.aborted) stop();
    void this.serveLoop(server);
    try { while (server.accepting && !this.closed) await new Promise<void>(resolve => { server.stopped = resolve; if (!server.accepting || this.closed) resolve(); }); const end = performance.now() + drain;
      while (server.active.size || server.polling || this.retained(server)) { this.takeRetained(server); if (performance.now() >= end) throw new DrainTimeout(server.active.size + server.polling + [...this.pending.values()].filter(entry => entry.request?.envelope.to === server.inbox).length); await pause(); }
      if (server.error) throw server.error;
    } finally { server.accepting = false; options.signal?.removeEventListener('abort',stop); if (this.serving === server) this.serving = undefined; }
  }
  stop(): void { this.check(); if (this.serving) this.halt(this.serving); }
  async close(): Promise<void> { if (this.closed) return; this.closed = true; if (this.serving) this.halt(this.serving); for (const entry of this.pending.values()) entry.fail(new BusClosed()); this.pending.clear(); this.transport.close(); }
}
