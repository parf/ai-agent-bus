import { existsSync, readFileSync, readdirSync, readlinkSync } from "node:fs";
import { spawnSync } from "node:child_process";

export class ForeignListener extends Error {
  constructor(port: number) { super(`port ${port} is held by another process; not sending credentials`); }
}

/** The bytes of a /proc/net/tcp{,6} local address: each 32-bit word is in host
 *  (little-endian) order. undefined when it does not read. */
function procAddress(hex: string): number[] | undefined {
  if (!/^[0-9A-Fa-f]{8}$|^[0-9A-Fa-f]{32}$/.test(hex)) return undefined;
  const bytes: number[] = [];
  for (let w = 0; w < hex.length; w += 8) for (let b = 3; b >= 0; b--) bytes.push(parseInt(hex.slice(w + b * 2, w + b * 2 + 2), 16));
  return bytes;
}

/** Whether a listener at `at` (4 or 16 bytes) can take a connection meant for
 *  `ours`: the same address, or a wildcard of its family. An IPv6 wildcard is
 *  taken to cover IPv4 too, since whether it is IPv6-only is not known here,
 *  and so is a v4-mapped one; a different specific address is not. J194. */
export function coversAddress(at: number[] | undefined, ours: number[]): boolean {
  if (!at) return true; // unreadable: refuse rather than guess
  const zero = (b: number[]) => b.every(x => x === 0);
  const same = (a: number[], b: number[]) => a.length === b.length && a.every((x, i) => x === b[i]);
  if (at.length === ours.length) return same(at, ours) || zero(at);
  if (at.length === 16 && ours.length === 4) {
    if (zero(at)) return true;
    const mapped = at.slice(0, 10).every(x => x === 0) && at[10] === 0xff && at[11] === 0xff;
    return mapped && (same(at.slice(12), ours) || zero(at.slice(12)));
  }
  return false; // an IPv4 listener never takes an IPv6 connection
}

/** The loopback address of a runtime endpoint URL, as bytes. */
function endpointAddress(url: string): number[] {
  const host = new URL(url).hostname;
  if (host === "127.0.0.1") return [127, 0, 0, 1];
  if (host === "[::1]") return [...Array(15).fill(0), 1];
  throw new ForeignListener(Number(new URL(url).port));
}

// Inspect the kernel's listener, not a response from an untrusted HTTP peer.
// No listener yet is normal during startup; an unidentifiable owner is not.
// Only a listener that could take a connection to our address counts: another
// on the same port number at another specific address cannot (J194). Without
// /proc, lsof is asked for every listener on the port, which refuses more.
export function ownedListener(endpoint: { url: string; port: number }, child: number): boolean {
  const { port } = endpoint;
  const ours = endpointAddress(endpoint.url);
  const owners = new Set<number>();
  const parents = new Map<number, number>();
  if (existsSync("/proc/net/tcp")) {
    const inodes = new Set<string>();
    for (const file of ["/proc/net/tcp", "/proc/net/tcp6"]) {
      if (!existsSync(file)) continue;
      for (const line of readFileSync(file, "utf8").trim().split("\n").slice(1)) {
        const fields = line.trim().split(/\s+/);
        const [hex, portHex] = fields[1]!.split(":");
        if (fields[3] === "0A" && parseInt(portHex!, 16) === port && coversAddress(procAddress(hex!), ours)) inodes.add(fields[9]!);
      }
    }
    if (!inodes.size) return false;
    const found = new Set<string>();
    for (const pid of readdirSync("/proc").filter(p => /^\d+$/.test(p))) {
      try {
        const stat = readFileSync(`/proc/${pid}/stat`, "utf8").split(") ").at(-1)!.split(" ");
        parents.set(Number(pid), Number(stat[1]));
        for (const fd of readdirSync(`/proc/${pid}/fd`)) {
          try {
            const inode = /^socket:\[(\d+)\]$/.exec(readlinkSync(`/proc/${pid}/fd/${fd}`))?.[1];
            if (inode && inodes.has(inode)) { found.add(inode); owners.add(Number(pid)); }
          } catch { /* descriptor closed during inspection */ }
        }
      } catch { /* another account, or a process that has exited */ }
    }
    if (found.size !== inodes.size) throw new ForeignListener(port);
  } else {
    const listing = spawnSync("lsof", ["-nP", `-iTCP:${port}`, "-sTCP:LISTEN", "-t"], { encoding: "utf8", timeout: 1000 });
    if (listing.status === 1 && !listing.stdout.trim() && !listing.stderr.trim()) return false;
    if (listing.status !== 0) throw new ForeignListener(port);
    for (const pid of listing.stdout.trim().split(/\s+/)) owners.add(Number(pid));
    const ps = spawnSync("ps", ["-axo", "pid=,ppid="], { encoding: "utf8", timeout: 1000 });
    if (ps.status !== 0) throw new ForeignListener(port);
    for (const row of ps.stdout.trim().split("\n")) {
      const [pid, parent] = row.trim().split(/\s+/).map(Number);
      parents.set(pid!, parent!);
    }
  }
  for (let owner of owners) {
    const seen = new Set<number>();
    while (owner !== child && owner > 1 && !seen.has(owner)) { seen.add(owner); owner = parents.get(owner) ?? 0; }
    if (owner !== child) throw new ForeignListener(port);
  }
  if (!owners.size) throw new ForeignListener(port);
  return true;
}

const startup = {
  codex: { prefix: "listening on:", scheme: "ws", name: "App Server" },
  opencode: { prefix: "server listening on", scheme: "http", name: "OpenCode server" },
} as const;
export type ServerRuntime = keyof typeof startup;

// Read the runtime's own announcement after it binds. Ignore incomplete
// lines, since the launcher can read the log midway through a write.
export function runtimeEndpoint(runtime: ServerRuntime, output: string): { url: string; port: number } | undefined {
  const { prefix, scheme, name } = startup[runtime];
  let endpoint: { url: string; port: number } | undefined;
  for (const raw of output.split("\n").slice(0, -1)) {
    const line = raw.replace(/^[ \t]*/, "");
    if (!line.startsWith(prefix)) continue;
    const match = /^ ((http|ws):\/\/(?:127\.0\.0\.1|\[::1\]):([1-9]\d{0,4}))[ \t]*\r?$/.exec(line.slice(prefix.length));
    if (!match || match[2] !== scheme || Number(match[3]) > 65535) throw new Error(`${name} reported an invalid loopback listener`);
    if (endpoint) throw new Error(`${name} reported more than one listener`);
    endpoint = { url: match[1]!, port: Number(match[3]) };
  }
  return endpoint;
}

// Credentials stay with the launcher until the kernel identifies its own child
// as the reported listener's owner. The runtime chooses the port itself.
export async function startRuntimeServer<T extends { proc: { pid?: number; exitCode: number | null; signalCode?: string | null } }>(
  runtime: ServerRuntime, start: (port: number) => T, stop: (child: T) => Promise<void>, readOutput: () => string,
): Promise<{ child: T; url: string; port: number }> {
  const { name } = startup[runtime];
  const deadline = performance.now() + 10_000;
  const child = start(0);
  try {
    while (performance.now() < deadline) {
      const endpoint = runtimeEndpoint(runtime, readOutput());
      if (endpoint && child.proc.pid && ownedListener(endpoint, child.proc.pid)) return { child, ...endpoint };
      if (child.proc.exitCode !== null || child.proc.signalCode) throw new Error(`${name} exited during startup`);
      await Bun.sleep(50);
    }
    throw new Error(`${name} did not report an owned loopback listener before startup timed out`);
  } catch (error) {
    await stop(child);
    throw error;
  }
}
