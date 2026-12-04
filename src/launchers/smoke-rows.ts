import { existsSync, readFileSync, readdirSync } from "node:fs";
import { join } from "node:path";

/**
 * The complete JSON rows of an event file another process is still appending
 * to: a read can land mid-append, so the unterminated tail is left for the
 * next read (J189).
 */
export const rowsOf = (text: string): any[] => text.split("\n").slice(0, -1).filter(Boolean).map(s => JSON.parse(s));

/** rowsOf for a file that may not exist yet. */
export const rowsIn = (file: string): any[] => existsSync(file) ? rowsOf(readFileSync(file, "utf8")) : [];

/** The bus name the runtime registered under, from its identity row; undefined when none came (J193). */
export const registeredName = (rows: any[]): string | undefined => {
  const name = rows.find(r => r.kind === "identity")?.data?.name;
  return typeof name === "string" && name ? name : undefined;
};

/**
 * What a failed runtime start left behind, for the log: its exit code, its
 * terminal output and the tail of every startup log under `runs`. A runtime
 * that stops early (a usage limit, a refused listener) says why in one of
 * these; the run directory is removed afterwards, so this is the only copy (J193).
 */
export function failureReport(runtime: string, code: number | null, output: string, runs: string, tail = 40): string {
  const out = [`${runtime} exited with code ${code}; its terminal output:`, output.trimEnd() || "(none)"];
  const logs = existsSync(runs) ? readdirSync(runs).filter(f => f.endsWith(".log")).sort() : [];
  for (const f of logs) {
    const lines = readFileSync(join(runs, f), "utf8").trimEnd().split("\n");
    out.push(`${runtime} startup log ${f} (last ${Math.min(tail, lines.length)} lines):`, ...lines.slice(-tail));
  }
  if (!logs.length) out.push(`${runtime} left no startup log in ${runs}`);
  return out.join("\n");
}
