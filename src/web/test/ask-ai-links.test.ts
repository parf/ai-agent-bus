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
  const confirm = 'form[action="/record-confirm"]';
  const userForm = 'form[action="/user"]';
  const runnerControl = 'details[data-danger-zone][open] form[action="/runner-control"]';
  const runnerFields = { name: runner, agent };
  const controls: Record<string, { form: string; control: string; fields: Record<string, string> }> = {
    "record.deactivate": { form: 'form[action="/record"]', control: 'button[name="action"][value="deactivate"]', fields: { name } },
    "record.transfer": { form: confirm, control: 'input[name="action"][value="transfer"]', fields: { name } },
    "record.remove": { form: confirm, control: 'input[name="action"][value="delete"]', fields: { name } },
    "user.replace-key": { form: 'form#form-ssh-key[action="/user"]', control: 'textarea[name="ssh_key"]', fields: { name: user } },
    "user.deactivate": { form: userForm, control: 'button[name="action"][value="inactive"]', fields: { name: user } },
    "credential.remove": { form: userForm, control: 'button[name="action"][value="remove-credential"]', fields: { name: orphan } },
    "group.transfer": { form: confirm, control: 'input[name="action"][value="transfer"]', fields: { name: group } },
    "agent.stop": { form: runnerControl, control: 'button[name="verb"][value="stop"]', fields: runnerFields },
    "agent.disable": { form: runnerControl, control: 'button[name="verb"][value="disable"]', fields: runnerFields },
    "instance.delete": { form: 'form[action="/runner-instance"]', control: 'input[name="verb"][value="delete"]', fields: { name: runner, key: `${agent}/work` } },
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
      const expected = controls[id]!;
      type Form = { hasControl: boolean; fields: Record<string, string | null> };
      const forms: Form[] = [];
      let current: Form | undefined;
      await new HTMLRewriter()
        .on(expected.form, { element(form) {
          current = { hasControl: false, fields: {} };
          forms.push(current);
          form.onEndTag(() => { current = undefined; });
        } })
        .on(`${expected.form} ${expected.control}`, { element() {
          if (current) current.hasControl = true;
        } })
        .on(`${expected.form} input[type="hidden"][name]`, { element(input) {
          const field = input.getAttribute("name")!;
          if (current && Object.hasOwn(expected.fields, field)) current.fields[field] = input.getAttribute("value");
        } })
        .transform(response).text();
      const matched = forms.filter(form => form.hasControl);
      expect(matched, `${id} at ${path} must render ${expected.control}`).toHaveLength(1);
      expect(matched[0]!.fields, `${id} at ${path} must submit the requested target`).toEqual(expected.fields);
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
