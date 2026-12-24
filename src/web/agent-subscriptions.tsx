import { targetText, type Damaged, type Row } from "../agents/shared/subscriptions.ts";
import { agentHelp, type AgentHelp } from "./agent-metadata.tsx";
import { LocalProblem, Refusal, type Ctx, type Rec } from "./ctx.ts";
import { h, Fragment } from "./jsx.ts";
import { Button, Card } from "./ui/kit.tsx";

type Fields = Record<string, unknown>;
type Listed = (Omit<Row, "filter"> & { filter?: string } | Damaged) & { source?: string };
type Input = { name: string; label: string; required: boolean; list?: boolean };
type Methods = { add: Input[]; delete: boolean };
export type SubscriptionProblem = { text: string; status: number };
const idPattern = /^[0-9a-f]{12}$/;
const labels: Record<string, string> = {
  target: "Target", channel: "Channel", folder: "Folder", log: "Log", level: "Level",
  from: "From", from_users: "From", mentions: "Mentions", thread_reply: "Thread reply", kinds: "Kinds",
  pattern: "Filter", filter: "Filter",
};
const object = (value: unknown): value is Fields => !!value && typeof value === "object" && !Array.isArray(value);

function methods(rec: Rec, help: AgentHelp): Methods | undefined {
  const declared = object(help.data?.methods) ? help.data.methods : undefined;
  const get = (verb: string) => declared?.[`sub.${verb}`] ?? declared?.[`sub ${verb}`];
  const line = (verb: string) => help.text?.match(new RegExp(`^(?:\\[destructive\\] )?sub[. ]${verb}(?=[: \\t]|$)[^\\n]*`, "m"))?.[0];
  const offers = (verb: string) => declared ? object(get(verb)) : !!line(verb);
  if (!offers("list")) return;
  const add = get("add");
  const args = object(add) && Array.isArray(add.args) ? add.args : [];
  let inputs: Input[] = [];
  if (offers("add")) {
    // The implicit daemon agent's help describes the existing log argument
    // with one prose signature. Other agents name their own arguments.
    const argumentsOfAdd = rec.name === "#bus" ? [
      { name: "target" }, { name: "log" }, { name: "level", optional: true }, { name: "filter", optional: true },
    ] : declared ? args : [...(line("add") ?? "").split(":")[0]!.matchAll(/(<|\[)([a-z_]+)(?=[>\]=])/g)]
      .map(match => ({ name: match[2], optional: match[1] === "[" }));
    for (const arg of argumentsOfAdd) {
      if (!object(arg) || typeof arg.name !== "string" || !Object.hasOwn(labels, arg.name)) continue;
      const name = arg.name;
      // The Slack manifest describes these as text entries, but its JSON parser takes arrays.
      const list = arg.type === "list" || ["from", "from_users", "mentions", "thread_reply"].includes(name);
      inputs.push({ name, label: labels[name]!, required: name === "target" || arg.optional !== true, list });
    }
    const target = inputs.find(field => field.name === "target");
    inputs = target ? [target, ...inputs.filter(field => field !== target)] : [];
  }
  return { add: inputs, delete: offers("delete") };
}

function readJSON(body: string): Fields {
  try {
    const value: unknown = JSON.parse(body);
    return object(value) ? value : {};
  } catch { return {}; }
}

function listed(value: unknown): value is Listed {
  if (!object(value) || typeof value.id !== "string" || !idPattern.test(value.id)) return false;
  if (value.source !== undefined && typeof value.source !== "string") return false;
  if (value.reason === "invalid_state") return true;
  if (value.reason !== undefined && typeof value.reason !== "string") return false;
  return typeof value.target === "string" && object(value.selector) && typeof value.created_by === "string"
    && typeof value.created_at === "string" && typeof value.sent === "number" && typeof value.dropped === "number"
    && (typeof value.filter === "string" || value.filter === undefined);
}

const listWait = 2500;
const changeWait = 8000;
const actionPath = "/agent-subscription";
type SubscriptionView = Methods & { rows?: Listed[] };
export async function agentSubscriptions(ctx: Ctx, rec: Rec, help: AgentHelp): Promise<SubscriptionView | undefined> {
  const capabilities = methods(rec, help);
  if (!capabilities) return;
  const result = await ctx.call(rec.name, JSON.stringify({ method: "sub.list" }), listWait, undefined,
    { signal: AbortSignal.timeout(listWait) }).catch(() => undefined);
  if (result?.kind !== "answer") return capabilities;
  const answer = readJSON(result.body);
  // The shared row shape is returned under subscriptions (Python and #bus),
  // subs (chat agents and logwatch), or Discord's ordinary result wrapper.
  const rows = answer.subscriptions ?? answer.subs ?? (answer.ok === true ? answer.result : undefined);
  return { ...capabilities, rows: answer.ok !== false && !answer.error && Array.isArray(rows) && rows.every(listed) ? rows : undefined };
}

function fields(ctx: Ctx, inputs: Input[]): Fields {
  const out: Fields = {};
  for (const input of inputs) {
    const value = ctx.f(`sub-${input.name}`);
    if (!value.trim() && input.required) throw new LocalProblem(400, `${input.label} is required.`);
    if (!value) continue;
    if (value.length > 512 || /[\x00-\x1f\x7f]/.test(value)) throw new LocalProblem(400, `${input.label} must be at most 512 characters without control characters.`);
    if (input.name === "target") {
      try { out.target = targetText(value); }
      catch { throw new LocalProblem(400, "Target must be a bus name."); }
    } else if (input.list) {
      const tokens = value.split(",").map(word => word.trim());
      if (tokens.some(word => !word)) throw new LocalProblem(400, `${input.label} needs a value between commas.`);
      out[input.name] = tokens;
    } else out[input.name] = value;
  }
  return out;
}

export async function changeAgentSubscription(ctx: Ctx, rec: Rec): Promise<SubscriptionProblem | undefined> {
  const action = ctx.f("action");
  if (action !== "add" && action !== "delete") throw new LocalProblem(400, "Choose Add subscription or Delete.");
  const supported = methods(rec, await agentHelp(ctx, rec));
  if (!supported || (action === "delete" ? !supported.delete : !supported.add.length)) {
    throw new LocalProblem(400, "The agent does not offer this subscription action.");
  }
  const id = ctx.f("id");
  if (action === "delete" && !idPattern.test(id)) throw new LocalProblem(400, "Use a subscription ID from the list.");
  const args = action === "add" ? fields(ctx, supported.add) : { id };
  const result = await ctx.call(rec.name, JSON.stringify({ method: `sub.${action}`, ...args }), changeWait, undefined,
    { signal: AbortSignal.timeout(changeWait) }).catch(error => {
    if (error instanceof Refusal) throw error;
    return undefined;
  });
  const uncertain = { status: 502, text: "The agent did not confirm the change. Check the list before trying again." };
  if (result?.kind !== "answer") return uncertain;

  const answer = readJSON(result.body);
  const value = object(answer.result) ? answer.result : answer;
  const error = typeof answer.error === "string" ? answer.error
    : object(answer.error) && typeof answer.error.code === "string" ? answer.error.code
    : result.body.startsWith("error: ") ? result.body.slice(7).trim() : "";
  if (error) return {
    status: /\b(not[_ ]author|forbidden|may delete|cannot delete|denied)\b/i.test(error) ? 403 : 400,
    text: error.slice(0, 500),
  };
  if (answer.ok === false) return { status: 400, text: "The agent refused the subscription change." };
  const accepted = action === "delete"
    ? value.deleted === true || value.deleted === id || (answer.ok === true && value.id === id) || result.body === "deleted"
    : (typeof value.id === "string" && idPattern.test(value.id)) || /^added [0-9a-f]{12} -> /.test(result.body);
  if (!accepted) return uncertain;
}

export function SubscriptionsCard({ rec, subscriptions, you, back, problem }: {
  rec: Rec; subscriptions: SubscriptionView; you: string; back?: string; problem?: SubscriptionProblem;
}) {
  const { rows } = subscriptions;
  const manager = !!rec.can_manage;
  const accent = rows?.some(row => !row.reason) ? "subscriptions-active" : undefined;
  const hidden = <>
    <input type="hidden" name="name" value={rec.name} />
    {back ? <input type="hidden" name="return" value={back} /> : null}
  </>;
  return <Card title="Subscriptions" id="subscriptions" icon="list" className={accent}>
    {problem ? <p class="warn" role="alert">{problem.text}</p> : null}
    {!rows ? <p class="muted">Could not read subscriptions from this agent.</p>
      : !rows.length ? <p class="muted">No subscriptions to show.</p>
      : <div class="table-scroll" tabindex="0" aria-label="Subscription details"><table class="data subscription-list">
        <thead><tr>{["ID", "Target", "Selector", "Filter", "Author", "Created", "Sent", "Dropped", "Reason", "Action"]
          .map(label => <th scope="col">{label}</th>)}</tr></thead>
        <tbody>{rows.map(row => {
          const item = row.reason === "invalid_state" ? undefined : row;
          // #bus returns others' rows only for logs the viewer manages.
          const mayDelete = subscriptions.delete && (manager || item?.created_by === you || rec.name === "#bus");
          return <tr>
            <td><code>{row.id}</code></td><td><code>{item?.target ?? "—"}</code></td>
            <td><code>{row.source ? `${row.source} ` : ""}{item ? JSON.stringify(item.selector) : "—"}</code></td>
            <td><code>{item?.filter ?? (typeof item?.selector.pattern === "string" ? item.selector.pattern : "—")}</code></td>
            <td><code>{item?.created_by ?? "—"}</code></td><td>{item?.created_at ?? "—"}</td>
            <td>{item?.sent ?? "—"}</td><td>{item?.dropped ?? "—"}</td><td>{row.reason ?? "—"}</td>
            <td>{mayDelete ? <form method="post" action={actionPath}>
              {hidden}<input type="hidden" name="id" value={row.id} />
              <button class="btn btn-secondary btn-sm" type="submit" name="action" value="delete" aria-label={`Delete subscription ${row.id}`}>Delete</button>
            </form> : null}</td>
          </tr>;
        })}</tbody>
      </table></div>}
    {subscriptions.add.length ? <form method="post" action={actionPath} class="subscription-add">
      {hidden}
      {subscriptions.add.map(input => <div class="field">
        <label for={`sub-${input.name}`}>{input.label}{input.list ? " (comma-separated)" : ""}</label>
        <input id={`sub-${input.name}`} name={`sub-${input.name}`} required={input.required}
          maxlength={input.name === "target" ? 64 : 512} autocomplete="off" spellcheck="false" />
      </div>)}
      <Button name="action" value="add" tone="secondary">Add subscription</Button>
    </form> : null}
  </Card>;
}
