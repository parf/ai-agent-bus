/** RW17: after an action leaves an agent starting or stopping, the Manage page
 *  rechecks its state until it settles: at 2, 4, 8, 8 and 8 s, about 30 s in all. */
export const RECHECK_DELAYS = [2000, 4000, 8000, 8000, 8000];

/**
 * Follows one agent's state. Each round reads it afresh (`read`, the visitor's
 * own status read) and hands the fragment to `show`, which says whether it has
 * settled. Once `signal` aborts — the tab hidden, the page left, another form
 * sent — nothing more is read or shown, so an answer arriving late never
 * replaces what a later action shows.
 */
export async function recheckAgentState(read: (signal: AbortSignal) => Promise<string>, show: (fragment: string) => boolean,
  signal: AbortSignal, sleep = (ms: number) => new Promise<void>(resolve => setTimeout(resolve, ms)),
  delays = RECHECK_DELAYS): Promise<"settled" | "stopped" | "unsettled"> {
  for (const delay of delays) {
    await sleep(delay);
    if (signal.aborted) return "stopped";
    let fragment: string;
    try { fragment = await read(signal); } catch { continue; }
    if (signal.aborted) return "stopped";
    if (fragment && show(fragment)) return "settled";
  }
  return "unsettled";
}
