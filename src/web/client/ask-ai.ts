type Reply = { state: string; message?: string };

async function request(fields: Record<string, string>, signal?: AbortSignal): Promise<Reply> {
  const response = await fetch("/ask-ai", { method: "POST", body: new URLSearchParams(fields), signal });
  return response.json();
}

async function question(fields: Record<string, string>, accepted: () => void): Promise<Reply> {
  const response = await fetch("/ask-ai", { method: "POST", body: new URLSearchParams(fields) });
  if (!response.headers.get("content-type")?.startsWith("application/x-ndjson")) return response.json();
  const reader = response.body!.pipeThrough(new TextDecoderStream()).getReader();
  let buffer = "";
  let outcome: Reply | undefined;
  try {
    for (;;) {
      const chunk = await reader.read();
      if (chunk.done) break;
      buffer += chunk.value;
      let newline: number;
      while ((newline = buffer.indexOf("\n")) !== -1) {
        const packet = JSON.parse(buffer.slice(0, newline)) as Reply;
        buffer = buffer.slice(newline + 1);
        if (packet.state === "accepted") accepted();
        else outcome = packet;
      }
    }
  } finally {
    reader.releaseLock();
  }
  if (!outcome) throw new Error("the delivery outcome was lost");
  return outcome;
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
  dialog.querySelector("[data-ask-ai-signin]")?.addEventListener("click", () => dialog.close());
  const form = dialog.querySelector<HTMLFormElement>("[data-ask-ai-form]");
  const status = dialog.querySelector<HTMLElement>("[data-ask-ai-status]");
  const messages = dialog.querySelector<HTMLElement>("[data-ask-ai-messages]");
  const input = dialog.querySelector<HTMLTextAreaElement>("#ask-ai-prompt");
  const send = dialog.querySelector<HTMLButtonElement>("[data-ask-ai-send]");
  const selectionLabel = dialog.querySelector<HTMLElement>("[data-ask-ai-selection]");
  const includeSelection = selectionLabel?.querySelector<HTMLInputElement>("input");
  let selected: ReturnType<typeof pageSelection>;
  button.addEventListener("pointerdown", () => { selected = pageSelection(); });

  let readiness: AbortController | undefined;
  button.addEventListener("click", () => {
    selected = pageSelection() ?? selected;
    if (selectionLabel && includeSelection) {
      selectionLabel.hidden = !selected;
      includeSelection.checked = false;
    }
    dialog.showModal();
    if (form && status && !send?.disabled) {
      readiness?.abort();
      readiness = new AbortController();
      void checkReadiness(form, status, readiness.signal);
    }
  });
  dialog.addEventListener("close", () => {
    readiness?.abort();
    selected = undefined;
  });
  if (!form || !status || !messages || !input || !send) return;
  form.addEventListener("submit", async event => {
    event.preventDefault();
    const prompt = input.value.trim();
    if (!prompt || send.disabled) return;
    send.disabled = true;
    status.textContent = "Sending your question…";
    const page = location.pathname;
    const name = new URLSearchParams(location.search).get("name") ?? "";
    const snippet = includeSelection?.checked ? selected : undefined;
    try {
      const reply = await question({ action: "prompt", prompt, page, name, selection: snippet?.text ?? "", anchor: snippet?.anchor ?? "" },
        () => { status.textContent = "Accepted by the daemon. Waiting for Claude…"; });
      if (reply.state !== "answer" || !reply.message) {
        status.textContent = reply.message ?? "The Claude session did not confirm delivery.";
        if (reply.state === "disabled") form.hidden = true;
        return;
      }
      for (const [who, text] of [["You", prompt], ["Claude", reply.message]] as const) {
        const item = document.createElement("p");
        const label = document.createElement("strong");
        label.textContent = who;
        item.append(label, document.createTextNode("\n" + text));
        messages.append(item);
      }
      messages.scrollTop = messages.scrollHeight;
      if (input.value.trim() === prompt) input.value = "";
      status.textContent = "Claude is ready.";
    } catch {
      status.textContent = "The delivery result is unavailable. Your question may have reached the Claude session.";
    } finally {
      send.disabled = false;
    }
  });
}

async function checkReadiness(form: HTMLFormElement, status: HTMLElement, signal: AbortSignal) {
  form.hidden = true;
  status.textContent = "Checking your Claude session…";
  const deadline = Date.now() + 10_000;
  try {
    while (!signal.aborted) {
      const reply = await request({ action: "open" }, signal);
      if (signal.aborted) return;
      if (reply.state === "ready") {
        status.textContent = "Claude is ready.";
        form.hidden = false;
        return;
      }
      if (reply.state !== "starting") {
        status.textContent = reply.message ?? "The Claude session is unavailable.";
        return;
      }
      if (Date.now() >= deadline) break;
      status.textContent = "Waiting for Claude to start…";
      await new Promise(resolve => setTimeout(resolve, 750));
    }
  } catch {
    if (!signal.aborted) status.textContent = "The user-account runner could not be reached.";
    return;
  }
  if (!signal.aborted) status.textContent = "Claude did not become ready. Reopen Ask AI to check again.";
}
