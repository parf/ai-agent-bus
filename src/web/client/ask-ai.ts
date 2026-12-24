import { askAIMarkdownNodes } from "./ask-ai-markdown.ts";
import type { AskAIJob, AskAIReply as Reply } from "../ask-ai.ts";
import { askAIRuntimes, isAskAIRuntime, type AskAIRuntime } from "../ask-ai-runtime.ts";
import { ASK_AI_NO_ANSWER_MS, askAIAtNewest, askAIClock, askAIControlFields, askAIControls, askAIRestartWarning, askAISendsOn, askAITakesQuestions, askAIThread } from "./ask-ai-controls.ts";
import { openAskAIHistory, purgeAskAIHistory } from "./ask-ai-history.ts";
import { openAskAIPosts } from "./ask-ai-posts.ts";
import { followAskAIJob, mergeAskAIJobs, newAskAIJobID } from "./ask-ai-jobs.ts";
import { ASK_AI_CHECK_MS, ASK_AI_UNREACHABLE, checkAskAIReadiness } from "./ask-ai-readiness.ts";
import { AskAIWatch } from "./ask-ai-watch.ts";
import { runnerSetupURL } from "../ask-ai-availability.ts";

function post(fields: Record<string, string>, signal?: AbortSignal): Promise<Response> {
  return fetch("/ask-ai", { method: "POST", body: new URLSearchParams(fields), signal });
}

async function request(fields: Record<string, string>, signal?: AbortSignal): Promise<Reply> {
  return (await post(fields, signal)).json();
}

// What is only read has a time limit, its whole reply included.
function readLimit(signal?: AbortSignal): AbortSignal {
  const limit = AbortSignal.timeout(ASK_AI_CHECK_MS);
  return signal ? AbortSignal.any([signal, limit]) : limit;
}

// The request that carries a question ends by itself only after the Web Face has given up on it (idleTimeout, 150 s),
// so that a question the runner took is on its list by then. Without an end its subscription would go on for hours.
const SEND_LIMIT_MS = 180_000;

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

const QUESTION_IN_DOUBT = `${ASK_AI_UNREACHABLE} This page will check what came of your question.`;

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
  const posts = openAskAIPosts(principal);
  let latestPost = 0;
  let readingPosts = false;
  let observing = 0;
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
  const stop = dialog.querySelector<HTMLButtonElement>("[data-ask-ai-stop]");
  const confirmRestart = dialog.querySelector<HTMLElement>("[data-ask-ai-confirm]");
  const confirmText = dialog.querySelector<HTMLElement>("[data-ask-ai-confirm-text]");
  const selectionLabel = dialog.querySelector<HTMLElement>("[data-ask-ai-selection]");
  const includeSelection = selectionLabel?.querySelector<HTMLInputElement>("input");
  let selected: ReturnType<typeof pageSelection>;
  button.addEventListener("pointerdown", () => { selected = pageSelection(); });

  let readiness: AbortController | undefined;
  let watching: AbortController | undefined;
  let jobs: AskAIJob[] = [];
  let current: Reply | undefined;
  let clock: ReturnType<typeof setTimeout> | undefined;
  let busy = false;
  let signingOut = false;
  // A restart ended the old session and the new one is not up yet: a start that fails says both.
  let restarting = false;
  let noAnswer: ReturnType<typeof setTimeout> | undefined;
  let hasStarted = false;
  let enabledRuntimes: AskAIRuntime[] = [];
  // What the panel knows, and so what it shows and asks next; here it is only drawn and sent.
  const watch = new AskAIWatch();
  let lookup: ReturnType<typeof setTimeout> | undefined;
  // A reopening renews a live session: with the first answer, whichever check brings it.
  let renewing = false;
  // The status line's words about a question that may not have arrived, until it is found or lost.
  let doubted = "";

  function setSettingsOpen(open: boolean) {
    if (!settings || !gear) return;
    settings.hidden = !open;
    gear.setAttribute("aria-expanded", String(open));
    toNewest();
  }
  gear?.addEventListener("click", () => setSettingsOpen(settings?.hidden === true));

  function showStatus(message: string, alert = true) {
    const label = current?.state === "ready" ? "Restart" : "Start";
    const text = message.replace(/\b([Ss]elect) (?:Start or Start again|Start again)\b/g, `$1 ${label}`)
      .replace(/\bStart again (ends|retires) it\b/g, `${label} $1 it`);
    if (status && setStatus(status, text) && alert) setSettingsOpen(true);
  }

  function setHealth(reply: Reply) {
    current = reply;
    if (reply.latest_post) void readPosts(reply.latest_post);
    // From here on every post is new to this browser, also one whose session has ended by the next opening.
    else if (reply.state === "ready" && !posts.read()) posts.take([]);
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

  function showReady(reply: Reply, alert = true) {
    const needsSetup = reply.state === "failed" || reply.state === "disabled" || reply.login === "Sign-in required";
    // Let the user close settings while the same sign-in status is polled.
    if (alert && needsSetup && (reply.state !== current?.state || reply.login !== current?.login || reply.message !== current?.message)) setSettingsOpen(true);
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

  // The old conversation is gone and no session replaced it: say both, and offer Start again.
  function restartFailed(reply: Reply) {
    restarting = false;
    hasStarted = true;
    showReady({ ...reply, state: "failed", start_again: true });
    showStatus(`The old session has ended, but a new one did not start. ${reply.message ?? "Select Start again."}`);
    setSettingsOpen(true);
  }

  // A visible panel shows a new post within the shorter wait. The wait starts when a check has ended.
  function poll(soon?: number) {
    clearTimeout(clock);
    if (!dialog?.open || signingOut) return;
    const { wait, say } = soon === undefined ? watch.next(Date.now(), document.hidden) : { wait: soon };
    if (say !== undefined && status) setStatus(status, say);
    if (wait === undefined) return;
    clock = setTimeout(() => {
      // One request at a time: a slow runner's answer is waited for, not cut off by the next question.
      if (busy || observing) poll();
      else observe("status");
    }, wait);
  }

  document.addEventListener("visibilitychange", () => {
    if (!dialog.open) return;
    // Somebody who comes back to a panel that is offline does not wait out the long pause.
    const soon = document.hidden || busy || observing ? undefined : watch.back(Date.now());
    lookUp();
    if (soon === 0) observe("status");
    else poll(soon);
  });
  // Only the person's own action counts as somebody being there: no timer, answer or tab change does.
  for (const kind of ["click", "keydown", "input"]) dialog.addEventListener(kind, () => {
    if (!dialog.open) return;
    if (watch.acted(Date.now())) observe("status");
    lookUp();
  });

  // After an outage: a question that was sent meanwhile either runs or never arrived.
  function lookUp() {
    clearTimeout(lookup);
    if (!dialog?.open || signingOut) return;
    const wait = watch.lookUpIn(exchanges.filter(row => row.status === "pending"), Date.now());
    if (wait !== undefined) lookup = setTimeout(() => void recoverJobs(), wait);
  }
  function doubt(message: string) {
    if (status) status.textContent = doubted = message;
  }
  function endDoubt() {
    if (status && doubted && status.textContent === doubted) status.textContent = "";
    doubted = "";
  }
  // A click got no answer. What it did shows with the next status.
  function noAnswerCame() {
    watch.unanswered(jobPending());
    showStatus(ASK_AI_UNREACHABLE);
  }

  // The status names the newest post; the history reply holds it. Trouble here leaves the posts for the next status.
  async function readPosts(latest: number) {
    latestPost = Math.max(latestPost, latest);
    if (signingOut || readingPosts || (posts.read()?.seen ?? 0) >= latest) return;
    readingPosts = true;
    try {
      const reply = await request({ action: "jobs" }, readLimit());
      if (signingOut || !reply.posts) return;
      posts.take(reply.posts, reply.session);
      showThread();
    } catch { /* The next status names it again. */ } finally { readingPosts = false; }
  }

  function observe(action: "reopen" | "status") {
    if (!form || !status || busy || signingOut) return;
    readiness?.abort();
    readiness = new AbortController();
    if (action === "reopen") {
      renewing = true;
      showReady({ state: "starting" });
      status.textContent = "Checking your Ask AI session…";
    }
    watch.asks(Date.now());
    observing++;
    void checkAskAIReadiness(renewing, reply => {
      renewing = false;
      const { say, alert } = watch.heard(reply, jobPending());
      if (reply.state === "starting" || reply.state === "ready") hasStarted = true;
      if (reply.state === "ready") restarting = false;
      if (restarting && (reply.state === "failed" || reply.state === "disabled")) restartFailed(reply);
      else {
        showReady(reply, alert);
        if (say !== undefined) showStatus(say, alert);
      }
      lookUp();
    }, readiness.signal, request).finally(() => {
      observing--;
      poll();
    });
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
    watch.opened(Date.now());
    setSettingsOpen(false);
    showThread();
    observe("reopen");
    if (form) void recoverJobs();
    toNewest(true);
  });
  dialog.addEventListener("close", () => {
    readiness?.abort();
    watching?.abort();
    clearTimeout(clock);
    clearTimeout(lookup);
    clearTimeout(noAnswer);
    if (confirmRestart) confirmRestart.hidden = true;
    selected = undefined;
  });
  if (!form || !status || !messages || !thread || !input || !send) return;

  function reportJobs(message: string) {
    if (!streamStatus) return;
    // The status line, not this one, opens the settings.
    setStatus(streamStatus, message);
    streamStatus.hidden = !message;
  }

  function watchJobs(id: string) {
    watching?.abort();
    const { signal } = watching = new AbortController();
    watch.follows(Date.now());
    void followAskAIJob(post, id, signal, job => {
      reportJobs("");
      watch.updated(!!job, Date.now());
      if (job) showJobs([job]);
      lookUp();
    }).then(({ failed, message }) => {
      if (signal.aborted) return;
      if (failed) reportJobs(message ?? "Reconnecting to Ask AI job updates…");
      watch.unfollowed(failed, Date.now());
      lookUp();
    });
  }

  async function recoverJobs() {
    if (!jobPending()) return;
    const asked = Date.now();
    watch.looking();
    const result = await readJobs(asked).catch(() => "failed" as const);
    watch.looked(result, Date.now());
    if (result === "failed") reportJobs(jobsProblem);
    if (result === "done") {
      reportJobs("");
      endDoubt();
      const active = exchanges.findLast(row => row.status === "pending");
      if (active) watchJobs(active.id);
    }
    lookUp();
  }

  let jobsProblem = "";
  // The existing jobs read is scoped to the caller. Use it only to resolve
  // saved IDs, so old runner history cannot come back after clearing.
  async function readJobs(asked: number): Promise<"done" | "early" | "failed" | "cut off"> {
    const pending = new Set(exchanges.filter(row => row.status === "pending").map(row => row.id));
    jobsProblem = "Ask AI job updates are unavailable. Reopen Ask AI to check again.";
    watching?.abort();
    watching = new AbortController();
    const { signal } = watching;
    let response: Response, snapshot: Reply | undefined;
    try {
      response = await post({ action: "jobs" }, readLimit(signal));
      snapshot = response.ok ? await response.json() as Reply : undefined;
    } catch { return signal.aborted ? "cut off" : "failed"; }
    if (signal.aborted) return "cut off";
    // This Web Face answers the jobs read with 200, or 401 and 403 with a message. A 404 comes only from a Web Face
    // that has no Ask AI route, where no saved job can still exist: it reads as an empty list.
    if (response.status !== 404 && (snapshot?.state !== "jobs" || !Array.isArray(snapshot.jobs))) {
      jobsProblem = snapshot?.message ?? jobsProblem;
      return "failed";
    }
    const found = (snapshot?.jobs ?? []).filter(job => job.owner === principal && pending.has(job.id));
    const ids = new Set(found.map(job => job.id));
    const early = exchanges.some(row => row.status === "pending" && !ids.has(row.id) && watch.arriving(row, asked));
    exchanges = history.change(rows => rows.map(row =>
      row.status === "pending" && pending.has(row.id) && !ids.has(row.id) && !watch.arriving(row, asked) ? { ...row, status: "lost" } : row));
    showJobs(found);
    return early ? "early" : "done";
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
    // Restart stays available while a question runs: it warns first.
    for (const control of controlButtons) {
      control.disabled = !!current?.attached || (control.dataset.askAiControl === "reset" ? signingOut || busy : disabled);
    }
    if (stop) {
      stop.hidden = !jobPending();
      stop.disabled = signingOut || busy;
    }
    if (runtimeChoice) runtimeChoice.disabled = disabled || !!current?.attached;
  }

  function setBusy(value: boolean) {
    busy = value;
    updateButtons();
    if (busy) return;
    poll();
    lookUp();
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
    }), Date.now(), posts.read()?.rows).map(line => message(line.who, line.text, line.at)));
    clearTimeout(noAnswer);
    const waiting = exchanges.findLast(row => row.status === "pending");
    const left = waiting ? waiting.time + ASK_AI_NO_ANSWER_MS - Date.now() : 0;
    if (left > 0 && dialog?.open) noAnswer = setTimeout(showThread, left);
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
    if (exchanges.every(row => row.status !== "pending" || updates.some(job => job.id === row.id))) watch.known();
    showThread();
    if (hadPending && !jobPending()) {
      watching?.abort();
      endDoubt();
      if (dialog?.open) observe("status");
    }
  }

  function clearHistory() {
    watching?.abort();
    jobs = [];
    exchanges = history.change(() => []);
    posts.clear(latestPost);
    reportJobs("");
    showThread();
  }
  discardHistory = () => {
    signingOut = true;
    readiness?.abort();
    clearTimeout(clock);
    clearTimeout(lookup);
    clearHistory();
  };
  dialog.querySelector("[data-ask-ai-clear-history]")?.addEventListener("click", clearHistory);
  window.addEventListener("storage", event => {
    if (event.key !== history.key && event.key !== posts.key && event.key !== null) return;
    exchanges = history.read();
    jobs = jobs.filter(job => exchanges.some(row => row.id === job.id));
    if (!jobPending()) watching?.abort();
    if (dialog.open) showThread();
  });

  for (const control of controlButtons) {
    control.addEventListener("click", async () => {
      const action = control.dataset.askAiControl!;
      if (signingOut || busy || (jobPending() && action !== "reset") || !askAIControls(current?.state, hasStarted || current?.start_again === true).includes(action)) return;
      const fields = askAIControlFields(action, runtimeChoice?.value ?? "", enabledRuntimes);
      if (!fields) {
        status.textContent = "Choose an enabled runtime in the Ask AI panel.";
        return;
      }
      if (action === "reset" && current?.state === "ready") {
        await askRestart(fields);
        return;
      }
      readiness?.abort();
      setBusy(true);
      // A reset ends a live session, and another tab may have started one since this panel last asked.
      if (action === "reset") {
        status.textContent = "Checking your Ask AI session…";
        const now = await request({ action: "status" }, readLimit()).catch(() => undefined);
        if (signingOut) return;
        if (!now) noAnswerCame();
        else if (now.state === "ready" || now.state === "starting") {
          const { say, alert } = watch.heard(now, jobPending());
          hasStarted = true;
          showReady(now, alert);
          if (say !== undefined) showStatus(say, alert);
        }
        if (!now || now.state === "ready" || now.state === "starting") {
          setBusy(false);
          if (now?.state === "ready") await askRestart(fields);
          else if (now && dialog.open) observe("status");
          return;
        }
      }
      const starting = action === "open" || action === "reset";
      status.textContent = starting ? "Starting Ask AI…" : "Requesting compaction…";
      try {
        const reply = await request(fields);
        if (signingOut) return;
        // A refusal under a live session says nothing about the session.
        if (reply.state !== "failed" || reply.away || current?.state !== "ready") watch.heard(reply, jobPending());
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
        noAnswerCame();
      } finally {
        setBusy(false);
      }
    });
  }

  // A question of this conversation the runner still works on, also one this browser did not ask.
  async function working(): Promise<boolean> {
    if (jobPending()) return true;
    try {
      const reply = await request({ action: "jobs" }, readLimit());
      return !!reply.jobs?.some(job => job.owner === principal && job.state === "accepted");
    } catch { return false; }
  }

  let restart: { fields: Record<string, string>; working: boolean } | undefined;
  async function askRestart(fields: Record<string, string>) {
    if (!confirmRestart || !confirmText) return;
    const active = await working();
    if (signingOut) return;
    restart = { fields, working: active };
    confirmText.textContent = askAIRestartWarning(active);
    confirmRestart.hidden = false;
  }
  dialog.querySelector("[data-ask-ai-confirm-no]")?.addEventListener("click", () => {
    restart = undefined;
    if (confirmRestart) confirmRestart.hidden = true;
  });
  dialog.querySelector("[data-ask-ai-confirm-yes]")?.addEventListener("click", async () => {
    const chosen = restart;
    restart = undefined;
    if (confirmRestart) confirmRestart.hidden = true;
    if (!chosen || busy || signingOut) return;
    readiness?.abort();
    setBusy(true);
    status.textContent = "Restarting Ask AI…";
    try {
      // The runner refuses to restart over a question it still works on, so the confirmed restart stops the session
      // first. Reset, unlike open, also retires a session that did not stop cleanly.
      if (chosen.working || jobPending()) await request({ action: "stop" });
      const reply = await request(chosen.fields);
      if (signingOut) return;
      if (reply.state !== "starting" && reply.state !== "ready") {
        // The reply does not say whether the old session lives; its status does.
        const now = await request({ action: "status" });
        watch.heard(now, jobPending());
        if (now.state === "ready" || now.state === "starting") {
          showReady(now);
          showStatus(reply.message ?? "The session could not apply the request.");
          setSettingsOpen(true);
        } else restartFailed({ ...now, message: reply.message ?? now.message });
        return;
      }
      watch.heard(reply, jobPending());
      restarting = true;
      hasStarted = true;
      if (runtimeChoice) runtimeChoice.value = "";
      showReady(reply);
      showStatus(reply.message ?? "Waiting for Ask AI to start…");
      setBusy(false);
      if (dialog.open) observe("status");
    } catch {
      noAnswerCame();
    } finally {
      setBusy(false);
    }
  });

  stop?.addEventListener("click", async () => {
    const id = exchanges.findLast(row => row.status === "pending")?.id;
    if (!id || busy || signingOut) return;
    setBusy(true);
    status.textContent = "Asking the AI to stop…";
    try {
      const reply = await request({ action: "stop", job_id: id });
      if (signingOut) return;
      // Only the runner's own ended job says that the question ended; anything else leaves it in the thread.
      if (reply.job) {
        showJobs([reply.job]);
        status.textContent = "";
      } else showStatus(reply.message ?? "The question could not be stopped.");
    } catch {
      noAnswerCame();
    } finally {
      setBusy(false);
    }
  });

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
    watch.sending(id);
    let unsure = false;
    const page = location.pathname;
    const name = new URLSearchParams(location.search).get("name") ?? "";
    const snippet = includeSelection?.checked ? selected : undefined;
    try {
      const reply = await request({
        action: "prompt", job_id: id, prompt, page, name,
        selection: snippet?.text ?? "", anchor: snippet?.anchor ?? "",
      }, AbortSignal.timeout(SEND_LIMIT_MS));
      if (signingOut) return;
      if (reply.job) {
        // Their own question always comes into view.
        following = true;
        showJobs([reply.job]);
        if (input.value.trim() === prompt) input.value = "";
        status.textContent = "";
      } else if (reply.state === "unconfirmed") {
        // The Web Face handed the question over and got no reply back: the runner may have taken it. It stays
        // pending, and is looked up.
        unsure = true;
        doubt(reply.message ?? "The runner did not confirm the question. Reopen Ask AI to see its result.");
      } else {
        // A reply without a job: the question was not taken. It is no longer pending, so the next one can be sent.
        const refusal = reply.message ?? "The question was not accepted.";
        exchanges = history.change(rows => rows.map(row =>
          row.id === id && row.status === "pending" ? { ...row, status: "failed", answer: refusal } : row));
        watching?.abort();
        showThread();
        showStatus(refusal);
        if (reply.state === "disabled") {
          watch.heard(reply, false);
          showReady(reply);
        }
      }
    } catch {
      unsure = true;
      doubt(QUESTION_IN_DOUBT);
    } finally {
      watch.sent(id, Date.now(), unsure);
      setBusy(false);
      if (dialog.open && current?.state === "ready") observe("status");
    }
  });
}
