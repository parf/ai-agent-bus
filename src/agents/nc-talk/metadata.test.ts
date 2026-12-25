import { expect, test } from "bun:test";
import { readFileSync } from "node:fs";
import { helpData, secrets } from "../shared/metadata.ts";
import manifest from "./agent.json";
import { parseConfig } from "./config.ts";
import { describe } from "./help.ts";
import { KEYS, parseCall } from "./parse.ts";

const source = (name: string) => readFileSync(new URL(name, import.meta.url), "utf8");

test("the manifest, the parser and the handlers know the same methods and arguments", () => {
  const methods = Object.keys(manifest.methods).sort();
  expect(methods).toEqual(Object.keys(KEYS).sort());
  const handlers = [...source("./nc-talk.ts").matchAll(/case "([a-z.]+)":/g)].map(m => m[1]!);
  expect([...handlers, "help"].sort()).toEqual(methods);
  const examples: Record<string, unknown> = { channel: "#fixture", text: "hello", id: "1", emoji: "👍", target: "#target@t" };
  for (const [name, method] of Object.entries(manifest.methods)) {
    expect(method.args.map(a => a.name).sort()).toEqual([...KEYS[name]!].sort());
    const call: Record<string, unknown> = { method: name };
    for (const arg of method.args) if (!("optional" in arg && arg.optional)) call[arg.name] = examples[arg.name];
    expect(parseCall(JSON.stringify(call)).method).toBe(name as any);
    if ("example" in method) expect(parseCall(method.example.match(/'([^']*)'$/)?.[1] ?? method.example.split(/\s+/).at(-1)!).method).toBe(name as any);
  }
  const generated = JSON.parse(describe(true, "help", true));
  expect(Object.keys(generated.methods).sort()).toEqual(methods);
  expect(generated.asks).toEqual(["help", "help-config", "help-secret", "help-json", "mcp", "status"]);
  expect(generated.version).toBe(manifest.version);
  expect(manifest.license).toBe("LicenseRef-PolyForm-Strict-1.0.0");
});

test("the Configuration keys in the help are the ones the agent takes, with examples it accepts", () => {
  const config = Object.fromEntries(Object.entries(manifest.config).map(([key, c]) => [key, "example" in c ? c.example : (c as { default: unknown }).default]));
  expect(typeof parseConfig(config)).toBe("object");
  for (const key of Object.keys(manifest.config)) expect(parseConfig({ [key]: {} })).not.toBe(`${key} is not a configuration key`);
  const known = /const keys = \[([^\]]*)\]/.exec(source("./config.ts"))![1]!.split(",").map(k => JSON.parse(k.trim()));
  expect(known.sort()).toEqual(Object.keys(manifest.config).sort());
});

test("the Secret's keys are described, and never shown with a value", () => {
  expect(secrets(source("./env.dist"))).toEqual([
    { name: "TALK_USER", help: expect.any(String), required: true, has_default: false },
    { name: "TALK_APP_PASSWORD", help: expect.any(String), required: true, has_default: false },
  ]);
  expect(JSON.stringify(helpData(manifest, "help-json", "TALK_APP_PASSWORD=secret-sentinel\n", ["owner"]))).not.toContain("secret-sentinel");
});
