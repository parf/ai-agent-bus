import { expect, test } from "bun:test";
import { randomUUID } from "node:crypto";
import { Codex } from "../mcp/codex.ts";

test("the pusher authenticates before reading its shared Codex server", async () => {
  const token = randomUUID();
  let reads = 0;
  const server = Bun.serve({
    hostname: "127.0.0.1", port: 0,
    fetch(request, server) {
      if (request.headers.get("authorization") !== `Bearer ${token}`) return new Response("unauthorized", { status: 401 });
      return server.upgrade(request) ? undefined : new Response("not a websocket", { status: 400 });
    },
    websocket: {
      message(ws, raw) {
        const m = JSON.parse(String(raw));
        if (m.method === "thread/list") reads++;
        if (m.id !== undefined) ws.send(JSON.stringify({ id: m.id, result: m.method === "thread/list" ? { data: [] } : {} }));
      },
    },
  });
  const client = new Codex(process.cwd(), () => {}, `ws://127.0.0.1:${server.port}`, token);
  try {
    await client.start();
    await client.threads();
    expect(reads).toBe(1);
  } finally { client.stop(); server.stop(true); }
});

import { spawn, type ChildProcess } from "node:child_process";
import { codexEndpoint, startCodexServer, startOwnedServer } from "./runtime-listener.ts";

type ServerChild = { proc: ChildProcess };
// startOwnedServer resolves only after the kernel identifies our listener, or
// rejects after detecting a foreign one. Wait for that signal, not Bun's default
// five-second test budget, which can expire during /proc inspection under load.
async function listenerOutcome<T>(pending: Promise<T>): Promise<T> {
  let timer: ReturnType<typeof setTimeout> | undefined;
  const ready = pending.then(value => ({ state: "ready", value } as const), error => ({ state: "refused", error } as const));
  try {
    const outcome = await Promise.race([ready, new Promise<{ state: "timeout" }>(resolve => {
      timer = setTimeout(() => resolve({ state: "timeout" }), 15_000);
    })]);
    expect(outcome.state, "runtime listener never signalled owned readiness or foreign refusal within 15s").not.toBe("timeout");
    if (outcome.state === "timeout") throw new Error("unreachable readiness timeout");
    if (outcome.state === "refused") throw outcome.error;
    return outcome.value;
  } finally { clearTimeout(timer); }
}

function runtimeChild(port: number, listen: boolean): ServerChild {
  return { proc: spawn(process.execPath, ["-e", listen
    ? `Bun.serve({hostname:"127.0.0.1",port:${port},fetch:()=>new Response("owned")});`
    : "setInterval(()=>{},1000)"], { stdio: "ignore" }) };
}
async function stopRuntime(child: ServerChild) {
  if (child.proc.exitCode !== null || child.proc.signalCode !== null) return;
  await new Promise<void>(resolve => { child.proc.once("exit", () => resolve()); child.proc.kill("SIGKILL"); });
}

test("foreign listeners never receive credentials, including on the retry", async () => {
  const foreign: ReturnType<typeof Bun.serve>[] = [];
  const children: ServerChild[] = [];
  const headers: (string | null)[] = [];
  let error = "";
  try {
    try {
      const result = await listenerOutcome(startOwnedServer(port => {
        foreign.push(Bun.serve({ hostname: "127.0.0.1", port, fetch: request => {
          headers.push(request.headers.get("authorization")); return new Response("foreign");
        } }));
        const child = runtimeChild(port, false); children.push(child); return child;
      }, stopRuntime));
      // Exactly what an adapter would do once startup declares the port safe.
      await fetch(`http://127.0.0.1:${result.port}/config`, { headers: { authorization: "Bearer fixture-secret" } });
    } catch (e) { error = String(e); }
    expect(headers).toEqual([]);
    expect(error).toContain("is held by another process; not sending credentials");
    expect(foreign).toHaveLength(2);
  } finally {
    for (const child of children) await stopRuntime(child);
    for (const server of foreign) server.stop(true);
  }
}, 30_000);

test("a port collision retries once and authenticates only to our runtime", async () => {
  let foreign: ReturnType<typeof Bun.serve> | undefined;
  const children: ServerChild[] = [];
  const headers: (string | null)[] = [];
  try {
    const result = await listenerOutcome(startOwnedServer(port => {
      const collision = children.length === 0;
      if (collision) foreign = Bun.serve({ hostname: "127.0.0.1", port, fetch: request => {
        headers.push(request.headers.get("authorization")); return new Response("foreign");
      } });
      const child = runtimeChild(port, !collision); children.push(child); return child;
    }, stopRuntime));
    const response = await fetch(`http://127.0.0.1:${result.port}/config`, { headers: { authorization: "Bearer fixture-secret" } });
    expect(await response.text()).toBe("owned");
    expect(headers).toEqual([]);
    expect(children).toHaveLength(2);
  } finally {
    for (const child of children) await stopRuntime(child);
    foreign?.stop(true);
  }
}, 30_000);

test("the Codex banner takes a complete loopback WebSocket address only", () => {
  expect(codexEndpoint("  listening on: ws://127.0.0.1:12345\n")).toEqual({ url: "ws://127.0.0.1:12345", port: 12345 });
  expect(codexEndpoint("  listening on: ws://[::1]:43210\r\n")).toEqual({ url: "ws://[::1]:43210", port: 43210 });
  expect(codexEndpoint("  listening on: ws://127.0.0.1:12")).toBeUndefined();
  for (const address of ["ws://192.0.2.1:12345", "ws://0.0.0.0:12345", "ws://127.0.0.1:0", "ws://[::1]:65536",
    "https://127.0.0.1:12345", "ws://127.0.0.1:12345/other", "ws://127.0.0.1:12345?secret=value"]) {
    expect(() => codexEndpoint(`  listening on: ${address}\n`), address).toThrow("invalid loopback listener");
  }
});

test("Codex asks the kernel for a port when a non-listening socket already holds one", async () => {
  let child: ServerChild | undefined;
  let output = "", diagnostic = "";
  // Keep a bound but non-listening descriptor across exec. A predetermined
  // port collides with it. Port zero leaves both choices to the kernel.
  const hold = `import os, socket, sys
holder = socket.socket()
holder.bind(("127.0.0.1", int(sys.argv[1])))
print(f"bound non-listener: {holder.getsockname()[1]}", flush=True)
holder.set_inheritable(True)
os.execv(sys.argv[2], [sys.argv[2], "-e", sys.argv[3]])`;
  try {
    let failure = "";
    let url: string | undefined;
    try {
      const result = await listenerOutcome(startCodexServer(port => {
        const program = `
const server = Bun.serve({hostname:"127.0.0.1",port:${port},fetch:()=>new Response("owned")});
console.log("  listening on: ws://127.0.0.1:" + server.port);
`;
        const proc = spawn("python3", ["-B", "-c", hold, String(port), process.execPath, program], { stdio: ["ignore", "pipe", "pipe"] });
        proc.stdout.on("data", bytes => { output += bytes.toString(); });
        proc.stderr.on("data", bytes => { diagnostic += bytes.toString(); });
        return child = { proc };
      }, stopRuntime, () => output));
      url = result.url;
    } catch (error) { failure = String(error); }
    expect(failure, diagnostic).toBe("");
    const occupied = /bound non-listener: (\d+)/.exec(output)?.[1];
    expect(Number(occupied)).toBeGreaterThan(0);
    expect(new URL(url!).port).not.toBe(occupied);
    const response = await fetch(url!.replace("ws:", "http:"), { signal: AbortSignal.timeout(2000) });
    expect(await response.text()).toBe("owned");
  } finally { if (child) await stopRuntime(child); }
}, 30_000);

test("a Codex banner for a foreign listener never reaches the credential hand-off", async () => {
  const headers: (string | null)[] = [];
  const foreign = Bun.serve({ hostname: "127.0.0.1", port: 0, fetch: req => {
    headers.push(req.headers.get("authorization"));
    return new Response("foreign");
  } });
  const child = runtimeChild(0, false);
  try {
    let failure = "";
    try {
      const result = await listenerOutcome(startCodexServer(() => child, stopRuntime,
        () => `  listening on: ws://127.0.0.1:${foreign.port}\n`));
      await fetch(result.url.replace("ws:", "http:"), {
        headers: { authorization: "Bearer fixture-secret" }, signal: AbortSignal.timeout(2000),
      });
    } catch (error) { failure = String(error); }
    expect(headers).toEqual([]);
    expect(failure).toContain("is held by another process; not sending credentials");
  } finally {
    await stopRuntime(child);
    foreign.stop(true);
  }
}, 30_000);
