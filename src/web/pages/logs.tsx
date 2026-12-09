// The Logs page (LOGW1): #eventlog's entries, and each #eventlog/<instance>
// the visitor can see, read as the visitor.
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
/** Instances read per view, the main one included. */
const MAX_INSTANCES = 20;
const LEVELS = { alert: ["alert"], "warning+": ["alert", "warning"], "notice+": ["alert", "warning", "notice"] } as const;
type LevelFilter = keyof typeof LEVELS;
type Row = EventEntry & { log: string; inst: string };
/** A selected instance is read in full; an unselected one gives only its
 *  `list`: each log's live counts by level. */
type Listed = { listed: Record<string, Record<string, number>> };
type Read = { rows: Row[]; logs: string[]; missed: string[] } | Listed | { problem: "not allowed" | "unavailable" };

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

/** The other instances: each visible #eventlog/<instance> in the main one's
 *  spelling, bare or at its realm; never another realm's. */
async function otherInstances(ctx: Ctx, main: Rec, b: Bound): Promise<Rec[]> {
  const realm = main.name.includes("@") ? main.name.slice(main.name.indexOf("@")) : "";
  try {
    const all = await ctx.ls(b.signal);
    return all.filter(r => r.kind === "agent" && /^#eventlog\/[^/@]+(@[^/@]+)?$/.test(r.name) && (!r.name.includes("@") || r.name.endsWith(realm) && realm !== ""))
      .sort((x, y) => x.name.localeCompare(y.name)).slice(0, MAX_INSTANCES - 1);
  } catch { return []; }
}

/** An instance's short name: #eventlog or #eventlog/<instance>, without the realm. */
const short = (name: string) => name.includes("@") ? name.slice(0, name.indexOf("@")) : name;

async function ask(ctx: Ctx, to: string, body: object, b: Bound): Promise<unknown> {
  const wait = b.deadline - Date.now();
  if (wait <= 0 || b.signal.aborted) return;
  const answer = await ctx.call(to, JSON.stringify(body), wait, undefined, { signal: b.signal, deadline: b.deadline });
  if (answer.kind !== "answer" || new TextEncoder().encode(answer.body).length > 1024 * 1024) return;
  try { return JSON.parse(answer.body); } catch { return; }
}

const forbidden = (v: unknown) => object(v) && object(v.error) && v.error.code === "forbidden";

/** Reads one instance as the visitor: in full, or only its `list` when not
 *  selected. Only what the instance answers is shown: a refusal is
 *  "not allowed", never an empty log. */
export async function readInstance(ctx: Ctx, to: string, deadline: Bound, full = true): Promise<Read> {
  try {
    const list = await ask(ctx, to, { method: "list" }, deadline);
    if (forbidden(list)) return { problem: "not allowed" };
    if (!object(list) || !Array.isArray(list.logs)) return { problem: "unavailable" };
    const logs = list.logs.map(l => object(l) && typeof l.log === "string" ? l.log : "").filter(Boolean).slice(0, MAX_LOGS);
    if (!full) {
      const listed: Listed["listed"] = {};
      for (const l of list.logs.slice(0, MAX_LOGS)) if (object(l) && typeof l.log === "string" && l.log) {
        listed[l.log] = Object.fromEntries(Object.entries(object(l.counts) ? l.counts : {}).filter(([, n]) => Number.isSafeInteger(n) && (n as number) >= 0)) as Record<string, number>;
      }
      return { listed };
    }
    const rows: Row[] = [], missed: string[] = [];
    const queue = [...logs];
    const worker = async () => {
      for (let log = queue.shift(); log !== undefined; log = queue.shift()) {
        let value: unknown;
        try { value = await ask(ctx, to, { method: "read", log }, deadline); } catch { value = undefined; }
        const read = readLog(value, log);
        if (!read) { missed.push(log); continue; }
        for (const entries of Object.values(read.rings)) for (const e of entries) rows.push({ ...e, log, inst: to });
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
  // The visitor's name comes from the frame, under its own bound.
  const main = await mainInstance(ctx, b);
  const instances = main ? [main, ...await otherInstances(ctx, main, b)] : [];
  // The page opens on the main instance alone; `inst` names the selected ones.
  const asked = new Set(ctx.q("inst").split(",").map(s => s.trim()).filter(Boolean));
  let selected = instances.filter(i => asked.has(short(i.name))).map(i => i.name);
  if (!selected.length && main) selected = [main.name];
  // All under the one bound: each selected instance is read in full; each
  // other one sends only `list`, whose live counts its tag shows.
  const reads = new Map((await Promise.all(instances.map(async i => [i.name, await readInstance(ctx, i.name, b, selected.includes(i.name))] as const))));
  const instParam = selected.length === 1 && selected[0] === main?.name ? "" : selected.map(short).join(",");
  const q = ctx.q("q").trim(), needle = q.toLowerCase();
  const level: LevelFilter = Object.hasOwn(LEVELS, ctx.q("level")) ? ctx.q("level") as LevelFilter : "notice+";
  const levelParam = level === "notice+" ? "" : level;
  const ok = (name: string) => { const r = reads.get(name); return r && "rows" in r ? r : undefined; };
  const data = selected.map(ok).filter(r => r !== undefined);
  const allLogs = [...new Set(data.flatMap(d => d.logs))].sort();
  const log = allLogs.includes(ctx.q("log")) ? ctx.q("log") : "";
  const params = { inst: instParam, q, level: levelParam, log };
  const levelOk = (r: Row) => (LEVELS[level] as readonly string[]).includes(r.level);
  const textOk = (r: Row) => !needle || r.text.toLowerCase().includes(needle);
  const logOk = (r: Row) => !log || r.log === log;
  // Each filter counts against the others, before paging.
  const instCounts = new Map<string, number>();
  for (const i of instances) {
    const r = reads.get(i.name), d = ok(i.name);
    if (d) instCounts.set(i.name, d.rows.filter(r => levelOk(r) && textOk(r) && logOk(r)).length);
    // An unselected instance's live counts follow the level and log filters;
    // its text is not read, so a search leaves its tag uncounted.
    else if (r && "listed" in r && !needle) instCounts.set(i.name, Object.entries(r.listed).filter(([l]) => !log || l === log)
      .reduce((sum, [, c]) => sum + LEVELS[level].reduce((n, lv) => n + (c[lv] ?? 0), 0), 0));
  }
  const logCounts = new Map<string, number>(allLogs.map(l => [l, 0]));
  const levelCounts = Object.fromEntries(Object.keys(LEVELS).map(l => [l, 0])) as Record<LevelFilter, number>;
  const rows: Row[] = [];
  const fetched = data.flatMap(d => d.rows);
  for (const r of fetched) {
    if (levelOk(r) && textOk(r)) logCounts.set(r.log, (logCounts.get(r.log) ?? 0) + 1);
    if (logOk(r) && textOk(r)) for (const l of Object.keys(LEVELS) as LevelFilter[]) if ((LEVELS[l] as readonly string[]).includes(r.level)) levelCounts[l]++;
    if (logOk(r) && levelOk(r) && textOk(r)) rows.push(r);
  }
  // Newest first across instances: the latest occurrence, then the greater id.
  rows.sort((a, b) => b.last_at.localeCompare(a.last_at) || b.id - a.id || a.inst.localeCompare(b.inst) || a.log.localeCompare(b.log));
  const filtered = !!(q || levelParam || log);
  const pages = Math.max(1, Math.ceil(rows.length / PAGE));
  const pageNo = Math.min(pages, Math.max(1, Math.floor(Number(ctx.q("page"))) || 1));
  const shown = rows.slice((pageNo - 1) * PAGE, pageNo * PAGE);
  const clear = url(instParam ? { inst: instParam } : {});
  const many = instances.length > 1;
  const toggle = (name: string) => {
    const next = selected.includes(name) ? selected.filter(n => n !== name) : [...selected, name];
    const names = instances.filter(i => next.includes(i.name)).map(i => short(i.name));
    return url({ ...params, inst: names.length === 1 && names[0] === short(main!.name) || !names.length ? undefined : names.join(","), log: undefined, page: undefined });
  };
  const problems = selected.map(name => [name, reads.get(name)] as const).filter(([, r]) => r && "problem" in r) as [string, { problem: string }][];
  const body = <>
    <PageHead icon={<Icon name="scroll-text" />} title="Logs"
      help={<Help id="logs-help" label="About Logs" title="Logs" items={[
        "#eventlog's live entries and those of each #eventlog/<instance> you can see, newest first, read as you: only what each lets you read.",
        "The page opens on the main #eventlog; select an instance to add its entries.",
        "Read only: writing, pulling, cleaning and subscriptions stay with the agent's own calls.",
        "Each instance, log tag and level counts the entries matching the other filters, before paging; an unselected instance counts from its live totals, and not during a search.",
      ]} />} />
    {!main ? <Empty icon="scroll-text" title="No #eventlog visible to you">The Logs page reads the <code>#eventlog</code> agent; its record is not visible to you.</Empty>
      : <>
        {many ? <Tabs label="Instances" items={instances.map(i => {
          const r = reads.get(i.name);
          return { href: toggle(i.name), text: r && !("problem" in r) ? short(i.name) : `${short(i.name)} (${r?.problem === "not allowed" ? "no access" : "unavailable"})`, count: instCounts.get(i.name), current: selected.includes(i.name) };
        })} /> : null}
        {problems.map(([name, r]) => r.problem === "not allowed"
          ? <p data-logs-not-allowed>Not allowed: <code>{name}</code> gives you no log data. Its Owner, Maintainers, <code>read</code> or <code>write</code> may read it.</p>
          : <p data-logs-unavailable>Unavailable: <code>{name}</code> gave no list within {LOG_WAIT_MS / 1000} s.</p>)}
        {!data.length ? null : <>
        <Tabs label="Logs" items={[
          { href: url({ ...params, log: undefined }), text: "All", count: [...logCounts.values()].reduce((a, b) => a + b, 0), current: !log },
          ...[...logCounts].map(([l, count]) => ({ href: url({ ...params, log: l }), text: l, count, current: log === l })),
        ]} />
        <form class="toolbar record-search" method="get" action="/logs">
          <div class="search"><Icon name="search" /><label for="logs-query" class="sr-only">Search entries</label>
            <input id="logs-query" type="search" name="q" value={q} placeholder="Search entry text" /></div>
          {[["inst", instParam], ["level", levelParam], ["log", log]].map(([n, v]) => v ? <input type="hidden" name={n} value={v} /> : null)}
        </form>
        <div class="toolbar filters">
          <Segmented label="Level" items={(Object.keys(LEVELS) as LevelFilter[]).map(l => ({ href: url({ ...params, level: l === "notice+" ? undefined : l }), text: `${l} (${number(levelCounts[l])})`, current: level === l, disabled: levelCounts[l] === 0 }))} />
        </div>
        {data.some(d => d.missed.length) ? <p class="muted small" data-logs-missed>Not read in time or refused: {data.flatMap((d, n) => d.missed.map(m => many ? `${short(selected.filter(x => ok(x))[n]!)} ${m}` : m)).join(", ")}.</p> : null}
        {filtered ? <p class="muted small" data-logs-fetched>Counts from the last {number(fetched.length)} entries fetched.</p> : null}
        {rows.length === 0 ? <Empty icon="filter" title={fetched.length ? "No entries match these filters" : "No live entries"} action={filtered ? <a class="btn" href={clear}>Clear filters</a> : undefined}>
            {fetched.length ? "Change the filters above or clear them." : <>Entries appear here as they are written to the selected instances.</>}</Empty>
          : <>
            <div class="results-line"><span>Showing {(pageNo - 1) * PAGE + 1}–{Math.min(pageNo * PAGE, rows.length)} of {number(rows.length)} entries from {selected.filter(n => ok(n)).map((n, i) => <>{i ? ", " : ""}<code>{n}</code></>)}.</span>{filtered ? <a href={clear}>Clear filters</a> : null}</div>
            <div class="table-wrap"><div class="table-scroll"><table class="data stack record-table">
              <thead><tr><th>Time</th><th>Level</th>{many ? <th>Instance</th> : null}<th>Log</th><th>Text</th><th class="num">Id</th><th class="num">Repeats</th></tr></thead>
              <tbody>{shown.map(r => <tr data-log-entry={`${r.log}:${r.id}`} data-instance={short(r.inst)}>
                <td data-label="Time"><time datetime={r.last_at}>{stamp(r.last_at)}</time></td>
                <td data-label="Level"><Pill tone={tone(r.level)}>{r.level}</Pill></td>
                {many ? <td data-label="Instance"><code>{short(r.inst)}</code></td> : null}
                <td data-label="Log"><code>{r.log}</code></td>
                <td data-label="Text">{r.text}</td>
                <td data-label="Id" class="num">{number(r.id)}</td>
                <td data-label="Repeats" class="num">{r.count > 1 ? number(r.count) : <Muted>—</Muted>}</td>
              </tr>)}</tbody>
            </table></div></div>
            {pages > 1 ? <Pager label="Log pages" prev={pageNo > 1 ? url({ ...params, page: String(pageNo - 1) }) : undefined} next={pageNo < pages ? url({ ...params, page: String(pageNo + 1) }) : undefined}>Page {pageNo} of {pages}</Pager> : null}
          </>}
        </>}
      </>}
  </>;
  return respond(ctx, { title: "Logs", section: "logs", signedIn: true }, body);
}

export const handlers = { logsPage };
