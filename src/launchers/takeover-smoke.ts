// `--take-over` between running launchers (docs/06-launchers.md#one-live-session-per-name, J254): the name moves
// without ever being free, and a session that lost it never takes it back by itself. The bus, the launchers and the
// faces are real; Claude is mcp/takeover-runtime-fixture.ts.
import { appendFileSync, existsSync, mkdirSync, readFileSync, readdirSync, rmSync, writeFileSync } from "node:fs";
import { userInfo } from "node:os";
import { join, resolve } from "node:path";
import { Bus } from "../mcp/bus.ts";
import { Bindings, hash } from "./sessions.ts";
import { rowsIn } from "./smoke-rows.ts";

const until = async (ready: () => boolean | Promise<boolean>, ms = 15_000) => {
  for (const end = performance.now() + ms; performance.now() < end; await Bun.sleep(25)) if (await ready()) return true;
  return false;
};

/** Runs every scenario beside the caller's own checks; the answer reports them. */
export async function takeOvers(launcher: string, cwd: string, env: NodeJS.ProcessEnv, dir: string, processes: ReturnType<typeof Bun.spawn>[]): Promise<(check: (label: string, pass: boolean) => void) => void> {
  // Elsewhere a face cannot be matched to its mark, and a running session is not taken over (docs/06-launchers.md).
  if (process.platform !== "linux") return () => console.log("NOT TESTED: --take-over between running sessions, on Linux only");
  const owner = new Bus(), results: [string, boolean][] = [], root = join(dir, "takeover");
  mkdirSync(root);
  const claude = join(root, "claude");
  writeFileSync(claude, `#!/bin/sh\nulimit -c 0\nexec '${process.execPath}' '${resolve(import.meta.dir, "../mcp/takeover-runtime-fixture.ts")}' "$@"\n`, { mode: 0o700 });

  // One scenario: its own bus name and state directory, and its own bus where it needs one.
  const world = (scenario: string, own: { owner?: Bus; env?: NodeJS.ProcessEnv } = {}) => {
    const name = `#claude/taken-${scenario}-${process.pid}`, home = join(root, scenario), state = join(home, "agent-bus/sessions");
    mkdirSync(home);
    const check = (label: string, pass: boolean) => { results.push([`--take-over: ${label}`, pass]); if (!pass) console.log(`--take-over ${scenario}: failed: ${label}`); };
    const record = async (of = name) => (await (own.owner ?? owner).ls()).find(r => r.name === of);
    const lock = (of = name) => join(state, `${hash(`bus:${of}`)}.lock`);
    const holders = (of = name) => { try { return readdirSync(lock(of)).map(f => Number(readFileSync(join(lock(of), f), "utf8"))); } catch { return []; } };
    const start = (who: string, args: string[] = [], more: NodeJS.ProcessEnv = {}, claudeHome = who) => {
      const events = join(home, `${who}.events`), config = join(home, `${claudeHome}-home`);
      mkdirSync(config, { recursive: true });
      let output = "";
      const proc = Bun.spawn([launcher, ...args], { cwd, env: { ...env, ...own.env, AGENT_BUS_NAME: name, CLAUDE_BIN: claude, CLAUDE_CONFIG_DIR: config, XDG_STATE_HOME: home, TEST_EVENTS: events,
        TERM: "xterm-256color", KITTY_WINDOW_ID: "", KONSOLE_DBUS_SERVICE: "", TMUX: "", ...more }, terminal: { cols: 400, rows: 50, data(_t, data) { output += Buffer.from(data).toString(); } } });
      processes.push(proc);
      const rows = (kind: string) => rowsIn(events).filter(r => r.kind === kind).map(r => r.data);
      const first = (kind: string, text = "") => rowsIn(events).find(r => r.kind === kind && JSON.stringify(r.data).includes(text))?.at as number | undefined;
      let orders = 0;
      const session = {
        proc, rows, first, output: () => output, id: () => rows("started")[0]?.id as string | undefined,
        started: () => until(() => rows("started").length > 0),
        // Read by its own face: a message comes through to this session.
        hears: async (text: string, of = name) => { await (own.owner ?? owner).send({ to: of, body: text }); return until(() => rows("shown").some(s => s.includes(text)), 8_000); },
        do: async (...order: string[]) => {
          const n = orders++;
          appendFileSync(`${events}.do`, JSON.stringify([session.id(), ...order]) + "\n");
          await until(() => rows("done").some(d => d.n === n) || order[0] === "exit" && proc.exitCode !== null, 12_000);
          return String(rows("done").find(d => d.n === n)?.said ?? "no answer");
        },
        end: async () => { proc.kill("SIGTERM"); const code = await proc.exited; proc.terminal?.close(); return code; },
      };
      return session;
    };
    const saved = (id = "") => { try { return JSON.parse(readFileSync(join(state, `${hash(`claude:${id}`)}.json`), "utf8")).name as string; } catch { return undefined; } };
    const runs = () => readdirSync(join(state, "runs")).map(d => join(state, "runs", d));
    return { name, state, home, check, record, lock, holders, start, saved, runs };
  };
  const taken = (name: string) => `${name} was taken over by another session (--take-over); this one no longer receives under that name`;

  const moves = async () => {
    const w = world("moves"), { name, check } = w;
    // The loser was itself started with --take-over, and would restart after a crash.
    const old = w.start("old", ["--take-over", "--restart=1"]);
    check("a name nobody holds is simply taken", await old.started() && await old.hears("to the first"));
    // A third launcher's claim, all the time while the name moves.
    const third = new Bindings(w.state, "claude");
    let stop = false, tries = 0, won = 0;
    const claims = (async () => { while (!stop) { for (let i = 0; i < 20; i++) { tries++; if (third.lock(`bus:${name}`)) { won++; return; } } await Bun.sleep(0); } })();
    const next = w.start("next", ["--take-over"]);
    const got = await next.started() && await next.hears("to the second");
    check("a running session's name goes to the new one, which receives its messages", got && next.rows("started")[0].name === name);
    if (!got) console.log(next.output());
    const nextPid = w.holders();
    check("the name's lock has the new launcher alone in it", nextPid.length === 1 && nextPid[0] === next.proc.pid);
    check("the old session goes on in its own conversation and its screen says that it lost the name",
      old.proc.exitCode === null && next.id() !== old.id() && old.output().includes(taken(name)) && old.output().includes("🔇"));
    check("the old session's Claude is told once", await until(() => old.rows("shown").some(s => s.includes(taken(name)))) && old.rows("shown").filter(s => s.includes("taken over")).length === 1);
    check("the old session is told before the new one's Claude starts", old.first("shown", "taken over")! < next.first("begins")!);
    check("the old session's tools say it", (await old.do("tool", "ab_ls")).startsWith(`error: Error: ${taken(name)}`) || (await old.do("tool", "ab_ls")).includes(taken(name)));
    check("the binding moved with the name", w.saved(old.id()) === undefined && w.saved(next.id()) === name);

    // Nothing the loser does by itself takes the name back.
    const kept = async (text: string) => w.holders().join() === String(next.proc.pid) && await next.hears(text) && !old.rows("shown").some(s => s.includes(text));
    const reset = await old.do("tool", "ab_reset"), renamed = await old.do("tool", "ab_rename", JSON.stringify({ name: "elsewhere" }));
    check("the old session's ab_reset and ab_rename are refused in words", reset.startsWith("error") && reset.includes("taken over") && renamed.startsWith("error") && renamed.includes("taken over") && await kept("after the reset"));
    const session = JSON.parse(readFileSync(join(w.runs().find(d => readFileSync(join(d, "launcher"), "utf8").startsWith(`${old.proc.pid} `))!, "bus-env.json"), "utf8"));
    const direct = await Promise.all([["rename", { name: "elsewhere" }], ["fork", { id: crypto.randomUUID() }], ["reset", { name, proof: session.AGENT_BUS_RESET_PROOF }]].map(async ([path, body]) => {
      const r = await fetch(`${session.AGENT_BUS_CONTROL_ADDR}/${path}`, { method: "POST", headers: { authorization: `Bearer ${session.AGENT_BUS_CONTROL_TOKEN}` }, body: JSON.stringify(body) });
      return !r.ok && (await r.text()).includes(taken(name));
    }));
    check("the old launcher itself refuses a rename, a fork and a reset", direct.every(Boolean));
    await old.do("reconnect");
    const again = await old.do("tool", "ab_ls");
    check("a new bus client of the old session, with --take-over still in its environment, knows that the name is lost",
      old.rows("started")[0].takeover === "1" && again.startsWith("error") && again.includes(taken(name)) && await kept("after the reconnect"));
    await old.do("exit", "9");
    const code = await Promise.race([old.proc.exited, Bun.sleep(8_000)]);
    check("the old session does not restart after a crash, and says how to resume its conversation",
      code === 9 && old.rows("started").length === 1 && old.output().includes("not restarting") && old.output().includes(`--resume ${old.id()}`));
    stop = true; await claims; third.close();
    check("a third launcher that tried all the time never got the name", tries > 1000 && won === 0);
    check("the old launcher's end leaves the new one's lock, record and binding", await kept("after the old one ended") && !!(await w.record())?.readers && w.saved(next.id()) === name);

    // The old conversation comes back under another name while nobody reads the taken one.
    await next.do("disconnect");
    await until(async () => !(await w.record())?.readers);
    const other = `${name}-other`, back = w.start("back", ["--resume", old.id()!], { AGENT_BUS_NAME: other }, "old");
    check("the old conversation resumes under another name, and the new session's record stays", await back.started() && back.id() === old.id() && back.rows("started")[0].name === other && !!await w.record());
    await next.do("reconnect");
    check("the new session goes on reading", await kept("after the resume"));
    await back.end();

    // A session that took the name can lose it again.
    const last = w.start("last", ["--take-over"]);
    check("a name that was taken over can be taken over again", await last.started() && await last.hears("to the last") && next.output().includes(taken(name)) && w.holders().join() === String(last.proc.pid));
    await next.end();
    check("a normal end of the old launcher leaves the new one alone too", w.holders().join() === String(last.proc.pid) && await last.hears("after a normal end"));
    await last.end();
    check("the new launcher's end frees the name", !existsSync(w.lock()) && !readdirSync(w.state).some(f => f.includes(".lock")));
  };

  const refused = async () => {
    const w = world("refused"), { name, check } = w;
    const old = w.start("old");
    await old.started();
    const plain = w.start("plain");
    check("a second launcher without it does not get the name", await plain.proc.exited === 1 && plain.output().includes(`${name} is already live`) && !plain.rows("started").length);
    const unable = join(w.home, "claude");
    writeFileSync(unable, "#!/bin/sh\necho no plugin today >&2\nexit 1\n", { mode: 0o700 });
    const early = w.start("early", ["--take-over"], { CLAUDE_BIN: unable });
    check("a start that fails on Claude's plugin leaves the name where it was", await early.proc.exited === 1 && early.output().includes("no plugin today") && !early.output().includes("already taken")
      && w.holders().join() === String(old.proc.pid) && await old.hears("after the early failure"));
    const ordinary = w.start("ordinary", [], { CLAUDE_BIN: unable });
    check("a start without it is refused by the live name, before Claude's plugin is looked at", await ordinary.proc.exited === 1 && ordinary.output().includes(`${name} is already live`) && !ordinary.output().includes("no plugin today"));
    const run = w.runs().find(d => readFileSync(join(d, "launcher"), "utf8").startsWith(`${old.proc.pid} `))!, mark = readFileSync(join(run, "launcher"), "utf8");
    rmSync(join(run, "launcher"));
    const before = w.start("before", ["--take-over"]);
    check("a session of a launcher that cannot hand its name over is refused in words", await before.proc.exited === 1 && before.output().includes("was started by a version that cannot hand it over") && !before.output().includes("already taken") && !before.rows("started").length);
    writeFileSync(join(run, "launcher"), mark);
    process.kill(old.proc.pid, "SIGSTOP");
    let waited = 0, silent: ReturnType<typeof w.start>;
    try {
      const from = performance.now();
      silent = w.start("silent", ["--take-over"]);
      await silent.proc.exited;
      waited = performance.now() - from;
      check("a stopped launcher is not waited for longer than some seconds, and is named", silent.proc.exitCode === 1 && waited > 4_000 && waited < 9_000
        && silent.output().includes(`launcher pid ${old.proc.pid}) does not answer; continue it or end it`) && !silent.rows("started").length);
      check("the stopped launcher still holds the name", w.holders().join() === String(old.proc.pid));
    } finally { process.kill(old.proc.pid, "SIGCONT"); }
    await Bun.sleep(1_000); // the late question is answered now, to nobody
    check("a launcher woken after that keeps its name and its binding", !old.output().includes("taken over") && w.holders().join() === String(old.proc.pid) && w.saved(old.id()) === name && await old.hears("after the stop")
      && (await old.do("tool", "ab_ls")).startsWith("ok"));
    // Two at the same instant.
    const pair = [w.start("one", ["--take-over"]), w.start("two", ["--take-over"])];
    await until(() => pair.every(s => s.rows("started").length || s.proc.exitCode !== null));
    const live = pair.filter(s => s.proc.exitCode === null && !s.output().includes("taken over"));
    check("of two that take over at once one gets the name and the other is told", live.length === 1 && w.holders().join() === String(live[0]!.proc.pid) && await live[0]!.hears("to the winner")
      && pair.filter(s => s !== live[0]).every(s => /try again|taken over/.test(s.output())));
    if (live.length !== 1) console.log(pair.map(s => s.output()).join("\n---\n"));
    await Promise.all([old, ...pair].map(s => s.proc.exitCode === null ? s.end() : undefined));
  };

  const crashed = async () => {
    const w = world("crashed"), { name, check } = w;
    // Its Claude outlives it, as one in a detached terminal does: in a session of its own, the closing terminal does not end it.
    const survivor = join(w.home, "claude");
    writeFileSync(survivor, `#!/bin/sh\nexec setsid '${claude}' "$@"\n`, { mode: 0o700 });
    const old = w.start("old", ["--take-over"], { CLAUDE_BIN: survivor });
    await old.started();
    await old.hears("before the crash");
    const orphan = rowsIn(join(w.home, "old.events")).find(r => r.kind === "started").pid as number;
    old.proc.kill("SIGKILL"); // its Claude and face live on
    await old.proc.exited;
    check("the crashed launcher's session goes on reading", await old.hears("to the orphan"));
    const next = w.start("next", ["--take-over"]);
    // Until it is told, the orphan still reads, and a message then is its own.
    check("a crashed launcher's name is taken without asking, and its orphaned bus client lets go", await next.started() && await until(() => old.rows("shown").some(s => s.includes(taken(name)))) && await next.hears("after the crash")
      && w.holders().join() === String(next.proc.pid) && !old.rows("shown").some(s => s.includes("after the crash")));
    await old.do("reconnect");
    const again = await old.do("tool", "ab_ls");
    await next.do("disconnect"); // while nobody reads the name, too
    await next.do("reconnect");
    check("nor does the orphaned session take the name back with a new bus client", again.includes(taken(name)) && (await old.do("tool", "ab_ls")).includes(taken(name)) && await next.hears("after the orphan's reconnect")
      && !old.rows("shown").some(s => s.includes("after the orphan")));
    try { process.kill(orphan, "SIGKILL"); } catch { /* gone */ }
    await next.end();
  };

  const forked = async () => {
    const w = world("forked"), { name, check } = w, job = `${name}.job`;
    const old = w.start("old");
    await old.started();
    const forkId = crypto.randomUUID();
    await old.do("fork", forkId);
    await until(async () => !!(await w.record(job))?.readers);
    const dir = w.runs().find(d => readFileSync(join(d, "launcher"), "utf8").startsWith(`${old.proc.pid} `))!;
    const [parent, fork] = ["bus-env.json", `fork-${forkId}.json`].map(f => JSON.parse(readFileSync(join(dir, f), "utf8")));
    const reset = async (body: unknown) => {
      const r = await fetch(`${parent.AGENT_BUS_CONTROL_ADDR}/reset`, { method: "POST", headers: { authorization: `Bearer ${parent.AGENT_BUS_CONTROL_TOKEN}` }, body: JSON.stringify(body) });
      return `${r.status} ${await r.text()}`;
    };
    const no = "409 only the session itself may reset it";
    check("a fork cannot reset its parent, not even under the parent's name", (await old.do("fork-tool", "ab_reset")).includes("only the session itself") && await reset({ name: job, proof: fork.AGENT_BUS_RESET_PROOF }) === no
      && await reset({ name, proof: fork.AGENT_BUS_RESET_PROOF }) === no && await reset({ name, proof: parent.AGENT_BUS_TOKEN }) === no && await reset({ name, proof: "" }) === no);
    const next = w.start("next", ["--take-over"], { AGENT_BUS_NAME: job });
    check("a fork's own name can be taken over from it", await next.started() && await next.hears("to the fork's taker", job) && w.holders(job).join() === String(next.proc.pid));
    check("the fork's binding went with its name", w.saved(`${old.id()}+${forkId}`) === undefined);
    check("the fork is told, and its parent keeps its own name", (await old.do("fork-tool", "ab_ls")).includes(taken(job)) && (await old.do("tool", "ab_ls")).startsWith("ok") && await old.hears("still to the parent")
      && !old.output().includes(taken(name)));
    await old.end();
    check("the parent's end leaves the fork's taker alone", w.holders(job).join() === String(next.proc.pid) && await next.hears("after the parent", job));
    await next.end();
  };

  // The bus goes and comes back on the same data, twice, both sessions alive: first the one that lost the name is there
  // alone for a while, then both find the bus back together.
  const restarted = async () => {
    const at = join(root, "bus"), bin = [env.LAUNCHER_BUILD, env.CLIENT_BIN].find(d => d && existsSync(join(d, "agent-busd")));
    if (!bin) throw new Error("no agent-busd in LAUNCHER_BUILD or CLIENT_BIN");
    mkdirSync(at);
    const person = process.env.AGENT_BUS_NAME!, socket = join(at, "bus.sock"), mine = new Bus({ AGENT_BUS_ADDR: join(at, `user-${userInfo().username}.sock`), AGENT_BUS_NAME: person }, true);
    let daemon!: ReturnType<typeof Bun.spawn>, port = 0;
    const serving = () => until(() => mine.status().then(() => true, () => false), 5_000);
    const run = (...more: string[]) => {
      daemon = Bun.spawn([join(bin, "agent-busd"), "--addr", `127.0.0.1:${port}`, "--socket", socket, "--owner", person, "--db", join(at, "bus.db"), "--flush-every", "0", ...more],
        { env: { ...env, AGENT_BUS_ADDR: "", AGENT_BUS_TOKEN: "", XDG_STATE_HOME: at }, stdout: "ignore", stderr: "ignore" });
      processes.push(daemon);
      return serving();
    };
    let up = false;
    for (let i = 0; i < 5 && !up; i++) { port = 20_000 + Math.floor(Math.random() * 20_000); up = await run("--create"); if (!up) { daemon.kill(); await daemon.exited; } }
    if (!up) throw new Error("the scenario's own bus did not start");
    const as = new Bus({ AGENT_BUS_ADDR: socket, AGENT_BUS_NAME: person, AGENT_BUS_TOKEN: await mine.token(person) });
    const w = world("restarted", { owner: as, env: { AGENT_BUS_ADDR: socket, AGENT_BUS_TOKEN: await mine.token(person) } }), { name, check } = w;
    const old = w.start("old", ["--take-over"]);
    await old.started();
    const next = w.start("next", ["--take-over"]);
    check("on a bus of its own the name moves as well", await next.started() && await next.hears("before the restart") && old.output().includes(taken(name)));
    const children = (pid: number): number[] => { const own = readFileSync(`/proc/${pid}/task/${pid}/children`, "utf8").trim().split(" ").filter(Boolean).map(Number); return own.flatMap(p => [p, ...children(p)]); };
    const faces = children(rowsIn(join(w.home, "next.events")).find(r => r.kind === "started")!.pid as number);
    const again = async () => { daemon.kill("SIGTERM"); await daemon.exited; return run(); };
    let first = false, alone = false;
    faces.forEach(p => process.kill(p, "SIGSTOP"));
    try {
      first = await again();
      await old.do("reconnect");
      const said = await old.do("tool", "ab_ls");
      const reads = until(async () => !!(await w.record())?.readers, 3_000); // longer than a bus client's first retries
      alone = said.startsWith("error") && said.includes(taken(name)) && !await reads;
    } finally { faces.forEach(p => process.kill(p, "SIGCONT")); }
    check("the old session does not read its lost name on a bus that came back, also when it is there first", faces.length > 0 && first && alone);
    const reading = () => until(async () => !!(await w.record())?.readers, 40_000);
    check("the new session reads again after that", await reading() && await next.hears("after the first restart"));
    check("after another restart the new session reads and the old one does not", await again() && await reading() && await next.hears("after the second restart")
      && (await old.do("tool", "ab_ls")).includes(taken(name)) && old.proc.exitCode === null && w.holders().join() === String(next.proc.pid) && !old.rows("shown").some(s => /after the (first|second) restart/.test(s)));
    await old.end();
    await next.end();
    daemon.kill("SIGTERM");
    await daemon.exited;
  };

  // A new launcher that has the name and then cannot start: this bus refuses its registration.
  const failed = async () => {
    const w = world("failed"), { name, check } = w, front = join(root, "front.sock");
    const server = Bun.serve({ unix: front, async fetch(req) {
      const path = new URL(req.url).pathname + new URL(req.url).search;
      if (path === "/register") return new Response("not now", { status: 403 });
      return fetch(`http://localhost${path}`, { unix: env.AGENT_BUS_ADDR!, method: req.method, headers: req.headers, ...(req.method === "GET" ? {} : { body: await req.arrayBuffer() }) });
    } });
    const old = w.start("old");
    await old.started();
    const next = w.start("next", ["--take-over"], { AGENT_BUS_ADDR: front });
    check("a start that fails after it got the name says that the running session has lost it", await next.proc.exited === 1 && !next.rows("begins").length
      && next.output().includes("not now") && next.output().includes(`${name} was already taken from the running session; start again to use it`) && old.output().includes(taken(name)));
    const again = w.start("again");
    check("and the next start has the name", await again.started() && await again.hears("to the next start") && w.holders().join() === String(again.proc.pid));
    await old.end();
    await again.end();
    server.stop(true);
  };

  // A Codex session is read into by its launcher, not by its face.
  const codex = async () => {
    const w = world("codex"), { name, check } = w, events = join(w.home, "codex.events");
    const runtime = join(w.home, "codex-bin");
    writeFileSync(runtime, `#!/bin/sh\nulimit -c 0\nexec '${process.execPath}' '${resolve(import.meta.dir, "../mcp/launcher-runtime-fixture.ts")}' "$@"\n`, { mode: 0o700 });
    mkdirSync(join(w.home, "codex-home"));
    let output = "";
    const proc = Bun.spawn([join(launcher, "../ab-codex")], { cwd, env: { ...env, AGENT_BUS_NAME: name, TEST_RUNTIME: "codex", CODEX_BIN: runtime, CODEX_HOME: join(w.home, "codex-home"), XDG_STATE_HOME: w.home, TEST_EVENTS: events, TEST_HOLD: "60000",
      TERM: "xterm-256color", KITTY_WINDOW_ID: "", KONSOLE_DBUS_SERVICE: "", TMUX: "" }, terminal: { cols: 400, rows: 50, data(_t, data) { output += Buffer.from(data).toString(); } } });
    processes.push(proc);
    const attached = await until(() => rowsIn(events).some(r => r.kind === "delivered" && r.data.includes("launcher-answer")));
    const next = w.start("next", ["--take-over"]);
    const got = attached && await next.started() && await next.hears("to the taker of a Codex name");
    check("a Codex session's name is taken over from its launcher, which stops reading for it", got && proc.exitCode === null && output.includes(taken(name)) && w.saved(next.id()) === name
      && !readFileSync(`${events}.delivered`, "utf8").includes("to the taker"));
    if (!got) console.log(output, next.output());
    proc.kill("SIGTERM");
    await proc.exited;
    proc.terminal?.close();
    await next.end();
  };

  await Promise.all([moves, refused, crashed, forked, restarted, failed, codex].map(run => run().catch(e => { results.push([`--take-over: ${run.name} ran to its end`, false]); console.log(`--take-over ${run.name}:`, e); })));
  return check => { for (const [label, pass] of results) check(label, pass); };
}
