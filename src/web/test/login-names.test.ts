import { expect, test } from "bun:test";
import { readFileSync } from "node:fs";
import { loginName } from "../ask-ai.ts";

// The table the runner's Go rule is tested on (internal/askai), read here too:
// the panel finds a runner for exactly the logins setup gives one (MACP1).
const table = JSON.parse(readFileSync(new URL("../../internal/askai/testdata/login-names.json", import.meta.url), "utf8")) as
  { names: { name: string; linux: boolean; darwin: boolean }[] };

test("the panel's login rule follows the shared table on Linux and the Mac", () => {
  expect(table.names.length).toBeGreaterThan(0);
  for (const c of table.names) {
    expect([c.name, "linux", loginName(c.name, "linux")]).toEqual([c.name, "linux", c.linux]);
    expect([c.name, "darwin", loginName(c.name, "darwin")]).toEqual([c.name, "darwin", c.darwin]);
  }
});
