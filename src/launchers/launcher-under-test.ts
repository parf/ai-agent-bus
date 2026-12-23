// Which launcher the tests that start one run: launcher.ts, or with
// AB_LAUNCHER_PROGRAM=<program> that program in its `launcher` role
// (`<program> launcher claude …`). The smokes take LAUNCHER_BUILD instead,
// the directory of the ab-* commands.
// Ask AI stays on bun: two tests in ask-ai.test.ts expect a checkout's plugin and fail with a packaged launcher.
import { isAbsolute, join } from "node:path";

const program = process.env.AB_LAUNCHER_PROGRAM;
// Tests start it in a directory of their own, where a relative path names something else.
if (program !== undefined && !isAbsolute(program)) throw new Error("AB_LAUNCHER_PROGRAM must be an absolute path");

/** The command that starts one runtime's launcher with these arguments. */
export function launcherCommand(runtime: string, ...args: string[]): string[] {
  return program ? [program, "launcher", runtime, ...args] : [process.execPath, join(import.meta.dir, "launcher.ts"), runtime, ...args];
}
