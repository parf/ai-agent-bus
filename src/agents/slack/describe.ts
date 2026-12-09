// The manifest is the only method/settings description, including bare runs.
import { readFileSync } from "node:fs";
import manifest from "./agent.json";
import { fileURLToPath } from "node:url";
import { helpAnswer, helpData, imageHandler, methodVisible, visibleMethods, type HelpAsk, type Manifest } from "../shared/metadata.ts";
import { maxLimit } from "./parse.ts";
const envDist = readFileSync(new URL("./env.dist", import.meta.url), "utf8");
// The package folder: beside the bundle, as env.dist is.
const dir = fileURLToPath(new URL(".", import.meta.url));
const rolesFor = (staff: boolean) => staff ? ["maintainer"] : [];
const methods: NonNullable<Manifest["methods"]> = manifest.methods;

export function mayUseMethod(name: string, staff: boolean): boolean {
  return Object.hasOwn(methods, name) && methodVisible(methods[name]!, rolesFor(staff));
}

export function describe(name: string, staff: boolean, ask: HelpAsk = "help", json = false): string {
  const roles = rolesFor(staff);
  if ((ask === "help" && json) || ask === "help-json") {
    const data = helpData(manifest, ask, envDist, roles, dir);
    return JSON.stringify({ ...data, asks: [...data.asks!, "mcp"] });
  }
  const answer = helpAnswer(manifest, ask, envDist, roles, json, name, dir);
  return ask === "help" ? answer + `\nList MCP tools with agent-bus call ${name ? `'${name}'` : "<agent>"} --mcp` : answer;
}

export function describeMCP(staff: boolean): string {
  const tools = Object.entries(visibleMethods(manifest, rolesFor(staff))).map(([name, method]) => ({
    name,
    description: method.help,
    inputSchema: {
      type: "object",
      properties: Object.fromEntries(method.args.map(arg => [arg.name, {
        ...argumentSchema(name, arg.name, arg.type),
        description: arg.help,
      }])),
      required: method.args.filter(arg => !arg.optional).map(arg => arg.name),
      additionalProperties: false,
    },
    ...(method.destructive ? { annotations: { destructiveHint: true } } : {}),
  }));
  return JSON.stringify({ tools });
}

function argumentSchema(method: string, name: string, type: string | string[]) {
  switch (type) {
    case "int":
      return { type: "integer", minimum: 1, maximum: maxLimit, default: 20 };
    case "bool":
      return { type: "boolean" };
    case "list":
      return {
        type: "array",
        items: { type: "string", pattern: "^[^\\s,]+$" },
        ...(name === "from_users" ? {} : { minItems: 1 }),
      };
    default:
      if (method === "sub.add" && name === "filter") return { type: "string" };
      return name === "text" ? { type: "string", minLength: 1 } : { type: "string", pattern: "\\S" };
  }
}
export const imageAsk = imageHandler(manifest, dir);
