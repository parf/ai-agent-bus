// The runner re-executes this adapter inside S2. Native control and proposal
// endpoints live on its private loopback. Only the owner-checked bridge
// carries completed answers, previews and drafts outside the namespace.
import { once } from "node:events";
import { createServer } from "node:net";
import { codexAuth } from "../launchers/runtime-auth.ts";
import { AskAIBridge, Refusal, type Controls } from "./ask-ai-bridge.ts";
import { codexRelay } from "./ask-ai-codex-relay.ts";
import { nativeProposalListener } from "./ask-ai-native-proposal.ts";
import { CodexTurns, OpenCodeTurns, record } from "./ask-ai-native-turns.ts";
import { Opencode } from "./opencode.ts";

const home = "/home/ask-ai";
const cwd = home + "/work";
const profile = home + "/profile";
const privateRun = "/run/ask-ai/runtime";
const bridgePath = "/run/ask-ai/channel.sock";
const versions = { codex: "codex-cli 0.173.0", opencode: "2.2.7" } as const;
type Runtime = keyof typeof versions;

export function qualifiedAskAIRuntime(runtime: Runtime, version: string): boolean {
  const actual = version.trim();
  if (runtime === "opencode") return actual.replace(/^opencode v/, "") === versions.opencode;
  return actual === versions.codex;
}

type RuntimeEnv = Record<string, string | undefined>;

class Children {
  #running = new Set<ReturnType<typeof Bun.spawn>>();

  constructor(readonly runtime: Runtime, readonly lifetime: AbortSignal) {}

  start(args: string[], env: RuntimeEnv, terminal = false) {
    this.lifetime.throwIfAborted();
    const proc = Bun.spawn(["/opt/ask-ai/" + this.runtime, ...args], {
      cwd, env, signal: this.lifetime,
      stdin: terminal ? "inherit" : "ignore",
      stdout: terminal ? "inherit" : "ignore",
      stderr: terminal ? "inherit" : "ignore",
    });
    this.#running.add(proc);
    void proc.exited.finally(() => this.#running.delete(proc));
    return proc;
  }

  async stop() {
    const running = [...this.#running];
    for (const proc of running) proc.kill();
    await Promise.race([Promise.allSettled(running.map(proc => proc.exited)), Bun.sleep(400)]);
    for (const proc of running) if (proc.exitCode === null) proc.kill(9);
  }
}

async function unusedPort(): Promise<number> {
  const listener = createServer().listen(0, "127.0.0.1");
  await once(listener, "listening");
  const address = listener.address();
  if (!address || typeof address === "string") throw new Error("No private Ask AI port.");
  await new Promise<void>((resolve, reject) => listener.close(err => err ? reject(err) : resolve()));
  return address.port;
}

async function command(runtime: Runtime, args: string[], env: RuntimeEnv, lifetime: AbortSignal) {
  const proc = Bun.spawn(["/opt/ask-ai/" + runtime, ...args], {
    cwd, env, stdin: "ignore", stdout: "pipe", stderr: "ignore",
    signal: AbortSignal.any([lifetime, AbortSignal.timeout(6000)]),
  });
  const [stdout, code] = await Promise.all([new Response(proc.stdout).text(), proc.exited]);
  return { stdout, code };
}

async function approveVersionAndLogin(runtime: Runtime, env: RuntimeEnv, lifetime: AbortSignal) {
  const label = runtime === "codex" ? "Codex" : "OpenCode";
  const version = await command(runtime, ["--version"], env, lifetime);
  if (version.code !== 0 || !qualifiedAskAIRuntime(runtime, version.stdout)) {
    throw new Refusal(`${label} is unavailable for Ask AI. Install the tested runtime version ${versions[runtime]}.`);
  }
  const check = await command(runtime, runtime === "codex" ? ["login", "status"] : ["auth", "list", "--format", "json"], env, lifetime);
  if (runtime === "codex" ? check.code === 0 : check.code === 0 && hasOpenCodeAccount(check.stdout)) return;
  throw new Refusal(`Sign in to ${label} using its dedicated Ask AI profile on your runner host, then reopen Ask AI. See agent-bus cli in the User Guide.`, "Sign-in required");
}

function hasOpenCodeAccount(stdout: string): boolean {
  try {
    const rows: unknown = JSON.parse(stdout);
    return Array.isArray(rows) && rows.some(row => {
      const connections = record(row).connections;
      return Array.isArray(connections) && connections.some(connection => record(connection).type === "credential");
    });
  } catch {
    return false;
  }
}

async function waitFor(predicate: () => Promise<boolean>, signal: AbortSignal) {
  const deadline = Date.now() + 6000;
  do {
    signal.throwIfAborted();
    if (await predicate()) return;
    await Bun.sleep(100);
  } while (Date.now() < deadline);
  throw new Error("The dedicated native server did not become ready.");
}

function closed(proc: ReturnType<typeof Bun.spawn>, stop: AbortController) {
  void proc.exited.then(() => stop.abort(), () => stop.abort());
}

async function startCodex(children: Children, stop: AbortController, env: RuntimeEnv, cleanup: (() => void)[]): Promise<Controls> {
  const auth = codexAuth(privateRun);
  const port = await unusedPort();
  const upstream = `ws://127.0.0.1:${port}`;
  const server = children.start(["app-server", "--listen", upstream, ...auth.args], env);
  closed(server, stop);
  await waitFor(async () => {
    try { return (await fetch(`http://127.0.0.1:${port}/readyz`, { signal: AbortSignal.timeout(250) })).ok; }
    catch { return false; }
  }, stop.signal);

  const terminalToken = crypto.randomUUID();
  const turns = new CodexTurns();
  const relay = codexRelay({
    upstream, upstreamToken: auth.token, terminalToken, cwd,
    onBound: id => { turns.thread = id; },
    observe: event => turns.observe(event),
    onClosed: () => stop.abort(),
  });
  cleanup.push(() => relay.stop());
  const terminal = children.start(["--remote", relay.url, "--remote-auth-token-env", "ASK_AI_CODEX_TUI_TOKEN", "-C", cwd],
    { ...env, ASK_AI_CODEX_TUI_TOKEN: terminalToken }, true);
  closed(terminal, stop);
  await waitFor(async () => turns.thread !== "", stop.signal);

  return {
    async deliver(job, text) {
      const active = turns.active;
      turns.begin(job, active);
      const params = { threadId: turns.thread, input: [{ type: "text", text, text_elements: [] }], clientUserMessageId: job.id };
      try {
        if (active) {
          const result = await relay.call("turn/steer", { ...params, expectedTurnId: active });
          turns.confirm(job.id, result.turnId);
        } else {
          const result = await relay.call("turn/start", params);
          turns.confirm(job.id, record(result.turn).id);
        }
      } catch {
        turns.abort();
      }
    },
    async compact() {
      if (turns.active) throw new Error("The Codex session is already active.");
      await relay.call("thread/compact/start", { threadId: turns.thread });
    },
  };
}

async function startOpenCode(children: Children, stop: AbortController, env: RuntimeEnv, cleanup: (() => void)[]): Promise<Controls> {
  const token = crypto.randomUUID();
  const port = await unusedPort();
  const url = `http://127.0.0.1:${port}`;
  const authEnv = { ...env, OPENCODE_SERVER_PASSWORD: token };
  // Only the private control clients bypass the proxy. WebFetch and provider
  // traffic in the server still traverse S2 and its public destination checks.
  const server = children.start(["serve", "--hostname", "127.0.0.1", "--port", String(port)],
    { ...authEnv, NO_PROXY: "", no_proxy: "" });
  closed(server, stop);
  const control = new Opencode(cwd, () => {}, url, token);
  cleanup.push(() => control.stop());
  await waitFor(() => control.probe(), stop.signal);
  const { id } = await control.openSession();
  if (!id || !/^ses_[a-zA-Z0-9]+$/.test(id)) throw new Error("OpenCode did not create a dedicated session.");

  const turns = new OpenCodeTurns(id);
  let connected = false;
  control.watch(event => turns.observe(event), () => { connected = false; }, async () => {
    await turns.recover(await control.messages());
    connected = true;
  });
  await waitFor(async () => connected, stop.signal);
  const terminal = children.start(["--server", url, "--session", id], authEnv, true);
  closed(terminal, stop);
  return {
    async deliver(job, text) {
      if (!connected) {
        job.fail("OpenCode's native event stream is reconnecting. Try again when the session is ready.");
        return;
      }
      turns.begin(job);
      try { await control.deliver(text, job.id); }
      catch { turns.abort(); }
    },
    async compact() {
      await control.compact();
    },
  };
}

export async function runNativeAskAI(key: string | undefined) {
  if ((key !== "codex" && key !== "opencode") || process.env.AGENT_BUS_ASK_AI_BRIDGE !== bridgePath) {
    throw new Error("Ask AI needs its confined runtime and channel bridge.");
  }
  const bridge = new AskAIBridge(bridgePath);
  const stop = bridge.stop;
  const cancel = () => stop.abort();
  process.on("SIGHUP", cancel);
  process.on("SIGTERM", cancel);
  const children = new Children(key, stop.signal);
  const listener = nativeProposalListener(bridge.proposals, () => bridge.ready);
  const cleanup = [listener.stop];
  const env: RuntimeEnv = {
    ...process.env,
    CODEX_HOME: profile,
    XDG_CONFIG_HOME: privateRun + "/config",
    XDG_DATA_HOME: profile,
    XDG_STATE_HOME: privateRun + "/state",
    XDG_CACHE_HOME: privateRun + "/cache",
    OPENCODE_CONFIG: "/opt/ask-ai/opencode.json",
    ASK_AI_PROPOSAL_URL: listener.url,
    ASK_AI_PROPOSAL_AUTH: listener.token,
  };
  const label = key === "codex" ? "Codex" : "OpenCode";
  try {
    await bridge.serve(async () => {
      await approveVersionAndLogin(key, env, stop.signal);
      return (key === "codex" ? startCodex : startOpenCode)(children, stop, env, cleanup);
    }, `${label} could not open its confined Ask AI session.`);
  } finally {
    for (const stop of cleanup.reverse()) stop();
    await children.stop();
    process.off("SIGHUP", cancel);
    process.off("SIGTERM", cancel);
  }
}
