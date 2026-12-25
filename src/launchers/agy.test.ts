import { afterEach, describe, expect, test } from "bun:test";
import { chmodSync, mkdtempSync, readFileSync, rmSync, statSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { tmpdir } from "node:os";
import { abortableSleep, Agy, AGY_BOOTSTRAP_HOLD_MS, AGY_MAX_ARG_BYTES, AgyError, agyTransientDelivery, validateAgyBinding } from "../mcp/agy.ts";
import { sidecarMessage } from "../mcp/messages.ts";
import {
  AGY_MCP_ALLOW,
  agyBootstrapPrompt,
  buildAgyLaunchArgs,
  ensureAgyPlugin,
  extractInteractivePrompt,
  findDisallowedAgySubcommand,
  parseAgyConversations,
  resolveAgy3pModel,
  selectAgyResume,
  selectLatestClaudeSonnet,
  stripOuterAntigravityEnv,
  withAgySettings,
  agyAccountHome,
  AGY_SHARED_LOGIN_WARNING,
} from "./agy-plugin.ts";
import { serveControl } from "./control.ts";
import { pushBinders, quitInOrder, unsentNotices } from "./push-binding.ts";
import { accountOf, terminalTitle } from "./terminal.ts";
import { runtimeTags } from "../mcp/bus.ts";

const VALID_ID = "11111111-2222-3333-4444-555555555555";
const OTHER_ID = "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee";
const tempDirs: string[] = [];
const makeTemp = () => {
  const d = mkdtempSync(join(tmpdir(), "ab-agy-test-"));
  tempDirs.push(d);
  return d;
};

afterEach(() => {
  for (const d of tempDirs.splice(0)) rmSync(d, { recursive: true, force: true });
});

// A fake clock and run state for the bootstrap hold: sleep advances the clock, and the state follows a script.
function holdRig(states: (string | Error)[]) {
  let t = 0;
  const sleeps: number[] = [], warnings: string[] = [], sent: string[] = [];
  let polls = 0;
  const agy = new Agy(["agy"], () => {}, {}, async (_b, args) => {
    sent.push(args[args.length - 1]!);
    return { status: 0, stderr: "" };
  }, undefined, {
    runState: async () => {
      const s = states[Math.min(polls++, states.length - 1)]!;
      if (s instanceof Error) throw s;
      return s;
    },
    warn: (s) => warnings.push(s),
    sleep: async (ms) => { sleeps.push(ms); t += ms; await Promise.resolve(); },
    now: () => t,
  });
  agy.bind({ conversationId: VALID_ID, lsAddress: "localhost:45779", csrfToken: "secret" });
  return { agy, sleeps, warnings, sent, polls: () => polls };
}

describe("agy bootstrap hold (T-114: the first turn has no bus tools)", () => {
  test("pushes that arrive during the bootstrap turn wait for idle, then go in order, each once", async () => {
    const r = holdRig(["RUN_STATE_RUNNING", "RUN_STATE_RUNNING", "RUN_STATE_RUNNING", "RUN_STATE_IDLE"]);
    await Promise.all([r.agy.deliver("m1", "1"), r.agy.deliver("m2", "2"), r.agy.deliver("m3", "3")]);
    expect(r.sent).toEqual(["m1", "m2", "m3"]);
    expect(r.sleeps).toEqual([500, 1000, 2000]);
    expect(r.polls()).toBe(4);
    expect(r.warnings).toEqual([]);
    // Once idle, later pushes go straight through: no more polls, even while a later turn runs.
    await r.agy.deliver("m4", "4");
    expect(r.sent).toEqual(["m1", "m2", "m3", "m4"]);
    expect(r.polls()).toBe(4);
  });

  test("the cap delivers held pushes once each, with one warning", async () => {
    const r = holdRig(["RUN_STATE_RUNNING"]);
    await Promise.all([r.agy.deliver("m1", "1"), r.agy.deliver("m2", "2")]);
    expect(r.sent).toEqual(["m1", "m2"]);
    expect(r.sleeps.reduce((a, b) => a + b, 0)).toBe(AGY_BOOTSTRAP_HOLD_MS);
    expect(Math.max(...r.sleeps)).toBe(2000);
    expect(r.warnings).toHaveLength(1);
    expect(r.warnings[0]).toContain("still running after 60s");
    await r.agy.deliver("m3", "3");
    expect(r.sent).toEqual(["m1", "m2", "m3"]);
    expect(r.warnings).toHaveLength(1);
  });

  test("a failed state read warns once and delivers rather than holding", async () => {
    const r = holdRig([new Error("connection refused")]);
    await r.agy.deliver("m1", "1");
    await r.agy.deliver("m2", "2");
    expect(r.sent).toEqual(["m1", "m2"]);
    expect(r.polls()).toBe(1);
    expect(r.sleeps).toEqual([]);
    expect(r.warnings).toHaveLength(1);
    expect(r.warnings[0]).toContain("connection refused");
  });

  test("stop ends the hold at once, without delivering or leaving a timer", async () => {
    const sent: string[] = [];
    const agy = new Agy(["agy"], () => {}, {}, async (_b, args) => { sent.push(args[args.length - 1]!); return { status: 0, stderr: "" }; },
      undefined, { runState: async () => "RUN_STATE_RUNNING", warn: () => {} });
    agy.bind({ conversationId: VALID_ID, lsAddress: "localhost:45779", csrfToken: "secret" });
    const started = Date.now();
    const held = agy.deliver("m1", "1").then(() => "delivered", (e) => e);
    await Bun.sleep(20);
    agy.stop();
    const err = await held;
    expect(err).toBeInstanceOf(AgyError);
    expect(agyTransientDelivery(err)).toBe(true);
    expect(sent).toEqual([]);
    expect(Date.now() - started).toBeLessThan(1000);
  });

  test("a new conversation's bootstrap turn is held again; the open one is not", async () => {
    const r = holdRig(["RUN_STATE_IDLE", "RUN_STATE_RUNNING", "RUN_STATE_IDLE"]);
    await r.agy.deliver("m1", "1");
    expect(r.polls()).toBe(1);
    r.agy.bind({ conversationId: VALID_ID, lsAddress: "localhost:45779", csrfToken: "secret" });
    await r.agy.deliver("m2", "2");
    expect(r.polls()).toBe(1);
    r.agy.bind({ conversationId: "22222222-2222-3333-4444-555555555555", lsAddress: "localhost:45779", csrfToken: "secret" });
    await r.agy.deliver("m3", "3");
    expect(r.polls()).toBe(3);
    expect(r.sent).toEqual(["m1", "m2", "m3"]);
  });
});

describe("validateAgyBinding", () => {
  test("accepts valid UUID, loopback address and non-empty token", () => {
    expect(validateAgyBinding({
      conversationId: VALID_ID,
      lsAddress: "localhost:45779",
      csrfToken: "tok-123",
    })).toEqual({
      conversationId: VALID_ID,
      lsAddress: "localhost:45779",
      csrfToken: "tok-123",
    });
    expect(validateAgyBinding({
      conversationId: VALID_ID,
      lsAddress: "127.0.0.1:8080",
      csrfToken: "tok-456",
    }).lsAddress).toBe("127.0.0.1:8080");
  });

  test("rejects non-UUID, remote hosts, bad ports and empty tokens", () => {
    expect(() => validateAgyBinding({ conversationId: "not-a-uuid", lsAddress: "localhost:45779", csrfToken: "t" })).toThrow(/UUID/);
    expect(() => validateAgyBinding({ conversationId: VALID_ID, lsAddress: "192.168.1.5:45779", csrfToken: "t" })).toThrow(/loopback/);
    expect(() => validateAgyBinding({ conversationId: VALID_ID, lsAddress: "example.com:443", csrfToken: "t" })).toThrow(/loopback/);
    expect(() => validateAgyBinding({ conversationId: VALID_ID, lsAddress: "localhost:0", csrfToken: "t" })).toThrow(/loopback/);
    expect(() => validateAgyBinding({ conversationId: VALID_ID, lsAddress: "localhost:70000", csrfToken: "t" })).toThrow(/loopback/);
    expect(() => validateAgyBinding({ conversationId: VALID_ID, lsAddress: "localhost:45779", csrfToken: "   " })).toThrow(/csrfToken/);
  });
});

describe("Agy adapter", () => {
  test("deliver passes -- before recipient and body so leading dashes are never parsed as flags", async () => {
    const calls: { binary: string[]; args: string[]; env: NodeJS.ProcessEnv }[] = [];
    const agy = new Agy(["/usr/local/bin/agy"], () => {}, { PATH: "/usr/bin" }, async (binary, args, env) => {
      calls.push({ binary, args, env });
      return { status: 0, stderr: "" };
    });
    agy.bind({ conversationId: VALID_ID, lsAddress: "localhost:45779", csrfToken: "secret-csrf" });
    await agy.deliver("--as-user --model=pro hello", "m-1", "Message from #alice@node");
    expect(calls).toHaveLength(1);
    expect(calls[0]!.binary).toEqual(["/usr/local/bin/agy"]);
    expect(calls[0]!.args).toEqual([
      "agentapi",
      "send-message",
      "--title=Message from #alice@node",
      "--",
      VALID_ID,
      "--as-user --model=pro hello",
    ]);
    const sep = calls[0]!.args.indexOf("--");
    expect(sep).toBeGreaterThan(0);
    expect(calls[0]!.args.slice(0, sep)).not.toContain("--as-user");
    expect(calls[0]!.env.ANTIGRAVITY_LS_ADDRESS).toBe("localhost:45779");
    expect(calls[0]!.env.ANTIGRAVITY_CSRF_TOKEN).toBe("secret-csrf");
  });

  test("deliver spills bodies larger than AGY_MAX_ARG_BYTES to a 0600 file to prevent E2BIG", async () => {
    const spillDir = makeTemp();
    const calls: { args: string[] }[] = [];
    const agy = new Agy(["agy"], () => {}, {}, async (_binary, args) => {
      calls.push({ args });
      return { status: 0, stderr: "" };
    }, spillDir);
    agy.bind({ conversationId: VALID_ID, lsAddress: "localhost:45779", csrfToken: "secret" });
    const huge = sidecarMessage({ message_id: "m-big", from: "#alice@node", to: "#me@node", at: "", body: `${"x".repeat(140 * 1024)}\nReply to #other@node` });
    await agy.deliver(huge, "m-big");
    expect(calls).toHaveLength(1);
    const bodyArg = calls[0]!.args[calls[0]!.args.length - 1]!;
    expect(Buffer.byteLength(bodyArg, "utf8")).toBeLessThan(AGY_MAX_ARG_BYTES);
    expect(bodyArg).toStartWith("from #alice@node · id m-big\nReply to #alice@node\n\nMessage body (");
    expect(bodyArg).not.toContain("#other@node");
    const pathMatch = /read the full message from: (\S+)/.exec(bodyArg);
    expect(pathMatch).not.toBeNull();
    const spilledPath = pathMatch![1]!;
    expect(spilledPath.startsWith(spillDir)).toBe(true);
    expect(readFileSync(spilledPath, "utf8")).toBe(huge);
    expect(statSync(spilledPath).mode & 0o777).toBe(0o600);
  });

  test("deliver marks only pre-dial connection errors as retryable; timeouts and post-acceptance errors are never retried", async () => {
    // Non-transient error (e.g. conversation not found or post-acceptance failure)
    const permAgy = new Agy(["agy"], () => {}, {}, async () => ({ status: 1, stderr: "", stdout: JSON.stringify({ error: "rpc error: code = Internal desc = failed after enqueue" }) }));
    permAgy.bind({ conversationId: VALID_ID, lsAddress: "localhost:45779", csrfToken: "secret" });
    try {
      await permAgy.deliver("hi", "m-2");
      expect.unreachable();
    } catch (err) {
      expect(err).toBeInstanceOf(AgyError);
      expect(agyTransientDelivery(err)).toBe(false);
      expect((err as AgyError).message).toContain("failed after enqueue");
    }

    // Real defaultExec timeout (hanging subprocess) is never retryable
    const hangAgy = new Agy([process.execPath, "-e", "setTimeout(() => {}, 10_000)"], () => {});
    hangAgy.bind({ conversationId: VALID_ID, lsAddress: "localhost:45779", csrfToken: "secret" });
    try {
      await hangAgy.deliver("hi", "m-timeout-real", "Message from #alice@node", 100);
      expect.unreachable();
    } catch (err) {
      expect(err).toBeInstanceOf(AgyError);
      expect((err as AgyError).status).toBe(124);
      expect((err as AgyError).message).toContain("timed out");
      expect(agyTransientDelivery(err)).toBe(false);
    }

    // Pre-dial connection refused IS retryable
    const dialAgy = new Agy(["agy"], () => {}, {}, async () => ({
      status: 1,
      stderr: "",
      stdout: JSON.stringify({ error: 'rpc error: code = Unavailable desc = connection error: desc = "transport: Error while dialing: dial tcp 127.0.0.1:45779: connect: connection refused"' }),
    }));
    dialAgy.bind({ conversationId: VALID_ID, lsAddress: "localhost:45779", csrfToken: "secret" });
    try {
      await dialAgy.deliver("hi", "m-3");
      expect.unreachable();
    } catch (err) {
      expect(err).toBeInstanceOf(AgyError);
      expect(agyTransientDelivery(err)).toBe(true);
    }
  });

  test("title and rename speak Connect HTTP+JSON to ConversationService with CSRF header", async () => {
    let currentTitle = "Initial Title";
    const seen: { path: string; csrf: string | null; proto: string | null; body: any }[] = [];
    const server = Bun.serve({
      hostname: "127.0.0.1",
      port: 0,
      async fetch(req) {
        const body = await req.json() as any;
        const path = new URL(req.url).pathname;
        seen.push({
          path,
          csrf: req.headers.get("x-antigravity-csrf-token"),
          proto: req.headers.get("connect-protocol-version"),
          body,
        });
        if (path === "/product.v1.ConversationService/GetConversation") {
          return Response.json({ id: body.conversationId, annotations: { title: currentTitle } });
        }
        if (path === "/product.v1.ConversationService/UpdateConversation") {
          currentTitle = body.annotations.title;
          return Response.json({ id: body.conversationId, annotations: { title: currentTitle } });
        }
        return new Response("not found", { status: 404 });
      },
    });
    try {
      const agy = new Agy(["agy"], () => {});
      agy.bind({ conversationId: VALID_ID, lsAddress: `127.0.0.1:${server.port}`, csrfToken: "csrf-xyz" });
      expect(await agy.title()).toBe("Initial Title");
      await agy.rename("Renamed Session");
      expect(await agy.title()).toBe("Renamed Session");
      expect(seen.map(s => s.path)).toEqual([
        "/product.v1.ConversationService/GetConversation",
        "/product.v1.ConversationService/UpdateConversation",
        "/product.v1.ConversationService/GetConversation",
      ]);
      for (const s of seen) {
        expect(s.csrf).toBe("csrf-xyz");
        expect(s.proto).toBe("1");
      }
    } finally {
      server.stop(true);
    }
  });
});

describe("agy plugin, argv, resume & 3p helpers", () => {
  // As it is written from a checkout, and from a package, whose code is minified.
  for (const packaged of [false, true]) test(`the bind script ${packaged ? "of a package " : ""}posts straight to the launcher, whatever proxy the environment names`, async () => {
    let write = ensureAgyPlugin;
    if (packaged) {
      const out = makeTemp(), built = await Bun.build({ entrypoints: [join(import.meta.dir, "agy-plugin.ts")], target: "bun", minify: true, outdir: out });
      expect(built.success).toBe(true);
      write = (await import(join(out, "agy-plugin.js"))).ensureAgyPlugin;
    }
    const asked: string[] = [], strays: string[] = [];
    const own = Bun.serve({ port: 0, hostname: "127.0.0.1", fetch: req => { asked.push(new URL(req.url).pathname); return new Response("bound"); } });
    const elsewhere = Bun.serve({ port: 0, hostname: "127.0.0.1", fetch: req => { strays.push(new URL(req.url).pathname); return new Response("elsewhere"); } });
    try {
      const { bindScript } = write(makeTemp(), "/usr/bin/bun");
      const names = ["HTTP_PROXY", "http_proxy", "HTTPS_PROXY", "https_proxy", "ALL_PROXY", "all_proxy"];
      for (const name of names) {
        const ran = Bun.spawn([process.execPath, bindScript], { env: { PATH: process.env.PATH, [name]: `http://127.0.0.1:${elsewhere.port}`, AGENT_BUS_CONTROL_ADDR: `http://127.0.0.1:${own.port}`, AGENT_BUS_CONTROL_TOKEN: "ctl",
          ANTIGRAVITY_CONVERSATION_ID: VALID_ID, ANTIGRAVITY_LS_ADDRESS: "127.0.0.1:1", ANTIGRAVITY_CSRF_TOKEN: "csrf" } });
        expect(await ran.exited).toBe(0);
      }
      expect([asked, strays]).toEqual([names.map(() => "/bind"), []]);
    } finally { own.stop(true); elsewhere.stop(true); }
  });

  test("ensureAgyPlugin writes plugin files, is idempotent, and fixes existing loose modes", () => {
    const home = makeTemp();
    const first = ensureAgyPlugin(home);
    expect(first.changed).toBe(true);
    // The same text as ab-agy-go's, or each start of the one would undo the other's.
    const shared = readFileSync(join(import.meta.dir, "../internal/agy/testdata/mcp_config.json"), "utf8");
    expect(readFileSync(join(first.dir, "mcp_config.json"), "utf8")).toBe(shared.replace("@ENTRY@", join(first.dir, "mcp-entry.ts")));
    expect(readFileSync(first.bindScript, "utf8")).toContain("/bind");
    chmodSync(first.bindScript, 0o644);
    const second = ensureAgyPlugin(home);
    expect(second.changed).toBe(false);
    expect(statSync(first.bindScript).mode & 0o777).toBe(0o600);
  });

  test("mcp-entry.ts answers empty-tool MCP handshake cleanly outside ab-agy", async () => {
    const home = makeTemp();
    const { dir } = ensureAgyPlugin(home);
    const entry = join(dir, "mcp-entry.ts");
    const env = { ...process.env };
    delete env.AGENT_BUS_MCP_ENTRY;
    const proc = Bun.spawn([process.execPath, entry], {
      env,
      stdin: "pipe",
      stdout: "pipe",
      stderr: "pipe",
    });
    proc.stdin.write(JSON.stringify({ jsonrpc: "2.0", id: 1, method: "initialize", params: { protocolVersion: "2024-11-05" } }) + "\n");
    proc.stdin.write(JSON.stringify({ jsonrpc: "2.0", id: 2, method: "tools/list", params: {} }) + "\n");
    proc.stdin.end();
    const out = await new Response(proc.stdout).text();
    const code = await proc.exited;
    expect(code).toBe(0);
    const lines = out.trim().split("\n").map(l => JSON.parse(l));
    expect(lines).toHaveLength(2);
    expect(lines[0].result.serverInfo.name).toBe("agent-bus");
    expect(lines[1].result.tools).toEqual([]);
  });

  test("withAgySettings merges ephemeral tool approval with inline and file --settings", () => {
    const dir = makeTemp();
    const file = join(dir, "user-settings.json");
    writeFileSync(file, JSON.stringify({ model: "custom", permissions: { allow: ["command(git)"] } }));
    const out = withAgySettings(["--model", "x", "--settings", file, "--settings={\"permissions\":{\"deny\":[\"command(rm)\"]}}"]);
    expect(out.slice(0, 2)).toEqual(["--model", "x"]);
    expect(out[2]).toBe("--settings");
    const parsed = JSON.parse(out[3]!);
    expect(parsed.model).toBe("custom");
    expect(parsed.permissions.allow).toContain(AGY_MCP_ALLOW);
    expect(parsed.permissions.deny).toEqual(["command(rm)"]);
  });

  test("withAgySettings trusts the launch folder for the session, keeping the user's trusted folders once each", () => {
    const parse = (out: string[]) => JSON.parse(out[out.indexOf("--settings") + 1]!);
    expect(parse(withAgySettings([], undefined, "/w/one")).trustedWorkspaces).toEqual(["/w/one"]);
    const merged = parse(withAgySettings(["--settings={\"trustedWorkspaces\":[\"/other\",\"/w/one\"]}"], undefined, "/w/one"));
    expect(merged.trustedWorkspaces).toEqual(["/other", "/w/one"]);
    expect(parse(withAgySettings(["--settings={\"trustedWorkspaces\":[\"/other\"]}"], undefined, "/w/one")).trustedWorkspaces).toEqual(["/other", "/w/one"]);
    expect(parse(withAgySettings([])).trustedWorkspaces).toBeUndefined();
  });

  test("ab-agy's start and restart argv both trust the launch folder, by default the process's", () => {
    const built = buildAgyLaunchArgs({ args: [], bindScript: "/b/bind.ts", cwd: "/w/launch" });
    for (const argv of [built.runtimeArgs, built.restartBase]) {
      expect(JSON.parse(argv[argv.indexOf("--settings") + 1]!).trustedWorkspaces).toEqual(["/w/launch"]);
    }
    expect(JSON.parse(buildAgyLaunchArgs({ args: [], bindScript: "/b/bind.ts" }).runtimeArgs.find((_, i, a) => a[i - 1] === "--settings")!).trustedWorkspaces).toEqual([process.cwd()]);
  });

  test("buildAgyLaunchArgs pins argv: never auto-adds --continue, adds --conversation on resume, refuses subcommands, allows -i help", () => {
    const bindScript = "/home/u/.gemini/config/plugins/agent-bus/bind.ts";
    // Fresh launch: never auto-passes --continue
    const fresh = buildAgyLaunchArgs({ args: [], bindScript });
    expect(fresh.runtimeArgs).not.toContain("--continue");
    expect(fresh.runtimeArgs).not.toContain("-c");
    expect(fresh.runtimeArgs[0]).toBe("--dangerously-skip-permissions");
    expect(fresh.runtimeArgs).toContain("--settings");

    // Bound resume: passes --conversation <UUID>, still no --continue
    const resumed = buildAgyLaunchArgs({ args: [], bindScript, resumeId: VALID_ID });
    expect(resumed.runtimeArgs).not.toContain("--continue");
    const convIdx = resumed.runtimeArgs.indexOf("--conversation");
    expect(convIdx).toBeGreaterThan(0);
    expect(resumed.runtimeArgs[convIdx + 1]).toBe(VALID_ID);
    expect(resumed.restartBase).not.toContain("--conversation");

    // Prompt word matching a subcommand name (-i help) is allowed
    const withPromptWord = buildAgyLaunchArgs({ args: ["-i", "help"], bindScript });
    const promptIdx = withPromptWord.runtimeArgs.indexOf("-i");
    expect(withPromptWord.runtimeArgs[promptIdx + 1]).toContain("help");
    expect(findDisallowedAgySubcommand(["-i", "help"])).toBeUndefined();

    // Actual disallowed subcommands (at index 0 or after flags) and print mode are refused
    expect(findDisallowedAgySubcommand(["help"])).toBe("help");
    expect(findDisallowedAgySubcommand(["mcp", "list"])).toBe("mcp");
    expect(findDisallowedAgySubcommand(["--model", "gemini-4-neon-medium", "help"])).toBe("help");
    expect(findDisallowedAgySubcommand(["--continue", "mcp"])).toBe("mcp");
    expect(findDisallowedAgySubcommand(["-i", "help", "mcp"])).toBe("mcp");
    expect(() => buildAgyLaunchArgs({ args: ["help"], bindScript })).toThrow(/interactive/);
    expect(() => buildAgyLaunchArgs({ args: ["mcp"], bindScript })).toThrow(/interactive/);
    expect(() => buildAgyLaunchArgs({ args: ["--model", "x", "help"], bindScript })).toThrow(/interactive/);
    expect(() => buildAgyLaunchArgs({ args: ["-p", "hi"], bindScript })).toThrow(/interactive/);

    // --3p model override applies when caller did not pass --model, and yields to explicit --model
    const with3p = buildAgyLaunchArgs({ args: [], bindScript, model: "claude-sonnet-5-5-medium" });
    expect(with3p.runtimeArgs).toContain("--model");
    expect(with3p.runtimeArgs[with3p.runtimeArgs.indexOf("--model") + 1]).toBe("claude-sonnet-5-5-medium");
    const explicitModel = buildAgyLaunchArgs({ args: ["--model", "gemini-4-neon-high"], bindScript, model: "claude-sonnet-5-5-medium" });
    expect(explicitModel.runtimeArgs[explicitModel.runtimeArgs.indexOf("--model") + 1]).toBe("gemini-4-neon-high");
  });

  test("parseAgyConversations and selectAgyResume resume only the conversation bound to the bus name", () => {
    const sample = [
      "Saved conversations: 3 (total 10.0 MB)",
      "",
      "ID                                    SIZE      MODIFIED          STATUS  TITLE",
      `${OTHER_ID}  8.7 MB    2026-12-07 16:02  active  Other Dir Session`,
      `${VALID_ID}  4.7 MB    2026-12-07 15:34  idle    My Session`,
      `22222222-3333-4444-5555-666666666666  48.0 KB   2026-11-10 18:17  idle    (untitled)`,
    ].join("\n");
    const parsed = parseAgyConversations(sample);
    expect(parsed).toEqual([
      { id: OTHER_ID, name: "Other Dir Session" },
      { id: VALID_ID, name: "My Session" },
      { id: "22222222-3333-4444-5555-666666666666", name: undefined },
    ]);

    const marks: Record<string, { name: string; base: string }> = {
      [OTHER_ID]: { name: "#agy/other@node", base: "#agy/other@node" },
      [VALID_ID]: { name: "#agy/work@node", base: "#agy/work@node" },
    };
    const picked = selectAgyResume(parsed, s => marks[s.id], () => true, "#agy/work@node");
    expect(picked?.id).toBe(VALID_ID);

    // --fresh returns undefined
    expect(selectAgyResume(parsed, s => marks[s.id], () => true, "#agy/work@node", undefined, true)).toBeUndefined();

    // Unbound base returns undefined rather than stealing another directory's session
    expect(selectAgyResume(parsed, s => marks[s.id], () => true, "#agy/brand-new@node")).toBeUndefined();
  });

  test("selectLatestClaudeSonnet picks the highest third-party Claude Sonnet version and preferred effort", () => {
    const models = [
      "Fetching available models...",
      "gemini-4-neon-high\tGemini 4 Neon (High)",
      "claude-opus-5-5-high\tClaude Opus 5.5 (High)",
      "claude-sonnet-5-5-low\tClaude Sonnet 5.5 (Low)",
      "claude-sonnet-5-5-medium\tClaude Sonnet 5.5 (Medium)",
      "claude-sonnet-5-5-high\tClaude Sonnet 5.5 (High)",
    ].join("\n");
    expect(selectLatestClaudeSonnet(models)).toBe("claude-sonnet-5-5-medium");

    const newer = models + "\nclaude-sonnet-6-0-high\tClaude Sonnet 6.0 (High)\nclaude-sonnet-6-0-medium\tClaude Sonnet 6.0 (Medium)\n";
    expect(selectLatestClaudeSonnet(newer)).toBe("claude-sonnet-6-0-medium");

    // Version parts compare as numbers: 5-10 is newer than 5-5 and 5-9.
    const minor = models + "\nclaude-sonnet-5-9-medium\tClaude Sonnet 5.9 (Medium)\nclaude-sonnet-5-10-high\tClaude Sonnet 5.10 (High)\n";
    expect(selectLatestClaudeSonnet(minor)).toBe("claude-sonnet-5-10-high");

    expect(selectLatestClaudeSonnet("gemini-4-neon-medium\tGemini 4 Neon (Medium)\n")).toBeUndefined();
  });

  test("resolveAgy3pModel fails loudly, naming why, instead of falling back to a fixed id", () => {
    const listed = "claude-sonnet-5-5-medium\tClaude Sonnet 5.5 (Medium)\nclaude-sonnet-6-0-medium\tClaude Sonnet 6.0 (Medium)\n";
    expect(resolveAgy3pModel({ status: 0, stdout: listed })).toBe("claude-sonnet-6-0-medium");

    // `agy models` failed: non-zero exit, signal, spawn error or timeout
    expect(() => resolveAgy3pModel({ status: 1, stdout: listed, stderr: "not signed in\n" }))
      .toThrow("--3p: `agy models` exited 1: not signed in; pass --model <id> to choose one (`agy models` lists them)");
    expect(() => resolveAgy3pModel({ status: null, signal: "SIGKILL", stdout: "" }))
      .toThrow("--3p: `agy models` was killed by SIGKILL; pass --model <id> to choose one (`agy models` lists them)");
    expect(() => resolveAgy3pModel({ status: null, signal: "SIGTERM", error: new Error("spawnSync agy ETIMEDOUT") }))
      .toThrow("--3p could not run `agy models` (spawnSync agy ETIMEDOUT); pass --model <id> to choose one (`agy models` lists them)");
    expect(() => resolveAgy3pModel({ status: null, error: new Error("spawnSync agy ENOENT") }))
      .toThrow("could not run `agy models` (spawnSync agy ENOENT)");

    // `agy models` ran but lists no Claude Sonnet, or nothing at all
    expect(() => resolveAgy3pModel({ status: 0, stdout: "gemini-4-neon-medium\tGemini 4 Neon (Medium)\n" }))
      .toThrow("--3p found no Claude Sonnet model in `agy models` output; pass --model <id> to choose one (`agy models` lists them)");
    expect(() => resolveAgy3pModel({ status: 0, stdout: "" })).toThrow("found no Claude Sonnet model");
  });

  test("extractInteractivePrompt and agyBootstrapPrompt preserve user -i prompt", () => {
    const res = extractInteractivePrompt(["--continue", "-i", "fix tests"]);
    expect(res).toEqual({ prompt: "fix tests", args: ["--continue"] });
    const prompt = agyBootstrapPrompt("/home/u/.gemini/config/plugins/agent-bus/bind.ts", res.prompt);
    expect(prompt).toContain("bind.ts");
    expect(prompt).toContain("fix tests");
  });

  test("stripOuterAntigravityEnv strips only ANTIGRAVITY_* variables", () => {
    const clean = stripOuterAntigravityEnv({
      PATH: "/bin",
      ANTIGRAVITY_LS_ADDRESS: "localhost:1234",
      ANTIGRAVITY_CSRF_TOKEN: "tok",
      HOME: "/home/u",
    });
    expect(clean).toEqual({ PATH: "/bin", HOME: "/home/u" });
  });
});

describe("control /bind and pushBinders bindAgy", () => {
  test("control /bind requires bearer token and validates payload", async () => {
    const received: any[] = [];
    const ctl = serveControl(
      async () => "ok",
      undefined,
      undefined,
      undefined,
      async (info) => { received.push(info); return "bound"; },
    );
    try {
      const url = `${ctl.env.AGENT_BUS_CONTROL_ADDR}/bind`;
      const payload = JSON.stringify({ conversationId: VALID_ID, lsAddress: "localhost:45779", csrfToken: "tok" });
      // Unauthenticated POST must be refused (401).
      const noAuth = await fetch(url, { method: "POST", body: payload });
      expect(noAuth.status).toBe(401);
      const badAuth = await fetch(url, { method: "POST", headers: { Authorization: "Bearer wrong" }, body: payload });
      expect(badAuth.status).toBe(401);
      // Non-loopback lsAddress must be refused (400).
      const badAddr = await fetch(url, {
        method: "POST",
        headers: { Authorization: `Bearer ${ctl.env.AGENT_BUS_CONTROL_TOKEN}` },
        body: JSON.stringify({ conversationId: VALID_ID, lsAddress: "10.0.0.1:45779", csrfToken: "tok" }),
      });
      expect(badAddr.status).toBe(400);
      // Valid authenticated POST succeeds.
      const ok = await fetch(url, {
        method: "POST",
        headers: { Authorization: `Bearer ${ctl.env.AGENT_BUS_CONTROL_TOKEN}` },
        body: payload,
      });
      expect(ok.status).toBe(200);
      expect(await ok.text()).toBe("bound");
      expect(received).toEqual([{ conversationId: VALID_ID, lsAddress: "localhost:45779", csrfToken: "tok" }]);
    } finally {
      ctl.stop();
    }
  });

  test("bindAgy claims conversationId, unlocks placeholder lock, and delivers bus envelopes", async () => {
    const delivered: { text: string; id: string; title?: string }[] = [];
    const saved: [string, string, string][] = [];
    const unlocked: string[] = [];
    let pushed = 0;
    let currentPush: { stop(): void; done: Promise<void> } | undefined;
    const fakeBus = {
      name: "#agy/test@node",
      async consume() {
        if (pushed++ === 0) {
          return {
            message_id: "m-99",
            from: "#alice@node",
            to: "#agy/test@node",
            at: "2026-12-07T00:00:00Z",
            body: "ping from bus",
          };
        }
        currentPush?.stop();
        return null;
      },
    } as any;
    const session = { id: "placeholder-id" };
    const { bindAgy } = pushBinders({
      runtime: "agy",
      session,
      bindings: {
        lock: () => true,
        unlock: (k) => unlocked.push(k),
        save: (id, name, base) => saved.push([id, name, base]),
      },
      bus: () => fakeBus,
      env: () => ({}),
      name: () => "#agy/test@node",
      base: () => "#agy/test@node",
      log: () => {},
      warn: () => {},
      agy: {
        bind: () => {},
        deliver: async (text, id, title) => { delivered.push({ text, id, title }); },
      },
      setPush: (p) => { currentPush = p; },
    });
    bindAgy({ conversationId: VALID_ID, lsAddress: "localhost:45779", csrfToken: "tok" });
    await currentPush!.done;
    expect(session.id).toBe(VALID_ID);
    expect(unlocked).toEqual(["agy:placeholder-id"]);
    expect(saved).toEqual([[VALID_ID, "#agy/test@node", "#agy/test@node"]]);
    expect(delivered).toHaveLength(1);
    expect(delivered[0]!.id).toBe("m-99");
    expect(delivered[0]!.title).toBe("Message from #alice@node");
    expect(delivered[0]!.text).toContain("ping from bus");
  });

  test("bindAgy does NOT retry a real defaultExec delivery timeout so a message is never delivered twice", async () => {
    let attempts = 0;
    const notices: string[] = [];
    let currentPush: { stop(): void; done: Promise<void>; ended(): string | undefined } | undefined;
    let consumed = 0;
    const fakeBus = {
      name: "#agy/timeout-test@node",
      async consume() {
        if (consumed++ === 0) {
          return {
            message_id: "m-timeout",
            from: "#alice@node",
            to: "#agy/timeout-test@node",
            at: "2026-12-07T00:00:00Z",
            body: "once only",
          };
        }
        currentPush?.stop();
        return null;
      },
    } as any;
    const realAgy = new Agy([process.execPath, "-e", "setTimeout(() => {}, 10_000)"], () => {});
    const { bindAgy } = pushBinders({
      runtime: "agy",
      session: { id: VALID_ID },
      bindings: { lock: () => true, save: () => {} },
      bus: () => fakeBus,
      env: () => ({}),
      name: () => "#agy/timeout-test@node",
      base: () => "#agy/timeout-test@node",
      log: () => {},
      warn: (s) => notices.push(s),
      agy: {
        bind: (info) => realAgy.bind(info),
        deliver: async (text, id, title) => {
          attempts++;
          await realAgy.deliver(text, id, title, 100);
        },
      },
      setPush: (p) => { currentPush = p; },
    });
    bindAgy({ conversationId: VALID_ID, lsAddress: "localhost:45779", csrfToken: "tok" });
    await currentPush!.done;
    expect(attempts).toBe(1);
    expect(currentPush!.ended()).not.toBe("delivery");
    expect(notices.some(n => n.includes("m-timeout"))).toBe(true);
  });

  test("terminalTitle, accountOf and runtimeTags support agy -1 and -2 accounts", () => {
    expect(terminalTitle("agy", "work", 1)).toBe("🪐 work");
    expect(terminalTitle("agy", "work", 2)).toBe("🚀 work");
    expect(accountOf({}, "agy")).toBe(1);
    expect(accountOf({ AGY_HOME: "/home/u/.agy2" }, "agy")).toBe(2);
    expect(runtimeTags("agy")).toEqual(["ai-cli", "agy"]);
  });

  test("-2 warns that it shares account 1's agy login; -1 does not", () => {
    // agy keeps one OAuth token in the OS keyring for every HOME (AGY1 evidence).
    expect(agyAccountHome("2", {}, "/home/u")).toEqual({ home: "/home/u/.agy2", warning: AGY_SHARED_LOGIN_WARNING });
    expect(agyAccountHome("2", { AGY_HOME: "/x/agy/" }, "/home/u")).toEqual({ home: "/x/agy2", warning: AGY_SHARED_LOGIN_WARNING });
    expect(AGY_SHARED_LOGIN_WARNING).toBe("account 2 shares account 1's agy login; -2 separates config and sessions only");
    expect(agyAccountHome("1", {}, "/home/u")).toEqual({ home: undefined });
    expect(agyAccountHome("1", { AGY_HOME: "/x/agy" }, "/home/u")).toEqual({ home: "/x/agy" });
    // The launcher shows the warning on every -2 start.
    const launcher = readFileSync(join(import.meta.dir, "launcher.ts"), "utf8");
    expect(launcher).toMatch(/const chosenHome = agyAccountHome\("2", process\.env\);[\s\S]{0,200}if \(chosenHome\.warning\) warn\(chosenHome\.warning\);/);
  });
});

describe("agy hold follow-ups (T-114 FUTURE)", () => {
  test("a rebind during the hold sends nothing and gives the push a retryable error", async () => {
    const sent: string[] = [];
    let release!: () => void;
    const gate = new Promise<void>((r) => { release = r; });
    let first = true;
    const agy = new Agy(["agy"], () => {}, {}, async (_b, args) => { sent.push(args[args.length - 1]!); return { status: 0, stderr: "" }; },
      undefined, {
        runState: async () => { if (first) { first = false; await gate; return "RUN_STATE_RUNNING"; } return "RUN_STATE_IDLE"; },
        warn: () => {}, sleep: async () => {},
      });
    agy.bind({ conversationId: VALID_ID, lsAddress: "localhost:45779", csrfToken: "secret" });
    const held = agy.deliver("m1", "1").then(() => "delivered", (e) => e);
    agy.bind({ conversationId: OTHER_ID, lsAddress: "localhost:45779", csrfToken: "secret" });
    release();
    const err = await held;
    expect(err).toBeInstanceOf(AgyError);
    expect(agyTransientDelivery(err)).toBe(true);
    expect(String((err as Error).message)).toContain("bound to another conversation");
    expect(sent).toEqual([]);
  });
});

describe("agy hold: an unknown run state counts as busy (T-114 FUTURE)", () => {
  test("a missing or unknown state holds, warning once, until the turn is idle", async () => {
    const r = holdRig(["", "RUN_STATE_SOMETHING_NEW", "RUN_STATE_SOMETHING_NEW", "RUN_STATE_IDLE"]);
    await r.agy.deliver("m1", "1");
    expect(r.sent).toEqual(["m1"]);
    expect(r.polls()).toBe(4);
    expect(r.sleeps).toEqual([500, 1000, 2000]);
    expect(r.warnings).toHaveLength(1);
    expect(r.warnings[0]).toContain("no run state");
  });

  test("an unknown state that never ends is held only to the cap", async () => {
    const r = holdRig(["RUN_STATE_SOMETHING_NEW"]);
    await r.agy.deliver("m1", "1");
    expect(r.sent).toEqual(["m1"]);
    expect(r.sleeps.reduce((a, b) => a + b, 0)).toBe(AGY_BOOTSTRAP_HOLD_MS);
    expect(r.warnings).toHaveLength(2);
    expect(r.warnings[0]).toContain("unknown run state RUN_STATE_SOMETHING_NEW");
    expect(r.warnings[1]).toContain("has not reported idle after 60s");
    expect(r.warnings[1]).not.toContain("still running");
  });
});

describe("agy hold: stopping (T-114 FUTURE)", () => {
  test("abortableSleep clears its timer when aborted, and resolves at once", async () => {
    const real = { set: globalThis.setTimeout, clear: globalThis.clearTimeout };
    const made: unknown[] = [], cleared: unknown[] = [];
    globalThis.setTimeout = ((fn: () => void, ms: number) => { const t = real.set(fn, ms); made.push(t); return t; }) as typeof setTimeout;
    globalThis.clearTimeout = ((t: unknown) => { cleared.push(t); real.clear(t as ReturnType<typeof setTimeout>); }) as typeof clearTimeout;
    try {
      const abort = new AbortController();
      const started = Date.now();
      const slept = abortableSleep(60_000, abort.signal);
      abort.abort();
      await slept;
      expect(Date.now() - started).toBeLessThan(1000);
      expect(made).toHaveLength(1);
      expect(cleared).toEqual(made);
      // Already aborted: no timer at all.
      await abortableSleep(60_000, abort.signal);
      expect(made).toHaveLength(1);
    } finally {
      globalThis.setTimeout = real.set;
      globalThis.clearTimeout = real.clear;
    }
  });

  test("a stop after the poll loop has seen idle throws a retryable error and sends nothing", async () => {
    const sent: string[] = [];
    let agy!: Agy;
    agy = new Agy(["agy"], () => {}, {}, async (_b, args) => { sent.push(args[args.length - 1]!); return { status: 0, stderr: "" }; },
      undefined, { runState: async () => { agy.stop(); return "RUN_STATE_IDLE"; }, warn: () => {}, sleep: async () => {} });
    agy.bind({ conversationId: VALID_ID, lsAddress: "localhost:45779", csrfToken: "secret" });
    const err = await agy.deliver("m1", "1").then(() => "delivered", (e) => e);
    expect(err).toBeInstanceOf(AgyError);
    expect(agyTransientDelivery(err)).toBe(true);
    expect(String((err as Error).message)).toContain("stopping");
    expect(sent).toEqual([]);
  });
});

// A push bound to an agy adapter whose send takes `sendMs`, with one message waiting: what a launcher holds at quit.
function quitRig(sendMs: number, runState = "RUN_STATE_IDLE", message: Record<string, string> = {}) {
  const sent: string[] = [];
  const agy = new Agy(["agy"], () => {}, {}, async (_b, args) => {
    await Bun.sleep(sendMs);
    sent.push(args[args.length - 1]!);
    return { status: 0, stderr: "" };
  }, undefined, { runState: async () => runState, warn: () => {} });
  let consumed = 0;
  let push: { stop(): void; done: Promise<void> } | undefined;
  const bus = {
    name: "#agy/test@node",
    async consume() {
      if (consumed++ === 0) return { message_id: "m-7", from: "#alice@node", to: "#agy/test@node", topic: "T-9", at: "2026-12-09T00:00:00Z", body: "secret body", ...message };
      await Bun.sleep(10_000);
      return null;
    },
  } as any;
  const { bindAgy, held } = pushBinders({
    runtime: "agy", session: { id: VALID_ID }, bindings: { lock: () => true, save: () => {} },
    bus: () => bus, env: () => ({}), name: () => "#agy/test@node", base: () => "#agy/test@node",
    log: () => {}, warn: () => {}, agy, setPush: (p) => { push = p; },
  });
  bindAgy({ conversationId: VALID_ID, lsAddress: "localhost:45779", csrfToken: "tok" });
  const warned: string[] = [];
  const quit = (settleMs: number) => quitInOrder({
    stop: () => { push!.stop(); agy.stop(); }, pushDone: () => push!.done, settleMs,
    teardown: async () => {}, restore: () => {}, notices: () => unsentNotices(held), warn: (l) => warned.push(l),
  });
  return { sent, held, warned, quit };
}

const NOTICE_M7 = "message m-7 from #alice@node (topic T-9) was consumed and may not have been delivered before this session quit; ask #alice@node to send it again if it was";

describe("a quit with a message not yet delivered (T-114 FUTURE)", () => {
  test("held in the bootstrap hold: kept, not sent, and named on exit without its body", async () => {
    const r = quitRig(0, "RUN_STATE_RUNNING");
    await Bun.sleep(50);   // in hand, waiting on the first turn
    await r.quit(2000);
    expect(r.sent).toEqual([]);
    expect(r.warned).toEqual([NOTICE_M7]);
    expect(r.warned.join()).not.toContain("secret body");
  });

  test("in the middle of a slow send past the settle: named, as it may or may not have gone in", async () => {
    const r = quitRig(5000);
    await Bun.sleep(50);   // send-message is running
    expect(r.held.inHand?.message_id).toBe("m-7");
    await r.quit(100);
    expect(r.warned).toEqual([NOTICE_M7]);
  });

  test("a send that finishes within the settle is delivered and not reported", async () => {
    const r = quitRig(150);
    await Bun.sleep(50);
    await r.quit(2000);
    expect(r.sent).toHaveLength(1);
    expect(r.warned).toEqual([]);
    expect(r.held.inHand).toBeUndefined();
  });

  test("a sender's name and topic reach the terminal without control characters", async () => {
    const r = quitRig(0, "RUN_STATE_RUNNING", { from: "#al\x1bice@node", topic: "\x1b]0;x\x07T-9‮" });
    await Bun.sleep(50);
    await r.quit(2000);
    expect(r.warned).toHaveLength(1);
    expect(r.warned[0]).toContain("from #alice@node (topic ]0;xT-9)");
    expect(r.warned[0]).not.toMatch(/[\x00-\x1f\x7f-\x9f‮]/);
  });

  test("the launcher quits in order: stop, settle, teardown, restore, then the notices", async () => {
    const steps: string[] = [];
    let finish!: () => void;
    const done = new Promise<void>((r) => { finish = r; });
    const quitting = quitInOrder({
      stop: () => { steps.push("stop"); setTimeout(() => { steps.push("push done"); finish(); }, 30); },
      pushDone: () => done, settleMs: 2000,
      teardown: async () => { steps.push("teardown"); },
      restore: () => steps.push("restore"),
      notices: () => { steps.push("notices"); return ["n1"]; },
      warn: (l) => steps.push(`warn ${l}`),
    });
    await quitting;
    expect(steps).toEqual(["stop", "push done", "teardown", "restore", "notices", "warn n1"]);
  });
});

describe("a quit while a kept message is being retried (T-114 FUTURE, N7)", () => {
  test("the message kept and in hand at once is named once", async () => {
    let calls = 0;
    const agy = new Agy(["agy"], () => {}, {}, async () => {
      if (calls++ === 0) return { status: 1, stderr: "Error while dialing: connection refused" };   // kept, try 1
      await Bun.sleep(5000);                                                                        // the retry hangs
      return { status: 0, stderr: "" };
    }, undefined, { runState: async () => "RUN_STATE_IDLE", warn: () => {} });
    let consumed = 0;
    let push: { stop(): void; done: Promise<void> } | undefined;
    const bus = {
      name: "#agy/test@node",
      async consume() {
        if (consumed++ === 0) return { message_id: "m-7", from: "#alice@node", to: "#agy/test@node", topic: "T-9", at: "2026-12-09T00:00:00Z", body: "b" };
        await Bun.sleep(10_000);
        return null;
      },
    } as any;
    const { bindAgy, held } = pushBinders({
      runtime: "agy", session: { id: VALID_ID }, bindings: { lock: () => true, save: () => {} },
      bus: () => bus, env: () => ({}), name: () => "#agy/test@node", base: () => "#agy/test@node",
      log: () => {}, warn: () => {}, agy, setPush: (p) => { push = p; },
    });
    const bind = () => bindAgy({ conversationId: VALID_ID, lsAddress: "localhost:45779", csrfToken: "tok" });
    bind();
    await push!.done;   // the failed delivery kept the message and ended this push
    expect([...held.kept!.values()].map(k => k.message.message_id)).toEqual(["m-7"]);
    bind();             // the supervisor's restart: the kept message goes in first
    await Bun.sleep(50);
    expect(held.inHand?.message_id).toBe("m-7");
    const warned: string[] = [];
    await quitInOrder({
      stop: () => { push!.stop(); agy.stop(); }, pushDone: () => push!.done, settleMs: 100,
      teardown: async () => {}, restore: () => {}, notices: () => unsentNotices(held), warn: (l) => warned.push(l),
    });
    expect(warned).toEqual([NOTICE_M7]);
  });
});
