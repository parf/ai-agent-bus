// Which face the shared checks run against: today's, server.ts, or with
// AB_FACE_PROGRAM=<agent-bus program> the light client's connector and backend.
import { chmodSync, existsSync, mkdirSync, mkdtempSync, readFileSync, readdirSync, rmSync, writeFileSync } from "node:fs";
import { connect } from "node:net";
import { dirname, join, resolve } from "node:path";
import { refusal } from "../launchers/bus-guard.ts";

const program = process.env.AB_FACE_PROGRAM;
export const LIGHT = !!program;

const TMP = resolve(import.meta.dir, "../../tmp");

/** How to start the face for a session with this environment, and what to do once it has gone. */
export function faceCommand(env: Record<string, string>): { command: string; args: string[]; env: Record<string, string>; end: () => unknown } {
  const wrong = refusal({ ...env, AB_TEST_BUS: env.AGENT_BUS_ADDR }, "a face");
  if (wrong) throw new Error(`test guard: ${wrong}`);
  if (!program) return { command: process.execPath, args: [join(import.meta.dir, "server.ts")], env, end: () => {} };
  // Without an address the client would look for a bus by itself, and find the live one.
  if (!env.AGENT_BUS_ADDR) throw new Error("a test session must name its own scratch bus");
  // The connector takes its session from the launcher's private file alone.
  mkdirSync(TMP, { recursive: true });
  const place = mkdtempSync(join(TMP, "lc-"));
  const { AGENT_BUS_SESSION_FILE: given, ...rest } = env;
  const file = given ?? join(place, "run", "bus-env.json");
  mkdirSync(dirname(file), { recursive: true });
  chmodSync(dirname(file), 0o700);
  const session = Object.fromEntries(Object.entries(rest).filter(([k]) => k.startsWith("AGENT_BUS_")));
  writeFileSync(file, JSON.stringify({ ...session, ...(given ? JSON.parse(readFileSync(given, "utf8")) : {}) }));
  for (const name of readdirSync(dirname(file))) {
    const path = join(dirname(file), name);
    if (name.endsWith(".json")) writeFileSync(path, JSON.stringify({ AGENT_BUS_ADDR: env.AGENT_BUS_ADDR, ...JSON.parse(readFileSync(path, "utf8")) }));
    chmodSync(path, 0o600);
  }
  const dir = join(place, "client");
  mkdirSync(dir, { mode: 0o700 });
  const passed: Record<string, string> = { PATH: env.PATH ?? "", AGENT_BUS_SESSION_FILE: file };
  if (env.CLAUDE_CODE_SESSION_ID) passed.CLAUDE_CODE_SESSION_ID = env.CLAUDE_CODE_SESSION_ID;
  return { command: program, args: ["connector", `--dir=${dir}`], env: passed, end: async () => { await stopBackend(dir); rmSync(place, { recursive: true, force: true }); } };
}

const own: { dir: string; pids: number[] }[] = [];

const answers = (socket: string) => new Promise<boolean>((done) => {
  const c = connect(socket, () => { c.destroy(); done(true); });
  c.on("error", () => done(false));
});

/** Ends the backend that serves this directory, which is one test's own, once its connector has gone. A process's
 *  title and arguments say nothing of the directory, so its own log names it, and its socket that it still runs. */
async function stopBackend(dir: string) {
  const mine = { dir, pids: [] as number[] };
  own.push(mine);
  for (let i = 0; await answers(join(dir, "client.sock")); i++) {
    if (i === 150) throw new Error(`the backend of ${dir} does not end`);
    const pid = Number(readFileSync(join(dir, "backend.log"), "utf8").match(/started: release \S+, pid (\d+)/)?.[1]);
    if (pid > 1) { if (!mine.pids.includes(pid)) mine.pids.push(pid); try { process.kill(pid, "SIGKILL"); } catch {} }
    await Bun.sleep(20);
  }
}

/** What the tests so far have left behind: backends that run, and directories. And how many backends there were. */
export function leftBehind(): { left: string[]; stopped: number } {
  const runs = (pid: number) => { try { process.kill(pid, 0); return true; } catch { return false; } };
  return { left: own.flatMap(({ dir, pids }) => [...pids.filter(runs).map((pid) => `backend ${pid} of ${dir}`), ...(existsSync(dir) ? [dir] : [])]),
    stopped: own.flatMap((o) => o.pids).length };
}

/** A wait counted from what the face does first. The light client reads two seconds after the client is ready, and
 *  gives a name that is still read elsewhere two more. */
export const settle = (ms: number) => Bun.sleep(ms + (LIGHT ? 4300 : 0));
/** Until what the runtime was just written is also in the session's state: Claude cannot act on it any sooner. */
export const noted = () => Bun.sleep(LIGHT ? 100 : 0);
