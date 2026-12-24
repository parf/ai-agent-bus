import { Refusal, type Ctx } from "./ctx.ts";
import { json } from "./http.ts";
import { askAIRuntimes, decodeEnabledRuntimes, isAskAIRuntime, type AskAIRuntime } from "./ask-ai-runtime.ts";
import { badRunnerStatus, runnerContact, runnerHelp, runnerNoAnswer, runnerUnreachable } from "./ask-ai-availability.ts";

const noRunner = runnerHelp("Ask AI is not enabled yet. Your user-account runner is unavailable.",
  "Ask the node administrator to install or enable a user-account runner for your login.");
const duplicateRunners = runnerHelp("More than one user-account runner is registered for this account.",
  "Ask the node administrator to keep one user-account runner record for your login and remove the duplicates.");
const notRunning = runnerHelp("Your user-account runner is not running.",
  "Start your user-account runner on its host. On a Mac, log in at the desktop.");
const detailPages = new Set(["/agent", "/runner", "/service", "/queue", "/pubsub/channel", "/resource"]);
const runtimeLabels = new Set<string>(askAIRuntimes.map(({ label }) => label));
const openStates = new Set(["disabled", "starting", "ready", "failed"]);
const jobStates = new Set(["disabled", "job", "failed"]);
const historyStates = new Set(["disabled", "jobs", "failed"]);
const watchStates = new Set([...jobStates, "watching"]);
const jobID = /^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/;
// A job is accepted until its whole answer, a failure or an interruption (RD220).
const publicJobStates = new Set(["accepted", "answer", "failed", "interrupted"]);

export type AskAIJob = {
  id: string;
  session: string;
  owner: string;
  question: string;
  started: number;
  sequence: number;
  state: string;
  message?: string;
};

/** A message the session put in the panel by itself; it answers no question. */
export type AskAIPost = { id: string; session: string; time: number; text: string };

type RunnerRequest =
  | { action: "open" | "reset"; runtime?: AskAIRuntime }
  | { action: "status" | "renew" | "compact" }
  | { action: "stop"; job_id?: string }
  | { action: "jobs" }
  | { action: "watch-job"; job_id: string; after: number }
  | { action: "prompt"; prompt: string; job_id: string };
type SessionReply = { state: string; message?: string; runtime?: string; enabled_runtimes?: AskAIRuntime[]; login?: string; idle_until?: number; attached?: boolean; start_again?: boolean; latest_post?: number;
  /** The runner is not there, gave no answer, or says that it is shutting down: ask again. */
  away?: boolean };
type JobReply = { job?: AskAIJob; jobs?: AskAIJob[]; posts?: AskAIPost[]; session?: string };
export type AskAIReply = SessionReply & JobReply;
type RunnerReply = AskAIReply;

function failure(message: string): AskAIReply {
  return { state: "failed", message };
}

function away(message: string, state = "failed"): AskAIReply {
  return { state, message, away: true };
}

// The daemon took a question for the runner and no usable reply came back: the runner may have accepted it. The
// panel keeps such a question pending and asks the runner what came of it; "failed" says it was not taken.
function unconfirmed(message: string): AskAIReply {
  return { state: "unconfirmed", message };
}

// Refusal.detail is the daemon's human error when it supplied one.
function words(detail: string | undefined, fallback: string) {
  const message = detail?.trim();
  return message && !message.startsWith("{") && !message.startsWith("[") ? message : fallback;
}

export async function askAI(ctx: Ctx): Promise<Response> {
  if (!ctx.signedIn) return json(failure("Sign in to use Ask AI."), 401);
  if (!ctx.askAITransport) return json(failure("Ask AI requires HTTPS or a loopback Web Face bind."), 403);
  const action = ctx.f("action");
  const choices = ctx.form?.getAll("runtime") ?? [];
  if (action === "open" || action === "reset") {
    if (choices.length === 0) return json(await callRunner(ctx, { action }));
    const [runtime] = choices;
    if (choices.length !== 1 || !isAskAIRuntime(runtime)) {
      return json(failure("Unknown Ask AI runtime. Choose a runtime in the Ask AI panel."), 400);
    }
    return json(await callRunner(ctx, { action, runtime }));
  }
  if (choices.length) return json(failure("Only an Ask AI start or reset takes a runtime choice."), 400);
  if (action === "status" || action === "renew" || action === "compact") {
    return json(await callRunner(ctx, { action }));
  }
  if (action === "stop") {
    // With a job ID it stops that question and keeps the session; alone, it ends the session.
    const id = ctx.f("job_id");
    if (id && !jobID.test(id)) return json(failure("Invalid Ask AI job ID."), 400);
    return json(await callRunner(ctx, id ? { action, job_id: id } : { action }));
  }
  if (action === "jobs") return json(await callRunner(ctx, { action }));
  if (action === "watch-job") {
    const id = ctx.f("job_id");
    if (id && !jobID.test(id)) return json(failure("Invalid Ask AI job ID."), 400);
    return watchJobs(ctx, id);
  }

  const prompt = ctx.f("prompt").trim();
  const id = ctx.f("job_id");
  if (action !== "prompt" || !prompt || prompt.length > 4000 || !jobID.test(id)) {
    return json(failure("Enter a question of at most 4000 characters with its Ask AI job ID."), 400);
  }
  return json(await callRunner(ctx, { action: "prompt", prompt, job_id: id }));
}

// Signing out ends the person's Ask AI session with the sign-in, before the
// face drops the credential that reaches the runner. It never blocks sign-out
// for long: an absent or silent runner is left to its lease.
export async function stopAskAI(ctx: Ctx): Promise<void> {
  const deadline = AbortSignal.timeout(2000);
  await callRunner(ctx, { action: "stop" }, deadline, deadline);
}

// A pull holds at most one current state. The browser can disappear or
// backpressure the stream without keeping a queue or stopping the runner.
function watchJobs(ctx: Ctx, id: string): Response {
  const controllerAbort = new AbortController();
  const signal = AbortSignal.any([controllerAbort.signal, ctx.req.signal]);
  let latest: AskAIJob | undefined;
  let first = true;
  const encoder = new TextEncoder();
  const stream = new ReadableStream<Uint8Array>({
    async pull(controller) {
      if (signal.aborted) return;
      const reply = await callRunner(ctx, {
        action: "watch-job", job_id: latest?.id ?? id, after: latest?.sequence ?? (first ? -1 : 0),
      }, signal);
      const empty = first && !id && reply.state === "watching";
      first = false;
      if (signal.aborted) return;
      if (reply.job) latest = reply.job;
      controller.enqueue(encoder.encode(JSON.stringify(reply) + "\n"));
      // Idle and terminal jobs require no subscription. An unattended
      // tab must not keep its sign-in alive by polling a finished job.
      if (empty || (latest && latest.state !== "accepted") ||
          reply.state === "failed" || reply.state === "disabled") controller.close();
    },
    cancel() { controllerAbort.abort(); },
  });
  return new Response(stream, { headers: { "Content-Type": "application/x-ndjson; charset=utf-8" } });
}

function decodeJob(value: unknown, owner: string): AskAIJob | undefined {
  if (!value || typeof value !== "object") return;
  const row = value as Record<string, unknown>;
  if (typeof row.id !== "string" || !jobID.test(row.id) || row.owner !== owner ||
      typeof row.question !== "string" || row.question.length > 4000 ||
      typeof row.session !== "string" || row.session.length > 64 ||
      typeof row.state !== "string" || !publicJobStates.has(row.state) ||
      typeof row.started !== "number" || !Number.isSafeInteger(row.started) || row.started < 1 ||
      typeof row.sequence !== "number" || !Number.isSafeInteger(row.sequence) || row.sequence < 1) return;
  // The retired preview is refused with its job, not read around.
  if ("preview" in row) return;
  if (row.message !== undefined && (typeof row.message !== "string" || row.message.length > 16_000)) return;
  return {
    id: row.id, owner, session: row.session, question: row.question, state: row.state,
    started: row.started, sequence: row.sequence, message: row.message,
  };
}

const postTime = (value: unknown): value is number => typeof value === "number" && Number.isSafeInteger(value) && value > 0;

/** The valid posts of a history reply. A bad one is left out: posts never cost the answers beside them. */
export function decodePosts(value: unknown): AskAIPost[] | undefined {
  if (!Array.isArray(value)) return undefined;
  const posts: AskAIPost[] = [];
  for (const row of value.slice(-10)) {
    if (!row || typeof row !== "object") continue;
    const { id, session, time, text } = row as Record<string, unknown>;
    if (typeof id !== "string" || !/^[A-Za-z0-9_-]{1,64}$/.test(id) || typeof session !== "string" || session.length > 64 ||
        !postTime(time) || typeof text !== "string" || !text.trim() || text.length > 16_000) continue;
    posts.push({ id, session, time, text });
  }
  return posts;
}

/** Whether a bus person can own a user-account runner here: their login name,
 *  by this host's rule, the one setup applies (internal/askai LoginName). A Mac
 *  short name may hold dots. The table both sides test is
 *  internal/askai/testdata/login-names.json. */
export function loginName(person: string, platform: NodeJS.Platform = process.platform): boolean {
  return platform === "darwin" ? /^[a-z][a-z0-9._-]{0,30}$/.test(person) : /^[a-z][a-z0-9_-]{0,21}$/.test(person);
}

function ineligibleLogin(person: string): string {
  const rule = process.platform === "darwin"
    ? "a login name of lowercase letters, digits, '.', '_' and '-', starting with a letter, at most 31 characters"
    : "a login name of lowercase letters, digits, '_' and '-', starting with a letter, at most 22 characters";
  return runnerHelp(`Ask AI is not available for the login ${person}. It needs ${rule}.`,
    "Use an eligible local login and ask the node administrator to set up its user-account runner.");
}

// discover, when set, bounds finding the runner too; a watch stream instead
// reuses the page's shared lookups on every pull.
async function callRunner(ctx: Ctx, request: RunnerRequest, signal?: AbortSignal, discover?: AbortSignal): Promise<RunnerReply> {
  const { action } = request;
  const opening = action !== "prompt";
  const fallback = opening ? runnerUnreachable : "The question could not be delivered to the Ask AI session.";
  try {
    const { you } = await ctx.status(discover);
    if (!loginName(you)) return { state: "disabled", message: ineligibleLogin(you) };
    // Match the owner and user-runner name as setup does when it keeps an existing
    // record across a change to the bus realm; a bare name is this node's (SN1).
    const bare = `#runner/${you}-user`, prefix = `${bare}@`;
    const candidates = (await ctx.ls(discover)).filter(r =>
      r.kind === "agent" && r.owner === you && (r.name === bare || r.name.startsWith(prefix) &&
      /^[a-z0-9][a-z0-9._-]*$/.test(r.name.slice(prefix.length))));
    if (candidates.length > 1) return failure(duplicateRunners);
    const runner = candidates[0];
    if (!runner) return away(noRunner, "disabled");
    const body = request.action === "prompt" ? { ...request, page: await currentPage(ctx) } : request;
    // Once the send is on its way, only the daemon's refusal says the message did not go. For a question, anything
    // else short of the runner's own valid reply leaves its delivery in doubt: a send whose response never came,
    // a lost or missing answer, a reply that cannot be read.
    const doubt = action === "prompt" ? unconfirmed : failure;
    let result: Awaited<ReturnType<Ctx["call"]>>;
    try {
      result = await ctx.call(runner.name, "ask-ai " + JSON.stringify(body), action === "watch-job" ? 12_000 : 5000, undefined, {
        expectedFrom: runner.name, signal,
      });
    } catch (error) {
      if (error instanceof Refusal || action !== "prompt") throw error;
      return unconfirmed("The runner did not confirm the question. Reopen Ask AI to see its result.");
    }
    if (result.kind !== "answer") {
      // No answer, and the runner held no read when it was looked up: it is
      // not running, such as a Mac desktop runner while its person is logged
      // out. Said apart from a face failure; a runner between reads still
      // answers, so only the missing answer counts.
      if (opening && runner.readers === 0) return away(notRunning, "disabled");
      const noAnswer = action === "prompt"
        ? "The runner did not confirm the question. Reopen Ask AI to see its result."
        : runnerNoAnswer;
      const message = words(result.kind === "lost" ? result.why : undefined, noAnswer);
      return opening ? away(runnerContact(message)) : unconfirmed(message);
    }
    let reply: Partial<Record<keyof RunnerReply, unknown>>;
    try { reply = JSON.parse(result.body); } catch {
      return opening ? { state: "disabled", message: badRunnerStatus } :
        doubt("The runner did not confirm delivery to the Ask AI session.");
    }
    const stopsQuestion = request.action === "stop" && !!request.job_id;
    const allowed = action === "prompt" || stopsQuestion ? jobStates : action === "jobs" ? historyStates :
      action === "watch-job" ? watchStates : openStates;
    if (!reply || typeof reply.state !== "string" || !allowed.has(reply.state) ||
        ((reply.state === "failed" || reply.state === "disabled") && typeof reply.message !== "string")) {
      return doubt(opening ? badRunnerStatus : "The user-account runner returned an invalid Ask AI response.");
    }
    if (reply.state === "job") {
      const job = decodeJob(reply.job, you);
      if (!job || ((request.action === "prompt" || request.action === "watch-job" || request.action === "stop") &&
          request.job_id && job.id !== request.job_id)) {
        return doubt("The user-account runner returned an invalid Ask AI job.");
      }
      return { state: "job", job };
    }
    if (action === "jobs" && reply.state === "jobs") {
      if (!Array.isArray(reply.jobs) || reply.jobs.length > 6) return failure("The user-account runner returned invalid Ask AI history.");
      const jobs = reply.jobs.map(row => decodeJob(row, you));
      if (jobs.some(row => row === undefined)) return failure("The user-account runner returned invalid Ask AI history.");
      return {
        state: "jobs", jobs: jobs as AskAIJob[], posts: decodePosts(reply.posts),
        session: typeof reply.session === "string" && reply.session.length <= 64 ? reply.session : undefined,
      };
    }
    return {
      state: reply.state,
      message: typeof reply.message === "string" ? reply.message : undefined,
      runtime: typeof reply.runtime === "string" && runtimeLabels.has(reply.runtime) ? reply.runtime : undefined,
      enabled_runtimes: decodeEnabledRuntimes(reply.enabled_runtimes),
      login: typeof reply.login === "string" ? reply.login : undefined,
      idle_until: typeof reply.idle_until === "number" && Number.isSafeInteger(reply.idle_until) ? reply.idle_until : undefined,
      attached: reply.attached === true ? true : undefined,
      start_again: reply.start_again === true ? true : undefined,
      away: reply.away === true ? true : undefined,
      latest_post: postTime(reply.latest_post) ? reply.latest_post : undefined,
    };
  } catch (error) {
    if (error instanceof Refusal && error.status === 401) return failure("Sign in to use Ask AI.");
    const message = words(error instanceof Refusal ? error.detail : undefined, fallback);
    return opening ? away(runnerContact(message)) : failure(message);
  }
}

async function currentPage(ctx: Ctx) {
  const path = ctx.f("page");
  if (!/^\/[a-z0-9/_-]{0,127}$/.test(path) || path.startsWith("//")) return undefined;
  const name = ctx.f("name");
  const text = ctx.f("selection").trim().slice(0, 1000);
  const anchor = ctx.f("anchor");
  const selection = text ? { text, anchor: /^[a-zA-Z0-9_-]{1,80}$/.test(anchor) ? anchor : undefined } : undefined;
  const page = { path, selection };
  if (!detailPages.has(path) || !name || name.length > 64) return page;
  try {
    const record = await ctx.lookup(name);
    // Ask for the signed-in visitor's view. Only the name and displayed
    // description cross the bridge, never other attributes or form fields.
    return { ...page, name: record.name, description: record.descr?.slice(0, 2000) };
  } catch (error) {
    if (error instanceof Refusal && (error.status === 403 || error.status === 404)) return page;
    throw error;
  }
}
