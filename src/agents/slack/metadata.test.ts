import { expect, test } from "bun:test";
import { readFileSync } from "node:fs";
import { parseCall, KEYS } from "./parse.ts";
import manifest from "./agent.json";
import { helpData, secrets, helpAnswer, type Manifest } from "../shared/metadata.ts";
import { fileURLToPath } from "node:url";
// The agent folder, where its picture is.
const dir = fileURLToPath(new URL(".", import.meta.url));
import { describe, describeMCP } from "./describe.ts";

test("manifest help matches the parser and every handler", () => {
  const methods = Object.keys(manifest.methods).sort();
  expect(methods).toEqual(Object.keys(KEYS).sort());
  const code = readFileSync(new URL("./slack.ts", import.meta.url), "utf8");
  const handlers = new Set([...code.matchAll(/case "([a-z.]+)":/g)].map(match => match[1]!));
  handlers.add("help");
  expect([...handlers].sort()).toEqual(methods);
  const examples: Record<string, unknown> = { channel: "#fixture", text: "hello", id: "1", ts: "123.456", who: "U1", emoji: "👍", target: "#target@t" };
  for (const [name, method] of Object.entries(manifest.methods)) {
    expect(method.args.map(arg => arg.name).sort()).toEqual([...KEYS[name]!].sort());
    const call: Record<string, unknown> = { method: name };
    for (const arg of method.args) if (!("optional" in arg && arg.optional)) call[arg.name] = examples[arg.name];
    expect(parseCall(JSON.stringify(call)).method).toBe(name);
  }
  const generated = JSON.parse(describe("#fixture@t", true, "help", true));
  expect(Object.keys(generated.methods).sort()).toEqual(methods);
  expect(generated.asks).toEqual(["help", "help-config", "help-secret", "help-json", "image", "mcp", "status"]);
  expect(generated.version).toBe(manifest.version);
  expect(manifest.version).toMatch(/^\d+\.\d+\.\d+$/);
  expect(manifest.license).toBe("LicenseRef-PolyForm-Strict-1.0.0");
});

test("MCP inputs describe the arguments the Slack JSON parser accepts", () => {
  const tools = JSON.parse(describeMCP(true)).tools;
  expect(tools.map((tool: { name: string }) => tool.name).sort()).toEqual(Object.keys(KEYS).sort());
  for (const tool of tools) {
    expect(tool.description).toBeTruthy();
    expect(tool.inputSchema.type).toBe("object");
    expect(tool.inputSchema.additionalProperties).toBe(false);
    expect(Object.keys(tool.inputSchema.properties).sort()).toEqual([...KEYS[tool.name]!].sort());
    const method = manifest.methods[tool.name as keyof typeof manifest.methods];
    expect(tool.inputSchema.required).toEqual(method.args.filter(arg => !("optional" in arg) || !arg.optional).map(arg => arg.name));
  }
  expect(tools.find((tool: { name: string }) => tool.name === "read").inputSchema.properties.limit)
    .toMatchObject({ type: "integer", minimum: 1, maximum: 200 });
  expect(tools.find((tool: { name: string }) => tool.name === "sub.add").inputSchema.properties.mentions)
    .toMatchObject({ type: "array", minItems: 1, items: { type: "string" } });
});

test("MCP filter schemas match what each Slack method accepts", () => {
  const tools = JSON.parse(describeMCP(true)).tools;
  const cases = [
    { method: "channels", args: {}, allowsBlank: false },
    { method: "users", args: {}, allowsBlank: false },
    { method: "sub.add", args: { channel: "#fixture", target: "#target@t" }, allowsBlank: true },
  ];
  for (const { method, args, allowsBlank } of cases) {
    const schema = tools.find((tool: { name: string }) => tool.name === method).inputSchema.properties.filter;
    expect(schema.type).toBe("string");
    for (const filter of ["", " \t", "alerts"]) {
      const accepted = allowsBlank || filter.trim() !== "";
      expect(parseCall(JSON.stringify({ method, ...args, filter })).method).toBe(accepted ? method : "help");
      const matches = schema.pattern === undefined || new RegExp(schema.pattern).test(filter);
      expect({ method, filter, matches }).toEqual({ method, filter, matches: accepted });
    }
  }
});

test("secret help exposes declarations and comments, never values", () => {
  const result = helpData(manifest, "help-secret", "# required key\nTOKEN= # required\n# optional key\nURL=https://secret-sentinel.invalid\n");
  expect(JSON.stringify(result)).not.toContain("secret-sentinel");
  expect(helpData(manifest, "help-json", "# optional\nTOKEN=secret-sentinel\n", ["owner"], dir)).toHaveProperty("methods");
  expect(JSON.stringify(helpData(manifest, "help-json", "# optional\nTOKEN=secret-sentinel\n", ["owner"], dir))).not.toContain("secret-sentinel");
  expect(result).toEqual({ secrets: [{ name: "TOKEN", help: "required key", required: true, has_default: false }, { name: "URL", help: "optional key", required: false, has_default: true }] });
  const source = readFileSync(new URL("./env.dist", import.meta.url), "utf8");
  for (const key of secrets(source)) expect(key.help.length).toBeGreaterThan(0);
});

test("human help groups arguments and uses actual text syntax", () => {
  const text = describe("#fixture@t", true, "help", false);
  expect(text.match(/Slack #channel, channel ID or user email for a DM/g)).toHaveLength(1);
  expect(text).toContain("post <channel> <text...>:");
  expect(text).toContain("sub add <channel> <target> [from=user,…] [mentions=user,…] [thread-reply=user,…] [filter]:");
  expect(text).not.toContain("[thread_ts]");
  expect(text).not.toContain("[member_only]");
  expect(text).not.toContain("\nhelp:");
  expect(text).not.toContain("Version:");
  expect(text).toContain("[destructive] delete");
  expect(text).toContain("\nExamples\nagent-bus call");
  expect(text.indexOf("post <")).toBeLessThan(text.indexOf("read <"));
  expect(text).toContain("PolyForm Strict · " + manifest.homepage.replace(/^https?:\/\//, ""));
  expect(text).toContain("More: agent-bus help '#fixture@t' config | secret | json");
  expect(text.split("\n")).toContain("List MCP tools with agent-bus call '#fixture@t' --mcp");
  expect(describe("", false).split("\n")).toContain("List MCP tools with agent-bus call <agent> --mcp");
  const json = helpData(manifest, "help-json", "", ["owner"], dir);
  expect(json.methods!.post!.args.find(a => a.name === "thread_ts")?.json_only).toBe(true);
});


test("machine help reports only hidden counts and needed roles, with supported body formats", () => {
 const fixture: Manifest = { description:"Fixture", body_formats:["text","json"], methods:{read:{help:"Read"},secret_one:{help:"private-description",example:"private-example",role:["operate","admin"]},secret_two:{help:"private-description",role:"admin"}} };
 for (const [roles,count,needed] of [[[],2,["admin","operate"]],[["operate"],1,["admin"]],[["admin"],0,[]],[["owner"],0,[]],[["maintainer"],0,[]]] as [string[],number,string[]][]) {
  const out=JSON.parse(helpAnswer(fixture,"help-json","",roles));
  expect(out.hidden_methods).toEqual({count,roles:needed});
  expect(Object.keys(out.methods).length).toBe(3-count);
  expect(out.body_formats).toEqual(["text","json"]);
  if(count===2)for(const secret of ["private-description","private-example","secret_one","secret_two"])expect(JSON.stringify(out)).not.toContain(secret);
 }
 expect(JSON.parse(helpAnswer({description:"Legacy"},"help-json","",[])).body_formats).toEqual(["text"]);
 expect(manifest.body_formats).toEqual(["text","json"]);
 for(const [method,entry] of Object.entries(manifest.methods)){
  if(method==="help"||!entry.example)continue;
  expect(entry.example).toContain("agent-bus call");
  const body=entry.example.match(/'([^']*)'$/)?.[1] ?? entry.example.split(/\s+/).at(-1)!;
  expect(parseCall(body).method).toBe(method);
 }
});

test("required markers and default flags never reveal values", () => {
  const rows = secrets("A= # required\nB=private-default # required explanation\nC=\nD=public-default\nE='literal # required'\nF= # requiredness\n");
  expect(rows.map(r => [r.required, r.has_default])).toEqual([[true,false],[true,true],[false,false],[false,true],[false,true],[false,false]]);
  expect(JSON.stringify(rows)).not.toContain("private-default");
});

test("help prints the docs link only when the manifest has one", () => {
  const fixture: Manifest = { description: "Fixture", homepage: "https://example.test/", docs: "https://example.test/docs/agents/f.md", methods: { read: { help: "Read" } }, asks: ["help-json"] };
  const text = helpAnswer(fixture, "help", "", [], false, "#f@t");
  expect(text).toContain("example.test/\nDocs: https://example.test/docs/agents/f.md\nMore: agent-bus help '#f@t'");
  expect((helpData(fixture, "help-json", "") as { docs?: string }).docs).toBe("https://example.test/docs/agents/f.md");
  const { docs: _, ...plain } = fixture;
  expect(helpAnswer(plain, "help", "", [], false, "#f@t")).not.toContain("Docs:");
});

test("the shared help prints an agent's own release day in its JSON and footer, and nothing when it declares none", () => {
  const base: Manifest = { description: "fixture", methods: {}, asks: ["help-json"] };
  const footer = (m: Manifest) => helpAnswer(m, "help", "", [], false, "#v@t").split("\n").at(-2)!;
  const json = (m: Manifest) => JSON.parse(helpAnswer(m, "help", "", [], true, "#v@t"));
  const both = { ...base, version: "1.2.3", released: "2026-11-07", license: "MIT" };
  expect(json(both)).toMatchObject({ version: "1.2.3", released: "2026-11-07" });
  expect(footer(both)).toBe("v1.2.3 · released 2026-11-07 · MIT");
  const versionOnly = { ...base, version: "1.2.3", license: "MIT" };
  expect(json(versionOnly)).not.toHaveProperty("released");
  expect(footer(versionOnly)).toBe("v1.2.3 · MIT");
  expect(json(base)).not.toHaveProperty("released");
});
