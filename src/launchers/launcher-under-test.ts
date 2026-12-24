// Which launcher the tests that start one run: launcher.ts, or with
// AB_LAUNCHER_PROGRAM=<program> that program in its `launcher` role
// (`<program> launcher claude …`). The smokes take LAUNCHER_BUILD instead,
// the directory of the ab-* commands.
// Ask AI stays on bun: two tests in ask-ai.test.ts expect a checkout's plugin and fail with a packaged launcher.
import { isAbsolute, join } from "node:path";
import { guarded } from "./bus-guard.ts";

const program = process.env.AB_LAUNCHER_PROGRAM;
// Tests start it in a directory of their own, where a relative path names something else.
if (program !== undefined && !isAbsolute(program)) throw new Error("AB_LAUNCHER_PROGRAM must be an absolute path");

/** The command that starts one runtime's launcher with these arguments, the guard first: its environment comes from
 *  onBus or noBus (bus-guard.ts), or it finds no bus at all. */
export function launcherCommand(runtime: string, ...args: string[]): string[] {
  return program ? guarded(program, "launcher", runtime, ...args)
    : [process.execPath, "--preload", join(import.meta.dir, "bus-guard.ts"), join(import.meta.dir, "launcher.ts"), runtime, ...args];
}
