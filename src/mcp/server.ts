// The MCP face passes requests to the daemon, which owns routing and
// permissions. See src/MODULES.md. ab_rename registers the new address
// before releasing the old one so a session always has an address.
//
// Tool names are ab_*: a client exposes them as mcp__<server>__<tool> and a
// model's tool names may not contain a colon (docs/glossary.md).

import { Server } from "@modelcontextprotocol/sdk/server/index.js";
import { StdioServerTransport } from "@modelcontextprotocol/sdk/server/stdio.js";
import { CallToolRequestSchema, ListResourcesRequestSchema, ListResourceTemplatesRequestSchema, ListToolsRequestSchema, ReadResourceRequestSchema } from "@modelcontextprotocol/sdk/types.js";
import { normalizeTags } from "./tags.ts";
import { Bus, BusError, defaultName, type Envelope, type Record_, withOwnerACL, runtimeTags } from "./bus.ts";
import { beingRead, catalogue, listing } from "./catalogue.ts";
import { answerChecks } from "./answer-warning.ts";
import { answerSessionAsk } from "./session-help.ts";
import { startPush, RENAME_READER_RETRY_MS, type Held, type Push } from "./push.ts";
import { faceCodex, transientDelivery } from "./codex.ts";
import { keepPushed } from "./pushed.ts";
import { version, versionOutput } from "./version.ts";
import { ASK_AI_POSTS_ENV } from "./ask-ai-instructions.ts";
import { postTool, postToPanel } from "./ask-ai-post.ts";
import { ascii, describe, label, sidecarMessage, codexMessage } from "./messages.ts";
import { CALL_MAX_MS } from "./tool-access.ts";
import { randomUUID } from "node:crypto";
import { existsSync, readFileSync } from "node:fs";
import { dirname, join } from "node:path";
import { markFace, markFork, holders, evict } from "./face-mark.ts";
import { loopbackDirect } from "../agents/shared/loopback.ts";
import { cards, descriptor, read } from "./resources.ts";
import descriptions from "./tools.yaml";
import general from "./instructions.yaml";
import { PERSON_CALL_ROUTES, PERSON_CALL_WAIT, PERSON_ENV, PERSON_INSTRUCTIONS, PERSON_POST_INSTRUCTIONS, personAddress, personConsumeRefusal, personOffers } from "./person.ts";

if (process.argv.length === 3 && process.argv[2] === "--version") {
  console.log(versionOutput());
  process.exit(0);
}

if (process.argv.length === 3 && process.argv[2] === "--help") {
  console.log("Usage: agent-bus-mcp [--help | --version]\nConfigure the MCP face through its environment.");
  process.exit(0);
}
if (process.argv.length > 2) {
  console.error("agent-bus-mcp: unsupported arguments; use --help or --version alone");
  process.exit(2);
}

loopbackDirect();

// Ask AI's person mode (person.ts): the account itself, or nothing. It is
// decided before any session file or token is read, and refused beside one.
const person = PERSON_ENV in process.env;
// The one socket it admitted, given to Bus as is: nothing discovers another later.
let personAddr = "";
if (person) {
  const admitted = personAddress(process.env);
  if ("refusal" in admitted) {
    console.error(`agent-bus-mcp: ${admitted.refusal}`);
    process.exit(2);
  }
  personAddr = admitted.addr;
}

// The launcher's private environment file keeps session credentials out of
// command lines and the user's persistent runtime configuration.
function loadSessionEnv(): void {
  if (!process.env.AGENT_BUS_SESSION_FILE) return;
  const env = JSON.parse(readFileSync(process.env.AGENT_BUS_SESSION_FILE, "utf8"));
  for (const key of ["AGENT_BUS_TOKEN", "AGENT_BUS_NAME", "AGENT_BUS_ADDR", "AGENT_BUS_TLS_FINGERPRINT", "AGENT_BUS_BIGFILE_DIR", "AGENT_BUS_DESCR", "AGENT_BUS_CWD", "AGENT_BUS_RUNTIME", "AGENT_BUS_PUSH", "AGENT_BUS_CONTROL_ADDR", "AGENT_BUS_CONTROL_TOKEN", "AGENT_BUS_SESSION_ID", "AGENT_BUS_TAKEOVER", "AGENT_BUS_TAB_LABEL", "AGENT_BUS_LOST"]) {
    if (typeof env[key] === "string") process.env[key] = env[key];
  }
  // The file's own or none: what the environment has may be from another launcher around this one.
  process.env.AGENT_BUS_RESET_PROOF = typeof env.AGENT_BUS_RESET_PROOF === "string" ? env.AGENT_BUS_RESET_PROOF : "";
}
if (!person) {
  const file = process.env.AGENT_BUS_SESSION_FILE;
  // Codex can start MCP during resume, before the launcher binds the bus identity.
  if (file && process.env.AGENT_BUS_WAIT_FOR_SESSION_FILE === "1") {
    const deadline = Date.now() + 8_000;
    while (!existsSync(file) && Date.now() < deadline) await Bun.sleep(25);
  }
  loadSessionEnv();
}
// No session file and no token: a plain `claude` started the local-scope
// channel name an ab-claude session left in this directory
// (docs/06-launchers.md#smart-launchers). There is nothing to serve, so the
// face leaves quietly rather than dying with "set AGENT_BUS_TOKEN".
if (!person && !process.env.AGENT_BUS_SESSION_FILE && !process.env.AGENT_BUS_TOKEN) {
  process.stderr.write("agent-bus: no launcher session and no token here; nothing to serve\n");
  process.exit(0);
}
// Cleared only when the runtime lets this face go; see face-mark.ts.
const unmark = markFace(process.env.AGENT_BUS_SESSION_FILE);

let bus = person ? new Bus({ ...process.env, AGENT_BUS_ADDR: personAddr }, true) : new Bus(process.env);
// Person mode is the account itself: its name, from the daemon, is the route a call's answer comes back on.
if (person) bus = new Bus({ ...process.env, AGENT_BUS_ADDR: personAddr, AGENT_BUS_NAME: (await bus.status()).you }, true);

// Push mode is known before anything is served: ab_consume must not become
// the reader in the window where a push adapter is still starting.
// Only an Ask AI session's own client posts in the panel: the ordinary face never does, whatever its environment.
const postSocket = person ? process.env[ASK_AI_POSTS_ENV] : undefined;
const mode = person ? "off" : (process.env.AGENT_BUS_PUSH ?? "off").trim().toLowerCase();
const pushing = mode === "claude" || mode === "codex";
const log = (s: string) => process.stderr.write(`agent-bus: ${s}\n`);

// How to answer what this process consumed. The daemon keeps no reply state
// (docs/04-messaging.md#reply-routing), so the face keeps the routing — and
// only the routing: bodies are unbounded, and a reply needs none of one.
type ReplyTo = { from: string; topic?: string; tag?: string };
const consumed = new Map<string, ReplyTo>();
// Person mode's own call routes, tag to topic: the only answers its ab_consume may collect.
const callRoutes = new Map<string, string>();
const answers = answerChecks();
const REMEMBER = 200;
// Where an answer to this message belongs: the sender, unless the request
// named a third party (docs/04-messaging.md#reply-routing).
function remember(e: Envelope) {
  const r = e.reply_to;
  consumed.set(e.message_id, r
    ? { from: r.name, topic: r.topic, tag: r.tag }
    : { from: e.from, topic: e.topic, tag: e.tag });
  if (consumed.size > REMEMBER) consumed.delete(consumed.keys().next().value!);
}

// Claude mode: the last messages pushed into the session, which a plain
// ab_consume gives back (docs/06-launchers.md#pushed-messages-kept).
const pushedKept = keepPushed();

// Both ab_reply and ab_receipt need the envelope this session consumed, and
// both fail the same way without it.
const noContext = (id: string) =>
  `no reply context for ${id}: this session did not consume it, or it aged out of the last ${REMEMBER}. ` +
  `Use ab_send with the original sender, topic and tag — a reply is matched on all three.`;

// How long ab_lock waits for a holder when the caller gives no wait: named once, here, and said in
// the wait parameter's schema text, which is where a caller reads it.
const lockWaitDefault = "30s";

// What an add and an edit both take (docs/09-daemon-api.md#schedules).
const SCHEDULE_FIELDS = {
  expr: { type: "string", description: "five cron fields, or six with a leading second; give one of expr, in, at" },
  in: { type: "string", description: "a delay such as 90s, 30m, 2h, 3d: fires once" },
  at: { type: "string", description: "HH:MM in UTC or an RFC 3339 instant: fires once" },
  target: { type: "string", description: "who receives each firing" },
  body: { type: "string", description: "the message each firing sends" },
  until: { type: "string", description: "an RFC 3339 instant after which it no longer fires" },
  max_runs: { type: "integer", description: "stop after this many firings" },
  max_late: { type: "string", description: "a firing later than this is dropped, like 5m" },
  disabled: { type: "boolean", description: "keep it but do not fire" },
} as const;

// ab_call's default wait and its cap (callWait below).
const CALL_WAIT = "30s", CALL_MAX = `${CALL_MAX_MS / 60_000}m`;

const tools = [
  {
    name: "ab_ls",
    description: descriptions.ab_ls,
    inputSchema: {
      type: "object",
      properties: {
        kind: { type: "string", description: "every record of this kind: user, agent, queue, pubsub, service, group or resource" },
        all: { type: "boolean", description: "everything registered, every kind, read or not" },
      },
    },
  },
  {
    name: "ab_send",
    description: descriptions.ab_send,
    inputSchema: {
      type: "object",
      properties: {
        to: { type: "string", description: "receiver: #agent-name@realm for an agent, or a user's or channel's name" },
        text: { type: "string", description: "the message body; none with ask" },
        topic: { type: "string", description: "conversation id, e.g. one exchange" },
        tag: { type: "string", description: "your label for this message; a reply carries it back" },
        ask: { type: "string", enum: ["help", "help-config", "help-secret", "help-json", "mcp", "status"], description: "instead of text, ask the agent about itself: help for methods, help-config for Configuration keys, help-secret for environment names (never values), help-json for all metadata as JSON, mcp for its MCP tools, status for current health" },
      },
      required: ["to"],
    },
  },
  {
    name: "ab_call",
    description: descriptions.ab_call,
    inputSchema: {
      type: "object",
      properties: {
        to: { type: "string", description: "receiver: #agent-name@realm for an agent, or a user's or channel's name" },
        text: { type: "string", description: "the request; none with ask" },
        ask: { type: "string", enum: ["help", "help-config", "help-secret", "help-json", "mcp", "status"], description: "instead of text, ask the agent about itself: help for methods, help-config for Configuration keys, help-secret for environment names (never values), help-json for all metadata as JSON, mcp for its MCP tools, status for current health" },
        topic: { type: "string", description: "conversation id; made for you when omitted" },
        wait: { type: "string", description: `how long to wait for the answer, e.g. 30s (default ${CALL_WAIT}, max ${CALL_MAX})` },
      },
      required: ["to"],
    },
  },
  {
    name: "ab_consume",
    description: descriptions.ab_consume,
    inputSchema: {
      type: "object",
      properties: {
        inbox: { type: "string", minLength: 1, description: "non-empty inbox to read; omitted means my own" },
        topic: { type: "string" },
        tag: { type: "string" },
        wait: { type: "string", description: "how long to wait, e.g. 5s (default 5s, max 60s)" },
      },
    },
  },
  {
    name: "ab_reply",
    description: descriptions.ab_reply,
    inputSchema: {
      type: "object",
      properties: {
        message_id: { type: "string" },
        text: { type: "string" },
      },
      required: ["message_id", "text"],
    },
  },
  {
    name: "ab_receipt",
    description: descriptions.ab_receipt,
    inputSchema: {
      type: "object",
      properties: {
        message_id: { type: "string" },
        kind: { type: "string", enum: ["ack", "done"], description: "ack = got it, done = finished it" },
        to: { type: "string", minLength: 1, description: "explicit receipt destination from a pushed message; omit for a message consumed here" },
        topic: { type: "string", description: "return topic from the pushed message" },
        tag: { type: "string", description: "return tag from the pushed message" },
      },
      required: ["message_id", "kind"],
    },
  },
  {
    name: "ab_rename",
    description: descriptions.ab_rename,
    inputSchema: {
      type: "object",
      properties: {
        name: { type: "string", description: "the title to register under; omit to use the session's own title" },
      },
    },
  },
  {
    name: "ab_reset",
    description: descriptions.ab_reset,
    inputSchema: {
      type: "object",
      properties: {
        reason: { type: "string", description: "why the session starts over, a few words shown on the launcher's terminal" },
        account: { type: "integer", minimum: 1, maximum: 5, description: "ab-claude only: the Claude account (1 to 5) the new conversation runs on; omit to stay on this one" },
      },
    },
  },
  {
    name: "ab_tab_title",
    description: descriptions.ab_tab_title,
    inputSchema: {
      type: "object",
      properties: {
        label: { type: "string", description: "the label after the glyph, a few words such as W1B T-35; omit to read the current and recommended label" },
      },
    },
  },
  {
    name: "ab_lock",
    description: descriptions.ab_lock,
    inputSchema: {
      type: "object",
      properties: {
        record: { type: "string", description: "the record whose lock it is; its Owner, Maintainers and own Agent may use it" },
        name: { type: "string", description: "the lock's name on the record" },
        ttl: { type: "string", description: "how long the hold lasts, like 30s; a crashed holder cannot wedge the rest" },
        try: { type: "boolean", description: "answer now rather than waiting" },
        wait: { type: "string", description: `how long to wait for the holder to let go, at most 60s, like 45s; the default is ${lockWaitDefault}` },
      },
      required: ["record", "name", "ttl"],
    },
  },
  {
    name: "ab_lock_release",
    description: descriptions.ab_lock_release,
    inputSchema: {
      type: "object",
      properties: {
        record: { type: "string" },
        name: { type: "string" },
        force: { type: "boolean", description: "release a lock another member holds" },
      },
      required: ["record", "name"],
    },
  },
  {
    name: "ab_lock_holders",
    description: descriptions.ab_lock_holders,
    inputSchema: {
      type: "object",
      properties: { record: { type: "string" } },
      required: ["record"],
    },
  },
  {
    name: "ab_lock_extend",
    description: descriptions.ab_lock_extend,
    inputSchema: {
      type: "object",
      properties: {
        record: { type: "string" },
        name: { type: "string" },
        ttl: { type: "string", description: "how long the hold now lasts, like 30s" },
      },
      required: ["record", "name", "ttl"],
    },
  },
  {name:"ab_bigfile_put",description:descriptions.ab_bigfile_put,inputSchema:{"type": "object", "properties": {"record": {"type": "string"}, "name": {"type": "string"}, "input_path": {"type": "string", "description": "local file to upload; contents never enter model context"}, "ttl": {"type": "string", "description": "whole s/m/h/d, default24h, max30d"}, "memory": {"type": "boolean"}}, "required": ["record", "name", "input_path"]}},
  {name:"ab_bigfile_get",description:descriptions.ab_bigfile_get,inputSchema:{"type": "object", "properties": {"record": {"type": "string"}, "name": {"type": "string"}, "output_path": {"type": "string", "description": "required local download path; metadata only is returned"}}, "required": ["record", "name", "output_path"]}},
  {name:"ab_bigfile_ls",description:descriptions.ab_bigfile_ls,inputSchema:{"type": "object", "properties": {"record": {"type": "string"}}, "required": ["record"]}},
  {name:"ab_bigfile_rm",description:descriptions.ab_bigfile_rm,inputSchema:{"type": "object", "properties": {"record": {"type": "string"}, "name": {"type": "string"}}, "required": ["record", "name"]}},
  {
    name: "ab_kv_get",
    description: descriptions.ab_kv_get,
    inputSchema: {
      type: "object",
      properties: {
        record: { type: "string", description: "the record whose store it is; its Owner, Maintainers and own Agent may use it" },
        name: { type: "string" },
        kind: { type: "string", enum: ["string", "int", "json"], description: "which of the record's three stores; string when omitted" },
      },
      required: ["record", "name"],
    },
  },
  {
    name: "ab_kv_set",
    description: descriptions.ab_kv_set,
    inputSchema: {
      type: "object",
      properties: {
        record: { type: "string" },
        name: { type: "string" },
        value: { description: "a string, an integer for int, an object for json" },
        kind: { type: "string", enum: ["string", "int", "json"], description: "which of the record's three stores; string when omitted" },
        how: { type: "string", enum: ["set", "add", "replace"], description: "add: only if absent; replace: only if present; set when omitted" },
      },
      required: ["record", "name", "value"],
    },
  },
  {
    name: "ab_kv_delete",
    description: descriptions.ab_kv_delete,
    inputSchema: {
      type: "object",
      properties: {
        record: { type: "string" },
        name: { type: "string" },
        kind: { type: "string", enum: ["string", "int", "json"], description: "which of the record's three stores; string when omitted" },
      },
      required: ["record", "name"],
    },
  },
  {
    name: "ab_kv_inc",
    description: descriptions.ab_kv_inc,
    inputSchema: {
      type: "object",
      properties: {
        record: { type: "string" },
        name: { type: "string" },
        n: { type: "integer", description: "how much to add; 1 when omitted, negative to subtract" },
      },
      required: ["record", "name"],
    },
  },
  {
    name: "ab_kv_json",
    description: descriptions.ab_kv_json,
    inputSchema: {
      type: "object",
      properties: {
        record: { type: "string" },
        name: { type: "string" },
        ops: {
          type: "array",
          description: "applied in order, all or none",
          items: {
            type: "object",
            properties: {
              op: { type: "string", enum: ["set", "unset", "inc", "push", "unshift", "shift", "pop", "add_to_set", "remove_from_set"] },
              key: { type: "string", description: "a top-level key of the JSON object" },
              value: { description: "what set, inc, push, unshift, add_to_set and remove_from_set take" },
            },
            required: ["op", "key"],
          },
        },
      },
      required: ["record", "name", "ops"],
    },
  },
  {
    name: "ab_schedule_add",
    description: descriptions.ab_schedule_add,
    inputSchema: {
      type: "object",
      properties: {
        record: { type: "string", description: "the record that holds the schedule; its Owner, Maintainers and own Agent may" },
        ...SCHEDULE_FIELDS,
      },
      required: ["record", "target", "body"],
    },
  },
  {
    name: "ab_schedule_list",
    description: descriptions.ab_schedule_list,
    inputSchema: { type: "object", properties: { record: { type: "string", description: "one record's schedules; omitted, every schedule on a record you manage" } } },
  },
  {
    name: "ab_schedule_get",
    description: descriptions.ab_schedule_get,
    inputSchema: { type: "object", properties: { id: { type: "string" } }, required: ["id"] },
  },
  {
    name: "ab_schedule_edit",
    description: descriptions.ab_schedule_edit,
    inputSchema: {
      type: "object",
      properties: { id: { type: "string" }, ...SCHEDULE_FIELDS },
      required: ["id", "target", "body"],
    },
  },
  { name: "ab_schedule_enable", description: descriptions.ab_schedule_enable, inputSchema: { type: "object", properties: { id: { type: "string" } }, required: ["id"] } },
  { name: "ab_schedule_disable", description: descriptions.ab_schedule_disable, inputSchema: { type: "object", properties: { id: { type: "string" } }, required: ["id"] } },
  { name: "ab_schedule_run", description: descriptions.ab_schedule_run, inputSchema: { type: "object", properties: { id: { type: "string" } }, required: ["id"] } },
  { name: "ab_schedule_delete", description: descriptions.ab_schedule_delete, inputSchema: { type: "object", properties: { id: { type: "string" } }, required: ["id"] } },
] as const;

const server = new Server(
  { name: "agent-bus", version },
  {
    capabilities: {
      tools: {},
      // 📚 cards the caller's ACL admits, read through their source
      // (docs/03-records-resource.md#what-a-resource-is). Never in person
      // mode: a read asks an Agent over the bus or forwards a Service's secret.
      ...(person ? {} : { resources: {} }),
      // Claude Code only accepts notifications/claude/channel from a server
      // that declared it here — without this the session refuses the
      // connection outright, not just the notification.
      ...(mode === "claude" ? { experimental: { "claude/channel": {} } } : {}),
    },
    instructions: person ? (postSocket ? PERSON_POST_INSTRUCTIONS : PERSON_INSTRUCTIONS) : general.instructions.replaceAll("{{name}}", bus.name) + (mode === "claude" ? ` ${general.channel}` : "")
      + (process.env.AGENT_BUS_TAB_LABEL ? ` ${general.tab.replaceAll("{{label}}", process.env.AGENT_BUS_TAB_LABEL)}` : ""),
  },
);

// Person mode says its own ab_call default, and what its ab_consume reads.
const personTool = (t: (typeof tools)[number]) => t.name === "ab_call" ? { ...t, inputSchema: { ...t.inputSchema, properties: { ...t.inputSchema.properties,
  wait: { type: "string", description: `how long to wait for the answer, e.g. 30s (default ${PERSON_CALL_WAIT}, max ${CALL_MAX})` } } } }
  : t.name === "ab_consume" ? { ...t, description: "Collect a late answer to one of this session's ab_call calls, by the topic and tag ab_call gave. Nothing else is read.",
    inputSchema: { type: "object", properties: { topic: { type: "string" }, tag: { type: "string" }, wait: { type: "string", description: "how long to wait, e.g. 5s (default 5s, max 60s)" } }, required: ["topic", "tag"] } }
  : t;
server.setRequestHandler(ListToolsRequestSchema, async () => ({ tools: person ? [...tools.filter((t) => personOffers(t.name)).map(personTool), ...(postSocket ? [postTool] : [])] : tools }));

if (!person) {
  server.setRequestHandler(ListResourcesRequestSchema, async () => {
    await refreshSession();
    return { resources: (await cards(bus)).filter((r) => !r.resource!.template).map(descriptor) as never };
  });
  server.setRequestHandler(ListResourceTemplatesRequestSchema, async () => {
    await refreshSession();
    return { resourceTemplates: (await cards(bus)).filter((r) => r.resource!.template).map(descriptor) as never };
  });
  server.setRequestHandler(ReadResourceRequestSchema, async (req, extra) => {
    await refreshSession();
    return (await read(bus, req.params.uri, extra.signal)) as never;
  });
}

// Work to run once the response to a request is written: an ab_reset's commit.
const afterReply = new Map<string | number, () => void>();
const callTool = async (req: { params: { name: string; arguments?: Record<string, unknown> } }, extra: { signal: AbortSignal; requestId?: string | number }): Promise<any> => {
  const args = (req.params.arguments ?? {}) as Record<string, unknown>;
  if (postSocket && req.params.name === postTool.name) {
    const { text, isError } = await postToPanel(postSocket, req.params.arguments?.text);
    return { content: [{ type: "text", text }], isError };
  }
  if (person && !personOffers(req.params.name)) return { content: [{ type: "text", text: `${req.params.name} is not offered in Ask AI's person mode` }], isError: true };
  if (person && req.params.name === "ab_consume") {
    const why = personConsumeRefusal(callRoutes, args);
    if (why) return { content: [{ type: "text", text: why }], isError: true };
  }
  try {
    await refreshSession();
    if (refusal) throw new Error(refusal);
    switch (req.params.name) {
      case "ab_ls": {
        const ask = listing(maybe(args, "kind"), args.all === true);
        let records = await bus.ls(ask.kind);
        if (ask.live) records = beingRead(records);
        const answer = text(
          records.length === 0
            ? ask.live ? "no agent is being read right now; pass kind: \"agent\" for every agent, or all: true for everything" : "nothing is registered"
            : records.map((r) => catalogue(r)).join("\n"),
        );
        // A model reaches a card through the tool: each concrete one is a
        // resource_link the client then reads (docs/03-records-resource.md#what-a-resource-is).
        const links = records.filter((r) => r.resource && !r.resource.template)
          .map((r) => ({ type: "resource_link" as const, ...descriptor(r) }));
        return { ...answer, content: [...answer.content, ...links] as never };
      }
      case "ab_send": {
        const topic = maybe(args, "topic"), tag = maybe(args, "tag"), ask = askOf(args);
        const sender = bus;
        const e = await sender.send({ to: need(args, "to"), body: ask ? "" : need(args, "text"), topic, tag, ask });
        // The topic and tag come back because they are what a reply is
        // matched on (docs/04-messaging.md#request-and-reply).
        const how = [topic && `topic ${topic}`, tag && `tag ${tag}`].filter(Boolean).join(", ");
        const accepted = `the bus accepted ${e.message_id} for ${e.to}${how ? ` (${how})` : ""}`;
        const warning = person ? "" : await answers.warning(sender, e);
        if (e.readers === undefined) return text(accepted + warning);
        const notice = e.readers === 0 ? `\n${noReadWaiting(e.to)}` : "";
        return { ...text(`${accepted}\nreaders: ${e.readers}${notice}${warning}`), structuredContent: { readers: e.readers } };
      }
      case "ab_call": {
        // ab_send plus a filtered ab_consume in one tool call, as `agent-bus
        // call` does (docs/04-messaging.md#request-and-reply). The face makes
        // the tag, and a topic when none is given: the daemon holds a reply
        // for its caller only when both are set.
        const ask = askOf(args);
        const to = need(args, "to"), body = ask ? "" : need(args, "text");
        const wait = maybe(args, "wait") ?? (person ? PERSON_CALL_WAIT : CALL_WAIT);
        const ms = callWait(wait);
        const topic = maybe(args, "topic") ?? (ask ? `ask-${ask}` : "call"), tag = `call-${randomUUID()}`;
        const route = `topic ${topic}, tag ${tag}`;
        const sender = bus;
        const deadline = Date.now() + ms;
        // A sure no is an error before anything is sent. A person's calls are not asked about. The check is part of the
        // wait, and leaves a short one at least half of itself.
        const refused = person ? "" : await answers.refusal(sender, to, sender.name, Math.floor(ms / 2));
        if (refused) throw new Error(refused);
        extra.signal?.throwIfAborted();
        // wait and reply_to naming this session reserve the answer for this
        // filtered read, so a push reader on the same inbox cannot take it
        // between the send and the read, or after an ack.
        const sent = await sender.send({ to, body, topic, tag, ask, wait: `${ms}ms`, reply_to: { name: sender.name, topic, tag } });
        if (person) {
          callRoutes.set(tag, topic);
          for (const old of callRoutes.keys()) { if (callRoutes.size <= PERSON_CALL_ROUTES) break; callRoutes.delete(old); }
        }
        const late = (why: string, work = "have been done") => text(`${why}: the bus accepted ${sent.message_id} for ${sent.to}. The work may ${work}; check before you send it again. ` +
          (pushing ? `A late answer arrives on its own (${route}).` : `Collect a late answer with ab_consume, ${route}.`));
        try {
          for (;;) {
            const left = deadline - Date.now();
            if (left <= 0) return late(`no answer within ${wait}`);
            const e = await bus.consume({
              topic, tag, wait: `${Math.min(left, MAX_WAIT * 1000)}ms`,
              call: sent.readers === undefined ? undefined : sent.message_id,
            }, extra.signal);
            if (!e || await answerSessionAsk(bus, e)) continue;
            remember(e);
            if (e.receipt === "done") return text(`${label(e.from)} finished and sent no answer (not a timeout; the work may have been done, so check before you send it again)\n${describe(e)}`);
            if (!e.receipt) return text(describe(e));
          }
        } catch (err) {
          if (err instanceof BusError && err.kind === "no_readers") return late(`${err.message}. The message is still queued`, "still be done");
          if (err instanceof BusError && err.kind === "full") return text(err.message); // this session's own inbox refused the answer: none comes later
          return late(extra.signal?.aborted ? "the call was cancelled" : `the wait failed (${err instanceof Error ? err.message : err})`);
        }
      }
      case "ab_consume": {
        const inbox = optionalNonEmpty(args, "inbox"), topic = maybe(args, "topic"), tag = maybe(args, "tag");
        // Push holds this inbox's one unfiltered read, so an unfiltered
        // consume would only collide with it. A filtered one is still served,
        // ahead of the loop (docs/04-messaging.md#one-reader-per-inbox).
        // While a push adapter is actually reading, yes. Once it has given
        // up — a 409 from a second reader, or a delivery the runtime
        // refused — saying "messages arrive on their own" is false, and it
        // would leave the inbox unread until a restart. `push` is still
        // undefined during the startup window the comment above guards.
        // A message push already handed to the session comes first, one per
        // call and once: the inbox no longer holds it
        // (docs/06-launchers.md#pushed-messages-kept).
        const again = !inbox && !topic && !tag ? pushedKept.take() : undefined;
        if (again) {
          const more = again.left ? ` ${again.left} more kept: call ab_consume again.` : "";
          // This line is the face's own: its id is shown like every other value the bus writes.
          return text(`already pushed at ${new Date(again.at).toISOString()}, id ${label(again.message.message_id)}; ignore it if you've seen it.${more}\n${describe(again.message)}`);
        }
        if (pushing && (push?.running() ?? true) && !inbox && !topic && !tag) {
          return text(`push is on for ${bus.name}: messages arrive on their own. Pass inbox to read another inbox, or topic and tag to wait for one reply.`, true);
        }
        const wait = maybe(args, "wait") ?? "5s";
        // A receipt is a message, so it ends a wait — but it is not the
        // answer the caller asked for. A filtered read asks again with what
        // is left of its deadline, exactly as `call` does
        // (docs/04-messaging.md#receipts).
        // The first ask carries the caller's wait unchanged, so the daemon
        // reads it as it reads anyone's: 0s takes what is queued without
        // waiting, and a wait that is no duration is refused there, not
        // stretched to a minute here.
        const deadline = Date.now() + seconds(wait) * 1000;
        for (let ask = wait; ; ) {
          const e = await bus.consume({ inbox, topic, tag, wait: ask }, extra.signal);
          if (!e) return text("nothing waiting");
          if (await answerSessionAsk(bus, e)) {
            const left = deadline - Date.now();
            if (left <= 0) return text("nothing waiting");
            ask = `${left}ms`;
            continue;
          }
          remember(e);
          // `done` says no answer is coming, so a filtered wait ends on it
          // rather than spending the rest of the deadline
          // (docs/04-messaging.md#receipts).
          if (!e.receipt || e.receipt === "done" || !(topic || tag)) return text(describe(e));
          // What is LEFT of the deadline, not the whole of it again: asking
          // for the full wait after a receipt made the worst case twice what
          // the caller asked for. Sent in ms so the daemon's ParseDuration
          // reads exactly what this computed, whatever the caller spelled.
          const left = deadline - Date.now();
          if (left <= 0) return text("nothing waiting");
          ask = `${left}ms`;
        }
      }
      case "ab_reply": {
        const id = need(args, "message_id"), body = need(args, "text");
        pushedKept.answered(id);
        const original = consumed.get(id);
        if (!original) return text(noContext(id), true);
        const e = await bus.send({
          to: original.from,
          body,
          topic: original.topic,
          tag: original.tag,
        });
        return text(`replied to ${original.from} as ${e.message_id}`);
      }
      case "ab_receipt": {
        // The closed set has one home, and it is the daemon
        // (docs/04-messaging.md#receipts). Checking it again here would be a
        // second place to edit, and the refusal it sends back is the better
        // answer anyway — what matters is that the face does not swallow it.
        const id = need(args, "message_id"), kind = need(args, "kind");
        pushedKept.answered(id);
        const explicit = optionalNonEmpty(args, "to");
        const original = explicit
          ? { from: explicit, topic: maybe(args, "topic"), tag: maybe(args, "tag") }
          : consumed.get(id);
        if (!original) return text(noContext(id), true);
        await bus.send({
          to: original.from,
          body: "",
          topic: original.topic,
          tag: original.tag,
          receipt: kind,
          re: id,
        });
        return text(`told ${original.from} ${kind} for ${id}`);
      }
      case "ab_lock": {
        // The daemon answers granted or who holds it; a held lock is
        // information, not an error, so the refusal text is the answer.
        const record = need(args, "record"), name = need(args, "name"), ttl = need(args, "ttl");
        const path = args.try === true ? "/try-lock" : "/lock";
        const wait = args.try === true ? "" : `?wait=${encodeURIComponent(maybe(args, "wait") ?? lockWaitDefault)}`;
        // The tool call's signal ends the request: a wait the caller gave up
        // on must not be granted a lock it will never know it holds.
        try { return text(JSON.stringify(await bus.post(path + wait, { record, name, ttl }, extra.signal))); }
        catch (e) { return text(String(e), true); }
      }
      case "ab_lock_release": {
        const path = args.force === true ? "/release-force" : "/release";
        try { return text(JSON.stringify(await bus.post(path, { record: need(args, "record"), name: need(args, "name") }))); }
        catch (e) { return text(String(e), true); }
      }
      case "ab_lock_holders": {
        try { return text(JSON.stringify(await bus.get(`/holders?record=${encodeURIComponent(need(args, "record"))}`))); }
        catch (e) { return text(String(e), true); }
      }
      case "ab_lock_extend": {
        try { return text(JSON.stringify(await bus.post("/extend", { record: need(args, "record"), name: need(args, "name"), ttl: need(args, "ttl") }))); }
        catch (e) { return text(String(e), true); }
      }
      case "ab_bigfile_put": {
        if(args.memory!==undefined&&typeof args.memory!=="boolean")throw new BadArgs("memory must be boolean");
        return text(JSON.stringify(await bus.bigPut(need(args,"record"),need(args,"name"),need(args,"input_path"),{ttl:maybe(args,"ttl"),memory:args.memory as boolean|undefined})));
      }
      case "ab_bigfile_get": return text(JSON.stringify(await bus.bigGet(need(args,"record"),need(args,"name"),need(args,"output_path"))));
      case "ab_bigfile_ls": return text(JSON.stringify(await bus.bigList(need(args,"record"))));
      case "ab_bigfile_rm": return text(JSON.stringify(await bus.bigDelete(need(args,"record"),need(args,"name"))));
      case "ab_kv_get": {
        const q = new URLSearchParams({ record: need(args, "record"), name: need(args, "name"), kind: maybe(args, "kind") ?? "string" });
        try { return text(JSON.stringify(await bus.get(`/kv?${q}`))); }
        catch (e) { return text(String(e), true); }
      }
      case "ab_kv_set": {
        try { return text(JSON.stringify(await bus.post("/kv/set", { record: need(args, "record"), name: need(args, "name"), kind: maybe(args, "kind") ?? "string", value: args.value, how: maybe(args, "how") ?? "set" }))); }
        catch (e) { return text(String(e), true); }
      }
      case "ab_kv_delete": {
        try { return text(JSON.stringify(await bus.post("/kv/delete", { record: need(args, "record"), name: need(args, "name"), kind: maybe(args, "kind") ?? "string" }))); }
        catch (e) { return text(String(e), true); }
      }
      case "ab_kv_inc": {
        const n = args.n === undefined ? 1 : args.n;
        try { return text(JSON.stringify(await bus.post("/kv/inc", { record: need(args, "record"), name: need(args, "name"), n }))); }
        catch (e) { return text(String(e), true); }
      }
      case "ab_kv_json": {
        try { return text(JSON.stringify(await bus.post("/kv/json", { record: need(args, "record"), name: need(args, "name"), ops: args.ops }))); }
        catch (e) { return text(String(e), true); }
      }
      // A refusal reaches the outer catch: status, kind and the daemon's words unchanged.
      case "ab_schedule_add": return text(JSON.stringify(await bus.post("/schedule/add", { record: need(args, "record"), ...scheduleFields(args) })));
      case "ab_schedule_list": {
        const record = maybe(args, "record");
        return text(JSON.stringify(await bus.get(record ? `/schedule/list?${new URLSearchParams({ record })}` : "/schedule/list")));
      }
      case "ab_schedule_get": return text(JSON.stringify(await bus.get(`/schedule?${new URLSearchParams({ id: need(args, "id") })}`)));
      case "ab_schedule_edit": return text(JSON.stringify(await bus.post("/schedule/edit", { id: need(args, "id"), ...scheduleFields(args) })));
      case "ab_schedule_enable": case "ab_schedule_disable": case "ab_schedule_run": case "ab_schedule_delete":
        return text(JSON.stringify(await bus.post(`/schedule/${req.params.name.slice("ab_schedule_".length)}`, { id: need(args, "id") })));
      case "ab_rename": {
        if (process.env.AGENT_BUS_SESSION_FILE) {
          const address = process.env.AGENT_BUS_CONTROL_ADDR;
          const token = process.env.AGENT_BUS_CONTROL_TOKEN;
          if (!address || !token) return text("Restart the ab-* launcher to enable coordinated renaming; this older launcher cannot move its inbox reader. No address was changed.", true);
          push?.stop();
          await push?.done;
          push = undefined;
          try {
            const response = await fetch(address + "/rename", {
              method: "POST", headers: { authorization: `Bearer ${token}`, "content-type": "application/json" },
              body: JSON.stringify({ name: maybe(args, "name") }), signal: AbortSignal.timeout(60_000),
            });
            return text(await response.text(), !response.ok);
          } finally { await refreshSession(); readInbox(true); }
        }
        const title = maybe(args, "name") ?? sessionTitle();
        // Nothing to rename from: the session has no title of its own and the
        // caller named none. Say how to get one rather than inventing it.
        if (!title) return text(renameHelp(), true);
        const next = derive(title);
        if (next === bus.name) return text(`already registered as ${bus.name}. ${renameHelp()}`, true);
        // A new address is a record its User owns, and only that User is
        // issued its credential, so a face holding one agent's token cannot
        // move to it. The ab-* launchers act for the User and can
        // (docs/06-launchers.md#explicit-session-rename, Q105).
        return text(`renaming ${bus.name} needs an ab-* launcher: the new address would be ${next}, and this face holds only its own agent's credential. No address was changed.`, true);

      }
      case "ab_reset": {
        // The launcher checks the name and credential this face itself holds, never a target the caller names.
        const address = process.env.AGENT_BUS_CONTROL_ADDR;
        const token = process.env.AGENT_BUS_CONTROL_TOKEN;
        if (!process.env.AGENT_BUS_SESSION_FILE || !address || !token) return text("ab_reset needs an ab-* launcher; this session has none. Nothing was reset.", true);
        if (extra.requestId === undefined) return text("ab_reset needs a request id to answer before it resets. Nothing was reset.", true);
        const proof = process.env.AGENT_BUS_RESET_PROOF;
        if (!proof) return text("this session was started by an older launcher, which cannot check who asks for a reset. End the session and start it again; then ab_reset works. Nothing was reset.", true);
        const account = args.account;
        if (account !== undefined && (typeof account !== "number" || !Number.isInteger(account) || account < 1 || account > 5))
          return text("account must be an integer from 1 to 5. Nothing was reset.", true);
        // A launcher that cannot switch accounts would ignore the field and reset on the same one: it must say it can.
        if (account !== undefined && process.env.AGENT_BUS_RESET_ACCOUNT !== "1")
          return text("this launcher cannot move a session to another account: only ab-claude does, from a launcher started on this release. Nothing was reset.", true);
        const response = await fetch(address + "/reset", {
          method: "POST", headers: { authorization: `Bearer ${token}`, "content-type": "application/json" },
          body: JSON.stringify({ name: bus.name, proof, reason: maybe(args, "reason"), ...(account !== undefined ? { account } : {}) }),
          signal: AbortSignal.timeout(10_000),
        }).catch((e) => new Response(String(e), { status: 502 }));
        const armed = await response.text();
        if (!response.ok) return text(`not reset: ${armed}`, true);
        // Committed only once this answer is written to the runtime; an answer
        // never written leaves the reset to expire, and nothing restarts.
        afterReply.set(extra.requestId, () => {
          void fetch(address + "/reset", {
            method: "POST", headers: { authorization: `Bearer ${token}`, "content-type": "application/json" },
            body: JSON.stringify({ commit: armed.trim() }), signal: AbortSignal.timeout(10_000),
          }).then(async (r) => { if (!r.ok) log(`reset: the launcher refused the commit: ${await r.text()}`); },
            (e) => log(`reset: the commit did not reach the launcher: ${e}`));
        });
        return text(`reset accepted: ${bus.name} stops after this answer and starts again in a new conversation under the same name and directory, ${account === undefined ? "on the same account" : `on Claude account ${account}`}. Nothing of this conversation is carried over.`);
      }
      case "ab_tab_title": {
        const address = process.env.AGENT_BUS_CONTROL_ADDR;
        const token = process.env.AGENT_BUS_CONTROL_TOKEN;
        if (!address || !token) return text("the tab label needs an ab-* launcher; this session has none", true);
        const response = await fetch(address + "/label", {
          method: "POST", headers: { authorization: `Bearer ${token}`, "content-type": "application/json" },
          body: JSON.stringify({ label: maybe(args, "label") }), signal: AbortSignal.timeout(5_000),
        }).catch((e) => new Response(String(e), { status: 502 }));
        return text(await response.text(), !response.ok);
      }
      default:
        return text(`unknown tool ${req.params.name}`, true);
    }
  } catch (err) {
    if (err instanceof BadArgs) return text(String(err.message), true);
    const msg = err instanceof BusError ? `bus said ${err.status}${err.kind ? " (" + err.kind + ")" : ""}: ${err.message}` : String(err);
    return text(msg, true);
  }
};

server.setRequestHandler(CallToolRequestSchema, callTool);

// The low-level Server does not enforce the schema it advertises, so a
// missing required argument would otherwise become an empty body on the wire.
// An add's or an edit's fields as given; the daemon judges them, and its
// refusal is the answer.
function scheduleFields(args: Record<string, unknown>): Record<string, unknown> {
  const out: Record<string, unknown> = {};
  for (const k of ["expr", "in", "at", "target", "body", "until", "max_late"]) {
    const v = maybe(args, k);
    if (v !== undefined) out[k] = v;
  }
  if (args.max_runs !== undefined) out.max_runs = args.max_runs;
  if (args.disabled !== undefined) out.disabled = args.disabled;
  return out;
}
function need(args: Record<string, unknown>, key: string): string {
  const v = args[key];
  if (typeof v !== "string" || v.trim() === "") throw new BadArgs(`${key} is required and must be a non-empty string`);
  return v;
}
function maybe(args: Record<string, unknown>, key: string): string | undefined {
  const v = args[key];
  if (v === undefined || v === null || v === "") return undefined;
  if (typeof v !== "string") throw new BadArgs(`${key} must be a string`);
  return v;
}
function optionalNonEmpty(args: Record<string, unknown>, key: string): string | undefined {
  const v = args[key];
  if (v === undefined || v === null) return undefined;
  if (typeof v !== "string" || v.trim() === "") throw new BadArgs(`${key} must be a non-empty string when present`);
  return v;
}
class BadArgs extends Error {}
const ASKS = ["help", "help-config", "help-secret", "help-json", "mcp", "status"];
function askOf(args: Record<string, unknown>): string | undefined {
  const ask = maybe(args, "ask");
  if (ask !== undefined && !ASKS.includes(ask)) throw new BadArgs("ask is help, help-config, help-secret, help-json, mcp or status");
  if (ask !== undefined && maybe(args, "text") !== undefined) throw new BadArgs("an ask carries no text");
  return ask;
}
// ab_call's wait: refused here, before anything is sent, when it is no
// duration, not positive or over the cap. The daemon's reply hold lasts up to
// ten minutes, so the cap is the face's: a call blocks its session.
function callWait(wait: string): number {
  const m = /^(\d+(?:\.\d+)?)(ms|s|m)$/.exec(wait.trim());
  const ms = m ? Number(m[1]) * (m[2] === "ms" ? 1 : m[2] === "s" ? 1000 : 60_000) : NaN;
  if (!(ms > 0) || ms > CALL_MAX_MS) throw new BadArgs(`wait is a duration above 0 and at most ${CALL_MAX}, e.g. 30s or 2m`);
  return ms;
}

// The runtime's own name for this session. The launcher refreshes the session
// file whenever the title changes (docs/06-launchers.md#session-names), so
// re-reading it here is how the face learns a rename it was never told about.
// Without a launcher there is no file, and there is nothing to rename from.
function sessionTitle(): string | undefined {
  const file = process.env.AGENT_BUS_SESSION_FILE;
  if (!file) return undefined;
  let descr: unknown;
  try {
    descr = JSON.parse(readFileSync(file, "utf8")).AGENT_BUS_DESCR;
  } catch {
    return undefined; // the launcher owns this file; a partial write is its business, not an error here
  }
  if (typeof descr !== "string" || descr.trim() === "") return undefined;
  // The launcher appends " #2" to keep labels distinct; the title is what the
  // person typed, and the same disambiguation happens again on the new name.
  const title = descr.replace(/ #[2-9][0-9]*$/, "").trim();
  // Its fallback label when a session has no title of its own is
  // `runtime(dir)` — a placeholder to rename away from, not a title.
  const runtime = process.env.AGENT_BUS_RUNTIME ?? "agent";
  if (title === "" || title.startsWith(`${runtime}(`)) return undefined;
  return title;
}

// The same derivation the launcher uses for a session address
// (docs/01-identity-and-authority.md#names), so a rename here and a restart there agree on
// the canonical automatic name.
function derive(title: string): string {
  return defaultName(
    { ...process.env, AGENT_BUS_RUNTIME: process.env.AGENT_BUS_RUNTIME ?? "agent", AGENT_BUS_CWD: title },
  );
}

function renameHelp(): string {
  return "Rename the session itself first — /rename in the session, or whatever its runtime calls it — then call ab_rename again with no argument. " +
    "Or call ab_rename with a name to register under that instead.";
}

function noReadWaiting(name: string): string { return `no read is waiting on ${name} now`; }

function text(body: string, isError = false) {
  return { content: [{ type: "text" as const, text: body }], ...(isError ? { isError } : {}) };
}

// "30s" / "500ms" / "2m" as seconds, for the deadline of a receipt retry only:
// the first ask is the caller's own spelling, which the daemon parses or
// refuses. Anything this cannot read gets the daemon's cap, which is the most
// a wait the daemon accepted can last.
const MAX_WAIT = 60; // the daemon's cap; asking for more is not an error there
function seconds(s: string): number {
  const m = /^(\d+(?:\.\d+)?)(ms|s|m)$/.exec(s.trim());
  if (!m) return MAX_WAIT;
  const n = Number(m[1]);
  return Math.min(m[2] === "ms" ? n / 1000 : m[2] === "m" ? n * 60 : n, MAX_WAIT);
}

// Push: the session receives instead of polling. Two modes, one loop
// (push.ts); off is the default and everything above still works. Declared
// before the server serves anything, because ab_rename restarts the reader on
// the new inbox and a request may arrive as soon as the transport is up.
let push: Push | undefined;
const alsoStop: (() => void)[] = [];
const stopWith = (f: () => void) => alsoStop.push(f);
// What to do with a delivered message, once per mode. Reading is started again
// after a rename, against the new address; how to deliver never changes.
let deliver: ((e: Envelope) => Promise<void>) | undefined;
// One live session per bus name (docs/06-launchers.md#one-live-session-per-name,
// RD129). When another session holds this name's inbox the face does not carry
// on quietly: every tool says so, until it takes the name over (--take-over),
// becomes a derived name (it is a fork), or the holder goes away.
let refusal: string | undefined;
let takenOver = false; // told to let go: never reads this name again
let forkTried = false, takeoverTried = false; // each once per face, never a loop
let recheck: ReturnType<typeof setInterval> | undefined;
const RECHECK_MS = Number(process.env.AGENT_BUS_PUSH_RECHECK_MS) || 30_000; // set for tests only
// Claude mode reads its inbox only once the client is ready for it: after
// notifications/initialized, and then after a wait. Claude Code's log shows its
// channel listener attached 5 to 14 ms after it sends that notification, and
// it sends nothing when it has. The wait is a margin drawn from that order of
// log lines: not a signal, and not a proven loss. A message stays in the inbox
// until it ends. AGENT_BUS_PUSH_FIRST_READ_MS sets it for tests.
const FIRST_READ_WAIT_MS = 2_000;
const firstReadWait = (v = process.env.AGENT_BUS_PUSH_FIRST_READ_MS): number => {
  const ms = v === undefined || v.trim() === "" ? NaN : Number(v);
  return Number.isFinite(ms) && ms >= 0 ? ms : FIRST_READ_WAIT_MS;
};
let clientReady = mode !== "claude";
let firstRead: ReturnType<typeof setTimeout> | undefined;
let leaving = false; // the client is gone: nothing reads for it any more
// Until this face reads the name. Asked for the session this launcher bound. A fork is another, so it takes nothing over and does let go.
let takeover = process.env.AGENT_BUS_TAKEOVER === "1";
const sessionFile = () => process.env.AGENT_BUS_SESSION_FILE;
// A fork is a session the runtime started from this one under another id, so
// it carries this launcher's session file but is not the session it bound.
// Both ids must differ AND the name must be held: an /mcp reconnect after
// /clear changes the id and must keep its name.
const forked = () => !!process.env.CLAUDE_CODE_SESSION_ID && !!process.env.AGENT_BUS_SESSION_ID
  && process.env.CLAUDE_CODE_SESSION_ID !== process.env.AGENT_BUS_SESSION_ID && !!process.env.AGENT_BUS_CONTROL_ADDR;

async function askLauncherForForkName(): Promise<string | undefined> {
  const id = process.env.CLAUDE_CODE_SESSION_ID!;
  const res = await fetch(`${process.env.AGENT_BUS_CONTROL_ADDR}/fork`, {
    method: "POST", headers: { authorization: `Bearer ${process.env.AGENT_BUS_CONTROL_TOKEN}` }, body: JSON.stringify({ id }),
  });
  if (!res.ok) { log(`fork: the launcher refused a derived name: ${await res.text()}`); return undefined; }
  return (await res.text()).trim();
}

async function becomeFork(): Promise<boolean> {
  const was = bus.name;
  const name = await askLauncherForForkName();
  if (!name) return false;
  // The launcher wrote this fork's credential beside the session file; the
  // parent's file, and so the parent's name, are untouched.
  const own = join(dirname(sessionFile()!), `fork-${process.env.CLAUDE_CODE_SESSION_ID}.json`);
  markFork(own);
  process.env.AGENT_BUS_SESSION_FILE = own;
  loadSessionEnv();
  push = undefined;
  bus = new Bus();
  refusal = undefined;
  log(`fork: ${was} is read by its own session; this fork is ${bus.name}`);
  readInbox(true);
  return true;
}

function refuse(why: string): void {
  const found = holders(sessionFile(), bus.name);
  if (!forkTried && forked()) {
    forkTried = true;
    takeover = false; // also when it gets no name of its own: the held one is its parent's
    becomeFork().then(ok => { if (!ok) setRefusal(why, found); }, e => { log(`fork: ${e}`); setRefusal(why, found); });
    return;
  }
  if (!takeoverTried && takeover && !takenOver) {
    takeoverTried = true;
    const sent = evict(found, sessionFile(), bus.name);
    log(`takeover: asked ${sent.length ? `face pid ${sent.join(", ")}` : "no verified face"} to let go of ${bus.name}`);
    setTimeout(() => readInbox(true), 50); // after the failed loop has ended; the handoff grace covers the old waiter
    return;
  }
  setRefusal(why, found);
}

function setRefusal(why: string, found: ReturnType<typeof holders>): void {
  const who = found.pids.length ? ` (face pid ${found.pids.join(", ")})` : found.unverified ? " (a face of this machine whose pid cannot be checked)" : " (not a face of this machine's launchers, so --take-over cannot reach it)";
  refusal = `${why}${who}. Restart this session with --take-over to take the name, or start a separate session.`;
  log(`push: ${refusal}`);
  recheck ??= setInterval(() => { if (refusal && !takenOver) readInbox(); }, RECHECK_MS);
}

// A message the push consumed and could not deliver, kept for the push that starts next (J60b).
const held: Held = {};
held.transient = transientDelivery;
held.notice = (s) => { void tell(s).catch(() => {}); };

function readInbox(afterRename = false): void {
  if (!clientReady || leaving || !deliver || takenOver || push?.running()) return;
  push = startPush(bus, deliver, log, undefined, afterRename ? RENAME_READER_RETRY_MS : 0, process.env, refuse, () => {
    takeover = false; // it has the name: from here on it can be asked to let go, and does not ask again
    if (refusal) log(`push: ${bus.name} is readable again`);
    refusal = undefined;
  }, held);
}

// An explicit takeover elsewhere asks this face to let go. A face started with
// --take-over ignores it until it reads the name itself, so of two takers one
// keeps it. What its own launcher has written is final for either: the name is
// lost.
const lostName = (): boolean => { try { loadSessionEnv(); } catch { /* the file is gone with the launcher */ } return process.env.AGENT_BUS_LOST === "1"; };
process.on("SIGUSR2", () => { if (lostName() || !takeover) letGo(); });
function letGo(): void {
  if (takenOver) return;
  takenOver = true;
  clearInterval(recheck);
  push?.stop();
  refusal = `${bus.name} was taken over by another session (--take-over); this one no longer receives under that name`;
  log(`push: ${refusal}`);
  void tell(refusal).catch(() => {});
}
// One notice to an idle session that would never call a tool to find out. Only
// claude mode has a channel to put it in.
async function tell(text: string): Promise<void> {
  if (mode !== "claude") return;
  await server.notification({ method: "notifications/claude/channel", params: { content: `agent-bus: ${text}`, meta: { from: "agent-bus" } } });
}

// Every tool uses the launcher's current credential, including MCP clients
// that were started before another client renamed the session.
async function refreshSession(): Promise<void> {
  if (!process.env.AGENT_BUS_SESSION_FILE) return;
  loadSessionEnv();
  if (process.env.AGENT_BUS_LOST === "1") return letGo();
  if (process.env.AGENT_BUS_NAME === bus.name) return;
  const next = new Bus();
  push?.stop();
  await push?.done;
  push = undefined;
  bus = next;
  readInbox(true);
}

// Registering on start is what makes "find each other by name" possible: the
// name is this session's address for as long as it runs. Person mode has no
// session, so it registers nothing: the account is already who it is.
// A name this session has lost is another's: a face that starts after that, as
// an MCP reconnect does, neither registers nor reads it.
if (process.env.AGENT_BUS_LOST === "1") letGo();
else if (!person) {
  const currentRecord = (await bus.ls()).find(r => r.name === bus.name);
  await bus.register({
    name: bus.name,
    kind: "agent",
    descr: currentRecord?.descr ?? process.env.AGENT_BUS_DESCR ?? "",
    allow: withOwnerACL(currentRecord?.allow),
    tags: normalizeTags([...(currentRecord?.tags ?? []), ...runtimeTags(process.env.AGENT_BUS_RUNTIME)]),
  });
}

// A reset is committed only after its answer is written (ab_reset): the
// transport says when a response has gone to the runtime.
const transport = new StdioServerTransport();
const sendResponse = transport.send.bind(transport);
transport.send = async (message: Parameters<typeof sendResponse>[0]) => {
  const id = "id" in message ? message.id : undefined;
  const after = id !== undefined && !("method" in message) ? afterReply.get(id) : undefined;
  if (after) afterReply.delete(id!);
  await sendResponse(message);
  if (after && "result" in message) after();
};
const sayReading = () => { if (push) log(`push mode ${mode} is reading ${bus.name}`); };
server.oninitialized = () => {
  if (clientReady || firstRead) return;
  firstRead = setTimeout(() => { clientReady = true; readInbox(); sayReading(); }, firstReadWait());
};
await server.connect(transport);

// When the client goes away the face has no reader to deliver to. A poll
// left running would keep taking messages nobody will see.
function shutDown(why: string): void {
  leaving = true;
  if (!push?.running() && alsoStop.length === 0) return;
  log(`stopping: ${why}`);
  push?.stop();
  for (const f of alsoStop.splice(0)) {
    try { f(); } catch { /* going away anyway */ }
  }
}
server.onclose = () => { unmark(); shutDown("the client closed the connection"); };
// The SDK's stdio transport does not translate EOF into onclose. A killed
// runtime closes this pipe; its inbox reader must not outlive that runtime.
process.stdin.on("end", () => { unmark(); shutDown("the client exited"); process.exit(0); });
for (const sig of ["SIGINT", "SIGTERM"] as const) process.on(sig, () => { unmark(); shutDown(sig); process.exit(0); });
process.on("exit", () => shutDown("exit"));

if (mode === "claude") {
  // The Claude Code channel contract: one notification, content plus string
  // metadata. The launcher loads it with `--channels plugin:agent-bus@agent-bus-local`
  // and refuses --dangerously-load-development-channels.
  deliver = async (e) => {
    remember(e);
    await server.notification({
      method: "notifications/claude/channel",
      params: {
        // The same rendering the other two push modes use. Handing over the
        // body alone hands over nothing when the message is a receipt: it has
        // none, and the session was shown an empty message with no way to tell
        // an ack from a done (docs/04-messaging.md#receipts).
        content: `Message from agent-bus peer ${label(e.from)}:\n\n${sidecarMessage(e)}`,
        meta: {
          message_id: e.message_id,
          from: ascii(e.from),
          ...(e.topic ? { topic: ascii(e.topic) } : {}),
          ...(e.tag ? { tag: ascii(e.tag) } : {}),
          ...(e.roles?.length ? { roles: e.roles.join(",") } : {}),
          ...(e.receipt ? { receipt: e.receipt } : {}),
          ...(e.re ? { re: ascii(e.re) } : {}),
          ...(e.ask ? { ask: e.ask } : {}),
          at: e.at,
        },
      },
    });
    pushedKept.add(e);
  };
  readInbox();
} else if (mode === "codex") {
  const codex = faceCodex(process.env.AGENT_BUS_CWD ?? process.cwd(), log);
  await codex.start();
  if (!codex.shared) {
    log("codex: AGENT_BUS_CODEX_WS is not set, so this drives its own app-server — it will not reach a session someone is typing in");
  }
  // Once the app-server is gone a delivery can only lose what was taken:
  // stop reading now, and do not start again on a rename.
  codex.onGone(() => { deliver = undefined; push?.stop(); });
  deliver = async (e) => {
    remember(e);
    const how = await codex.deliver(codexMessage(e), e.message_id);
    log(`delivered ${e.message_id} by ${how}`);
  };
  readInbox();
  stopWith(() => codex.stop());
} else if (mode !== "off" && mode !== "") {
  log(`AGENT_BUS_PUSH=${mode} is not a mode; use claude, codex or off`);
}
sayReading();
