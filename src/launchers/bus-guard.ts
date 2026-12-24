// For tests: a launcher that a test starts must reach the test's own bus or none. Without an address a launcher
// looks for the machine's bus itself, and neither a scratch home nor a network namespace hides that socket.
//
// AB_TEST_BUS names what the test started: addresses, or folders for every socket below them, one to a line. The
// launcher takes its own AGENT_BUS_ settings out of a session's environment and leaves this one in, so a program
// started inside the session is checked too, by its path in the guarded copy of a build or by its name: the commands
// that a launcher finds on PATH get the guard before them as well (guardedPath). The guard runs in the program's own
// environment, before it and without connecting to anything: `bun --preload bus-guard.ts launcher.ts …`, or
// `bun bus-guard.ts` ahead of a built program.
import { chmodSync, existsSync, mkdirSync, readFileSync, readdirSync, realpathSync, renameSync, statSync, symlinkSync, writeFileSync } from "node:fs";
import { userInfo } from "node:os";
import { basename, delimiter, dirname, join, resolve, sep } from "node:path";
import { DARWIN_SYSTEM_RUNTIME_DIR, SYSTEM_RUNTIME_DIR, socketDirs } from "../mcp/bus.ts";
import { localAddress } from "./local.ts";

type Env = Record<string, string | undefined>;
export const REFUSED = 97;
const HERE = import.meta.path;

const real = (path: string) => { try { return realpathSync(path); } catch { return path; } };
const below = (path: string, dir: string) => path === dir || path.startsWith(dir.endsWith(sep) ? dir : dir + sep);

/** Where this machine's own daemons listen. Never a test's bus, even when a test names it. */
export const machineDirs = (uid = process.getuid!()): string[] =>
  [SYSTEM_RUNTIME_DIR, DARWIN_SYSTEM_RUNTIME_DIR, "/var/run/agent-bus", `/run/user/${uid}/agent-bus`];

const isSocket = (path: string) => { try { return statSync(path).isSocket(); } catch { return false; } };

/** The buses that a program started with `env` could reach; none when it finds none. A launcher goes by its environment
 *  and takes the first socket it finds. `agent-bus` takes the address from the session's file, asks the system and not
 *  `id` for the account, and passes over a socket where nobody listens, so each one that is there counts. Its --addr
 *  before the command is the address, and `agent-bus cli` drops the session and goes on as the person. The connector
 *  goes by the session's file alone. */
export function reaches(env: Env, program = "launcher", args: string[] = []): string[] {
  if (program !== "agent-bus") return [localAddress(env as NodeJS.ProcessEnv)].filter(a => a !== undefined);
  const named = args[0] === "--addr" ? args[1] : args[0]?.match(/^--addr=(.*)$/)?.[1];
  const verb = args[args[0] === "--addr" ? 2 : named ? 1 : 0], connector = verb === "connector";
  if (named && !connector) return [named];
  if (env.AGENT_BUS_SESSION_FILE && verb !== "cli") {
    try {
      const own = JSON.parse(readFileSync(env.AGENT_BUS_SESSION_FILE, "utf8"));
      if (own.AGENT_BUS_ADDR) return [own.AGENT_BUS_ADDR];
    } catch { /* agent-bus refuses such a file itself */ }
  }
  if (env.AGENT_BUS_ADDR && !connector) return [env.AGENT_BUS_ADDR];
  return socketDirs(env as NodeJS.ProcessEnv).flatMap(dir => [join(dir, "bus.sock"), join(dir, `user-${userInfo().username}.sock`)]).filter(isSocket);
}

/** Why a program started with `env` must not run, or undefined. */
export function refusal(env: Env, program = "launcher", machine = machineDirs(), args: string[] = []): string | undefined {
  for (const address of reaches(env, program, args)) {
    const why = unfit(address, env, program, machine);
    if (why) return why;
  }
}

function unfit(address: string, env: Env, program: string, machine: string[]): string | undefined {
  const socket = address.startsWith("/") ? real(address) : undefined;
  const why = `${program} would reach ${address}`;
  if (socket && machine.some(dir => below(address, dir) || below(socket, real(dir)))) return `${why}, this machine's own bus`;
  const named = (env.AB_TEST_BUS ?? "").split("\n").filter(Boolean);
  if (named.some(own => own === address || (socket && (below(address, own) || below(socket, real(own)))))) return undefined;
  return `${why}, and the test's bus is ${named.join(", ") || "not named (AB_TEST_BUS)"}`;
}

/** `env` for a program that a test starts on the bus at `address`. */
export const onBus = (env: Env, address: string): Record<string, string> =>
  ({ ...env, AGENT_BUS_ADDR: address, AB_TEST_BUS: address }) as Record<string, string>;

/** `env` for a start that ends before it needs a bus: its address leads nowhere, so nothing is searched. */
export const noBus = (env: Env = process.env): Record<string, string> =>
  onBus({ ...env, AGENT_BUS_TOKEN: "" }, "/nonexistent/agent-bus-test.sock");

const quoted = (text: string) => `'${text.replaceAll("'", `'\\''`)}'`;

/** The command for a built program, the guard first: the program keeps its pid, input and terminal. */
export const guarded = (program: string, ...args: string[]): string[] =>
  ["/bin/sh", "-c", `PATH=$(${quoted(process.execPath)} ${quoted(HERE)} "$0" "$@") || exit ${REFUSED}; exec "$0" "$@"`, program, ...args];

const COMMANDS = /^(agent-bus|ab-(claude|codex|opencode|agy))$/;

// Asking for the version or the help reaches no bus.
const shim = (name: string, program: string) =>
  `#!/bin/sh\ncase "\${1:-}" in --version|--help) ;; *) ${quoted(process.execPath)} ${quoted(HERE)} ${name} "$@" >/dev/null || exit ${REFUSED};; esac\nexec ${quoted(program)} "$@"\n`;

const GUARDED = "guarded-commands", CHECKOUT_TMP = resolve(dirname(HERE), "../../tmp");

/** The folder for a start's guarded commands: beside its scratch state, where they go with the test, or else the
 *  checkout's tmp/. Never in the person's home. */
function guardedPlace(env: Env): string {
  const state = env.XDG_STATE_HOME;
  return join(state && (below(state, CHECKOUT_TMP) || !below(state, userInfo().homedir)) ? dirname(state) : CHECKOUT_TMP, GUARDED);
}

/** `path` with the same commands first, each with the guard before it, so that a session's shell that starts one by its
 *  name does not leave the guard out. `place` has one folder for each set of programs. */
export function guardedPath(path = "", place = guardedPlace(process.env)): string {
  const rest = path.split(delimiter).filter(dir => basename(dirname(dir)) !== GUARDED).join(delimiter);
  const found = ["agent-bus", "ab-claude", "ab-codex", "ab-opencode", "ab-agy"].flatMap(name => {
    const program = Bun.which(name, { PATH: rest });
    return program ? [[name, shim(name, program)] as const] : [];
  });
  if (!found.length) return rest;
  const dir = join(place, new Bun.CryptoHasher("sha256").update(JSON.stringify(found)).digest("hex").slice(0, 16));
  mkdirSync(dir, { recursive: true });
  for (const [name, text] of found) {
    const own = join(dir, name), made = `${own}.${process.pid}`;
    if (existsSync(own)) continue;
    writeFileSync(made, text);
    chmodSync(made, 0o755); // another account may run the tests of this checkout
    renameSync(made, own);
  }
  return dir + delimiter + rest;
}

/** A copy of a directory of built programs in which every launcher and `agent-bus` has the guard before it. What
 *  starts them from there, a command in a session's shell too, cannot leave the guard out. */
export function guardedBuild(build: string, copy: string): string {
  mkdirSync(copy, { recursive: true });
  for (const name of readdirSync(build)) {
    const program = join(build, name), own = join(copy, name);
    if (!COMMANDS.test(name)) { symlinkSync(program, own); continue; }
    writeFileSync(own, shim(name, program));
    chmodSync(own, 0o700);
  }
  return copy;
}

/** Ends this process, in words, when it would reach another bus than the test's. */
export function enforce(program = "launcher", args: string[] = []): void {
  const why = refusal(process.env, program, machineDirs(), args);
  if (!why) return;
  console.error(`test guard: ${why}; not started (src/launchers/bus-guard.ts)`);
  process.exit(REFUSED);
}

const main = process.argv[1] ?? "";
if (import.meta.main) {
  enforce(basename(process.argv[2] ?? "launcher"), process.argv.slice(3));
  console.log(guardedPath(process.env.PATH));
} else if (real(main) === join(dirname(HERE), "launcher.ts")) { // preloaded
  enforce();
  process.env.PATH = guardedPath(process.env.PATH);
}
