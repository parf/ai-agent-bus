import { writeState } from "./state.ts";
import { readSessionMark, sessionMarkFile } from "../mcp/session-marks.ts";
import { createHash, randomUUID } from "node:crypto";
import { chmodSync, createReadStream, existsSync, mkdirSync, readFileSync, readdirSync, statSync, rmSync, mkdtempSync, renameSync, writeFileSync, unlinkSync, rmdirSync } from "node:fs";
import { createInterface } from "node:readline";
import { join } from "node:path";

export type Session = { id: string; name?: string | null; file?: string };
type Binding = { name: string; base: string };
export const hash = (s: string) => createHash("sha256").update(s).digest("hex");
export function numberedName(base: string, number: number): string {
  if (number === 1) return base;
  const at = base.includes("@") ? base.lastIndexOf("@") : base.length, suffix = `.${number}`;
  return `${base.slice(0, at).slice(0, 64 - (base.length - at) - suffix.length)}${suffix}${base.slice(at)}`;
}
export function sameBase(saved: Binding, base: string): boolean {
  return saved.base === base;
}
const titles = new Map<string, { offset: number; mtime: number; ino: number; title?: string }>();

export async function claudeTitle(file: string): Promise<string | undefined> {
  try {
    const stat = statSync(file);
    let cached = titles.get(file);
    if (cached?.mtime === stat.mtimeMs) return cached.title;
    if (!cached || cached.ino !== stat.ino || stat.size <= cached.offset) cached = { offset: 0, mtime: 0, ino: stat.ino };
    if (stat.size > cached.offset) for await (const line of createInterface({ input: createReadStream(file, { start: cached.offset, end: stat.size - 1 }), crlfDelay: Infinity })) {
      const bytes = Buffer.byteLength(line) + 1;
      if (cached.offset + bytes > stat.size) break; // retry an unfinished final line next time
      cached.offset += bytes;
      // Only metadata is retained; no transcript content enters the bus.
      if (!line.includes('"custom-title"')) continue;
      try {
        const row = JSON.parse(line);
        if (row.type === "custom-title" && typeof row.customTitle === "string") cached.title = row.customTitle;
      } catch { /* a runtime may still be appending the last line */ }
    }
    cached.mtime = stat.mtimeMs;
    titles.set(file, cached);
    return cached.title;
  } catch (e: any) { if (e.code !== "ENOENT") throw e; }
}

export async function claudeSessions(home: string, cwd: string): Promise<Session[]> {
  const dir = join(home, "projects", cwd.replace(/[^a-zA-Z0-9]/g, "-"));
  let files: string[];
  try { files = readdirSync(dir).filter(f => /^[0-9a-f-]{36}\.jsonl$/.test(f)); }
  catch (e: any) { if (e.code === "ENOENT") return []; throw e; }
  files.sort((a, b) => statSync(join(dir, b)).mtimeMs - statSync(join(dir, a)).mtimeMs);
  return Promise.all(files.map(async f => ({ id: f.slice(0, -6), name: await claudeTitle(join(dir, f)), file: join(dir, f) })));
}

// How a named Claude session starts: its own transcript by ID, or a fresh one
// under that ID. Never --continue: that reopens the newest transcript in the
// directory, which may be another name's (J34).
export function claudeStart(session: Session): string[] {
  return session.file && existsSync(session.file) ? ["--resume", session.id] : ["--session-id", session.id];
}

// The arguments of a start that asked for a session by ID or title, with the ID of the one the launcher chose in
// every place: a title may have two sessions, and Claude would look for itself (J268). -r=<title> becomes two
// arguments, since after a one-letter option the "=" belongs to the value.
export function resumeByID(args: string[], id: string): string[] {
  const flags = ["-r", "--resume"];
  return args.flatMap((a, i) => {
    if (flags.includes(a)) return [a, id];
    if (flags.includes(args[i - 1]!) && !a.startsWith("-")) return [];
    if (a.startsWith("-r=")) return ["-r", id];
    return [a.startsWith("--resume=") ? `--resume=${id}` : a];
  });
}

export class Bindings {
  // Each held lock's folder, and this launcher's own owner file in it: nothing else in a lock is ever removed on release.
  #locks = new Map<string, string>();
  constructor(readonly dir: string, readonly runtime: string) {
    mkdirSync(dir, { recursive: true, mode: 0o700 });
    chmodSync(dir, 0o700);
  }
  lock(key: string): boolean {
    const path = this.#path(key), own = "pid." + randomUUID();
    if (this.#locks.has(path)) return true;
    // Publish a complete, nonempty directory. No claimant can mistake
    // another process's PID initialization for an abandoned reservation.
    const temporary = mkdtempSync(path + ".");
    try {
      writeFileSync(join(temporary, own), String(process.pid), { mode: 0o600, flag: "wx" });
      for (let attempt = 0; attempt < 2; attempt++) {
        try {
          renameSync(temporary, path);
          this.#locks.set(path, own);
          return true;
        } catch (e: any) {
          if (e.code !== "EEXIST" && e.code !== "ENOTEMPTY") throw e;
          if (attempt || !this.#retire(path)) return false;
        }
      }
      return false;
    } finally { rmSync(temporary, { recursive: true, force: true }); }
  }

  select(sessions: Session[], requested?: string): Session {
    const found = requested ? sessions.filter(s => s.id === requested || s.name === requested) : sessions;
    if (requested && found.length !== 1) throw new Error("session selector must match exactly one session in this directory");
    for (const s of found) if (this.lock(`${this.runtime}:${s.id}`)) return s;
    if (requested) throw new Error("session is already launched (or has a stale launcher lock)");
    const session = { id: randomUUID() };
    if (!this.lock(`${this.runtime}:${session.id}`)) throw new Error("cannot lock new session");
    return session;
  }
  // Sessions to resume, newest first. An explicit bus name resumes the newest
  // session bound to it, else the newest session if nothing is bound to it,
  // else none, so a fresh session starts instead of refusing another's.
  // fresh: none, so select() makes a new session; the old transcripts stay, and
  // the new session, once it has a transcript, is the newest one bound to the name.
  candidates(sessions: Session[], explicit?: string, fresh = false): Session[] {
    if (fresh) return [];
    if (!explicit) return sessions.slice(0, 1);
    const bound = sessions.map(s => this.saved(s));
    const mine = sessions.findIndex((_, i) => bound[i] && (bound[i]!.name === explicit || sameBase(bound[i]!, explicit)));
    if (mine >= 0) return [sessions[mine]!];
    return sessions.length && !bound[0] ? [sessions[0]!] : [];
  }
  saved(s: Session, explicit?: string): Binding | undefined {
    const saved = readSessionMark(this.dir, this.runtime, s.id);
    if (!saved) return undefined;
    if (explicit && saved.name !== explicit && !sameBase(saved, explicit)) throw new Error("resumed session has a different bus name; use its existing identity");
    return saved;
  }
  file(id: string): string { return sessionMarkFile(this.dir, this.runtime, id); }
  save(id: string, name: string, base: string): void { writeState(this.file(id), JSON.stringify({ name, base })); }
  /** Forgets which name a session is bound to: its next start gets one of its own. */
  forget(id: string): void { rmSync(this.file(id), { force: true }); }
  #path(key: string): string { return join(this.dir, `${hash(key)}.lock`); }
  // Every owner file of a lock with the pid in it, or undefined when the lock is gone, changing or not ours to read.
  #owners(path: string): { file: string; pid: number }[] | undefined {
    try {
      const owners = readdirSync(path).map(file => ({ file, pid: /^pid\.[a-f0-9-]+$/.test(file) ? Number(readFileSync(join(path, file), "utf8").trim()) : 0 }));
      return owners.length && owners.every(o => Number.isInteger(o.pid) && o.pid > 0) ? owners : undefined;
    } catch (e: any) {
      if (e.code === "ENOENT") return undefined;
      throw e;
    }
  }
  /** The pid that holds a lock now, or undefined when nobody does or it is just being passed on. */
  holder(key: string): number | undefined {
    const owners = this.#owners(this.#path(key));
    return owners?.length === 1 ? owners[0]!.pid : undefined;
  }
  // Retire only the observed dead owners' files. A competing reclamation
  // publishes a different filename, so neither unlink nor rmdir can erase it.
  // There are two only when both sides of a take-over died in its middle.
  #retire(path: string): boolean {
    const owners = this.#owners(path);
    if (!owners || owners.some(o => running(o.pid))) return false;
    try {
      for (const o of owners) unlinkSync(join(path, o.file));
      rmdirSync(path);
      return true;
    } catch (e: any) {
      if (["ENOENT", "ENOTEMPTY", "EEXIST"].includes(e.code)) return false;
      throw e;
    }
  }
  /** Passes a held lock to the running launcher that holds the lock `offer`, and answers its pid; undefined when
   *  nobody waits there any more, and then nothing has changed (docs/06-launchers.md#one-live-session-per-name).
   *  The other launcher's own owner file moves over in one rename, before ours goes: the lock is never empty, and
   *  its new owner file has a name nobody has read, so a claimant that saw the old one cannot remove it. */
  pass(key: string, offer: string): number | undefined {
    const path = this.#path(key), own = this.#locks.get(path), waiting = this.#owners(this.#path(offer));
    if (!own || waiting?.length !== 1 || !running(waiting[0]!.pid)) return undefined;
    const { file, pid } = waiting[0]!;
    try { renameSync(join(this.#path(offer), file), join(path, file)); }
    catch (e: any) { if (e.code === "ENOENT") return undefined; throw e; } // withdrawn meanwhile
    this.#locks.delete(path);
    rmSync(join(path, own), { force: true });
    return pid;
  }
  /** Ends an offer, and says whether the lock was passed to it. Whoever moves the offer's owner file first decides:
   *  removed here, it can never be passed any more; gone already, it is in the lock, which is ours then. */
  settle(key: string, offer: string): boolean {
    const path = this.#path(key), waiting = this.#path(offer), own = this.#locks.get(waiting);
    if (!own) return false;
    let passed = false;
    try { unlinkSync(join(waiting, own)); }
    catch (e: any) { if (e.code !== "ENOENT") throw e; passed = existsSync(join(path, own)); }
    this.#locks.delete(waiting);
    removeEmpty(waiting);
    if (!passed) return false;
    this.#locks.set(path, own);
    // The old launcher removes its own; one that died in between left it to us.
    for (const file of readdirSync(path)) if (file !== own) rmSync(join(path, file), { force: true });
    return true;
  }
  holds(key: string): boolean { return this.#locks.has(this.#path(key)); }
  unlock(key: string): void { this.#release(this.#path(key)); }
  close(): void { for (const path of [...this.#locks.keys()]) this.#release(path); }
  // Never another launcher's lock, nor another Bindings instance's: only our own owner file goes, and then an empty folder.
  #release(path: string): void {
    const own = this.#locks.get(path);
    if (!own) return;
    this.#locks.delete(path);
    rmSync(join(path, own), { force: true });
    removeEmpty(path);
  }
}

const running = (pid: number): boolean => { try { process.kill(pid, 0); return true; } catch (e: any) { return e.code !== "ESRCH"; } };
const removeEmpty = (path: string): void => {
  try { rmdirSync(path); } catch (e: any) { if (!["ENOENT", "ENOTEMPTY", "EEXIST"].includes(e.code)) throw e; }
};
