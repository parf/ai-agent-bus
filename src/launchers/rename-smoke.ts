import { mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { join, resolve } from "node:path";
import { Bus, BusError, defaultName } from "../mcp/bus.ts";
import { guardedBuild, guardedPath, refusal } from "./bus-guard.ts";
import { hash } from "./sessions.ts";
import { rowsIn } from "./smoke-rows.ts";
import { startPush } from "../mcp/push.ts";

const { releaseIdle } = await import(process.env.AB_RENAME_IDENTITY_MODULE || "./identity.ts");

const root = resolve(import.meta.dir, "../../tmp/rename-smoke");
mkdirSync(root, { recursive: true });
const dir = mkdtempSync(join(root, "run-"));
if (!process.env.AGENT_BUS_ADDR) throw new Error("the rename smoke needs the address of its own scratch bus");
process.env.AB_TEST_BUS = process.env.AGENT_BUS_ADDR;
const wrong = refusal(process.env);
if (wrong) throw new Error(`test guard: ${wrong}`);
const build = guardedBuild(process.env.LAUNCHER_BUILD || import.meta.dir, join(dir, "guarded"));
process.env.PATH = `${build}:${guardedPath(process.env.PATH, join(dir, "guarded-commands"))}`; // by name too
process.env.AB_LAUNCHER = "old"; // what is tested here, whatever an ab-* script runs by default
const owner = new Bus();
const first = await owner.status();
const me = first.you;
// The launchers name sessions bare whatever realm the bus reports: give this
// daemon one that is not the host's, and move it once more before the resume,
// so a realm that crept into a name would show.
const setRealm = (realm: string) => owner.post("/configure", { name: "#bus", config: { realm } });
const realm = `rename-${process.pid}.test`, later = `later-${process.pid}.test`;
await setRealm(realm);
const peerName = `#rename-peer-${process.pid}@srv1`;
await owner.register({ name: peerName, kind: "agent", allow: ["*"] });
const peer = await owner.as(peerName);
const abort = new AbortController();
const serve = (async () => {
  while (!abort.signal.aborted) {
    const e = await peer.consume({ wait: "1s" }, abort.signal);
    if (e) await peer.send({ to: e.from, body: "launcher-answer", topic: e.topic, tag: e.tag });
  }
})().catch(e => { if (!abort.signal.aborted) throw e; });
let failures = 0;
const check = (label: string, pass: boolean) => { console.log(`${pass ? "ok" : "FAIL"} ${label}`); if (!pass) failures++; };
const until = async (ready: () => boolean, ms: number) => {
  const deadline = performance.now() + ms;
  while (!ready() && performance.now() < deadline) await Bun.sleep(10);
  return ready();
};
const readEvents = (file: string): { kind: string; data: any }[] => rowsIn(file);

// Keep partial output too: a descendant can hold a pipe open after its
// launcher exits. Neither collecting a diagnostic nor waiting for exit may
// turn the identity assertion into the outer wrapper's timeout.
function capture(stream: ReadableStream<Uint8Array>) {
  let text = "";
  const decoder = new TextDecoder();
  const done = (async () => {
    for await (const bytes of stream) text += decoder.decode(bytes, { stream: true });
    text += decoder.decode();
    return text;
  })();
  return {
    done,
    bounded: () => Promise.race([done, Bun.sleep(2_000).then(() => text + "\n(still open)")]),
  };
}

type Output = ReturnType<typeof capture>;
async function waitIdentity(proc: Pick<Bun.Subprocess, "pid" | "exitCode" | "exited" | "kill">,
  file: string, diagnostic: Output, output: Output, label: string) {
  // Exit without identity is failed startup, not something an extra sleep repairs.
  await until(() => readEvents(file).some(r => r.kind === "identity") || proc.exitCode !== null, 8_000);
  // Re-read after observing exit so its final append cannot be missed.
  const identity = readEvents(file).find(r => r.kind === "identity");
  check(`${label} launcher publishes its identity within 8s`, !!identity);
  if (!identity) {
    const signalGroup = (signal: NodeJS.Signals) => {
      try { process.kill(-proc.pid, signal); } catch (err) {
        if ((err as NodeJS.ErrnoException).code !== "ESRCH") throw err;
      }
    };
    signalGroup("SIGTERM");
    // Give the launcher's own cleanup time to stop its detached backend too.
    await Promise.race([proc.exited, Bun.sleep(4_000)]);
    signalGroup("SIGKILL"); // A TERM-ignoring child can retain the pipes after launcher exit.
    const code = await Promise.race([proc.exited, Bun.sleep(1_000).then(() => "still running")]);
    const [err, out] = await Promise.all([diagnostic.bounded(), output.bounded()]);
    console.log(`${label} launcher identity missing (exit ${code}); diagnostic:\n${err}\nstdout:\n${out}`);
  }
  return identity;
}

try {
  // Hold the old read until the replacement has actually received a 409.
  // This makes delayed daemon cancellation deterministic, regardless of load.
  const heldName = `#rename-held-${process.pid}@srv1`;
  await owner.register({ name: heldName, kind: "agent", allow: ["*"] });
  const held = await owner.as(heldName);
  const oldAbort = new AbortController();
  let oldEnded = false, busy = 0, ready = false;
  const oldRead = held.consume({ wait: "5s" }, oldAbort.signal).finally(() => { oldEnded = true; }).catch(() => null);
  const readerDeadline = performance.now() + 2_000;
  let heldCount = 0;
  while (performance.now() < readerDeadline) {
    heldCount = (await owner.ls()).find(r => r.name === heldName)?.readers ?? 0;
    if (heldCount === 1) break;
    await Bun.sleep(10);
  }
  check("rename fixture holds the old reader before replacement", heldCount === 1 && !oldEnded);
  const replacement = {
    name: heldName,
    consume: async (options: { wait: string }, signal: AbortSignal) => {
      try {
        const message = await held.consume({ ...options, wait: "50ms" }, signal);
        ready = true;
        return message;
      } catch (err) {
        if (err instanceof BusError && err.status === 409) busy++;
        throw err;
      }
    },
  } as unknown as Bus;
  const delivered: string[] = [], handoffLog: string[] = [];
  const push = startPush(replacement, async e => { delivered.push(e.message_id); }, s => handoffLog.push(s), undefined, 2_000);
  try {
    check("rename replacement encounters the still-held old read", await until(() => busy > 0, 1_000) && !oldEnded);
    oldAbort.abort();
    await oldRead;
    const resumed = await until(() => ready, 3_000);
    const sent: string[] = [];
    for (let i = 0; i < 3; i++) sent.push((await owner.send({ to: heldName, body: `after-rename-${i}` })).message_id);
    await until(() => delivered.length >= sent.length, 2_000);
    check("rename handoff resumes push and delivers all three messages exactly once",
      resumed && delivered.length === 3 && new Set(delivered).size === 3 && sent.every(id => delivered.includes(id)));
    if (!resumed || delivered.length !== 3) console.log(JSON.stringify({ heldName, busy, delivered, sent, handoffLog }));
  } finally {
    oldAbort.abort(); await oldRead;
    push.stop(); await push.done;
    await releaseIdle(owner, heldName);
  }
  const old = "#rename-cancelled@fixture";
  let attempts = 0;
  const cancelled = {
    unregister: async () => { if (++attempts === 1) throw new BusError(409, "reader still waiting"); },
    ls: async () => [{ name: old, readers: 0, queued: 0 }],
  } as unknown as Bus;
  check("rename releases its old address when cancellation ends between refusal and listing",
    await releaseIdle(cancelled, old) === `released ${old}` && attempts === 2);
  attempts = 0;
  const queued = {
    unregister: async () => { attempts++; throw new BusError(409, "queue is not empty"); },
    ls: async () => [{ name: old, readers: 0, queued: 1 }],
  } as unknown as Bus;
  check("rename immediately retains an old queued address",
    (await releaseIdle(queued, old)).startsWith(`kept ${old}:`) && attempts === 1);
  attempts = 0;
  const live = {
    unregister: async () => { attempts++; throw new BusError(409, "reader still waiting"); },
    ls: async () => [{ name: old, readers: 1, queued: 0 }],
  } as unknown as Bus;
  check("rename retains an old live reader after bounded cancellation retries",
    (await releaseIdle(live, old)).startsWith(`kept ${old}:`) && attempts === 26);
  for (const runtime of ["codex", "opencode"]) {
    const cwd = join(dir, runtime);
    mkdirSync(cwd);
    const executable = join(dir, runtime + "-fixture");
    writeFileSync(executable, `#!/bin/sh\nexec '${process.execPath}' '${resolve(import.meta.dir, "../mcp/launcher-runtime-fixture.ts")}' "$@"\n`, { mode: 0o700 });
    const events = join(dir, runtime + ".events");
    const state = join(dir, "state");
    const id = `${runtime}-session`;
    const title = `Renamed ${runtime} ${process.pid}`;
    const env = { ...process.env, AGENT_BUS_NAME: "", TEST_RUNTIME: runtime, TEST_PEER: peerName,
      TEST_EVENTS: events, TEST_TITLE: `Before ${runtime} ${process.pid}`, TEST_RENAME: title,
      TEST_SESSION_ID: id, TEST_TITLE_FILE: join(dir, runtime + ".title"), XDG_STATE_HOME: state, CODEX_BIN: executable, OPENCODE_BIN: executable,
    };
    const launcher = join(build, `ab-${runtime}`);
    const proc = Bun.spawn([launcher], { cwd, env, stdout: "pipe", stderr: "pipe", detached: true });
    const err = capture(proc.stderr);
    const output = capture(proc.stdout);
    const identity = await waitIdentity(proc, events, err, output, runtime);
    if (!identity) continue;
    const code = await proc.exited;
    const [diagnostic] = await Promise.all([err.bounded(), output.bounded()]);
    const rows = readEvents(events);
    const before = identity.data.name;
    const afterEvent = rows.find(r => r.kind === "after-rename");
    const renamedEvent = rows.find(r => r.kind === "renamed");
    check(`${runtime} publishes both rename results`, !!afterEvent && !!renamedEvent);
    if (!afterEvent || !renamedEvent) {
      console.log(diagnostic, JSON.stringify(rows));
      continue;
    }
    const after = afterEvent.data.name;
    const renamed = renamedEvent.data;
    if (code || renamed.isError) console.log(diagnostic, JSON.stringify(renamed));
    const expected = defaultName({ ...env, AGENT_BUS_REALM: "", AGENT_BUS_RUNTIME: runtime, AGENT_BUS_CWD: title });
    check(`${runtime} names its session bare, never in the bus realm`, !before.includes("@") && !after.includes("@"));
    check(`${runtime} concurrent rename claims one address`, rows.filter(r => r.kind === "renamed").length === 2 && rows.filter(r => r.kind === "renamed").every(r => !r.data.isError) && after === expected);
    check(`${runtime} reads the runtime title immediately on a no-argument repeat`, rows.some(r => r.kind === "rename-repeat" && !r.data.isError && JSON.stringify(r.data).includes(after)));
    check(`${runtime} refuses unauthenticated launcher control`, rows.some(r => r.kind === "control-denied" && r.data === 401));
    check(`${runtime} renames the actual runtime session`, rows.some(r => r.kind === "runtime-renamed" && r.data === title));
    check(`${runtime} rename updates the shared identity file`, after === expected && after !== before);
    check(`${runtime} receives replies on the renamed inbox`, after === expected && code === 0 && rows.some(r => r.kind === "rename-delivered" && r.data.includes("launcher-answer")));
    const records = await owner.ls();
    const oldRecord = records.find(r => r.name === before);
    if (oldRecord) console.log(JSON.stringify({ runtime, oldRecord, rename: rows.filter(r => r.kind === "renamed").map(r => r.data) }));
    check(`${runtime} rename removes its idle old address`, !oldRecord);
    check(`${runtime} renamed address remains owned by the launching account`, after === expected && records.some(r => r.name === expected && r.owner === me));
    const binding = JSON.parse(readFileSync(join(state, "agent-bus/sessions", `${hash(`${runtime}:${id}`)}.json`), "utf8"));
    check(`${runtime} rename saves the resumed session binding`, binding.name === after && binding.base === expected && after !== before);
    for (const suffix of ["", ".delivered", ".tui-ready"]) rmSync(events + suffix, { force: true });
    await setRealm(later);
    const resumed = Bun.spawn([launcher], { cwd, env: { ...env, TEST_RENAME: "" }, stdout: "pipe", stderr: "pipe", detached: true });
    const resumedErr = capture(resumed.stderr);
    const resumedOutput = capture(resumed.stdout);
    const resumedIdentity = await waitIdentity(resumed, events, resumedErr, resumedOutput, `${runtime} resumed`);
    if (!resumedIdentity) continue;
    const resumedCode = await resumed.exited;
    const [diagnostic2] = await Promise.all([resumedErr.bounded(), resumedOutput.bounded()]);
    const resumedRows = readEvents(events);
    if (resumedCode) console.log(diagnostic2);
    check(`${runtime} keeps its bound name when the bus realm changes`, resumedRows.some(r => r.kind === "identity" && r.data.name === after));
    await setRealm(realm);
    check(`${runtime} resumes the renamed address without creating a duplicate`, resumedCode === 0 && resumedRows.some(r => r.kind === "identity" && r.data.name === after && r.data.label === `${runtime} ${cwd}`));
  }
} finally {
  if (first.realm) await setRealm(first.realm);
  abort.abort(); await serve;
  rmSync(dir, { recursive: true, force: true });
}
process.exit(failures ? 1 : 0);
