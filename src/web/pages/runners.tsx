import { Json } from "../ui/json.tsx";
import { TagBadges } from "../ui/tags.tsx";
// /runners and /runner: the runners the visitor may see, each one's status
// asked of the runner itself, and its agents linked to their own pages
// (Plans/R1.0-Release/runner/web-face.md#goal). The face is a client of the
// runner and nothing more: every observation is the runner's answer, every
// action a call the runner's ACL decides — its controls and the host's files
// (docs/runner/operations.md#controlling-one-agent) — and no record is edited here.
import { h, Fragment, render, type Child } from "../jsx.ts";
import { Ctx, LocalProblem, NotFound, Refusal, Unreachable, type CallResult, type Rec } from "../ctx.ts";
import { DANGER_FIELD, verbCall } from "../capabilities.ts";
import { respond } from "../ui/frame.tsx";
import { Icon, Help, Name, PageHead, Card, Facts, Pill, Empty, Muted, DescrRow, Button, KindIcon, DocumentationLink, Pager, recordHref } from "../ui/kit.tsx";
import { html, redirect } from "../http.ts";
import { number, relative, stamp } from "../format.ts";
import { PAGE_SIZE } from "../pagination.ts";
import { recordTags } from "../tags.ts";

/** A runner is the host runner's `#runner` or `#runner/<instance>`, bare or with its realm (Plans/R1.0-Release/DECISIONS.md#recorded-decisions, RD84); a tag never makes one. */
export { isRunner } from "../agent-call.ts";
import { isRunner, runnerRealm } from "../agent-call.ts";
import { existsSync } from "node:fs";
import { dirname, join } from "node:path";

/** How long each call waits for the runner, in ms; tests shorten them. */
export const waits = { status: 10_000, chooser: 3_000, reload: 30_000, control: 30_000, file: 10_000, install: 120_000 };

/** The calls that take one agent (docs/runner/operations.md#controlling-one-agent). */
const CONTROLS = ["start", "stop", "restart", "enable", "disable"];
/** Each control's capability; stop and disable are posted from the danger zone. */
const CONTROL_CAPABILITY: Record<string, string> = { start: "agent.start", stop: "agent.stop", restart: "agent.restart", enable: "agent.enable", disable: "agent.disable" };

type Exit = { code: number; at?: string; reason?: string };
type AgentRow = {
  name: string; enabled: boolean; state: string; reason?: string; processes?: { running: number; min: number; max: number };
  // Protection and lifecycle fields are absent when unknown.
  serves?: "runner" | "itself"; sandbox?: "on" | "off"; limits?: { memory_bytes?: number; processes?: number; files?: number; disk_bytes?: number };
  started_at?: string; last_exit?: Exit;
  // Where its code is: inside the status's agent_dir only for a writable package.
  agent_dir?: string;
  // Its agents.json key names its files and controls.
  key: string;
};
type Answer = { runner?: string; version?: string; error?: string; agents?: AgentRow[]; started_at?: string; agent_dir?: string; runner_dir?: string };

/** Only current runner rows can identify agents and their controls. */
export function currentRunnerAnswer(value: unknown): value is Answer {
  if (!value || typeof value !== "object" || Array.isArray(value)) return false;
  const agents = (value as {agents?: unknown}).agents;
  return Array.isArray(agents) && agents.every(row => row !== null && typeof row === "object" && !Array.isArray(row)
    && typeof row.key === "string" && row.key.trim() !== ""
    && typeof row.name === "string" && row.name.trim() !== ""
    && typeof row.state === "string" && row.state.trim() !== ""
    && typeof row.enabled === "boolean");
}

const bytes = (n?: number) => n == null ? "" : n >= 1 << 30 ? `${+(n / (1 << 30)).toFixed(1)} GiB` : `${Math.round(n / (1 << 20))} MiB`;

/** The sandbox and the limits it enforces; nothing when the runner does not say. */
function protection(a: AgentRow) {
  if (a.sandbox === "off") return <Pill tone="warn">sandbox off</Pill>;
  if (a.sandbox !== "on") return <Muted>—</Muted>;
  const l = a.limits ?? {};
  // Memory and processes are the cgroup's, held while the agent runs, and open
  // files each process's, set by prlimit; each only when the runner reports it. Disk is
  // soft: measured when the runner starts or reloads the agent and after each
  // run, so a run can pass it; it is never shown as one of them.
  const held = [l.memory_bytes != null ? `${bytes(l.memory_bytes)} memory` : "", l.processes != null ? `${number(l.processes)} processes` : "", l.files != null ? `${number(l.files)} open files` : ""].filter(Boolean);
  const disk = l.disk_bytes != null ? `${bytes(l.disk_bytes)} disk, soft: checked at start and after each run` : "";
  return <><Pill tone="ok">sandbox</Pill>{held.length ? <> <Muted><span data-limits>{held.join(" · ")}</span></Muted></> : null}{disk ? <> <Muted><span data-disk>{disk}</span></Muted></> : null}</>;
}

/** Display only the process counts that the runner actually supplied. */
function observedProcesses(a: AgentRow): AgentRow["processes"] {
  const p = a.processes;
  return p && Number.isSafeInteger(p.running) && p.running >= 0 && Number.isSafeInteger(p.max) && p.max >= 0 ? p : undefined;
}

/** A local inbox with observed readers omits queued when the count is zero. */
function observedQueue(r: Rec | undefined): number | undefined {
  if (!r || r.name.includes(":")) return undefined; // A mount reports remote readers but no queue depth.
  return r.queued ?? (r.readers == null ? undefined : 0);
}

/** The most recent exit, as the runner saw it. */
const exitText = (e: Exit) => `${e.code < 0 ? "killed by a signal" : `exit ${e.code}`}${e.at ? `, ${relative(e.at)}` : ""}`;

/** What one call to a runner observed: its parsed answer, or why there is none. */
type Observed = { answer: Answer; at: Date; said?: string } | { problem: string; uncertain?: boolean };

async function observe(ctx: Ctx, name: string, verb: string, waitMs: number, hide: (text: string) => string = t => t): Promise<Observed> {
  let r: CallResult;
  try { r = await ctx.call(name, verb, waitMs); }
  catch (e) {
    if (e instanceof Refusal) return { problem: `The bus refused the call: ${hide(e.detail)}` };
    // The send itself went unanswered: it may have arrived.
    if (e instanceof Unreachable) return { problem: "The daemon did not answer the call; it may still have been sent.", uncertain: true };
    throw e;
  }
  if (r.kind === "timeout") return { problem: `No answer within ${waitMs / 1000} s. The runner may be stopped or busy; nothing here says its agents are gone.`, uncertain: true };
  if (r.kind === "done") return { problem: "The runner finished and sent no answer.", uncertain: true };
  if (r.kind === "lost") return { problem: `The call was sent, and waiting for its answer failed: ${hide(r.why)}.`, uncertain: true };
  // Hidden before anything is cut: a cut could split what is hidden.
  const body = hide(r.body);
  // A status may be followed by a line of its own: remove says what it kept.
  const nl = body.indexOf("\n");
  const said = nl < 0 ? undefined : body.slice(nl + 1).trim() || undefined;
  try {
    const a = JSON.parse(nl < 0 ? body : body.slice(0, nl)) as Answer;
    if (currentRunnerAnswer(a)) return { answer: a, at: new Date(), said };
    return { problem: "The runner returned an unsupported status response; each agent needs key, name, state and enabled fields." };
  } catch {}
  // A runner's refusal of a verb is a text answer, shown as it said it.
  return { problem: `The runner answered: ${body.slice(0, 500)}` };
}

const href = (name: string) => `/runner?name=${encodeURIComponent(name)}`;

/** What on a runner needs a look, worst first; nothing when all is well. */
function alertsCard(agents: readonly AgentRow[], loadError: string | undefined, skew: number, nodeVersion?: string) {
  const items: { tone: string; text: any }[] = [];
  if (loadError) items.push({ tone: "bad", text: <>Nothing is loaded: <span data-load-error-alert>{loadError}</span></> });
  for (const a of agents.filter(a => a.state === "refused" || a.state === "unconfigured"))
    items.push({ tone: a.state === "refused" ? "bad" : "warn", text: <><code>{a.name}</code> is {a.state}{a.reason ? <>: {a.reason}</> : null}</> });
  for (const a of agents.filter(a => a.state === "stopped")) items.push({ tone: "warn", text: <><code>{a.name}</code> is stopped{a.reason ? <>: {a.reason}</> : null}</> });
  for (const a of agents.filter(a => a.sandbox === "off")) items.push({ tone: "warn", text: <><code>{a.name}</code> has its sandbox off: when it runs, it has the runner account's whole reach</> });
  for (const a of agents) {
    const failure = a.last_exit;
    if (!failure || !Number.isInteger(failure.code) || failure.code === 0) continue;
    items.push({ tone: "warn", text: <>Last nonzero exit for <code>{a.name}</code>: {exitText(failure)}{failure.reason ? <>: <code>{failure.reason}</code></> : null}</> });
  }
  if (skew < 0) items.push({ tone: "warn", text: <>The runner is older than this node's {nodeVersion}: restart it to update it</> });
  if (!items.length) return null;
  return <Card title="Alerts" icon="triangle-alert" id="alerts">
    <ul class="alerts" data-alerts>{items.map(i => <li data-tone={i.tone}><Pill tone={i.tone}>{i.tone === "bad" ? "error" : "warning"}</Pill> {i.text}</li>)}</ul>
  </Card>;
}

const STATE_TONE: Record<string, string> = { idle: "ok", "on demand": "ok", running: "accent", refused: "bad", unconfigured: "warn", disabled: "muted", stopped: "warn" };

/** Whether an agent's row has settled after an action (RW17): not mid-install,
 *  not short of the processes it keeps, not still draining after a stop. */
export function settled(a: AgentRow): boolean {
  if (a.state === "installing") return false;
  const p = a.processes;
  if (!p) return true;
  const down = a.state === "stopped" || a.state === "disabled";
  return down ? p.running === 0 : !(a.enabled && p.running < p.min);
}

/** The state part of an agent's status line: what a recheck replaces. */
function StatePart({ row }: { row: AgentRow }) {
  return <>{<Pill tone={STATE_TONE[row.state] ?? ""}>{row.state}</Pill>}{!row.enabled && row.state !== "disabled" ? <Muted>not enabled</Muted> : null}
    {settled(row) ? <span hidden data-settled></span> : null}</>;
}

const stateHref = (name: string, key: string) => `/runner-agent-state?name=${encodeURIComponent(name)}&key=${encodeURIComponent(key)}`;

/** GET /runner-agent-state: one agent's state, from a fresh status read as the
 *  visitor — the same call and rights the Manage page uses — rendered as an
 *  escaped fragment for the page's recheck after an action (RW17). Empty when
 *  the runner does not answer, names no such agent, or the visitor may not see
 *  the agent's record. */
async function agentState(ctx: Ctx): Promise<Response> {
  const rec = await runnerFor(ctx);
  const key = ctx.q("key");
  if (!KEY.test(key)) throw new LocalProblem(400, "an agent's key is <agent> or <agent>/<instance>");
  const [o, all] = await Promise.all([observe(ctx, rec.name, verbCall(ctx, "runner.status"), waits.status), ctx.records()]);
  const row = "answer" in o ? o.answer.agents?.find(a => a.key === key) : undefined;
  // As the runner page: only an agent whose record the visitor may see.
  const visible = row && all.some(r => r.kind === "agent" && r.name === row.name);
  return html(visible ? render(<StatePart row={row} />) : "");
}

async function runnersPage(ctx: Ctx): Promise<Response> {
  const [st, all] = await Promise.all([ctx.status(), ctx.records()]);
  const runners = all.filter(isRunner).sort((a, b) => a.name.localeCompare(b.name));
  const visibleAgents = new Set(all.filter(r => r.kind === "agent").map(r => r.name));
  // Exactly one: straight to it, from this visitor's own set, never stored
  // (every answer of this face is no-store).
  if (runners.length === 1) return redirect(href(runners[0]!.name), 301);
  const seen = await Promise.all(runners.map(r => r.status === "inactive" ? Promise.resolve(undefined) : observe(ctx, r.name, verbCall(ctx, "runner.status"), waits.chooser)));
  const body = <>
    <PageHead icon={<Icon name="server" />} title="Runners"
      help={<Help id="runners-help" label="About Runners" title="Runners" items={[
        "A runner is a person's agent that keeps other agents running on a host.",
        "Each row is asked for its status as you open the page; nothing is remembered between visits.",
      ]} />} />
    {runners.length === 0 ? <Empty icon="server" title="No runners you can see"
        action={<DocumentationLink label="Set up a runner" target="runner/setup.md#the-host-runner" />}>
        A runner appears here once one is set up and its access list admits you.
      </Empty>
      : <div class="table-wrap"><div class="table-scroll"><table class="data stack record-table">
        <thead><tr><th>Runner</th><th>Owner</th><th>Answer</th><th>Visible agents</th></tr></thead>
        <tbody>{runners.map((r, i) => {
          const o = seen[i];
          return <><tr data-runner={r.name}>
            <td data-label="Runner"><div class="rec-cell"><KindIcon kind="agent" /><a href={href(r.name)}><code>{r.name}</code></a></div></td>
            <td data-label="Owner"><code>{r.owner}</code></td>
            <td data-label="Answer">{!o ? <Pill>inactive</Pill> : "answer" in o ? <Pill tone="ok" dot>answering · v{o.answer.version ?? "?"}</Pill> : <Pill tone="warn" dot>{o.uncertain ? "no answer" : "refused"}</Pill>}</td>
            <td data-label="Visible agents">{o && "answer" in o ? number(o.answer.agents!.filter(a => visibleAgents.has(a.name)).length) : <Muted>—</Muted>}</td>
          </tr><DescrRow text={r.descr} span={4} /></>;
        })}</tbody>
      </table></div></div>}
  </>;
  return respond(ctx, { title: "Runners", section: "runners", signedIn: true, you: st.you }, body);
}

async function runnerFor(ctx: Ctx): Promise<Rec> {
  const name = ctx.q("name") || ctx.f("name");
  if (!name) throw new LocalProblem(400, "name a runner: /runner?name=…");
  let rec: Rec;
  try { rec = await ctx.lookup(name); }
  catch (e) { if (e instanceof Refusal && e.status === 404) throw new NotFound(); throw e; }
  if (!isRunner(rec)) throw new NotFound();
  return rec;
}

/** -1, 0 or 1 as release `a` is before, equal to or after `b`, part by part. */
export function versionOrder(a: string, b: string): number {
  const x = a.split(".").map(Number), y = b.split(".").map(Number);
  for (let i = 0; i < Math.max(x.length, y.length); i++) if ((x[i] ?? 0) !== (y[i] ?? 0)) return (x[i] ?? 0) < (y[i] ?? 0) ? -1 : 1;
  return 0;
}

/** The states in the order a reader looks for trouble. */
const STATE_ORDER = ["refused", "unconfigured", "stopped", "installing", "running", "idle", "on demand", "disabled"];

/** One runner's page: what it answered, or why it did not, and what may be asked of it.
 *  `done` is a success the runner answered; `warning` an outcome the visitor must not read as one. */
async function runnerPage(ctx: Ctx, rec: Rec, o: Observed, note?: { done?: string; warning?: string }): Promise<Response> {
  const [st, all, id] = await Promise.all([ctx.status(), ctx.records(), ctx.identity()]);
  const visible = new Map(all.filter(r => r.kind === "agent").map(r => [r.name, r]));
  const back = href(rec.name);
  const answer = "answer" in o ? o.answer : undefined;
  const refreshed = "answer" in o ? o.at.toISOString() : undefined;
  const agents = answer?.agents ?? [];
  // The runner may name records that the visitor's own listing does not
  // expose. Keep those diagnostics apart from search, options and counts.
  const visibleAgents = agents.filter(a => visible.has(a.name));
  const processObservations = visibleAgents.map(observedProcesses).filter(p => p !== undefined);
  const processTotals = processObservations.reduce((sum, p) => ({ running: sum.running + p.running, max: sum.max + p.max }), { running: 0, max: 0 });
  const queueObservations = visibleAgents.map(a => observedQueue(visible.get(a.name))).filter(n => n !== undefined);
  const queuedTotal = queueObservations.reduce((sum, n) => sum + n, 0);
  const tagsByName = new Map(visibleAgents.map(a => [a.name, recordTags(visible.get(a.name)!)]));
  const tags = [...new Set([...tagsByName.values()].flat())].sort();
  const states = [...new Set(visibleAgents.map(a => a.state))].sort();
  const q = ctx.q("q"), tag = ctx.q("tag").toLowerCase(), state = ctx.q("state");
  const needle = q.toLowerCase();
  const filtered = Boolean(q || tag || state);
  const matching = visibleAgents.filter(a =>
    (!needle || a.name.toLowerCase().includes(needle) || (typeof a.reason === "string" && a.reason.toLowerCase().includes(needle))) &&
    (!tag || tagsByName.get(a.name)!.includes(tag)) &&
    (!state || a.state === state));
  const pages = Math.max(1, Math.ceil(matching.length / PAGE_SIZE));
  const page = Math.min(pages, Math.max(1, Math.floor(Number(ctx.q("page"))) || 1));
  const pageRows = matching.slice((page - 1) * PAGE_SIZE, page * PAGE_SIZE);
  const pageSet = new Set(pageRows);
  const showDiagnostics = !filtered && page === 1;
  const shown = showDiagnostics ? agents.filter(a => !visible.has(a.name) || pageSet.has(a)) : pageRows;
  const pageHref = (n: number) => {
    const params = new URLSearchParams({ name: rec.name });
    if (q) params.set("q", q);
    if (tag) params.set("tag", tag);
    if (state) params.set("state", state);
    if (n > 1) params.set("page", String(n));
    return `/runner?${params}`;
  };
  const view = pageHref(page);
  const counts = STATE_ORDER.map(s => [s, visibleAgents.filter(a => a.state === s).length] as const).filter(([, n]) => n > 0);
  const other = visibleAgents.filter(a => !STATE_ORDER.includes(a.state)).length;
  // A runner older than the node it serves on was not restarted after an
  // update (git-install does not restart runners): worth saying, not hiding.
  const skew = answer?.version && id?.version ? versionOrder(answer.version, id.version) : 0;
  const body = <>
    <PageHead icon={<Icon name="server" />} title={<code>{rec.name}</code>} back={{ href: "/runners", label: "Runners" }}
      sub={<>Owner <code>{rec.owner}</code>{rec.descr ? <> · {rec.descr}</> : null}</>}>
      <a class="btn" href={view} data-refresh><Icon name="rotate-cw" />Ask again</a>
      <a class="btn" href={settingsHref(rec.name)} data-host-settings><Icon name="settings" />Host settings</a>
    </PageHead>
    {note?.warning ? <p class="warn" role="alert" data-runner-warning>{note.warning}</p> : null}
    {answer ? alertsCard(visibleAgents, answer.error, skew, id?.version) : null}
    <Card title="Runner" icon="server">
      {answer ? <>
        <Facts rows={[
          ["Answer", <Pill tone="ok" dot>answering</Pill>],
          ["Version", <>{answer.version ? <code>{answer.version}</code> : <Muted>—</Muted>}{skew ? <> <span data-skew><Pill tone="warn">{skew < 0 ? `older than this node's ${id!.version}: restart the runner to update it` : `newer than this node's ${id!.version}`}</Pill></span></> : null}</>],
          ["Host", runnerRealm(rec.name) || st.realm ? <code>{runnerRealm(rec.name) || st.realm}</code> : <Muted>this node</Muted>],
          ["Visible agents", visibleAgents.length === 0 ? <Muted>none</Muted> : <span data-counts>{[...counts.map(([s, n]) => `${number(n)} ${s}`), ...(other ? [`${number(other)} other`] : [])].join(" · ")}</span>],
          ...(processObservations.length ? [["Observed processes", <span data-runner-processes>{number(processTotals.running)} of {number(processTotals.max)}</span>] as [string, Child]] : []),
          ...(queueObservations.length ? [["Observed queued work", <span data-runner-queued>{number(queuedTotal)}</span>] as [string, Child]] : []),
          ...(refreshed ? [["Last status refresh", <time data-status-refreshed datetime={refreshed}>{stamp(refreshed)} UTC</time>] as [string, Child]] : []),
          ...(answer.started_at ? [["Up since", <span title={answer.started_at}>{relative(answer.started_at)}</span>] as [string, any]] : []),
        ]} />
        {answer.agent_dir || answer.runner_dir ? <div class="runner-paths" data-paths>
          {answer.agent_dir ? <>Agent code: <code>{answer.agent_dir}</code></> : null}
          {answer.agent_dir && answer.runner_dir ? " · " : null}
          {answer.runner_dir ? <>Host settings: <code>{answer.runner_dir}</code></> : null}
          <Help id="runner-path-info" label="About the runner's record"
            tip="The runner's own record holds its description, access list and Maintainers."
            items={[<><a href={recordHref(rec,{return:back})}>The runner's own record</a> holds its description, access list and Maintainers.</>]} />
        </div> : null}
        {answer.error ? <p class="warn" data-load-error>Load error: {answer.error}</p> : null}
      </> : <p class="warn" data-runner-problem>{(o as { problem: string }).problem}</p>}
    </Card>
    <Card title="Agents" icon="kind:agent" id="agents">
      {answer && (visibleAgents.length > 0 || filtered) ? <>
        <form class="toolbar record-search" method="get" action="/runner">
          <input type="hidden" name="name" value={rec.name} />
          <div class="search"><Icon name="search" />
            <label for="runner-query" class="sr-only">Search agents by name or refusal reason</label>
            <input id="runner-query" type="search" name="q" value={q} placeholder="Name or refusal reason" />
          </div>
          <label for="runner-tag" class="seg-label">Tag</label>
          <select id="runner-tag" name="tag">
            <option value="">All tags</option>
            {tags.map(t => <option value={t} selected={tag === t}>{t === "no-tags" ? "No tags" : t}</option>)}
          </select>
          <label for="runner-state" class="seg-label">State</label>
          <select id="runner-state" name="state">
            <option value="">All states</option>
            {states.map(s => <option value={s} selected={state === s}>{s}</option>)}
          </select>
          <Button>Filter</Button>
        </form>
        <div class="results-line">
          <span data-runner-matches>{number(matching.length)} matching {matching.length === 1 ? "agent" : "agents"}</span>
          {filtered ? <a href={back}>Clear filters</a> : null}
        </div>
      </> : null}
      {!answer ? <Muted>Not known: the runner did not answer, so its agents are not listed rather than shown as none.</Muted>
        : matching.length === 0 ? <Muted>{filtered ? "No visible agents match these filters." : "No visible agents."}</Muted>
        : null}
      {shown.length > 0 ? <div class="table-wrap"><div class="table-scroll"><table class="data stack record-table">
          <thead><tr><th>Agent</th><th>State</th><th>Processes</th><th>Protection</th><th>Inbox</th><th>Last used</th><th>Manage</th></tr></thead>
          <tbody>{shown.map(a => {
            const r = visible.get(a.name);
            const processes = r ? observedProcesses(a) : undefined;
            const queued = observedQueue(r);
            const readers = r?.readers;
            return <><tr data-agent={a.name}>
              {/* As the agents list draws a record: its name, then its tags, its description in a row of its own. */}
              <td data-label="Agent"><div class="rec-cell"><KindIcon kind="agent" template={r?.resource?.template} />
                <div class="rec-title">{r ? <a href={recordHref(r, { return: view })}><strong><code>{a.name}</code></strong></a>
                  : <><strong><code>{a.name}</code></strong><span class="muted small">its record is not visible to you</span></>}{r ? <TagBadges rec={r} /> : null}</div></div></td>
              <td data-label="State">{r ? <><Pill tone={STATE_TONE[a.state] ?? ""}>{a.state}</Pill>{!a.enabled && a.state !== "disabled" ? <div class="muted small">not enabled</div> : null}
                {a.serves ? <div class="muted small">{a.serves === "itself" ? "serves itself" : "a script per message"}</div> : null}</> : <Muted>—</Muted>}</td>
              <td data-label="Processes">{processes ? <span title={`min ${processes.min}, max ${processes.max}`}>{number(processes.running)} of {number(processes.max)}</span> : <Muted>—</Muted>}
                {r && a.started_at ? <div class="muted small" title={a.started_at}>since {relative(a.started_at)}</div> : null}</td>
              <td data-label="Protection" data-protection>{r ? protection(a) : <Muted>—</Muted>}</td>
              <td data-label="Inbox" data-inbox>{queued !== undefined || readers != null ? <>
                {queued !== undefined && (queued > 0 || readers == null) ? <>{number(queued)} queued{r?.at_bound ? <> <Pill tone="warn">full</Pill></> : null}{readers != null ? <br /> : null}</> : null}
                {readers != null ? <>{number(readers)} reading</> : null}
              </> : <Muted>—</Muted>}</td>
              <td data-label="Last used">{r?.last_used ? <span title={r.last_used}>{relative(r.last_used)}</span> : <Muted>—</Muted>}</td>
              <td data-label="Manage"><a href={settingsHref(rec.name, a.key)} data-manage>Manage</a></td>
            </tr><DescrRow text={r?.descr} span={7} /></>;
          })}</tbody>
        </table></div></div> : null}
      {showDiagnostics && shown.some(a => !visible.has(a.name)) ? <p class="muted small">The runner also reports agents whose records you cannot see. These rows are unlinked and outside the match count.</p> : null}
      {pages > 1 ? <Pager label="Runner agent pages"
        prev={page > 1 ? pageHref(page - 1) : undefined}
        next={page < pages ? pageHref(page + 1) : undefined}>Page {page} of {pages}</Pager> : null}
    </Card>
  </>;
  return respond(ctx, { title: rec.name, section: "runners", signedIn: true, you: st.you, flash: note?.done }, body);
}

async function runner(ctx: Ctx): Promise<Response> {
  const rec = await runnerFor(ctx);
  return runnerPage(ctx, rec, await observe(ctx, rec.name, verbCall(ctx, "runner.status"), waits.status));
}

/** Reload, and show what the runner answered; an uncertain outcome says so and is not repeated. */
async function postReload(ctx: Ctx): Promise<Response> {
  const rec = await runnerFor(ctx);
  // Back to the page it was asked from: an agent's, or the host's settings.
  const key = keyOf(ctx);
  const o = await observe(ctx, rec.name, verbCall(ctx, "runner.reload"), waits.reload);
  if ("answer" in o) return settingsPage(ctx, rec, key, { done: "Reloaded: the runner answered." }, undefined, o);
  if (!o.uncertain) return settingsPage(ctx, rec, key, { warning: `The reload was not carried out. ${o.problem}` });
  const warning = `The reload was sent and its outcome is not known: ${o.problem} It may still take effect; check the status before reloading again.`;
  // The warning outlives a daemon that cannot draw the page around it: the
  // generic problem page would say nothing was changed.
  try { return await settingsPage(ctx, rec, key, { warning }); }
  catch { return respond(ctx, { title: rec.name, section: "runners", signedIn: true }, <p class="warn" role="alert" data-runner-warning>{warning}</p>, 502); }
}

/** A call that changes the runner, and the page after it: the runner's answer,
 *  a refusal, or an outcome not known — never read as success. */
async function act(ctx: Ctx, rec: Rec, body: string, what: string, waitMs: number, hide?: (text: string) => string): Promise<{ o: Observed; note: { done?: string; warning?: string }; answered: boolean }> {
  const o = await observe(ctx, rec.name, body, waitMs, hide);
  if ("answer" in o) return { o, answered: true, note: { done: `${what}: the runner answered.` } };
  if (!o.uncertain) return { o, answered: false, note: { warning: `${what} was not carried out. ${o.problem}` } };
  // A fresh status, never the call's own answer: answered stays false.
  return { o: await observe(ctx, rec.name, verbCall(ctx, "runner.status"), waits.status).catch(() => o), answered: false, note: { warning: `${what} was sent and its outcome is not known: ${o.problem} It may still take effect; check the status before asking again.` } };
}

/** start, stop, restart, enable or disable one agent. */
async function postControl(ctx: Ctx): Promise<Response> {
  const rec = await runnerFor(ctx);
  const verb = ctx.f("verb"), agent = ctx.f("agent").trim();
  if (!CONTROLS.includes(verb) || !KEY.test(agent)) throw new LocalProblem(400, "a control is start, stop, restart, enable or disable of one agent");
  const { o, note } = await act(ctx, rec, verbCall(ctx, CONTROL_CAPABILITY[verb]!, agent), `${verb[0]!.toUpperCase()}${verb.slice(1)} ${agent}`, waits.control);
  return settingsPage(ctx, rec, agent, note, undefined, "answer" in o ? o : undefined);
}

/** An agent's key, `<agent>` or `<agent>/<instance>`, as the runner makes them. */
const KEY = /^[A-Za-z0-9_][A-Za-z0-9._-]{0,63}(\/[A-Za-z0-9_][A-Za-z0-9._-]{0,63})?$/;

const settingsHref = (name: string, key?: string) => `/runner-settings?name=${encodeURIComponent(name)}${key ? `&key=${encodeURIComponent(key)}` : ""}`;

type FileRead = { file: string; exists: boolean; content: string; sha256?: string; size?: number; names?: string[] } | { problem: string };

/** One of the host's files, as the runner read it. */
async function readFile(ctx: Ctx, runner: string, file: string): Promise<FileRead> {
  let r: CallResult;
  try { r = await ctx.call(runner, verbCall(ctx, "runner.read", file), waits.file); }
  catch (e) {
    if (e instanceof Refusal) return { problem: `The bus refused the call: ${e.detail}` };
    if (e instanceof Unreachable) return { problem: "The daemon did not answer the call." };
    throw e;
  }
  if (r.kind !== "answer") return { problem: r.kind === "timeout" ? `No answer within ${waits.file / 1000} s.` : "No answer came back." };
  try {
    const a = JSON.parse(r.body);
    if (a && typeof a === "object" && typeof a.exists === "boolean") return { file, exists: a.exists, content: String(a.content ?? ""), sha256: /^[a-f0-9]{64}$/.test(a.sha256) ? a.sha256 : undefined, size: typeof a.size === "number" ? a.size : undefined, names: Array.isArray(a.names) ? a.names.filter((name: unknown) => typeof name === "string" && /^[A-Za-z0-9_.-]+$/.test(name)) : [] };
  } catch {}
  return { problem: file.endsWith("/env") && !/^error: read is for the runner's Owner and Maintainers/.test(r.body) ? "The runner could not read this env file. Check its syntax on the host." : `The runner answered: ${r.body.slice(0, 500)}` };
}

type Logs = { text: string } | { empty: string } | { problem: string };

/** An agent's recent stderr, as the runner kept it, secrets masked
 *  (docs/runner/operations.md#one-agents-recent-stderr-over-the-bus). */
async function readLogs(ctx: Ctx, runner: string, key: string): Promise<Logs> {
  let r: CallResult;
  try { r = await ctx.call(runner, verbCall(ctx, "agent.logs", key), waits.file); }
  catch (e) {
    if (e instanceof Refusal) return { problem: `The bus refused the call: ${e.detail}` };
    if (e instanceof Unreachable) return { problem: "The daemon did not answer the call." };
    throw e;
  }
  if (r.kind !== "answer") return { problem: r.kind === "timeout" ? `No answer within ${waits.file / 1000} s.` : "No answer came back." };
  // Content is the runner's JSON answer; anything else is its refusal, told
  // apart by shape, never by what the agent wrote on stderr.
  let v: unknown;
  try { v = JSON.parse(r.body); } catch { v = undefined; }
  if (v && typeof v === "object" && (v as { agent?: unknown }).agent === key && typeof (v as { stderr?: unknown }).stderr === "string") {
    const text = (v as { stderr: string }).stderr;
    return text ? { text } : { empty: "Nothing written on stderr since the runner started." };
  }
  // A runner from before the logs call names the calls it answers instead.
  if (/^error: \S+ answers .* not "logs /.test(r.body)) return { problem: "Logs are unavailable: this runner does not offer them. Update and restart it." };
  return { problem: `The runner answered: ${r.body.slice(0, 500)}` };
}

/** A package's name, as `install` and `remove` take it: one directory. */
const PACKAGE = /^[A-Za-z0-9_][A-Za-z0-9._-]{0,63}$/;
/** A pinned commit: the full id, never a branch, tag or short one. */
const COMMIT = /^([0-9a-f]{40}|[0-9a-f]{64})$/;

/** Why a repository address is not sent, or nothing. The address itself is
 *  never repeated: it may carry a credential the visitor pasted by mistake. */
function repositoryProblem(url: string): string | undefined {
  let u: URL;
  if (/\s/.test(url)) return "The repository address has a space in it.";
  try { u = new URL(url); } catch { return "The repository is not an address: give an https:// or ssh:// one."; }
  if (u.protocol !== "https:" && u.protocol !== "ssh:") return "The repository must be an https:// or ssh:// address.";
  if (u.username || u.password) return "The repository address may carry no user name or password; it was not sent and is not shown again.";
  if (u.search || u.hash) return "The repository address may carry no query or fragment.";
  return undefined;
}

/** The bundled pack this face ships with, this node's: a name in it is a
 *  bundled agent, which the runner never removes, even a writable copy of it. */
export const bundledPack = { dir: packDir(import.meta.dir, process.execPath) };

/** Where the bundled pack is: from the source tree, `src/agents`; in a
 *  compiled release, whose own files are Bun's embedded ones, the `agents`
 *  directory beside the binary, as assets.ts finds `web`. */
export function packDir(moduleDir: string, execPath: string): string {
  return moduleDir.startsWith("/$bunfs") ? join(dirname(execPath), "agents") : join(moduleDir, "../../agents");
}
const bundledName = (name: string) => [join(bundledPack.dir, name, "agent.json"), join(bundledPack.dir, "standalone", name, "agent.json")].some(f => existsSync(f));

/** Why `key` may not be removed from this runner by this visitor, or nothing:
 *  the one test behind the danger-zone link, the confirmation page and the
 *  POST. A manager, a package name, not bundled, and, once a status is in
 *  hand (`null` before it is asked), its code in the runner's own agent directory. */
function notRemovable(rec: Rec, key: string, answer: Answer | null | undefined): { code: number; why: string } | undefined {
  if (!rec.can_manage) return { code: 403, why: "only the runner's Owner and Maintainers remove packages" };
  if (!PACKAGE.test(key)) return { code: 400, why: "only a package, <agent>, is removed" };
  if (bundledName(key)) return { code: 400, why: `${key} is a bundled agent: disable it instead` };
  if (answer === null) return undefined;
  const row = answer?.agents?.find(a => a.key === key), root = answer?.agent_dir?.replace(/\/$/, "");
  if (!row?.agent_dir || !root || !row.agent_dir.startsWith(root + "/")) return { code: 400, why: `${key} is not a package in the runner's own agent directory` };
  return undefined;
}

/** A runner's words about an install, with the address the visitor sent cut
 *  out: a refusal may repeat it, and it may carry what should not be shown. */
const hideAddress = (text: string, url: string) => url ? text.split(url).join("[the repository address]") : text;

/** Install a package, or with `agent` update that one: from its bundled copy,
 *  or from a repository at a pinned commit, which needs the name typed again. */
function packageForm(rec: Rec, agent?: string) {
  return <form method="post" action="/runner-install" class="runner-install" data-install={agent ? "update" : "new"}>
    <input type="hidden" name="name" value={rec.name} />
    {agent ? <><input type="hidden" name="agent" value={agent} /><input type="hidden" name="replace" value="1" /></>
      : <label>Package <input type="text" name="agent" required autocomplete="off" spellcheck="false" /></label>}
    <label>Repository <input type="text" name="url" autocomplete="off" spellcheck="false" placeholder="empty: the bundled package" /></label>
    <label>Commit <input type="text" name="commit" autocomplete="off" spellcheck="false" placeholder="the full 40- or 64-hex id" /></label>
    <label>From a repository, type {agent ? <code>{agent}</code> : "the package name"} again <input type="text" name="confirm" autocomplete="off" spellcheck="false" /></label>
    <Button icon="file-down">{agent ? "Update" : "Install"}</Button>
    <p class="muted small">{agent
      ? "Update replaces the package as a whole tree, from its bundled copy or from a repository at a pinned commit; the host's settings stay."
      : "Install copies a bundled package, or fetches one from a repository at a pinned commit, checks it and serves it."}{" "}
      Code from a repository runs on this host as the runner's account.{" "}
      <DocumentationLink label="Installing an agent" target="runner/operations.md#installing-changing-and-removing-an-agent" /></p>
  </form>;
}

/** Which of an agent's settings wins, and when a change reaches it. The order
 *  is docs/runner/configuration.md's (§ technical details), which the test
 *  reads; this only names the files for this agent. */
function precedence(dir: string, key: string, instance: string, serves?: string) {
  const arrow = <span aria-label="then"> → </span>;
  // An agent that serves itself gets neither env.dist nor its bus Secret in
  // its environment: it reads its Secret as its record's.
  const itself = serves === "itself";
  const env = [...(itself ? [] : [<code>env.dist</code>, <>the record’s Secret</>]), <code>{`runner/${dir}/env`}</code>, ...(instance ? [<code>{`runner/${key}/env`}</code>] : [])];
  const options = [<>the author’s <code>agent.json</code></>, <code>{`runner/${dir}/agent.json`}</code>, ...(instance ? [<code>{`runner/${key}/agent.json`}</code>] : [])];
  const join = (xs: Child[]) => xs.flatMap((x, i) => i ? [arrow, x] : [x]);
  return <div class="muted small" data-precedence>
    <p>Each later one wins.</p>
    <ul>
      <li data-env-order>Environment: {join(env)}</li>
      <li data-option-order>Options: {join(options)}</li>
    </ul>
    <p data-applies>{itself
      ? "A Save here applies at once: the agent is restarted when its environment or launch changed, and otherwise told by SIGHUP. A hand edit on the host waits for Reload or Restart."
      : "A Save here applies at once: a script run per message uses it on its next message; a kept process is restarted when its environment or launch changed, and otherwise told by SIGHUP. A hand edit on the host, or a change of the record’s Secret, waits for Reload or Restart."}{" "}
      <DocumentationLink label="Order and precedence" target="runner/configuration.md#technical-details" /></p>
  </div>;
}

/** One agent or instance managed — its controls, stop and disable behind the
 *  danger zone, its files and instances — or with no key the host's settings:
 *  reload and the inventory. The author's files are read only, the host's each
 *  in a form of its own. `o` is a status already in hand, the one a control answered. */
async function settingsPage(ctx: Ctx, rec: Rec, key: string, note?: { done?: string; warning?: string }, kept?: { file: string; content: string }, o?: Observed): Promise<Response> {
  const [st, all, seen] = await Promise.all([ctx.status(), ctx.records(), key && !o ? observe(ctx, rec.name, verbCall(ctx, "runner.status"), waits.status) : o]);
  const dir = key.split("/")[0]!, instance = key.includes("/") ? key.slice(key.indexOf("/") + 1) : "";
  const author = key ? [`agent.d/${dir}/agent.json`, `agent.d/${dir}/env.dist`] : [];
  const host = !key ? ["runner/agents.json"]
    : [`runner/${dir}/env`, `runner/${dir}/agent.json`, ...(instance ? [`runner/${key}/env`, `runner/${key}/agent.json`] : [])];
  const [read, logs] = await Promise.all([Promise.all([...author, ...host].map(f => readFile(ctx, rec.name, f))), key ? readLogs(ctx, rec.name, key) : undefined]);
  // The runner's own refusal of a visitor who may see it but not manage it:
  // the page says that once and offers nothing it would refuse.
  const denied = read.some(r => "problem" in r && /^The runner answered: error: \w+ is for the runner's Owner and Maintainers/.test(r.problem));
  const of = (f: string) => read[[...author, ...host].indexOf(f)]!;
  const back = href(rec.name);
  const what: Record<string, string> = {
    "agents.json": "which agents run here: names, tags, sandbox, limits",
    "env": "KEY=value per line; holds secrets",
    "agent.json": "overrides processes, deadline, idle, depends, start",
  };
  const answer = seen && "answer" in seen ? seen.answer : undefined;
  const row = answer?.agents?.find(a => a.key === key);
  const control = (buttons: any, danger = false) => <form method="post" action="/runner-control" class="inline-form">
    <input type="hidden" name="name" value={rec.name} /><input type="hidden" name="agent" value={key} />{danger ? <input type="hidden" name={DANGER_FIELD} value="1" /> : null}{buttons}</form>;
  // The sample files of every option (docs/runner/configuration.md).
  const base = (f: string) => f.slice(f.lastIndexOf("/") + 1);
  const sample: Record<string, string> = { "agents.json": "agents.json.dist", "agent.json": "agent.json.dist" };
  // A bare runner's agents are bare too (SN1).
  const agentName = row?.name ?? (runnerRealm(rec.name) ? `#${key}@${runnerRealm(rec.name)}` : `#${key}`);
  const record = all.find(r => r.name === agentName);
  // The danger zone: closed, its summary naming what it holds; opened, its
  // buttons run on to the right of it, each saying on hover what it does.
  const stop = !!row && row.state !== "stopped" && row.state !== "disabled", disable = !!row?.enabled;
  // remove takes a writable package only: one whose code is in the runner's own agent_dir.
  const writable = !instance && !notRemovable(rec, key, answer);
  const names = [stop ? "Stop" : "", disable ? "Disable" : "", instance ? "Delete" : "", writable ? "Remove" : ""].filter(Boolean);
  const dangerOpen = ctx.q("danger") === "open" || (ctx.method === "POST" && ["stop", "disable", "delete"].includes(ctx.f("verb")));
  const danger = key && (names.length || dangerOpen) ? <details class="danger-inline" data-danger-zone open={dangerOpen}>
    <summary><Icon name="flame" /> Danger zone{names.length ? ` (${names.join(", ")})` : ""}</summary>
    {stop ? <span class="danger-action" data-danger="stop" title="Down until the next reload or the runner's restart: a running script finishes, a kept process is asked to stop, and new messages wait in its inbox.">
      {control(<Button name="verb" value="stop" tone="warn" icon="square">Stop</Button>, true)}</span> : null}
    {disable ? <span class="danger-action" data-danger="disable" title={`Writes "enabled": false to runner/agents.json: down across reloads and restarts until enabled.`}>
      {control(<Button name="verb" value="disable" tone="danger" icon="power-off">Disable</Button>, true)}</span> : null}
    {instance ? <span class="danger-action" data-danger="delete" title="Its entry, env and override go; its work, kept token and record stay. The next page asks for the key again.">
      <a class="btn btn-danger" href={`/runner-instance-delete?name=${encodeURIComponent(rec.name)}&key=${encodeURIComponent(key)}`} data-delete><Icon name="trash" />Delete instance…</a></span> : null}
    {writable ? <span class="danger-action" data-danger="remove" title="Its code, inventory entries, env and overrides go; its work data, tokens and bus records stay. The next page asks for the name again.">
      <a class="btn btn-danger" href={`/runner-remove?name=${encodeURIComponent(rec.name)}&key=${encodeURIComponent(key)}`} data-remove><Icon name="trash" />Remove package…</a></span> : null}
    {!names.length ? <span class="muted">No dangerous actions are available in this state.</span> : null}
  </details> : null;
  // Headed as the agent's own Edit page is: its kind, its name, its Owner.
  const body = <>
    <PageHead back={{ href: back, label: `Back to ${rec.name}` }}
      icon={key ? <Icon name="kind:agent" /> : <Icon name="settings" />}
      title={key ? <>Manage Agent <Name>{agentName}</Name>{record ? <span class="muted small"> (owner: <Icon name="kind:user" /><Name>{record.owner}</Name>)</span> : null}</> : <>Host settings <Name>{rec.name}</Name></>} />
    {note?.warning ? <p class="warn" role="alert" data-runner-warning>{note.warning}</p> : null}
    {denied ? <p class="warn" role="alert" data-denied>Access denied: only the runner's Owner and Maintainers manage it.</p> : <>
    {!key ? <Card title="Runner" icon="server">
      <form method="post" action="/runner-reload" class="inline-form">
        <input type="hidden" name="name" value={rec.name} />
        <Button icon="refresh-cw">Reload</Button>
      </form>
      <p class="muted small">Reload asks the runner to read every installed agent and its settings again, for the whole runner: agents a stop took down are served again. It does not restart the runner itself, so it does not update an older runner.</p>
    </Card> : <Card id="control">
      {!seen || !("answer" in seen) ? <><p class="warn" data-runner-problem>{seen && "problem" in seen ? seen.problem : "Not asked."}</p>{danger}</>
        : !row ? <><Muted>The runner names no agent {key}: it is not served here.</Muted>{danger ? <div class="agent-status">{danger}</div> : null}</>
        : <>
          {/* One line: its state, then what may be done to it now. */}
          <div class="agent-status" data-agent={row.name}>
            <span class="muted">Status</span>
            {/* After an action, an unsettled state is rechecked by the page (RW17). */}
            <span data-agent-state {...(ctx.method === "POST" && !settled(row) ? { "data-recheck": stateHref(rec.name, key) } : {})}><StatePart row={row} /></span>
            <span class="sep" aria-hidden="true"></span>
            <span data-control>{control(<>
              {row.state === "stopped" ? <Button name="verb" value="start" icon="play">Start</Button> : null}
              {row.enabled ? <Button name="verb" value="restart" icon="rotate-cw">Restart</Button> : <Button name="verb" value="enable" icon="play">Enable</Button>}</>)}</span>
            <form method="post" action="/runner-reload" class="inline-form" data-reload>
              <input type="hidden" name="name" value={rec.name} /><input type="hidden" name="key" value={key} />
              <Button icon="refresh-cw">Reload</Button>
            </form>
            {danger}
          </div>
          {row.reason || row.last_exit ? <dl class="pairs" data-exit>
            {row.reason ? <><dt>Reason</dt><dd data-reason>{row.reason}</dd></> : null}
            {row.last_exit ? <><dt>Last exit</dt><dd data-last-exit>{row.last_exit.at ? <span title={row.last_exit.at}>{exitText(row.last_exit)}</span> : exitText(row.last_exit)}{row.last_exit.reason ? <>: <code>{row.last_exit.reason}</code></> : null}</dd></> : null}
          </dl> : null}
        </>}
    </Card>}
    {logs ? <Card title="Recent stderr" icon="scroll-text" id="logs">
      <p class="muted small">The last 200 lines or 64 KiB, whichever is smaller, as the runner journaled them since it started; secret values are masked.</p>
      {"text" in logs ? <pre class="file-view" data-logs>{logs.text}</pre>
        : "empty" in logs ? <Muted>{logs.empty}</Muted>
        : <p class="warn" data-logs-problem>{logs.problem}</p>}
    </Card> : null}
    {!key ? <Card title="Install a package" icon="boxes">{packageForm(rec)}</Card>
      : !instance && row ? <Card title="Package" icon="boxes">{packageForm(rec, key)}</Card> : null}
    {key ? <Card title="The author's files" icon="file">
      {author.map(f => { const r = of(f); const gone = !("problem" in r) && !r.exists;
        return <div class="runner-file" data-file={f}>
          <h3 class="file-head"><code>{f}</code> <span class="muted">— {gone ? "absent" : "read only, from the agent's code"}</span></h3>
          {"problem" in r ? <p class="warn">{r.problem}</p> : r.exists ? <pre class="file-view"><Json value={r.content} /></pre> : null}</div>; })}
    </Card> : null}
    <Card title="The host's files" icon="settings">
      {key ? precedence(dir, key, instance, row?.serves) : <p class="muted small">Reload the runner to apply changes.</p>}
      {host.map(f => { const r = of(f); const secret = base(f) === "env"; const content = secret ? "" : kept?.file === f ? kept.content : "problem" in r ? "" : r.content;
        const hostPath = answer?.runner_dir ? answer.runner_dir.replace(/\/$/, "") + "/" + f.slice("runner/".length) : undefined;
        return <form method="post" action="/runner-file" class="runner-file" data-file={f}>
          {/* One line: the file, what it is, absent when it is, its sample. */}
          <h3 class="file-head"><code>{f}</code> <span class="muted">— {what[base(f)]}{"problem" in r || r.exists ? null : " · absent"}</span>
            {sample[base(f)] ? <span data-sample><DocumentationLink label={`Every option: ${sample[base(f)]}`} target={`runner/${sample[base(f)]}`} /></span> : null}</h3>
          {"problem" in r ? <p class="warn">{r.problem}</p> : <>
            <input type="hidden" name="name" value={rec.name} />
            <input type="hidden" name="key" value={key} />
            <input type="hidden" name="file" value={f} />
            {secret ? <>
              <p data-env-stored>{r.exists ? r.sha256 ? `stored: sha256:${r.sha256} (${(r.names ?? []).join(", ")}) · ${r.size ?? "?"} bytes` : "stored; upgrade the runner to show its digest and names" : "not stored"}</p>
              <Help label="About runner secrets" title="Two places for secrets" tip="Values stay on this host; a write in flight passes through the bus. The editor starts empty; saving replaces the whole file." items={[
                <>The record’s <a href={`/agent/edit?name=${encodeURIComponent(agentName)}#f-secret`}>Secret on the bus</a> is separate from the runner’s files on this server. The bus keeps no copy of these files beyond a write in flight.</>,
                "Leave this empty until replacing the file. Saving replaces all its values, including when empty.",
                "The runner’s secrets take over a Secret key with the same name.",
                hostPath ? <>To see values, use host access: <code>{`sudo cat '${hostPath.replace(/'/g, "'\\''")}'`}</code>.</> : "To see values you need host access; this runner did not report its host path.",
              ]} />
            </> : null}
            <textarea name="content" rows="8" spellcheck="false" autocomplete="off">{"\n"}{content}</textarea>
            <Button icon="save">Save</Button></>}
        </form>; })}
    </Card>
    {key ? <Card title="Instances" icon="copy">
      {record ? <p><a href={recordHref(record, { return: settingsHref(rec.name, key) })}>Its record</a> holds the bus secret and configuration.</p> : null}
      <form method="post" action="/runner-instance" class="instance-form">
        <input type="hidden" name="name" value={rec.name} /><input type="hidden" name="verb" value="create" />
        <label><span>New instance of <code>{dir}</code></span><input type="text" name="key" value={`${dir}/`} required /></label>
        <Button icon="plus">Create</Button>
      </form>
    </Card> : null}
    </>}
  </>;
  return respond(ctx, { title: key ? `Manage ${key}` : "Host settings", section: "runners", signedIn: true, you: st.you, flash: note?.done }, body);
}

function keyOf(ctx: Ctx): string {
  const key = (ctx.q("key") || ctx.f("key")).trim();
  if (key && !KEY.test(key)) throw new LocalProblem(400, "a key is <agent> or <agent>/<instance>");
  return key;
}

async function settings(ctx: Ctx): Promise<Response> {
  const rec = await runnerFor(ctx);
  return settingsPage(ctx, rec, keyOf(ctx));
}

/** Write one of the host's files; a refusal keeps what was typed. */
async function postFile(ctx: Ctx): Promise<Response> {
  const rec = await runnerFor(ctx);
  // The browser drops the newline the textarea opens with, so the content is
  // as the visitor sees it; only line endings are made the runner's.
  const key = keyOf(ctx), file = ctx.f("file"), content = ctx.f("content").replace(/\r\n/g, "\n");
  if (!/^(runner\/agents\.json|runner\/[A-Za-z0-9_][A-Za-z0-9._-]*(\/[A-Za-z0-9_][A-Za-z0-9._-]*)?\/(env|agent\.json))$/.test(file)) throw new LocalProblem(400, "not one of the host's files");
  const { o, note } = await act(ctx, rec, verbCall(ctx, "runner.write", `${file}\n${content}`), `Saving ${file}`, waits.control);
  return settingsPage(ctx, rec, key, "answer" in o && note.done ? { done: `Saved ${file}: the runner checked and applied it.` } : note, "answer" in o ? undefined : { file, content });
}

/** Create or delete an instance. */
async function postInstance(ctx: Ctx): Promise<Response> {
  const rec = await runnerFor(ctx);
  const verb = ctx.f("verb"), key = keyOf(ctx);
  if ((verb !== "create" && verb !== "delete") || !key.includes("/")) throw new LocalProblem(400, "create or delete <agent>/<instance>");
  if (verb === "delete" && ctx.f("confirm").trim() !== key) return confirmDelete(ctx, rec, key, `Type ${key} to delete it; nothing was deleted.`);
  const { o, note } = await act(ctx, rec, verbCall(ctx, verb === "create" ? "instance.create" : "instance.delete", key), `${verb === "create" ? "Creating" : "Deleting"} ${key}`, waits.control);
  if (verb === "delete" && !("answer" in o)) return confirmDelete(ctx, rec, key, note.warning);
  if (verb === "create" && "answer" in o && note.done) return settingsPage(ctx, rec, key, { done: `Created ${key}: configure its env below.` });
  return settingsPage(ctx, rec, key.slice(0, key.indexOf("/")), note, undefined, o);
}

/** What deleting an instance takes and leaves, and the key typed again to do it. */
async function confirmDelete(ctx: Ctx, rec: Rec, key: string, warning?: string): Promise<Response> {
  const st = await ctx.status();
  const body = <>
    <PageHead icon={<Icon name="trash" />} title={<>Delete <code>{key}</code></>} back={{ href: settingsHref(rec.name, key) + "&danger=open", label: key }} sub={<>On <code>{rec.name}</code></>} />
    {warning ? <p class="warn" role="alert" data-runner-warning>{warning}</p> : null}
    <Card title="What goes" icon="trash">
      <ul data-goes><li>its entry in <code>runner/agents.json</code></li><li><code>runner/{key}/env</code>, with the secrets in it</li><li><code>runner/{key}/agent.json</code>, its override</li></ul>
      <p>The runner stops serving it. This cannot be undone here: the env is not kept anywhere else.</p>
    </Card>
    <Card title="What stays" icon="shield">
      <ul data-stays><li>its work directory</li><li>its kept token</li><li>its record on the bus, with its inbox, bus secret and configuration</li></ul>
    </Card>
    <form method="post" action="/runner-instance">
      <input type="hidden" name="name" value={rec.name} /><input type="hidden" name="key" value={key} /><input type="hidden" name="verb" value="delete" /><input type="hidden" name={DANGER_FIELD} value="1" />
      <label>Type <code>{key}</code> to confirm: <input type="text" name="confirm" value={ctx.f("confirm")} autocomplete="off" required /></label>
      <Button tone="danger" icon="trash">Delete instance</Button>
    </form>
  </>;
  return respond(ctx, { title: `Delete ${key}`, section: "runners", signedIn: true, you: st.you }, body);
}

async function instanceDelete(ctx: Ctx): Promise<Response> {
  const rec = await runnerFor(ctx);
  const key = keyOf(ctx);
  if (!key.includes("/")) throw new LocalProblem(400, "only an instance, <agent>/<instance>, is deleted");
  return confirmDelete(ctx, rec, key);
}

/** Install or update a package. The face asks first that the visitor manages
 *  the runner; the runner decides again. A repository is sent only with its
 *  name typed again, and its address is never repeated back. */
async function postInstall(ctx: Ctx): Promise<Response> {
  const rec = await runnerFor(ctx);
  const agent = ctx.f("agent").trim(), replace = ctx.f("replace") === "1";
  const url = ctx.f("url").trim(), commit = ctx.f("commit").trim();
  if (!PACKAGE.test(agent)) throw new LocalProblem(400, "a package is one name: letters, digits, dot, dash and underscore");
  if (!rec.can_manage) throw new LocalProblem(403, "only the runner's Owner and Maintainers install packages");
  const back = replace ? agent : "";
  let args = `${replace ? "--replace " : ""}${agent}`;
  if (url || commit) {
    const why = url ? repositoryProblem(url) ?? (COMMIT.test(commit) ? undefined : "The commit must be the full 40- or 64-hex id: no branch, tag or short one.") : "A commit needs its repository.";
    if (why) return settingsPage(ctx, rec, back, { warning: `Nothing was installed. ${why}` });
    if (ctx.f("confirm").trim() !== agent) return settingsPage(ctx, rec, back, { warning: `Type ${agent} again to install code from a repository; nothing was installed.` });
    args += ` git ${url} ${commit}`;
  }
  const { o, note } = await act(ctx, rec, verbCall(ctx, "runner.install", args), `${replace ? "Updating" : "Installing"} ${agent}`, waits.install, t => hideAddress(t, url));
  return settingsPage(ctx, rec, back, note, undefined, back && "answer" in o ? o : undefined);
}

/** Remove a writable package, with its name typed again. */
async function postRemove(ctx: Ctx): Promise<Response> {
  const rec = await runnerFor(ctx);
  const agent = keyOf(ctx);
  await mayRemove(ctx, rec, agent);
  if (ctx.f("confirm").trim() !== agent) return confirmRemove(ctx, rec, agent, `Type ${agent} to remove it; nothing was removed.`);
  const { o, note, answered } = await act(ctx, rec, verbCall(ctx, "runner.remove", agent), `Removing ${agent}`, waits.control);
  // Removed only on the remove's own answer; an unknown outcome shows the
  // agent's page from a fresh status, with the warning.
  if (answered && "answer" in o) return settingsPage(ctx, rec, "", { done: `Removed ${agent}${o.said ? `: ${o.said}` : "."}` });
  if ("answer" in o) return settingsPage(ctx, rec, agent, note, undefined, o);
  return confirmRemove(ctx, rec, agent, note.warning);
}

/** What removing a package takes and leaves, and its name typed again to do it. */
async function confirmRemove(ctx: Ctx, rec: Rec, agent: string, warning?: string): Promise<Response> {
  const st = await ctx.status();
  const body = <>
    <PageHead icon={<Icon name="trash" />} title={<>Remove <code>{agent}</code></>} back={{ href: settingsHref(rec.name, agent) + "&danger=open", label: agent }} sub={<>On <code>{rec.name}</code></>} />
    {warning ? <p class="warn" role="alert" data-runner-warning>{warning}</p> : null}
    <Card title="What goes" icon="trash">
      <ul data-goes><li>its package, the code in the runner's agent directory</li><li>its entries in <code>runner/agents.json</code>, its instances' included</li><li>its env files, with the secrets in them, and its overrides</li></ul>
      <p>The runner stops serving it. This cannot be undone here: the env is not kept anywhere else.</p>
    </Card>
    <Card title="What stays" icon="shield">
      <ul data-stays><li>its work data</li><li>its kept tokens</li><li>its records on the bus, with their inboxes, secrets and configuration</li></ul>
    </Card>
    <form method="post" action="/runner-remove">
      <input type="hidden" name="name" value={rec.name} /><input type="hidden" name="key" value={agent} /><input type="hidden" name={DANGER_FIELD} value="1" />
      <label>Type <code>{agent}</code> to confirm: <input type="text" name="confirm" value={ctx.f("confirm")} autocomplete="off" required /></label>
      <Button tone="danger" icon="trash">Remove package</Button>
    </form>
  </>;
  return respond(ctx, { title: `Remove ${agent}`, section: "runners", signedIn: true, you: st.you }, body);
}

async function removePage(ctx: Ctx): Promise<Response> {
  const rec = await runnerFor(ctx);
  const agent = keyOf(ctx);
  await mayRemove(ctx, rec, agent);
  return confirmRemove(ctx, rec, agent);
}

/** Refuse a removal the danger zone would not offer, from a fresh status. */
async function mayRemove(ctx: Ctx, rec: Rec, agent: string): Promise<void> {
  const early = notRemovable(rec, agent, null);
  if (early) throw new LocalProblem(early.code, early.why);
  const o = await observe(ctx, rec.name, verbCall(ctx, "runner.status"), waits.status);
  if (!("answer" in o)) throw new LocalProblem(502, `The runner's status is needed to remove a package: ${o.problem}`);
  const no = notRemovable(rec, agent, o.answer);
  if (no) throw new LocalProblem(no.code, no.why);
}

export const handlers = { runners: runnersPage, runner, postReload, postControl, settings, postFile, postInstance, instanceDelete, agentState, postInstall, postRemove, removePage };
