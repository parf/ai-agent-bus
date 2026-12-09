// The Logs page (LOGW1): the main #eventlog's entries, read as the visitor.
// Read only: it sends `list` and `read`, never write, pull, clean or sub.
import { h, Fragment } from "../jsx.ts";
import { Refusal, type Ctx, type Rec } from "../ctx.ts";
import { pathOf } from "../capabilities.ts";
import { respond } from "../ui/frame.tsx";
import { Empty, Help, Icon, Muted, PageHead, Pager, Pill, Segmented, Tabs } from "../ui/kit.tsx";
import { readLog, type EventEntry } from "../agent-events.tsx";
import { PAGE_SIZE as PAGE } from "../pagination.ts";
import { number, stamp } from "../format.ts";

/** The #eventlog requests (its lookup, list and reads, each send and
 *  consume) share this one bound. The frame's own waits are not under it. */
export const LOG_WAIT_MS = 5000;
/** Reads in flight at once, and logs read per view (an instance keeps at most 100). */
const PARALLEL = 6, MAX_LOGS = 100;
const LEVELS = { alert: ["alert"], "warning+": ["alert", "warning"], "notice+": ["alert", "warning", "notice"] } as const;
type LevelFilter = keyof typeof LEVELS;
type Row = EventEntry & { log: string };
type Read = { rows: Row[]; logs: string[]; missed: string[] } | { problem: "not allowed" | "unavailable" };

const object = (v: unknown): v is Record<string, unknown> => !!v && typeof v === "object" && !Array.isArray(v);

type Bound = { deadline: number; signal: AbortSignal };
const bound = (): Bound => ({ deadline: Date.now() + LOG_WAIT_MS, signal: AbortSignal.timeout(LOG_WAIT_MS) });

/** The main instance: the record the visitor's own lookup of #eventlog finds,
 *  as the daemon resolves the name; undefined when they cannot see one. */
async function mainInstance(ctx: Ctx, b: Bound): Promise<Rec | undefined> {
  try {
    const rec = await ctx.bus<Rec>("GET", pathOf("record.lookup"), { query: { name: "#eventlog" }, signal: b.signal, timeoutMs: Math.max(1, b.deadline - Date.now()) });
    return rec?.kind === "agent" ? rec : undefined;
  } catch { return; }
}

async function ask(ctx: Ctx, to: string, body: object, b: Bound): Promise<unknown> {
  const wait = b.deadline - Date.now();
  if (wait <= 0 || b.signal.aborted) return;
  const answer = await ctx.call(to, JSON.stringify(body), wait, undefined, { signal: b.signal, deadline: b.deadline });
  if (answer.kind !== "answer" || new TextEncoder().encode(answer.body).length > 1024 * 1024) return;
  try { return JSON.parse(answer.body); } catch { return; }
}

const forbidden = (v: unknown) => object(v) && object(v.error) && v.error.code === "forbidden";

/** Reads one instance as the visitor. Only what the instance answers is shown:
 *  a refusal is "not allowed", never an empty log. */
export async function readInstance(ctx: Ctx, to: string, deadline: Bound): Promise<Read> {
  try {
    const list = await ask(ctx, to, { method: "list" }, deadline);
    if (forbidden(list)) return { problem: "not allowed" };
    if (!object(list) || !Array.isArray(list.logs)) return { problem: "unavailable" };
    const logs = list.logs.map(l => object(l) && typeof l.log === "string" ? l.log : "").filter(Boolean).slice(0, MAX_LOGS);
    const rows: Row[] = [], missed: string[] = [];
    const queue = [...logs];
    const worker = async () => {
      for (let log = queue.shift(); log !== undefined; log = queue.shift()) {
        let value: unknown;
        try { value = await ask(ctx, to, { method: "read", log }, deadline); } catch { value = undefined; }
        const read = readLog(value, log);
        if (!read) { missed.push(log); continue; }
        for (const entries of Object.values(read.rings)) for (const e of entries) rows.push({ ...e, log });
      }
    };
    await Promise.all(Array.from({ length: Math.min(PARALLEL, logs.length) }, worker));
    // Newest first: the latest occurrence, then the greater id.
    rows.sort((a, b) => b.last_at.localeCompare(a.last_at) || b.id - a.id || a.log.localeCompare(b.log));
    return { rows, logs, missed: missed.sort() };
  } catch (e) {
    return { problem: e instanceof Refusal && e.status === 403 ? "not allowed" : "unavailable" };
  }
}

function url(p: Record<string, string | undefined>): string {
  const q = new URLSearchParams();
  for (const [k, v] of Object.entries(p)) if (v) q.set(k, v);
  return q.size ? `/logs?${q}` : "/logs";
}

const tone = (level: string) => level === "alert" ? "bad" : level === "warning" ? "warn" : "";

async function logsPage(ctx: Ctx): Promise<Response> {
  const b = bound();
  // The shared status is not waited on past the bound here; the frame's own wait for it is not covered.
  const timeUp = new Promise<undefined>(resolve => b.signal.addEventListener("abort", () => resolve(undefined), { once: true }));
  const [st, main] = await Promise.all([Promise.race([ctx.status().catch(() => undefined), timeUp]), mainInstance(ctx, b)]);
  const read = main ? await readInstance(ctx, main.name, b) : undefined;
  const q = ctx.q("q").trim(), needle = q.toLowerCase();
  const level: LevelFilter = Object.hasOwn(LEVELS, ctx.q("level")) ? ctx.q("level") as LevelFilter : "notice+";
  const levelParam = level === "notice+" ? "" : level;
  const data = read && "rows" in read ? read : undefined;
  const log = data?.logs.includes(ctx.q("log")) ? ctx.q("log") : "";
  const params = { q, level: levelParam, log };
  const levelOk = (r: Row) => (LEVELS[level] as readonly string[]).includes(r.level);
  const textOk = (r: Row) => !needle || r.text.toLowerCase().includes(needle);
  // Each filter counts against the others, before paging.
  const logCounts = new Map<string, number>(data?.logs.map(l => [l, 0]));
  const levelCounts = Object.fromEntries(Object.keys(LEVELS).map(l => [l, 0])) as Record<LevelFilter, number>;
  const rows: Row[] = [];
  for (const r of data?.rows ?? []) {
    if (levelOk(r) && textOk(r)) logCounts.set(r.log, (logCounts.get(r.log) ?? 0) + 1);
    if ((!log || r.log === log) && textOk(r)) for (const l of Object.keys(LEVELS) as LevelFilter[]) if ((LEVELS[l] as readonly string[]).includes(r.level)) levelCounts[l]++;
    if ((!log || r.log === log) && levelOk(r) && textOk(r)) rows.push(r);
  }
  const filtered = !!(q || levelParam || log);
  const pages = Math.max(1, Math.ceil(rows.length / PAGE));
  const pageNo = Math.min(pages, Math.max(1, Math.floor(Number(ctx.q("page"))) || 1));
  const shown = rows.slice((pageNo - 1) * PAGE, pageNo * PAGE);
  const clear = url({});
  const body = <>
    <PageHead icon={<Icon name="scroll-text" />} title="Logs"
      help={<Help id="logs-help" label="About Logs" title="Logs" items={[
        "The main #eventlog's live entries, newest first, read as you: only what it lets you read.",
        "Read only: writing, pulling, cleaning and subscriptions stay with the agent's own calls.",
        "Each log tag and level counts the entries matching the other filters, before paging.",
      ]} />} />
    {!main ? <Empty icon="scroll-text" title="No #eventlog visible to you">The Logs page reads the <code>#eventlog</code> agent; its record is not visible to you.</Empty>
      : !data ? read && "problem" in read && read.problem === "not allowed"
        ? <p data-logs-not-allowed>Not allowed: <code>{main.name}</code> gives you no log data. Its Owner, Maintainers, <code>read</code> or <code>write</code> may read it.</p>
        : <p data-logs-unavailable>Unavailable: <code>{main.name}</code> gave no list within {LOG_WAIT_MS / 1000} s.</p>
      : <>
        <Tabs label="Logs" items={[
          { href: url({ ...params, log: undefined }), text: "All", count: [...logCounts.values()].reduce((a, b) => a + b, 0), current: !log },
          ...[...logCounts].map(([l, count]) => ({ href: url({ ...params, log: l }), text: l, count, current: log === l })),
        ]} />
        <form class="toolbar record-search" method="get" action="/logs">
          <div class="search"><Icon name="search" /><label for="logs-query" class="sr-only">Search entries</label>
            <input id="logs-query" type="search" name="q" value={q} placeholder="Search entry text" /></div>
          {[["level", levelParam], ["log", log]].map(([n, v]) => v ? <input type="hidden" name={n} value={v} /> : null)}
        </form>
        <div class="toolbar filters">
          <Segmented label="Level" items={(Object.keys(LEVELS) as LevelFilter[]).map(l => ({ href: url({ ...params, level: l === "notice+" ? undefined : l }), text: `${l} (${number(levelCounts[l])})`, current: level === l, disabled: levelCounts[l] === 0 }))} />
        </div>
        {data.missed.length ? <p class="muted small" data-logs-missed>Not read in time or refused: {data.missed.join(", ")}.</p> : null}
        {filtered ? <p class="muted small" data-logs-fetched>Counts from the last {number(data.rows.length)} entries fetched.</p> : null}
        {rows.length === 0 ? <Empty icon="filter" title={data.rows.length ? "No entries match these filters" : "No live entries"} action={filtered ? <a class="btn" href={clear}>Clear filters</a> : undefined}>
            {data.rows.length ? "Change the filters above or clear them." : <>Entries appear here as they are written to <code>{main.name}</code>.</>}</Empty>
          : <>
            <div class="results-line"><span>Showing {(pageNo - 1) * PAGE + 1}–{Math.min(pageNo * PAGE, rows.length)} of {number(rows.length)} entries from <code>{main.name}</code>.</span>{filtered ? <a href={clear}>Clear filters</a> : null}</div>
            <div class="table-wrap"><div class="table-scroll"><table class="data stack record-table">
              <thead><tr><th>Time</th><th>Level</th><th>Log</th><th>Text</th><th class="num">Id</th><th class="num">Repeats</th></tr></thead>
              <tbody>{shown.map(r => <tr data-log-entry={`${r.log}:${r.id}`}>
                <td data-label="Time"><time datetime={r.last_at}>{stamp(r.last_at)}</time></td>
                <td data-label="Level"><Pill tone={tone(r.level)}>{r.level}</Pill></td>
                <td data-label="Log"><code>{r.log}</code></td>
                <td data-label="Text">{r.text}</td>
                <td data-label="Id" class="num">{number(r.id)}</td>
                <td data-label="Repeats" class="num">{r.count > 1 ? number(r.count) : <Muted>—</Muted>}</td>
              </tr>)}</tbody>
            </table></div></div>
            {pages > 1 ? <Pager label="Log pages" prev={pageNo > 1 ? url({ ...params, page: String(pageNo - 1) }) : undefined} next={pageNo < pages ? url({ ...params, page: String(pageNo + 1) }) : undefined}>Page {pageNo} of {pages}</Pager> : null}
          </>}
      </>}
  </>;
  return respond(ctx, { title: "Logs", section: "logs", signedIn: true, you: st?.you ?? "" }, body);
}

export const handlers = { logsPage };
