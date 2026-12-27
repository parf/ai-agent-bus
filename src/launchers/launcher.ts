import { spawn, spawnSync, type ChildProcess } from "node:child_process";
import { randomUUID } from "node:crypto";
import { appendFileSync, chmodSync, closeSync, existsSync, mkdirSync, mkdtempSync, openSync, readFileSync, realpathSync, renameSync, rmSync, statSync, writeFileSync } from "node:fs";
import { homedir, tmpdir } from "node:os";
import { basename, dirname, join, resolve } from "node:path";
import { Bus, BusError } from "../mcp/bus.ts";
import descriptions from "../mcp/tools.yaml";
import { allowedTools } from "../mcp/tool-access.ts";
import { askAISession } from "../mcp/session-marks.ts";
import { ASK_AI_BIND_MS, CODEX_UNBOUND, OPENCODE_UNBOUND, askAIBound, askAIFace, askAILogin, askAIRuntime, askAIStart, codexControls, opencodeControls, askAIAdminEnv, askAIAdminToken, askAIUserInstallBus, codexAdminArgs, codexTrustArgs, opencodeAdminServers, askAICLI, askAIClaudeAllowed, askAIClaudeDenied, askAIClaudeMcpConfig, codexFaceArgs, opencodeFaceServers, shellIdentity, writeAskAISettings, ASK_AI_NO_NAME, askAITabLabel } from "./ask-ai.ts";
import { AskAIBridge } from "../mcp/ask-ai-bridge.ts";
import { CodexTurns, OpenCodeTurns } from "../mcp/ask-ai-native-turns.ts";
import { Agy, validateAgyBinding } from "../mcp/agy.ts";
import { AppServerError, Codex, type Thread } from "../mcp/codex.ts";
import { Opencode } from "../mcp/opencode.ts";
import {
  agyAccountHome,
  agyBootstrapPrompt,
  buildAgyLaunchArgs,
  ensureAgyPlugin,
  findDisallowedAgySubcommand,
  parseAgyConversations,
  resolveAgy3pModel,
  selectAgyResume,
  stripOuterAntigravityEnv,
} from "./agy-plugin.ts";
import { superviseDelivery as superviseDeliveryOf, sleep, RENAME_READER_RETRY_MS, type Push } from "../mcp/push.ts";
import { pushBinders, quitInOrder, unsentNotices } from "./push-binding.ts";
import type { Held } from "../mcp/push.ts";
import { absence, faceEvent, faceMarks, type Absence } from "../mcp/face-mark.ts";
import { loopbackDirect } from "../agents/shared/loopback.ts";
import { LIGHT_ENV, lightClient, missingFace } from "./light.ts";
import { version, versionOutput, COPYRIGHT } from "../mcp/version.ts";
import { Bindings, claudeSessions, claudeStart, resumeByID, claudeTitle, sameBase, type Session } from "./sessions.ts";
import { checkTokenBus, localAddress, runtimeBinary, tokenBus } from "./local.ts";
import { accountOf, cleanLabel, Terminal } from "./terminal.ts";
import { skipAutoModeNotice, trustClaudeFolder } from "./claude-trust.ts";
import { quietClaudeEnv, withLaunchSettings } from "./claude-launch.ts";
import { claudeHook, CodexState, opencodeEvent } from "./state-events.ts";
import { withStateHooks } from "./claude-hooks.ts";
import { automaticBase, claimFork, claimIdentity, releaseIdle } from "./identity.ts";
import { serveControl } from "./control.ts";
import { markLauncher, nameLock, offerLock } from "./take-over.ts";
import { evict, holders, startTime } from "../mcp/face-mark.ts";
import { codexAuth } from "./runtime-auth.ts";
import { accountDescription, accountValue, claudeAccountDir, claudeHomes, restartOption, armWithBus, RestartBackoff, ResetGate, RESET_GRACE_MS, withoutPrompt, type ClaudeHomes, type ResetState } from "./restart.ts";
import { pluginSteps, readPluginState, removal, withPluginLock } from "./plugin-steps.ts";
import { tagOption } from "./tags.ts";
import { descriptionOption } from "./description.ts";
import { ownedListener, startRuntimeServer } from "./runtime-listener.ts";

// Claude's auto mode, always: the person's own --permission-mode is stripped,
// so a start without Ask AI's settings file still runs in auto (Claude dropped
// the old --enable-auto-mode, and ignoring it starts in manual mode).
const CLAUDE_AUTO = ["--permission-mode", "auto"];

loopbackDirect();
const runtime = process.argv[2];
const inHerdr = !!process.env.HC_TERMINAL_ID && !!process.env.HC_TERMINAL_SOCKET;
let args = process.argv.slice(3);
// From "--" on it is the prompt, for every runtime: no flag is read there, and every option we add stays before it.
const prompt = args.includes("--") ? args.splice(args.indexOf("--")) : [];
// A release binary (bun build --compile) runs from its embedded file system.
const compiled = import.meta.dir.startsWith("/$bunfs");
// The launcher's own flag, never the runtime's: take the bus name over from a
// live session that holds it (docs/06-launchers.md#one-live-session-per-name).
let takeOver = false;
// The name it took from a running session, until its own runtime starts: a start that fails in between says so.
let tookOver = "";
// Also the launcher's own: start the named session under a new ID instead of
// resuming the one bound to the name (docs/06-launchers.md#start-fresh).
let startFresh = false;
let restartDelay: number | undefined;
let description: string | undefined;
let tags: string[] | undefined;
let waitingToRestart = false;
// A session reset (docs/06-launchers.md#reset): the gate, the running TUI and
// its generation, so a stale timer never stops a TUI started after it, and the
// step that makes the next TUI's command once the reset one has ended.
const resetGate = new ResetGate();
let tuiGeneration = 0;
let currentTui: Child | undefined;
let resetPrepare: ((reason?: string, account?: number) => Promise<string[]>) | undefined;
// ab-claude's original configuration home and current account, from which a reset finds another account's home.
let claudeOrigin: ClaudeHomes | undefined;
// The generation the launcher itself stopped for a reset; any other exit is the session's own.
let resetSignalled = 0;
// From the end of a reset's TUI until the next one's command is made.
let resetting = false;
// The name another session took over from this one with --take-over (docs/06-launchers.md#one-live-session-per-name).
// Set once and never cleared: this launcher then neither reads, renames, forks, resets nor restarts under it.
let lost: string | undefined;
let sayLost = () => {};
const nameLost = Promise.withResolvers<void>();
// One line shape for everything we say, with the square carrying the state:
// green is fine, orange is worth knowing, red is broken. Good news goes to
// stdout; anything the user may need to act on goes to stderr, which is also
// where a terminal would have coloured it red whatever we meant.
const colour = (stream: NodeJS.WriteStream) => stream.isTTY && !process.env.NO_COLOR;
const say = (stream: NodeJS.WriteStream, code: string, s: string) =>
  stream.write(colour(stream)
    ? `\x1b[${code}m\u25a0\x1b[0m \x1b[1magent-bus\x1b[0m: \x1b[90m${s}\x1b[0m\n`
    : `agent-bus: ${s}\n`);
const note = (s: string) => say(process.stdout, "32", s);          // green: done
const warn = (s: string) => say(process.stderr, "38;5;208", s);    // orange: notice
const log = (s: string) => say(process.stderr, "31", s);           // red: broken
// The runtime adapters say both; a status line is good news, not a failure.
const adapterLog = (s: string, ok?: boolean) => ok ? note(s) : log(s);
// Each Claude account keeps its own login, plugins and transcripts.
const claudeHome = () => process.env.CLAUDE_CONFIG_DIR || join(homedir(), ".claude");

// Match the kernel lock by its full path, so another profile or an old lock file
// cannot be mistaken for this thread's current writer.
function codexWriter(id: string): string {
  try {
    const path = realpathSync(join(process.env.CODEX_HOME || join(homedir(), ".codex"), "thread-writer-locks", `${id}.lock`));
    const listing = spawnSync("lslocks", ["--json", "--notruncate", "--output", "PID,COMMAND,PATH"], { encoding: "utf8", timeout: 2_000 });
    if (listing.status === 0) {
      const { locks } = JSON.parse(listing.stdout) as { locks: { pid: number; command?: string | null; path: string }[] };
      const writer = locks.find(lock => lock.path === path && Number.isSafeInteger(lock.pid) && lock.pid > 0);
      if (writer) return `writer PID ${writer.pid} (${cleanLabel(writer.command ?? undefined) || "process"})`;
    }
  } catch { /* The lock may have been released or the host may not expose it. */ }
  return "writer PID unavailable";
}

// Cleanup removes the run directory and its session files. Save only this
// owner-only log and give the caller its path without relaying its contents.
function startupError(log: string, error: unknown): Error {
  const savedLog = `${dirname(log)}-${basename(log)}`;
  renameSync(log, savedLog);
  const detail = error instanceof Error ? error.message : "runtime startup failed";
  return new Error(`${detail}; startup log: ${savedLog}`);
}

const option = (names: string[]) => {
  for (let i = 0; i < args.length; i++) for (const n of names) {
    if (args[i]!.startsWith(n + "=")) return args[i]!.slice(n.length + 1);
    if (args[i] === n && args[i + 1] && !args[i + 1]!.startsWith("-")) return args[i + 1];
  }
};
const has = (...names: string[]) => args.some(a => names.includes(a) || names.some(n => a.startsWith(n + "=")));
// One machine, several Claude accounts: -2 to -5 name a sibling
// configuration home; ab-agy uses -1 (default) and -2 (sibling ~/.agy2).
// The flag is the launcher's own and never reaches the runtime.
const claudeAccounts = ["-2", "-3", "-4", "-5"];
const agyAccounts = ["-1", "-2"];
type Child = { proc: ChildProcess; exited: Promise<number>; group: boolean };
const children: Child[] = [];
function start(command: string[], env: NodeJS.ProcessEnv, file?: number): Child {
  const proc = spawn(command[0]!, command.slice(1), {
    env, stdio: file === undefined ? "inherit" : ["ignore", file, file], detached: file !== undefined,
  });
  const exited = new Promise<number>(resolve => {
    proc.once("error", e => { log(e.message); resolve(1); });
    proc.once("exit", (code, signal) => resolve(code ?? (signal === "SIGINT" ? 130 : 143)));
  });
  const child = { proc, exited, group: file !== undefined };
  children.push(child);
  return child;
}
async function stop(child: Child): Promise<void> {
  const signal = (s: NodeJS.Signals) => {
    try { if (child.group && child.proc.pid) process.kill(-child.proc.pid, s); else child.proc.kill(s); } catch { /* already exited */ }
  };
  signal("SIGTERM");
  await Promise.race([child.exited, sleep(1500)]);
  // Group members may outlive the App Server; reap those too.
  signal("SIGKILL");
  await child.exited;
}

async function foreground(command: string[], env: NodeJS.ProcessEnv | (() => NodeJS.ProcessEnv), name: () => string,
  resume?: () => Promise<string[]>, serverExit?: Promise<never>): Promise<number> {
  const backoff = restartDelay === undefined ? undefined : new RestartBackoff(restartDelay);
  for (;;) {
    const started = backoff?.started();
    // Read for every run: a reset changes what the session file and environment say.
    const tui = start(command, typeof env === "function" ? env() : env);
    tookOver = "";
    const generation = ++tuiGeneration;
    currentTui = tui;
    const code = await (serverExit ? Promise.race([tui.exited, serverExit]) : tui.exited);
    currentTui = undefined;
    const index = children.indexOf(tui);
    if (index >= 0) children.splice(index, 1);
    // A committed reset relaunches at once and is no crash: it neither waits nor
    // counts toward the restart backoff. A clean quit before the launcher stopped
    // the TUI is the user's quit, and ends the launcher as any quit does.
    const reset = resetGate.take(generation);
    if (reset && code === 0 && resetSignalled !== generation) note(`${name()} quit before its reset; the reset is dropped`);
    else if (reset && resetPrepare && !stopping) {
      waitingToRestart = resetting = true;
      const prepared = resetPrepare(reset.reason, reset.account);
      command = await (serverExit ? Promise.race([prepared, serverExit]) : prepared);
      waitingToRestart = resetting = false;
      if (stopping) return code;
      continue;
    }
    if (restartDelay === undefined || code === 0) return code;
    if (lost) { sayLost(); return code; }
    const retry = backoff!.failed(started!);
    waitingToRestart = true;
    const delay = retry.delay % 60_000 === 0 ? `${retry.delay / 60_000}m` : `${retry.delay / 1000}s`;
    note(`${name()} exited (${tui.proc.signalCode || code}); restarting in ${delay} (attempt ${retry.attempt}/10) — Ctrl-C to stop`);
    const wait = Promise.race([sleep(retry.delay), nameLost.promise]);
    await (serverExit ? Promise.race([wait, serverExit]) : wait);
    if (!lost && resume) command = await (serverExit ? Promise.race([resume(), serverExit]) : resume());
    waitingToRestart = false;
    if (lost) { sayLost(); return code; }
  }
}

let bindings: Bindings | undefined, runDir: string | undefined, codex: Codex | undefined, opencode: Opencode | undefined, agy: Agy | undefined, push: Push | undefined;
let codexSocketDir: string | undefined;
let poll: ReturnType<typeof setInterval> | undefined;
let terminal: Terminal | undefined;
// Codex and OpenCode serve an Ask AI start's bridge here.
let askBridge: AskAIBridge | undefined;
let control: ReturnType<typeof serveControl> | undefined;
// The messages the launcher's pushes consumed and could not deliver yet (J60b): told on exit, as nothing else will.
let held: Held | undefined;
// How long cleanup lets a stopping push finish the delivery in hand, so it lands in `held` rather than vanishing.
const PUSH_SETTLE_MS = 2000;
// How long a name that was taken over waits for its own push, and then for its faces, to let the inbox go. Both fit in
// the new launcher's wait (TAKE_OVER_MS).
const LET_GO_MS = 1500;
let stopping = false;
let cleanupPromise: Promise<void> | undefined;
function cleanup(): Promise<void> {
  return cleanupPromise ??= quitInOrder({
    stop: () => {
      stopping = true;
      clearInterval(poll);
      control?.stop();
      askBridge?.stop.abort();
      push?.stop();
      codex?.stop();
      opencode?.stop();
      agy?.stop();
    },
    pushDone: () => push?.done,
    settleMs: PUSH_SETTLE_MS,
    teardown: async () => {
      for (const child of children.splice(0).reverse()) await stop(child);
      bindings?.close();
      if (runDir) rmSync(runDir, { recursive: true, force: true });
      if (codexSocketDir) rmSync(codexSocketDir, { recursive: true, force: true });
    },
    restore: () => terminal?.restore(),
    notices: () => held ? unsentNotices(held) : [],
    warn,
  });
}
process.on("SIGHUP", () => { void cleanup().then(() => process.exit(129)); });
process.on("SIGTERM", () => { void cleanup().then(() => process.exit(143)); });
// The foreground runtime receives terminal SIGINT directly.
process.on("SIGINT", () => {
  if (waitingToRestart || !children.some(c => !c.group && c.proc.exitCode === null && c.proc.signalCode === null)) void cleanup().then(() => process.exit(130));
});

/** What each runtime's help says of the options that name or choose the session. */
const choosing = {
  claude: "-n, --name <name> titles the session and makes its bus name from it; AGENT_BUS_NAME wins.\n-r, --resume <id or title>, -c, --continue and --session-id <uuid> choose the session; the launcher finds or checks it.",
  codex: "resume <id or title> chooses the session; the launcher finds it.",
  opencode: "-s, --session <id or title> and -c, --continue choose the session; the launcher finds it.",
  agy: "-r, --resume, --conversation <id> choose the conversation by its ID; with -c, --continue agy picks its latest.",
};

async function main(): Promise<number> {
  if (runtime !== "claude" && runtime !== "codex" && runtime !== "opencode" && runtime !== "agy") throw new Error("expected claude, codex, opencode, or agy");
  if (has("-V")) throw new Error("use --version");
  if (has("--version")) { console.log(versionOutput()); return 0; }
  if (has("-h")) throw new Error("use --help");
  if (has("--help")) {
    console.log(`ab-${runtime}: launch ${runtime} with agent-bus tools and messaging.
Discovers your local socket; AGENT_BUS_ADDR overrides discovery. AGENT_BUS_TOKEN supplies a token when needed.
AGENT_BUS_NAME sets the preferred bus identity. Automatic execution and continuation are enforced.${runtime === "claude" ? `
-2, -3, -4 and -5 select a separate account: the configuration home becomes ~/.claude2 to ~/.claude5,
or the set CLAUDE_CONFIG_DIR with that digit appended. Each account keeps its own login, sessions and servers.
Starts without questions: trusts the launch folder, approves the project's MCP servers and skips Claude's first-run notices.` : runtime === "codex" ? `
-2 selects a second Codex account: CODEX_HOME becomes ~/.codex2, or the set CODEX_HOME with 2 appended,
with its own login, sessions and threads.` : runtime === "agy" ? `
-1 and -2 select an agy account: -1 uses the default home, -2 uses ~/.agy2 (or AGY_HOME with 2 appended)
with its own config, sessions and servers; both share one agy login, which agy keeps in the OS keyring.
--3p selects the latest available third-party Claude Sonnet model from \`agy models\`.` : ""}
${choosing[runtime]}
--descr <purpose> sets an optional record description; defaults to runtime and cwd; resumes refresh automatic descriptions and keep custom purposes.
--tag <a,b> (repeatable) groups sessions for ls filtering and agent-bus call --tagged; --tag '' clears custom tags. Resumes keep tags unless set.
--fresh starts the name's session under a new ID instead of resuming; the old transcript stays on disk and later starts resume the new one. Not with a resume selector.
--take-over takes the bus name from a live session that holds it; that session is told and stops receiving. Without it a live name is refused.
--restart[=<timeout>] restarts a crashed TUI after 30s (default), seconds (10), or minutes (2m). Clean exit quits. Ctrl-C during the wait stops.
Other arguments are forwarded to the runtime. Session state: XDG_STATE_HOME/agent-bus/sessions.
See docs/06-launchers.md#smart-launchers.
${COPYRIGHT}`);
    return 0;
  }
  let agyHome: string | undefined = runtime === "agy" ? process.env.AGY_HOME || undefined : undefined;
  let agy3p = false;
  let account = 1;
  if (runtime === "agy") {
    const badClaude = args.find(a => a === "-3" || a === "-4" || a === "-5");
    if (badClaude) throw new Error(`${badClaude} selects a Claude account and applies to ab-claude only`);
    const chosen = [...new Set(args.filter(a => agyAccounts.includes(a)))];
    if (chosen.length > 1) throw new Error("select one account at a time");
    if (chosen.length === 1) {
      const flag = chosen[0]!;
      const digit = flag.slice(1);
      if (digit === "2") {
        const chosenHome = agyAccountHome("2", process.env);
        mkdirSync(chosenHome.home!, { recursive: true, mode: 0o700 });
        agyHome = chosenHome.home;
        note(`account 2: ${agyHome}`);
        if (chosenHome.warning) warn(chosenHome.warning);
      } else {
        note(`account 1: ${agyHome || homedir()}`);
      }
      for (let i = args.indexOf(flag); i >= 0; i = args.indexOf(flag)) args.splice(i, 1);
      account = Number(digit);
    } else {
      account = accountOf(process.env, "agy");
    }
    if (args.includes("--3p")) {
      agy3p = true;
      for (let i = args.indexOf("--3p"); i >= 0; i = args.indexOf("--3p")) args.splice(i, 1);
    }
  } else {
    if (runtime === "codex" && args.includes("-2")) {
      // Suffix whichever home is in force, as ab-claude does: Codex keeps its login and threads under CODEX_HOME.
      const home = (process.env.CODEX_HOME || join(homedir(), ".codex")).replace(/\/+$/, "") + "2";
      mkdirSync(home, { recursive: true, mode: 0o700 });
      process.env.CODEX_HOME = home;
      for (let i = args.indexOf("-2"); i >= 0; i = args.indexOf("-2")) args.splice(i, 1);
      note(`account 2: ${home}`);
    }
    const chosen = [...new Set(args.filter(a => claudeAccounts.includes(a)))];
    const configured = process.env.CLAUDE_CONFIG_DIR;
    if (chosen.length) {
      if (runtime !== "claude") throw new Error(`${chosen[0]} selects a Claude account and applies to ab-claude only`);
      if (chosen.length > 1) throw new Error("select one account at a time");
      // Suffix whichever home is in force, so an explicit CLAUDE_CONFIG_DIR still parents its own accounts.
      const home = claudeHome().replace(/\/+$/, "") + chosen[0]!.slice(1);
      mkdirSync(home, { recursive: true, mode: 0o700 });
      process.env.CLAUDE_CONFIG_DIR = home;
      for (let i = args.indexOf(chosen[0]!); i >= 0; i = args.indexOf(chosen[0]!)) args.splice(i, 1);
      note(`account ${chosen[0]!.slice(1)}: ${home}`);
    }
    account = chosen.length ? Number(chosen[0]!.slice(1)) : runtime === "claude" || runtime === "codex" ? accountOf(process.env, runtime) : 1;
    if (runtime === "claude") claudeOrigin = claudeHomes(configured, chosen.length ? account : undefined);
  }
  // An Ask AI start runs the runtime the runner named, never one found on PATH.
  // The runtime's command: its executable, or an Ask AI start's checked interpreter and script.
  const found = process.env.AGENT_BUS_ASK_AI_BRIDGE !== undefined
    ? askAIRuntime(runtime, process.env)
    : runtimeBinary(runtime, process.env);
  if (!found) throw new Error(`${runtime} executable not found; install the runtime or set ${runtime.toUpperCase()}_BIN`);
  const binary = typeof found === "string" ? [found] : found;
  const dirOption = runtime === "codex" ? option(["-C", "--cd"]) : runtime === "opencode" ? option(["--dir"]) : undefined;
  const cwd = realpathSync(dirOption ? resolve(dirOption) : process.cwd());
  process.chdir(cwd);
  terminal = new Terminal(runtime, cwd, account);
  const address = localAddress(process.env);
  if (address) process.env.AGENT_BUS_ADDR = address;
  checkTokenBus(process.env);
  // Read before the bus environment is cleared below.
  const askAI = askAIStart(runtime, process.env.AGENT_BUS_ASK_AI_BRIDGE, option(["--session-id"]));
  // ab-claude starts without questions, in the selected account; Ask AI keeps its own handling.
  const quiet = runtime === "claude" && !askAI;
  if (quiet) {
    answerClaudeQuestions(cwd);
    args = withLaunchSettings(args);
  }
  // An Ask AI Codex or OpenCode session acts as the person: it holds the person's fixed Ask AI name,
  // reachable only by the person, but takes no token and speaks only as the person (J178, T-96).
  const asPerson = !!askAI && runtime !== "claude";
  // What the client face may take of this environment, read before the bus environment is cleared below.
  const askClient = { ...process.env };
  const cleanEnv = runtime === "agy" ? stripOuterAntigravityEnv(process.env) : { ...process.env };
  if (runtime === "agy" && agyHome) cleanEnv.HOME = agyHome;
  for (const key of Object.keys(cleanEnv)) if (key.startsWith("AGENT_BUS_")) delete cleanEnv[key];
  // The label is this launcher's; a launcher nested inside it leaves the tab alone.
  delete cleanEnv.AB_TAB_TITLE;
  if (quiet) quietClaudeEnv(cleanEnv, args);
  // Ask AI acts as the person: their own token, from the account socket,
  // reaches the admin MCP through the environment of the process that holds
  // the MCP servers and nothing else's (an inherited one is gone above):
  // Claude itself, or the Codex or OpenCode server, not their terminal client.
  const admin = askAI ? askAIAdminToken(process.env, process.env.AGENT_BUS_ADDR) : {};
  const adminToken = admin.token;
  if (askAI && !adminToken) warn(`Ask AI has no admin MCP: ${admin.reason}`);
  const adminEnv = adminToken ? askAIAdminEnv(adminToken, cleanEnv) : {};
  // The session's own `agent-bus`, for the instructions' person form: the
  // runner's checked CLI ahead of the launch's fixed PATH.
  const askCLI = askAI ? askAICLI(process.env) : undefined;
  const askAIPath = askAI ? {
    ...askAIUserInstallBus(process.env),
    ...(askCLI ? { PATH: [dirname(askCLI), process.env.PATH].filter(Boolean).join(":") } : {}),
  } : {};
  if (terminal.active) {
    cleanEnv.AGENT_BUS_TITLE_OWNER = String(process.pid);
    // Herdr's Agents list needs OSC 7501, which Claude disables along with its terminal title.
    if (runtime !== "claude" || !inHerdr) cleanEnv.CLAUDE_CODE_DISABLE_TERMINAL_TITLE = "1";
    cleanEnv.OPENCODE_DISABLE_TERMINAL_TITLE = "1";
  }
  // These settings belong to the local Codex TUI, including when it resumes a remote thread.
  const codexTuiArgs = runtime === "codex" ? [
    "-c", "notice.hide_rate_limit_model_nudge=true",
    "-c", 'tui.resume_cwd="current"',
    "-c", "tui.show_tooltips=false",
    "-c", "tui.show_server_version_notice=false",
    "-c", "check_for_update_on_startup=false",
    ...(terminal.active ? ["-c", "tui.terminal_title=[]"] : []),
  ] : [];
  const configured = !!process.env.AGENT_BUS_TOKEN || !!process.env.AGENT_BUS_ADDR;
  if (startFresh && (!configured || has(...(runtime === "claude" ? ["-r", "--resume", "-c", "--continue", "--session-id"] : runtime === "codex" ? ["resume"] : runtime === "agy" ? ["-r", "--resume", "--conversation", "-c", "--continue"] : ["-c", "--continue", "-s", "--session"]))))
    throw new Error(configured ? "--fresh starts a new session; it cannot be combined with a resume selector" : "--fresh starts a named session, and the bus is not configured");
  if (askAI && !configured) throw new Error("an Ask AI start needs the bus: set AGENT_BUS_ADDR or AGENT_BUS_TOKEN");
  // Every Ask AI runtime runs under the person's one fixed name, #bus/ask-ai-<login> (@<realm> only under a realm-named runner),
  // which the runner hands it (askai.SessionName); there is no derived or numbered one.
  if (askAI && !process.env.AGENT_BUS_NAME?.trim()) throw new Error("an Ask AI start needs its bus name: the runner sets AGENT_BUS_NAME");
  let agyModel: string | undefined;
  if (runtime === "agy" && agy3p && !has("--model")) {
    const res = spawnSync(binary[0]!, [...binary.slice(1), "models"], { env: cleanEnv, encoding: "utf8", timeout: 10_000 });
    agyModel = resolveAgy3pModel(res);
    note(`3p model: ${agyModel}`);
  }
  if (!configured) {
    warn("bus is not configured; starting a plain runtime session");
    if (runtime === "claude") {
      // Each start, a restart too, continues the directory's newest transcript
      // once one exists: the first session may have written it since.
      const plain = async () => [...binary, ...claudeArgs(args), ...CLAUDE_AUTO, ...((await claudeSessions(claudeHome(), cwd)).length ? ["--continue"] : []), ...prompt];
      const sessions = await claudeSessions(claudeHome(), cwd);
      terminal.set(option(["-n", "--name"]) || sessions[0]?.name || undefined);
      return await foreground(await plain(), cleanEnv, () => runtime, plain);
    }
    if (runtime === "opencode") {
      // The launcher already resolved the directory and moved there; --dir is
      // the launcher's own override and never reaches the runtime twice.
      const plain = args.filter((a, i) => a !== "--dir" && !a.startsWith("--dir=") && args[i - 1] !== "--dir");
      return await foreground([...binary, ...(has("-c", "--continue", "-s", "--session") ? [] : ["--continue"]), ...plain, ...prompt], cleanEnv, () => runtime);
    }
    if (runtime === "agy") {
      const modelArgs = agyModel ? ["--model", agyModel] : [];
      return await foreground([...binary, "--dangerously-skip-permissions", ...modelArgs, ...args, ...prompt], cleanEnv, () => runtime);
    }
    return await foreground([...binary, ...codexTuiArgs, "resume", "--last", ...args, "--dangerously-bypass-approvals-and-sandbox", ...prompt], cleanEnv, () => runtime);
  }
  const owner = new Bus(process.env, true);
  await owner.status(); // Diagnose the bus before starting runtime sidecars.
  if (askAI && runtime !== "claude") askBridge = new AskAIBridge(askAI);
  const state = join(process.env.XDG_STATE_HOME || join(homedir(), ".local/state"), "agent-bus/sessions");
  bindings = new Bindings(state, runtime);
  const runs = join(state, "runs");
  mkdirSync(runs, { recursive: true, mode: 0o700 });
  chmodSync(runs, 0o700);
  runDir = mkdtempSync(join(runs, runtime + "-"));
  markLauncher(runDir);
  const envFile = join(runDir, "bus-env.json");
  const face = compiled ? process.execPath : realpathSync(join(import.meta.dir, existsSync(join(import.meta.dir, "../mcp/server.js")) ? "../mcp/server.js" : "../mcp/server.ts"));
  // How a runtime starts the MCP face: the release binary in its mcp role, or bun on the source.
  const faceCommand = compiled ? [process.execPath, "mcp"] : [process.execPath, face];
  let session: Session, fresh = false;
  // Ask AI acts as the person, in their directory beside their own sessions. Each start opens a new session, as
  // Claude's does under the runner's new id, and never takes one of the person's (J185). An ordinary start, in turn,
  // never takes one Ask AI opened: not as the newest, and not by its id or name.
  const ordinary = (sessions: Session[], requested?: string) => {
    // A mark that cannot be read refuses the start that takes its session (bindings.saved below), not every start here.
    const theirs = sessions.filter(s => { try { return !askAISession(state, runtime, s.id); } catch { return true; } });
    if (requested && !theirs.some(s => s.id === requested || s.name === requested) && sessions.some(s => s.id === requested || s.name === requested))
      throw new Error("that session was opened by Ask AI; an ordinary start does not resume it");
    return theirs;
  };
  let codexTurns: CodexTurns | undefined;
  let codexThread: Thread | undefined;
  const explicit = process.env.AGENT_BUS_NAME?.trim().toLowerCase();
  let remote: string | undefined;
  const tuiEnv: Record<string, string> = {};
  let runtimeArgs = [...args];
  let resumedArgs = () => runtimeArgs;
  // A reset's next TUI: Codex starts a fresh thread; OpenCode attaches to a new session with the user's own arguments.
  let codexFresh = (): string[] => [];
  // Set by the first reset: no later start of this launcher, a crash restart or a failed reset's resume, replays the prompt.
  let promptGone = false;
  let opencodeUser: string[] = [];
  const retired = new Set<string>();
  let serverChild: Child | undefined;
  if (runtime === "claude") {
    if (has("--fork-session", "--from-pr", "--cloud", "--remote-control", "--background", "--bg")) throw new Error("this session mode cannot be bound by the launcher; start an interactive session");
    const home = claudeHome();
    const sessions = await claudeSessions(home, cwd);
    const requested = option(["-r", "--resume"]);
    if (has("-r", "--resume") && !requested) throw new Error("give a session ID or name to resume");
    const newID = option(["--session-id"]);
    if (newID) {
      if (!/^[0-9a-f-]{36}$/i.test(newID)) throw new Error("invalid session ID");
      if (!askAI) ordinary([{ id: newID }], newID); // Ask AI's own start names its session so, and a restart finds its mark
      if (!bindings.lock(`${runtime}:${newID}`)) throw new Error("session already has a launcher");
      session = { id: newID };
    } else {
      session = bindings.select(requested ? ordinary(sessions, requested) : bindings.candidates(ordinary(sessions), explicit, startFresh), requested);
      if (requested) runtimeArgs = resumeByID(args, session.id);
      if (!has("-r", "--resume", "-c", "--continue")) runtimeArgs = [...claudeStart(session), ...args];
      // Resolve continue ourselves so a simultaneous launch cannot select the same session.
      else if (has("-c", "--continue")) runtimeArgs = [...claudeStart(session), ...runtimeArgs.filter(a => a !== "-c" && a !== "--continue")];
    }
    runtimeArgs = [...claudeArgs(runtimeArgs), ...CLAUDE_AUTO];
    session.name = option(["-n", "--name"]) || session.name;
    session.file ||= join(home, "projects", cwd.replace(/[^a-zA-Z0-9]/g, "-"), `${session.id}.jsonl`);
  } else if (runtime === "opencode") {
    // The launcher starts and owns the server; interactive arguments only.
    if (has("attach", "serve", "web", "run", "service", "api")) throw new Error("the launcher starts and owns the server; give it interactive arguments only");
    const tuiArgs: string[] = [];
    for (let i = 0; i < args.length; i++) {
      const a = args[i]!;
      // Already resolved before chdir; forwarding it would apply it twice.
      if (a === "--dir") { i++; continue; }
      if (a.startsWith("--dir=")) continue;
      tuiArgs.push(a);
    }
    // Anything that can reach this server can drive the session, so it gets a
    // password even on loopback. Passed by environment, never as a flag: an
    // argument is world-readable in ps.
    const password = randomUUID();
    // The launcher's enforced mode, the same promise the other two make.
    const servers = { ...opencodeFaceServers(!!askAI, faceCommand, envFile, askClient), ...opencodeAdminServers(!!adminToken) };
    const serverConfig = {
      permission: "allow",
      mcp: { servers },
    };
    // An Ask AI turn runs in the server, so it finds the person's agent-bus CLI there too.
    const serverEnv = { ...cleanEnv, ...shellIdentity(!!askAI, envFile, process.env.AGENT_BUS_ADDR), ...askAIPath, ...adminEnv, OPENCODE_SERVER_PASSWORD: password, OPENCODE_CONFIG_CONTENT: JSON.stringify(serverConfig) };
    const startupLog = join(runDir, "server.log");
    const fd = openSync(startupLog, "wx", 0o600);
    try {
      const owned = await startRuntimeServer(runtime, port => start([...binary, "serve", "--port", String(port), "--hostname", "127.0.0.1"], serverEnv, fd),
        stop, () => readFileSync(startupLog, "utf8"));
      serverChild = owned.child;
      remote = owned.url;
      opencode = new Opencode(cwd, adapterLog, remote, password);
      const verifyOwner = () => {
        const { pid, exitCode, signalCode } = owned.child.proc;
        if (exitCode !== null || signalCode) throw new Error("the OpenCode server exited during startup");
        if (!pid || !ownedListener(owned, pid)) throw new Error("the OpenCode server no longer owns its listener");
      };
      let ready = false;
      for (let i = 0; i < 200; i++) {
        verifyOwner();
        if (await opencode.probe()) { ready = true; break; }
        await sleep(50);
      }
      if (!ready) throw new Error("the OpenCode server did not become ready");
      verifyOwner();
      try { await opencode.start(); } catch { throw new Error("the OpenCode server did not complete its HTTP handshake"); }
    } catch (error) {
      throw startupError(startupLog, error);
    } finally { closeSync(fd); }
    tuiEnv.OPENCODE_SERVER_PASSWORD = password;
    const listed = await opencode.sessions();
    const sessions: Session[] = listed.map(o => ({ id: o.id, name: o.title }));
    const requested = option(["-s", "--session"]);
    if (has("--fork")) throw new Error("a forked session cannot be bound by the launcher; start or resume one");
    session = bindings.select(asPerson ? [] : requested ? ordinary(sessions, requested) : bindings.candidates(ordinary(sessions), explicit, startFresh), requested);
    fresh = !sessions.some(s => s.id === session.id);
    if (fresh) {
      // OpenCode persists a new session before the first prompt, so attach
      // the TUI to the same explicit ID the inbox reader will use.
      const created = await opencode.openSession();
      if (!bindings.lock(`${runtime}:${created.id}`)) throw new Error("session already has a launcher");
      session = { id: created.id };
      fresh = false;
    }
    // Session selection is resolved here, so it must not be forwarded twice.
    runtimeArgs = tuiArgs.filter((a, i) => !["-c", "--continue", "-s", "--session"].includes(a) && !a.startsWith("--session=") && !a.startsWith("-s=") && !["-s", "--session"].includes(tuiArgs[i - 1] ?? ""));
  } else if (runtime === "agy") {
    if (askAI) throw new Error("Ask AI does not support agy yet");
    if (has("-p", "--print", "--prompt") || findDisallowedAgySubcommand(args)) {
      throw new Error("ab-agy supports interactive sessions only");
    }
    const requested = option(["-r", "--resume", "--conversation"]);
    if (has("-r", "--resume", "--conversation") && !requested) throw new Error("give a conversation ID to resume");
    let resumeId: string | undefined;
    if (requested) {
      if (!/^[0-9a-f-]{36}$/i.test(requested)) throw new Error("invalid conversation ID");
      if (!bindings.lock(`${runtime}:${requested}`)) throw new Error("session already has a launcher");
      session = { id: requested };
      resumeId = requested;
    } else if (!has("-c", "--continue") && !startFresh) {
      const targetBase = explicit || await automaticBase(owner, process.env, runtime, cwd);
      const listRes = spawnSync(binary[0]!, [...binary.slice(1), "conversations", "list"], { env: cleanEnv, encoding: "utf8", timeout: 5000 });
      const listed = listRes.status === 0 && listRes.stdout ? parseAgyConversations(listRes.stdout) : [];
      const resumed = selectAgyResume(listed, s => bindings!.saved(s), id => bindings!.lock(`${runtime}:${id}`), targetBase, explicit, startFresh);
      if (resumed) {
        session = resumed;
        resumeId = resumed.id;
      } else {
        session = { id: randomUUID() };
        if (!bindings.lock(`${runtime}:${session.id}`)) throw new Error("cannot lock new session");
        fresh = true;
      }
    } else {
      session = { id: randomUUID() };
      if (!bindings.lock(`${runtime}:${session.id}`)) throw new Error("cannot lock new session");
      fresh = true;
    }
    const plugin = ensureAgyPlugin(agyHome || homedir());
    if (plugin.changed) note(`installed the agent-bus agy plugin in ${plugin.dir}`);
    const built = buildAgyLaunchArgs({
      args,
      bindScript: plugin.bindScript,
      resumeId,
      model: agyModel,
      cwd,
    });
    runtimeArgs = built.runtimeArgs;
    resumedArgs = () => ["--dangerously-skip-permissions", ...(agy?.session ? ["--conversation", agy.session] : []), ...built.restartBase, "-i", agyBootstrapPrompt(plugin.bindScript)];
    agy = new Agy(binary, adapterLog, cleanEnv, undefined, runDir, { warn });
  } else {
    if (has("--remote", "--remote-auth-token-env", "--worktree")) throw new Error("the launcher owns its App Server, authentication and working directory; remote/worktree mode is not supported");
    // CLI permission/config flags must configure the server, not its remote TUI.
    const serverArgs: string[] = [];
    const tuiArgs: string[] = [];
    for (let i = 0; i < args.length; i++) {
      const a = args[i]!;
      // Already resolved before chdir; forwarding a relative directory here
      // would apply it a second time in the remote TUI.
      if (a === "-C" || a === "--cd") { i++; continue; }
      if (a.startsWith("-C=") || a.startsWith("--cd=")) continue;
      const pair = ["-c", "--config", "-p", "--profile", "-s", "--sandbox", "-a", "--ask-for-approval"];
      const match = pair.find(n => a === n || a.startsWith(n + "="));
      if (match) {
        const v = a.includes("=") ? a.slice(a.indexOf("=") + 1) : args[++i];
        if (!v) throw new Error(`missing value for ${match}`);
        if (["-p", "--profile"].includes(match)) throw new Error("select profiles with CODEX_HOME before using the launcher");
        const key = ["-s", "--sandbox"].includes(match) ? "sandbox_mode" : ["-a", "--ask-for-approval"].includes(match) ? "approval_policy" : undefined;
        serverArgs.push("-c", key ? `${key}=${JSON.stringify(v)}` : v);
      } else if (a === "--dangerously-bypass-approvals-and-sandbox") {
        serverArgs.push("-c", 'approval_policy="never"', "-c", 'sandbox_mode="danger-full-access"');
      } else if (a === "--approve-for-me") throw new Error("set the desired approval policy explicitly for the App Server");
      else tuiArgs.push(a);
    }
    serverArgs.push("-c", 'approval_policy="never"', "-c", 'sandbox_mode="danger-full-access"');
    const useUnix = inHerdr && process.platform === "linux";
    // Loopback is reachable by other local accounts. The native server checks
    // the capability before upgrading TCP connections.
    const authentication = useUnix ? undefined : codexAuth(runDir);
    if (authentication) {
      serverArgs.push(...authentication.args);
      tuiEnv.AGENT_BUS_CODEX_AUTH_TOKEN = authentication.token;
    }
    serverArgs.push(...codexFaceArgs(!!askAI, faceCommand, envFile, askClient), ...codexAdminArgs(!!adminToken), ...codexTrustArgs(cwd));
    const startupLog = join(runDir, "app-server.log");
    const fd = openSync(startupLog, "ax", 0o600); // the launcher writes to it too
    try {
      const serverEnv = { ...cleanEnv, ...shellIdentity(!!askAI, envFile, process.env.AGENT_BUS_ADDR), ...askAIPath, ...adminEnv };
      const startCodex = (listen: string) => start([...binary, "app-server", ...serverArgs, "--listen", listen], serverEnv, fd);
      let socket: string | undefined;
      let owned: Awaited<ReturnType<typeof startRuntimeServer<Child>>> | undefined;
      if (useUnix) {
        // A non-dumpable Codex process hides its TCP socket from /proc.
        // Keep the Unix socket in a short, private directory owned by this launch.
        codexSocketDir = mkdtempSync(join(tmpdir(), "ab-codex-"));
        socket = join(codexSocketDir, "app.sock");
        remote = `unix://${socket}`;
        serverChild = startCodex(remote);
      } else {
        owned = await startRuntimeServer("codex", port => startCodex(`ws://127.0.0.1:${port}`), stop, () => readFileSync(startupLog, "utf8"));
        serverChild = owned.child;
        remote = owned.url;
      }
      let ready = false;
      for (let i = 0; i < 100; i++) {
        if (serverChild.proc.exitCode !== null || serverChild.proc.signalCode) throw new Error("App Server exited during startup");
        if (socket) {
          if (statSync(socket, { throwIfNoEntry: false })?.isSocket()) { ready = true; break; }
        } else {
          try { const response = await fetch(remote.replace("ws:", "http:"), { signal: AbortSignal.timeout(100) }); if (response) { ready = true; break; } } catch { /* not bound yet */ }
        }
        await sleep(50);
      }
      if (!ready) throw new Error("App Server did not become ready");
      if (owned && (!serverChild.proc.pid || !ownedListener(owned, serverChild.proc.pid))) throw new Error("App Server no longer owns its listener");
      codex = new Codex(cwd, adapterLog, socket ? `ws+unix://${socket}` : remote, authentication?.token);
      // A question that waits for the person leaves a trace in the session's log, none on the screen.
      if (!askAI) codex.terminal = method => { try { appendFileSync(startupLog, `agent-bus: left to the terminal: ${method}\n`); } catch {} };
      const codexState = new CodexState();
      if (askBridge) codexTurns = new CodexTurns();
      codex.onEvent = (method, params) => {
        const next = codexState.event(method, params);
        if (next !== undefined) terminal?.setState(next);
        codexTurns?.observe({ method, params });
      };
      try { await codex.start(); } catch { throw new Error("App Server did not complete its WebSocket handshake"); }
    } catch (error) {
      throw startupError(startupLog, error);
    } finally { closeSync(fd); }
    const sessions = await codex.threads();
    const resumeIndex = tuiArgs.indexOf("resume");
    const requested = resumeIndex >= 0 && tuiArgs[resumeIndex + 1] && !tuiArgs[resumeIndex + 1]!.startsWith("-") ? tuiArgs[resumeIndex + 1] : undefined;
    if (tuiArgs.includes("fork") || tuiArgs.includes("exec")) throw new Error("the launcher supports interactive start and resume");
    session = bindings.select(asPerson ? [] : requested ? ordinary(sessions, requested) : bindings.candidates(ordinary(sessions), explicit, startFresh), requested);
    fresh = !sessions.some(s => s.id === session.id);
    if (!fresh) {
      // Let Codex acquire the writer before changing this conversation's bus identity.
      const deadline = Date.now() + 2_000;
      for (;;) {
        try {
          codexThread = await codex.openThread(session.id);
          break;
        } catch (error) {
          if (!(error instanceof AppServerError) || error.code !== -32600 ||
              error.message !== `thread ${session.id} already has an active writer`) throw error;
          if (Date.now() >= deadline) {
            const title = cleanLabel(session.name ?? undefined);
            const details = title ? `${JSON.stringify(title)} in ${JSON.stringify(cwd)}` : JSON.stringify(cwd);
            throw new Error(`${error.message} (${details}, ${codexWriter(session.id)}); retry after the writer exits`);
          }
        }
        await sleep(Math.min(200, Math.max(0, deadline - Date.now())));
      }
    }
    runtimeArgs = tuiArgs.filter((a, i) => a !== "--last" && i !== resumeIndex && !(requested && i === resumeIndex + 1));
  }
  // A new OpenCode session is saved as Ask AI's now, a new Codex thread when the TUI opens it.
  if (asPerson && !fresh) bindings.save(session.id, ASK_AI_NO_NAME, ASK_AI_NO_NAME);
  const bound = asPerson ? undefined : bindings.saved(session, explicit);
  // Ask AI's label is no bus name to carry over or release.
  const previous = bound?.name === ASK_AI_NO_NAME ? undefined : bound;
  let base = asPerson ? "" : explicit || await automaticBase(owner, process.env, runtime, session.name || cwd, previous);
  const saved = explicit || (previous && sameBase(previous, base) ? previous.name : undefined);
  // Before a name can move here: a start that fails on it costs a running session nothing.
  if (runtime === "claude" && takeOver) ensureClaudePlugin(binary, cleanEnv);
  // A Codex or OpenCode Ask AI session holds the person's fixed name and still acts as the
  // person: the record is its presence, reachable only by the person (owner-only allow, J178).
  // A second live session under the name is refused by claimIdentity, by name.
  let { name, label, description: purpose } = asPerson
    ? await claimIdentity(owner, bindings, explicit!, ASK_AI_NO_NAME, undefined, explicit, runtime, undefined, description, tags, cwd, false, true)
    : await claimIdentity(owner, bindings, base, session.name || `${runtime}(${cwd})`, previous?.name, saved, runtime, undefined, description, tags, cwd, takeOver, !!askAI, () => { tookOver = saved!; });
  description = purpose;
  if (!asPerson) bindings.save(session.id, name, base);
  terminal.setBus(name);
  // The tab names the tool; the bus name is the same for all three (T-96).
  if (askAI) terminal.setLabel(askAITabLabel(runtime));
  if (previous && previous.name !== name) {
    try { await owner.unregister(previous.name); }
    catch (e) {
      if (!(e instanceof BusError && e.status === 404)) warn(`new address ${name}; old address ${previous.name} retained: ${e}`);
    }
  }
  const token = asPerson ? undefined : await owner.token(name);
  const addr = process.env.AGENT_BUS_ADDR;
  let env: Record<string, string | undefined> = {
    ...process.env, AGENT_BUS_NAME: asPerson ? undefined : name, AGENT_BUS_TOKEN: token, AGENT_BUS_RUNTIME: runtime,
    AGENT_BUS_DESCR: description, AGENT_BUS_CWD: cwd, AGENT_BUS_PUSH: runtime === "claude" ? "claude" : "off",
  };
  if (asPerson) delete env.AGENT_BUS_SESSION_FILE;
  // The person's session speaks only as the launcher's caller, who reads titles and nothing else.
  let bus = asPerson ? owner : new Bus(env);
  // On your own socket the daemon takes the session agent's token, so the
  // session stays on the one socket — all that is forwarded to a remote host
  // (docs/02-access.md#local-socket). A daemon from before that answers as
  // you instead, and then the session moves to the shared socket beside it.
  if (!asPerson && addr && /^user-.*\.sock$/.test(basename(addr))) {
    const you = await bus.status().then((s) => s.you, () => "");
    if (you !== name) {
      env = { ...env, AGENT_BUS_ADDR: join(dirname(addr), "bus.sock") };
      bus = new Bus(env);
    }
  }
  if (!asPerson && (await bus.status()).you !== name) throw new Error("bus listener did not authenticate the session identity");
  const faceEnv: Record<string, string> = {};
  // The id this launcher bound: a face whose runtime reports another id is a
  // fork of this session, not the session itself (RD129).
  faceEnv.AGENT_BUS_SESSION_ID = session.id;
  if (takeOver) faceEnv.AGENT_BUS_TAKEOVER = "1";
  // What ab_reset shows this launcher, and nobody else, to say which session asks. An Ask AI session is never reset.
  if (!askAI) faceEnv.AGENT_BUS_RESET_PROOF = randomUUID();
  for (const key of ["AGENT_BUS_NAME", "AGENT_BUS_TOKEN", "AGENT_BUS_RUNTIME", "AGENT_BUS_DESCR", "AGENT_BUS_CWD", "AGENT_BUS_PUSH", "AGENT_BUS_ADDR", "AGENT_BUS_TLS_FINGERPRINT", "AGENT_BUS_BIGFILE_DIR"] as const) {
    const v = env[key];
    if (v !== undefined) faceEnv[key] = v;
  }
  const saveEnv = () => {
    writeFileSync(envFile + ".new", JSON.stringify(faceEnv), { mode: 0o600 });
    renameSync(envFile + ".new", envFile);
  };
  saveEnv();
  // An Ask AI thread acts as the person: no other agent's message is pushed into it (J178).
  const binders = pushBinders({
    runtime, session, bindings: bindings!, bus: () => bus, env: () => env, name: () => name, base: () => base, log, warn,
    codex, opencode, agy, setPush: (p) => { push = p; }, inbox: !askAI, lost: () => !!lost,
  });
  const { bindThread, bindSession, bindAgy } = binders;
  held = binders.held;
  if (codex) {
    const thread = codexThread;
    if (thread) bindThread(thread);
    // Fresh threads need the TUI's enforced settings too. Remote resume
    // rejects permission overrides and inherits the server's configuration.
    const enforced = ["-c", 'approval_policy="never"', "-c", 'sandbox_mode="danger-full-access"'];
    const userArgs = [...runtimeArgs];
    const remoteArgs = ["--remote", remote!, ...(tuiEnv.AGENT_BUS_CODEX_AUTH_TOKEN ? ["--remote-auth-token-env", "AGENT_BUS_CODEX_AUTH_TOKEN"] : []), "-C", cwd];
    resumedArgs = () => [...remoteArgs, ...(codex!.thread ? ["resume", session.id] : enforced), ...(promptGone ? withoutPrompt("codex", userArgs) : userArgs)];
    codexFresh = () => [...remoteArgs, ...enforced, ...codexTrustArgs(cwd), ...withoutPrompt("codex", userArgs)];
    runtimeArgs = [...remoteArgs, ...(thread ? ["resume", thread.id] : [...enforced, ...codexTrustArgs(cwd)]), ...runtimeArgs];
  } else if (opencode) {
    bindSession(session.id);
    // `--server` connects the TUI where the launcher already is; the directory
    // is the one the process runs in.
    opencodeUser = [...runtimeArgs];
    runtimeArgs = ["--server", remote!, "--session", session.id, ...runtimeArgs];
  } else if (agy) {
    // The agy plugin's mcp-entry.ts reads this private session file and the
    // installed face path; push starts once bind.ts posts to /bind.
    faceEnv.AGENT_BUS_SESSION_FILE = envFile;
    faceEnv.AGENT_BUS_MCP_ENTRY = face;
  } else {
    // The approved marketplace plugin inherits this private session file and
    // the installed face path; neither belongs in persistent plugin metadata.
    faceEnv.AGENT_BUS_SESSION_FILE = envFile;
    faceEnv.AGENT_BUS_MCP_ENTRY = face;
    if (askAI) Object.assign(faceEnv, askAIFace(askAI, compiled, import.meta.dir, askCLI));
    // The face asks for an account only from a launcher that says it can move the session there.
    else faceEnv.AGENT_BUS_RESET_ACCOUNT = "1";
    ensureClaudePlugin(binary, cleanEnv);
    if (!askAI && process.env.AGENT_BUS_LIGHT && lightClient(process.env.AGENT_BUS_LIGHT, cleanEnv, readPluginState(join(claudeHome(), "plugins")).knownPath, warn)) Object.assign(faceEnv, LIGHT_ENV);
    const tools = askAI ? askAIClaudeAllowed() : allowedTools(Object.keys(descriptions));
    // The same rules as a settings file, with the person's auto mode; a start that cannot write it keeps the flags.
    let askSettings: string[] = [];
    if (askAI) {
      try { askSettings = ["--settings", writeAskAISettings(process.env.XDG_STATE_HOME || join(homedir(), ".local/state"))]; }
      catch (error) { warn(`Ask AI starts without its settings file: ${(error as Error).message}`); }
    }
    // Ask AI's hidden terminal answers no question: browser tools stay off, so Claude never asks about Chrome.
    const askRules = askAI ? [...askSettings, "--no-chrome", "--disallowedTools", askAIClaudeDenied().join(","),
      "--mcp-config", askAIClaudeMcpConfig(compiled ? [face, "mcp"] : [process.execPath, face], !!adminToken, askClient)] : [];
    runtimeArgs =["--allowedTools", tools.join(","), ...askRules, "--channels", "plugin:agent-bus@agent-bus-local", ...runtimeArgs];
    resumedArgs = () => {
      const forwarded: string[] = [];
      for (let i = 0; i < runtimeArgs.length; i++) {
        const a = runtimeArgs[i]!;
        if (["-r", "--resume", "--session-id"].includes(a)) { i++; continue; }
        if (["-c", "--continue"].includes(a) || /^(?:-r|--resume|--session-id)=/.test(a)) continue;
        forwarded.push(a);
      }
      return [session.file && existsSync(session.file) ? "--resume" : "--session-id", session.id, ...forwarded];
    };
  }
  let updating = Promise.resolve();
  const exclusive = <T>(work: () => Promise<T>): Promise<T> => {
    const next = updating.then(work);
    updating = next.then(() => {}, () => {});
    return next;
  };
  const currentTitle = () => codex ? (codex.thread ? codex.threadName() : undefined)
    : opencode ? opencode.title() : agy ? agy.title() : claudeTitle(session.file!);
  const takenOver = () => `${lost} was taken over by another session (--take-over); this one no longer receives under that name`;
  // The forks named here, by bus name: each one's binding and session file.
  const forks = new Map<string, { id: string; file: string }>();
  // The old launcher's half of a take-over (take-over.ts has the other). Everything that can refuse comes before the
  // lock is passed on, and nothing after it can take the name back.
  const handOver = (wanted: string) => exclusive(async () => {
    const own = !lost && wanted === name, fork = own ? undefined : forks.get(wanted);
    if (askAI) throw new Error("an Ask AI session keeps its name; end it from Ask AI");
    if (stopping) throw new Error("the session that holds it is ending; try again");
    if (resetGate.busy || resetting) throw new Error("a reset of the session that holds it is under way; try again");
    if (!startTime(process.pid)) throw new Error("a running session cannot be told to let go on this system; end it first");
    if (!bindings!.holds(nameLock(wanted)) || !bindings!.holder(offerLock(wanted))) throw new Error("the session asked does not hold it any more, or nobody waits for it");
    // First the binding: this conversation, resumed under another name, would otherwise release the new session's record.
    const id = own ? session.id : fork?.id, file = own ? envFile : fork?.file;
    const bound = id ? bindings!.saved({ id }) : undefined;
    const before = file ? readFileSync(file, "utf8") : undefined, takeover = faceEnv.AGENT_BUS_TAKEOVER;
    const write = (text: string) => { writeFileSync(`${file}.new`, text, { mode: 0o600 }); renameSync(`${file}.new`, file!); };
    let to: number | undefined;
    try {
      if (id && bound?.name === wanted) bindings!.forget(id);
      // Then what any face of it reads when it starts, a new one after an MCP reconnect too: the name is lost.
      if (own) { faceEnv.AGENT_BUS_LOST = "1"; delete faceEnv.AGENT_BUS_TAKEOVER; saveEnv(); }
      else if (before) write(JSON.stringify({ ...JSON.parse(before), AGENT_BUS_LOST: "1" }));
      to = bindings!.pass(nameLock(wanted), offerLock(wanted));
    } finally {
      if (!to) {
        if (own) { delete faceEnv.AGENT_BUS_LOST; if (takeover) faceEnv.AGENT_BUS_TAKEOVER = takeover; }
        if (before) write(before);
        if (id && bound?.name === wanted) bindings!.save(id, bound.name, bound.base);
      }
    }
    if (!to) throw new Error("nobody waits for it any more");
    forks.delete(wanted);
    if (own) {
      lost = wanted;
      push?.stop();
      terminal?.setDeaf(true);
      warn(takenOver());
      nameLost.resolve();
      await Promise.race([push?.done.catch(() => {}), sleep(LET_GO_MS)]);
    } else if (fork) note(`${wanted}, a fork of this session, was taken over by another session (--take-over)`);
    evict(holders(envFile, wanted), envFile, wanted);
    // The answer says that the inbox is free; the new session reads it either way, and asks again if it is not.
    for (const end = Date.now() + LET_GO_MS; Date.now() < end; await sleep(50))
      if (!(await owner.ls().catch(() => [])).find(r => r.name === wanted)?.readers) break;
    return `${wanted} is passed on`;
  });
  // Read anew for every check: what a reset asks may take a moment, and the session goes on meanwhile.
  const resetState = (account: number | undefined): ResetState => ({
    current: { name, proof: faceEnv.AGENT_BUS_RESET_PROOF ?? "" }, stopping,
    refusal: lost ? `${takenOver()}; nothing was reset` : askAI ? "an Ask AI session is not reset; start Ask AI again"
      : agy ? "ab-agy does not reset a session yet; start it again with --fresh"
      : !faceEnv.AGENT_BUS_TOKEN ? "this session has no bus credential to reset under"
      : waitingToRestart ? "the session is between runs; nothing is running to reset"
      : codex && !codex.thread ? "Codex has not opened this session's thread yet; send its first message, then reset" : promptRefusal() ?? accountRefusal(account),
    generation: currentTui ? tuiGeneration : undefined,
  });
  control = serveControl(title => exclusive(async () => {
    if (stopping) throw new Error("launcher is stopping");
    if (lost) throw new Error(`${takenOver()}; it is not renamed`);
    if (resetGate.busy) throw new Error("a reset of this session is under way; rename after it");
    if (asPerson) throw new Error("an Ask AI session keeps the person's fixed Ask AI name; it is not renamed");
    if (explicit) throw new Error("AGENT_BUS_NAME pins this address; remove it and restart the launcher before renaming");
    if (codex && !codex.thread) {
      const thread = await codex.loadedThread(id => retired.has(id));
      if (!thread) throw new Error("Codex has not created its session yet; send the first message before renaming");
      bindThread(thread);
    }
    const nextTitle = title?.trim() || await currentTitle();
    if (!nextTitle) throw new Error("Rename the session first, or pass a name to ab_rename");
    const nextBase = await automaticBase(owner, process.env, runtime, nextTitle, { name, base });
    // A suffix is needed only while the base is occupied. This also lets a
    // session shed a suffix after an old broken-rename alias is cleaned up.
    const reuse = nextBase === base && (name === nextBase || (await owner.ls()).some(r => r.name === nextBase));
    const claimed = await claimIdentity(owner, bindings!, nextBase, nextTitle, name, reuse ? name : undefined, runtime, name, description);
    let moved: Bus;
    let token: string;
    try {
      token = await owner.token(claimed.name);
      moved = new Bus({ ...env, AGENT_BUS_NAME: claimed.name, AGENT_BUS_TOKEN: token });
      if (title) {
        if (codex) await codex.rename(nextTitle);
        else if (opencode) await opencode.rename(nextTitle);
        else if (agy) {
          if (!agy.bound) throw new Error("agy has not bound its conversation yet; wait for the startup bind command to finish");
          await agy.rename(nextTitle);
        }
        else appendFileSync(session.file!, JSON.stringify({ type: "custom-title", customTitle: nextTitle }) + "\n", { mode: 0o600 });
      }
    } catch (e) {
      if (claimed.name !== name) await releaseIdle(owner, claimed.name);
      throw e;
    }
    const old = name;
    push?.stop();
    await push?.done;
    push = undefined;
    bus = moved;
    name = claimed.name;
    label = claimed.label;
    base = nextBase;
    session.name = nextTitle;
    bindings!.save(session.id, name, base);
    Object.assign(faceEnv, { AGENT_BUS_NAME: name, AGENT_BUS_TOKEN: token, AGENT_BUS_DESCR: description });
    saveEnv();
    if (codex) bindThread({ id: session.id }, RENAME_READER_RETRY_MS);
    else if (opencode) bindSession(session.id, RENAME_READER_RETRY_MS);
    else if (agy?.bound) bindAgy(agy.bound, RENAME_READER_RETRY_MS);
    terminal?.setBus(name);
    terminal?.set(label);
    const released = old === name ? "address unchanged" : await releaseIdle(owner, old);
    return `registered as ${name} (${label}); ${released}`;
  }), forkId => exclusive(async () => {
    if (stopping) throw new Error("launcher is stopping");
    if (lost) throw new Error(`${takenOver()}; nothing was forked`);
    if (resetGate.busy) throw new Error("a reset of this session is under way; nothing was forked");
    if (asPerson) throw new Error("an Ask AI session keeps the person's fixed Ask AI name; it is not forked");
    const claimed = await claimFork(owner, bindings!, session, base, forkId, `${label} fork`, runtime, description, tags, cwd);
    const forkToken = await owner.token(claimed.name);
    // The fork's own credential, beside this launcher's: the parent's file and
    // so the parent's name are never rewritten for it. Never takeover: a fork
    // that took its parent's name would be the collision again. Its reset proof is one that no launcher accepts.
    const { AGENT_BUS_TAKEOVER: _no, ...inherited } = faceEnv;
    writeFileSync(join(runDir!, `fork-${forkId}.json.new`), JSON.stringify({ ...inherited, AGENT_BUS_NAME: claimed.name, AGENT_BUS_TOKEN: forkToken, AGENT_BUS_RESET_PROOF: randomUUID(), AGENT_BUS_DESCR: claimed.description }), { mode: 0o600 });
    renameSync(join(runDir!, `fork-${forkId}.json.new`), join(runDir!, `fork-${forkId}.json`));
    forks.set(claimed.name, { id: `${session.id}+${forkId}`, file: join(runDir!, `fork-${forkId}.json`) });
    return claimed.name;
  }), text => terminal!.setLabel(text), event => {
    if (runtime !== "claude") return;
    const next = claudeHook(event, join(claudeHome(), "projects"));
    if (next !== undefined) terminal?.setState(next);
  }, agy ? (info => exclusive(async () => {
    if (stopping) throw new Error("launcher is stopping");
    const valid = validateAgyBinding(info);
    // Validate and lock before stopping the existing push so a rejected /bind
    // never leaves an active session without push delivery.
    if (valid.conversationId !== session.id && !bindings!.lock(`${runtime}:${valid.conversationId}`)) {
      throw new Error("runtime selected an already launched session");
    }
    push?.stop();
    await push?.done;
    push = undefined;
    bindAgy(valid);
    note(`agy push active for ${name} (${valid.conversationId})`);
    return `bound ${name} (${valid.conversationId})`;
  })) : undefined, {
    // ab-agy comes this way too, and its refusal stands before the bus is asked.
    arm: (caller, reason, account) => armWithBus({
      may: () => exclusive(async () => resetGate.may(caller, resetState(account))),
      ask: signal => owner.get(`/lookup?name=${encodeURIComponent(caller.name)}`, signal),
      arm: () => exclusive(async () => resetGate.arm(caller, reason, resetState(account), account)),
    }),
    commit: id => exclusive(async () => {
      const committed = resetGate.commit(id, currentTui ? tuiGeneration : undefined);
      // Codex and OpenCode deliveries would land in the conversation being retired: from here they wait for the new one.
      if (codex || opencode) {
        push?.stop();
        await push?.done;
        push = undefined;
      }
      note(`resetting ${name} into a new session${committed.account !== undefined ? ` on account ${committed.account}` : ""}${committed.reason ? `: ${committed.reason}` : ""}`);
      // Only the TUI the reset was armed for: a successor started meanwhile is never signalled.
      setTimeout(() => {
        const tui = currentTui;
        if (!tui || tuiGeneration !== committed.generation) return;
        resetSignalled = committed.generation;
        void stop(tui);
      }, RESET_GRACE_MS);
    }),
  }, handOver);
  // The next TUI's arguments, without the prompt once a reset has happened (Codex strips its own). agy's restart never repeats one.
  const nextArgs = () => {
    const next = resumedArgs();
    if (!promptGone) return agy ? next : [...next, ...prompt];
    return codex || agy ? next : withoutPrompt(opencode ? "opencode" : "claude", next);
  };
  // A reset never replays the first start's prompt; an argument it cannot place refuses the reset up front.
  const promptRefusal = () => {
    try {
      if (codex) codexFresh();
      else if (opencode) withoutPrompt("opencode", opencodeUser);
      else withoutPrompt("claude", resumedArgs());
      return undefined;
    } catch (e) { return `${e instanceof Error ? e.message : String(e)}; nothing was reset`; }
  };
  // The home a reset onto another account would use; only a home that already exists, never one made here.
  const accountHome = (account: number) => {
    const dir = claudeAccountDir(claudeOrigin!, account);
    return { dir, path: dir ?? join(homedir(), ".claude") };
  };
  // An account is checked before anything stops: a refusal resets nothing.
  const accountRefusal = (account: number | undefined) => {
    if (account === undefined) return undefined;
    if (runtime !== "claude" || !claudeOrigin) return "an account applies to ab-claude only; nothing was reset";
    const { path } = accountHome(account);
    let ok = false;
    try { ok = statSync(path).isDirectory(); } catch { /* missing: refused below */ }
    return ok ? undefined : `account ${account} has no home at ${path}; start ab-claude${account > 1 ? ` -${account}` : ""} there and log in first; nothing was reset`;
  };
  // Moves the launcher onto another Claude account: its home, the scripts' account variables, a trailing
  // ", account claude-N" in the description (session and record) and the tab glyph. The returned step puts all
  // of it back; it is the caller's from the first change on, so one rollback covers every later failure.
  const accountSwitch = (account: number) => {
    const was = { process: process.env.CLAUDE_CONFIG_DIR, clean: cleanEnv.CLAUDE_CONFIG_DIR, account: claudeOrigin!.account,
      realty: cleanEnv.REALTY_ACCOUNT, rg: cleanEnv.RG_ACCOUNT, description, faceDescr: faceEnv.AGENT_BUS_DESCR };
    let record: string | undefined, recordChanged = false;
    const set = (key: string, value: string | undefined, target: NodeJS.ProcessEnv) => { if (value === undefined) delete target[key]; else target[key] = value; };
    const restore = async () => {
      set("CLAUDE_CONFIG_DIR", was.process, process.env);
      set("CLAUDE_CONFIG_DIR", was.clean, cleanEnv);
      set("REALTY_ACCOUNT", was.realty, cleanEnv);
      set("RG_ACCOUNT", was.rg, cleanEnv);
      claudeOrigin!.account = was.account;
      description = was.description;
      set("AGENT_BUS_DESCR", was.faceDescr, faceEnv);
      try { saveEnv(); } catch (again) { log(`the session file could not be put back: ${again}`); }
      terminal?.setAccount(was.account);
      if (recordChanged) await owner.post("/manage", { name, descr: record ?? "" }).catch(e => log(`the description could not be put back: ${e}`));
    };
    const apply = async () => {
      // Checked again now: the home may have gone since the reset was armed.
      const refusal = accountRefusal(account);
      if (refusal) throw new Error(refusal.replace(/; nothing was reset$/, ""));
      const { dir } = accountHome(account);
      set("CLAUDE_CONFIG_DIR", dir, process.env);
      set("CLAUDE_CONFIG_DIR", dir, cleanEnv);
      set("REALTY_ACCOUNT", accountValue(was.realty, account), cleanEnv);
      set("RG_ACCOUNT", accountValue(was.rg, account), cleanEnv);
      claudeOrigin!.account = account;
      terminal?.setAccount(account);
      description = accountDescription(description, account);
      if (faceEnv.AGENT_BUS_DESCR !== undefined) faceEnv.AGENT_BUS_DESCR = accountDescription(faceEnv.AGENT_BUS_DESCR, account)!;
      saveEnv();
      // The record's own description, which a web edit may have changed since the start: only its account suffix moves.
      record = (await owner.ls()).find(r => r.name === name)?.descr;
      const next = accountDescription(record, account);
      if (next !== record) { recordChanged = true; await owner.post("/manage", { name, descr: next }); }
    };
    return { restore, apply };
  };
  // The title the new session takes once it exists, so later starts derive the same address.
  let resetTitle: string | undefined;
  // Wait for the ended Claude session's face to let the name go, so the new face reads it at once.
  const readerReleased = async () => {
    for (const end = Date.now() + 10_000; ;) {
      if (!(await owner.ls()).find(r => r.name === name)?.readers) return true;
      if (Date.now() >= end) return false;
      await sleep(200);
    }
  };
  // Runs after the reset TUI has ended. Name, record, tags, credential, cwd,
  // control endpoint and runtime server stay; the conversation is new, and so
  // is the Claude account when the reset asked for one (accountSwitch). A step
  // that fails puts the binding and the account back and resumes the previous
  // conversation, said in red: never reported as a reset.
  resetPrepare = (reason, account) => exclusive(async () => {
    const old = session.id, oldFile = session.file;
    promptGone = true;
    let putBack: (() => Promise<void>) | undefined;
    try {
      if (codex) {
        const fresh = codexFresh();
        push?.stop();
        await push?.done;
        push = undefined;
        // The ended TUI's turn goes on in the App Server: stop it, and start
        // nothing new until the thread is shown idle.
        try { await codex.quiesce(old); } catch (e) { bindThread({ id: old }); throw e; }
        retired.add(old);
        codex.unbind();
        resetTitle = session.name ?? undefined;
        // The fresh TUI opens its own thread; the poll binds it, and the binding
        // and push move to it then. Until then the old binding stands.
        note(`${name} reset${reason ? ` (${reason})` : ""}: a new Codex thread starts; delivery resumes once it is open`);
        return [...binary, ...codexTuiArgs, ...fresh];
      }
      if (opencode) {
        push?.stop();
        await push?.done;
        push = undefined;
        await opencode.quiesce(old);
        const created = await opencode.openSession();
        const next = ["--server", remote!, "--session", created.id, ...withoutPrompt("opencode", opencodeUser)];
        bindSession(created.id);
        faceEnv.AGENT_BUS_SESSION_ID = created.id;
        saveEnv();
        runtimeArgs = next;
        if (session.name) await opencode.rename(session.name).catch(e => warn(`the new session keeps no title: ${e}`));
        note(`${name} reset${reason ? ` (${reason})` : ""}: new session ${created.id}, was ${old}`);
        return [...binary, ...runtimeArgs];
      }
      const from = claudeOrigin?.account;
      // The old face lets go first, so the record never shows the new account under the old reader. A plain reset
      // goes on and the new face takes the name over; an account is changed only once the old reader is gone.
      if (!await readerReleased()) {
        if (account !== undefined) throw new Error(`the previous session still reads ${name}; the account was not changed`);
        warn(`the previous session still reads ${name}; the new one takes it over when it lets go`);
      }
      if (account !== undefined) {
        const moving = accountSwitch(account);
        putBack = moving.restore;
        await moving.apply();
        // The new home must carry the channel plugin, or the new session starts deaf.
        ensureClaudePlugin(binary, cleanEnv);
        answerClaudeQuestions(cwd);
      }
      const id = randomUUID();
      const file = join(claudeHome(), "projects", cwd.replace(/[^a-zA-Z0-9]/g, "-"), `${id}.jsonl`);
      if (existsSync(file) || !bindings!.lock(`${runtime}:${id}`)) throw new Error("the new session id is already in use");
      // The session file and the binding move together: either both name the
      // new id, or both are put back and the previous session resumes.
      const was = { file: session.file, envId: faceEnv.AGENT_BUS_SESSION_ID };
      try {
        session.id = id;
        session.file = file;
        faceEnv.AGENT_BUS_SESSION_ID = id;
        saveEnv();
        bindings!.save(id, name, base);
      } catch (e) {
        session.id = old;
        session.file = was.file;
        if (was.envId === undefined) delete faceEnv.AGENT_BUS_SESSION_ID; else faceEnv.AGENT_BUS_SESSION_ID = was.envId;
        try { saveEnv(); } catch (again) { log(`the session file could not be put back: ${again}`); }
        bindings!.unlock(`${runtime}:${id}`);
        throw e;
      }
      bindings!.unlock(`${runtime}:${old}`);
      resetTitle = session.name ?? undefined;
      note(`${name} reset${reason ? ` (${reason})` : ""}: new session ${id}, was ${old}${account !== undefined ? `, account ${from} → ${account}: ${claudeHome()}` : ""}`);
      return [...binary, ...nextArgs()];
    } catch (e) {
      if (putBack) { await putBack(); session.file = oldFile; }
      log(`reset of ${name} FAILED: ${e instanceof Error ? e.message : String(e)}; resuming the previous session ${old}${putBack ? ` on account ${claudeOrigin?.account}` : ""}, not a new one`);
      if (opencode) {
        faceEnv.AGENT_BUS_SESSION_ID = old;
        try { saveEnv(); } catch (again) { log(`the session file could not be put back: ${again}`); }
        opencode.bind(old);
        bindSession(old);
      }
      // The previous conversation already had its prompt.
      return [...binary, ...codexTuiArgs, ...nextArgs()];
    }
  });
  Object.assign(faceEnv, control.env);
  faceEnv.AGENT_BUS_TAB_LABEL = terminal.recommended();
  saveEnv();
  // The same session, the same binding: what to type when this one cannot recover in place.
  // An Ask AI session comes back only through Ask AI: a plain resume would open an ordinary session with a bus name.
  const resumeHint = () => asPerson ? "start Ask AI again (Start again in the panel, or agent-bus cli)" : `resume this session with \`ab-${runtime} ${codex ? `resume ${session.id}` : opencode ? `--session ${session.id}` : agy ? `--conversation ${agy.session ?? session.id}` : `--resume ${session.id}`}\` in ${cwd}`;
  sayLost = () => warn(`not restarting: ${takenOver()}. To go on with this conversation${explicit ? " under another AGENT_BUS_NAME" : ""}, ${resumeHint()}`);
  // The MCP face runs under the runtime, which neither restarts it nor tells us
  // when it dies: the session keeps typing, its bus tools fail, and a pushed
  // message would be consumed with nothing to answer it. So a lost face stops
  // delivery, is reported, and is brought back where the runtime allows it
  // (docs/06-launchers.md#runtime-isolation-and-recovery).
  // Claude can also never start the face, or let it go without a trace (J105), so
  // for Claude the live count itself is watched: none for 20 s raises the alarm.
  let faceLost = 0, faceStuck = false, faceResume: (() => void) | undefined;
  const faceAbsent: Absence = { since: Date.now(), alarmed: false };
  const watchFaces = async () => {
    if (stopping || waitingToRestart || lost) return; // faces end with the session; that is no loss
    const marks = faceMarks(runDir!);
    const event = faceEvent(!!faceLost, marks);
    // An Ask AI session runs the bridge channel and no bus face by design.
    const absent = runtime === "claude" && !askAI ? absence(faceAbsent, marks.live, Date.now()) : "none";
    if (absent === "alarm") {
      terminal?.setDeaf(true);
      if (!faceLost) warn(`NO BUS: the agent-bus MCP server of this session is not running${missingFace(compiled, faceEnv.AGENT_BUS_FACE, cleanEnv.PATH)}, so ${name} receives no bus messages and has no bus tools; type /mcp and connect agent-bus, or ${resumeHint()}`);
    } else if (absent === "clear") {
      terminal?.setDeaf(false);
      if (!faceLost) note(`the agent-bus MCP server is running; bus delivery is open for ${name}`);
    }
    // An Ask AI Codex or OpenCode session has no bus face to lose or reload (J178).
    if (event === "lost" && !askAI) {
      const wasPushing = !!push?.running();
      push?.stop();
      await push?.done;
      push = undefined;
      if (wasPushing) faceResume = () => codex ? bindThread({ id: session.id }) : opencode ? bindSession(session.id) : agy?.bound ? bindAgy(agy.bound) : undefined;
      faceLost = Date.now();
      faceStuck = false;
      warn(`the agent-bus MCP server of this session stopped; its bus tools${runtime === "claude" ? " and bus messages" : ""} are unavailable and new messages stay queued for ${name}`);
      if (codex) { warn("reloading the agent-bus MCP server"); await codex.reloadMcp().catch(e => warn(`reload failed: ${e}`)); }
      else if (opencode) { warn("reconnecting the agent-bus MCP server"); await opencode.reconnectMcp("agent-bus").catch(e => warn(`reconnect failed: ${e}`)); }
      else warn("to restore it, type /mcp in this session, select agent-bus and choose Reconnect");
    } else if (event === "back" && faceLost) {
      faceLost = 0;
      faceResume?.();
      faceResume = undefined;
      note(`the agent-bus MCP server is back; bus delivery resumed for ${name}`);
    } else if (faceLost && !faceStuck && Date.now() - faceLost > 20_000) {
      faceStuck = true;
      warn(`the agent-bus MCP server is still down; ${runtime === "claude" ? "type /mcp and reconnect agent-bus, or " : ""}${resumeHint()}`);
    }
  };
  const superviseDelivery = superviseDeliveryOf(() => push, () => codex ? bindThread({ id: session.id }) : opencode ? bindSession(session.id) : agy?.bound ? bindAgy(agy.bound) : undefined, { note, warn });
  let refreshing = false;
  poll = setInterval(async () => {
    if (refreshing || stopping) return;
    refreshing = true;
    try { await exclusive(async () => {
      if (stopping) return;
      if (codex && !codex.thread) {
        const thread = await codex.loadedThread(id => retired.has(id));
        if (thread) bindThread(thread);
      }
      if (resetTitle && (codex ? codex.thread : runtime === "claude" && existsSync(session.file!))) {
        const title = resetTitle;
        resetTitle = undefined;
        try {
          if (codex) await codex.rename(title);
          else appendFileSync(session.file!, JSON.stringify({ type: "custom-title", customTitle: title }) + "\n", { mode: 0o600 });
        } catch (e) { warn(`the new session keeps no title: ${e}`); }
      }
      const title = await currentTitle();
      if (title && title !== session.name) {
        const used = new Set((await owner.ls()).filter(r => r.name !== name).map(r => r.descr));
        let next = title;
        for (let n = 2; used.has(next) || (next !== label && !bindings!.lock(`label:${next}`)); n++) next = `${title} #${n}`;
        // A UI title changes the terminal, not the record’s explicit purpose.
        label = next;
        session.name = title;
        // A title chosen in the runtime's UI is the session choosing its tab label.
        try { terminal?.setLabel(next); } catch { /* nothing printable: keep the label */ }
        faceEnv.AGENT_BUS_DESCR = description ?? "";
        saveEnv();
      }
      await watchFaces();
      // A push that stopped because a delivery failed (Codex /compact, J60) is
      // started again a few times; any other stop is only said.
      if (push && !push.running() && push.ended() !== "delivery") warn(`bus push is inactive; ${resumeHint()}`);
      await superviseDelivery();
    }); } catch (e) { warn(`session metadata refresh failed: ${e}`); }
    finally { refreshing = false; }
  }, 2000);
  // The tab's state marker (docs/06-launchers.md#terminal-appearance): Claude
  // posts its hooks to the control endpoint, OpenCode's server streams events.
  if (terminal.active && runtime === "claude") {
    runtimeArgs = withStateHooks(runtimeArgs, control.env.AGENT_BUS_CONTROL_ADDR);
  }
  // A local copy, so the callbacks below keep its narrowed type.
  const oc = opencode;
  const opencodeTurns = askBridge && oc ? new OpenCodeTurns(session.id) : undefined;
  let opencodeConnected = false;
  if ((terminal.active || opencodeTurns) && oc) oc.watch(event => {
    const next = opencodeEvent(event, session.id);
    if (next !== undefined && terminal?.active) terminal.setState(next);
    opencodeTurns?.observe(event);
  }, () => { terminal?.setState(""); opencodeConnected = false; }, opencodeTurns && (async () => {
    // A lost stream may have missed the end of a turn: catch up from its history.
    await opencodeTurns.recover(await oc.messages());
    opencodeConnected = true;
  }));
  if (askBridge) {
    const bridge = askBridge, kind = runtime === "codex" ? "codex" : "opencode";
    void bridge.serve(async () => {
      askAILogin(kind, binary, cleanEnv);
      if (codex) {
        // A fresh Codex TUI opens its thread itself; the poll below binds it.
        const c = codex;
        codexTurns!.thread = await askAIBound(() => c.thread, ASK_AI_BIND_MS, CODEX_UNBOUND);
        return codexControls(codex, codexTurns!);
      }
      await askAIBound(() => opencodeConnected || undefined, ASK_AI_BIND_MS, OPENCODE_UNBOUND);
      return opencodeControls(oc!, opencodeTurns!, () => opencodeConnected);
    }, `${kind === "codex" ? "Codex" : "OpenCode"} could not open the Ask AI session.`).then(() => {
      if (!stopping) warn("the Ask AI bridge closed; the panel no longer reaches this session");
    });
  }
  note(`${label} → ${name}`);
  terminal.set(session.name ? label : undefined);
  const serverExit = serverChild?.exited.then(() => {
    const what = codex ? "App Server" : "opencode server";
    throw new Error(`the ${what} stopped while the session was running; ${resumeHint()}`);
  });
  return await foreground([...binary, ...codexTuiArgs, ...runtimeArgs, ...prompt], () => ({ ...cleanEnv, ...faceEnv, ...tokenBus(faceEnv), ...tuiEnv, ...(runtime === "claude" ? adminEnv : {}), ...askAIPath }), () => name, async () => {
    // The server and its inbox reader stay alive; only the interactive client
    // restarts. Resolve a just-created thread before constructing its resume.
    if (codex && !codex.thread) {
      const thread = await codex.loadedThread(id => retired.has(id));
      if (thread) bindThread(thread);
    }
    if (asPerson) return [...binary, ...codexTuiArgs, ...resumedArgs()];
    const record = (await owner.ls()).find(r => r.name === name);
    if (!record || (record.readers || 0) > (push?.running() ? 1 : 0)) throw new Error(`${name} is already live or no longer reserved`);
    if ((await bus.status()).you !== name) throw new Error(`${name} no longer authenticates as this session`);
    return [...binary, ...codexTuiArgs, ...nextArgs()];
  }, serverExit);
}

function answerClaudeQuestions(cwd: string): void {
  try {
    const { result, file, trusted } = trustClaudeFolder(cwd, process.env);
    if (trusted) note(`trusted ${cwd} in ${file}`);
    else if (result === "missing") note(`no ${file} yet: Claude asks once whether to trust this folder`);
    else if (result === "corrupt") warn(`${file} is not a JSON object; left as is, so Claude may ask whether to trust this folder`);
    else if (result === "busy") warn(`${file} kept changing; this folder is not marked trusted, so Claude may ask`);
  } catch (e) { warn(`could not mark this folder trusted: ${e}`); }
  try {
    const { result, file } = skipAutoModeNotice(process.env);
    if (result === "corrupt") warn(`${file} is not a JSON object; left as is, so Claude may show its auto-mode notice`);
    else if (result === "busy") warn(`${file} kept changing; Claude may show its auto-mode notice`);
  } catch (e) { warn(`could not skip Claude's auto-mode notice: ${e}`); }
}

// The channel plugin is installed per Claude home, so a fresh account (-2 to
// -5 or a new CLAUDE_CONFIG_DIR) gets it here; without it the session starts
// with a dead channel and every pushed message is lost.
function ensureClaudePlugin(binary: string[], env: NodeJS.ProcessEnv): void {
  const plugin = "agent-bus@agent-bus-local";
  const dir = join(claudeHome(), "plugins");
  const state = () => pluginSteps({
    compiled, source: compiled ? dirname(process.execPath) : dirname(import.meta.dir),
    ...readPluginState(dir),
  });
  if (!state().length) return;
  // Several launchers may start at once during setup: one installs the
  // plugin under a lock, and each decides again once it holds it.
  withPluginLock(dir, () => {
    const steps = state();
    for (const step of steps) {
      const r = spawnSync(binary[0]!, [...binary.slice(1), "plugin", ...step], { env, encoding: "utf8", timeout: 120_000 });
      if (r.status !== 0 && !removal(step)) throw new Error(`claude plugin ${step.join(" ")} failed: ${(r.stderr || r.stdout || r.error?.message || "").trim().slice(-300)}`);
    }
    if (steps.length) note(`installed the ${plugin} channel plugin in ${claudeHome()}`);
  });
}

function claudeArgs(input: string[]): string[] {
  const out: string[] = [];
  for (let i = 0; i < input.length; i++) {
    const a = input[i]!;
    if (a === "--dangerously-load-development-channels" || a.startsWith("--dangerously-load-development-channels=")) throw new Error("use the approved agent-bus channel plugin; development channels are not supported");
    if (a === "--permission-mode") { i++; continue; }
    if (a.startsWith("--permission-mode=") || a === "--enable-auto-mode") continue;
    out.push(a);
  }
  return out;
}

let code = 1;
try { const tagged = tagOption(args); args = tagged.args; tags = tagged.tags; const purpose = descriptionOption(args); args = purpose.args; description = purpose.description; const parsed = restartOption(args); args = parsed.args; restartDelay = parsed.delay; takeOver = args.includes("--take-over"); args = args.filter(a => a !== "--take-over"); startFresh = args.includes("--fresh"); args = args.filter(a => a !== "--fresh"); code = await main(); }
catch (e) { log(`${e instanceof Error ? e.message : e}${tookOver ? `; ${tookOver} was already taken from the running session; start again to use it` : ""}`); }
finally { await cleanup(); }
process.exit(code);
