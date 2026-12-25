// Whose name `agent-bus` has in a session's shell (docs/06-launchers.md#the-sessions-shell-after-a-rename): a Codex or
// OpenCode server runs the session's commands, so they are run from the stand-in server, with what it was given.
// The bus, the launchers, the faces and the CLI are real.
import { appendFileSync, mkdirSync, writeFileSync } from "node:fs";
import { join, resolve } from "node:path";
import { Bus } from "../mcp/bus.ts";
import { rowsIn } from "./smoke-rows.ts";

const until = async (ready: () => boolean | Promise<boolean>, ms = 20_000) => {
  for (const end = performance.now() + ms; performance.now() < end; await Bun.sleep(25)) if (await ready()) return true;
  return false;
};
const INNER = ["claude", "codex", "opencode", "agy"] as const;

/** Runs beside the caller's own checks; the answer reports them. */
export async function sessionShells(outer: "codex" | "opencode", launcher: string, cwd: string, env: NodeJS.ProcessEnv, dir: string, processes: ReturnType<typeof Bun.spawn>[]): Promise<(check: (label: string, pass: boolean) => void) => void> {
  const mapped = process.env.TEST_MAPPED_SOCKET, build = process.env.LAUNCHER_BUILD;
  if (!mapped || !build) return () => console.log("NOT TESTED: whose name a session's shell has; it needs the account's own socket and a built agent-bus");
  const results: [string, boolean][] = [], root = join(dir, `${outer}-shell`), cli = join(build, "agent-bus");
  const check = (label: string, pass: boolean, more?: unknown) => { results.push([`${outer} shell: ${label}`, pass]); if (!pass) console.log(`${outer} shell failed: ${label}: ${JSON.stringify(more)}`); };
  const person = new Bus({ AGENT_BUS_ADDR: mapped }, true), me = (await person.status()).you;
  const mine: NodeJS.ProcessEnv = { ...env, AGENT_BUS_ADDR: mapped, AGENT_BUS_NAME: "", XDG_STATE_HOME: join(root, "state"), TEST_TITLE: "", TEST_TITLE_FILE: join(root, "title"), TEST_SHELL: "1", TEST_DENIED: "" };
  delete mine.AGENT_BUS_TOKEN;
  mkdirSync(root);
  const start = (run: string, more: NodeJS.ProcessEnv = {}, args: string[] = []) => {
    const events = join(root, `${run}.events`);
    const proc = Bun.spawn([launcher, ...args], { cwd, env: { ...mine, TEST_EVENTS: events, TEST_HOLD: "120000", ...more }, stdin: "ignore", stdout: "ignore", stderr: "pipe" });
    const said = new Response(proc.stderr).text();
    processes.push(proc);
    const rows = (kind: string) => rowsIn(events).filter(r => r.kind === kind);
    let orders = 0;
    const shell = async (command: string) => {
      const n = orders++;
      appendFileSync(`${events}.shell`, JSON.stringify([command]) + "\n");
      await until(() => rows("shell").some(r => r.data.n === n), 40_000);
      return String(rows("shell").find(r => r.data.n === n)?.data.said ?? "no answer");
    };
    return { proc, said, rows, shell, name: () => rows("identity")[0]?.data.name as string | undefined,
      who: async () => (await shell(`'${cli}' status`)).match(/"you":"([^"]*)"/)?.[1], server: () => rows("server-ready")[0]?.pid as number };
  };
  const lives = (s: ReturnType<typeof start>) => until(() => s.rows("delivered").length > 0);

  const first = start("first", { TEST_RENAME: `${outer}-shell-renamed` });
  await until(() => first.rows("identity").length > 0);
  const name = first.name();
  await until(() => first.rows("rename-delivered").length > 0);
  const renamed = first.rows("after-rename")[0]?.data.name;
  const who = await first.who();
  check("a rename is followed", !!renamed && renamed !== name && who === renamed, { name, renamed, who });
  process.kill(first.server(), "SIGKILL"); // the session ends with its server
  const code = await first.proc.exited;
  check("a session whose server crashed ends", code !== 0, await first.said);

  const next = start("next", {}, ["--restart=1"]);
  await lives(next);
  const again = await next.who();
  check("the resumed session's shell has the session's name", !!renamed && next.name() === renamed && again === renamed, { renamed, again, bus: next.name() });
  const tui = next.rows("identity")[0]?.pid as number;
  process.kill(tui, "SIGKILL"); // its terminal program alone: the launcher starts it again beside the same server
  const back = await until(() => next.rows("identity").length > 1 && next.rows("delivered").length > 1);
  check("a restart after a crash keeps the name", back && next.rows("identity")[1]?.data.name === renamed && await next.who() === renamed, next.rows("identity"));
  const asked = await next.shell(`'${cli}' call '${env.TEST_PEER}' --wait=10s hello`);
  check("a call from there is the session's, and gets its answer", asked.includes("launcher-answer") && asked.includes(`"to":"${renamed}"`), asked);
  const reads = await next.shell(`'${cli}' consume --wait=1s`);
  check("its inbox stays with its bus tools", reads.includes("inbox already has a reader"), reads);
  const token = await next.shell(`'${cli}' token | sha256sum; '${process.execPath}' -e 'console.log((await Bun.file(process.env.AGENT_BUS_SESSION_FILE).json()).AGENT_BUS_TOKEN)' | sha256sum`);
  check("token without a name is the session's", new Set(token.trim().split("\n")).size === 1 && token.trim().split("\n").length === 2);
  const held = await next.shell("echo token=${AGENT_BUS_TOKEN+set} name=${AGENT_BUS_NAME+set} addr=$AGENT_BUS_ADDR");
  check("the shell holds no token", held.trim() === `token= name= addr=${mapped}`, held);

  const made = `#${outer}-shell-made-${process.pid}`;
  await next.shell(`'${cli}' register '${made}' --kind=agent`);
  const record = (await person.ls()).find(r => r.name.startsWith(made));
  check("a record registered there is the person's", record?.owner === me, record);
  const refused = await next.shell(`'${cli}' unregister '${record?.name}'`);
  check("a refusal there says whose name it was asked in, and prints no way to act as the person", refused.includes(`This shell acts as its session, ${renamed}. Whether to do this as your User is for them to decide`) && !refused.includes("env -u"), refused);
  const outside = await next.shell(`env -u AGENT_BUS_SESSION_FILE -u AGENT_BUS_TOKEN '${cli}' unregister '${record?.name}'`);
  check("the documented way leads to the person", outside.includes("unregistered"), outside);

  // Another launcher started there is the person's own: a session of its own, never this one.
  const agy = join(root, "agy-runtime"), fixture = resolve(import.meta.dir, "../mcp/launcher-runtime-fixture.ts");
  writeFileSync(agy, `#!${process.execPath}\nimport { appendFileSync } from "node:fs";\nif (process.env.AGENT_BUS_NAME) appendFileSync(process.env.TEST_EVENTS, JSON.stringify({ kind: "identity", data: { name: process.env.AGENT_BUS_NAME } }) + "\\n");\n`, { mode: 0o700 });
  const resets = async () => {
    const s = start("reset", { XDG_STATE_HOME: join(root, "reset-state"), TEST_TITLE_FILE: join(root, "reset-title"), TEST_RESET: "1", AGENT_BUS_NAME: `#${outer}/shell-reset-${process.pid}` });
    const again = await until(() => s.rows("identity").length > 1, 40_000);
    check("an ab_reset keeps the name", again && await s.who() === `#${outer}/shell-reset-${process.pid}`, s.rows("identity"));
    s.proc.kill("SIGTERM");
    await s.proc.exited;
  };
  await Promise.all([resets(), ...INNER.map(async inner => {
    const home = join(root, `in-${inner}`), events = join(home, "events"), binary = inner === "agy" ? agy : join(home, "runtime");
    mkdirSync(join(home, "claude"), { recursive: true });
    if (inner !== "agy") writeFileSync(binary, `#!/bin/sh\nexec '${process.execPath}' '${fixture}' "$@"\n`, { mode: 0o700 });
    const vars = { HOME: home, XDG_STATE_HOME: join(home, "state"), CLAUDE_CONFIG_DIR: join(home, "claude"), TEST_EVENTS: events, TEST_RUNTIME: inner, TEST_SHELL: "", TEST_HOLD: "", TEST_SESSION_ID: `inner-${inner}`, [`${inner.toUpperCase()}_BIN`]: binary };
    const out = await next.shell(`env ${Object.entries(vars).map(([k, v]) => `${k}='${v}'`).join(" ")} '${join(build, `ab-${inner}`)}' </dev/null 2>&1 & wait $!`);
    const got = rowsIn(events).find(r => r.kind === "identity")?.data.name as string | undefined;
    const theirs = got && (await person.ls()).find(r => r.name === got);
    check(`ab-${inner} started there gets a session of its own, and the person owns it`, !!got && got !== renamed && got.startsWith(`#${inner}/`) && !!theirs && theirs.owner === me, { got, out: out.slice(-600) });
  })]);
  const still = await next.shell(`'${cli}' status`);
  check("and this session goes on under its name", still.includes(`"you":"${renamed}"`), { still, code: next.proc.exitCode });
  next.proc.kill("SIGTERM");
  await next.proc.exited;
  return report => { for (const [label, pass] of results) report(label, pass); };
}
