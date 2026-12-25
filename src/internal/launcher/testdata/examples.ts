// What a Go ab-claude must decide exactly as today's launcher does: its own
// flags, the account, which session a start resumes, the arguments Claude gets,
// and the words of each refusal. Whole starts come from the running launcher,
// with a stand-in for Claude and for the bus; the rest from its own functions.
// The package's tests read the result from examples.json, and fail when this
// writes something else. After changing one of these decisions, in src/:
//   bun internal/launcher/testdata/examples.ts --write
import { chmodSync, existsSync, mkdirSync, mkdtempSync, readFileSync, realpathSync, rmSync, utimesSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { fileURLToPath } from "node:url";
import { withLaunchSettings } from "../../../launchers/claude-launch.ts";
import { automaticBase, forkBase } from "../../../launchers/identity.ts";
import { descriptionOption } from "../../../launchers/description.ts";
import { restartOption, withoutPrompt } from "../../../launchers/restart.ts";
import { Bindings, claudeSessions, claudeStart, numberedName } from "../../../launchers/sessions.ts";
import { tagOption } from "../../../launchers/tags.ts";
import { accountOf } from "../../../launchers/terminal.ts";
import { CLIENT_PROTOCOL } from "../../../mcp/protocol.ts";

const FILE = fileURLToPath(new URL("examples.json", import.meta.url));
const LAUNCHER = fileURLToPath(new URL("../../../launchers/launcher.ts", import.meta.url));
const dir = realpathSync(mkdtempSync(join(tmpdir(), "ab-launcher-examples-")));

const attempt = <T>(f: () => T): T | { error: string } => {
  try { return f(); } catch (e) { return { error: (e as Error).message }; }
};
// What the parser says about broken text is its own; the words around it are ours.
const markError = (error: string, marks: string) => error.replace(marks, "<marks>").replace(/^(invalid session binding [^:]+: )(?!name and base).*(; remove it to continue)$/s, "$1<parser>$2");
const id = (letter: string) => [8, 4, 4, 4, 12].map(n => letter.repeat(n)).join("-");
const [A, B, C, D, E] = ["a", "b", "c", "d", "e"].map(id) as [string, string, string, string, string];

// ── The launcher's own flags ────────────────────────────────────────────────
const flags = [
  [], ["--tag", "b,A", "x"], ["--tag=a", "--tag", "c,b", "--tag=a"], ["--tag", ""], ["--tag="], ["--tag", "a", "--tag", ""],
  ["--tag=", "--tag=a"], ["--tag"], ["--tag", "--verbose"], ["--tag", "-x"], ["--tag=--x"], ["--tag", "a,,b"], ["--tag", " "], ["--tag=a, b"],
  ["--tag", "ä"], ["--tag", "no-tags"], ["--tag", "a b"], ["--", "--tag", "a"], ["--tag", "a", "--", "--tag", "b"],
].map(args => ({ given: args, ...attempt(() => tagOption(args)) }));
const descriptions = [
  [], ["--descr", " fix it "], ["--descr=fix it", "x"], ["--descr="], ["--descr", ""], ["--descr"], ["--descr", "--fresh"], ["--descr", "-x"],
  ["--descr=--x"], ["--descr", "a", "--descr=b"], ["--", "--descr"], ["--descr", "a", "--", "--descr", "b"],
].map(args => ({ given: args, ...attempt(() => descriptionOption(args)) }));
const restarts = [
  [], ["--restart"], ["--restart", "10"], ["--restart=10", "x"], ["--restart=2m"], ["--restart=0"], ["--restart="], ["--restart=1.5"], ["--restart=2h"],
  ["--restart=01"], ["--restart=-1"], ["--restart=2147483"], ["--restart=2147484"], ["--restart=35791m"], ["--restart=35792m"], ["--restart=99999999999999999999999"],
  ["--restart", "--restart=5"], ["--", "--restart"], ["--restart=5", "--", "--restart=x"],
].map(args => ({ given: args, ...attempt(() => restartOption(args)) }));

// ── A later start's arguments, without the prompt: each option that the launcher knows, and one it does not
const known = readFileSync(new URL("../../../launchers/restart.ts", import.meta.url), "utf8").match(/^  claude: \{$.*?^  \},$/ms)![0].match(/(?<=")-[^"]+/g)!;
const prompts = [
  ...[...known, "--future"].flatMap(name => [[name, "a", "b", "--verbose", "c"], [name, "--verbose"]]),
  ["a", "--model", "opus", "b", "-", "", "--model", "--", "--model", "c"], ["--", "a"], ["-x=a", "b"], [],
].map(args => { // what goes in, and what comes out or the refusal, in one line
  const got = attempt(() => withoutPrompt("claude", args));
  return JSON.stringify("error" in got ? [args, null, got.error] : [args, got, ""]);
});

// ── Transcripts: a project's folder, their order and their titles ───────────
const home = join(dir, "listing");
const title = (customTitle: unknown, more = {}) => JSON.stringify({ type: "custom-title", customTitle, ...more }) + "\n";
const long = JSON.stringify({ type: "user", text: "x".repeat(200_000) }) + "\n";
const contents: [string, string][] = [
  ["none", ""], ["one", title("first")], ["the last wins", title("first") + "{}\n" + title("sécond 😀")], ["after a long line", long + title("late") + long],
  ["unfinished", title("whole") + title("half").slice(0, -1)], ["only an unfinished one", title("half").slice(0, -1)],
  ["not a string", title("kept") + title(7) + title(null)], ["another type", title("kept") + title("no", { type: "custom-title-x" })],
  ["broken", title("kept") + '{"type":"custom-title","customTitle":"no"\n'], ["another case", title("kept") + '{"Type":"custom-title","CustomTitle":"no"}\n'],
  ["named in text", title("kept") + JSON.stringify({ type: "user", text: '"custom-title"', customTitle: "no" }) + "\n"],
  ["a value of another field", title("kept") + JSON.stringify({ type: "user", tag: "custom-title", customTitle: "no" }) + "\n"],
  ["an array", title("kept") + '["custom-title"]\n'], ["CRLF", title("windows").replace("\n", "\r\n")], ["empty", title("kept") + title("")],
];
const folders = [];
for (const cwd of ["/work/Plans", "/work/a.b_c-d e", "/work/é", "/work/😀x", "/"]) {
  // The reader finds this folder only when it spells it as the launcher does.
  const folder = cwd.replace(/[^a-zA-Z0-9]/g, "-"), path = join(home, "projects", folder);
  mkdirSync(path, { recursive: true });
  writeFileSync(join(path, `${A}.jsonl`), "");
  folders.push({ cwd, folder, found: (await claudeSessions(home, cwd)).length });
}
const titles = [];
for (const [what, text] of contents) {
  const cwd = "/titles/" + what, path = join(home, "projects", cwd.replace(/[^a-zA-Z0-9]/g, "-"));
  mkdirSync(path, { recursive: true });
  writeFileSync(join(path, `${A}.jsonl`), text);
  // The long lines are built again by the test.
  titles.push({ what, text: text.replaceAll(long, "<long>\n"), title: (await claudeSessions(home, cwd))[0]!.name ?? "" });
}

// ── A session's binding ─────────────────────────────────────────────────────
const state = join(dir, "marks"), marks = new Bindings(state, "claude");
marks.save(A, "#claude/é<&>@h", "#claude/base@h");
const written = { file: marks.file(A).slice(state.length + 1), text: readFileSync(marks.file(A), "utf8") };
const bindings = ['{"name":"n","base":"b"}', '{"base":"b","name":"n"}\n', "", "{", '{"name":"n","base":"b"} x', "null", "7", '"n"', "[]", "{}", '{"name":"n"}', '{"name":"","base":"b"}',
  '{"name":"n","base":""}', '{"name":1,"base":"b"}', '{"Name":"n","base":"b"}', '{"name":"n","base":"b","more":1}'].map(text => {
  writeFileSync(marks.file(B), text);
  const read = attempt(() => marks.saved({ id: B }));
  const error = read && "error" in read ? markError(read.error, state) : undefined;
  return { text, ...(error === undefined ? { saved: read } : { error }) };
});
writeFileSync(marks.file(B), '{"name":"n","base":"b"}');
const explicit = ["", "n", "b", "other"].map(name => ({ name, ...attempt(() => ({ saved: marks.saved({ id: B }, name) })) }));

// ── Automatic names: from a title or a folder, in a realm, and of a session bound under one ─────────────
const x = (n: number) => "x".repeat(n);
const named = [
  ["/work/Billing"], ["Fix the bill, v2.1 (now)"], ["/"], ["…"], ["-._a_.-"], ["a\tb\nc\x7fd"], ["my_app"], ["Übergrößen & Cafés"], ["ﬁnance №5 ½ ㎏ １２３"], ["e\u0301\u0323\u0328 a\u0323\u0301"], ["ﷺ x"], ["日本 a"], ["𝒜𝓑 ①② 🄰"], ["\u{1ccd6}\ua7f1\u209f"], ["K Å"],
  [x(80)], ["/a/" + x(55)], ["/a/" + x(56)], [x(20) + "-/" + x(55)], ["Billing", "mine"], ["Billing", "Team_"], ["Billing", "Ünit é"], ["Billing", x(53)], ["Billing", x(54)], ["Billing", x(55)], ["Billing", x(56)], ["Billing", x(70)], ["Billing", "…"],
  ...["#claude/billing@old.test", "#claude/billing", "#claude/billing@team_", "#claude/billing@a..b", "#claude/billing@", "#claude/billing@a@b", "#codex/billing@old.test", "billing@old.test"].map(base => ["Billing", "", base]),
  ["Invoices", "", "#claude/billing@old.test"], ["Billing", "mine", "#claude/billing@old.test"], [x(70), "", `#claude/${x(37)}@${x(18)}`], [x(70), "", `#claude/${x(36)}@${x(18)}`],
  ["x", "", `#claude/x@${x(54)}`], ["x", "", `#claude/x@${x(55)}`],
] as [string, string?, string?][];
const names = await Promise.all(named.map(async ([where, realm = "", base = ""]) =>
  ({ where, realm, base, name: await automaticBase(undefined as any, realm ? { AGENT_BUS_REALM: realm } : {}, "claude", where, base ? { name: "#claude/other", base } : undefined) })));
const parts = ["#claude/ab", "#claude/ab@parf.us", "#claude/a@b@parf.us", `#claude/${x(56)}`, `#claude/${x(55)}`, `#claude/${x(48)}@parf.us`]
  .map(base => ({ base, numbered: [1, 2, 10].map(n => numberedName(base, n)), fork: forkBase(base) }));

// ── The one --settings; a file is named by its text, which the test writes again ──────────────────
const texts = ['{"model":"opus","hooks":{"Stop":[1],"Mine":[2]}}', "[1]", "null", "7", "{ broken", "", '{"hooks":null}', '{"hooks":[]}', '\n {"enableAllProjectMcpServers":false}\n'];
const inFile = (i: number) => join(dir, `settings-${i}.json`);
texts.forEach((text, i) => writeFileSync(inFile(i), text));
const settings = [
  [], ["-n", "x"], ["--settings", '{"enableAllProjectMcpServers":false,"theme":"dark"}', "-c"], ['--settings={"theme":"dark"}', "-c"], ["--settings", ' {"a":1e3,"b":12345678901234567890,"c":"<&>é"}'],
  ["--settings", '{"a":1,"b":{"x":1}}', "y", '--settings={"b":{"y":2}}', "--settings", '{"a":null}'], ...texts.map((_, i) => ["--settings", inFile(i)]), [`--settings=${inFile(0)}`, "--settings", '{"model":"x"}'],
  ["--settings", '{"hooks":{"Stop":[{"a":1}],"Other":"no","Gone":null}}', "--settings", inFile(0)], ["--settings", inFile(0), "--settings", '{"hooks":{"Stop":7,"Mine":[3,4]}}'], ["--settings", inFile(0), "--settings", '{"theme":"x"}'],
  ["--settings", '{"hooks":{"Stop":7}}'], ["--settings", '{"hooks":3}'], ["--settings", '{"hooks":""}'], ["--settings", '{"Hooks":3}'], ["-c", "--settings"], ["--settings", "-c"], ["--settings="], ["--settings", "/no/such/file.json"], ["--settings", "{ broken"], ["--settingsx", "{}"],
].map(args => {
  const got = attempt(() => withLaunchSettings(args)), named = args.map(a => a.replace(dir, "<dir>"));
  return "error" in got ? { args: named, error: got.error.replace(/(readable JSON file: ).*/s, "$1<reason>") } : { args: named, rest: got.slice(0, -2), settings: JSON.parse(got.at(-1)!) };
});

// ── Whole starts ────────────────────────────────────────────────────────────
type Start = { what: string; args: string[]; name?: string; config?: string; askAI?: true; env?: Record<string, string> };
type Room = { what: string; transcripts: { id: string; title?: string; at: number; bound?: { name: string; base: string }; mark?: string }[]; starts: Start[] };
const bound = (name: string, base = name) => ({ name, base });
const ASK = "#bus/ask-ai-owner@test";
const plain = (args: string[], name?: string): Start => ({ what: args.join(" ") || "no arguments", args, ...(name ? { name } : {}) });
// The start that Ask AI's runner makes.
const asking = (args: string[], name = ASK): Start => ({ ...plain(args, name), askAI: true });
const rooms: Room[] = [
  { what: "an empty directory", transcripts: [], starts: [
    plain([]), plain(["-c"]), plain(["--fresh", "say hi"]), plain(["--resume", "x"]), plain(["--session-id", D]), plain(["--session-id", D.toUpperCase()]), plain([`--session-id=${D}`]),
    plain(["--session-id", "x"]), plain(["--session-id"]), plain(["--session-id="]), plain(["--session-id", "--verbose"]),
    ...["--permission-mode plan x", "--permission-mode=plan x", "--enable-auto-mode x", "--permission-mode", "-- --permission-mode plan", "--fresh --take-over x", "-- --fresh --take-over --tag a",
      "--", "x -- y -- z", "--fresh -- --fresh", "--verbose -- -c", "-- --resume x", "-- --session-id x", "-- --bg", "-- --dangerously-load-development-channels", "-- --permission-mode=plan --enable-auto-mode",
      // Claude's own commands: today they get the options of a session too.
      "mcp list", "mcp add x -- npx foo",
      "--tag a --descr b --restart=5 x", "--tag no-tags", "-n mine", "--name=mine x", "--model opus --verbose"].map(line => plain(line.split(" "))),
    ...["--fork-session", "--from-pr", "--from-pr=7", "--cloud", "--remote-control", "--background", "--bg", "--dangerously-load-development-channels", "--dangerously-load-development-channels=x"].map(a => plain([a])),
    ...["-r", "--resume", "-c", "--continue", "--session-id", "--resume=x"].map(a => plain(["--fresh", a])),
    plain(["--bg", "--resume"]), plain(["--resume", "--session-id", "x"]),
  ] },
  { what: "nothing bound", transcripts: [{ id: A, at: 1000, title: "twin" }, { id: B, at: 3000, title: "one" }, { id: C, at: 2000, title: "twin" }], starts: [
    plain([]), plain(["x"]), plain(["-c", "x"]), plain(["--continue"]), plain(["--continue=x"]), plain([], "#claude/new"), plain(["--fresh"]), plain(["--fresh"], "#claude/new"),
    plain(["--resume", A]), plain(["-r", "one", "x"]), plain(["--resume=one"]), plain(["--resume", "twin"]), plain(["--resume", "nobody"]), plain(["--resume", A.toUpperCase()]),
    plain(["-r"]), plain(["--resume", "--verbose"]), plain(["--resume="]), plain(["-c", "--resume", A]), plain(["--session-id", D]), plain(["--session-id", A]),
    plain(["--", "-c"]), plain(["--resume", "one", "--", "--resume", "twin"]), plain(["-c", "--", "--continue"]),
    plain(["-r=one"]), plain(["-c", "--resume", "one"]), plain(["--model", "one", "-r", "one", "one"]), plain(["-r", "one", "--verbose", "--resume=twin", "-r"]), plain(["--resume=one", "-r", "--verbose"]), plain(["--session-id", D, "--resume", "one"]),
  ] },
  { what: "bound sessions", transcripts: [{ id: A, at: 1000, bound: bound("#claude/a") }, { id: B, at: 4000, bound: bound("#claude/b.2", "#claude/b") }, { id: C, at: 3000 }, { id: D, at: 2000, bound: bound("#claude/a") }], starts: [
    plain([], "#claude/a"), plain([], "#claude/b"), plain([], "#claude/b.2"), plain([], "#claude/new"), plain(["-c"], "#claude/a"), plain(["--fresh"], "#claude/a"),
    plain(["--resume", A], "#claude/a"), plain(["--resume", B], "#claude/a"),
    // Capitals and spaces around the name.
    plain([], " #Claude/A "), plain([], " "), plain(["--resume", A], "#CLAUDE/A"), plain(["--resume", B], " #Claude/A"),
  ] },
  { what: "marks that make no sense", transcripts: [{ id: A, at: 4000, mark: "{" }, { id: B, at: 3000, bound: bound("#claude/b") }, { id: C, at: 2000, mark: '{"name":"n"}' }, { id: E, at: 1000, mark: "" }], starts: [
    plain([]), plain(["-c", "x"]), plain([], "#claude/b"), plain([], "#claude/new"), plain(["--resume", A]), plain(["--resume", A], "#claude/b"), plain(["--resume", B]), plain(["--resume", B], "#claude/b"),
    plain(["--resume", C]), plain(["--session-id", A]), plain(["--session-id", D], "#claude/b"), plain(["--fresh"]), plain(["--fresh"], "#claude/b"), plain(["--resume", E]),
    // Refused after the session is chosen, before its mark is read.
    ...[[], ["--resume", "nobody"], ["--resume", A], ["--resume", B], ["--session-id", A], ["-c"]].flatMap(args => ["", "#claude/b", "#claude/new"].map(name => plain([...args, "--dangerously-load-development-channels"], name))),
  ] },
  { what: "sessions Ask AI opened", transcripts: [{ id: A, at: 5000, title: "asked", bound: bound(ASK) }, { id: B, at: 4000, title: "mine" }, { id: C, at: 3000, title: "both", bound: bound(ASK) }, { id: D, at: 2000, title: "both", bound: bound("#claude/d") },
    { id: E, at: 1000, mark: "{" }], starts: [
    plain([]), plain(["-c"]), plain([], "#claude/d"), plain(["--fresh"]), plain(["--resume", "asked"]), plain(["-r", A]), plain(["-c", "--resume", A]), plain([`--resume=${A}`], "#claude/d"),
    plain(["--resume", "mine"]), plain(["--resume", "both"]), plain(["--resume", C]), plain(["--resume", D]), plain(["--resume", "nobody"]), plain(["--session-id", A]), plain([`--session-id=${A}`]),
    plain(["--session-id", B]), plain(["--session-id", E]), plain(["--session-id", A, "--resume", B]), plain(["--resume", A, "--dangerously-load-development-channels"]), plain(["--session-id", A, "--dangerously-load-development-channels"]),
  ] },
  { what: "only sessions Ask AI opened", transcripts: [{ id: A, at: 1000, bound: bound(ASK) }], starts: [plain([]), plain(["-c"]), plain([], "#claude/new"), plain(["--fresh"]), plain(["--resume", A]), plain(["--session-id", B])] },
  { what: "Ask AI's own start", transcripts: [{ id: A, at: 5000, title: "asked", bound: bound(ASK) }, { id: B, at: 4000 }, { id: C, at: 3000, mark: "{" }, { id: D, at: 2000, bound: bound("#claude/d") }], starts: [
    asking(["--session-id", A]), asking([`--session-id=${A}`, "--verbose"]), asking(["--session-id", B]), asking(["--session-id", C]), asking(["--session-id", D]), asking(["--session-id", E]),
    asking(["--session-id", A, "--permission-mode", "plan", "--enable-auto-mode"]), asking(["--session-id", A, "--resume", "asked"]), asking(["--session-id", A, "--", "-c"]),
    asking([]), asking(["-c"]), asking(["--resume", A]), asking(["--session-id"]), asking(["--session-id="]), asking(["--session-id", "x"]), asking(["--bg"]), asking(["--session-id", A, "--bg"]),
    asking(["--fresh"]), asking(["--fresh", "--resume", A]), asking(["--fresh", "--session-id", A]), asking(["--", "--session-id", A]), asking(["--session-id", A, "--dangerously-load-development-channels"]),
    // Without its bus name.
    asking(["--session-id", A], ""), asking(["--session-id", A], " "), asking(["--session-id", E], ""), asking([], ""), asking(["--fresh", "--session-id", A], ""), asking(["--session-id", A, "--bg"], ""),
    asking(["--session-id", "x"], ""), asking(["--session-id", A, "--resume"], ""), asking(["--session-id", C], ""), asking(["--session-id", A, "--dangerously-load-development-channels"], ""),
    plain(["--session-id", A], ASK), plain(["--session-id", A]),
  ] },
];
const numbers = ["", "/h/.claude", "/h/.claude1", "/h/.claude2", "/h/.claude5//", "/h/.claude6", "/h/.claude22", "/h/x.claude2", "/h/.claude2/x", "/"].map(config => ({ config, number: accountOf({ CLAUDE_CONFIG_DIR: config }) }));
// What Claude gets of an environment. The session's own bus settings are not decided here, so none of those is watched.
const WATCHED = ["CLAUDE_CODE_DISABLE_FEEDBACK_SURVEY", "DISABLE_COST_WARNINGS", "CLAUDE_CODE_AUTO_CONNECT_IDE", "CLAUDE_CODE_IDE_SKIP_AUTO_INSTALL", "CLAUDE_CODE_ENABLE_CFC", "AB_TAB_TITLE", "AB_TAB_TITLES", "AGENT_BUS_", "AGENT_BUS_MINE", "AGENT_BUSY", "MY_AGENT_BUS_X"];
const others = { AB_TAB_TITLE: "t", AB_TAB_TITLES: "kept", AGENT_BUS_: "x", AGENT_BUS_MINE: "x", AGENT_BUSY: "kept", MY_AGENT_BUS_X: "kept" };
const own = { CLAUDE_CODE_DISABLE_FEEDBACK_SURVEY: "0", DISABLE_COST_WARNINGS: "", CLAUDE_CODE_AUTO_CONNECT_IDE: "true", CLAUDE_CODE_IDE_SKIP_AUTO_INSTALL: "0", CLAUDE_CODE_ENABLE_CFC: "1" };
const surroundings: Start[] = [[[], others], [[], own], [["--chrome"], others], [["--no-chrome"], others], [["--chrome=x"], others], [["--", "--chrome"], others]].map(([args, env]) => ({ what: (args as string[]).join(" "), args: args as string[], env: env as Record<string, string> }));
// Each account flag beside the home it finds.
const accounts: Start[] = [["", "-2"], ["", "-5"], ["", ""], ["/set", "-3"], ["/set//", "-4"], ["/set", ""], ["/.claude4", ""], ["/.claude4/", ""], ["/.claude4", "-2"], ["/.claude7", ""], ["", "-2 -2 x"],
  ["", "-2 -3"], ["", "-1"], ["", "-6"], ["", "-- -2"], ["", "-3 -- -2"], ["", "-n -2"]].map(([config, line]) => ({ what: `${line || "no flag"} beside ${config || "the default home"}`, args: line ? line!.split(" ") : [], ...(config ? { config } : {}) }));

const fake = join(dir, "claude");
writeFileSync(fake, `#!${process.execPath}
import { mkdirSync, writeFileSync } from "node:fs";
const args = process.argv.slice(2), config = process.env.CLAUDE_CONFIG_DIR;
if (args[0] === "plugin") {
  const plugins = (config || process.env.HOME + "/.claude") + "/plugins";
  mkdirSync(plugins, { recursive: true });
  if (args[1] === "marketplace") writeFileSync(plugins + "/known_marketplaces.json", JSON.stringify({ "agent-bus-local": { source: { source: "directory", path: args[3] } } }));
  else writeFileSync(plugins + "/installed_plugins.json", JSON.stringify({ plugins: { "agent-bus@agent-bus-local": [{ scope: "user" }] } }));
} else writeFileSync(process.env.HOME + "/started", JSON.stringify({ args, config: config ?? "", env: process.env }));
`);
chmodSync(fake, 0o700);
const UUID = /[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}/gi;
let made = 0;
async function run(start: Start, transcripts: Room["transcripts"] = []) {
  const HOME = join(dir, `h${++made}`), cwd = join(HOME, "work"), XDG_STATE_HOME = join(HOME, "state");
  mkdirSync(cwd, { recursive: true });
  const projects = join(HOME, ".claude/projects", cwd.replace(/[^a-zA-Z0-9]/g, "-"));
  mkdirSync(projects, { recursive: true });
  const marks = join(XDG_STATE_HOME, "agent-bus/sessions"), saved = new Bindings(marks, "claude");
  for (const t of transcripts) {
    writeFileSync(join(projects, `${t.id}.jsonl`), t.title ? title(t.title) : "{}\n");
    utimesSync(join(projects, `${t.id}.jsonl`), t.at, t.at);
    if (t.bound) saved.save(t.id, t.bound.name, t.bound.base);
    if (t.mark !== undefined) writeFileSync(saved.file(t.id), t.mark);
  }
  let session = "";
  const bus = Bun.serve({ hostname: "127.0.0.1", port: 0, async fetch(req) {
    switch (new URL(req.url).pathname) {
      case "/identity": return Response.json({ protocol: CLIENT_PROTOCOL, protocol_min: CLIENT_PROTOCOL });
      case "/status": return Response.json({ you: req.headers.get("x-agent-bus-token") === "session" ? session : "owner@test", realm: "test" });
      case "/ls": return Response.json([]);
      case "/register": { const record = await req.json() as { name: string }; session = record.name; return Response.json(record); }
      case "/token": return Response.json({ token: "session" });
    }
    return Response.json({ error: "not in this bus" }, { status: 404 });
  } });
  const proc = Bun.spawn([process.execPath, "--no-install", LAUNCHER, "claude", ...start.args], { cwd, stdin: "ignore", stdout: "ignore", stderr: "pipe", env: {
    PATH: process.env.PATH!, HOME, XDG_STATE_HOME, XDG_RUNTIME_DIR: join(HOME, "run"), TMPDIR: dir, CLAUDE_BIN: fake, NO_COLOR: "1", AGENT_BUS_ADDR: `http://127.0.0.1:${bus.port}`, AGENT_BUS_TOKEN: "caller",
    ...(start.name ? { AGENT_BUS_NAME: start.name } : {}), ...(start.config ? { CLAUDE_CONFIG_DIR: HOME + start.config } : {}), ...start.env,
    // Nobody listens there: the stand-in for Claude starts no face.
    ...(start.askAI ? { AGENT_BUS_ASK_AI_BRIDGE: join(HOME, "bridge.sock"), ASK_AI_CLI: "/nowhere/agent-bus" } : {}),
  } });
  const timer = setTimeout(() => proc.kill("SIGKILL"), 60_000);
  const said = await new Response(proc.stderr).text();
  const code = await proc.exited;
  clearTimeout(timer);
  bus.stop(true);
  const started = join(HOME, "started");
  if (!existsSync(started)) {
    if (code !== 1) throw new Error(`${start.what}: ${code} ${said}`);
    return { ...start, error: markError(said.trim().split("\n").at(-1)!.replace(/^agent-bus: /, ""), marks) };
  }
  const got = JSON.parse(readFileSync(started, "utf8")) as { args: string[]; config: string; env: Record<string, string> };
  if (start.env) return { ...start, opening: got.args.slice(0, 4), given: Object.fromEntries(WATCHED.flatMap(name => got.env[name] === undefined ? [] : [[name, got.env[name]]])) };
  // The tools and the channel come first and are the same for all ordinary starts; Ask AI's has its own rules between them; the settings and a new session's ID are not decided here.
  const known = [...start.args.join(" ").matchAll(UUID), ...transcripts.map(t => [t.id])].map(m => m[0]);
  const claude = got.args.slice(start.askAI ? got.args.indexOf("--channels") + 2 : 4).map(a => a.startsWith('{"enableAll') ? "<settings>" : a.replace(UUID, id => known.includes(id) ? id : "<new>"));
  return { ...start, claude, home: got.config.replace(HOME, "~") };
}
// A few at a time: every start is a whole launcher.
async function all<T, R>(list: T[], one: (item: T) => Promise<R>): Promise<R[]> {
  const out: R[] = [];
  let next = 0;
  await Promise.all(Array.from({ length: 6 }, async () => { while (next < list.length) { const i = next++; out[i] = await one(list[i]!); } }));
  return out;
}
try {
  const starts = [];
  for (const room of rooms) starts.push({ ...room, starts: await all(room.starts, start => run(start, room.transcripts)) });
  const environments = await all(surroundings, start => run(start));
  const text = JSON.stringify({ flags, descriptions, restarts, prompts, folders, titles, written, bindings, explicit, names, parts, texts, settings, environments, rooms: starts, numbers, accounts: await all(accounts, start => run(start)) }, null, 1) + "\n";
  if (process.argv[2] === "--write") writeFileSync(FILE, text);
  else process.stdout.write(text);
} finally { rmSync(dir, { recursive: true, force: true }); }
