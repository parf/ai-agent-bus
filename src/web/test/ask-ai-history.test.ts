import { expect, test } from "bun:test";
import type { AskAIReply } from "../ask-ai.ts";
import { initAskAI } from "../client/ask-ai.ts";
import { askAIPollWait } from "../client/ask-ai-controls.ts";

const ALICE = "askai-history:alice";
const BOB = "askai-history:bob";
const id = (n: number) => `72300000-0000-4000-8000-${String(n).padStart(12, "0")}`;
const entry = (n: number, status = "answer", answer = "Saved answer.") => (
  { id: id(n), question: `Question ${n}`, answer, status, time: n }
);

class Element extends EventTarget {
  tag = "";
  href = "";
  hidden = false;
  readonly controls: Element[] = [];
  readonly fields = new Map<string, Element>();
  readonly attributes = new Map<string, string>();
  dataset: Record<string, string> = {};
  children: (Element | string)[] = [];
  #text = "";
  get textContent() { return this.#text; }
  // As in a browser, a new text replaces the children.
  set textContent(text: string) { this.#text = text; this.children = []; }
  value = "";
  open = false;
  showModal() { this.open = true; }
  focus() {}
  querySelector(selector: string) { return this.fields.get(selector) ?? null; }
  querySelectorAll(selector: string) { return selector === "[data-ask-ai-control]" ? this.controls : []; }
  setAttribute(name: string, value: string) { this.attributes.set(name, value); }
  append(...children: (Element | string)[]) { this.children.push(...children); }
  replaceChildren(...children: (Element | string)[]) { this.textContent = ""; this.children = children; }
  click() { this.dispatchEvent(new Event("click")); }
  text(): string { return this.textContent + this.children.map(x => typeof x === "string" ? x : x.text()).join(""); }
}

async function panel(storage: Map<string, string>, run: (page: {
  open(): void; submit(question: string): void; clear(): void; signOut(): void; text(): string; calls: string[];
  status(): string; jobsLine(): string; statusLinks(): string[]; sendDisabled(): boolean; visibleControls(): string[];
  settingsOpen(): boolean; toggleSettings(): void; settingsExpanded(): string | undefined;
  health(): string; startLabel(): string | undefined; clickStart(): void;
  stopShown(): boolean; clickStop(): void; warning(): string | undefined; confirm(yes: boolean): void;
}) => void | Promise<void>, jobs: Response | Promise<Response> = Response.json({ state: "jobs", jobs: [] }),
  prompt?: () => Response | Promise<Response>, shape: "panel" | "signed out" | "no panel" = "panel",
  session: AskAIReply = { state: "ready" }, act?: (action: string, jobID: string | null) => object | undefined) {
  const doc = new Element(), dialog = new Element(), window = new EventTarget();
  dialog.dataset.askAiPrincipal = "alice";
  const button = new Element(), signout = new Element();
  // A signed-out page has no sign-out form and no panel; a signed-in page whose status read failed has only the form.
  if (shape === "panel") {
    doc.fields.set("[data-ask-ai-open]", button);
    doc.fields.set("#ask-ai", dialog);
  }
  if (shape !== "signed out") doc.fields.set('form[action="/signout"]', signout);
  for (const field of ["form", "status", "stream-status", "health", "messages", "thread", "send", "clear-history", "stop", "confirm", "confirm-text", "confirm-yes", "confirm-no"]) {
    dialog.fields.set(`[data-ask-ai-${field}]`, new Element());
  }
  dialog.fields.get("[data-ask-ai-confirm]")!.hidden = true;
  const gear = new Element(), settings = new Element();
  gear.setAttribute("aria-expanded", "false");
  settings.hidden = true;
  dialog.fields.set("[data-ask-ai-settings-toggle]", gear);
  dialog.fields.set("#ask-ai-settings", settings);
  for (const action of ["open", "reset", "compact"]) {
    const control = new Element();
    control.dataset.askAiControl = action;
    control.hidden = true;
    control.textContent = action === "open" ? "Start" : action === "reset" ? "Restart" : "Compact";
    dialog.controls.push(control);
  }
  const input = new Element();
  dialog.fields.set("#ask-ai-prompt", input);
  const calls: string[] = [];
  const globals = {
    document: Object.assign(doc, { createElement: (tag: string) => Object.assign(new Element(), { tag }), getElementById: () => null }),
    window: Object.assign(window, { getSelection: () => null }),
    navigator: { platform: "Linux" },
    location: { pathname: "/agents", search: "" },
    requestAnimationFrame: (callback: () => void) => callback(),
    localStorage: {
      get length() { return storage.size; },
      key: (i: number) => [...storage.keys()][i] ?? null,
      getItem: (key: string) => storage.get(key) ?? null,
      setItem: (key: string, raw: string) => storage.set(key, raw),
      removeItem: (key: string) => storage.delete(key),
    },
    fetch: async (_url: string, options: { body: URLSearchParams }) => {
      const action = options.body.get("action")!;
      calls.push(action);
      if (action === "renew") expect([...options.body.entries()]).toEqual([["action", "renew"]]);
      const acted = act?.(action, options.body.get("job_id"));
      if (acted) return Response.json(acted);
      if (action === "jobs") return (await jobs).clone();
      if (action === "watch-job") return new Response('{"state":"watching"}\n', {
        headers: { "content-type": "application/x-ndjson" },
      });
      if (action === "prompt" && prompt) return prompt();
      if (action === "prompt") return Response.json({ state: "job", job: {
        id: options.body.get("job_id"), question: options.body.get("prompt"), owner: "alice",
        state: "answer", message: "The whole <b>answer</b>.", session: "fixture", sequence: 2, started: Date.now(),
      } });
      return Response.json(session);
    },
  };
  const originals = Object.keys(globals).map(key => [key, Object.getOwnPropertyDescriptor(globalThis, key)] as const);
  for (const [key, value] of Object.entries(globals)) Object.defineProperty(globalThis, key, { configurable: true, value });
  try {
    initAskAI();
    const start = () => settings.hidden ? undefined : dialog.controls.find(control =>
      !control.hidden && control.dataset.askAiControl !== "compact");
    await run({
      open: () => button.click(),
      submit: question => {
        input.value = question;
        dialog.querySelector("[data-ask-ai-form]")!.dispatchEvent(new Event("submit", { cancelable: true }));
      },
      clear: () => dialog.querySelector("[data-ask-ai-clear-history]")!.click(),
      signOut: () => signout.dispatchEvent(new Event("submit")),
      text: () => dialog.querySelector("[data-ask-ai-thread]")!.text(),
      status: () => dialog.querySelector("[data-ask-ai-status]")!.text(),
      jobsLine: () => dialog.querySelector("[data-ask-ai-stream-status]")!.text(),
      statusLinks: () => dialog.querySelector("[data-ask-ai-status]")!.children.flatMap(child =>
        child instanceof Element && child.tag === "a" ? [child.href] : []),
      sendDisabled: () => (dialog.querySelector("[data-ask-ai-send]") as unknown as { disabled: boolean }).disabled,
      visibleControls: () => dialog.controls.filter(control => !control.hidden).map(control => control.dataset.askAiControl),
      settingsOpen: () => !settings.hidden,
      toggleSettings: () => gear.click(),
      settingsExpanded: () => gear.attributes.get("aria-expanded"),
      health: () => dialog.querySelector("[data-ask-ai-health]")!.text(),
      startLabel: () => start()?.textContent,
      clickStart: () => start()?.click(),
      stopShown: () => !dialog.querySelector("[data-ask-ai-stop]")!.hidden,
      clickStop: () => dialog.querySelector("[data-ask-ai-stop]")!.click(),
      warning: () => dialog.querySelector("[data-ask-ai-confirm]")!.hidden ? undefined : dialog.querySelector("[data-ask-ai-confirm-text]")!.text(),
      confirm: yes => dialog.querySelector(`[data-ask-ai-confirm-${yes ? "yes" : "no"}]`)!.click(),
      calls,
    });
  } finally {
    // Nothing the page still does reaches the next one.
    dialog.open = false;
    dialog.dispatchEvent(new Event("close"));
    for (const [key, original] of originals) {
      if (original) Object.defineProperty(globalThis, key, original);
      else Reflect.deleteProperty(globalThis, key);
    }
  }
}

test("the panel shows the runner's action and makes only the setup guide clickable", async () => {
  const guide = "https://github.com/parf/ai-agent-bus/blob/main/docs/runner/setup.md#a-persons-user-account-runner";
  const reason = "Ask AI is not enabled yet. Your user-account runner is unavailable.";
  const action = "Ask the node administrator to install or enable a user-account runner for your login.";
  const noJobs = () => Response.json({ state: "jobs", jobs: [] });
  for (const url of [guide, "https://outside.example/"]) {
    await panel(new Map(), async page => {
      page.open();
      await Bun.sleep(0);
      expect(page.settingsOpen()).toBe(true);
      expect(page.health()).toBe("No active session");
      expect(page.status()).toContain(reason);
      expect(page.status()).toContain(action);
      expect(page.statusLinks()).toEqual(url === guide ? [guide] : []);
    }, noJobs(), undefined, "panel", { state: "disabled", message: `${reason}\n${action}\n${url}` });
  }
});

test("Ask AI settings open automatically when no session exists, with Start", async () => {
  const session = { state: "failed", message: "The Ask AI session is stopped. Select Start or Start again in the Ask AI panel." };
  await panel(new Map(), async page => {
    page.open();
    expect(page.settingsOpen()).toBe(false);
    await Bun.sleep(0);
    expect(page.settingsOpen()).toBe(true);
    expect(page.settingsExpanded()).toBe("true");
    expect(page.startLabel()).toBe("Start");
    expect(page.status()).toBe("The Ask AI session is stopped. Select Start in the Ask AI panel.");
    expect(page.calls).toEqual(["status"]);
    page.clickStart();
    expect(page.calls).toEqual(["status", "open"]);
    await Bun.sleep(0);
  }, undefined, undefined, "panel", session);
});

test("Ask AI settings stay closed for a ready session and the gear exposes Restart and the runtime", async () => {
  await panel(new Map(), async page => {
    page.open();
    await Bun.sleep(0);
    expect(page.settingsOpen()).toBe(false);
    expect(page.startLabel()).toBeUndefined();
    page.toggleSettings();
    expect(page.settingsExpanded()).toBe("true");
    expect(page.health()).toBe("Claude Code, running · Signed in");
    expect(page.startLabel()).toBe("Restart");
    // A restart says first what it costs, and does nothing when the person keeps the conversation.
    page.clickStart();
    await Bun.sleep(0);
    expect(page.warning()).toBe("A restart ends this conversation: the AI will remember nothing of it.");
    page.confirm(false);
    expect(page.warning()).toBeUndefined();
    expect(page.calls).toEqual(["status", "renew", "jobs"]);
    page.clickStart();
    await Bun.sleep(0);
    page.confirm(true);
    await Bun.sleep(0);
    expect(page.calls.slice(0, 5)).toEqual(["status", "renew", "jobs", "jobs", "reset"]);
    page.toggleSettings();
    expect(page.settingsOpen()).toBe(false);
    expect(page.settingsExpanded()).toBe("false");
  }, undefined, undefined, "panel", { state: "ready", runtime: "Claude Code", login: "Signed in" });
});

test("Ask AI settings open while a start is waiting for sign-in", async () => {
  const message = "Sign in to Claude: run `agent-bus cli` in a terminal on your runner host and finish signing in there.";
  await panel(new Map(), async page => {
    page.open();
    await Bun.sleep(0);
    expect(page.settingsOpen()).toBe(true);
    expect(page.health()).toBe("Claude Code · Sign-in required");
    expect(page.status()).toBe(message);
    expect(page.calls).toEqual(["status"]);
  }, undefined, undefined, "panel", { state: "starting", runtime: "Claude Code", login: "Sign-in required", message });
});

test("Ask AI restores the person's saved plain-text exchange on reload", async () => {
  const storage = new Map([[ALICE, JSON.stringify([entry(1, "answer", "A <b>literal</b> answer.")])]]);
  await panel(storage, page => {
    page.open();
    expect(page.text()).toContain("Question 1");
    expect(page.text()).toContain("A <b>literal</b> answer.");
    expect(page.calls).not.toContain("prompt");
  });
});

test("a question and its whole answer are stored as text, and reopen renews the ready session without a jobs read", async () => {
  const storage = new Map<string, string>();
  await panel(storage, async page => {
    page.open();
    await Bun.sleep(0);
    page.submit("What can I do?");
    expect(JSON.parse(storage.get(ALICE)!)[0].status).toBe("pending");
    await Bun.sleep(0);
    expect(JSON.parse(storage.get(ALICE)!)).toEqual([{
      id: expect.any(String), question: "What can I do?", answer: "The whole <b>answer</b>.", status: "answer", time: expect.any(Number),
    }]);
  });
  await panel(storage, async page => {
    page.open();
    expect(page.text()).toContain("The whole <b>answer</b>.");
    await Bun.sleep(0);
    expect(page.calls).toEqual(["status", "renew"]);
  });
});

test("Ask AI settings open after a failed start and keep the terminal command", async () => {
  const attach = "tmux -S '/fixture/tmux.sock' attach -t '=#claude/ask-ai-alice@fixture:'";
  const message = `Your Claude Code session did not connect to Ask AI within 30s. See it with: ${attach}`;
  const session = { state: "failed", start_again: true, message: `${message} — then select Start again.` };
  await panel(new Map(), async page => {
    page.open();
    await Bun.sleep(0);
    expect(page.calls).toEqual(["status"]);
    expect(page.settingsOpen()).toBe(true);
    expect(page.status()).toBe(`${message} — then select Start.`);
    expect(page.startLabel()).toBe("Start");
    expect(page.visibleControls()).toEqual(["reset"]);
  }, undefined, undefined, "panel", session);
});

test("Ask AI panel load purges another principal's history and keeps unrelated storage", async () => {
  const storage = new Map([[ALICE, "[]"], [BOB, "[]"], ["theme", "dark"]]);
  await panel(storage, () => {
    expect(storage.has(BOB)).toBe(false);
    expect(storage.get("theme")).toBe("dark");
  });
});

test("Clear history wipes the panel without importing the runner journal", async () => {
  const storage = new Map([[ALICE, JSON.stringify([entry(1, "pending", "")])]]);
  const old = { id: id(1), owner: "alice", session: "old", started: 1, sequence: 2,
    question: "Question 1", state: "answer", message: "Saved answer." };
  const reply = Promise.withResolvers<Response>();
  await panel(storage, async page => {
    page.open();
    expect(page.text()).toContain("Question 1");
    expect(page.calls).toContain("jobs");
    page.clear();
    reply.resolve(Response.json({ state: "jobs", jobs: [old] }));
    await Bun.sleep(0);
    expect(page.text()).toBe("");
    expect(storage.has(ALICE)).toBe(false);
  }, reply.promise);
});

test("Web Face sign-out deletes every history key", async () => {
  const storage = new Map([[ALICE, JSON.stringify([entry(1)])], ["theme", "dark"]]);
  await panel(storage, page => {
    storage.set(BOB, "[]");
    page.signOut();
    expect([...storage]).toEqual([["theme", "dark"]]);
  });
});

test("a page that loads signed out deletes every history key, as a sign-out does", async () => {
  const saved = () => new Map([[ALICE, JSON.stringify([entry(1)])], [BOB, JSON.stringify([entry(2)])], ["theme", "dark"]]);
  const expired = saved();
  await panel(expired, () => {}, undefined, undefined, "signed out");
  expect([...expired.keys()]).toEqual(["theme"]);
  // Signed in, but the page could not show the panel (the status read failed): nothing is cleared.
  const hiccup = saved();
  await panel(hiccup, () => {}, undefined, undefined, "no panel");
  expect([...hiccup.keys()]).toEqual([ALICE, BOB, "theme"]);
});

test("Ask AI drops the oldest entries above either count or UTF-8 storage cap", async () => {
  for (const answer of ["small", "é".repeat(9000)]) {
    const storage = new Map([[ALICE, JSON.stringify(Array.from({ length: 25 }, (_, i) => entry(i + 1, "answer", answer)))]]);
    await panel(storage, () => {
      const raw = storage.get(ALICE)!;
      const rows = JSON.parse(raw) as ReturnType<typeof entry>[];
      expect(rows.length).toBeLessThanOrEqual(20);
      expect(new TextEncoder().encode(raw).length).toBeLessThanOrEqual(200_000);
      expect(rows.at(-1)?.id).toBe(id(25));
      expect(rows[0]?.id).not.toBe(id(1));
    });
  }
});

// The runner answered without a job: it did not take the question. Nothing is pending, so the next one can be sent.
for (const state of ["failed", "disabled"]) test(`a question refused as ${state} is saved as failed with the refusal, and no longer blocks Send`, async () => {
  const storage = new Map<string, string>();
  const refusal = "The Ask AI session is busy.";
  await panel(storage, async page => {
    page.open();
    await Bun.sleep(0);
    expect(page.sendDisabled()).toBe(false);
    page.submit("What can I do?");
    expect(JSON.parse(storage.get(ALICE)!)[0].status).toBe("pending");
    await Bun.sleep(5);
    expect(JSON.parse(storage.get(ALICE)!)).toEqual([{
      id: expect.any(String), question: "What can I do?", answer: refusal, status: "failed", time: expect.any(Number),
    }]);
    expect(page.text()).toContain(refusal);
    expect(page.text()).not.toContain("Working…");
    // A disabled Ask AI takes no questions at all; a refusal alone leaves Send usable.
    expect(page.sendDisabled()).toBe(state === "disabled");
  }, undefined, () => Response.json({ state, message: refusal }));
  await panel(storage, async page => {
    page.open();
    await Bun.sleep(0);
    expect(page.text()).toContain(refusal);
    expect(page.calls, "nothing is pending, so nothing is recovered").not.toContain("jobs");
  });
});

// The Web Face handed the question to the runner and got no reply back: the runner may have taken it. It stays
// pending, and the next open asks the runner what came of it.
test("a question whose delivery the Web Face could not confirm stays pending, and recovery finds its answer", async () => {
  const storage = new Map<string, string>();
  const doubt = "The runner did not confirm the question. Reopen Ask AI to see its result.";
  await panel(storage, async page => {
    page.open();
    await Bun.sleep(0);
    page.submit("What can I do?");
    await Bun.sleep(5);
    expect(JSON.parse(storage.get(ALICE)!)[0]).toMatchObject({ status: "pending", answer: "" });
    expect(page.status()).toBe(doubt);
    expect(page.text()).toContain("Working…");
    expect(page.sendDisabled()).toBe(true);
  }, undefined, () => Response.json({ state: "unconfirmed", message: doubt }));
  const saved = JSON.parse(storage.get(ALICE)!)[0];
  const job = { id: saved.id, owner: "alice", session: "s", started: 2, sequence: 3, question: saved.question, state: "answer", message: "It was taken." };
  await panel(storage, async page => {
    page.open();
    await Bun.sleep(0);
    expect(JSON.parse(storage.get(ALICE)!)[0]).toMatchObject({ status: "answer", answer: "It was taken." });
    expect(page.calls).not.toContain("prompt");
  }, Response.json({ state: "jobs", jobs: [job] }));
});

test("a question with no reply at all stays pending, since the runner may have taken it", async () => {
  const storage = new Map<string, string>();
  await panel(storage, async page => {
    page.open();
    await Bun.sleep(0);
    page.submit("What can I do?");
    await Bun.sleep(5);
    expect(JSON.parse(storage.get(ALICE)!)[0].status).toBe("pending");
    expect(page.status()).toBe("This page cannot reach Agent Bus. This page will check what came of your question.");
    expect(page.sendDisabled()).toBe(true);
  }, undefined, () => { throw new Error("connection lost"); });
});

test("a missing saved job is marked lost on reload and is never submitted again", async () => {
  for (const reply of [new Response(null, { status: 404 }), Response.json({ state: "jobs", jobs: [] })]) {
    const storage = new Map([[ALICE, JSON.stringify([entry(1, "pending", "")])]]);
    await panel(storage, async page => {
      page.open();
      await Bun.sleep(0);
      expect(page.text()).toContain("lost");
      expect(JSON.parse(storage.get(ALICE)!)[0].status).toBe("lost");
      expect(page.calls.filter(action => action !== "renew" && action !== "status")).toEqual(["jobs"]);
    }, reply);
  }
});

test("recovery records only the saved pending job owned by the signed-in person", async () => {
  const storage = new Map([[ALICE, JSON.stringify([entry(1), entry(2, "pending", ""), entry(3, "pending", "")])]]);
  const job = { id: id(2), owner: "alice", session: "old", started: 2, sequence: 2,
    question: "Question 2", state: "answer", message: "Recovered <b>as text</b>." };
  const jobs = [job,
    { ...job, id: id(3), owner: "bob", message: "Another person's answer." },
    { ...job, id: id(4), message: "A runner job this browser did not save." }];
  await panel(storage, async page => {
    page.open();
    await Bun.sleep(0);
    expect(JSON.parse(storage.get(ALICE)!)).toEqual([
      entry(1), entry(2, "answer", "Recovered <b>as text</b>."), entry(3, "lost", ""),
    ]);
    expect(page.text()).toContain("Recovered <b>as text</b>.");
    expect(page.calls).not.toContain("prompt");
  }, Response.json({ state: "jobs", jobs }));
});

const pendingJob = { id: id(1), owner: "alice", session: "s", started: 1, sequence: 1, question: "Question 1", state: "accepted" };
const savedPending = () => new Map([[ALICE, JSON.stringify([{ ...entry(1, "pending", ""), time: Date.now() }])]]);
const runningJobs = () => Response.json({ state: "jobs", jobs: [pendingJob] });

test("Stop this question sends its ID, shows the runner's end for it and frees the panel", async () => {
  const asked: (string | null)[] = [], message = "You stopped this question. The session is still open, so you can ask again.";
  await panel(savedPending(), async page => {
    page.open();
    await Bun.sleep(5);
    expect(page.stopShown()).toBe(true);
    page.clickStop();
    await Bun.sleep(5);
    expect(asked).toEqual([id(1)]);
    expect(page.text()).toContain(message);
    expect(page.stopShown()).toBe(false);
    expect(page.sendDisabled()).toBe(false);
  }, runningJobs(), undefined, "panel", { state: "ready" }, (action, jobID) => {
    if (action !== "stop") return;
    asked.push(jobID);
    return { state: "job", job: { ...pendingJob, sequence: 2, state: "interrupted", message } };
  });
});

test("a question that could not be stopped stays in the thread as working", async () => {
  const storage = savedPending();
  await panel(storage, async page => {
    page.open();
    await Bun.sleep(5);
    page.clickStop();
    await Bun.sleep(5);
    expect(page.status()).toBe("The question could not be stopped.");
    expect(page.text()).toContain("Working…");
    expect(page.stopShown()).toBe(true);
    expect(JSON.parse(storage.get(ALICE)!)[0].status).toBe("pending");
  }, runningJobs(), undefined, "panel", { state: "ready" }, action =>
    action === "stop" ? { state: "failed", message: "The question could not be stopped." } : undefined);
});

test("a restart while the AI works warns, then stops the session before it starts a new one", async () => {
  await panel(savedPending(), async page => {
    page.open();
    await Bun.sleep(5);
    page.toggleSettings();
    page.clickStart();
    await Bun.sleep(0);
    expect(page.warning()).toContain("The AI is still working on a question. A restart ends it and this conversation.");
    expect(page.warning()).toContain("select Stop this question instead");
    expect(page.calls).not.toContain("stop");
    page.confirm(true);
    await Bun.sleep(5);
    expect(page.calls.filter(call => call === "stop" || call === "reset")).toEqual(["stop", "reset"]);
  }, runningJobs(), undefined, "panel", { state: "ready" }, (action, jobID) => {
    if (action === "stop") expect(jobID).toBeNull();
    return action === "stop" ? { state: "failed", message: "Ask AI stopped." } : undefined;
  });
});

test("a restart warns about a question this browser did not ask", async () => {
  await panel(new Map(), async page => {
    page.open();
    await Bun.sleep(5);
    page.toggleSettings();
    page.clickStart();
    await Bun.sleep(5);
    expect(page.warning()).toContain("The AI is still working on a question.");
  }, runningJobs());
});

test("a restart whose new session does not start says that the old one has ended, and offers Start", async () => {
  let ended = false;
  await panel(new Map(), async page => {
    page.open();
    await Bun.sleep(5);
    page.toggleSettings();
    page.clickStart();
    await Bun.sleep(5);
    page.confirm(true);
    await Bun.sleep(5);
    expect(page.status()).toBe("The old session has ended, but a new one did not start. No runtime.");
    expect(page.startLabel()).toBe("Start");
  }, undefined, undefined, "panel", { state: "ready" }, action => {
    if (action === "reset") ended = true;
    return ended && (action === "reset" || action === "status") ? { state: "failed", message: "No runtime." } : undefined;
  });
});

test("the open panel says by itself that there is no answer yet, once 90 s have passed", async () => {
  const storage = new Map([[ALICE, JSON.stringify([{ ...entry(1, "pending", ""), time: Date.now() - 89_800 }])]]);
  await panel(storage, async page => {
    page.open();
    await Bun.sleep(5);
    expect(page.text()).toContain("Working…");
    await Bun.sleep(300);
    expect(page.text()).toContain("No answer yet. The AI may still be working.");
    expect(page.stopShown()).toBe(true);
    expect(JSON.parse(storage.get(ALICE)!)[0].status).toBe("pending");
  }, runningJobs());
});

const POSTS = `${ALICE}:posts`;
const told = (n: number, text: string, session = "s1") => ({ id: `post-${n}`, session, time: n, text });
// A runner with posts: its status names the newest, its history reply carries them.
const withPosts = (posts: () => ReturnType<typeof told>[], session = "s1", also: (action: string) => object | undefined = () => undefined) => (action: string) =>
  also(action) ?? (action === "status" || action === "renew" ? { state: "ready", latest_post: posts().at(-1)?.time }
    : action === "jobs" ? { state: "jobs", jobs: [], posts: posts(), session } : undefined);
const seen = (text: string, part: string) => text.split(part).length - 1;

// The panel's poll waits, run at once and recorded; every other timer keeps its time.
const POLLS = [5_000, 10_000, 15_000, 20_000, 30_000];
async function quickPolls(run: (waits: number[]) => Promise<void>) {
  const real = globalThis.setTimeout, chance = Math.random, waits: number[] = [];
  Math.random = () => 0.5; // each wait at its middle
  globalThis.setTimeout = ((f: () => void, ms?: number) => {
    const poll = ms !== undefined && POLLS.includes(ms);
    if (poll) waits.push(ms);
    return real(f, poll ? 10 : ms);
  }) as typeof setTimeout;
  try { await run(waits); } finally { globalThis.setTimeout = real; Math.random = chance; }
}

test("a message the AI posts shows in the open panel within one poll, once, by its time and marked as the AI's own", async () => {
  await quickPolls(async waits => {
    let posts: ReturnType<typeof told>[] = [];
    const storage = new Map([[ALICE, JSON.stringify([entry(100), entry(300)])]]);
    await panel(storage, async page => {
      page.open();
      await Bun.sleep(30);
      expect(page.text()).not.toContain("Message from Ask AI");
      posts = [told(200, "hello from the terminal")];
      await Bun.sleep(60);
      expect(page.text()).toMatch(/Question 100.*Message from Ask AI · [^h]*hello from the terminal.*Question 300/);
      posts = [...posts, told(400, "<b>second</b>"), told(401, "third")];
      await Bun.sleep(60);
      for (const text of ["hello from the terminal", "<b>second</b>", "third"]) expect(seen(page.text(), text), text).toBe(1);
      expect(page.text()).toMatch(/Question 300.*second.*third/);
      // One history read for each news, none while there is none.
      expect(page.calls.filter(action => action === "jobs")).toHaveLength(2);
      expect(new Set(waits)).toEqual(new Set([5_000]));
      (document as unknown as { hidden: boolean }).hidden = true;
      document.dispatchEvent(new Event("visibilitychange"));
      expect(waits.at(-1)).toBe(15_000);
      (document as unknown as { hidden: boolean }).hidden = false;
      document.dispatchEvent(new Event("visibilitychange"));
      expect(waits.at(-1)).toBe(5_000);
    }, undefined, undefined, "panel", undefined, withPosts(() => posts));
  });
});

test("a poll waits for a slow runner's answer and never cuts it off", async () => {
  await quickPolls(async () => {
    let answers = 0;
    await panel(new Map(), async page => {
      const quick = globalThis.fetch;
      globalThis.fetch = (async (url: string, options: { body: URLSearchParams; signal?: AbortSignal }) => {
        if (!answers || options.body.get("action") !== "status") { answers++; return quick(url, options as never); }
        await Bun.sleep(70);
        if (options.signal?.aborted) throw new Error("cut off");
        answers++;
        return quick(url, options as never);
      }) as unknown as typeof fetch;
      page.open();
      await Bun.sleep(250);
      expect(answers).toBeGreaterThanOrEqual(4);
    });
  });
});

test("a post shows once in two pages, survives a reload, and never comes back after Clear history", async () => {
  const storage = new Map<string, string>();
  let posts = [told(1, "from an older session", "s0"), told(2, "alpha")];
  const act = withPosts(() => posts);
  await panel(storage, async page => {
    page.open();
    await Bun.sleep(5);
    // A browser that never had the thread starts with the running session.
    expect(page.text()).not.toContain("older session");
    expect(seen(page.text(), "alpha")).toBe(1);
  }, undefined, undefined, "panel", undefined, act);
  await panel(storage, async page => { // the second page, or the first after a reload
    page.open();
    await Bun.sleep(5);
    expect(seen(page.text(), "alpha")).toBe(1);
    expect(page.calls).not.toContain("jobs");
    // The other page cleared the thread: its posts go here as well.
    storage.set(POSTS, JSON.stringify({ seen: 2, rows: [] }));
    window.dispatchEvent(Object.assign(new Event("storage"), { key: POSTS }));
    expect(page.text()).toBe("");
    posts = [...posts, told(3, "beta")];
  }, undefined, undefined, "panel", undefined, act);
  for (const clears of [true, false]) await panel(storage, async page => {
    page.open();
    await Bun.sleep(5);
    expect(page.text()).not.toContain("alpha");
    expect(seen(page.text(), "beta")).toBe(clears ? 1 : 0);
    if (clears) page.clear();
    expect(page.text()).toBe("");
  }, undefined, undefined, "panel", undefined, act);
});

test("Clear history while a post is being read keeps that post away", async () => {
  const storage = new Map<string, string>();
  const reply = Promise.withResolvers<Response>();
  await panel(storage, async page => {
    page.open();
    await Bun.sleep(5);
    expect(page.calls).toContain("jobs");
    page.clear();
    reply.resolve(Response.json({ state: "jobs", jobs: [], posts: [told(5, "too late")], session: "s1" }));
    await Bun.sleep(5);
    expect(page.text()).toBe("");
  }, reply.promise, undefined, "panel", { state: "ready", latest_post: 5 });
});

test("a post made after the panel closed is there at the next opening, also when its session has ended", async () => {
  const storage = new Map<string, string>();
  await panel(storage, async page => { page.open(); await Bun.sleep(5); });
  await panel(storage, async page => {
    page.open();
    await Bun.sleep(5);
    expect(page.text()).toContain("while you were away");
  }, undefined, undefined, "panel", undefined, action => action === "jobs" ? { state: "jobs", jobs: [], posts: [told(9, "while you were away")] }
    : { state: "failed", message: "No session.", start_again: true, latest_post: 9 });
});

test("a post while a question is open leaves the question working, and its answer takes its own place", async () => {
  await quickPolls(async () => {
    let posts: ReturnType<typeof told>[] = [];
    const asked = Date.now() - 1000;
    const storage = new Map([[ALICE, JSON.stringify([{ ...entry(1, "pending", ""), time: asked }])]]);
    let done = false;
    const job = () => ({ id: id(1), owner: "alice", session: "s1", started: asked, sequence: done ? 2 : 1, question: "Question 1", state: done ? "answer" : "accepted", message: done ? "The answer." : undefined });
    await panel(storage, async page => {
      page.open();
      await Bun.sleep(30);
      posts = [told(asked + 500, "a note")];
      await Bun.sleep(60);
      expect(page.text()).toMatch(/Question 1.*Working….*a note/);
      expect(page.stopShown()).toBe(true);
      expect(page.sendDisabled()).toBe(true);
      done = true;
    }, undefined, undefined, "panel", undefined, withPosts(() => posts, "s1", action => action === "jobs" ? { state: "jobs", jobs: [job()], posts, session: "s1" } : undefined));
    await panel(storage, async page => {
      page.open();
      await Bun.sleep(30);
      expect(page.text()).toMatch(/Question 1.*The answer\..*a note/);
      expect(seen(page.text(), "a note")).toBe(1);
    }, undefined, undefined, "panel", undefined, withPosts(() => posts, "s1", action => action === "jobs" ? { state: "jobs", jobs: [job()], posts, session: "s1" } : undefined));
  });
});

test("signing out deletes the posts with the thread, and a history reply without posts changes nothing", async () => {
  const storage = new Map([[POSTS, JSON.stringify({ seen: 2, rows: [told(2, "kept")] })], ["theme", "dark"]]);
  await panel(storage, async page => {
    page.open();
    await Bun.sleep(5);
    expect(page.text()).toContain("kept");
    page.signOut();
    expect([...storage.keys()]).toEqual(["theme"]);
  }, undefined, undefined, "panel", { state: "ready", latest_post: 7 }); // named, but the jobs reply carries none
});

// ── An outage of the page's server, of the daemon behind it, or of the runner ──
const DOWN = "This page cannot reach Agent Bus. Trying again…";
const hide = (hidden: boolean) => {
  (document as unknown as { hidden: boolean }).hidden = hidden;
  document.dispatchEvent(new Event("visibilitychange"));
};
// While down() names something, requests meet it instead of the panel's fixture.
function outage(down: () => "nothing" | object | undefined) {
  const up = globalThis.fetch;
  globalThis.fetch = (async (url: string, options: { body: URLSearchParams }) => {
    const answer = down();
    if (!answer) return up(url, options as never);
    asked.push(options.body.get("action")!);
    if (answer === "nothing") throw new TypeError("Failed to fetch");
    return Response.json(answer);
  }) as unknown as typeof fetch;
  const asked: string[] = [];
  return asked;
}

const until = async (true_: () => boolean, ms = 2_000) => {
  for (const end = performance.now() + ms; !true_() && performance.now() < end;) await Bun.sleep(2);
  expect(true_()).toBe(true);
};
// The requests' time limit, passed at once.
async function quickLimit(run: (limits: number[]) => Promise<void>) {
  const real = AbortSignal.timeout, limits: number[] = [];
  AbortSignal.timeout = ms => { limits.push(ms); return real.call(AbortSignal, 15); };
  try { await run(limits); } finally { AbortSignal.timeout = real; }
}
// Requests of these actions meet the given answer first; "hang" ends only by the request's own signal.
function meet(answer: (action: string, signal?: AbortSignal) => "hang" | Response | undefined) {
  const up = globalThis.fetch;
  globalThis.fetch = (async (url: string, options: { body: URLSearchParams; signal?: AbortSignal }) => {
    const got = answer(options.body.get("action")!, options.signal);
    if (got !== "hang") return got ?? up(url, options as never);
    return new Promise((_, reject) => options.signal?.addEventListener("abort", () => reject(options.signal!.reason)));
  }) as unknown as typeof fetch;
}
const lines = (...replies: object[]) => new Response(replies.map(reply => JSON.stringify(reply) + "\n").join(""), { headers: { "content-type": "application/x-ndjson" } });
const jobOf = (storage: Map<string, string>, state: string, message?: string) => {
  const { id: job, question } = JSON.parse(storage.get(ALICE)!)[0];
  return { id: job, question, owner: "alice", session: "s1", started: Date.now(), state, sequence: state === "accepted" ? 1 : 2, message };
};
const GUIDE = "https://github.com/parf/ai-agent-bus/blob/main/docs/runner/setup.md#a-persons-user-account-runner";

test("the waits after failures grow to 30 s, and are 30 s in a hidden tab", () => {
  const waits = (hidden: boolean, chance: number) => [0, 1, 2, 3, 4, 99].map(failures => askAIPollWait(failures, hidden, () => chance));
  expect(waits(false, 0.5)).toEqual([5_000, 5_000, 10_000, 20_000, 30_000, 30_000]);
  expect(waits(true, 0.5)).toEqual([15_000, 30_000, 30_000, 30_000, 30_000, 30_000]);
  // Up to a fifth to either side, after a failure only.
  expect(waits(false, 0)).toEqual([5_000, 4_000, 8_000, 16_000, 24_000, 24_000]);
  expect(waits(false, 1)).toEqual([5_000, 6_000, 12_000, 24_000, 36_000, 36_000]);
  expect(new Set(Array.from({ length: 50 }, () => askAIPollWait(4, false))).size).toBeGreaterThan(1);
});

test("an open panel finds back by itself after the page was away, and says meanwhile what is wrong", async () => {
  await quickPolls(async waits => {
    await panel(new Map(), async page => {
      let down: "nothing" | undefined;
      const asked = outage(() => down);
      page.open();
      await Bun.sleep(5);
      expect(page.sendDisabled()).toBe(false);
      waits.length = 0;
      down = "nothing";
      await Bun.sleep(150);
      expect(page.status()).toBe(DOWN);
      expect(page.statusLinks()).toEqual([]);
      expect(page.health()).toBe("");
      expect(page.settingsOpen()).toBe(false);
      expect(page.visibleControls()).toEqual([]);
      expect(page.sendDisabled()).toBe(true);
      // Each wait counts from the end of the check before it.
      expect([...new Set(waits)]).toEqual([5_000, 10_000, 20_000, 30_000]);
      expect(new Set(asked)).toEqual(new Set(["status"]));
      down = undefined;
      await Bun.sleep(40);
      expect(page.status()).toBe("");
      expect(page.health()).toBe("Running");
      expect(page.sendDisabled()).toBe(false);
      expect(waits.at(-1)).toBe(5_000);
    });
  });
});

test("a closed panel asks nothing, offline or not", async () => {
  for (const down of ["nothing", undefined] as const) {
    await quickPolls(async () => {
      await panel(new Map(), async page => {
        const asked = outage(() => down);
        page.open();
        await Bun.sleep(40);
        const dialog = document.querySelector("#ask-ai") as unknown as Element;
        dialog.open = false;
        dialog.dispatchEvent(new Event("close"));
        await Bun.sleep(5);
        const before = [asked.length, page.calls.length];
        expect(before[0]! + before[1]!).toBeGreaterThan(1);
        hide(true);
        hide(false);
        await Bun.sleep(60);
        expect([asked.length, page.calls.length]).toEqual(before);
      });
    });
  }
});

test("another failure does not start the waits again; only a good answer does", async () => {
  await quickPolls(async waits => {
    await panel(new Map(), async page => {
      let n = 0;
      outage(() => ++n % 2 ? "nothing" : { state: "failed", message: `Failure ${n}`, away: true });
      page.open();
      await Bun.sleep(150);
      const long = waits.indexOf(30_000);
      expect(long).toBeGreaterThan(0);
      expect(new Set(waits.slice(long))).toEqual(new Set([30_000]));
    });
  });
});

test("a runner that is not running is asked again quietly: its words stay, and so do settings that were closed", async () => {
  await quickPolls(async () => {
    await panel(new Map(), async page => {
      let down: object | undefined = { state: "disabled", message: "Your user-account runner is not running.", away: true };
      const asked = outage(() => down);
      page.open();
      await Bun.sleep(5);
      expect(page.status()).toBe("Your user-account runner is not running.");
      expect(page.settingsOpen()).toBe(true);
      page.toggleSettings();
      await Bun.sleep(60);
      expect(asked.length).toBeGreaterThan(2);
      expect(page.status()).toBe("Your user-account runner is not running.");
      expect(page.settingsOpen()).toBe(false);
      down = undefined;
      await Bun.sleep(40);
      expect(page.status()).toBe("");
      expect(page.sendDisabled()).toBe(false);
    });
  });
});

test("a start that failed keeps its words, and the runner's no is not asked about again", async () => {
  await quickPolls(async () => {
    const act = (action: string) => action === "status" ? { state: "failed", message: "No session." }
      : action === "open" ? { state: "failed", message: "Claude Code is not installed." } : undefined;
    await panel(new Map(), async page => {
      page.open();
      await Bun.sleep(5);
      page.clickStart();
      await Bun.sleep(60);
      hide(true);
      hide(false);
      await Bun.sleep(20);
      expect(page.calls).toEqual(["status", "open"]);
      expect(page.status()).toBe("Claude Code is not installed.");
      expect(page.startLabel()).toBe("Start");
    }, undefined, undefined, "panel", undefined, act);
  });
});

test("after the sign-in ended the panel asks no more, until it is opened again", async () => {
  await quickPolls(async () => {
    await panel(new Map(), async page => {
      let down: object | undefined = { state: "failed", message: "Sign in to use Ask AI." };
      const asked = outage(() => down);
      page.open();
      await Bun.sleep(60);
      hide(true);
      hide(false);
      await Bun.sleep(30);
      expect(asked).toEqual(["status"]);
      down = undefined;
      (document.querySelector("#ask-ai") as unknown as { open: boolean }).open = false;
      page.open();
      await Bun.sleep(5);
      expect(page.sendDisabled()).toBe(false);
    });
  });
});

// Here the waits keep their length: whatever is asked at once was not waited for.
test("coming back to a hidden tab asks at once, only when the panel is offline, and once in five seconds", async () => {
  const now = Date.now;
  let later = 0;
  Date.now = () => now() + later;
  try {
    await panel(new Map(), async page => {
      let down: "nothing" | undefined;
      const asked = outage(() => down);
      page.open();
      await Bun.sleep(5);
      const before = page.calls.length;
      hide(true);
      hide(false);
      await Bun.sleep(5);
      expect(page.calls).toHaveLength(before);
      down = "nothing";
      page.submit("Lost?");
      await Bun.sleep(5);
      expect(page.status()).toBe(DOWN);
      asked.length = 0;
      for (let n = 0; n < 30; n++) { hide(true); hide(false); }
      await Bun.sleep(5);
      expect(asked).toEqual([]);
      later = 6_000;
      for (let n = 0; n < 30; n++) { hide(true); hide(false); }
      await Bun.sleep(5);
      expect(asked.filter(action => action === "status")).toHaveLength(1);
      down = undefined;
      later = 12_000;
      hide(true);
      await Bun.sleep(5);
      expect(page.status()).toBe(DOWN);
      hide(false);
      await Bun.sleep(5);
      expect(page.status()).toBe("");
    });
  } finally { Date.now = now; }
});

const closePanel = () => {
  const dialog = document.querySelector("#ask-ai") as unknown as Element;
  dialog.open = false;
  dialog.dispatchEvent(new Event("close"));
};
const NONE = { state: "failed", message: "No session.", start_again: true };

test("a panel nobody uses stops asking for a runner that is away, says so, and goes on with the next click", async () => {
  const now = Date.now;
  let later = 0;
  Date.now = () => now() + later;
  try {
    await quickPolls(async () => {
      await panel(new Map(), async page => {
        const asked = outage(() => ({ state: "disabled", message: "The runner is away.", away: true }));
        page.open();
        await Bun.sleep(5);
        page.toggleSettings();
        await Bun.sleep(40);
        expect(asked.length).toBeGreaterThan(2);
        later = 11 * 60_000;
        await Bun.sleep(30);
        const stopped = asked.length;
        expect(page.status()).toBe("The runner is away. This panel no longer checks. Reopen Ask AI to check again.");
        expect(page.settingsOpen()).toBe(false);
        await Bun.sleep(40);
        expect(asked).toHaveLength(stopped);
        for (let n = 0; n < 5; n++) { hide(true); hide(false); await Bun.sleep(15); }
        expect(asked).toHaveLength(stopped + 1); // once for the tab that came back
        for (const kind of ["click", "keydown", "input"]) {
          const before = asked.length;
          document.querySelector("#ask-ai")!.dispatchEvent(new Event(kind));
          await Bun.sleep(40);
          expect(asked.length).toBeGreaterThan(before + 1);
          expect(page.status()).toBe("The runner is away.");
          later += 11 * 60_000;
          await Bun.sleep(30);
          expect(page.status()).toContain("no longer checks");
        }
      });
    });
  } finally { Date.now = now; }
});

test("a reopened panel shows an old failure again, whichever check brings the answer", async () => {
  await quickPolls(async () => {
    const storage = savedPending();
    // The jobs read ends the question, and with it starts a quiet check, before the reopening one is answered.
    await panel(storage, async page => {
      let slow = 0;
      const up = globalThis.fetch;
      globalThis.fetch = (async (url: string, options: { body: URLSearchParams; signal?: AbortSignal }) => {
        if (options.body.get("action") === "status") { await Bun.sleep(slow); options.signal?.throwIfAborted(); }
        return up(url, options as never);
      }) as unknown as typeof fetch;
      page.open();
      await Bun.sleep(10);
      expect(page.status()).toBe("No session.");
      closePanel();
      storage.set(ALICE, JSON.stringify([{ ...entry(1, "pending", ""), time: Date.now() }]));
      slow = 10;
      page.open();
      await Bun.sleep(40);
      expect(page.text()).toContain("Done.");
      expect(page.status()).toBe("No session.");
      expect(page.startLabel()).toBe("Start");
    }, Response.json({ state: "jobs", jobs: [{ ...pendingJob, state: "answer", message: "Done.", sequence: 2 }] }), undefined, "panel", NONE);
  });
});

test("a reopening renews the session also when another check takes its place, and a tab change starts no second one", async () => {
  const now = Date.now;
  let later = 0;
  Date.now = () => now() + later;
  try {
    // The jobs read ends the question, and that starts a check of its own.
    await panel(savedPending(), async page => {
      const up = globalThis.fetch;
      globalThis.fetch = (async (url: string, options: { body: URLSearchParams; signal?: AbortSignal }) => {
        if (options.body.get("action") === "status") { await Bun.sleep(10); options.signal?.throwIfAborted(); }
        return up(url, options as never);
      }) as unknown as typeof fetch;
      page.open();
      await Bun.sleep(40);
      expect(page.text()).toContain("Done.");
      expect(page.calls.filter(action => action === "renew")).toHaveLength(1);
      // A check without an answer yet is not cut off by a tab that comes back.
      const signals: AbortSignal[] = [];
      globalThis.fetch = (async () => { throw new TypeError("Failed to fetch"); }) as unknown as typeof fetch;
      page.submit("Away?");
      await Bun.sleep(5);
      expect(page.status()).toBe(DOWN);
      globalThis.fetch = ((_: string, options: { signal: AbortSignal }) => { signals.push(options.signal); return new Promise(() => {}); }) as unknown as typeof fetch;
      for (const at of [6_000, 12_000, 18_000]) { later = at; hide(true); hide(false); await Bun.sleep(2); }
      expect(signals.map(signal => signal.aborted)).toEqual([false]);
    }, Response.json({ state: "jobs", jobs: [{ ...pendingJob, state: "answer", message: "Done.", sequence: 2 }] }));
  } finally { Date.now = now; }
});

test("a start answered at once is followed like any live session, and one the runner is away for is asked again", async () => {
  await quickPolls(async () => {
    for (const reply of [{ state: "ready" }, { state: "failed", message: "No answer.", away: true }]) {
      let started = false;
      await panel(new Map(), async page => {
        page.open();
        await Bun.sleep(30);
        expect(page.calls).toEqual(["status"]);
        page.clickStart();
        await Bun.sleep(40);
        expect(page.calls.filter(action => action === "status").length).toBeGreaterThan(2);
      }, undefined, undefined, "panel", undefined, action => action === "reset" ? (started = true, reply) : started ? reply : NONE);
    }
  });
});

test("a tab change while a reopened panel is checked cuts nothing off: the live session is renewed", async () => {
  await quickPolls(async () => {
    await panel(new Map(), async page => {
      let down: "nothing" | undefined;
      outage(() => down);
      page.open();
      await Bun.sleep(5);
      down = "nothing";
      await Bun.sleep(40);
      closePanel();
      down = undefined;
      const up = globalThis.fetch;
      globalThis.fetch = (async (url: string, options: { body: URLSearchParams; signal?: AbortSignal }) => {
        await Bun.sleep(10);
        options.signal?.throwIfAborted();
        return up(url, options as never);
      }) as unknown as typeof fetch;
      page.calls.length = 0;
      page.open();
      await Bun.sleep(2);
      hide(true);
      hide(false);
      await Bun.sleep(60);
      expect(page.calls.slice(0, 2)).toEqual(["status", "renew"]);
      expect(page.calls.filter(action => action === "renew")).toHaveLength(1);
    });
  });
});

test("closing the panel ends the check it was waiting for", async () => {
  await panel(new Map(), async page => {
    const signals: AbortSignal[] = [];
    globalThis.fetch = ((_: string, options: { signal: AbortSignal }) => { signals.push(options.signal); return new Promise(() => {}); }) as unknown as typeof fetch;
    page.open();
    await Bun.sleep(5);
    expect(signals.map(signal => signal.aborted)).toEqual([false]);
    closePanel();
    expect(signals.map(signal => signal.aborted)).toEqual([true]);
  });
});

test("the words of a click that got no answer go with the next status, whatever it says", async () => {
  await quickPolls(async () => {
    for (const session of [NONE, { state: "ready" }]) {
      await panel(savedPending(), async page => {
        let drop = "";
        const up = globalThis.fetch;
        globalThis.fetch = (async (url: string, options: { body: URLSearchParams }) => {
          if (options.body.get("action") === drop) { drop = ""; throw new TypeError("Failed to fetch"); }
          return up(url, options as never);
        }) as unknown as typeof fetch;
        page.open();
        await Bun.sleep(5);
        drop = "stop";
        page.clickStop();
        await Bun.sleep(2);
        expect(page.status()).toBe("This page cannot reach Agent Bus.");
        await Bun.sleep(40);
        expect(page.status()).toBe(session.state === "ready" ? "" : "No session.");
      }, runningJobs(), undefined, "panel", session);
      if (session.state === "ready") continue;
      await panel(new Map(), async page => {
        page.open();
        await Bun.sleep(5);
        const up = globalThis.fetch;
        globalThis.fetch = (async () => { throw new TypeError("Failed to fetch"); }) as unknown as typeof fetch;
        page.clickStart();
        await Bun.sleep(2);
        expect(page.status()).toBe("This page cannot reach Agent Bus.");
        globalThis.fetch = up;
        await Bun.sleep(40);
        expect(page.status()).toBe("No session.");
      }, undefined, undefined, "panel", session);
    }
  });
});

test("a restart that got no answer, or no session, leaves the panel's next answer its own", async () => {
  await quickPolls(async () => {
    let refused = false;
    await panel(new Map(), async page => {
      page.open();
      await Bun.sleep(5);
      page.toggleSettings();
      page.clickStart();
      await Bun.sleep(5);
      page.confirm(true);
      await Bun.sleep(5);
      const words = "The old session has ended, but a new one did not start. No runtime.";
      expect(page.status()).toBe(words);
      const before = page.calls.length;
      await Bun.sleep(40);
      expect(page.status()).toBe(words);
      expect(page.calls).toHaveLength(before);
    }, undefined, undefined, "panel", { state: "ready" }, action => {
      if (action === "reset") { refused = true; return { state: "failed", message: "No runtime." }; }
      return refused && action === "status" ? NONE : undefined;
    });
  });
});

test("a question is looked up when the runner is back without a session", async () => {
  await quickPolls(async () => {
    const now = Date.now, storage = new Map<string, string>();
    let session: AskAIReply = { state: "ready" };
    try {
      await panel(storage, async page => {
        let down: "nothing" | undefined;
        outage(() => down);
        page.open();
        await Bun.sleep(5);
        down = "nothing";
        page.submit("Lost?");
        await Bun.sleep(20);
        session = NONE;
        down = undefined;
        Date.now = () => now() + 60_000;
        await Bun.sleep(60);
        expect(JSON.parse(storage.get(ALICE)!)[0].status).toBe("lost");
        expect(page.status()).toBe("No session.");
        expect(page.startLabel()).toBe("Start");
        expect(page.calls.filter(action => action === "jobs")).toHaveLength(1);
      }, undefined, undefined, "panel", undefined, action => action === "status" ? session : undefined);
    } finally { Date.now = now; }
  });
});

test("a question the runner did not confirm is looked up, and once more when the lookup fails", async () => {
  await quickPolls(async () => {
    const now = Date.now;
    let failing = true, later = 0;
    Date.now = () => now() + later;
    try {
      await panel(new Map(), async page => {
        page.open();
        await Bun.sleep(5);
        page.submit("Confirmed?");
        await until(() => page.status() === "Not confirmed.");
        later = 6_000;
        await until(() => page.jobsLine() === "No list.");
        expect(page.text()).toContain("Working…");
        failing = false;
        later = 60_000;
        await until(() => page.text().includes("This reply was lost."));
        expect(page.jobsLine()).toBe("");
        expect(page.status()).toBe("");
        expect(page.sendDisabled()).toBe(false);
      }, undefined, () => Response.json({ state: "unconfirmed", message: "Not confirmed." }), "panel", undefined, action =>
        action === "jobs" ? failing ? { state: "failed", message: "No list." } : { state: "jobs", jobs: [] } : undefined);
    } finally { Date.now = now; }
  });
});

test("a question is not lost while its request runs, nor within five seconds of its end, also in a reopened panel", async () => {
  await quickPolls(async () => {
    const now = Date.now, storage = new Map<string, string>(), reply = Promise.withResolvers<Response>();
    let later = 0, known: object[] = [];
    Date.now = () => now() + later;
    const status = () => JSON.parse(storage.get(ALICE)!)[0].status;
    try {
      await panel(storage, async page => {
        page.open();
        await Bun.sleep(5);
        page.submit("Slow?");
        await Bun.sleep(5);
        closePanel();
        page.open();
        await Bun.sleep(10);
        expect(page.calls).toContain("jobs");
        expect(status()).toBe("pending");
        later = 60_000;
        await Bun.sleep(30);
        expect(status()).toBe("pending");
        reply.reject(new TypeError("Failed to fetch"));
        await Bun.sleep(30);
        expect(status()).toBe("pending");
        known = [{ ...pendingJob, id: JSON.parse(storage.get(ALICE)!)[0].id, state: "answer", message: "It had arrived.", sequence: 2 }];
        later = 66_000;
        await Bun.sleep(30);
        expect(page.text()).toContain("It had arrived.");
        expect(page.status()).toBe("");
      }, undefined, () => reply.promise, "panel", undefined, action => action === "jobs" ? { state: "jobs", jobs: known } : undefined);
    } finally { Date.now = now; }
  });
});

test("a question sent while the page was away is looked up afterwards, not sent again", async () => {
  for (const arrived of [false, true]) {
    await quickPolls(async () => {
      const storage = new Map<string, string>(), now = Date.now;
      let known: object[] = [];
      try {
        await panel(storage, async page => {
          let down: "nothing" | undefined;
          outage(() => down);
          page.open();
          await Bun.sleep(5);
          down = "nothing";
          page.submit("Did it arrive?");
          await Bun.sleep(30);
          const { id: job, question } = JSON.parse(storage.get(ALICE)!)[0];
          if (arrived) known = [{ id: job, question, owner: "alice", state: "answer", message: "It did.", session: "s1", sequence: 2, started: now() }];
          down = undefined;
          await Bun.sleep(40);
          // It may still be on its way.
          expect(JSON.parse(storage.get(ALICE)!)[0].status).toBe("pending");
          expect(page.calls).not.toContain("jobs");
          Date.now = () => now() + 6_000;
          await Bun.sleep(40);
          expect(page.text()).toContain(arrived ? "It did." : "This reply was lost.");
          expect(page.sendDisabled()).toBe(false);
          expect(page.calls).not.toContain("prompt");
          expect(page.calls.filter(action => action === "jobs")).toHaveLength(1);
        }, undefined, undefined, "panel", undefined, action => action === "jobs" ? { state: "jobs", jobs: known } : undefined);
      } finally { Date.now = now; }
    });
  }
});

test("a question lost in a gap too short for any check to fail is looked up as well", async () => {
  await quickPolls(async () => {
    const now = Date.now;
    try {
      await panel(new Map(), async page => {
        page.open();
        await Bun.sleep(5);
        page.submit("Lost?");
        await Bun.sleep(5);
        Date.now = () => now() + 6_000;
        await Bun.sleep(40);
        expect(page.text()).toContain("This reply was lost.");
        expect(page.status()).toBe("");
        expect(page.sendDisabled()).toBe(false);
      }, undefined, () => { throw new TypeError("Failed to fetch"); });
    } finally { Date.now = now; }
  });
});

test("a check that fails leaves a running question alone: its answer still comes", async () => {
  await quickPolls(async () => {
    const storage = new Map<string, string>();
    await panel(storage, async page => {
      const up = globalThis.fetch;
      let stream!: ReadableStreamDefaultController<Uint8Array>, statusDown = false, cancelled = false;
      const deadlines: unknown[] = [];
      const send = (state: string, sequence: number, message?: string) => {
        const { id: job, question } = JSON.parse(storage.get(ALICE)!)[0];
        stream.enqueue(new TextEncoder().encode(JSON.stringify({ state: "job", job: { id: job, question, owner: "alice", session: "s1", started: Date.now(), state, sequence, message } }) + "\n"));
      };
      globalThis.fetch = (async (url: string, options: { body: URLSearchParams; signal?: AbortSignal }) => {
        const action = options.body.get("action");
        if (action === "watch-job") {
          return new Response(new ReadableStream({ start(c) { stream = c; }, cancel() { cancelled = true; } }), { headers: { "content-type": "application/x-ndjson" } });
        }
        if (action === "prompt") {
          deadlines.push(options.signal);
          return Response.json({ state: "job", job: { id: options.body.get("job_id"), question: "Long?", owner: "alice", session: "s1", started: Date.now(), state: "accepted", sequence: 1 } });
        }
        if (action === "status" && statusDown) throw new TypeError("Failed to fetch");
        return up(url, options as never);
      }) as unknown as typeof fetch;
      page.open();
      await Bun.sleep(5);
      page.submit("Long?");
      await Bun.sleep(5);
      expect(deadlines).toEqual([expect.any(AbortSignal)]);
      send("accepted", 1);
      statusDown = true;
      await Bun.sleep(40);
      expect(page.status()).toBe(DOWN);
      expect(page.text()).toContain("Working…");
      expect(cancelled).toBe(false);
      send("answer", 2, "Here it is.");
      await Bun.sleep(5);
      expect(page.text()).toContain("Here it is.");
    });
  });
});

test("a jobs read that hangs ends after 20 s: the question is looked up again, a post read again, and a restart still warns", async () => {
  await quickPolls(() => quickLimit(async limits => {
    // A question from before, on a connection that is dead.
    let hanging = 1;
    const storage = savedPending();
    await panel(storage, async page => {
      meet(action => action === "jobs" && hanging-- > 0 ? "hang" : undefined);
      page.open();
      const now = Date.now;
      await Bun.sleep(30);
      Date.now = () => now() + 60_000;
      try { await until(() => page.text().includes("Found.")); } finally { Date.now = now; }
      expect(new Set(limits)).toEqual(new Set([20_000]));
    }, Response.json({ state: "jobs", jobs: [{ ...pendingJob, state: "answer", message: "Found.", sequence: 2 }] }));
    hanging = 1;
    await panel(new Map(), async page => {
      meet(action => action === "jobs" && hanging-- > 0 ? "hang" : undefined);
      page.open();
      await until(() => page.text().includes("a note"));
    }, undefined, undefined, "panel", undefined, withPosts(() => [told(5, "a note")]));
    await panel(new Map(), async page => {
      page.open();
      await Bun.sleep(5);
      meet(action => action === "jobs" ? "hang" : undefined);
      page.toggleSettings();
      page.clickStart();
      await until(() => page.warning() !== undefined);
      expect(page.warning()).toContain("A restart ends this conversation");
    });
  }));
});

test("one no among a question's updates goes with the next good word, and the answer still comes", async () => {
  await quickPolls(async () => {
    const guide = `Your user-account runner is not running.\nStart it.\n${GUIDE}`;
    const storage = new Map<string, string>();
    let follows = 0;
    await panel(storage, async page => {
      const now = Date.now;
      page.open();
      await Bun.sleep(5);
      expect(page.settingsOpen()).toBe(false);
      meet(action => action !== "watch-job" ? undefined
        : ++follows === 1 ? lines({ state: "job", job: jobOf(storage, "accepted") }, { state: "disabled", message: guide, away: true })
        : lines({ state: "job", job: jobOf(storage, "answer", "Here it is.") }));
      page.submit("Long?");
      await until(() => page.jobsLine().startsWith("Your user-account runner is not running."));
      // The status line's trouble opens the settings, not this line's.
      expect(page.settingsOpen()).toBe(false);
      expect(page.text()).toContain("Working…");
      Date.now = () => now() + 60_000;
      try { await until(() => page.text().includes("Here it is.")); } finally { Date.now = now; }
      expect(page.jobsLine()).toBe("");
      expect(follows).toBe(2);
    }, undefined, () => Response.json({ state: "job", job: jobOf(storage, "accepted") }), "panel", undefined,
    action => action === "jobs" ? { state: "jobs", jobs: [jobOf(storage, "accepted")] } : undefined);
  });
});

test("a refused question's updates end with it", async () => {
  await panel(new Map(), async page => {
    const signals: AbortSignal[] = [];
    page.open();
    await Bun.sleep(5);
    meet((action, signal) => { if (action !== "watch-job") return undefined; signals.push(signal!); return "hang"; });
    page.submit("No?");
    await until(() => page.text().includes("Not now."));
    expect(signals.map(signal => signal.aborted)).toEqual([true]);
  }, undefined, () => Response.json({ state: "failed", message: "Not now." }));
});

test("Start in a panel that saw the session end asks first: a session from another tab is warned about, not ended", async () => {
  await quickPolls(async () => {
    for (const [state, status] of [["ready", "warns"], ["starting", "follows"], ["failed", "starts"], ["nothing", "says so"]] as const) {
      let session: AskAIReply = NONE;
      await panel(new Map(), async page => {
        page.open();
        await until(() => page.startLabel() === "Start");
        let once = true;
        if (state === "nothing") meet(action => { if (action === "status" && once) { once = false; throw new TypeError("Failed to fetch"); } return undefined; });
        else session = { state };
        page.clickStart();
        await Bun.sleep(2);
        await until(() => status === "warns" ? page.warning() !== undefined : status === "follows" ? page.calls.length > 2 : status === "starts" ? page.calls.includes("reset") : page.status() !== "Checking your Ask AI session…");
        expect(page.calls.includes("reset")).toBe(status === "starts");
        expect(page.warning() !== undefined).toBe(status === "warns");
        if (status === "warns") {
          expect(page.status()).toBe("");
          page.confirm(true);
          await until(() => page.calls.includes("reset"));
        }
      }, undefined, undefined, "panel", undefined, action => action === "status" ? session : action === "reset" ? { state: "ready" } : undefined);
    }
  });
});

test("a refused click under a live session says nothing about the session, and a confirmed restart's reply does", async () => {
  await quickPolls(async waits => {
    await panel(new Map(), async page => {
      page.open();
      await Bun.sleep(5);
      waits.length = 0;
      (document.querySelector("#ask-ai") as unknown as Element).controls[2]!.click(); // Compact
      await until(() => page.status() === "Not while a question runs.");
      await until(() => page.calls.filter(action => action === "status").length > 3);
      expect(new Set(waits)).toEqual(new Set([5_000]));
      expect(page.sendDisabled()).toBe(false);
    }, undefined, undefined, "panel", undefined, action => action === "compact" ? { state: "failed", message: "Not while a question runs." } : undefined);
    // The new session's first status is the first news after the failures before it.
    let up = false;
    await panel(new Map(), async page => {
      page.open();
      await Bun.sleep(5);
      page.toggleSettings();
      page.clickStart();
      await until(() => page.warning() !== undefined);
      meet(action => action === "status" ? "hang" : undefined);
      up = true;
      page.confirm(true);
      await until(() => page.status() === "New runtime.");
      expect(page.sendDisabled()).toBe(false);
    }, undefined, undefined, "panel", { state: "ready" }, action => up && action === "reset" ? { state: "ready", message: "New runtime." } : undefined);
    // A new session that is up by the first check: the words of the start go.
    await panel(new Map(), async page => {
      page.open();
      await Bun.sleep(5);
      page.toggleSettings();
      page.clickStart();
      await until(() => page.warning() !== undefined);
      page.confirm(true);
      await until(() => page.calls.includes("reset") && page.calls.at(-1) === "status");
      await until(() => page.status() === "");
    }, undefined, undefined, "panel", { state: "ready" }, action => action === "reset" ? { state: "starting", message: "Starting it." } : undefined);
  });
});

test("the same trouble after a gap leaves closed settings closed, also with the setup link", async () => {
  await quickPolls(async () => {
    await panel(new Map(), async page => {
      const away = { state: "disabled", message: `Your user-account runner is not running.\nStart it.\n${GUIDE}`, away: true };
      let down: "nothing" | object = away;
      outage(() => down);
      page.open();
      await until(() => page.settingsOpen());
      page.toggleSettings();
      down = "nothing";
      await until(() => page.status() === DOWN);
      down = away;
      await until(() => page.statusLinks().length === 1);
      expect(page.settingsOpen()).toBe(false);
    });
  });
});

test("a question whose lookups ran out goes on with a click, or with the tab that comes back", async () => {
  const now = Date.now;
  for (const by of ["click", "tab"]) {
    let later = 0, list = false;
    Date.now = () => now() + later;
    try {
      await quickPolls(async () => {
        await panel(savedPending(), async page => {
          page.open();
          await until(() => page.jobsLine() === "No list.");
          later = 11 * 60_000;
          await Bun.sleep(30);
          list = true;
          const before = page.calls.length;
          hide(true);
          await Bun.sleep(30);
          expect(page.calls).toHaveLength(before);
          if (by === "click") document.querySelector("#ask-ai")!.dispatchEvent(new Event("click"));
          else hide(false);
          await until(() => page.text().includes("This reply was lost."));
        }, undefined, undefined, "panel", NONE, action => action === "jobs" ? list ? { state: "jobs", jobs: [] } : { state: "failed", message: "No list." } : undefined);
      });
    } finally { Date.now = now; }
  }
});

test("a question the runner has taken is not looked up, and one whose updates break off is, within a second", async () => {
  const now = Date.now, storage = new Map<string, string>();
  let later = 0;
  Date.now = () => now() + later;
  try {
    await quickPolls(async () => {
      await panel(storage, async page => {
        page.open();
        await Bun.sleep(5);
        // The subscription starts before the runner has the question, and says so.
        meet(action => action !== "watch-job" ? undefined : new Response(new ReadableStream({ start(c) { c.enqueue(new TextEncoder().encode('{"state":"watching"}\n')); } }), { headers: { "content-type": "application/x-ndjson" } }));
        page.submit("Long?");
        await Bun.sleep(20);
        later = 60_000;
        await Bun.sleep(40);
        expect(page.calls.filter(action => action === "status").length).toBeGreaterThan(3);
        expect(page.calls).not.toContain("jobs");
      }, undefined, () => Response.json({ state: "job", job: jobOf(storage, "accepted") }));
    });
  } finally { Date.now = now; }
  await panel(new Map([[ALICE, JSON.stringify([{ ...entry(1, "pending", ""), time: Date.now() - 60_000 }])]]), async page => {
    page.open();
    await until(() => page.calls.filter(action => action === "jobs").length === 2, 1_800);
  }, runningJobs());
});

test("a question in doubt does not wait for its updates to say so", async () => {
  const now = Date.now;
  for (const prompt of [() => Response.json({ state: "unconfirmed", message: "Not confirmed." }), () => { throw new TypeError("Failed to fetch"); }]) {
    let later = 0;
    Date.now = () => now() + later;
    try {
      await quickPolls(async () => {
        await panel(new Map(), async page => {
          page.open();
          await Bun.sleep(5);
          meet(action => action === "watch-job" ? "hang" : undefined);
          page.submit("Lost?");
          await Bun.sleep(10);
          later = 6_000;
          await until(() => page.text().includes("This reply was lost."));
        }, undefined, prompt);
      });
    } finally { Date.now = now; }
  }
});

test("a question accepted after its first updates broke off is followed, and its answer comes", async () => {
  const now = Date.now, storage = new Map<string, string>(), reply = Promise.withResolvers<Response>();
  let later = 0, follows = 0;
  Date.now = () => now() + later;
  try {
    await quickPolls(async () => {
      await panel(storage, async page => {
        page.open();
        await Bun.sleep(5);
        meet(action => action !== "watch-job" ? undefined : ++follows === 1 ? lines({ state: "failed", message: "The runner did not answer.", away: true })
          : lines({ state: "job", job: jobOf(storage, "answer", "Here it is.") }));
        page.submit("Long?");
        await until(() => page.jobsLine() === "The runner did not answer.");
        reply.resolve(Response.json({ state: "job", job: jobOf(storage, "accepted") }));
        await Bun.sleep(10);
        later = 60_000;
        await until(() => page.text().includes("Here it is."));
        expect(page.jobsLine()).toBe("");
      }, undefined, () => reply.promise, "panel", undefined, action => action === "jobs" ? { state: "jobs", jobs: [jobOf(storage, "accepted")] } : undefined);
    });
  } finally { Date.now = now; }
});

test("a question's request that hangs ends after three minutes, and Start's check after 20 s without a reset", async () => {
  await quickPolls(() => quickLimit(async limits => {
    const now = Date.now;
    let later = 0;
    Date.now = () => now() + later;
    try {
      await panel(new Map(), async page => {
        page.open();
        await Bun.sleep(5);
        meet(action => action === "prompt" ? "hang" : undefined);
        limits.length = 0;
        page.submit("Lost?");
        await until(() => page.status().startsWith("This page cannot reach Agent Bus."));
        expect(limits).toContain(180_000);
        expect(page.text()).toContain("Working…");
        later = 60_000;
        await until(() => page.text().includes("This reply was lost."));
      });
    } finally { Date.now = now; }
    await panel(new Map(), async page => {
      page.open();
      await until(() => page.startLabel() === "Start");
      meet(action => action === "status" ? "hang" : undefined);
      page.clickStart();
      await until(() => page.status().startsWith("This page cannot reach Agent Bus."));
      expect(page.calls).not.toContain("reset");
    }, undefined, undefined, "panel", NONE);
  }));
});
