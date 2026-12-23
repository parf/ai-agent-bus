// The new launcher's half of `--take-over` (docs/06-launchers.md#one-live-session-per-name): it asks the launcher
// that holds the name, which passes its lock on, lets go and then answers. The other half is Bindings.pass and the
// launcher's /take-over. Two files carry the question and a launcher in any language answers the same way:
// `launcher` in its run directory says which process it is, bus-env.json there how to reach it.
import { existsSync, readFileSync, readdirSync } from "node:fs";
import { request } from "node:http";
import { join } from "node:path";
import { startTime } from "../mcp/face-mark.ts";
import type { Bindings } from "./sessions.ts";
import { writeState } from "./state.ts";

/** How long a new launcher waits for the old one's answer. */
export const TAKE_OVER_MS = 5_000;
export const nameLock = (name: string) => `bus:${name}`;
export const offerLock = (name: string) => `take-over:${name}`;

const mark = (pid: number) => `${pid} ${startTime(pid)}\n`;
/** Says in the run directory which process this launcher is. */
export function markLauncher(runDir: string): void {
  writeState(join(runDir, "launcher"), mark(process.pid));
}

/** Takes the lock on a name, from the running launcher that holds it if there is one. Throws in words, with nothing
 *  changed, when that launcher refuses or does not answer. Answers the pid it took the name from. */
export async function takeOverName(bindings: Bindings, name: string, waitMs = TAKE_OVER_MS): Promise<number | undefined> {
  const key = nameLock(name), offer = offerLock(name);
  const free = () => { if (!bindings.lock(key)) return false; loseOrphans(join(bindings.dir, "runs"), name); return true; };
  if (free()) return undefined; // nobody's, or its launcher crashed
  if (!bindings.lock(offer)) throw new Error(`another session is taking ${name} over right now; try again`);
  const pid = bindings.holder(key);
  let why: string;
  try { why = pid ? await ask(join(bindings.dir, "runs"), pid, name, waitMs) : `${name} is changing hands right now; try again`; }
  catch (e) { bindings.unlock(offer); throw e; }
  // The lock itself says who has the name, not the answer: a yes can come too late or be lost.
  if (bindings.settle(key, offer)) return pid;
  if (free()) return undefined; // the holder ended meanwhile
  throw new Error(`${why}; ${name} was not taken over`);
}

// A crashed launcher can leave its runtime running, and nobody tells that session: its files say it from here on, so
// that no later face of it, after an MCP reconnect, reads or takes back the name. A live launcher's are its own.
function loseOrphans(runs: string, name: string): void {
  for (const dir of existsSync(runs) ? readdirSync(runs).map(d => join(runs, d)) : []) {
    try {
      const [pid = 0, started = ""] = readFileSync(join(dir, "launcher"), "utf8").trim().split(" ");
      if (startTime(Number(pid)) === started) continue;
      for (const file of readdirSync(dir).filter(f => /^(bus-env|fork-.*)\.json$/.test(f)).map(f => join(dir, f))) {
        const env = JSON.parse(readFileSync(file, "utf8"));
        if (env.AGENT_BUS_NAME === name) writeState(file, JSON.stringify({ ...env, AGENT_BUS_LOST: "1" }));
      }
    } catch { /* no launcher's directory, or it is being removed */ }
  }
}

// The answer in words; never throws for what the other launcher says or fails to say.
async function ask(runs: string, pid: number, name: string, waitMs: number): Promise<string> {
  const dir = readdirSync(runs).map(d => join(runs, d)).find(d => {
    try { return readFileSync(join(d, "launcher"), "utf8") === mark(pid); } catch { return false; }
  });
  if (!dir) return `the session that holds it (launcher pid ${pid}) was started by a version that cannot hand it over; end it first`;
  let env: Record<string, string>;
  try { env = JSON.parse(readFileSync(join(dir, "bus-env.json"), "utf8")); } catch { env = {}; }
  if (!env.AGENT_BUS_CONTROL_ADDR) return `the session that holds it (launcher pid ${pid}) is still starting; try again`;
  return await new Promise<string>(done => {
    const silent = `the session that holds it (launcher pid ${pid}) does not answer; continue it or end it`;
    // Straight to that launcher's own address, whatever the environment says about others.
    const req = request(`${env.AGENT_BUS_CONTROL_ADDR}/take-over`, { method: "POST", headers: { authorization: `Bearer ${env.AGENT_BUS_CONTROL_TOKEN}` } }, res => {
      let said = "";
      res.setEncoding("utf8").on("data", d => { said += d; }).on("end", () => finish(said || silent)).on("error", () => finish(silent));
    });
    const timer = setTimeout(() => finish(silent), waitMs);
    const finish = (text: string) => { clearTimeout(timer); req.destroy(); done(text); };
    req.on("error", () => finish(silent));
    req.end(JSON.stringify({ name }));
  });
}
