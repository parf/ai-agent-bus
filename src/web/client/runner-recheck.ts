/** RW17: after an action leaves an agent starting or stopping, the Manage page
 *  rechecks its state until it settles: at 2, 4, 8, 8 and 8 s, within one
 *  30 s deadline that bounds both the waits and the reads. */
export const RECHECK_DELAYS = [2000, 4000, 8000, 8000, 8000];
export const RECHECK_BUDGET_MS = 30_000;

/**
 * Follows one agent's state. Each round reads it afresh (`read`, the visitor's
 * own status read, given the time left to the deadline) and hands the fragment
 * to `show`, which says whether it has settled. Once `signal` aborts — the tab
 * hidden, the page left, another form sent — nothing more is read or shown, so
 * an answer arriving late never replaces what a later action shows.
 */
export async function recheckAgentState(read: (signal: AbortSignal, leftMs: number) => Promise<string>, show: (fragment: string) => boolean,
  signal: AbortSignal, sleep = (ms: number) => new Promise<void>(resolve => setTimeout(resolve, ms)),
  now = () => Date.now(), delays = RECHECK_DELAYS, budget = RECHECK_BUDGET_MS): Promise<"settled" | "stopped" | "unsettled"> {
  const deadline = now() + budget;
  for (const delay of delays) {
    if (signal.aborted) return "stopped";
    if (deadline - now() < delay) return "unsettled";
    await sleep(delay);
    if (signal.aborted) return "stopped";
    const left = deadline - now();
    if (left <= 0) return "unsettled";
    let fragment: string;
    try { fragment = await read(signal, left); } catch { continue; }
    if (signal.aborted) return "stopped";
    if (fragment && show(fragment)) return "settled";
  }
  return "unsettled";
}
