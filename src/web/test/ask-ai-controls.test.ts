import { expect, test } from "bun:test";
import type { AskAIReply } from "../ask-ai.ts";
import { AskAIWatch, askAIStoppedText } from "../client/ask-ai-watch.ts";
import { askAIAtNewest, askAIControlFields, askAIControls, askAIKeyInHelp, askAIOpensOn, HELP_POPUP_OPEN, askAISendsOn, askAITakesQuestions, askAIThread } from "../client/ask-ai-controls.ts";

test("the panel opens the first session and can reset a ready or failed earlier session", () => {
  expect(askAIControls("failed", false)).toEqual(["open"]);
  expect(askAIControls("ready", true)).toEqual(["compact", "reset"]);
  expect(askAIControls("failed", true)).toEqual(["reset"]);
  for (const state of ["starting", "disabled", undefined]) expect(askAIControls(state, true)).toEqual([]);
});

test("the start and reset actions send only an enabled runtime choice, and an empty selection uses the saved choice", () => {
  expect(askAIControlFields("open", "claude", ["claude"])).toEqual({ action: "open", runtime: "claude" });
  expect(askAIControlFields("reset", "opencode", ["claude", "opencode"])).toEqual({ action: "reset", runtime: "opencode" });
  expect(askAIControlFields("open", "", ["claude"])).toEqual({ action: "open" });
  expect(askAIControlFields("compact", "claude", ["claude"])).toEqual({ action: "compact" });
  expect(askAIControlFields("reset", "codex", ["claude"])).toBeUndefined();
  expect(askAIControlFields("open", "/usr/bin/claude", ["claude"])).toBeUndefined();
  expect(askAIControlFields("status", "claude", ["claude"])).toBeUndefined();
});

test("Ctrl+Enter sends, Cmd+Enter too on macOS, and plain Enter stays a newline", () => {
  const key = (k: string, ctrlKey = false, metaKey = false, isComposing = false) => ({ key: k, ctrlKey, metaKey, isComposing });
  for (const mac of [false, true]) {
    expect(askAISendsOn(key("Enter", true), mac)).toBe(true);
    expect(askAISendsOn(key("Enter"), mac)).toBe(false);
    expect(askAISendsOn(key("a", true), mac)).toBe(false);
    expect(askAISendsOn(key("Enter", true, false, true), mac)).toBe(false);
  }
  expect(askAISendsOn(key("Enter", false, true), true)).toBe(true);
  expect(askAISendsOn(key("Enter", false, true), false)).toBe(false);
});

test("the a key opens Ask AI only alone, outside a field, and not as the end of a g chord", () => {
  const key = (k: string, mods: Partial<Record<"ctrlKey" | "metaKey" | "altKey" | "shiftKey", boolean>> = {}) =>
    ({ key: k, ctrlKey: false, metaKey: false, altKey: false, shiftKey: false, ...mods });
  expect(askAIOpensOn(key("a"), false, false)).toBe(true);
  // Focus in an input, textarea, select or contenteditable.
  expect(askAIOpensOn(key("a"), true, false)).toBe(false);
  for (const mod of ["ctrlKey", "metaKey", "altKey", "shiftKey"] as const) expect(askAIOpensOn(key("a", { [mod]: true }), false, false)).toBe(false);
  // `g a` stays the navigation chord.
  expect(askAIOpensOn(key("a"), false, true)).toBe(false);
  for (const other of ["A", "b", "Enter", "Escape"]) expect(askAIOpensOn(key(other), false, false)).toBe(false);
});

test("the question box takes text only while the session is ready", () => {
  expect(askAITakesQuestions("ready")).toBe(true);
  for (const state of ["starting", "failed", "disabled", undefined]) expect(askAITakesQuestions(state)).toBe(false);
});

test("the thread runs oldest first, shows Working until the answer, and marks where a new session began", () => {
  const job = (session: string, question: string, state: string, message?: string) => ({ session, question, state, message });
  expect(askAIThread([])).toEqual([]);
  expect(askAIThread([
    job("s1", "first", "answer", "one"),
    job("s1", "second", "failed", "not delivered"),
    job("s2", "third", "accepted"),
  ])).toMatchObject([
    { who: "You", text: "first" }, { who: "Ask AI", text: "one" },
    { who: "You", text: "second" }, { who: "Ask AI", text: "not delivered" },
    { who: "", text: "New session" },
    { who: "You", text: "third" }, { who: "Ask AI", text: "Working…" },
  ]);
  // Q452: only an accepted job is being worked on; an ended one shows its message and nothing else.
  expect(askAIThread([job("s1", "q", "accepted")]).at(-1)).toEqual({ who: "Ask AI", text: "Working…", at: undefined });
  expect(askAIThread([job("s1", "q", "interrupted", "Interrupted.")]).at(-1)).toEqual({ who: "Ask AI", text: "Interrupted.", at: undefined });
  expect(askAIThread([job("s1", "q", "answer", "the whole answer")]).at(-1)).toEqual({ who: "Ask AI", text: "the whole answer", at: undefined });
});

test("a question without an answer for 90 s says so, and nothing fails", () => {
  const at = (now: number) => askAIThread([{ question: "q", state: "accepted", session: "s1", started: 1_000 }], now).at(-1)!.text;
  expect(at(90_999)).toBe("Working…");
  expect(at(91_000)).toBe("No answer yet. The AI may still be working. You can wait, or select Stop this question.");
});

test("a live update follows the newest message only from the bottom of the thread", () => {
  expect(askAIAtNewest({ scrollTop: 600, scrollHeight: 1000, clientHeight: 400 })).toBe(true);
  expect(askAIAtNewest({ scrollTop: 595, scrollHeight: 1000, clientHeight: 400 })).toBe(true);
  // After (i), or scrolled up to read.
  expect(askAIAtNewest({ scrollTop: 0, scrollHeight: 1000, clientHeight: 400 })).toBe(false);
  expect(askAIAtNewest({ scrollTop: 500, scrollHeight: 1000, clientHeight: 400 })).toBe(false);
  // A thread shorter than the panel is at its newest.
  expect(askAIAtNewest({ scrollTop: 0, scrollHeight: 300, clientHeight: 400 })).toBe(true);
});

test("a key pressed inside an open help popup is the popup's, so `a` there does not click the Ask AI opener", () => {
  // The popup's Copy button sits inside the open popover; a button anywhere else does not.
  const inside = { closest: (selector: string) => selector === HELP_POPUP_OPEN ? {} : null };
  const outside = { closest: () => null };
  expect(askAIKeyInHelp(inside)).toBe(true);
  expect(askAIKeyInHelp(outside)).toBe(false);
  expect(askAIKeyInHelp(null)).toBe(false);
  // The selector names the face's help popup only while it is open: a closed one in the page holds no focus.
  expect(HELP_POPUP_OPEN).toBe(".context-help:popover-open");
  const key = { key: "a", ctrlKey: false, metaKey: false, altKey: false, shiftKey: false };
  expect(askAIOpensOn(key, false || askAIKeyInHelp(inside), false)).toBe(false);
  expect(askAIOpensOn(key, false || askAIKeyInHelp(outside), false)).toBe(true);
});

// ── What an open panel knows, shows and asks next (ask-ai-watch.ts) ──
const MIN = 60_000;
const READY = { state: "ready" }, GONE = { state: "unreachable", message: "No page. Trying again…" };
const AWAY = { state: "disabled", message: "No runner.", away: true }, ENDED = { state: "failed", message: "Ended.", start_again: true };

// Nobody is at the desk: every status request of an open panel, by its time, until it stops or the hours are over.
function unattended(reply: (at: number, n: number) => AskAIReply, chance: () => number, hours = 8, hidden = false) {
  const watch = new AskAIWatch(), asked: { at: number; accepted: boolean }[] = [];
  let at = 1_000_000, stopped = "";
  const start = at;
  watch.opened(at);
  while (at < start + hours * 60 * MIN) {
    const got = reply(at - start, asked.length);
    watch.asks(at);
    watch.heard(got, false);
    asked.push({ at: at - start, accepted: got.state !== "unreachable" });
    const { wait, say } = watch.next(at, hidden, chance);
    if (say !== undefined) stopped = say;
    if (wait === undefined) break;
    at += wait;
  }
  return { watch, asked, stopped, at, start };
}

test("with the runner away and nobody there, the last accepted request comes within ten minutes", () => {
  for (const hidden of [false, true]) for (const chance of [0, 0.5, 1]) {
    const { asked, stopped } = unattended(() => AWAY, () => chance, 8, hidden);
    expect(asked.at(-1)!.at).toBeLessThanOrEqual(10 * MIN);
    expect(asked.at(-1)!.at).toBeGreaterThan(9 * MIN);
    expect(stopped).toBe("No runner. This panel no longer checks. Reopen Ask AI to check again.");
  }
  // The page and the runner away in turn: the ten minutes do not start again. The first answer after them is the last.
  for (const reply of [(_: number, n: number) => n % 2 ? AWAY : GONE, (at: number) => Math.floor(at / (7 * MIN)) % 2 ? AWAY : GONE, (at: number) => at > 5 * 60 * MIN ? AWAY : GONE]) {
    const { asked, stopped } = unattended(reply, () => 0.5);
    expect(asked.filter(request => request.accepted && request.at > 10 * MIN).length).toBeLessThanOrEqual(1);
    expect(stopped).toContain("Reopen Ask AI to check again.");
  }
  // No answer renews nothing, so a page that stays away is asked without end.
  const lost = unattended(() => GONE, () => 0.5);
  expect(lost.asked.at(-1)!.at).toBeGreaterThan(7.9 * 60 * MIN);
  expect(lost.stopped).toBe("");
  // The runner's own no is asked about once.
  expect(unattended(() => ENDED, () => 0.5).asked).toHaveLength(1);
});

test("after the ten minutes a tab that comes back asks once; a person's action starts them again", () => {
  const { watch, at } = unattended(() => AWAY, () => 0.5);
  expect(watch.back(at + 60 * MIN)).toBe(0);
  watch.asks(at + 60 * MIN);
  expect(watch.heard(AWAY, false).say).toBeUndefined();
  expect(watch.next(at + 60 * MIN, false)).toEqual({});
  for (let n = 1; n < 50; n++) expect(watch.back(at + (60 + n) * MIN)).toBeUndefined();
  const back = at + 200 * MIN;
  expect(watch.acted(back)).toBe(true);
  expect(watch.acted(back)).toBe(false); // it asks already
  expect(watch.heard(AWAY, false)).toMatchObject({ say: "No runner." });
  expect(watch.next(back, false, () => 0.5).wait).toBeGreaterThan(0);
  expect(watch.acted(back + 1)).toBe(false);
  // Coming back is no action: a tab that comes back at nine minutes asks, and still stops at ten.
  expect(watch.back(back + 9 * MIN)).toBe(0);
  watch.heard(AWAY, false);
  expect(watch.next(back + 9.9 * MIN, false, () => 0.5).say).toContain("no longer checks");
  // Each action allows one more return.
  expect(watch.back(back + 20 * MIN)).toBe(0);
  expect(watch.back(back + 30 * MIN)).toBeUndefined();
});

test("a tab that comes back is checked at once, at most every five seconds, and only when something is away", () => {
  for (const [reply, soon] of [[GONE, true], [AWAY, true], [READY, false], [ENDED, false]] as const) {
    const watch = new AskAIWatch();
    watch.opened(0);
    watch.asks(1_000);
    watch.heard(reply, false);
    expect([1_000, 3_000, 6_000, 9_000].map(now => watch.back(now))).toEqual(soon ? [5_000, 3_000, 0, 0] : [undefined, undefined, undefined, undefined]);
  }
});

test("the stopped panel keeps the setup link on the last line", () => {
  expect(askAIStoppedText("Why.\nDo this.\nhttps://x")).toBe("Why.\nDo this. This panel no longer checks. Reopen Ask AI to check again.\nhttps://x");
});

// Every sequence of six events, on the status line such a panel has.
test("whatever happened before, the panel shows the last answer and asks on exactly when it should", () => {
  type Event = AskAIReply | "open" | "click" | "act";
  const events: Event[] = [READY, GONE, AWAY, ENDED, "open", "click", "act"];
  const wrong: string[] = [];
  let runs = 0;
  const walk = (past: Event[]) => {
    if (past.length === 6) {
      runs++;
      const watch = new AskAIWatch();
      let line = "", now = 0;
      watch.opened(now);
      for (const event of past) {
        now += 1_000;
        if (event === "open") { watch.opened(now); line = "Checking…"; }
        else if (event === "click") { watch.unanswered(false); line = "No page."; }
        else if (event === "act") watch.acted(now);
        else {
          line = watch.heard(event, false).say ?? line;
          if (line !== (event.message ?? "")) wrong.push(`shows ${line}: ${JSON.stringify(past)}`);
        }
      }
      const last = past.findLast(event => event !== "act");
      const asks = last !== ENDED;
      if ((watch.next(now, false).wait !== undefined) !== asks) wrong.push(`asks: ${JSON.stringify(past)}`);
      return;
    }
    for (const event of events) walk([...past, event]);
  };
  walk([]);
  expect(runs).toBe(7 ** 6);
  expect(wrong.slice(0, 3)).toEqual([]);
});

test("trouble opens the settings once, also when the page was away in between or the login changed the words", () => {
  const watch = new AskAIWatch();
  watch.opened(0);
  expect([AWAY, GONE, AWAY, AWAY, GONE, AWAY].map(reply => watch.heard(reply, false).alert)).toEqual([true, false, false, false, false, false]);
  expect(watch.heard(ENDED, false).alert).toBe(true);
  watch.heard(READY, false);
  expect(watch.heard(AWAY, false).alert).toBe(true);
  // A new login state or runtime list under the same words is news.
  expect(watch.heard({ ...AWAY, login: "Signed in" }, false).say).toBe("No runner.");
  expect(watch.heard({ ...AWAY, login: "Signed in", enabled_runtimes: ["codex"] }, false).say).toBe("No runner.");
  expect(watch.heard({ ...AWAY, login: "Signed in", enabled_runtimes: ["codex"] }, false).say).toBeUndefined();
});

test("a question in doubt is looked up when the runner answers, five seconds after its request ended", () => {
  const row = { id: "q", time: 1_000 };
  for (const back of [READY, ENDED]) {
    const watch = new AskAIWatch();
    watch.opened(0);
    watch.heard(READY, false);
    watch.looking();
    watch.looked("done", 0);
    watch.sending("q");
    expect(watch.lookUpIn([row], 60_000)).toBeUndefined(); // no reason to
    watch.heard(GONE, true);
    expect(watch.lookUpIn([row], 60_000)).toBeUndefined(); // nobody to ask
    watch.heard(back, true);
    expect(watch.lookUpIn([row], 60_000)).toBeUndefined(); // its request still runs
    expect(watch.arriving(row, 60_000)).toBe(true);
    watch.sent("q", 60_000, true);
    expect(watch.lookUpIn([row], 61_000)).toBe(4_000);
    expect([64_999, 65_000].map(now => watch.arriving(row, now))).toEqual([true, false]);
    watch.looking();
    expect(watch.lookUpIn([row], 66_000)).toBeUndefined(); // one read at a time
    watch.looked("early", 66_000);
    expect(watch.lookUpIn([row], 66_000)).toBe(0);
    // A read that fails is tried again, later each time, and not for hours at an empty desk without a live session.
    const waits = [1, 2, 3, 4].map(() => { watch.looking(); watch.looked("failed", 66_000); return watch.lookUpIn([row], 66_000)!; });
    waits.forEach((wait, i) => {
      expect(wait).toBeGreaterThanOrEqual([4_000, 8_000, 16_000, 24_000][i]!);
      expect(wait).toBeLessThanOrEqual([6_000, 12_000, 24_000, 36_000][i]!);
    });
    expect(watch.lookUpIn([row], 11 * MIN)).toBe(back === READY ? 0 : undefined);
    watch.acted(11 * MIN);
    expect(watch.lookUpIn([row], 11 * MIN)).toBe(0);
    watch.looking();
    watch.looked("done", 11 * MIN);
    expect(watch.lookUpIn([row], 11 * MIN)).toBeUndefined();
  }
  // A question that was running when a check failed.
  const running = new AskAIWatch();
  running.opened(0);
  running.heard(READY, true);
  expect(running.lookUpIn([row], MIN)).toBeUndefined();
  running.heard(GONE, true);
  running.heard(READY, true);
  expect(running.lookUpIn([row], MIN)).toBe(0);
  // Nobody signed in, nobody to ask.
  const out = new AskAIWatch();
  out.opened(0);
  out.heard({ state: "failed", message: "Sign in to use Ask AI." }, true);
  expect(out.lookUpIn([row], MIN)).toBeUndefined();
});

test("whatever ends a question's updates, the question is looked up, later after each failure", () => {
  const row = { id: "q", time: 0 }, half = () => 0.5;
  const watch = new AskAIWatch();
  watch.opened(0);
  watch.heard(READY, false);
  const after = (failed: boolean) => { watch.unfollowed(failed, MIN, half); return watch.lookUpIn([row], MIN); };
  expect([1, 2, 3, 4, 5, 6, 7, 8].map(() => after(true))).toEqual([750, 1_500, 3_000, 5_000, 10_000, 20_000, 30_000, 30_000]);
  expect([after(false), after(true)]).toEqual([750, 750]);
  // The runner has the question, but nobody follows it: the lookup stays due, and opens the next subscription.
  watch.known();
  expect(watch.lookUpIn([row], MIN)).toBe(750);
  watch.looking();
  watch.looked("done", MIN);
  watch.follows(MIN);
  // A subscription starts with the job of a question that the runner knows; later silence is the AI at work.
  watch.follows(MIN);
  watch.updated(false, MIN);
  expect(watch.lookUpIn([row], MIN + 1_000)).toBe(0);
  // Told so by the list and not by the stream: they do not take turns without a pause.
  watch.looking();
  watch.looked("done", MIN);
  watch.follows(MIN);
  watch.updated(false, MIN);
  expect(watch.lookUpIn([row], MIN + 1_000)).toBeUndefined();
  watch.follows(MIN);
  watch.updated(true, MIN);
  for (let at = MIN; at <= 11 * MIN; at += 8_000) watch.updated(false, at);
  expect(watch.lookUpIn([row], 11 * MIN)).toBeUndefined();
  watch.updated(true, 11 * MIN);
  watch.updated(false, 12 * MIN);
  expect(watch.lookUpIn([row], 12 * MIN)).toBeUndefined();
  watch.updated(false, 21 * MIN + 1);
  expect(watch.lookUpIn([row], 21 * MIN + 1)).toBe(0);
  // The silence counts from the subscription, and what the list said counts for one of them.
  watch.looking();
  watch.looked("done", 30 * MIN);
  watch.follows(60 * MIN);
  watch.updated(false, 60 * MIN);
  expect(watch.lookUpIn([row], 60 * MIN)).toBeUndefined();
  watch.follows(60 * MIN);
  watch.updated(false, 60 * MIN);
  expect(watch.lookUpIn([row], 60 * MIN)).toBe(0);
});

test("lookups that ran out at an empty desk go on with the person's next action, and once for a tab that comes back", () => {
  const row = { id: "q", time: 0 };
  const watch = new AskAIWatch();
  watch.opened(0);
  watch.heard(ENDED, true);
  const fail = (at: number) => { watch.looking(); watch.looked("failed", at); return watch.lookUpIn([row], at); };
  expect(fail(9 * MIN)).toBeGreaterThan(0);
  expect(fail(10 * MIN)).toBeUndefined();
  expect(watch.back(10 * MIN + 1)).toBeUndefined();
  expect(watch.lookUpIn([row], 10 * MIN + 1)).toBe(0);
  expect(fail(21 * MIN)).toBeUndefined();
  for (let n = 22; n < 60; n++) { watch.back(n * MIN); expect(watch.lookUpIn([row], n * MIN)).toBeUndefined(); }
  watch.back(59 * MIN);
  expect(fail(60 * MIN)).toBeUndefined();
  watch.acted(60 * MIN);
  expect(watch.lookUpIn([row], 60 * MIN)).toBe(0);
  expect(fail(60 * MIN)).toBeLessThanOrEqual(6_000); // and the waits start anew
  // The same answer again is no end of an outage.
  fail(75 * MIN);
  watch.heard(ENDED, true);
  expect(watch.lookUpIn([row], 75 * MIN)).toBeUndefined();
  watch.acted(75 * MIN);
  // An outage of ten minutes that ends without a session: failures from before it do not count.
  watch.heard(GONE, true);
  watch.heard(READY, true);
  fail(76 * MIN);
  watch.heard(GONE, true);
  watch.heard(ENDED, true);
  expect(watch.lookUpIn([row], 90 * MIN)).toBe(0);
  // Beside a live session's own checks a lookup renews nothing more, so it goes on by itself.
  watch.heard(READY, true);
  expect(fail(200 * MIN)).toBeGreaterThan(0);
  watch.heard(READY, true); // the next check says the same, and the wait stays
  expect(watch.lookUpIn([row], 200 * MIN)).toBeGreaterThan(0);
});

test("a long silence is looked into once at an empty desk, and a session that ends after it gets one lookup more", () => {
  const row = { id: "q", time: 0 };
  const start = (status: Parameters<AskAIWatch["heard"]>[0]) => {
    const watch = new AskAIWatch();
    watch.opened(0);
    watch.heard(status, true);
    watch.follows(0);
    watch.updated(true, 0);
    watch.known();
    return watch;
  };
  const lookedUp = (watch: AskAIWatch, now: number) => { watch.looking(); watch.looked("done", now); watch.follows(now); watch.updated(true, now); watch.known(); };
  // Status checks have stopped, the updates go on without a word of the question.
  const quiet = start(ENDED);
  quiet.updated(false, 11 * MIN);
  expect(quiet.lookUpIn([row], 11 * MIN)).toBe(0);
  lookedUp(quiet, 11 * MIN);
  quiet.updated(false, 22 * MIN);
  expect(quiet.lookUpIn([row], 22 * MIN)).toBeUndefined();
  // The runner restarts between two status checks, long after the person has gone.
  const restarted = start(READY);
  restarted.updated(false, 11 * MIN);
  expect(restarted.lookUpIn([row], 11 * MIN)).toBe(0);
  lookedUp(restarted, 11 * MIN);
  restarted.unfollowed(false, 12 * MIN);
  restarted.heard(ENDED, true);
  expect(restarted.lookUpIn([row], 12 * MIN)).toBe(0);
  lookedUp(restarted, 12 * MIN);
  restarted.unfollowed(false, 13 * MIN);
  restarted.heard(ENDED, true);
  expect(restarted.lookUpIn([row], 13 * MIN)).toBeUndefined();
});

test("a question the runner has is still looked up when its subscription was cut off, and once more when it may be on its way", () => {
  const row = { id: "q", time: 0 };
  const cuts: ((watch: AskAIWatch) => void)[] = [
    watch => { watch.looking(); watch.looked("failed", MIN); },
    watch => { watch.opened(MIN); watch.heard(ENDED, true); },
  ];
  for (const cut of cuts) {
    const watch = new AskAIWatch();
    watch.opened(0);
    watch.heard(ENDED, true);
    watch.follows(MIN);
    cut(watch);
    watch.known();
    expect(watch.lookUpIn([row], 2 * MIN)).toBe(0);
  }
  // Its request ended long after the person had gone.
  const late = new AskAIWatch();
  late.opened(0);
  late.heard(ENDED, true);
  late.looking();
  late.looked("early", 20 * MIN);
  expect(late.lookUpIn([row], 20 * MIN)).toBe(0);
});

test("a stopped panel says so again under a new trouble, a start in between keeps the waits, and nobody answers while the runner is away", () => {
  const { watch, at } = unattended(() => AWAY, () => 0.5);
  expect(watch.back(at)).toBe(0);
  expect(watch.heard({ ...AWAY, message: "Another trouble." }, false).say).toBe("Another trouble.");
  expect(watch.next(at, false, () => 1).say).toBe("Another trouble. This panel no longer checks. Reopen Ask AI to check again.");
  const late = new AskAIWatch();
  late.opened(0);
  for (let n = 0; n < 4; n++) late.heard(GONE, true);
  late.heard({ state: "starting" }, true);
  expect(late.next(0, false, () => 0.5).wait).toBe(30_000);
  late.heard(AWAY, true);
  expect(late.lookUpIn([{ id: "q", time: 0 }], MIN)).toBeUndefined();
});

// A panel with one open question, against every sequence of three troubles, short or longer than the ten minutes.
// Nothing here is the panel's own rule: it asks when the class says so, and passes on what it hears.
test("no trouble leaves an open question without anybody asking about it", () => {
  const real = Math.random;
  Math.random = () => 0.5;
  type World = "ready" | "page" | "away" | "ended" | "starting" | "jobs fail" | "job gone from the stream"
    | "updates fail" | "ended, updates fail" | "ended, updates cut";
  const worlds: World[] = ["ready", "page", "away", "ended", "starting", "jobs fail", "job gone from the stream", "updates fail", "ended, updates fail", "ended, updates cut"];
  const steps = worlds.flatMap(world => [1, 11].map(minutes => ({ world, minutes })));
  const status = { ready: READY, page: GONE, away: AWAY, ended: ENDED, starting: { state: "starting", message: "Starting." }, "jobs fail": READY, "job gone from the stream": READY, "updates fail": READY, "ended, updates fail": ENDED, "ended, updates cut": ENDED };
  const wrong: string[] = [];
  let runs = 0, events = 0;
  // The request that carried the question: when the runner got it, and when the reply came, if at all; and whether the
  // first subscription broke off before either. Its end without a reply is the panel's three minutes.
  type Sent = { taken: number; replied: number; breaks: boolean };
  const run = (past: typeof steps, hidden: boolean, sent?: Sent) => {
    runs++;
    const watch = new AskAIWatch(), row = { id: "q", time: 0 };
    let now = 0, statusAt: number | undefined = 0, lineAt: number | undefined, first = true, seen = false, late = 0, bad = "";
    const total = past.reduce((sum, step) => sum + step.minutes, 0) * MIN;
    const at = (time: number): World => { let end = 0; for (const step of past) if (time < (end += step.minutes * MIN)) return step.world; return "ready"; };
    const answered = () => now >= total + MIN;
    let replyAt: number | undefined, breaksAt: number | undefined;
    const taken = () => now >= (sent?.taken ?? 0);
    const follow = () => { watch.follows(now); first = true; lineAt = now; };
    const until = (end: number) => {
      while (!seen) {
        const look = watch.lookUpIn([row], now), lookAt = look === undefined ? undefined : now + look;
        const due = Math.min(statusAt ?? Infinity, lineAt ?? Infinity, lookAt ?? Infinity, replyAt ?? Infinity, breaksAt ?? Infinity);
        if (due > end) break;
        now = due;
        if (++events > 20_000_000) throw new Error(`asks without a pause: ${JSON.stringify(past)}`);
        const world = at(now);
        const idle = now > 10 * MIN && past.every(step => step.world === "away" || step.world.startsWith("ended"));
        // The lines of a subscription that is open all along are no new requests.
        if (idle && now < total && lineAt !== due) late++;
        if (replyAt === due) {
          replyAt = undefined;
          const accepted = sent!.replied < Infinity;
          if (accepted) watch.known();
          watch.sent("q", now, !accepted);
        } else if (breaksAt === due) {
          lineAt = breaksAt = undefined;
          watch.unfollowed(true, now);
        } else if (statusAt === due && replyAt !== undefined) statusAt = now + 5_000; // one request at a time
        else if (statusAt === due) {
          watch.asks(now);
          watch.heard(status[world], true);
          const { wait } = world === "starting" ? { wait: 750 } : watch.next(now, hidden);
          statusAt = wait === undefined ? undefined : now + wait;
        } else if (lineAt === due) {
          if (world === "page" || world === "away" || world.endsWith(" fail")) { lineAt = undefined; watch.unfollowed(true, now); }
          else if (world === "job gone from the stream" || !taken()) { watch.updated(false, now); first = false; lineAt = now + 8_000; }
          else if (answered()) seen = true;
          else if (world === "ended, updates cut") { watch.updated(true, now); watch.known(); lineAt = undefined; watch.unfollowed(false, now); }
          else { watch.updated(first, now); if (first) watch.known(); first = false; lineAt = now + 8_000; }
        } else {
          lineAt = undefined;
          watch.looking();
          if (world === "page" || world === "away" || world === "jobs fail") watch.looked("failed", now);
          else if (!taken()) {
            if (watch.arriving(row, now)) watch.looked("early", now);
            else { watch.looked("done", now); seen = true; if (sent!.taken < Infinity) bad = "lost on its way"; }
          } else { watch.looked("done", now); if (answered()) seen = true; else follow(); }
        }
      }
      now = Math.max(now, end);
    };
    watch.opened(0);
    follow();
    if (sent) {
      watch.sending("q");
      replyAt = Math.min(sent.replied, 3 * MIN);
      if (sent.breaks) breaksAt = 500;
    }
    until(total + 15 * MIN);
    // Only a session's end, or a runner away from an empty desk, may need the person.
    const mayStop = past.some(step => step.world.startsWith("ended") || step.world === "away");
    if (!seen && !mayStop) bad = "stuck by itself";
    if (!seen) {
      if (watch.acted(now)) statusAt = now;
      until(now + 2 * MIN);
      if (!seen) bad = "stuck after a click";
    }
    if (late > 2 && !bad) bad = `asks ${late} times at an empty desk`;
    if (bad) wrong.push(`${bad}: ${JSON.stringify(past.map(step => `${step.world} ${step.minutes}`))} hidden ${hidden} ${JSON.stringify(sent)}`);
  };
  const requests: Sent[] = [{ taken: 1_000, replied: 1_000 }, { taken: 30_000, replied: 30_000 }, { taken: 1_000, replied: Infinity }, { taken: Infinity, replied: Infinity }]
    .flatMap(sent => [false, true].map(breaks => ({ ...sent, breaks })));
  try {
    for (const hidden of [false, true]) for (const a of steps) for (const b of steps) for (const sent of requests) run([a, b], hidden, sent);
    for (const hidden of [false, true]) for (const a of steps) for (const b of steps) for (const c of steps) run([a, b, c], hidden);
  } finally { Math.random = real; }
  expect(runs).toBe(2 * 20 ** 3 + 2 * 20 ** 2 * 8);
  expect(wrong.length + " " + wrong.slice(0, 4).join("\n")).toBe("0 ");
});
