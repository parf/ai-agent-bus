import { askAIMarkdownNodes } from "./ask-ai-markdown.ts";
import type { AskAIJob, AskAIReply as Reply } from "../ask-ai.ts";
import { askAIRuntimes, isAskAIRuntime, type AskAIRuntime } from "../ask-ai-runtime.ts";
import { askAIAtNewest, askAIClock, askAIControlFields, askAIControls, askAISendsOn, askAITakesQuestions, askAIThread } from "./ask-ai-controls.ts";
import { openAskAIHistory, purgeAskAIHistory } from "./ask-ai-history.ts";
import { followAskAIJobs, mergeAskAIJobs, newAskAIJobID } from "./ask-ai-jobs.ts";
import { checkAskAIReadiness } from "./ask-ai-readiness.ts";
import { runnerContact, runnerSetupURL, runnerUnreachable } from "../ask-ai-availability.ts";

function post(fields: Record<string, string>, signal?: AbortSignal): Promise<Response> {
  return fetch("/ask-ai", { method: "POST", body: new URLSearchParams(fields), signal });
}

async function request(fields: Record<string, string>, signal?: AbortSignal): Promise<Reply> {
  return (await post(fields, signal)).json();
}

// Availability messages end in the one setup guide. Other runner text stays
// text, even if it looks like markup or contains a URL.
function setStatus(target: HTMLElement, message: string) {
  const lines = message.split("\n");
  if (lines.length !== 3 || lines[2] !== runnerSetupURL) {
    target.textContent = message;
    return false;
  }
  const guide = document.createElement("a");
  guide.href = runnerSetupURL;
  guide.textContent = "User-account runner setup";
  guide.target = "_blank";
  guide.rel = "noopener noreferrer";
  target.replaceChildren(lines[0]!, document.createElement("br"), lines[1]!, document.createElement("br"), guide);
  return true;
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
  let discardHistory = () => {};
  const signout = document.querySelector('form[action="/signout"]');
  // A page that loads signed out, as after a session expired, clears what a sign-out would have. A signed-in page
  // always carries the sign-out form, also when it could not show the panel.
  if (!signout) purgeAskAIHistory();
  signout?.addEventListener("submit", () => {
    discardHistory();
    purgeAskAIHistory();
  });
  const button = document.querySelector<HTMLButtonElement>("[data-ask-ai-open]");
  const dialog = document.querySelector<HTMLDialogElement>("#ask-ai");
  if (!button || !dialog) return;
  const principal = dialog.dataset.askAiPrincipal;
  if (!principal) return;
  const history = openAskAIHistory(principal);
  let exchanges = history.change(rows => rows);
  const form = dialog.querySelector<HTMLFormElement>("[data-ask-ai-form]");
  const status = dialog.querySelector<HTMLElement>("[data-ask-ai-status]");
  const health = dialog.querySelector<HTMLElement>("[data-ask-ai-health]");
  const settings = dialog.querySelector<HTMLElement>("#ask-ai-settings");
  const gear = dialog.querySelector<HTMLButtonElement>("[data-ask-ai-settings-toggle]");
  const controlButtons = [...dialog.querySelectorAll<HTMLButtonElement>("[data-ask-ai-control]")];
  const startControls = dialog.querySelector<HTMLElement>("[data-ask-ai-start]");
  const runtimeControls = dialog.querySelector<HTMLElement>("[data-ask-ai-runtime]");
  const runtimeChoice = dialog.querySelector<HTMLSelectElement>("#ask-ai-runtime");
  const messages = dialog.querySelector<HTMLElement>("[data-ask-ai-messages]");
  const thread = dialog.querySelector<HTMLElement>("[data-ask-ai-thread]");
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
  let current: Reply | undefined;
  let clock: ReturnType<typeof setInterval> | undefined;
  let busy = false;
  let signingOut = false;
  let hasStarted = false;
  let enabledRuntimes: AskAIRuntime[] = [];

  function setSettingsOpen(open: boolean) {
    if (!settings || !gear) return;
    settings.hidden = !open;
    gear.setAttribute("aria-expanded", String(open));
    toNewest();
  }
  gear?.addEventListener("click", () => setSettingsOpen(settings?.hidden === true));

  function showStatus(message: string) {
    const label = current?.state === "ready" ? "Restart" : "Start";
    const text = message.replace(/\b([Ss]elect) (?:Start or Start again|Start again)\b/g, `$1 ${label}`)
      .replace(/\bStart again (ends|retires) it\b/g, `${label} $1 it`);
    if (status && setStatus(status, text)) setSettingsOpen(true);
  }

  function setHealth(reply: Reply) {
    current = reply;
    if (!health) return;
    const runtime = reply.state === "ready" ? (reply.runtime ? `${reply.runtime}, running` : "Running")
      : reply.runtime ?? (reply.state === "failed" || reply.state === "disabled" ? "No active session" : "");
    const info = [runtime, reply.login];
    if (reply.attached) info.push("Terminal attached");
    else if (reply.idle_until) {
      const minutes = Math.max(0, Math.ceil((reply.idle_until - Date.now()) / 60_000));
      info.push(minutes === 0 ? "Idle limit reached" : `Idle stop in ${minutes} min`);
    }
    health.textContent = info.filter(Boolean).join(" · ");
    health.hidden = !health.textContent;
  }

  // The thread follows its newest message while the person is at the bottom.
  // Their own scrolling, or (i), lets go; scrolling back down takes hold again.
  // The measure is taken when they scroll, not at update time: the area
  // itself resizes as the status line and the question box change.
  let following = true;
  messages?.addEventListener("scroll", () => { following = askAIAtNewest(messages); });
  function toNewest(force = false) {
    if (!messages || !(following || force)) return;
    following = true;
    const down = () => { if (following) messages.scrollTop = messages.scrollHeight; };
    down();
    requestAnimationFrame(down);
  }

  function showReady(reply: Reply) {
    const needsSetup = reply.state === "failed" || reply.state === "disabled" || reply.login === "Sign-in required";
    // Let the user close settings while the same sign-in status is polled.
    if (needsSetup && (reply.state !== current?.state || reply.login !== current?.login || reply.message !== current?.message)) setSettingsOpen(true);
    setHealth(reply);
    if (reply.enabled_runtimes) showRuntimes(reply.enabled_runtimes);
    const offered = askAIControls(reply.state, hasStarted || reply.start_again === true);
    for (const control of controlButtons) {
      const action = control.dataset.askAiControl!;
      control.hidden = !offered.includes(action);
      if (action === "reset") control.textContent = reply.state === "ready" ? "Restart" : "Start";
    }
    if (startControls) startControls.hidden = !offered.includes("open") && !offered.includes("reset");
    updateButtons();
    toNewest();
  }

  function showRuntimes(enabled: AskAIRuntime[]) {
    enabledRuntimes = enabled;
    if (!runtimeControls || !runtimeChoice) return;
    runtimeControls.hidden = enabled.length === 0;
    const selected = runtimeChoice.value;
    runtimeChoice.length = 1;
    for (const runtime of askAIRuntimes) {
      if (enabled.includes(runtime.id)) runtimeChoice.add(new Option(runtime.label, runtime.id));
    }
    runtimeChoice.value = isAskAIRuntime(selected) && enabled.includes(selected) ? selected : "";
  }

  function observe(action: "reopen" | "status", quiet = false) {
    if (!form || !status || busy || signingOut) return;
    readiness?.abort();
    readiness = new AbortController();
    if (action === "reopen") {
      showReady({ state: "starting" });
      status.textContent = "Checking your Ask AI session…";
    }
    void checkAskAIReadiness(action === "reopen", reply => {
      if (reply.state === "starting" || reply.state === "ready") hasStarted = true;
      showReady(reply);
      if (!quiet || reply.state !== "ready" || reply.message) {
        showStatus(reply.message ?? (reply.state === "ready" ? "" : "Waiting for Ask AI to start…"));
      }
    }, readiness.signal, request);
  }
  button.addEventListener("click", () => {
    // The `a` key clicks this button, also while the panel is open.
    if (dialog.open || signingOut) return;
    selected = pageSelection() ?? selected;
    if (selectionLabel && includeSelection) {
      selectionLabel.hidden = !selected;
      includeSelection.checked = false;
    }
    exchanges = history.read();
    dialog.showModal();
    setSettingsOpen(false);
    showThread();
    observe("reopen");
    if (form) void recoverJobs();
    toNewest(true);
    clock = setInterval(() => {
      if (current?.state === "ready" && !busy) observe("status", true);
    }, 15_000);
  });
  dialog.addEventListener("close", () => {
    readiness?.abort();
    watching?.abort();
    clearInterval(clock);
    selected = undefined;
  });
  if (!form || !status || !messages || !thread || !input || !send) return;

  function reportJobs(message: string) {
    if (!streamStatus) return;
    if (setStatus(streamStatus, message)) setSettingsOpen(true);
    streamStatus.hidden = !message;
  }

  function watchJobs(id: string) {
    watching?.abort();
    watching = new AbortController();
    void followAskAIJobs(post, watching.signal, showJobs, reportJobs, id);
  }

  async function recoverJobs() {
    const pending = new Set(exchanges.filter(row => row.status === "pending").map(row => row.id));
    if (!pending.size) return;
    watching?.abort();
    watching = new AbortController();
    const { signal } = watching;
    try {
      // The existing jobs read is scoped to the caller. Use it only to resolve
      // saved IDs, so old runner history cannot come back after clearing.
      const response = await post({ action: "jobs" }, signal);
      const snapshot = response.ok ? await response.json() as Reply : undefined;
      if (signal.aborted) return;
      // This Web Face answers the jobs read with 200, or 401 and 403 with a message. A 404 comes only from a Web Face
      // that has no Ask AI route, where no saved job can still exist: it reads as an empty list.
      if (response.status !== 404 && (snapshot?.state !== "jobs" || !Array.isArray(snapshot.jobs))) {
        reportJobs(snapshot?.message ?? "Ask AI job updates are unavailable. Reopen Ask AI to check again.");
        return;
      }
      const found = (snapshot?.jobs ?? []).filter(job => job.owner === principal && pending.has(job.id));
      const ids = new Set(found.map(job => job.id));
      exchanges = history.change(rows => rows.map(row =>
        row.status === "pending" && pending.has(row.id) && !ids.has(row.id) ? { ...row, status: "lost" } : row));
      showJobs(found);
      const active = exchanges.findLast(row => row.status === "pending" && ids.has(row.id));
      if (active) watchJobs(active.id);
    } catch {
      if (!signal.aborted) reportJobs("Ask AI job updates are unavailable. Reopen Ask AI to check again.");
    }
  }

  function jobPending() {
    return exchanges.some(row => row.status === "pending");
  }

  function updateButtons() {
    const disabled = signingOut || busy || jobPending();
    const asks = !signingOut && askAITakesQuestions(current?.state);
    if (send) send.disabled = disabled || !asks;
    if (input && input.disabled === asks) {
      input.disabled = !asks;
      // The box takes the focus when it opens for questions, unless the person is elsewhere in the panel's fields.
      if (asks && dialog?.open && !dialog.querySelector("textarea:focus, input:focus, select:focus")) input.focus();
    }
    for (const control of controlButtons) control.disabled = disabled || !!current?.attached;
    if (runtimeChoice) runtimeChoice.disabled = disabled || !!current?.attached;
  }

  function setBusy(value: boolean) {
    busy = value;
    updateButtons();
  }

  function message(who: string, text: string, at?: number) {
    const item = document.createElement("div");
    if (!who) {
      item.className = "ask-ai-divider";
      item.textContent = text;
      return item;
    }
    item.className = who === "You" ? "ask-ai-msg me" : "ask-ai-msg agent";
    const head = document.createElement("div");
    head.className = "ask-ai-msg-head";
    head.textContent = [who === "You" ? "you" : who, at ? askAIClock(at) : ""].filter(Boolean).join(" · ");
    const body = document.createElement("div");
    body.className = "ask-ai-msg-body";
    if (who === "You") body.textContent = text;
    else body.append(...askAIMarkdownNodes(text));
    item.append(head, body);
    return item;
  }

  function showThread() {
    thread?.replaceChildren(...askAIThread(exchanges.map(row => {
      const job = jobs.find(job => job.id === row.id);
      return {
        question: row.question, started: row.time, session: job?.session,
        state: row.status === "pending" ? "accepted" : row.status,
        message: row.status === "lost" ? "This reply was lost." : row.answer,
      };
    })).map(line => message(line.who, line.text, line.at)));
    toNewest();
    updateButtons();
  }

  function showJobs(updates: AskAIJob[]) {
    const hadPending = jobPending();
    exchanges = history.change(rows => {
      const known = new Set(rows.map(row => row.id));
      jobs = mergeAskAIJobs(jobs, updates.filter(job => job.owner === principal && known.has(job.id)));
      return rows.map(row => {
        const job = jobs.find(job => job.id === row.id);
        if (!job || (job.state !== "answer" && job.state !== "failed" && job.state !== "interrupted")) return row;
        return { ...row, status: job.state, answer: job.message ?? "" };
      });
    });
    showThread();
    if (hadPending && !jobPending()) {
      watching?.abort();
      if (dialog?.open) observe("status", true);
    }
  }

  function clearHistory() {
    watching?.abort();
    jobs = [];
    exchanges = history.change(() => []);
    reportJobs("");
    showThread();
  }
  discardHistory = () => {
    signingOut = true;
    readiness?.abort();
    clearInterval(clock);
    clearHistory();
  };
  dialog.querySelector("[data-ask-ai-clear-history]")?.addEventListener("click", clearHistory);
  window.addEventListener("storage", event => {
    if (event.key !== history.key && event.key !== null) return;
    exchanges = history.read();
    jobs = jobs.filter(job => exchanges.some(row => row.id === job.id));
    if (!jobPending()) watching?.abort();
    if (dialog.open) showThread();
  });

  for (const control of controlButtons) {
    control.addEventListener("click", async () => {
      const action = control.dataset.askAiControl!;
      if (signingOut || busy || jobPending() || !askAIControls(current?.state, hasStarted || current?.start_again === true).includes(action)) return;
      const fields = askAIControlFields(action, runtimeChoice?.value ?? "", enabledRuntimes);
      if (!fields) {
        status.textContent = "Choose an enabled runtime in the Ask AI panel.";
        return;
      }
      readiness?.abort();
      setBusy(true);
      const starting = action === "open" || action === "reset";
      status.textContent = starting ? "Starting Ask AI…" : "Requesting compaction…";
      try {
        const reply = await request(fields);
        if (signingOut) return;
        if (reply.state === "failed") {
          if (reply.enabled_runtimes) showRuntimes(reply.enabled_runtimes);
          setSettingsOpen(true);
          showStatus(reply.message ?? "The session could not apply the request.");
          return;
        }
        const stillRunning = action === "open" && !!fields.runtime && reply.state === "ready";
        if (starting && (reply.state === "starting" || reply.state === "ready")) {
          hasStarted = true;
          if (runtimeChoice && !stillRunning) runtimeChoice.value = "";
        }
        showReady(reply);
        showStatus(stillRunning ? "Select Restart to apply your runtime choice."
          : reply.message ?? (reply.state === "ready" ? "" : "Waiting for Ask AI to start…"));
        if (starting && reply.state === "starting") {
          setBusy(false);
          if (dialog.open) observe("status");
        }
      } catch {
        showStatus(runnerContact(runnerUnreachable));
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
    if (!prompt || busy || jobPending() || signingOut || current?.state !== "ready") return;
    setBusy(true);
    readiness?.abort();
    status.textContent = "Sending your question…";
    const id = newAskAIJobID();
    exchanges = history.change(rows => [...rows, { id, question: prompt, answer: "", status: "pending", time: Date.now() }]);
    following = true;
    showThread();
    watchJobs(id);
    const page = location.pathname;
    const name = new URLSearchParams(location.search).get("name") ?? "";
    const snippet = includeSelection?.checked ? selected : undefined;
    try {
      const reply = await request({
        action: "prompt", job_id: id, prompt, page, name,
        selection: snippet?.text ?? "", anchor: snippet?.anchor ?? "",
      });
      if (signingOut) return;
      if (reply.job) {
        // Their own question always comes into view.
        following = true;
        showJobs([reply.job]);
        if (input.value.trim() === prompt) input.value = "";
        status.textContent = "";
      } else if (reply.state === "unconfirmed") {
        // The Web Face handed the question over and got no reply back: the runner may have taken it. It stays
        // pending, so the watch above or the next open's recovery finds what came of it.
        status.textContent = reply.message ?? "The runner did not confirm the question. Reopen Ask AI to see its result.";
      } else {
        // A reply without a job: the question was not taken. It is no longer pending, so the next one can be sent.
        const refusal = reply.message ?? "The question was not accepted.";
        exchanges = history.change(rows => rows.map(row =>
          row.id === id && row.status === "pending" ? { ...row, status: "failed", answer: refusal } : row));
        showThread();
        showStatus(refusal);
        if (reply.state === "disabled") showReady(reply);
      }
    } catch {
      status.textContent = "The runner did not confirm the question. Reopen Ask AI to see its result.";
    } finally {
      setBusy(false);
      if (dialog.open && current?.state === "ready") observe("status", true);
    }
  });
}
