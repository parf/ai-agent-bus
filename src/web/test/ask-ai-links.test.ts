import { expect, test } from "bun:test";
import { ASK_AI_CHANNEL_INSTRUCTIONS, ASK_AI_DESTRUCTIVE } from "../../mcp/ask-ai-instructions.ts";
import { aiOffered, capabilities } from "../capability-list.ts";
import { askAILinkParts } from "../client/ask-ai-links.ts";
import { makeHandler } from "../server.ts";

// Q450: a destructive action is answered with its Web Face page, never made.
test("every destructive capability the admin MCP offers has its face page or a terminal command", () => {
  const destructive = capabilities.filter(c => aiOffered(c) && c.destructive).map(c => c.id);
  expect(ASK_AI_DESTRUCTIVE.map(d => d.id).sort()).toEqual(destructive.sort());
  for (const d of ASK_AI_DESTRUCTIVE) {
    expect(!!d.link !== !!d.command).toBe(true);
    expect(ASK_AI_CHANNEL_INSTRUCTIONS).toContain(d.link ?? d.command!);
  }
  // No face form: the MCP-only mount removal and the token rotation the face never does.
  expect(ASK_AI_DESTRUCTIVE.filter(d => d.command).map(d => d.id)).toEqual(["credential.rotate", "mount.remove"]);
});

test("every mapped page renders the control for its destructive action", async () => {
  const owner = "owner@fixture", name = "jobs@fixture", user = "bob@fixture";
  const orphan = "#orphan@fixture", group = "@ops", runner = "#runner/fixture@fixture", agent = "mail";
  const records = [
    { name, kind: "queue", owner, can_manage: true, can_transfer: true },
    { name: group, kind: "group", owner, can_manage: true, can_transfer: true },
    { name: runner, kind: "agent", owner },
  ];
  const replies = new Map<string, string>();
  const daemon = Bun.serve({
    hostname: "127.0.0.1", port: 0,
    async fetch(req) {
      const url = new URL(req.url);
      if (req.method === "POST" && url.pathname === "/send") {
        const { to, tag, body } = await req.json() as { to: string; tag: string; body: string };
        if (to === runner && body === "status") {
          replies.set(tag, JSON.stringify({ agents: [{ name: "#mail@fixture", key: agent, enabled: true, state: "running" }] }));
        } else if (to === runner && body.startsWith("read ")) {
          replies.set(tag, JSON.stringify({ file: body.slice(5), exists: false, content: "" }));
        } else {
          return new Response("unexpected send", { status: 400 });
        }
        return Response.json({ id: tag });
      }
      if (req.method !== "GET") return new Response("writes forbidden", { status: 405 });
      const tag = url.searchParams.get("tag") ?? "";
      const answers: Record<string, unknown> = {
        "/identity": { host: "fixture" },
        "/status": { you: owner, administrator: true, daemon_owner: true },
        "/ls": records,
        "/inactive": [],
        "/lookup": records.find(record => record.name === url.searchParams.get("name")),
        "/groups": { [group]: [] },
        "/users": [
          { name: user, kind: "user", status: "active", can_edit: true, can_activate: true },
          { name: orphan, kind: "credential", can_remove: true },
        ],
        "/consume": replies.has(tag) ? { from: runner, body: replies.get(tag) } : undefined,
      };
      replies.delete(tag);
      const answer = answers[url.pathname];
      return answer === undefined ? new Response("unexpected path or query", { status: 404 }) : Response.json(answer);
    },
  });
  const transfer = 'form[action="/record-confirm"] input[name="action"][value="transfer"]';
  const runnerControl = 'details[data-danger-zone][open] form[action="/runner-control"] button[name="verb"]';
  const controls: Record<string, string> = {
    "record.deactivate": 'form[action="/record"] button[name="action"][value="deactivate"]',
    "record.transfer": transfer,
    "record.remove": 'form[action="/record-confirm"] input[name="action"][value="delete"]',
    "user.replace-key": 'form#form-ssh-key[action="/user"] textarea[name="ssh_key"]',
    "user.deactivate": 'form[action="/user"] button[name="action"][value="inactive"]',
    "credential.remove": 'form[action="/user"] button[name="action"][value="remove-credential"]',
    "group.transfer": transfer,
    "agent.stop": runnerControl + '[value="stop"]',
    "agent.disable": runnerControl + '[value="disable"]',
    "instance.delete": 'form[action="/runner-instance"] input[name="verb"][value="delete"]',
  };
  try {
    const handle = makeHandler({ daemon: daemon.url.toString(), listen: { hostname: "127.0.0.1", port: 0 }, dev: false });
    const mapped = ASK_AI_DESTRUCTIVE.filter(d => d.link);
    expect(mapped.map(d => d.id).sort()).toEqual(Object.keys(controls).sort());
    for (const { id, link } of mapped) {
      const values: Record<string, string> = { name, user: id === "credential.remove" ? orphan : user, group, runner, agent, instance: "work" };
      const path = link!.replace(/<([a-z]+)>/g, (_, key: string) => encodeURIComponent(values[key]!));
      const response = await handle(new Request(`http://web.fixture${path}`, { headers: { cookie: "agent_bus_session=deadbeef" } }));
      expect(response.status, `${id} at ${path}`).toBe(200);
      let present = false;
      const selector = controls[id]!;
      await new HTMLRewriter().on(selector, { element() { present = true; } }).transform(response).text();
      expect(present, `${id} at ${path} must render ${selector}`).toBe(true);
    }
  } finally {
    daemon.stop(true);
  }
});

test("the panel links exactly the face-relative paths in an answer", () => {
  expect(askAILinkParts("Open /record-danger?name=%23ai%40parf.us. Then confirm.")).toEqual(
    ["Open ", { href: "/record-danger?name=%23ai%40parf.us" }, ". Then confirm."]);
  expect(askAILinkParts("(/runner?name=%23runner%2Fparf&key=echo&danger=open)")).toEqual(
    ["(", { href: "/runner?name=%23runner%2Fparf&key=echo&danger=open" }, ")"]);
  expect(askAILinkParts("See /docs.v2 or (/docs).")).toEqual(["See /docs.v2 or (", { href: "/docs" }, ")."]);
  expect(askAILinkParts("See /docs/a.b and /docs@archive.")).toEqual(["See /docs/a.b and /docs@archive."]);
  for (const text of ["https://evil.example/record-danger?name=x", "//evil.example/x", "javascript:alert(1)", "a/b?c", "see agent-bus/ls"])
    expect(askAILinkParts(text).every(p => typeof p === "string")).toBe(true);
  for (const d of ASK_AI_DESTRUCTIVE.filter(d => d.link)) {
    const filled = d.link!.replace(/<[a-z]+>/g, "x");
    expect(askAILinkParts(`go to ${filled}`)).toEqual(["go to ", { href: filled }]);
  }
});
