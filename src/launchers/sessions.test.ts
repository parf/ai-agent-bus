import { expect, test } from "bun:test";
import { existsSync, mkdirSync, mkdtempSync, readFileSync, readdirSync, rmSync, utimesSync, writeFileSync } from "node:fs";
import { join, resolve } from "node:path";
import { Bindings, claudeSessions, claudeStart, resumeByID } from "./sessions.ts";
import { launcherCommand } from "./launcher-under-test.ts";
import { CLIENT_PROTOCOL } from "../mcp/protocol.ts";
import { ASK_AI_LABEL, askAISession } from "../mcp/session-marks.ts";

// J34: two names share one directory and B wrote last. Restarting A must reopen
// A's own transcript by its ID; --continue would reopen B's, the newest.
test("a named Claude session resumes its own transcript, not the directory's newest", async () => {
  const root = resolve(import.meta.dir, "../../tmp");
  mkdirSync(root, { recursive: true });
  const dir = mkdtempSync(join(root, "launcher-sessions-"));
  try {
    const cwd = "/work/Plans", home = join(dir, "claude");
    const projects = join(home, "projects", cwd.replace(/[^a-zA-Z0-9]/g, "-"));
    mkdirSync(projects, { recursive: true });
    const a = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa", b = "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb";
    for (const [id, at] of [[a, 1000], [b, 2000]] as const) {
      const file = join(projects, `${id}.jsonl`);
      writeFileSync(file, "{}\n");
      utimesSync(file, at, at);
    }
    const bindings = new Bindings(join(dir, "state"), "claude");
    bindings.save(a, "#claude/lead2@h", "#claude/lead2@h");
    bindings.save(b, "#claude/w2a@h", "#claude/w2a@h");
    const sessions = await claudeSessions(home, cwd);
    expect(sessions.map(s => s.id)).toEqual([b, a]);   // B is the newest in the directory
    const session = bindings.select(bindings.candidates(sessions, "#claude/lead2@h"));
    expect(session.id).toBe(a);
    expect(claudeStart(session)).toEqual(["--resume", a]);
    // A transcript removed since the listing starts a fresh session under that ID.
    rmSync(join(projects, `${a}.jsonl`));
    expect(claudeStart(session)).toEqual(["--session-id", a]);
    expect(claudeStart({ id: a })).toEqual(["--session-id", a]);
  } finally {
    rmSync(dir, { recursive: true, force: true });
  }
});

// J40: a restart that must not reopen the bound conversation. The default
// still resumes it; --fresh gets a new ID under the same name, leaves the old
// transcript, and the start after that resumes the new one.
test("a fresh start gets a new ID under the same name and later starts resume it", async () => {
  const root = resolve(import.meta.dir, "../../tmp");
  mkdirSync(root, { recursive: true });
  const dir = mkdtempSync(join(root, "launcher-fresh-"));
  try {
    const cwd = "/work/Plans", home = join(dir, "claude"), name = "#claude/w1b@h";
    const projects = join(home, "projects", cwd.replace(/[^a-zA-Z0-9]/g, "-"));
    mkdirSync(projects, { recursive: true });
    const old = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa";
    const oldFile = join(projects, `${old}.jsonl`);
    writeFileSync(oldFile, "{}\n");
    utimesSync(oldFile, 1000, 1000);
    const bindings = new Bindings(join(dir, "state"), "claude");
    bindings.save(old, name, name);
    // The default resumes the bound session.
    const resumed = bindings.select(bindings.candidates(await claudeSessions(home, cwd), name));
    expect(resumed.id).toBe(old);
    expect(claudeStart(resumed)).toEqual(["--resume", old]);
    bindings.unlock(`claude:${old}`);
    // --fresh: a new ID, started as a new session, the old transcript untouched.
    const fresh = bindings.select(bindings.candidates(await claudeSessions(home, cwd), name, true));
    expect(fresh.id).not.toBe(old);
    expect(claudeStart(fresh)).toEqual(["--session-id", fresh.id]);
    expect(existsSync(oldFile)).toBe(true);
    // The runtime writes the new transcript; the launcher binds the name to it.
    writeFileSync(join(projects, `${fresh.id}.jsonl`), "{}\n");
    bindings.save(fresh.id, name, name);
    bindings.close();
    // A plain start now resumes the new session, not the old one.
    const later = bindings.select(bindings.candidates(await claudeSessions(home, cwd), name));
    expect(later.id).toBe(fresh.id);
    expect(claudeStart(later)).toEqual(["--resume", fresh.id]);
    bindings.close();
  } finally {
    rmSync(dir, { recursive: true, force: true });
  }
});

// J185: Ask AI's label marks its sessions; a mark that cannot be read refuses and names its file, for the Ask AI
// check and an ordinary binding read alike, rather than launching by guess.
test("a session mark says whether Ask AI opened the session, and a corrupt one refuses with its file", () => {
  const dir = mkdtempSync(join(resolve(import.meta.dir, "../../tmp"), "launcher-marks-"));
  try {
    const bindings = new Bindings(dir, "codex");
    bindings.save("ask", ASK_AI_LABEL, ASK_AI_LABEL);
    bindings.save("mine", "#codex/mine@h", "#codex/mine@h");
    bindings.save("claude", "#bus/ask-ai-owner@h", "#bus/ask-ai-owner@h");
    expect(["ask", "claude", "mine", "none"].map(id => askAISession(dir, "codex", id))).toEqual([true, true, false, false]);
    writeFileSync(bindings.file("bad"), "{\"name\":");
    expect(() => askAISession(dir, "codex", "bad")).toThrow(`invalid session binding ${bindings.file("bad")}`);
    expect(() => bindings.saved({ id: "bad" })).toThrow(`invalid session binding ${bindings.file("bad")}`);
  } finally { rmSync(dir, { recursive: true, force: true }); }
});

// J263: Ask AI's Claude sessions carry its bus name. An ordinary ab-claude in their folder passes over them, refuses
// one that is asked for, and leaves Ask AI's record alone.
test("ab-claude passes over the sessions Ask AI opened, and refuses one that is asked for", async () => {
  const root = resolve(import.meta.dir, "../../tmp");
  mkdirSync(root, { recursive: true });
  const [ask, mine, broken, twin] = ["a", "b", "c", "d"].map(x => [8, 4, 4, 4, 12].map(n => x.repeat(n)).join("-")) as [string, string, string, string]; // twin: mine, with the title of ask
  const ASK = "#bus/ask-ai-owner@test", theirs = "that session was opened by Ask AI";
  const run = async (transcripts: string[], args: string[], name?: string) => {
    const dir = mkdtempSync(join(root, "launcher-ask-")), cwd = join(dir, "work"), home = join(dir, "claude"), state = join(dir, "state"), calls = join(dir, "calls"), fake = join(dir, "claude-fake");
    let session = "";
    const asked: string[] = [];
    const bus = Bun.serve({ hostname: "127.0.0.1", port: 0, async fetch(req) {
      const path = new URL(req.url).pathname, body = await req.text();
      if (body.includes(ASK)) asked.push(path);
      switch (path) {
        case "/identity": return Response.json({ protocol: CLIENT_PROTOCOL, protocol_min: CLIENT_PROTOCOL });
        case "/status": return Response.json({ you: req.headers.get("x-agent-bus-token") === "session" ? session : "owner@test", realm: "test" });
        case "/ls": return Response.json([{ name: ASK, kind: "agent", readers: 0 }]);
        case "/register": session = JSON.parse(body).name; return new Response(body);
        case "/token": return Response.json({ token: "session" });
      }
      return Response.json({ error: "not in this bus" }, { status: 404 });
    } });
    try {
      const projects = join(home, "projects", cwd.replace(/[^a-zA-Z0-9]/g, "-")), marks = new Bindings(join(state, "agent-bus/sessions"), "claude");
      mkdirSync(cwd);
      mkdirSync(projects, { recursive: true });
      transcripts.forEach((id, i) => {
        writeFileSync(join(projects, `${id}.jsonl`), JSON.stringify({ type: "custom-title", customTitle: id === ask || id === twin ? "asked" : "mine" }) + "\n");
        utimesSync(join(projects, `${id}.jsonl`), 9000 - i, 9000 - i); // the newest first
      });
      marks.save(ask, ASK, ASK);
      writeFileSync(marks.file(broken), "{");
      writeFileSync(fake, `#!/bin/sh\n[ "$1" = plugin ] || echo "$@" >>'${calls}'\n`, { mode: 0o700 });
      const base = Object.fromEntries(Object.entries(process.env).filter(([k]) => !k.startsWith("AGENT_BUS_"))) as Record<string, string>;
      const plugins = join(home, "plugins");
      mkdirSync(plugins);
      writeFileSync(join(plugins, "known_marketplaces.json"), JSON.stringify({ "agent-bus-local": { source: { source: "directory", path: resolve(import.meta.dir, "..") } } }));
      writeFileSync(join(plugins, "installed_plugins.json"), JSON.stringify({ plugins: { "agent-bus@agent-bus-local": [{ scope: "user" }] } }));
      const env = { ...base, HOME: dir, XDG_STATE_HOME: state, CLAUDE_BIN: fake, CLAUDE_CONFIG_DIR: home, AB_TAB_TITLE: "", AGENT_BUS_ADDR: `http://127.0.0.1:${bus.port}`, AB_TEST_BUS: `http://127.0.0.1:${bus.port}`, AGENT_BUS_TOKEN: "caller", ...(name ? { AGENT_BUS_NAME: name } : {}) };
      const proc = Bun.spawn(launcherCommand("claude", ...args), { cwd, env, stdout: "ignore", stderr: "pipe" });
      const timer = setTimeout(() => proc.kill("SIGKILL"), 20_000);
      const said = await new Response(proc.stderr).text(), code = await proc.exited;
      clearTimeout(timer);
      const claude = existsSync(calls) ? readFileSync(calls, "utf8") : "";
      return { took: code ? said.includes(theirs) ? theirs : said : /.*--(resume|session-id) (\S+)/.exec(claude)?.slice(1).join(" ").replace(/^session-id .*/, "new") ?? claude, asked };
    } finally { bus.stop(true); rmSync(dir, { recursive: true, force: true }); }
  };
  const cases: [string[], string[], string, string?][] = [
    [[ask, mine], [], `resume ${mine}`], [[ask, mine], ["-c"], `resume ${mine}`], [[ask, mine], [], `resume ${mine}`, "#claude/new"],
    [[ask], [], "new"], [[ask], ["-c"], "new"], [[ask], [], "new", "#claude/new"],
    [[ask, mine], ["--resume", "asked"], theirs], [[mine, ask], ["-r", ask], theirs], [[ask, mine], ["--resume", "mine"], `resume ${mine}`],
    // Two sessions with one title: Claude gets the ID of the one that was checked and locked (J268).
    [[ask, twin], ["--resume", "asked"], `resume ${twin}`], [[twin, ask], ["--resume", "asked"], `resume ${twin}`], [[ask, twin], ["-c", "--resume", "asked"], `resume ${twin}`],
    [[ask], ["--session-id", ask], theirs], [[], [`--session-id=${ask}`], theirs], [[ask], ["--session-id", mine], "new"],
    // Another session's broken mark is not this start's trouble.
    [[ask, mine, broken], [], `resume ${mine}`],
  ];
  const got = await Promise.all(cases.map(([transcripts, args, , name]) => run(transcripts, args, name)));
  expect(got).toEqual(cases.map(([, , took]) => ({ took, asked: [] })));
  for (const args of [[], ["--session-id", broken]]) expect((await run([broken, mine], args)).took).toContain("invalid session binding");
}, 60_000);

test("a session chosen by title goes to Claude as its ID, and the other arguments stay as they are", () => {
  for (const [given, want] of [
    [["--resume", "a title"], ["--resume", "ID"]], [["-r", "a title"], ["-r", "ID"]], [["--resume=a title"], ["--resume=ID"]], [["-r=a title", "x"], ["-r", "ID", "x"]],
    [["--model", "a title", "--resume", "a title", "a title"], ["--model", "a title", "--resume", "ID", "a title"]],
    [["-r", "one", "--verbose", "--resume=two", "-r"], ["-r", "ID", "--verbose", "--resume=ID", "-r", "ID"]],
    [["--resume=one", "-r", "--verbose"], ["--resume=ID", "-r", "ID", "--verbose"]],
    [["--resumed=x", "--settings", "{}"], ["--resumed=x", "--settings", "{}"]],
  ] as [string[], string[]][]) expect(resumeByID(given, "ID")).toEqual(want);
});

// A start the launcher cannot bind to one session is refused in words, before Claude runs or a name is taken.
test("ab-claude refuses a start it cannot bind to one session, and leaves nothing behind", async () => {
  const root = resolve(import.meta.dir, "../../tmp");
  mkdirSync(root, { recursive: true });
  const dir = mkdtempSync(join(root, "launcher-refusals-"));
  const registered: string[] = [];
  const bus = Bun.serve({ hostname: "127.0.0.1", port: 0, async fetch(req) {
    switch (new URL(req.url).pathname) {
      case "/identity": return Response.json({ protocol: CLIENT_PROTOCOL, protocol_min: CLIENT_PROTOCOL });
      case "/status": return Response.json({ you: "owner@test", realm: "test" });
      case "/ls": return Response.json([]);
      case "/register": { const r: any = await req.json(); registered.push(r.name); return Response.json(r); }
    }
    return Response.json({ error: "not in this bus" }, { status: 404 });
  } });
  const cwd = join(dir, "work"), home = join(dir, "claude"), state = join(dir, "state"), calls = join(dir, "calls"), fake = join(dir, "claude-fake");
  const twins = ["aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa", "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"], open = "cccccccc-cccc-4ccc-8ccc-cccccccccccc";
  const projects = join(home, "projects", cwd.replace(/[^a-zA-Z0-9]/g, "-"));
  mkdirSync(cwd);
  mkdirSync(projects, { recursive: true });
  for (const id of twins) writeFileSync(join(projects, `${id}.jsonl`), JSON.stringify({ type: "custom-title", customTitle: "twin" }) + "\n");
  writeFileSync(join(projects, `${open}.jsonl`), "{}\n");
  writeFileSync(fake, `#!/bin/sh\necho "$@" >>'${calls}'\n`, { mode: 0o700 });
  const sessions = join(state, "agent-bus/sessions");
  const other = new Bindings(sessions, "claude"); // another launcher, live as long as this test
  expect(other.lock(`claude:${open}`)).toBe(true);
  const locks = () => readdirSync(sessions).filter(f => f.includes(".lock"));
  const held = locks();
  const base = Object.fromEntries(Object.entries(process.env).filter(([k]) => !k.startsWith("AGENT_BUS_"))) as Record<string, string>;
  const env = { ...base, HOME: dir, XDG_STATE_HOME: state, CLAUDE_BIN: fake, CLAUDE_CONFIG_DIR: home, AB_TAB_TITLE: "", AGENT_BUS_ADDR: `http://127.0.0.1:${bus.port}`, AB_TEST_BUS: `http://127.0.0.1:${bus.port}`, AGENT_BUS_TOKEN: "caller" };
  const bind = "this session mode cannot be bound by the launcher", together = "--fresh starts a new session; it cannot be combined with a resume selector";
  const cases: [string[], string][] = [
    [["--fresh", "--resume", twins[0]!], together], [["--fresh", "-c"], together], [["--fresh", "--session-id", twins[0]!], together],
    [["--resume"], "give a session ID or name to resume"], [["-r", "--verbose"], "give a session ID or name to resume"],
    [["--resume", "nobody"], "session selector must match exactly one session in this directory"],
    [["--resume", "twin"], "session selector must match exactly one session in this directory"],
    [["--resume", open], "session is already launched"], [["--session-id", open], "session already has a launcher"],
    [["--session-id", "not-an-id"], "invalid session ID"],
    ...["--fork-session", "--from-pr", "--cloud", "--remote-control", "--background", "--bg"].map((a): [string[], string] => [[a], bind]),
    [["--dangerously-load-development-channels", "x"], "development channels are not supported"],
  ];
  try {
    const results = await Promise.all(cases.map(async ([args, text]) => {
      const proc = Bun.spawn(launcherCommand("claude", ...args), { cwd, env, stdout: "ignore", stderr: "pipe" });
      const timer = setTimeout(() => proc.kill("SIGKILL"), 20_000);
      const said = await new Response(proc.stderr).text();
      const code = await proc.exited;
      clearTimeout(timer);
      return { args, code, told: said.includes(text) ? text : said };
    }));
    expect(results).toEqual(cases.map(([args, text]) => ({ args, code: 1, told: text })));
    expect(existsSync(calls) ? readFileSync(calls, "utf8") : "").toBe("");
    expect(registered).toEqual([]);
    expect(locks()).toEqual(held);
  } finally { other.close(); bus.stop(true); rmSync(dir, { recursive: true, force: true }); }
}, 30_000);
