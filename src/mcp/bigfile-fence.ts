import { dlopen, read } from "bun:ffi";
import { randomUUID } from "node:crypto";
import { closeSync, constants, fchmodSync, fstatSync, mkdirSync, openSync, renameSync, rmdirSync, unlinkSync } from "node:fs";
import { lstat, realpath, stat } from "node:fs/promises";
import { basename, dirname, isAbsolute, join, relative, sep } from "node:path";

// The one directory the face's bigfile tools may read from and write to. The
// model picks the path; this decides whether the path is allowed. There is no
// default: a face with no directory configured refuses, because a path chosen
// by a model (or by an injected message) must never reach the user's whole
// filesystem (docs/04-messaging.md#bigfiles).
export const BIGFILE_DIR = "AGENT_BUS_BIGFILE_DIR";
export const NOT_CONFIGURED = `bigfile is not configured: set the allowed directory (${BIGFILE_DIR})`;

type Env = Record<string, string | undefined>;

async function root(env: Env): Promise<string> {
  const dir = env[BIGFILE_DIR]?.trim();
  if (!dir) throw new Error(NOT_CONFIGURED);
  if (!isAbsolute(dir)) throw new Error(`${BIGFILE_DIR} must be an absolute path`);
  let real: string;
  try { real = await realpath(dir); } catch { throw new Error(`${BIGFILE_DIR} does not name an existing directory`); }
  if (!(await stat(real)).isDirectory()) throw new Error(`${BIGFILE_DIR} does not name an existing directory`);
  return real;
}

const inside = (dir: string, path: string) => path === dir || path.startsWith(dir.endsWith(sep) ? dir : dir + sep);

// A relative path means relative to the allowed directory, never to a cwd.
function lexical(dir: string, given: string): string {
  if (typeof given !== "string" || !given.trim() || given.includes("\0")) throw new Error("the path is required");
  if (given.split(/[\\/]+/).includes("..")) throw new Error("the path may not contain ..");
  return isAbsolute(given) ? given : join(dir, given);
}

// What may be done to a name inside an open directory. The directory is given by
// its descriptor, so it stays the same one whatever its path comes to mean.
type Inside = {
  open(dir: number, name: string, flags: number, mode?: number): number;
  mkdir(dir: number, name: string): void;
  rename(from: number, name: string, to: number, as: string): void;
  unlink(dir: number, name: string): void;
  rmdir(dir: number, name: string): void;
};

function linux(): Inside {
  const at = (dir: number, name: string) => `/proc/self/fd/${dir}/${name}`;
  return {
    open: (dir, name, flags, mode) => openSync(at(dir, name), flags, mode),
    mkdir: (dir, name) => mkdirSync(at(dir, name), 0o700),
    rename: (from, name, to, as) => renameSync(at(from, name), at(to, as)),
    unlink: (dir, name) => unlinkSync(at(dir, name)),
    rmdir: (dir, name) => rmdirSync(at(dir, name)),
  };
}

// macOS has no such paths (/.vol is looked up by name again), so its own calls are used.
function darwin(): Inside {
  const lib = dlopen("/usr/lib/libSystem.B.dylib", {
    // openat is variadic: its mode is the fourth argument on x64 and the first on the stack, here the ninth, on arm64.
    openat: { args: ["i32", "ptr", "i32", "i32", "i32", "i32", "i32", "i32", "i32"], returns: "i32" },
    mkdirat: { args: ["i32", "ptr", "i32"], returns: "i32" },
    renameat: { args: ["i32", "ptr", "i32", "ptr"], returns: "i32" },
    unlinkat: { args: ["i32", "ptr", "i32"], returns: "i32" },
    __error: { args: [], returns: "ptr" },
  }).symbols;
  const CODES: Record<number, string> = { 1: "EPERM", 2: "ENOENT", 6: "ENXIO", 13: "EACCES", 17: "EEXIST", 20: "ENOTDIR", 21: "EISDIR", 24: "EMFILE", 28: "ENOSPC", 30: "EROFS", 62: "ELOOP" };
  const AT_REMOVEDIR = 0x80, CLOEXEC = 0x1000000;
  const text = (name: string) => Buffer.from(name + "\0");
  const done = (result: number): number => {
    if (result >= 0) return result;
    const at = lib.__error(), errno = at ? read.i32(at, 0) : 0;
    throw Object.assign(new Error("a file call failed"), { code: CODES[errno] ?? `errno ${errno}` });
  };
  return {
    open: (dir, name, flags, mode = 0) => done(lib.openat(dir, text(name), flags | CLOEXEC, mode, 0, 0, 0, 0, mode)),
    mkdir: (dir, name) => { done(lib.mkdirat(dir, text(name), 0o700)); },
    rename: (from, name, to, as) => { done(lib.renameat(from, text(name), to, text(as))); },
    unlink: (dir, name) => { done(lib.unlinkat(dir, text(name), 0)); },
    rmdir: (dir, name) => { done(lib.unlinkat(dir, text(name), AT_REMOVEDIR)); },
  };
}

let loaded: Inside | undefined;
const calls = (): Inside => loaded ??= process.platform === "darwin" ? darwin() : linux();

/** Closes a descriptor. It never throws, so what was opened from it is not lost; what matters was synced before. */
export function shut(fd: number): void { try { closeSync(fd); } catch { /* closed all the same */ } }

const DIRECTORY = constants.O_RDONLY | constants.O_DIRECTORY | constants.O_NOFOLLOW;
const FILE = constants.O_RDONLY | constants.O_NONBLOCK | constants.O_NOFOLLOW;
const NEW = constants.O_WRONLY | constants.O_CREAT | constants.O_EXCL | constants.O_NOFOLLOW;

/** Opens a directory inside dir, both real paths, one name at a time and through no link. */
function openDirectory(dir: string, path: string): number {
  let here = openSync(dir, DIRECTORY);
  for (const name of relative(dir, path).split(sep).filter(Boolean)) {
    const above = here;
    try { here = calls().open(above, name, DIRECTORY); } finally { shut(above); }
  }
  return here;
}

// An open that fails after the checks: its own message would name the handle.
function unopened(e: any, missing: string): Error {
  if (["ENOENT", "ENOTDIR", "ELOOP"].includes(e?.code)) return new Error(missing);
  if (e?.code === "ENXIO") return new Error("the path is not a regular file");
  return new Error(`the path cannot be opened: ${e?.code ?? "unknown error"}`);
}

/** A regular file inside the allowed directory, open for reading, or a refusal. The caller closes the descriptor. */
export async function fencedInput(env: Env, given: string): Promise<number> {
  const dir = await root(env);
  const wanted = lexical(dir, given);
  const missing = "the file does not exist inside the allowed directory";
  let real: string;
  try { real = await realpath(wanted); } catch { throw new Error(missing); }
  if (!inside(dir, real)) throw new Error("the path leads outside the allowed directory");
  if (real === dir) throw new Error("the path is not a regular file");
  let file: number;
  try {
    const parent = openDirectory(dir, dirname(real));
    try { file = calls().open(parent, basename(real), FILE); } finally { shut(parent); }
  } catch (e) { throw unopened(e, missing); }
  let regular = false;
  try { regular = fstatSync(file).isFile(); } finally { if (!regular) shut(file); }
  if (!regular) throw new Error("the path is not a regular file");
  return file;
}

/** Where one download goes. */
export type Output = {
  /** Has write fill a new file, and gives that file the target's name once write is done. */
  put(write: (file: number) => Promise<void>): Promise<void>;
  close(): void;
};

/**
 * Where a download may be written: a name inside the allowed directory whose
 * parent is already there. An existing target must be a plain file, never a
 * link or a device, so the write cannot be steered somewhere else.
 */
export async function fencedOutput(env: Env, given: string): Promise<Output> {
  const dir = await root(env);
  const wanted = lexical(dir, given);
  const name = basename(wanted), missing = "the directory does not exist inside the allowed directory";
  let real: string;
  try { real = await realpath(dirname(wanted)); } catch { throw new Error(missing); }
  if (!inside(dir, real)) throw new Error("the path leads outside the allowed directory");
  if (!name || name === "." || name === "..") throw new Error("the path must name a file");
  const found = await lstat(join(real, name)).catch((e: any) => {
    if (e?.code === "ENOENT") return undefined;
    throw new Error(`the target cannot be checked: ${e?.code ?? "unknown error"}`);
  });
  if (found && !found.isFile()) throw new Error("the target is a link or not a regular file");
  let parent: number;
  try { parent = openDirectory(dir, real); } catch (e) { throw unopened(e, missing); }
  return { put: (write) => put(parent, name, write), close: () => shut(parent) };
}

// The new file is made in a directory of its own, which nobody else may enter,
// and takes the target's name inside the open parent, replacing what is there.
async function put(parent: number, name: string, write: (file: number) => Promise<void>): Promise<void> {
  const fs = calls(), work = `.agent-bus-big-${randomUUID()}`;
  const writable = <T>(f: () => T): T => {
    try { return f(); } catch (e: any) { throw new Error(`the directory cannot be written: ${e?.code ?? "unknown error"}`); }
  };
  writable(() => fs.mkdir(parent, work));
  try {
    const held = writable(() => fs.open(parent, work, DIRECTORY));
    try {
      // Made and opened are two steps: what was opened must be ours and private.
      const its = fstatSync(held);
      if (its.uid !== process.geteuid!() || (its.mode & 0o777) !== 0o700) throw new Error("the directory cannot be written: its private directory was replaced");
      const file = writable(() => fs.open(held, "value", NEW, 0o600));
      try {
        try { fchmodSync(file, 0o600); await write(file); } finally { shut(file); }
        writable(() => fs.rename(held, "value", parent, name));
      } catch (e) { try { fs.unlink(held, "value"); } catch { /* never made, or moved away */ } throw e; }
    } finally { shut(held); }
  } finally { try { fs.rmdir(parent, work); } catch { /* no longer there */ } }
}
