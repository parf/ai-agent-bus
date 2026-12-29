// For tests: a launcher that a test starts must reach the test's own bus or none. Without an address a launcher
// looks for the machine's bus itself, and neither a scratch home nor a network namespace hides that socket.
//
// AB_TEST_BUS names what the test started: addresses, or folders for every socket below them, one to a line. The
// launcher takes its own AGENT_BUS_ settings out of a session's environment and leaves this one in, so a program
// started inside the session is checked too, by its path in the guarded copy of a build or by its name: the commands
// that a launcher finds on PATH get the guard before them as well (guardedPath). The guard runs in the program's own
// environment, before it and without connecting to anything: `bun --preload bus-guard.ts launcher.ts …`, or
// `bun bus-guard.ts` ahead of a built program.
import { chmodSync, existsSync, mkdirSync, readFileSync, readdirSync, readlinkSync, renameSync, statSync, symlinkSync, writeFileSync } from "node:fs";
import { tmpdir, userInfo } from "node:os";
import { basename, delimiter, dirname, join, resolve, sep } from "node:path";
import { DARWIN_SYSTEM_RUNTIME_DIR, SYSTEM_RUNTIME_DIR, socketDirs, userStateSocketDir } from "../mcp/bus.ts";
import { localAddress } from "./local.ts";

type Env = Record<string, string | undefined>;
export const REFUSED = 97;
const HERE = import.meta.path;
/** The Go launcher until `agent-bus launcher` is there (internal/launcher/trial-launcher, ab-claude-go, ab-codex-go, ab-agy-go and ab-opencode-go). */
const TRIAL = "trial-launcher", GO = [TRIAL, "ab-claude-go", "ab-codex-go", "ab-agy-go", "ab-opencode-go"];

/** Where the system goes for `path`: every link is followed before a `..` after it, and parts may be missing. */
function real(path: string): string {
  let at = "/", links = 40; // as many as Linux follows; then this is where the ring is
  for (const parts = path.split(sep); parts.length;) {
    const part = parts.shift()!;
    if (part === "..") { at = dirname(at); continue; }
    const next = join(at, part);
    let to: string | undefined;
    try { if (links) to = readlinkSync(next); } catch { /* no link, or nothing there */ }
    if (to === undefined) { at = next; continue; }
    links--;
    if (to.startsWith(sep)) at = "/";
    parts.unshift(...to.split(sep));
  }
  return at;
}
const below = (path: string, dir: string) => path === dir || path.startsWith(dir.endsWith(sep) ? dir : dir + sep);

const CHECKOUT_TMP = resolve(dirname(HERE), "../../tmp");
const scratch = (path: string) => [CHECKOUT_TMP, tmpdir(), "/tmp"].some(dir => below(real(path), real(dir)));

/** The CLI's last place on a Mac: the account's own temporary directory (internal/api/socket.go). */
let macTemp: string[] | undefined;
const macTempDir = (): string[] => macTemp ??= process.platform !== "darwin" ? []
  : [Bun.spawnSync(["/usr/bin/getconf", "DARWIN_USER_TEMP_DIR"]).stdout.toString().trim()].filter(Boolean).map(dir => join(dir, "agent-bus"));

/** Where this machine's own daemons listen. Never a test's bus, even when a test names it. The login's own directories
 *  count where they are not a test's scratch, and a Mac user install's everywhere, so that Linux tests it too. */
export const machineDirs = (uid = process.getuid!(), env: Env = process.env, home = userInfo().homedir): string[] => [
  SYSTEM_RUNTIME_DIR, DARWIN_SYSTEM_RUNTIME_DIR, "/var/run/agent-bus", `/run/user/${uid}/agent-bus`,
  ...[env.XDG_RUNTIME_DIR && join(env.XDG_RUNTIME_DIR, "agent-bus"), userStateSocketDir({ XDG_STATE_HOME: env.XDG_STATE_HOME, HOME: home }, "darwin")]
    .filter(dir => !!dir && !scratch(dir)) as string[],
  userStateSocketDir({ HOME: home }, "darwin")!, ...macTempDir()];

// The ports of an installed daemon (cmd/agent-busd, --addr) and of a Mac user install (cmd/agent-bus-setup,
// darwinUserDefaultAddress). A test's own takes another one.
const MACHINE_PORTS = ["6767", "6768"];

const isSocket = (path: string) => { try { return statSync(path).isSocket(); } catch { return false; } };

/** The buses that a program started with `env` could reach; none when it finds none. A launcher goes by its environment
 *  and takes the first socket it finds. `agent-bus` takes the address from the session's file, asks the system and not
 *  `id` for the account, and passes over a socket where nobody listens, so each one that is there counts. Its --addr
 *  before the command is the address, and `agent-bus cli` drops the session and goes on as the person. The connector
 *  goes by the session's file alone. The Go launcher's programs and `agent-bus launcher` search as `agent-bus` does,
 *  but have no session and no --addr. An ab-* script starts the Go launcher. */
export function reaches(env: Env, program = "launcher", args: string[] = []): string[] {
  if (program.startsWith("ab-") || GO.includes(program) || (program === "agent-bus" && args[0] === "launcher")) return env.AGENT_BUS_ADDR ? [env.AGENT_BUS_ADDR] : found(env);
  if (program !== "agent-bus") {
    return [localAddress(env as NodeJS.ProcessEnv)].filter(a => a !== undefined);
  }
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
  return found(env);
}

/** Every socket that Go's search could take. */
const found = (env: Env): string[] => [...socketDirs(env as NodeJS.ProcessEnv), ...macTempDir()]
  .flatMap(dir => [join(dir, "bus.sock"), join(dir, `user-${userInfo().username}.sock`)]).filter(isSocket);

/** Why a program started with `env` must not run, or undefined. */
export function refusal(env: Env, program = "launcher", machine = machineDirs(), args: string[] = []): string | undefined {
  for (const address of reaches(env, program, args)) {
    const why = unfit(address, env, program, machine);
    if (why) return why;
  }
}

function unfit(address: string, env: Env, program: string, machine: string[]): string | undefined {
  const socket = address.startsWith("/") ? real(address) : undefined, web = !socket && URL.canParse(address) ? new URL(address) : undefined;
  const why = `${program} would reach ${address}`;
  if (!socket && !/^https?:$/.test(web?.protocol ?? "")) return `${why}, which is neither an absolute path nor an http address`;
  if (web && MACHINE_PORTS.includes(web.port)) return `${why}, the port of a machine's own bus`;
  if (socket && machine.some(dir => below(address, dir) || below(socket, real(dir)))) return `${why}, this machine's own bus`;
  const named = (env.AB_TEST_BUS ?? "").split("\n").filter(Boolean);
  if (named.some(own => own === address || (socket && own.startsWith("/") && below(socket, real(own))))) return undefined;
  return `${why}, and the test's bus is ${named.join(", ") || "not named (AB_TEST_BUS)"}`;
}

/** `env` for a start of the MCP server or another program whose bus is the address in it: refused when that is this
 *  machine's own, or none and the search would find one. The address in a session's file replaces it. */
export function ownBus<T extends Env>(env: T, program = "a face"): T {
  let address = env.AGENT_BUS_ADDR;
  try {
    const own = JSON.parse(readFileSync(env.AGENT_BUS_SESSION_FILE!, "utf8")).AGENT_BUS_ADDR;
    if (typeof own === "string") address = own; // an empty one too: the program searches then
  } catch { /* none, or the program refuses it itself */ }
  const wrong = refusal({ ...env, AGENT_BUS_ADDR: address, AB_TEST_BUS: env.AGENT_BUS_ADDR || address }, program);
  if (wrong) throw new Error(`test guard: ${wrong}`);
  return env;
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

const COMMANDS = /^(agent-bus|trial-launcher|ab-(claude|codex|agy|opencode)(-go)?)$/;

// Asking for the version or the help reaches no bus, except from the trial program, which knows neither.
const shim = (name: string, program: string) => {
  const check = `${quoted(process.execPath)} ${quoted(HERE)} ${name} "$@" >/dev/null || exit ${REFUSED}`;
  return `#!/bin/sh\n${name === TRIAL ? check : `case "\${1:-}" in --version|--help) ;; *) ${check};; esac`}\nexec ${quoted(program)} "$@"\n`;
};

const GUARDED = "guarded-commands";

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
  const found = ["agent-bus", ...GO, "ab-claude", "ab-codex", "ab-opencode", "ab-agy"].flatMap(name => {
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
export function guardedBuild(build: string, copy: string, launcher?: "typescript"): string {
  mkdirSync(copy, { recursive: true });
  for (const name of readdirSync(build)) {
    const program = join(build, name), own = join(copy, name);
    if (!COMMANDS.test(name)) { symlinkSync(program, own); continue; }
    // The TypeScript smoke fixtures exercise launcher.ts directly, including nested starts.
    const runtime = launcher === "typescript" && /^ab-(claude|codex|opencode|agy)$/.exec(name)?.[1];
    writeFileSync(own, runtime
      ? `#!/bin/sh\nexec ${quoted(process.execPath)} --preload ${quoted(HERE)} ${quoted(join(dirname(HERE), "launcher.ts"))} ${runtime} "$@"\n`
      : shim(name, program));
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
