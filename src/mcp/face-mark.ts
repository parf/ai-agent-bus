// A launcher's MCP face runs under the runtime, not under the launcher, so the
// launcher cannot wait for it. Each face leaves a mark in the launcher's private
// run directory and removes it only when its runtime lets it go. A mark whose
// process is gone is a face that died on its own: the session has lost its bus
// tools, and the launcher says so and recovers
// (docs/06-launchers.md#runtime-isolation-and-recovery).
import { lstatSync, readFileSync, readdirSync, renameSync, rmSync, writeFileSync } from "node:fs";
import { basename, dirname, join } from "node:path";

const MARK = /^face-(\d+)$/;
const FORK_FILE = /^fork-[0-9a-fA-F]{8}(-[0-9a-fA-F]{4}){3}-[0-9a-fA-F]{12}\.json$/;
const forkMark = (dir: string, pid: number) => join(dir, `fork-face-${pid}`);

/** Marks this face as running; the returned function clears it on a let-go. */
export function markFace(sessionFile: string | undefined, pid = process.pid): () => void {
  if (!sessionFile) return () => {};
  const dir = dirname(sessionFile), mark = join(dir, `face-${pid}`);
  rmSync(forkMark(dir, pid), { force: true }); // of a fork that died under this pid
  // The process start time rides in the mark, so a pid the system has since
  // given to something else is told from the face that wrote it.
  writeFileSync(mark, startTime(pid), { mode: 0o600 });
  // This order: a fork without its second mark would pass for its parent.
  return () => { rmSync(mark, { force: true }); rmSync(forkMark(dir, pid), { force: true }); };
}

/** Marks this face as a fork, which reads the name in `forkFile` and no longer its parent's. The mark is there
 *  whole or not at all, and has to be there before the fork reads. */
export function markFork(forkFile: string, pid = process.pid): void {
  const mark = forkMark(dirname(forkFile), pid);
  writeFileSync(`${mark}.new`, `${startTime(pid)}\n${basename(forkFile)}\n`, { mode: 0o600 });
  renameSync(`${mark}.new`, mark);
}

// A zombie still answers kill(0) until its runtime reaps it, so its state is
// asked too: "Z" is a face that has already died.
export function alive(pid: number, stat = (p: number) => readFileSync(`/proc/${p}/stat`, "utf8")): boolean {
  try { process.kill(pid, 0); }
  catch (e: any) { if (e.code !== "EPERM") return false; }
  let line: string;
  try { line = stat(pid); } catch { return true; } // no /proc: kill(0) is the answer
  return line[line.lastIndexOf(")") + 2] !== "Z"; // the state follows the name
}

/** What a watch of the marks means for the launcher. A lost face with a live
 *  one beside it was already replaced, so it is recovery, not a loss to act
 *  on: acting would reload the healthy replacement. */
export function faceEvent(down: boolean, marks: { live: number; lost: number }): "lost" | "back" | "none" {
  if (marks.lost && !marks.live) return "lost";
  if ((down || marks.lost) && marks.live) return "back";
  return "none";
}

/** How long a session may run with no live face before the launcher raises the alarm (J105). */
export const FACE_ABSENT_MS = 20_000;
export type Absence = { since: number; alarmed: boolean };

/** A face that never started, or one its runtime let go while the session lives, leaves no lost mark: Claude
 *  can skip or stop a plugin server on its own and never start it again. So the live count is watched too:
 *  none for FACE_ABSENT_MS, from the start or since one was last seen, is an alarm, said once; a face that
 *  comes back clears it. */
export function absence(state: Absence, live: number, now: number, limit = FACE_ABSENT_MS): "alarm" | "clear" | "none" {
  if (live > 0) {
    state.since = now;
    if (!state.alarmed) return "none";
    state.alarmed = false;
    return "clear";
  }
  if (state.alarmed || now - state.since < limit) return "none";
  state.alarmed = true;
  return "alarm";
}

const reported = new Map<string, Set<string>>();

/** Faces still running, and faces that died without being let go. A mark is
 *  never removed here: between this read and a removal a new face under the
 *  same pid may write its own, and removing that would hide a live face. So a
 *  dead face is reported once through `seen`, keyed by its pid and start time,
 *  and its mark stays until the face rewrites it or the launcher's run
 *  directory goes. A pid that is alive but started at another time than its
 *  mark says was reused: that face is neither live nor reported, and the
 *  absence watch reports the gap. */
export function faceMarks(runDir: string, read = (path: string) => readFileSync(path, "utf8"),
  seen = reported.get(runDir) ?? reported.set(runDir, new Set()).get(runDir)!): { live: number; lost: number } {
  let live = 0, lost = 0;
  let names: string[] = [];
  try { names = readdirSync(runDir); } catch { return { live, lost }; }
  for (const name of names) {
    const pid = Number(name.match(MARK)?.[1] ?? 0);
    if (!pid) continue;
    // Read before asking about the pid, so a dead verdict belongs to the face this mark named.
    let written: string;
    try { written = read(join(runDir, name)).trim(); } catch { continue; } // let go meanwhile
    if (alive(pid)) {
      if (written === startTime(pid)) live++;
      continue;
    }
    const key = `${pid}:${written}`;
    if (seen.has(key)) continue;
    seen.add(key);
    lost++;
  }
  return { live, lost };
}

/** Field 22 of /proc/<pid>/stat, or "" where there is no /proc. */
export function startTime(pid: number, stat = (p: number) => readFileSync(`/proc/${p}/stat`, "utf8")): string {
  try { const line = stat(pid); return line.slice(line.lastIndexOf(")") + 2).split(" ")[19] ?? ""; } catch { return ""; }
}

const nameIn = (file: string): string | undefined => JSON.parse(readFileSync(file, "utf8")).AGENT_BUS_NAME;

/** What a fork's mark says, or undefined when there is no such entry: only that makes a face its parent's. A link,
 *  wherever it leads, is an entry. One that cannot be read says nothing. */
function forkText(mark: string): string | undefined {
  try { if (!lstatSync(mark).isFile()) return ""; }
  catch (e: any) { return e.code === "ENOENT" ? undefined : ""; }
  try { return readFileSync(mark, "utf8"); } catch { return ""; }
}

/** Whether the face marked as `pid` in `dir` reads `name`: "yes" is safe to signal, "maybe" is a live mark that
 *  cannot be matched. A fork's own session file says what it reads, any other face's is bus-env.json. */
function reads(dir: string, pid: number, name: string): "yes" | "maybe" | "no" {
  let written: string, parent: string | undefined;
  try {
    if (!alive(pid)) return "no";
    written = readFileSync(join(dir, `face-${pid}`), "utf8").trim();
    parent = nameIn(join(dir, "bus-env.json"));
  } catch { return "no"; } // let go meanwhile
  const fork = forkText(forkMark(dir, pid));
  let own = parent;
  if (fork !== undefined) {
    const [started, file, ...more] = fork.replace(/\n$/, "").split("\n");
    try {
      if (started !== written || !FORK_FILE.test(file ?? "") || more.length) throw new Error("not a fork's mark");
      own = nameIn(join(dir, file!));
    } catch { return parent === name ? "maybe" : "no"; }
  }
  if (own !== name) return "no";
  return written && written === startTime(pid) ? "yes" : "maybe";
}

/** The faces marked in this launcher's run directory and in any sibling
 *  launcher's: they sit side by side in one private state directory. */
function* marked(sessionFile: string | undefined, self: number): Generator<{ dir: string; pid: number }> {
  if (!sessionFile) return;
  const runs = dirname(dirname(sessionFile));
  const list = (dir: string) => { try { return readdirSync(dir); } catch { return []; } };
  for (const d of list(runs)) for (const m of list(join(runs, d))) {
    const pid = Number(m.match(MARK)?.[1] ?? 0);
    if (pid && pid !== self) yield { dir: join(runs, d), pid };
  }
}

export type Holders = { pids: number[]; unverified: number };

/** The live faces, other than this one, that read `name`. `pids` are faces whose
 *  mark still matches the process (safe to signal); `unverified` are live marks
 *  that cannot be matched, which are named but never signalled. */
export function holders(sessionFile: string | undefined, name: string, self = process.pid): Holders {
  const out: Holders = { pids: [], unverified: 0 };
  for (const { dir, pid } of marked(sessionFile, self)) {
    const says = reads(dir, pid, name);
    if (says === "yes") out.pids.push(pid);
    else if (says === "maybe") out.unverified++;
  }
  return out;
}

/** Tells every verified holder to let go. Each face's name and process are
 *  checked again just before its signal, so one that went away or changed its
 *  name in between is not signalled. */
export function evict(found: Holders, sessionFile: string | undefined, name: string, signal: NodeJS.Signals = "SIGUSR2"): number[] {
  const sent: number[] = [];
  for (const { dir, pid } of marked(sessionFile, process.pid)) {
    if (!found.pids.includes(pid) || reads(dir, pid, name) !== "yes") continue;
    try { process.kill(pid, signal); sent.push(pid); } catch { /* gone */ }
  }
  return sent;
}
