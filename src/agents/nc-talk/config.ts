// The instance's Configuration (docs/agents/nc-talk.md#configuration), read as its own record:
//
//   { "server": "https://cloud.example", "default": "#team", "aliases": { "#team": "#abcd1234" } }
//
// A conversation is `#` and its token, the last part of its address in the browser: here as in a command
// and in every answer, because a bare token looks like an ordinary word. Inside the agent it is bare.
// Every refusal is one line that names the bad key, for the start and for a caller alike.
//
// The same module says why a read of the record's state failed: only a 404 means that nothing is
// stored; anything else is the bus failing, which must not look unconfigured, since the runner
// restarts the agent for one and not for the other.
import { BusError } from "../../clients/typescript/src/index.js";
import { agentName, busName, parseBusName, userName } from "../shared/names.ts";
import { own } from "../shared/own.ts";
import { shortTag, type Config as Routing } from "../shared/router.ts";

export type Config = Routing & { server?: string; max_polls: number; default?: string; aliases: Record<string, string> };

export const defaultPolls = 10;
const mostPolls = 100;
const keys = ["server", "max_polls", "default", "aliases", "users", "tags", "route", "chats"];
/** Talk's own rule for a conversation's token. */
export const isToken = (s: string): boolean => /^[a-z0-9]{4,30}$/.test(s);
const tokenOf = (s: string): string | undefined => (s.startsWith("#") && isToken(s.slice(1)) ? s.slice(1) : undefined);
const example = "a conversation such as #abcd1234";
/** A user of the server, exactly as Nextcloud writes the id. "/" is in none, so every other kind of
 *  person can be named with one (message.ts); brackets and quotes would let an id look like more than one. */
export const isUserId = (s: string): boolean => s.length <= 64 && /^[^\s/\p{C}[\]()"]+(?: +[^\s/\p{C}[\]()"]+)*$/u.test(s);
const object = (x: unknown): x is Record<string, unknown> => !!x && typeof x === "object" && !Array.isArray(x);

/** The server's address in one form, or why it cannot be used. The login goes to it in every request,
 *  so plain http is only for a server on this same host. */
export function serverAddress(raw: string): { address: string } | { error: string } {
  let url: URL;
  try { url = new URL(raw); } catch { return { error: "server is not an address like https://cloud.example" }; }
  const here = /^127\.\d+\.\d+\.\d+$/.test(url.hostname) || url.hostname === "[::1]" || url.hostname === "localhost";
  if (url.protocol !== "https:" && !(url.protocol === "http:" && here)) return { error: "server must start with https:// (http:// only for a server on this host)" };
  if (url.username || url.password) return { error: "server must not carry a login; put it in the Secret" };
  if (url.search || url.hash) return { error: "server must end at the Nextcloud address, without ? or #" };
  return { address: `${url.origin}${url.pathname}`.replace(/\/+$/, "") };
}

/** Every place where a token stands bare, as it has to be written there. */
function bareIn({ aliases, chats, default: usual }: Record<string, unknown>): string[] {
  const bare = (x: unknown): x is string => typeof x === "string" && isToken(x);
  return [
    ...(object(aliases) ? Object.entries(aliases).filter(([, value]) => bare(value)).map(([key, value]) => `aliases ${key} "#${value}"`) : []),
    ...(object(chats) ? Object.keys(chats).filter(bare).map(key => `chats "#${key}"`) : []),
    ...(bare(usual) ? [`default "#${usual}"`] : []),
  ];
}

export function parseConfig(raw: unknown): Config | string {
  if (raw === null || raw === undefined) return { aliases: {}, max_polls: defaultPolls };
  if (!object(raw)) return "the configuration is not an object";
  for (const key of Object.keys(raw)) if (!keys.includes(key)) return `${key} is not a configuration key`;
  const bare = bareIn(raw);
  if (bare.length > 0) return `write a conversation with #, as channels shows it: ${bare.join(", ")}`;
  const cfg: Config = { aliases: Object.create(null), max_polls: defaultPolls };
  if (raw.server !== undefined) {
    if (typeof raw.server !== "string") return "server is not a string";
    const server = serverAddress(raw.server);
    if ("error" in server) return server.error;
    cfg.server = server.address;
  }
  if (raw.max_polls !== undefined) {
    if (!Number.isInteger(raw.max_polls) || (raw.max_polls as number) < 1 || (raw.max_polls as number) > mostPolls) return `max_polls is not a number from 1 to ${mostPolls}`;
    cfg.max_polls = raw.max_polls as number;
  }
  if (raw.aliases !== undefined) {
    if (!object(raw.aliases)) return "aliases is not an object";
    for (const [key, value] of Object.entries(raw.aliases)) {
      if (!/^[#@]\S+$/.test(key)) return `aliases: ${key} is not one word that starts with # or @`;
      const token = typeof value === "string" ? tokenOf(value) : undefined;
      if (!token) return `aliases: ${key} is not ${example}`;
      cfg.aliases[key] = token;
    }
  }
  if (raw.route !== undefined) {
    if (typeof raw.route !== "string" || !busName.test(raw.route)) return "route is not a bus name";
    cfg.route = parseBusName(raw.route)!;
  }
  for (const field of ["users", "tags"] as const) {
    if (raw[field] === undefined) continue;
    if (!object(raw[field])) return `${field} is not an object`;
    const values: Record<string, string> = Object.create(null), seen = new Set<string>();
    for (const [key, value] of Object.entries(raw[field])) {
      if (typeof value !== "string" || (field === "users" ? !isUserId(key) || !userName.test(value) : !shortTag.test(key) || !agentName.test(value))) return `${field}: ${key} is invalid`;
      const name = parseBusName(value)!;
      if (field === "tags" && seen.has(name)) return `tags: ${value} has more than one tag`;
      seen.add(name); values[key] = name;
    }
    cfg[field] = values;
  }
  if (raw.chats !== undefined) {
    if (!object(raw.chats)) return "chats is not an object";
    cfg.chats = Object.create(null);
    for (const [key, value] of Object.entries(raw.chats)) {
      const token = own(cfg.aliases, key) ?? tokenOf(key);
      if (!token) return `chats: ${key} is neither a declared alias nor ${example}`;
      if (Object.hasOwn(cfg.chats!, token)) return `chats: ${key} repeats conversation #${token}`;
      if (!object(value)) return `chats: ${key} is not an object`;
      for (const option of Object.keys(value)) if (!["route", "tags", "anyone", "handler"].includes(option)) return `chats: ${key}.${option} is unknown`;
      if (Object.hasOwn(value, "handler")) {
        if (value.handler !== "drop") return `chats: ${key}.handler must be one of: drop`;
        if (["route", "anyone", "tags"].some(option => Object.hasOwn(value, option))) return `chats: ${key}.handler cannot be combined with route, anyone or tags`;
      }
      if (value.route !== undefined && (typeof value.route !== "string" || !busName.test(value.route))) return `chats: ${key}.route is not a bus name`;
      for (const option of ["tags", "anyone"]) if (value[option] !== undefined && typeof value[option] !== "boolean") return `chats: ${key}.${option} is not a boolean`;
      cfg.chats![token] = { ...value, ...(value.route === undefined ? {} : { route: parseBusName(value.route)! }) };
    }
  }
  if (raw.default !== undefined) {
    if (typeof raw.default !== "string") return "default is not a string";
    if (!(own(cfg.aliases, raw.default) ?? tokenOf(raw.default))) return `default: ${raw.default} is neither a declared alias nor ${example}`;
    cfg.default = raw.default;
  }
  return cfg;
}

export type Place = { ok: true; token: string; named: string } | { ok: false; error: string };
/** Which conversation a call means: an alias, `#` and a token, or the default when it names none. */
export function resolvePlace(chat: string | undefined, config: Config): Place {
  const named = chat ?? config.default;
  if (named === undefined) return { ok: false, error: "no conversation named, and no default in the Configuration" };
  const token = own(config.aliases, named) ?? tokenOf(named);
  return token === undefined ? { ok: false, error: `unknown alias ${named}` } : { ok: true, token, named };
}
/** The conversations that the Configuration names: token → how a person finds it there. */
export function namedIn(config: Config): Map<string, string> {
  const usual = resolvePlace(undefined, config);
  return new Map([
    ...Object.keys(config.chats ?? {}).map(token => [token, `#${token}`] as const), ...(usual.ok ? [[usual.token, usual.named] as const] : []),
    ...Object.entries(config.aliases).map(([alias, token]) => [token, `${alias} (#${token})`] as const),
  ]);
}

/** Why the Secret cannot be read: `bus` is the only one that is not a missing set-up. */
export function secretFault(e: unknown): { kind: "absent" | "malformed" | "bus"; message: string } {
  if (e instanceof BusError && e.status === 404) return { kind: "absent", message: "the bus secret is not set" };
  const line = e instanceof Error ? /^the bus secret: (line \d+: .+)$/.exec(e.message) : null;
  return line ? { kind: "malformed", message: `the bus secret is not an env file: ${line[1]}` } : { kind: "bus", message: "the bus did not answer" };
}
export const noConfiguration = (e: unknown): boolean => e instanceof BusError && e.status === 404;
