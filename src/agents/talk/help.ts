// One authored description for the runner's help and for the agent's own.
import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import { helpAnswer, type HelpAsk } from "../shared/metadata.ts";
import manifest from "./agent.json";
const envDist = readFileSync(new URL("./env.dist", import.meta.url), "utf8");
// The package folder: beside the bundle, as env.dist is.
const dir = fileURLToPath(new URL(".", import.meta.url));
export const describe = (staff: boolean, ask: HelpAsk = "help", json = false) => helpAnswer(manifest, ask, envDist, staff ? ["owner"] : [], json, process.env.AGENT_BUS_NAME || "", dir);
