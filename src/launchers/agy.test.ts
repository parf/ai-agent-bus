import { afterEach, describe, expect, test } from "bun:test";
import { mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { tmpdir } from "node:os";
import { Agy, AgyError, validateAgyBinding } from "../mcp/agy.ts";
import {
  AGY_MCP_ALLOW,
  agyBootstrapPrompt,
  ensureAgyPlugin,
  extractInteractivePrompt,
  stripOuterAntigravityEnv,
  withAgySettings,
} from "./agy-plugin.ts";
import { serveControl } from "./control.ts";
import { pushBinders } from "./push-binding.ts";
import { terminalTitle } from "./terminal.ts";
import { runtimeTags } from "../mcp/bus.ts";

const VALID_ID = "11111111-2222-3333-4444-555555555555";
const tempDirs: string[] = [];
const makeTemp = () => {
  const d = mkdtempSync(join(tmpdir(), "ab-agy-test-"));
  tempDirs.push(d);
  return d;
};

afterEach(() => {
  for (const d of tempDirs.splice(0)) rmSync(d, { recursive: true, force: true });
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
  test("deliver invokes agy agentapi send-message without --as-user and with LS env", async () => {
    const calls: { binary: string[]; args: string[]; env: NodeJS.ProcessEnv }[] = [];
    const agy = new Agy(["/usr/local/bin/agy"], () => {}, { PATH: "/usr/bin" }, async (binary, args, env) => {
      calls.push({ binary, args, env });
      return { status: 0, stderr: "" };
    });
    agy.bind({ conversationId: VALID_ID, lsAddress: "localhost:45779", csrfToken: "secret-csrf" });
    await agy.deliver("hello peer", "m-1", "Message from #alice@node");
    expect(calls).toHaveLength(1);
    expect(calls[0]!.binary).toEqual(["/usr/local/bin/agy"]);
    expect(calls[0]!.args).toEqual(["agentapi", "send-message", "--title=Message from #alice@node", VALID_ID, "hello peer"]);
    expect(calls[0]!.args).not.toContain("--as-user");
    expect(calls[0]!.env.ANTIGRAVITY_LS_ADDRESS).toBe("localhost:45779");
    expect(calls[0]!.env.ANTIGRAVITY_CSRF_TOKEN).toBe("secret-csrf");
  });

  test("deliver throws AgyError on non-zero exit", async () => {
    const agy = new Agy(["agy"], () => {}, {}, async () => ({ status: 2, stderr: "conversation not found" }));
    agy.bind({ conversationId: VALID_ID, lsAddress: "localhost:45779", csrfToken: "secret" });
    await expect(agy.deliver("hi", "m-2")).rejects.toThrow(AgyError);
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

describe("agy plugin & settings helpers", () => {
  test("ensureAgyPlugin writes plugin files and is idempotent", () => {
    const home = makeTemp();
    const first = ensureAgyPlugin(home, "/usr/bin/bun");
    expect(first.changed).toBe(true);
    const mcp = JSON.parse(readFileSync(join(first.dir, "mcp_config.json"), "utf8"));
    expect(mcp.mcpServers["agent-bus"].command).toBe("/usr/bin/bun");
    expect(mcp.mcpServers["agent-bus"].env).toEqual({ AGENT_BUS_PUSH: "off", AGENT_BUS_RUNTIME: "agy" });
    expect(readFileSync(first.bindScript, "utf8")).toContain("/bind");
    const second = ensureAgyPlugin(home, "/usr/bin/bun");
    expect(second.changed).toBe(false);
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

  test("bindAgy claims conversationId, binds Agy and delivers bus envelopes", async () => {
    const delivered: { text: string; id: string; title?: string }[] = [];
    const saved: [string, string, string][] = [];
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
      bindings: { lock: () => true, save: (id, name, base) => saved.push([id, name, base]) },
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
    expect(saved).toEqual([[VALID_ID, "#agy/test@node", "#agy/test@node"]]);
    expect(delivered).toHaveLength(1);
    expect(delivered[0]!.id).toBe("m-99");
    expect(delivered[0]!.title).toBe("Message from #alice@node");
    expect(delivered[0]!.text).toContain("ping from bus");
  });

  test("terminalTitle and runtimeTags include agy", () => {
    expect(terminalTitle("agy", "work")).toBe("🪐 work");
    expect(runtimeTags("agy")).toEqual(["ai-cli", "agy"]);
  });
});
