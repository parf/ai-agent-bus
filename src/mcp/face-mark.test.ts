import { expect, spyOn, test } from "bun:test";
import { existsSync, mkdirSync, mkdtempSync, readFileSync, readdirSync, rmSync, statSync, symlinkSync, writeFileSync } from "node:fs";
import { dirname, join, resolve } from "node:path";
import { absence, alive, faceEvent, faceMarks, markFace, markFork, holders, evict, startTime, FACE_ABSENT_MS, type Absence } from "./face-mark.ts";

const scratch = () => mkdtempSync(join(resolve(import.meta.dir, "../../tmp"), "face-mark-"));

test("a face that is let go leaves no mark; a running one counts as live", () => {
  const dir = scratch();
  try {
    const unmark = markFace(join(dir, "bus-env.json"));
    expect(faceMarks(dir)).toEqual({ live: 1, lost: 0 });
    unmark();
    expect(faceMarks(dir)).toEqual({ live: 0, lost: 0 });
  } finally { rmSync(dir, { recursive: true, force: true }); }
});

test("a face that died on its own is reported once, and its mark stays", async () => {
  const dir = scratch();
  try {
    // A real process that is gone: its pid was ours to see and is now free.
    const child = Bun.spawn(["true"]);
    await child.exited;
    markFace(join(dir, "bus-env.json"), child.pid);
    writeFileSync(join(dir, "bus-env.json"), "{}"); // not a mark
    const live = markFace(join(dir, "bus-env.json"));
    expect(faceMarks(dir)).toEqual({ live: 1, lost: 1 });
    expect(existsSync(join(dir, `face-${child.pid}`))).toBe(true); // never removed here
    expect(faceMarks(dir)).toEqual({ live: 1, lost: 0 });
    live();
    expect(readdirSync(dir).sort()).toEqual(["bus-env.json", `face-${child.pid}`]); // the dead mark stays, reported once
  } finally { rmSync(dir, { recursive: true, force: true }); }
});

test("without a launcher session file there is nothing to mark", () => {
  expect(markFace(undefined)()).toBeUndefined();
});

test("a zombie face is dead, whatever kill(0) says", () => {
  expect(alive(process.pid, () => `${process.pid} (bun) Z 1 2 3`)).toBe(false);
  expect(alive(process.pid, () => `${process.pid} (x) Z) S 1 2 3`)).toBe(true); // a name with ") Z" in it: the state is after the last ")"
  expect(alive(process.pid, () => { throw new Error("no /proc"); })).toBe(true);
});

test("a lost face beside a live one is recovery, not a loss to act on", () => {
  expect(faceEvent(false, { live: 0, lost: 1 })).toBe("lost");
  expect(faceEvent(false, { live: 1, lost: 1 })).toBe("back"); // replaced inside one poll
  expect(faceEvent(true, { live: 1, lost: 0 })).toBe("back");
  expect(faceEvent(true, { live: 0, lost: 0 })).toBe("none");
  expect(faceEvent(false, { live: 1, lost: 0 })).toBe("none");
});

// A run directory as the launcher lays it out: <runs>/<claude-X>/bus-env.json
// plus a face-<pid> mark. Two launchers of one name sit side by side.
const run = (runs: string, dir: string, name: string) => {
  const d = join(runs, dir);
  mkdirSync(d, { recursive: true });
  writeFileSync(join(d, "bus-env.json"), JSON.stringify({ AGENT_BUS_NAME: name }));
  return join(d, "bus-env.json");
};

test("holders names a live face of the same name, here or in a sibling launcher, and not itself", () => {
  const runs = scratch();
  try {
    const mine = run(runs, "claude-A", "#x@h"), other = run(runs, "claude-B", "#x@h"), foreign = run(runs, "claude-C", "#y@h");
    const unmark = markFace(mine);
    expect(holders(mine, "#x@h")).toEqual({ pids: [], unverified: 0 }); // alone: nobody else holds it
    const child = Bun.spawn(["sleep", "30"]);
    try {
      markFaceAs(other, child.pid);
      markFaceAs(foreign, child.pid);
      expect(holders(mine, "#x@h")).toEqual({ pids: [child.pid], unverified: 0 });
      expect(holders(mine, "#z@h")).toEqual({ pids: [], unverified: 0 }); // another name is not this holder
    } finally { child.kill(); await_(child); }
    unmark();
  } finally { rmSync(runs, { recursive: true, force: true }); }
});

// The mark outlives its process and the pid is later reused. Signalling it
// would terminate somebody else (SIGUSR2's default action), so only a mark
// whose start time still matches is a face.
test("a recycled pid is never signalled", async () => {
  const runs = scratch();
  try {
    const mine = run(runs, "claude-A", "#x@h"), other = run(runs, "claude-B", "#x@h");
    const child = Bun.spawn(["sleep", "30"]);
    try {
      writeFileSync(join(runs, "claude-B", `face-${child.pid}`), "1"); // written by a face that is gone: wrong start time
      const found = holders(mine, "#x@h");
      expect(found).toEqual({ pids: [], unverified: 1 });
      expect(evict(found, mine, "#x@h")).toEqual([]);
      await Bun.sleep(50);
      expect(child.killed || child.exitCode !== null).toBe(false); // still running: nothing was sent
    } finally { child.kill(); }
  } finally { rmSync(runs, { recursive: true, force: true }); }
});

test("evict signals a verified holder", async () => {
  const runs = scratch();
  try {
    const mine = run(runs, "claude-A", "#x@h"), other = run(runs, "claude-B", "#x@h");
    const child = Bun.spawn(["sleep", "30"]);
    markFaceAs(other, child.pid);
    const found = holders(mine, "#x@h");
    expect(evict(found, mine, "#x@h", "SIGTERM")).toEqual([child.pid]);
    expect(await Promise.race([child.exited, Bun.sleep(2000).then(() => "alive")])).not.toBe("alive");
  } finally { rmSync(runs, { recursive: true, force: true }); }
});

// A fork's face is marked in its parent's directory and reads the name in its own session file.
const FORK_NAME = "fork-0a1b2c3d-1111-2222-3333-44445555666F.json";
test("a fork's face holds its own name and never its parent's", () => {
  const runs = scratch(), child = Bun.spawn(["sleep", "30"]), pid = child.pid;
  try {
    const mine = run(runs, "claude-A", "#x@h"), parent = run(runs, "claude-B", "#p@h"), dir = dirname(parent), own = join(dir, FORK_NAME), mark = join(dir, `fork-face-${pid}`);
    const held = () => [holders(mine, "#p@h"), holders(mine, "#f@h")];
    const none = { pids: [], unverified: 0 }, yes = { pids: [pid], unverified: 0 }, maybe = { pids: [], unverified: 1 };
    const unmark = markFace(parent, pid);
    expect(held()).toEqual([yes, none]);
    writeFileSync(own, JSON.stringify({ AGENT_BUS_NAME: "#f@h" }));
    const before = holders(mine, "#p@h");
    markFork(own, pid);
    expect(held()).toEqual([none, yes]);
    expect(evict(before, mine, "#p@h")).toEqual([]); // found as the parent, a fork by the time of the signal
    expect([readFileSync(mark, "utf8"), statSync(mark).mode & 0o777]).toEqual([`${startTime(pid)}\n${FORK_NAME}\n`, 0o600]);
    expect(readdirSync(dir).filter((x) => x.endsWith(".new"))).toEqual([]);
    writeFileSync(mark, `${startTime(pid)}\n${FORK_NAME}`);
    expect(held()).toEqual([none, yes]); // the last line feed is optional
    // Any other second mark says that this may be the parent's face, and signals nobody.
    writeFileSync(join(dir, FORK_NAME.toUpperCase()), JSON.stringify({ AGENT_BUS_NAME: "#f@h" }));
    writeFileSync(join(dir, "fork-x.json"), JSON.stringify({ AGENT_BUS_NAME: "#f@h" }));
    for (const bad of ["", `1\n${FORK_NAME}\n`, startTime(pid), `${startTime(pid)}\nfork-x.json`, `${startTime(pid)}\n../claude-B/${FORK_NAME}`, `${startTime(pid)}\n${FORK_NAME}\nmore\n`, `${startTime(pid)}\nbus-env.json\n`, `${startTime(pid)}\n${FORK_NAME.toUpperCase()}\n`]) {
      writeFileSync(mark, bad);
      expect(held()).toEqual([maybe, none]);
    }
    for (const to of ["nowhere", FORK_NAME]) {
      rmSync(mark);
      symlinkSync(join(dir, to), mark);
      expect(held()).toEqual([maybe, none]);
    }
    markFork(own, pid);
    expect(held()).toEqual([none, yes]);
    writeFileSync(own, "{");
    expect(held()).toEqual([maybe, none]);
    unmark();
    expect(readdirSync(dir).sort()).toEqual(["bus-env.json", FORK_NAME, FORK_NAME.toUpperCase(), "fork-x.json"].sort());
    expect(held()).toEqual([none, none]);
    // A fork that died leaves both marks; whoever gets its pid here is no fork.
    writeFileSync(mark, `1\n${FORK_NAME}\n`);
    markFace(parent, pid);
    expect(held()).toEqual([yes, none]);
  } finally { child.kill(); rmSync(runs, { recursive: true, force: true }); }
});

function markFaceAs(file: string, pid: number) {
  writeFileSync(join(dirname(file), `face-${pid}`), startTime(pid));
}
function await_(p: { kill: () => void }) { p.kill(); }

test("a session whose face never starts, or is let go without a trace, raises one alarm; a face that comes back clears it", () => {
  const s: Absence = { since: 1000, alarmed: false };
  // Never started: silent until the limit, then one alarm, never repeated.
  expect(absence(s, 0, 1000 + FACE_ABSENT_MS - 1)).toBe("none");
  expect(absence(s, 0, 1000 + FACE_ABSENT_MS)).toBe("alarm");
  expect(absence(s, 0, 1000 + 5 * FACE_ABSENT_MS)).toBe("none");
  // It starts after all: cleared once.
  expect(absence(s, 1, 200_000)).toBe("clear");
  expect(absence(s, 1, 201_000)).toBe("none");
  // Let go cleanly later (no lost mark): the clock runs from when one was last seen.
  expect(absence(s, 0, 210_000)).toBe("none");
  expect(absence(s, 0, 201_000 + FACE_ABSENT_MS - 1)).toBe("none");
  expect(absence(s, 0, 201_000 + FACE_ABSENT_MS)).toBe("alarm");
});

test("a face that was let go cleanly is silent to faceEvent, which is why absence watches the live count", () => {
  const dir = scratch();
  try {
    const unmark = markFace(join(dir, "bus-env.json"));
    const s: Absence = { since: 0, alarmed: false };
    expect(absence(s, faceMarks(dir).live, 1)).toBe("none");
    unmark();
    const marks = faceMarks(dir);
    expect(faceEvent(false, marks)).toBe("none");
    expect(absence(s, marks.live, 1 + FACE_ABSENT_MS)).toBe("alarm");
  } finally { rmSync(dir, { recursive: true, force: true }); }
});

test("a mark whose pid now belongs to another process is not a live face, so absence still alarms", () => {
  const dir = scratch();
  try {
    // This process is alive, but the mark says it started at another time: its pid was reused.
    const actual = startTime(process.pid);
    if (!actual) return; // no /proc: kill(0) alone is the answer, and a reused pid cannot be told
    writeFileSync(join(dir, `face-${process.pid}`), actual === "1" ? "2" : "1");
    const marks = faceMarks(dir);
    expect(marks).toEqual({ live: 0, lost: 0 });
    expect(absence({ since: 0, alarmed: false }, marks.live, FACE_ABSENT_MS)).toBe("alarm");
    // The same pid with its own start time is the live face.
    writeFileSync(join(dir, `face-${process.pid}`), actual);
    expect(faceMarks(dir)).toEqual({ live: 1, lost: 0 });
  } finally { rmSync(dir, { recursive: true, force: true }); }
});

test("a stale mark is never removed, so a new face rewriting it under the same pid keeps its mark", () => {
  const dir = scratch();
  try {
    const actual = startTime(process.pid);
    if (!actual) return;
    const mark = join(dir, `face-${process.pid}`);
    writeFileSync(mark, actual === "1" ? "2" : "1");
    // The new face writes its mark just after this watch read the stale one.
    const read = (path: string) => { const stale = readFileSync(path, "utf8"); writeFileSync(path, actual); return stale; };
    expect(faceMarks(dir, read)).toEqual({ live: 0, lost: 0 });
    expect(existsSync(mark)).toBe(true);
    expect(faceMarks(dir)).toEqual({ live: 1, lost: 0 });
  } finally { rmSync(dir, { recursive: true, force: true }); }
});

test("a dead face's mark is never removed, so a new face under the same pid keeps the mark it just wrote", () => {
  const dir = scratch();
  const actual = startTime(process.pid);
  if (!actual) { rmSync(dir, { recursive: true, force: true }); return; }
  const mark = join(dir, `face-${process.pid}`);
  writeFileSync(mark, actual === "1" ? "2" : "1");
  // The old face is gone when its pid is asked about; a new face then writes the mark at once.
  const kill = process.kill.bind(process);
  let injected = false;
  const spy = spyOn(process, "kill").mockImplementation(((pid: number, signal?: string | number) => {
    if (pid === process.pid && signal === 0 && !injected) {
      injected = true;
      writeFileSync(mark, actual);
      throw Object.assign(new Error("gone"), { code: "ESRCH" });
    }
    return kill(pid, signal);
  }) as typeof process.kill);
  try {
    expect(faceMarks(dir)).toEqual({ live: 0, lost: 1 });
    expect(injected).toBe(true);
    spy.mockRestore();
    expect(existsSync(mark)).toBe(true);
    expect(faceMarks(dir)).toEqual({ live: 1, lost: 0 });
  } finally { spy.mockRestore(); rmSync(dir, { recursive: true, force: true }); }
});
