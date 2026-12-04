import type { AskAIJob, AskAIReply as Reply } from "../ask-ai.ts";
import { askAIControls, askAISendsOn } from "./ask-ai-controls.ts";
import { followAskAIJobs, mergeAskAIJobs, newAskAIJobID } from "./ask-ai-jobs.ts";

function post(fields: Record<string, string>, signal?: AbortSignal): Promise<Response> {
  return fetch("/ask-ai", { method: "POST", body: new URLSearchParams(fields), signal });
}

async function request(fields: Record<string, string>, signal?: AbortSignal): Promise<Reply> {
  return (await post(fields, signal)).json();
}

function pageSelection(): { text: string; anchor: string } | undefined {
  const selection = window.getSelection();
  const main = document.getElementById("main");
  if (!main || !selection?.rangeCount || selection.isCollapsed ||
      !main.contains(selection.anchorNode) || !main.contains(selection.focusNode)) return;
  const range = selection.getRangeAt(0);
  const text = range.toString().trim().slice(0, 1000);
  if (!text) return;
  const anchor = [...main.querySelectorAll("h1[id], h2[id], h3[id], h4[id], h5[id], h6[id]")]
    .findLast(heading => range.comparePoint(heading, 0) <= 0)?.id ?? "";
  return { text, anchor };
}

export function initAskAI() {
  const button = document.querySelector<HTMLButtonElement>("[data-ask-ai-open]");
  const dialog = document.querySelector<HTMLDialogElement>("#ask-ai");
  if (!button || !dialog) return;
  const form = dialog.querySelector<HTMLFormElement>("[data-ask-ai-form]");
  const status = dialog.querySelector<HTMLElement>("[data-ask-ai-status]");
  const health = dialog.querySelector<HTMLElement>("[data-ask-ai-health]");
  const controls = dialog.querySelector<HTMLElement>("[data-ask-ai-controls]");
  const controlButtons = [...dialog.querySelectorAll<HTMLButtonElement>("[data-ask-ai-control]")];
  const messages = dialog.querySelector<HTMLElement>("[data-ask-ai-messages]");
  const proposalRegion = dialog.querySelector<HTMLElement>("[data-ask-ai-proposal]");
  const proposalTemplate = dialog.querySelector<HTMLTemplateElement>("[data-ask-ai-proposal-template]");
  const proposalResult = dialog.querySelector<HTMLElement>("[data-ask-ai-proposal-result]");
  const audit = dialog.querySelector<HTMLElement>("[data-ask-ai-audit]");
  const auditPanel = dialog.querySelector<HTMLElement>("[data-ask-ai-audit-panel]");
  const streamStatus = dialog.querySelector<HTMLElement>("[data-ask-ai-stream-status]");
  const input = dialog.querySelector<HTMLTextAreaElement>("#ask-ai-prompt");
  const send = dialog.querySelector<HTMLButtonElement>("[data-ask-ai-send]");
  const selectionLabel = dialog.querySelector<HTMLElement>("[data-ask-ai-selection]");
  const includeSelection = selectionLabel?.querySelector<HTMLInputElement>("input");
  let selected: ReturnType<typeof pageSelection>;
  button.addEventListener("pointerdown", () => { selected = pageSelection(); });

  let readiness: AbortController | undefined;
  let watching: AbortController | undefined;
  let jobs: AskAIJob[] = [];
  let hideThrough = 0;
  let current: Reply | undefined;
  let clock: ReturnType<typeof setInterval> | undefined;
  let busy = false;
  let shownProposal: string | undefined;

  function setHealth(reply: Reply) {
    if (!health) return;
    current = reply;
    const info = [reply.runtime, reply.login];
    if (reply.attached) info.push("Terminal attached");
    else if (reply.idle_until) {
      const minutes = Math.max(0, Math.ceil((reply.idle_until - Date.now()) / 60_000));
      info.push(minutes === 0 ? "Idle limit reached" : `Idle stop in ${minutes} min`);
    }
    health.textContent = info.filter(Boolean).join(" · ");
    health.hidden = !health.textContent;
  }

  function showProposal(proposal?: Reply["proposal"]) {
    if (!proposalRegion || !proposalTemplate || shownProposal === proposal?.id) return;
    shownProposal = proposal?.id;
    proposalRegion.replaceChildren();
    if (!proposal) return;

    // Each card's buttons close over the ID that was actually rendered. If a
    // replacement arrives, the old buttons are removed with the old preview.
    const card = proposalTemplate.content.cloneNode(true) as DocumentFragment;
    card.querySelector("[data-ask-ai-proposal-title]")!.textContent = proposal.title;
    card.querySelector("[data-ask-ai-proposal-target]")!.textContent = proposal.target;
    const effect = card.querySelector<HTMLElement>("[data-ask-ai-proposal-effect]")!;
    effect.textContent = proposal.effect ?? "";
    effect.hidden = !effect.textContent;
    for (const control of card.querySelectorAll<HTMLButtonElement>("[data-ask-ai-proposal-action]")) {
      control.disabled = busy || jobPending();
      control.addEventListener("click", () => void finishProposal(control.dataset.askAiProposalAction!, proposal.id));
    }
    proposalRegion.append(card);
  }

  async function finishProposal(action: string, id: string) {
    if (busy || jobPending() || shownProposal !== id || !proposalResult) return;
    setBusy(true);
    readiness?.abort();
    proposalResult.hidden = false;
    proposalResult.textContent = action === "confirm-proposal" ? "Applying the confirmed change…" : "Dismissing proposal…";
    try {
      const reply = await request({ action, proposal_id: id });
      proposalResult.textContent = reply.message ?? "The proposal is no longer available.";
    } catch {
      proposalResult.textContent = action === "confirm-proposal"
        ? "The outcome is unknown. Check the current state before proposing the change again."
        : "Could not confirm the dismissal.";
    } finally {
      showProposal();
      setBusy(false);
      if (dialog?.open) observe("status", true);
    }
  }

  function showReady(reply: Reply) {
    setHealth(reply);
    const ready = reply.state === "ready";
    showProposal(ready ? reply.proposal : undefined);
    if (form) form.hidden = !ready;
    const offered = askAIControls(reply.state);
    if (controls) controls.hidden = !offered.length;
    for (const control of controlButtons) control.hidden = !offered.includes(control.dataset.askAiControl!);
    updateButtons();
  }

  function observe(action: "open" | "status", quiet = false) {
    if (!form || !status || busy) return;
    readiness?.abort();
    readiness = new AbortController();
    if (action === "open") {
      showReady({ state: "starting" });
      status.textContent = "Checking your Ask AI session…";
    }
    void checkReadiness(action, reply => {
      showReady(reply);
      if (!quiet || reply.state !== "ready" || reply.message) {
        status.textContent = reply.message ?? (reply.state === "ready" ? "Ask AI is ready." : "Waiting for Ask AI to start…");
      }
    }, readiness.signal);
  }
  button.addEventListener("click", () => {
    selected = pageSelection() ?? selected;
    if (selectionLabel && includeSelection) {
      selectionLabel.hidden = !selected;
      includeSelection.checked = false;
    }
    dialog.showModal();
    observe("open");
    if (form) watchJobs();
    clock = setInterval(() => {
      if (current?.state === "ready" && !busy) observe("status", true);
    }, 15_000);
  });
  dialog.addEventListener("close", () => {
    readiness?.abort();
    watching?.abort();
    showProposal();
    clearInterval(clock);
    selected = undefined;
  });
  if (!form || !status || !messages || !input || !send) return;

  function watchJobs(id = "") {
    watching?.abort();
    watching = new AbortController();
    void followAskAIJobs(post, watching.signal, showJobs, message => {
      if (streamStatus) {
        streamStatus.textContent = message;
        streamStatus.hidden = !message;
      }
    }, id);
  }

  function jobPending() {
    const latest = jobs.at(-1);
    return latest?.state === "accepted" || latest?.state === "progress";
  }

  function updateButtons() {
    const disabled = busy || jobPending();
    if (send) send.disabled = disabled;
    for (const control of controlButtons) control.disabled = disabled || !!current?.attached;
    for (const control of proposalRegion?.querySelectorAll<HTMLButtonElement>("[data-ask-ai-proposal-action]") ?? []) control.disabled = disabled;
  }

  function setBusy(value: boolean) {
    busy = value;
    updateButtons();
  }

  function message(who: string, text: string) {
    const item = document.createElement("p");
    const label = document.createElement("strong");
    label.textContent = who;
    item.append(label, document.createTextNode("\n" + text));
    return item;
  }

  function showJobs(updates: AskAIJob[]) {
    const hadPending = jobPending();
    jobs = mergeAskAIJobs(jobs, updates);
    const chat = document.createDocumentFragment();
    const recent = document.createDocumentFragment();
    for (const job of jobs) {
      const summary = document.createElement("li");
      summary.textContent = job.owner + " · " + job.question;
      recent.append(summary);
      if (job.started <= hideThrough) continue;
      chat.append(message("You", job.question));
      const working = job.state === "progress" || job.state === "accepted";
      const text = working
        ? [job.preview, "Accepted by the runner. Ask AI is working…"].filter(Boolean).join("\n\n")
        : [job.preview, job.message].filter(Boolean).join("\n\n");
      chat.append(message("Ask AI", text));
    }
    messages?.replaceChildren(chat);
    if (messages) messages.scrollTop = messages.scrollHeight;
    audit?.replaceChildren(recent);
    if (auditPanel) auditPanel.hidden = !jobs.length;
    updateButtons();
    if (hadPending && !jobPending() && dialog?.open) observe("status", true);
  }

  for (const control of controlButtons) {
    control.addEventListener("click", async () => {
      const action = control.dataset.askAiControl!;
      if (busy || jobPending() || !askAIControls(current?.state).includes(action)) return;
      setBusy(true);
      status.textContent = action === "reset" ? "Starting again…" : "Requesting compaction…";
      try {
        const reply = await request({ action });
        if (reply.state === "failed") {
          status.textContent = reply.message ?? "The session could not apply the request.";
          return;
        }
        showReady(reply);
        status.textContent = reply.message ?? "Waiting for Ask AI to start…";
        if (action === "reset" && reply.state === "starting") {
          hideThrough = jobs.at(-1)?.started ?? 0;
          messages.replaceChildren();
          setBusy(false);
          if (dialog.open) observe("status");
        }
      } catch {
        status.textContent = "The user-account runner could not be reached.";
      } finally {
        setBusy(false);
      }
    });
  }

  const mac = /Mac|iPhone|iPad/.test(navigator.platform);
  input.addEventListener("keydown", event => {
    if (!askAISendsOn(event, mac)) return;
    event.preventDefault();
    form.requestSubmit();
  });

  form.addEventListener("submit", async event => {
    event.preventDefault();
    const prompt = input.value.trim();
    if (!prompt || busy || jobPending() || current?.state !== "ready") return;
    setBusy(true);
    readiness?.abort();
    status.textContent = "Sending your question…";
    const id = newAskAIJobID();
    watchJobs(id);
    const page = location.pathname;
    const name = new URLSearchParams(location.search).get("name") ?? "";
    const snippet = includeSelection?.checked ? selected : undefined;
    try {
      const reply = await request({
        action: "prompt", job_id: id, prompt, page, name,
        selection: snippet?.text ?? "", anchor: snippet?.anchor ?? "",
      });
      if (reply.job) {
        showJobs([reply.job]);
        if (input.value.trim() === prompt) input.value = "";
        status.textContent = "Ask AI is ready.";
      } else {
        status.textContent = reply.message ?? "The runner did not confirm the question. Check recent Ask AI jobs for its result.";
        if (reply.state === "disabled") showReady(reply);
      }
    } catch {
      status.textContent = "The runner did not confirm the question. Check recent Ask AI jobs for its result.";
    } finally {
      setBusy(false);
      if (dialog.open && current?.state === "ready") observe("status", true);
    }
  });
}

async function checkReadiness(action: "open" | "status", update: (reply: Reply) => void, signal: AbortSignal) {
  const deadline = Date.now() + 45_000;
  try {
    while (!signal.aborted) {
      const reply = await request({ action }, signal);
      if (signal.aborted) return;
      update(reply);
      if (reply.state !== "starting") return;
      if (Date.now() >= deadline) break;
      action = "status";
      await new Promise(resolve => setTimeout(resolve, 750));
    }
  } catch {
    if (!signal.aborted) update({ state: "failed", message: "The user-account runner could not be reached." });
    return;
  }
  if (!signal.aborted) update({ state: "failed", message: "Ask AI did not become ready. Reopen Ask AI to check again." });
}
