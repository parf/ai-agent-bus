// Today's launcher as one side of the lock tests: takes one order a line, ["lock", "key"], and answers in JSON.
// LAUNCHER_SRC names another checkout's src, to try another version of it.
import { createInterface } from "node:readline";
import { fileURLToPath } from "node:url";

const src = process.env.LAUNCHER_SRC ?? fileURLToPath(new URL("../../..", import.meta.url));
const { Bindings } = await import(`${src}/launchers/sessions.ts`);
setTimeout(() => process.exit(3), 60_000).unref(); // never outlives its test for long
const locks = new Bindings(process.argv[2]!, "claude");
for await (const line of createInterface({ input: process.stdin })) {
  const [order, key, offer] = JSON.parse(line);
  let said: unknown;
  try { said = order === "pid" ? process.pid : locks[order](key, offer) ?? 0; } catch (e) { said = `${e}`; }
  console.log(JSON.stringify(said));
}
