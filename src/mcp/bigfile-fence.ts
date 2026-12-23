import { constants, type BigIntStats } from "node:fs";
import { lstat, mkdtemp, open, realpath, rename, rmdir, stat, unlink, type FileHandle } from "node:fs/promises";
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

// A directory by its open handle: the path stays with that directory, whatever
// its name comes to mean. macOS has no /proc, but names an inode the same way.
async function at(dir: FileHandle): Promise<string> {
  if (process.platform !== "darwin") return `/proc/self/fd/${dir.fd}`;
  const { dev, ino }: BigIntStats = await dir.stat({ bigint: true });
  return `/.vol/${dev}/${ino}`;
}

const DIRECTORY = constants.O_RDONLY | constants.O_DIRECTORY | constants.O_NOFOLLOW;
const FILE = constants.O_RDONLY | constants.O_NONBLOCK | constants.O_NOFOLLOW;

/** Opens a directory inside dir, both real paths, one name at a time and through no link. */
async function openDirectory(dir: string, path: string): Promise<FileHandle> {
  let here = await open(dir, DIRECTORY);
  for (const name of relative(dir, path).split(sep).filter(Boolean)) {
    const above = here;
    try { here = await open(join(await at(above), name), DIRECTORY); } finally { await above.close(); }
  }
  return here;
}

// An open that fails after the checks: its own message would name the handle.
function unopened(e: any, missing: string): Error {
  if (["ENOENT", "ENOTDIR", "ELOOP"].includes(e?.code)) return new Error(missing);
  if (e?.code === "ENXIO") return new Error("the path is not a regular file");
  return new Error(`the path cannot be opened: ${e?.code ?? "unknown error"}`);
}

/** A regular file inside the allowed directory, open for reading, or a refusal. The caller closes it. */
export async function fencedInput(env: Env, given: string): Promise<FileHandle> {
  const dir = await root(env);
  const wanted = lexical(dir, given);
  const missing = "the file does not exist inside the allowed directory";
  let real: string;
  try { real = await realpath(wanted); } catch { throw new Error(missing); }
  if (!inside(dir, real)) throw new Error("the path leads outside the allowed directory");
  if (real === dir) throw new Error("the path is not a regular file");
  let file: FileHandle;
  try {
    const parent = await openDirectory(dir, dirname(real));
    try { file = await open(join(await at(parent), basename(real)), FILE); } finally { await parent.close(); }
  } catch (e) { throw unopened(e, missing); }
  if (!(await file.stat()).isFile()) { await file.close(); throw new Error("the path is not a regular file"); }
  return file;
}

/** Where one download goes. */
export type Output = {
  /** Has write fill a new file, and gives that file the target's name once write is done. */
  put(write: (file: FileHandle) => Promise<void>): Promise<void>;
  close(): Promise<void>;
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
  let parent: FileHandle;
  try { parent = await openDirectory(dir, real); } catch (e) { throw unopened(e, missing); }
  try {
    const here = await at(parent), found = await lstat(join(here, name)).catch(() => undefined);
    if (found && !found.isFile()) throw new Error("the target is a link or not a regular file");
    return { put: (write) => put(here, name, write), close: () => parent.close() };
  } catch (e) { await parent.close(); throw e; }
}

async function put(here: string, name: string, write: (file: FileHandle) => Promise<void>): Promise<void> {
  const unwritable = (e: any): never => { throw new Error(`the directory cannot be written: ${e?.code ?? "unknown error"}`); };
  const work = await mkdtemp(join(here, ".agent-bus-big-")).catch(unwritable);
  try {
    const held = await open(work, DIRECTORY).catch(unwritable);
    try {
      const value = join(await at(held), "value"), file = await open(value, "wx", 0o600).catch(unwritable);
      try {
        try { await write(file); } finally { await file.close(); }
        await rename(value, join(here, name)).catch(unwritable);
      } catch (e) { await unlink(value).catch(() => {}); throw e; }
    } finally { await held.close(); }
  } finally { await rmdir(work).catch(() => {}); }
}
