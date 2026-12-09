// Bare/self-serving fallback for the runner's manifest-generated help contract.
// This reads authored declarations only, never runtime Secret/env values.
type Field = { help: string; type?: string | string[]; example?: unknown; default?: unknown };
type Arg = Partial<Field> & { name: string; optional?: boolean; rest?: boolean; json_only?: boolean };
type Method = Field & { args?: Arg[]; returns?: string; role?: string | string[]; destructive?: boolean; text?: string; example?: string };
export type Manifest = { asks?: string[]; body_formats?: string[]; description: string; version?: string; released?: string; image?: string; license?: string; author?: string; homepage?: string; docs?: string; methods?: Record<string, Method>; arguments?: Record<string, Field>; config?: Record<string, Field> };
import { asksLine, type HelpAsk } from "./asks.ts";
import { imageAnswer, imageLoad } from "./image.ts";
export { asks, dispatchAsk, type HelpAsk } from "./asks.ts";
const typed = <T extends Partial<Field>>(value: T): T => ({ ...value, type: value.type ?? "string" });
const kind = (type: string | string[] | undefined): string => Array.isArray(type) ? type.join("|") : type ?? "string";
export function secrets(source: string) {
  const out: { name: string; help: string; required: boolean; has_default: boolean }[] = [];
  let comments: string[] = [];
  for (const line of source.replaceAll("\r\n", "\n").split("\n")) {
    if (line.trim().startsWith("#")) { comments.push(line.trim().slice(1).trim()); continue; }
    const entry = /^\s*([A-Za-z_][A-Za-z0-9_]*)\s*=\s*(.*?)\s*$/.exec(line);
    if (entry) {
      const raw = entry[2]!, valueEnd = (() => {
        let quote = "", escaped = false;
        for (let i = 0; i < raw.length; i++) {
          const c = raw[i]!;
          if (escaped) escaped = false;
          else if (c === "\\" && quote) escaped = true;
          else if (quote && c === quote) quote = "";
          else if (!quote && ["'", '"', "`"].includes(c)) quote = c;
          else if (!quote && c === "#") return i;
        }
        return raw.length;
      })();
      let value = raw.slice(0, valueEnd).trim();
      if (value.length >= 2 && ["'", '"', "`"].includes(value[0]!) && value.at(-1) === value[0]) value = value.slice(1, -1);
      const comment = valueEnd < raw.length ? raw.slice(valueEnd + 1).trim() : "";
      out.push({ name: entry[1]!, help: comments.join("\n"), required: comment.split(/\s+/)[0] === "required", has_default: value !== "" });
    }
    comments = [];
  }
  return out;
}
export function methodVisible(method: { role?: string | string[] }, roles: string[]): boolean {
  return !method.role || roles.some(role => role === "owner" || role === "maintainer" ||
    (Array.isArray(method.role) ? method.role.includes(role) : role === method.role));
}

export function visibleMethods(manifest: Manifest, roles: string[]) {
  return Object.fromEntries(Object.entries(manifest.methods ?? {}).filter(([, method]) => methodVisible(method, roles))
    .map(([name, method]) => [name, { ...typed(method), args: (method.args ?? []).map(a => typed({ ...(!a.help ? manifest.arguments?.[a.name] : {}), ...a })) }]));
}

export function helpData(manifest: Manifest, ask: HelpAsk, envDist: string, roles: string[] = [], dir = "") {
  if (ask === "help-secret") return { secrets: secrets(envDist) };
  if (ask === "help-config") return { config: Object.fromEntries(Object.entries(manifest.config ?? {}).map(([name, field]) => [name, typed(field)])) };
  const methods = visibleMethods(manifest, roles);
  const result = { description: manifest.description, ...(manifest.version ? { version: manifest.version } : {}), ...(manifest.released ? { released: manifest.released } : {}),
    ...(manifest.license ? { license: manifest.license } : {}), ...(manifest.author ? { author: manifest.author } : {}),
    ...(manifest.homepage ? { homepage: manifest.homepage } : {}), ...(manifest.docs ? { docs: manifest.docs } : {}),
    ...(manifest.image ? { image: manifest.image, image_sha256: imageLoad(dir, manifest.image).sha256 } : {}), methods, asks: ["help", ...(manifest.asks ?? [])] };
  if (ask === "help-json") {
    const hidden = Object.entries(manifest.methods ?? {}).filter(([name]) => !Object.hasOwn(methods, name));
    const needed = [...new Set(hidden.flatMap(([,method]) => Array.isArray(method.role) ? method.role : method.role ? [method.role] : []))].sort();
    return { ...result, body_formats: manifest.body_formats ?? ["text"], hidden_methods: { count: hidden.length, roles: needed },
    config: Object.fromEntries(Object.entries(manifest.config ?? {}).map(([name, field]) => [name, typed(field)])),
    secrets: secrets(envDist) };
  }
  return result;
}
/** The image ask's handler: the named file in base64; dir is the package folder. */
export const imageHandler = (manifest: Manifest, dir: string): Record<string, () => string> => manifest.image ? { image: () => imageAnswer(dir, manifest.image!) } : {};
export function helpAnswer(manifest: Manifest, ask: HelpAsk, envDist: string, roles: string[] = [], json = false, name = process.env.AGENT_BUS_NAME || "", dir = ""): string {
  const data = helpData(manifest, ask, envDist, roles, dir);
  if (json || ask === "help-json") return JSON.stringify(data);
  const lines: string[] = [];
  if ("secrets" in data) {
    for (const s of data.secrets!) lines.push(`${s.name} (${s.required ? "required" : "optional"}${s.has_default ? "; has default" : ""}): ${s.help}`);
    return lines.join("\n") || "No environment keys declared.";
  }
  if ("config" in data) {
    for (const name of Object.keys(data.config!).sort()) {
      const c = data.config![name]!;
      lines.push(`${name} (${kind(c.type)}): ${c.help}${Object.hasOwn(c, "example") ? `; example: ${JSON.stringify(c.example)}` : ""}${Object.hasOwn(c, "default") ? `; default: ${JSON.stringify(c.default)}` : ""}`);
    }
    return lines.join("\n") || "No Configuration keys declared.";
  }
  lines.push(data.description!);
  const declared = asksLine(manifest.asks ?? []);
  if (declared) lines.push(declared);
  const shared = new Map<string, Arg>();
  const examples: string[] = [];
  const argument = (a: Arg, prefix = "") => `${prefix}${a.name} (${kind(a.type)}): ${a.help}${Object.hasOwn(a, "default") ? `; default: ${JSON.stringify(a.default)}` : ""}`;
  for (const [name, m] of Object.entries(data.methods!)) {
    if (name === "help") continue;
    const args = m.args.filter(a => !a.json_only);
    const usage = m.text || name + args.map(a => ` ${a.optional ? "[" : "<"}${a.name}${a.rest ? "..." : ""}${a.optional ? "]" : ">"}`).join("");
    lines.push((m.destructive ? "[destructive] " : "") + usage + `: ${m.help}` + (m.returns ? `; returns: ${m.returns}` : "") + (m.role ? `; role: ${kind(m.role)}` : ""));
    for (const a of args) {
      const authored = manifest.methods![name]!.args!.find(arg => arg.name === a.name)!;
      if (!authored.help) shared.set(a.name, a);
      else lines.push(argument(a, "  "));
    }
    if (m.example) examples.push(m.example);
  }
  if (shared.size) lines.push("", "Arguments", ...[...shared.keys()].sort().map(name => argument(shared.get(name)!)));
  if (examples.length) lines.push("", "Examples", ...examples);
  const footer = [...(data.version ? [`v${data.version}`] : []), ...(data.released ? [`released ${data.released}`] : [])];
  if (data.license) footer.push(data.license.replace("LicenseRef-PolyForm-Strict-1.0.0", "PolyForm Strict"));
  if (data.homepage) footer.push(data.homepage.replace(/^https?:\/\//, ""));
  if (data.author) footer.push("© " + data.author);
  const target = name ? "'" + name.replaceAll("'", "'\"'\"'") + "'" : "<name>";
  lines.push(...(footer.length ? ["", footer.join(" · ")] : [""]), ...(data.docs ? [`Docs: ${data.docs}`] : []));
  const more = ["help-config", "help-secret", "help-json"].filter(ask => manifest.asks?.includes(ask)).map(ask => ask.slice(5));
  if (more.length) lines.push(`More: agent-bus help ${target} ${more.join(" | ")}`);
  return lines.join("\n");
}
