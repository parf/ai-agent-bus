import { randomUUID, timingSafeEqual } from "node:crypto";
import { homedir } from "node:os";
import { basename, join } from "node:path";
import { BusError } from "../mcp/bus.ts";
// Launcher-owned flag; never forwarded to a runtime.
export function restartOption(args: string[]): { args: string[]; delay?: number } {
  let delay: number | undefined;
  const forwarded: string[] = [];
  for (let i = 0; i < args.length; i++) {
    const arg = args[i]!;
    if (arg === "--") { forwarded.push(...args.slice(i)); break; }
    if (arg !== "--restart" && !arg.startsWith("--restart=")) { forwarded.push(arg); continue; }
    if (delay !== undefined) throw new Error("give --restart only once");
    const value = arg === "--restart" ? "30" : arg.slice("--restart=".length);
    if (!/^[1-9][0-9]*m?$/.test(value)) throw new Error("--restart expects positive seconds or minutes, e.g. --restart=10 or --restart=2m");
    delay = Number(value.replace(/m$/, "")) * (value.endsWith("m") ? 60000 : 1000);
    if (!Number.isSafeInteger(delay) || delay > 2147483647) throw new Error("--restart timeout is too large");
  }
  return { args: forwarded, delay };
}

// Count short-lived foreground failures across the waits. A stable TUI resets
// the sequence; sidecar exits and clean quits never enter this policy.
export class RestartBackoff {
  private failures = 0;
  constructor(private readonly base: number, private readonly clock = () => performance.now()) {}
  started(): number { return this.clock(); }
  failed(started: number): { delay: number; attempt: number } {
    if (this.clock() - started >= 60_000) this.failures = 0;
    this.failures++;
    if (this.failures >= 10) throw new Error("foreground runtime failed 10 consecutive times before staying alive for 60s; stopping restart loop");
    return {delay: Math.min(300_000, this.base * 2 ** (this.failures - 1)), attempt: this.failures};
  }
}

// How long an armed reset waits for the face to say its reply is written, and
// how long the launcher then lets the runtime read it before stopping the TUI.
export const RESET_ARM_MS = 10_000;
export const RESET_GRACE_MS = 1_000;
export const RESET_BUS_MS = 3_000; // for the bus to answer before a reset is accepted; the clients wait 10 s for the whole
export const RESET_REASON_MAX = 200;

// A reason is the session's own text, shown only on the launcher's terminal:
// no control, escape or direction characters, one line, bounded.
export function resetReason(input: unknown): string | undefined {
  if (input === undefined) return undefined;
  if (typeof input !== "string") throw new Error("reason must be a string");
  const text = input.replace(/[\x00-\x1f\x7f-\x9f؜‎‏‪-‮⁦-⁩]/g, " ").replace(/\s+/g, " ").trim();
  return text ? [...text].slice(0, RESET_REASON_MAX).join("") : undefined;
}

// A reset may move a Claude session to another account (docs/06-launchers.md#reset-to-another-account).
export const CLAUDE_ACCOUNTS = 5;

/** Returns the account a reset asks for: an integer 1..5, or undefined when none is given. */
export function resetAccount(input: unknown): number | undefined {
  if (input === undefined) return undefined;
  if (typeof input !== "number" || !Number.isInteger(input) || input < 1 || input > CLAUDE_ACCOUNTS) throw new Error(`account must be an integer from 1 to ${CLAUDE_ACCOUNTS}`);
  return input;
}

/** The configuration homes of one launcher: the original home before any account digit, and the account in force.
 *  `base` is CLAUDE_CONFIG_DIR as the launcher found it before its own -N, or with the account digit removed;
 *  undefined is Claude's default home, which keeps its configuration in ~/.claude.json. */
export type ClaudeHomes = { base: string | undefined; account: number };

/** Returns the original home and account: flag is the launcher's -N digit, configured the CLAUDE_CONFIG_DIR before it.
 *  An inherited ~/.claude2..5 is what -2..-5 make of the default home, so its original is the default home. */
export function claudeHomes(configured: string | undefined, flag?: number, home = homedir()): ClaudeHomes {
  const dir = configured?.replace(/\/+$/, "") || undefined;
  if (flag !== undefined) return { base: dir, account: flag };
  const m = dir ? /^\.claude([2-5])$/.exec(basename(dir)) : null;
  if (!m) return { base: dir, account: 1 };
  const base = dir!.slice(0, -1);
  return { base: base === join(home, ".claude") ? undefined : base, account: Number(m[1]) };
}

/** Returns CLAUDE_CONFIG_DIR for an account: the original home for 1, the original home with the digit appended
 *  otherwise. Always from the original home, so a digit is never appended to a suffixed one. */
export function claudeAccountDir(homes: ClaudeHomes, account: number, home = homedir()): string | undefined {
  if (account === 1) return homes.base;
  return (homes.base ?? join(home, ".claude")) + account;
}

/** Returns the scripts' account value for an account: claude-N moves to claude-M; any other value stays. */
export function accountValue(value: string | undefined, account: number): string | undefined {
  return value !== undefined && /^claude-[1-5]$/.test(value) ? `claude-${account}` : value;
}

/** Returns a description whose trailing ", account claude-N" names the new account; any other text is kept as is. */
export function accountDescription(text: string | undefined, account: number): string | undefined {
  return text?.replace(/, account claude-[1-5]$/, `, account claude-${account}`);
}

const same = (a: string, b: string) => {
  const x = Buffer.from(a), y = Buffer.from(b);
  return x.length === y.length && timingSafeEqual(x, y);
};

/** The session's bus name and the random proof its launcher made for it. The proof is no credential of the bus. */
export type ResetProof = { name: string; proof: string };
export type ResetState = { current: ResetProof; stopping: boolean; refusal?: string; generation?: number };

// One reset at a time, in two steps (docs/06-launchers.md#reset). arm proves the
// caller holds this session's own name and reset proof and binds the request to
// the running TUI; commit, sent once the face has written its reply, turns it
// into a reset of that same TUI. An arm never committed expires and resets
// nothing; a TUI that ends takes its own reset with it, never its successor's.
export class ResetGate {
  #armed?: { id: string; generation: number; until: number; reason?: string; account?: number };
  #committed?: { generation: number; reason?: string; account?: number };
  constructor(private readonly clock = () => performance.now()) {}

  /** True while a reset is armed and unexpired or committed: renames and forks wait it out. */
  get busy(): boolean {
    return !!this.#committed || (!!this.#armed && this.#armed.until > this.clock());
  }

  /** Throws why this caller may not reset now. */
  may(caller: ResetProof, s: ResetState): void {
    if (s.stopping) throw new Error("the launcher is stopping");
    if (s.refusal) throw new Error(s.refusal);
    if (!same(caller.name, s.current.name) || !same(caller.proof, s.current.proof)) throw new Error("only the session itself may reset it");
    if (s.generation === undefined) throw new Error("no session is running to reset");
    if (this.busy) throw new Error("a reset is already under way");
  }

  arm(caller: ResetProof, reason: string | undefined, s: ResetState, account?: number): string {
    this.may(caller, s);
    const id = randomUUID();
    this.#armed = { id, generation: s.generation!, until: this.clock() + RESET_ARM_MS, reason, account };
    return id;
  }

  commit(id: string, generation: number | undefined): { generation: number; reason?: string; account?: number } {
    const armed = this.#armed;
    if (!armed || !same(armed.id, id)) throw new Error("no such reset is armed");
    this.#armed = undefined;
    if (armed.until <= this.clock()) throw new Error("the reset expired before its reply was written; nothing was reset");
    if (armed.generation !== generation) throw new Error("the session restarted since the reset was armed; nothing was reset");
    return this.#committed = { generation: armed.generation, reason: armed.reason, account: armed.account };
  }

  /** Called when a TUI ends: its committed reset, if any. Clears every pending step either way. */
  take(generation: number): { reason?: string; account?: number } | undefined {
    const committed = this.#committed;
    this.#committed = undefined;
    this.#armed = undefined;
    return committed?.generation === generation ? { reason: committed.reason, account: committed.account } : undefined;
  }
}

/** A reset is armed only when the bus answers: without it the new conversation would come up with no bus tools and
 *  the old one would be gone (J292). `may` and `arm` check who asks, before the question and again after it. An
 *  answer that comes too late arms nothing. The bus can still go away right after. */
export async function armWithBus(s: { may: () => Promise<void>; ask: (signal: AbortSignal) => Promise<unknown>; arm: () => Promise<string>; waitMs?: number }): Promise<string> {
  await s.may();
  const waitMs = s.waitMs ?? RESET_BUS_MS, late = new AbortController();
  let timer: ReturnType<typeof setTimeout> | undefined;
  try {
    await Promise.race([s.ask(late.signal), new Promise((_, fail) => { timer = setTimeout(() => fail(new Error(`no answer within ${waitMs / 1000}s`)), waitMs); })]);
  } catch (e) {
    // "No such record" is an answer too.
    if (!(e instanceof BusError && e.status === 404))
      throw new Error(`the bus cannot be used now (${resetReason(e instanceof Error ? e.message : String(e))}), and a new conversation would have no bus tools; nothing was reset, try again once it is back`);
  } finally { clearTimeout(timer); late.abort(); }
  return s.arm();
}

// Each runtime's interactive options, by what follows them, so a reset can
// drop the startup prompt the first start was given and keep everything else.
// A required value is the next argument whatever it looks like; an optional
// or repeated one takes arguments up to the next option, as the runtime does.
// Greedy: one value, and a runtime that would also take any argument after it, which may be the prompt.
type Arity = { value: string[]; optional: string[]; many: string[]; greedy: string[]; flag: string[]; prompt: string[] };
const ARITY: Record<"claude" | "codex" | "opencode", Arity> = {
  claude: {
    value: ["--agent", "--agents", "--append-system-prompt", "--channels", "--append-system-prompt-file", "--autocompact", "--debug-file", "--effort",
      "--environment", "--fallback-model", "--input-format", "--json-schema", "--max-budget-usd", "--model", "-n", "--name",
      "--output-format", "--permission-mode", "--permission-prompts", "--plugin-dir", "--plugin-url", "--remote-control-session-name-prefix",
      "--session-id", "--setting-sources", "--settings", "--system-prompt", "--system-prompt-file", "--system-prompt-snapshot"],
    optional: ["--cloud", "-d", "--debug", "--from-pr", "--prompt-suggestions", "--remote-control", "-r", "--resume", "--teleport", "-w", "--worktree"],
    many: ["--add-dir", "--allowedTools", "--allowed-tools", "--betas", "--disallowedTools", "--disallowed-tools", "--file", "--mcp-config", "--tools"],
    greedy: [],
    flag: ["--allow-account-switch", "--allow-dangerously-skip-permissions", "--ax-screen-reader", "--bg", "--background", "--bare", "--brief",
      "--chrome", "-c", "--continue", "--dangerously-skip-permissions", "--desktop", "--disable-slash-commands", "--exclude-dynamic-system-prompt-sections",
      "--fork-session", "--forward-subagent-text", "--ide", "--include-hook-events", "--include-partial-messages", "--no-chrome",
      "--no-session-persistence", "-p", "--print", "--replay-user-messages", "--restricted", "--safe-mode", "--strict-mcp-config", "--tmux", "--verbose"],
    prompt: [],
  },
  codex: {
    value: ["-c", "--config", "--enable", "--disable", "--remote", "--remote-auth-token-env", "--env", "-m", "--model", "--local-provider",
      "-p", "--profile", "-s", "--sandbox", "-C", "--cd", "--add-dir", "-a", "--ask-for-approval"],
    optional: [],
    many: [],
    greedy: ["-i", "--image"],
    flag: ["--strict-config", "--cloud", "--oss", "--approve-for-me", "--dangerously-bypass-approvals-and-sandbox", "--dangerously-bypass-hook-trust",
      "--worktree", "--search", "--no-alt-screen", "--no-daemon"],
    prompt: [],
  },
  opencode: {
    value: ["--server", "-s", "--session", "-m", "--model", "--agent", "--port", "--hostname", "--log-level"],
    optional: [],
    many: [],
    greedy: [],
    flag: ["--standalone", "--auto", "-c", "--continue", "--print-logs"],
    // OpenCode 2.6.3 accepts -p, also grouped with -c. The new session replaces continue.
    prompt: ["--prompt", "-p", "-cp"],
  },
};

/** Returns the arguments without the startup prompt: positionals, and OpenCode's prompt flags. Throws when an
 *  unknown option is followed by an argument that may be its value or the prompt; nothing is guessed. */
export function withoutPrompt(runtime: keyof typeof ARITY, args: string[]): string[] {
  const t = ARITY[runtime];
  const out: string[] = [];
  const option = (a: string | undefined) => a !== undefined && a.startsWith("-") && a !== "-";
  for (let i = 0; i < args.length; i++) {
    const a = args[i]!;
    if (a === "--") break; // everything after it is the prompt
    if (!option(a)) continue;
    if (t.prompt.includes(a)) { i++; continue; }
    if (t.prompt.some(p => a.startsWith(p + "="))) continue;
    const eq = a.startsWith("--") ? a.indexOf("=") : -1;
    const name = eq > 0 ? a.slice(0, eq) : a;
    out.push(a);
    if (eq > 0) continue;
    if (t.value.includes(name)) { if (i + 1 < args.length) out.push(args[++i]!); continue; }
    const unclear = () => new Error(`cannot tell whether the argument after ${name} is its value or the startup prompt; start the session with ${name}=<value>`);
    if (t.greedy.includes(name)) {
      if (i + 1 < args.length) out.push(args[++i]!);
      if (i + 1 < args.length && !option(args[i + 1])) throw unclear();
      continue;
    }
    if (t.many.includes(name)) { while (i + 1 < args.length && !option(args[i + 1])) out.push(args[++i]!); continue; }
    if (t.optional.includes(name)) { if (i + 1 < args.length && !option(args[i + 1])) out.push(args[++i]!); continue; }
    if (t.flag.includes(name) || i + 1 >= args.length || option(args[i + 1])) continue;
    throw unclear();
  }
  return out;
}
