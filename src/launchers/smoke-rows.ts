import { existsSync, readFileSync } from "node:fs";

/**
 * The complete JSON rows of an event file another process is still appending
 * to: a read can land mid-append, so the unterminated tail is left for the
 * next read (J189).
 */
export const rowsOf = (text: string): any[] => text.split("\n").slice(0, -1).filter(Boolean).map(s => JSON.parse(s));

/** rowsOf for a file that may not exist yet. */
export const rowsIn = (file: string): any[] => existsSync(file) ? rowsOf(readFileSync(file, "utf8")) : [];
