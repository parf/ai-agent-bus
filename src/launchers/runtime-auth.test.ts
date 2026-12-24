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
import { runtimeEndpoint, startRuntimeServer } from "./runtime-listener.ts";

type ServerChild = { proc: ChildProcess };
// Startup resolves only after the kernel identifies our listener, or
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

async function stopRuntime(child: ServerChild) {
  if (child.proc.exitCode !== null || child.proc.signalCode !== null) return;
  await new Promise<void>(resolve => { child.proc.once("exit", () => resolve()); child.proc.kill("SIGKILL"); });
}

const forms = [
  { runtime: "codex", banner: "  listening on:", scheme: "ws" },
  { runtime: "opencode", banner: "server listening on", scheme: "http" },
] as const;

test.each(forms)("$runtime accepts only its complete loopback listener announcement", ({ runtime, banner, scheme }) => {
  const ipv4 = `${scheme}://127.0.0.1:12345`;
  const ipv6 = `${scheme}://[::1]:43210`;
  expect(runtimeEndpoint(runtime, `${banner} ${ipv4}\n`)).toEqual({ url: ipv4, port: 12345 });
  expect(runtimeEndpoint(runtime, `${banner} ${ipv6}\r\n`)).toEqual({ url: ipv6, port: 43210 });
  expect(runtimeEndpoint(runtime, `${banner} ${scheme}://127.0.0.1:12`)).toBeUndefined();
  for (const other of forms) {
    if (other.runtime !== runtime) expect(runtimeEndpoint(runtime, `${other.banner} ${ipv4}\n`)).toBeUndefined();
  }
  expect(() => runtimeEndpoint(runtime, `${banner} ${ipv4}\n${banner} ${ipv4}\n`)).toThrow("more than one listener");
  for (const address of [`${scheme}://192.0.2.1:12345`, `${scheme}://0.0.0.0:12345`, `${scheme}://127.0.0.1:0`,
    `${scheme}://[::1]:65536`, `https://127.0.0.1:12345`, `${ipv4}/other`, `${ipv4}?key=value`]) {
    expect(() => runtimeEndpoint(runtime, `${banner} ${address}\n`), address).toThrow("invalid loopback listener");
  }
});

test.each(forms)("$runtime requests port zero with a bound non-listening socket present", async ({ runtime, banner, scheme }) => {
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
      const result = await listenerOutcome(startRuntimeServer(runtime, port => {
        const program = `
const server = Bun.serve({hostname:"127.0.0.1",port:${port},fetch:()=>new Response("owned")});
console.log(${JSON.stringify(`${banner} ${scheme}://127.0.0.1:`)} + server.port);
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

test.each(forms)("$runtime refuses a foreign listener before handing off credentials", async ({ runtime, banner, scheme }) => {
  const headers: (string | null)[] = [];
  const foreign = Bun.serve({ hostname: "127.0.0.1", port: 0, fetch: req => {
    headers.push(req.headers.get("authorization"));
    return new Response("foreign");
  } });
  const child = { proc: spawn(process.execPath, ["-e", "setInterval(()=>{},1000)"], { stdio: "ignore" }) };
  try {
    let failure = "";
    try {
      const result = await listenerOutcome(startRuntimeServer(runtime, () => child, stopRuntime,
        () => `${banner} ${scheme}://127.0.0.1:${foreign.port}\n`));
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

// J194: the guard refuses only a listener that could take a connection meant
// for ours: the same address, or a wildcard that covers it. Another process on
// the same port number at another specific address (as tailscale0 held 35363
// on the development node) is not ours to refuse for.
import { coversAddress, ownedListener } from "./runtime-listener.ts";

/** A child process listening on `host` (port 0 picks one); its pid and port.
 * Its stderr is not the test run's: a child left behind must never hold the
 * gate's output open (J224). */
async function ownListener(host: string, reusePort = false): Promise<{ proc: ChildProcess; port: number }> {
  const proc = spawn(process.execPath, ["-e", `const s = Bun.serve({ hostname: ${JSON.stringify(host)}, port: 0, reusePort: ${reusePort}, fetch: () => new Response("ours") }); console.log(s.port); setInterval(() => {}, 1000);`], { stdio: ["ignore", "pipe", "ignore"] });
  ownListeners.push(proc);
  const port = await new Promise<number>((resolve, reject) => {
    proc.stdout!.once("data", d => resolve(Number(String(d).trim())));
    proc.once("exit", code => reject(new Error(`listener child exited ${code}`)));
  });
  return { proc, port };
}
const ownListeners: ChildProcess[] = [];
const ours = (host: string, port: number) => ({ url: `http://${host.includes(":") ? `[${host}]` : host}:${port}`, port });
const linux = process.platform === "linux";

/** Our listener on `host`, another process's listener from `other` on its
 * port, then `check`. Both stop whatever happens, even when another process
 * already holds the port `other` asks for (J224): a port that was free at our
 * address may be taken at the other one, so then a new child gets a new port,
 * ten at most (J272). */
async function besideOurs(host: string, reusePort: boolean, other: (port: number) => ReturnType<typeof Bun.serve>,
  check: (own: { proc: ChildProcess; port: number }) => void) {
  for (let attempt = 1; ; attempt++) {
    const own = await ownListener(host, reusePort);
    let theirs: ReturnType<typeof Bun.serve> | undefined;
    try {
      try { theirs = other(own.port); }
      catch (error) {
        if ((error as { code?: string }).code !== "EADDRINUSE" || attempt === 10) throw error;
        continue;
      }
      return check(own);
    } finally { theirs?.stop(true); await stopRuntime({ proc: own.proc }); }
  }
}

test.if(linux)("another process on our port at another specific address leaves our listener ours", async () => {
  await besideOurs("127.0.0.1", false, port => Bun.serve({ hostname: "127.0.0.2", port, fetch: () => new Response("other") }),
    own => expect(ownedListener(ours("127.0.0.1", own.port), own.proc.pid!)).toBe(true));
});

test.if(linux)("another process on our port at the IPv4 wildcard is refused", async () => {
  await besideOurs("127.0.0.1", true, port => Bun.serve({ hostname: "0.0.0.0", port, reusePort: true, fetch: () => new Response("other") }),
    own => expect(() => ownedListener(ours("127.0.0.1", own.port), own.proc.pid!)).toThrow("is held by another process"));
});

test.if(linux)("another process on our port at the IPv6 wildcard is refused, even when it is IPv6-only", async () => {
  await besideOurs("127.0.0.1", false, port => Bun.serve({ hostname: "::", port, ipv6Only: true, fetch: () => new Response("other") }),
    own => expect(() => ownedListener(ours("127.0.0.1", own.port), own.proc.pid!)).toThrow("is held by another process"));
});

test.if(linux)("an IPv6 loopback listener of ours is not refused for an IPv4 loopback listener of another process", async () => {
  await besideOurs("::1", false, port => Bun.serve({ hostname: "127.0.0.1", port, fetch: () => new Response("other") }),
    own => expect(ownedListener(ours("::1", own.port), own.proc.pid!)).toBe(true));
});

// J224: on a busy gate the other listener's port may be taken already; our
// child still stops, so it never outlives the test run.
test("our listener stops when the other listener cannot start", async () => {
  const broken = new Error("no listener here"), before = ownListeners.length;
  await expect(besideOurs("127.0.0.1", false, () => { throw broken; }, () => {})).rejects.toBe(broken);
  expect(ownListeners).toHaveLength(before + 1);
  const own = ownListeners.at(-1)!;
  expect(own.exitCode !== null || own.signalCode !== null).toBe(true);
});

test("a port that is taken at the other address leads to another one, ten at most", async () => {
  // Really taken: the error is the one Bun gives.
  const holder = Bun.serve({ hostname: "127.0.0.1", port: 0, fetch: () => new Response("holder") });
  const serve = (port: number) => Bun.serve({ hostname: "127.0.0.1", port, fetch: () => new Response("other") });
  const stopped = (from: number) => ownListeners.slice(from).map(own => own.exitCode !== null || own.signalCode !== null);
  try {
    let before = ownListeners.length;
    const asked: number[] = [], checked: number[] = [];
    await besideOurs("127.0.0.1", false, port => {
      asked.push(port);
      return asked.length === 1 ? serve(holder.port!) : Bun.serve({ hostname: "127.0.0.1", port: 0, fetch: () => new Response("other") });
    }, own => { checked.push(own.port); });
    expect(asked).toHaveLength(2);
    expect(checked).toEqual([asked[1]!]);
    expect(stopped(before)).toEqual([true, true]);
    before = ownListeners.length;
    await expect(besideOurs("127.0.0.1", false, () => serve(holder.port!), () => {})).rejects.toMatchObject({ code: "EADDRINUSE" });
    expect(stopped(before)).toEqual(Array(10).fill(true));
  } finally { holder.stop(true); }
}, 30_000);

test("the address rule: the same address or a wildcard of its family covers ours; another specific address does not", () => {
  const v4 = [127, 0, 0, 1], v6 = [...Array(15).fill(0), 1], any6 = Array(16).fill(0);
  const mapped = (a: number[]) => [...Array(10).fill(0), 0xff, 0xff, ...a];
  expect(coversAddress([127, 0, 0, 1], v4)).toBe(true);
  expect(coversAddress([0, 0, 0, 0], v4)).toBe(true);
  expect(coversAddress([127, 0, 0, 2], v4)).toBe(false);
  expect(coversAddress([100, 121, 175, 32], v4)).toBe(false);
  expect(coversAddress(any6, v4)).toBe(true); // IPv6-only or not is unknown: it may take IPv4
  expect(coversAddress(mapped(v4), v4)).toBe(true);
  expect(coversAddress(mapped([0, 0, 0, 0]), v4)).toBe(true);
  expect(coversAddress(mapped([127, 0, 0, 2]), v4)).toBe(false);
  expect(coversAddress(v6, v4)).toBe(false);
  expect(coversAddress(v6, v6)).toBe(true);
  expect(coversAddress(any6, v6)).toBe(true);
  expect(coversAddress([0, 0, 0, 0], v6)).toBe(false);
  expect(coversAddress(undefined, v4)).toBe(true); // unreadable: refused
});
