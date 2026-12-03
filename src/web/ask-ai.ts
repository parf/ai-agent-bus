import { Refusal, type Ctx } from "./ctx.ts";
import { json } from "./http.ts";

const disabled = "Ask AI is not enabled yet.";
const detailPages = new Set(["/agent", "/runner", "/service", "/queue", "/pubsub/channel", "/resource"]);
const openStates = new Set(["disabled", "starting", "ready", "failed"]);
const promptStates = new Set(["disabled", "answer", "failed"]);

type SessionAction = "open" | "status" | "reset" | "compact";
export type AskAIReply = { state: string; message?: string; runtime?: string; login?: string; idle_until?: number; attached?: boolean };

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
    return json(await callRunner(ctx, action, ""));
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
      void callRunner(ctx, "prompt", prompt, () => emit({ state: "accepted" }))
        .then(emit)
        .finally(() => { if (active) controller.close(); });
    },
    cancel() { active = false; },
  });
  return new Response(stream, { headers: { "Content-Type": "application/x-ndjson; charset=utf-8" } });
}

async function callRunner(ctx: Ctx, action: SessionAction | "prompt", prompt: string, onSent?: () => void): Promise<AskAIReply> {
  const opening = action !== "prompt";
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
    const request = opening ? { action } : { action, prompt, page: await currentPage(ctx) };
    const result = await ctx.call(runner.name, "ask-ai " + JSON.stringify(request), opening ? 5000 : 95_000, undefined, {
      expectedFrom: runner.name, onSent,
    });
    if (result.kind !== "answer") {
      const noAnswer = opening ? "The user-account runner did not report readiness." :
        "The runner did not confirm delivery. Your question may have reached the Claude session.";
      return failure(words(result.kind === "lost" ? result.why : undefined, noAnswer));
    }
    let reply: Partial<Record<keyof AskAIReply, unknown>>;
    try { reply = JSON.parse(result.body); } catch {
      return opening ? { state: "disabled", message: disabled } :
        failure("The runner did not confirm delivery to the Claude session.");
    }
    if (!reply || typeof reply.state !== "string" || !(opening ? openStates : promptStates).has(reply.state) ||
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
