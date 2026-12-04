// The catch-up's persisted state, in its own string key on the agent's record,
// apart from the reply router's state and its budget: per subscribed channel,
// the last-delivered ts and at most CATCHUP_CAPS.threads watched roots, each
// kept for routeLifetimeMs. A value that does not read is no state at all:
// the next pass seeds from now (no backfill), never a crash.
import { routeLifetimeMs } from "../shared/router.ts";
import { CATCHUP_CAPS } from "./catchup.ts";

export const CATCHUP_KEY = "catchup";

type Root = { ts: string; at: number };
type State = { ts: Record<string, string>; roots: Record<string, Root[]> };

const isTs = (v: unknown): v is string => typeof v === "string" && /^[0-9]+(\.[0-9]+)?$/.test(v);

/** The stored text as state; undefined when it is missing or does not read. */
export function parseCatchup(raw: string | undefined): State | undefined {
  if (raw === undefined) return undefined;
  let v: any;
  try { v = JSON.parse(raw); } catch { return undefined; }
  if (!v || typeof v !== "object" || Array.isArray(v) || !v.ts || typeof v.ts !== "object" || Array.isArray(v.ts)) return undefined;
  const state: State = { ts: {}, roots: {} };
  // A channel's mark is kept as stored, even when it is not a ts: the catch-up
  // reads a corrupt one as the 24-hour window.
  for (const [channel, ts] of Object.entries(v.ts)) if (typeof ts === "string") state.ts[channel] = ts;
  if (v.roots && typeof v.roots === "object" && !Array.isArray(v.roots)) {
    for (const [channel, list] of Object.entries(v.roots)) {
      if (!Array.isArray(list)) continue;
      const roots = list.filter((r: any) => r && isTs(r.ts) && typeof r.at === "number" && Number.isFinite(r.at)).map((r: any) => ({ ts: r.ts, at: r.at }));
      if (roots.length) state.roots[channel] = roots;
    }
  }
  return state;
}

export type CatchupStoreDeps = {
  get(): Promise<string | undefined>;
  set(value: string): Promise<void>;
  now?(): number;
  log(line: string): void;
};

/** One writer, the agent: the state is read once and written through, every
 *  write in order. A failed read or write is logged and never thrown, so a
 *  delivered message is never reported failed for its bookkeeping. */
export class CatchupStore {
  private state: Promise<State | undefined> | undefined;
  private tail: Promise<unknown> = Promise.resolve();
  constructor(private readonly deps: CatchupStoreDeps) {}

  private now(): number { return (this.deps.now ?? Date.now)(); }

  private load(): Promise<State | undefined> {
    this.state ??= this.deps.get().then(parseCatchup, e => {
      this.deps.log(`catch-up: its state could not be read (${e instanceof Error ? e.message : "error"}); starting from now`);
      return undefined;
    });
    return this.state;
  }

  /** Change the state and write it, in order; a write that fails is logged. */
  private change(edit: (s: State) => boolean): Promise<void> {
    const next = this.tail.then(async () => {
      const state = (await this.load()) ?? { ts: {}, roots: {} };
      this.state = Promise.resolve(state);
      if (!edit(state)) return;
      try { await this.deps.set(JSON.stringify(state)); }
      catch (e) { this.deps.log(`catch-up: its state could not be saved (${e instanceof Error ? e.message : "error"})`); }
    });
    this.tail = next.catch(() => {});
    return next.catch(() => {});
  }

  private prune(state: State, channel: string): Root[] {
    const floor = this.now() - routeLifetimeMs;
    const roots = (state.roots[channel] ?? []).filter(r => r.at > floor).sort((a, b) => Number(b.ts) - Number(a.ts)).slice(0, CATCHUP_CAPS.threads);
    if (roots.length) state.roots[channel] = roots; else delete state.roots[channel];
    return roots;
  }

  /** The marks; undefined before any was stored, or when the state does not read. */
  async loadTs(): Promise<Record<string, string> | undefined> {
    await this.tail;
    const state = await this.load();
    return state ? { ...state.ts } : undefined;
  }

  /** Advance a subscribed channel's mark; it never moves back. */
  saveTs(channel: string, ts: string): Promise<void> {
    if (!isTs(ts)) return Promise.resolve();
    return this.change(state => {
      const was = state.ts[channel];
      if (isTs(was) && Number(was) >= Number(ts)) return false;
      state.ts[channel] = ts;
      return true;
    });
  }

  /** Remember a watched root, newest first, at most CATCHUP_CAPS.threads a channel. */
  rememberRoot(channel: string, ts: string): Promise<void> {
    if (!isTs(ts)) return Promise.resolve();
    return this.change(state => {
      const roots = (state.roots[channel] ?? []).filter(r => r.ts !== ts);
      roots.push({ ts, at: this.now() });
      state.roots[channel] = roots;
      this.prune(state, channel);
      return true;
    });
  }

  /** A channel's watched roots within their lifetime, newest first. */
  async loadRoots(channel: string): Promise<string[]> {
    await this.tail;
    const state = await this.load();
    if (!state) return [];
    return (state.roots[channel] ?? []).filter(r => r.at > this.now() - routeLifetimeMs).sort((a, b) => Number(b.ts) - Number(a.ts)).slice(0, CATCHUP_CAPS.threads).map(r => r.ts);
  }

  /** Keep only the subscribed channels: a channel no subscription names keeps
   *  no mark and no roots. The caller saves only for subscribed channels. */
  retain(channels: string[]): Promise<void> {
    const subscribed = new Set(channels);
    return this.change(state => {
      let changed = false;
      for (const channel of Object.keys(state.ts)) if (!subscribed.has(channel)) { delete state.ts[channel]; changed = true; }
      for (const channel of Object.keys(state.roots)) {
        const before = state.roots[channel]!.length;
        if (!subscribed.has(channel)) { delete state.roots[channel]; changed = true; continue; }
        if (this.prune(state, channel).length !== before) changed = true;
      }
      return changed;
    });
  }
}
