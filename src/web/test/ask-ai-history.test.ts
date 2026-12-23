import { expect, test } from "bun:test";
import type { AskAIReply } from "../ask-ai.ts";
import { initAskAI } from "../client/ask-ai.ts";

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
  textContent = "";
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
  status(): string; statusLinks(): string[]; sendDisabled(): boolean; visibleControls(): string[];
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
  for (const field of ["form", "status", "health", "messages", "thread", "send", "clear-history", "stop", "confirm", "confirm-text", "confirm-yes", "confirm-no"]) {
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
    if (dialog.open) dialog.dispatchEvent(new Event("close"));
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
    expect(page.status()).toContain("did not confirm");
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
async function quickPolls(run: (waits: number[]) => Promise<void>) {
  const real = globalThis.setTimeout, waits: number[] = [];
  globalThis.setTimeout = ((f: () => void, ms?: number) => {
    const poll = ms === 5_000 || ms === 15_000;
    if (poll) waits.push(ms);
    return real(f, poll ? 10 : ms);
  }) as typeof setTimeout;
  try { await run(waits); } finally { globalThis.setTimeout = real; }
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
