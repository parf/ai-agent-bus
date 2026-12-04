import { afterAll, expect, test } from "bun:test";
import { mkdirSync, mkdtempSync, rmSync } from "node:fs";
import { join } from "node:path";
import { fileURLToPath } from "node:url";
import { accountSocketRefusal, Daemon } from "../daemon.ts";

// MACP1 slice 2: the Web Face refuses, at start, a daemon address that answers
// with no credential, as an account socket does; the shared socket, which
// demands one, starts as before on Linux and the Mac alike.
const data = fileURLToPath(new URL("../../../tmp/", import.meta.url));
mkdirSync(data, { recursive: true });
const dir = mkdtempSync(join(data, "web-acct-"));
const serve = (name: string, answer: () => Response) => Bun.serve({ unix: join(dir, name), fetch: answer });
const shared = serve("bus.sock", () => new Response(JSON.stringify({ error: "a token is required" }), { status: 401 }));
const account = serve("user-ann.sock", () => Response.json({ you: "ann", realm: "here" }));
afterAll(() => { shared.stop(true); account.stop(true); rmSync(dir, { recursive: true, force: true }); });

test("a shared socket, which demands a token, starts the face as before", async () => {
  expect(await accountSocketRefusal(new Daemon(join(dir, "bus.sock")))).toBeUndefined();
});

test("an account socket, which answers with no token, is refused by name", async () => {
  const why = await accountSocketRefusal(new Daemon(join(dir, "user-ann.sock")));
  expect(why).toContain(join(dir, "user-ann.sock"));
  expect(why).toContain("answers without a token, as an account socket does");
});

test("a daemon that is not up yet does not stop the face: each request asks it again", async () => {
  expect(await accountSocketRefusal(new Daemon(join(dir, "missing.sock")))).toBeUndefined();
});
