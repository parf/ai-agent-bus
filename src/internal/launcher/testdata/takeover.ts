// What of today's launcher and bus tools is on the other side of a take-over from a Go launcher.
//   take <state folder> <name>          takes the name over, as a new launcher does, and says what came of it
//   face <run directory> [<fork file>]  marks itself as a session's bus tools do, and says when it is to let go
import { join } from "node:path";
import { markFace, markFork } from "../../../mcp/face-mark.ts";
import { Bindings } from "../../../launchers/sessions.ts";
import { nameLock, takeOverName } from "../../../launchers/take-over.ts";

setTimeout(() => process.exit(3), 60_000).unref(); // never outlives its test for long
const [order, dir, what] = process.argv.slice(2) as [string, string, string];
if (order === "take") {
  const bindings = new Bindings(dir, "claude");
  try {
    const from = await takeOverName(bindings, what, 2_500);
    console.log(JSON.stringify({ from: from ?? 0, holds: bindings.holds(nameLock(what)) }));
  } catch (e) { console.log(JSON.stringify({ error: (e as Error).message, holds: bindings.holds(nameLock(what)) })); }
  if (process.env.STAY) await new Response(Bun.stdin.stream()).text(); // it holds the name until its input ends
  bindings.close?.();
} else {
  process.on("SIGUSR2", () => { console.log("let go"); process.exit(0); });
  markFace(join(dir, "bus-env.json"));
  if (what) markFork(join(dir, what));
  console.log("marked");
  await new Response(Bun.stdin.stream()).text();
  await Bun.sleep(100); // for a signal that came right before
}
