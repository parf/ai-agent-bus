import { proposalID, proposalUnavailable, proposedChange, unsupportedProposal, type AskAIProposal } from "./ask-ai-proposal.ts";
import { Refusal, type Ctx } from "./ctx.ts";
import { json } from "./http.ts";

const disabled = "Ask AI is not enabled yet.";
const detailPages = new Set(["/agent", "/runner", "/service", "/queue", "/pubsub/channel", "/resource"]);
const openStates = new Set(["disabled", "starting", "ready", "failed"]);
const proposalStates = new Set(["taken", "dismissed", "disabled", "failed"]);
const promptStates = new Set(["disabled", "answer", "failed"]);

type RunnerRequest =
  | { action: "open" | "status" | "reset" | "compact" }
  | { action: "take-proposal" | "dismiss-proposal"; proposal_id: string }
  | { action: "prompt"; prompt: string };
type SessionReply = { state: string; message?: string; runtime?: string; login?: string; idle_until?: number; attached?: boolean };
type RunnerReply = SessionReply & { proposal?: unknown };
export type AskAIReply = SessionReply & { proposal?: AskAIProposal };

function failure(message: string): AskAIReply {
  return { state: "failed", message };
}

// Refusal.detail is the daemon's human error when it supplied one.
function words(detail: string | undefined, fallback: string) {
  const message = detail?.trim();
  return message && !message.startsWith("{") && !message.startsWith("[") ? message : fallback;
}

export async function askAI(ctx: Ctx): Promise<Response> {
  if (!ctx.signedIn) return json(failure("Sign in to use Ask AI."), 401);
  const action = ctx.f("action");
  if (action === "open" || action === "status" || action === "reset" || action === "compact") {
    const { proposal, ...reply } = await callRunner(ctx, { action });
    if (reply.state !== "ready" || proposal === undefined) return json(reply);
    const change = proposedChange(proposal);
    return json(change ? { ...reply, proposal: change.preview } : { ...reply, message: unsupportedProposal });
  }
  if (action === "confirm-proposal" || action === "dismiss-proposal") {
    return finishProposal(ctx, action === "confirm-proposal");
  }
  const prompt = ctx.f("prompt").trim();
  if (action !== "prompt" || !prompt || prompt.length > 4000) {
    return json(failure("Enter a question of at most 4000 characters."), 400);
  }

  // This response carries admission followed by one whole outcome. A dropped
  // page never retries the question. Job recovery is a separate slice.
  let active = true;
  const encoder = new TextEncoder();
  const stream = new ReadableStream<Uint8Array>({
    start(controller) {
      const emit = (reply: AskAIReply) => {
        if (active) controller.enqueue(encoder.encode(JSON.stringify(reply) + "\n"));
      };
      void callRunner(ctx, { action: "prompt", prompt }, () => emit({ state: "accepted" }))
        .then(({ proposal: _proposal, ...reply }) => emit(reply))
        .finally(() => { if (active) controller.close(); });
    },
    cancel() { active = false; },
  });
  return new Response(stream, { headers: { "Content-Type": "application/x-ndjson; charset=utf-8" } });
}

async function finishProposal(ctx: Ctx, confirm: boolean): Promise<Response> {
  const id = ctx.f("proposal_id");
  if (!proposalID.test(id)) return json(failure(proposalUnavailable), 400);

  // The runner checks its owner and live session and consumes the proposal
  // before returning its immutable contents. A duplicate POST gets no action.
  const reply = await callRunner(ctx, { action: confirm ? "take-proposal" : "dismiss-proposal", proposal_id: id });
  if (reply.state === "dismissed" && !confirm) return json({ state: "dismissed", message: "Proposal dismissed." });
  if (reply.state !== "taken" || !confirm) return json(failure(words(reply.message, proposalUnavailable)), 409);
  const change = proposedChange(reply.proposal);
  if (!change || change.preview.id !== id) return json(failure(unsupportedProposal), 409);
  try {
    await ctx.bus("POST", change.path, { body: change.body });
    return json({ state: "applied", message: "Change applied." });
  } catch (error) {
    if (error instanceof Refusal && error.status < 500) {
      return json(failure(words(error.detail, "The daemon refused this change.")), error.status);
    }
    return json(failure("The outcome is unknown. Check the current state before proposing the change again."), 502);
  }
}

async function callRunner(ctx: Ctx, request: RunnerRequest, onSent?: () => void): Promise<RunnerReply> {
  const { action } = request;
  const opening = action !== "prompt";
  const changing = action === "take-proposal" || action === "dismiss-proposal";
  const fallback = opening ? "The user-account runner could not be reached." : "The question could not be delivered to the Claude session.";
  try {
    const { you } = await ctx.status();
    if (!/^[a-z][a-z0-9_-]{0,21}$/.test(you)) return { state: "disabled", message: disabled };
    // Match the owner and user-runner name as setup does when it keeps an existing
    // record across a change to the bus realm.
    const prefix = `#runner/${you}-user@`;
    const candidates = (await ctx.ls()).filter(r =>
      r.kind === "agent" && r.owner === you && r.name.startsWith(prefix) &&
      /^[a-z0-9][a-z0-9._-]*$/.test(r.name.slice(prefix.length)));
    if (candidates.length > 1) return failure("More than one user-account runner is registered for this account.");
    const runner = candidates[0];
    if (!runner) return { state: "disabled", message: disabled + " Your user-account runner is unavailable." };
    const body = request.action === "prompt" ? { ...request, page: await currentPage(ctx) } : request;
    const result = await ctx.call(runner.name, "ask-ai " + JSON.stringify(body), opening ? 5000 : 95_000, undefined, {
      expectedFrom: runner.name, onSent,
    });
    if (result.kind !== "answer") {
      const noAnswer = changing ? proposalUnavailable : opening ? "The user-account runner did not report readiness." :
        "The runner did not confirm delivery. Your question may have reached the Claude session.";
      return failure(words(result.kind === "lost" ? result.why : undefined, noAnswer));
    }
    let reply: Partial<Record<keyof RunnerReply, unknown>>;
    try { reply = JSON.parse(result.body); } catch {
      return opening ? { state: "disabled", message: disabled } :
        failure("The runner did not confirm delivery to the Claude session.");
    }
    if (!reply || typeof reply.state !== "string" || !(changing ? proposalStates : opening ? openStates : promptStates).has(reply.state) ||
        ((reply.state === "answer" || reply.state === "failed" || reply.state === "disabled") && typeof reply.message !== "string")) {
      return failure("The user-account runner returned an invalid Ask AI response.");
    }
    return {
      state: reply.state,
      message: typeof reply.message === "string" ? reply.message : undefined,
      runtime: reply.runtime === "Claude Code" ? reply.runtime : undefined,
      login: typeof reply.login === "string" ? reply.login : undefined,
      idle_until: typeof reply.idle_until === "number" && Number.isSafeInteger(reply.idle_until) ? reply.idle_until : undefined,
      attached: reply.attached === true ? true : undefined,
      proposal: reply.state === "ready" || reply.state === "taken" ? reply.proposal : undefined,
    };
  } catch (error) {
    if (error instanceof Refusal) {
      return failure(error.status === 401 ? "Sign in to use Ask AI." : words(error.detail, fallback));
    }
    return failure(fallback);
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
