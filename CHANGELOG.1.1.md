# Changelog 1.1

📌 **TL;DR:** Changes on the stable 1.1 line, newest first.
The 1.0 line is in [changelog 1.0](Plans/changelogs/CHANGELOG.1.0.md#changelog-10).

## 1.1.44 — 2026-12-26

- ab-codex starts the new launcher by default on Linux, as the other three do; AB_LAUNCHER=old starts the one before.
- A program with a client library works again in the shell of an ab-claude or ab-agy session: the session's token is in its environment.
- The launchers start without a bus and without HOME, use their own agent-bus when the one on PATH is missing or too old, take --restart with any option, and start Codex 0.151 to 0.153 with a warning.
- npm packages for macOS are for Apple silicon only. On an Intel Mac do not update npm: every command then names 1.1.15, the last version there, and how to bring it back.

## 1.1.43 — 2026-12-26

- ab-opencode and ab-codex wait for a slow server at the start as long as before, and say after five seconds that they wait.
- ab-codex shows ❓ in the tab for a question that the model asks while it goes on working.
- A rename, a reset and the end of a session no longer wait for a runtime that hangs.
- On a computer with very many connections, messages to agy, OpenCode and Codex no longer come late.
- install.sh refuses an Intel Mac before it downloads anything: AgentBus for macOS is made for Apple silicon.

## 1.1.42 — 2026-12-26

- ab-agy starts the launcher inside agent-bus on Linux.
- A session that ends says goodbye to the bus also when calls were kept open at a rename.
- Folder names on a Mac are written as the disk spells them.

## 1.1.41 — 2026-12-26

- A message that a quit cuts off in ab-agy goes to the next session of its name, and the line on the screen says so.
- The new launchers reach the bus, a card and a Service through the person's proxy and by their own certificates.
- A call still open at a rename is answered, or ended with a reason.
- A lock wait or ttl over the limit is refused with the limit named.
- ab-codex brings bus tools that were killed back.
- ab-opencode starts the launcher inside agent-bus on Linux.

## 1.1.40 — 2026-12-26

#nc-talk read says when the last 500 entries of a conversation hold no message from a person.

## 1.1.39 — 2026-12-26

What a session of ab-codex, ab-opencode or ab-agy still holds when its window is closed or it is ended goes to the next session of its name. ab-claude starts the launcher inside agent-bus on Linux.

## 1.1.38 — 2026-12-25

- In the new `ab-codex`, the bus tools also work in a helper that Codex starts and in a conversation after `/fork`.
- In the new `ab-opencode`, the tab keeps its title after a reset.

## 1.1.37 — 2026-12-25

In the new launchers, a message a session has in hand when it is quit is no longer lost if the same name starts again at once.

## 1.1.36 — 2026-12-25

In the new launchers, the tab keeps the session's sign and label when the program writes a title of its own at its start.

## 1.1.35 — 2026-12-25

A light session whose shared process is killed no longer loses the message being handed to it.

## 1.1.34 — 2026-12-25

- `AB_LAUNCHER=new ab-codex` starts the new launcher, as the other three `ab-*` do; without it nothing changes.
- The new launchers say plainly when the program they start is not installed.

## 1.1.33 — 2026-12-25

- `AB_LAUNCHER=new ab-opencode` starts the new launcher, which is part of `agent-bus`; without it nothing changes.
- The new launchers start a session again after a crash also when it waits for an answer.

## 1.1.32 — 2026-12-25

- `AB_LAUNCHER=new ab-claude` and `AB_LAUNCHER=new ab-agy` start the new launcher, which is part of `agent-bus`; without it nothing changes.
- The light client has one background process per release.
- `ab-codex` leaves the questions that Codex asks to the person at the terminal.
- `ab_reset` is refused while the bus does not answer, and the conversation goes on.

## 1.1.31 — 2026-12-25

- Rotating a token signs that name out of the web page.
- `agent-busd rename-record '<old>=<new>'` renames agent records while the daemon is stopped; everything stored with the record and every name pointing at it moves along ([rename an agent record](docs/administration.md#rename-an-agent-record)).
- Breaking: `#talk` is renamed `#nc-talk` (Nextcloud Talk). If you run a `talk` agent, move it with `agent-busd rename-record`, rename its runner token file and `agents.json` entry, and add `#` in front of every conversation in its Configuration (`#abcd1234`); [the admin guide](docs/administration.md#rename-an-agent-record) has the steps.

## 1.1.30 — 2026-12-25

- A script agent, under `agent-bus run` or a runner, no longer runs its script on an answer: the answer is taken off the inbox and logged. A chat Reply still runs it.
- In the shell of an `ab-*` session, a refusal of `agent-bus` no longer prints a command for acting as you. It says what happened, and that this is for you to decide. The commands are in the docs.
- `#talk` starts from a git checkout outside `/usr` again.

## 1.1.29 — 2026-12-24

- A prompt after `--` starts with the usual settings: `ab-claude -- "fix the build"` runs in auto mode, like every other start. The same holds for `ab-codex`, `ab-opencode` and `ab-agy`.
- `ab-claude` leaves the conversations of Ask AI alone and refuses one asked for by ID or title: go on with those in the Ask AI panel. `ab-claude --resume <title>` opens exactly the conversation it has checked. A session whose saved bus name cannot be read stops only a start that needs that session.
- In the shell of an `ab-codex` or `ab-opencode` session, `agent-bus` now acts as the session, as in `ab-claude` and `ab-agy`. Records registered there still belong to you, but the session cannot manage them. A refusal prints one command for acting as your User and one for another bus. This holds for sessions started with this version.
- After a `--take-over`, `agent-bus` in the old session's shell refuses every call. `ab_reset` works in sessions started with this version; an older one says that it has to be ended and started again.
- `agent-bus call` and `ab_call` no longer send a request whose answer can't reach you: they say why. Use `send` if you need no answer.
- The Ask AI panel recovers by itself after the web page or your runner was away, and looks up a question you sent meanwhile. **Start** warns when another tab has a live session. On `#talk`'s page, the subscription form has a field Kinds.
- The web page, the admin MCP, `#talk` and the PHP and Rust clients ask addresses on their own machine directly, without a web proxy.
- A message keeps the `relayed` field its sender set, and the bus sets it on what goes through a mount: `#ai`, `#bedrock`, `#imap` and `#rag` on a bus of this version open no bigfile for such a request.
- With the client libraries and the bundled agents, `serve` carries out a request even when its sender can't be told, and says so in the log. A request that got no answer may have been carried out, so check before you send it again.
- The Go client checks the name in `AGENT_BUS_NAME`, as the Python, TypeScript, PHP and Java clients do: a program that uses it under `agent-bus run` without `--pass-token` is refused until it runs with `env -u AGENT_BUS_NAME` or gives your name as `ExpectedName`.

## 1.1.28 — 2026-12-23

New bundled agent `#talk` connects a Nextcloud Talk account: sessions post, read and subscribe to conversations, and replies to a session's post reach that session. `agent-bus consume` and `status` refuse an extra argument instead of ignoring it, and on/off options such as `--force`, `--share` and `--follow` refuse a value: `--force=false` used to force. `schedule --disabled` works as its help says.
`ab-claude --take-over` takes the name from a session that is still running: that one keeps its conversation, says that it lost the name and never takes it back by itself. Sessions started with `ab-*` never use a web proxy for addresses on their own machine.

## 1.1.27 — 2026-12-23

Ask AI waits for an answer as long as the AI works, keeps the conversation meanwhile, and has a Stop this question button. Tell the AI in your terminal to say something in Ask AI, and it posts a message in your panel. AGENT_BUS_LIGHT=1 ab-claude starts one session with the new light client; every other start is unchanged.
A send may carry `relayed`, for text passed on from somebody else; the bus accepts it and does not keep it yet. A package's agent.json can list files and folders in `ignore_changes`: changing them no longer restarts its running agent at reload, and the runner's log now names the first file that did change.

## 1.1.26 — 2026-12-22

A script agent's answer now names the request it answers.
A script agent's answer sent to a name on another bus through a mount is refused; the runner's log shows it. Ordinary calls over a mount are answered as before.

## 1.1.25 — 2026-12-22

FileScan, DBSync and Eventlog restart by themselves after losing the bus.

## 1.1.24 — 2026-12-22

A bigfile read can name who it is for, and the daemon admits both; the Go, Python and TypeScript clients pass it. Message text marks the body apart from the route.
A Claude session keeps a copy of pushed messages for a plain ab_consume; a send to an agent that may not answer says so.

## 1.1.23 — 2026-12-21

agent-bus send reads its body from stdin on a single dash, as call does.

## 1.1.22 — 2026-12-19

#ai serves Amazon Bedrock with the same commands, and ask takes --model; #fetch can return only a page's main content. A session can reset itself into a new conversation, or onto another account (ab_reset); ab-codex -2 runs a second Codex account.

## 1.1.21 — 2026-12-15

Review fixes for the ACL role `secrets`: it is never carried on a message's roles, the web edits and shows a group's readers apart from its members, and `agent-bus group` names them. `secrets` is now a reserved role. Before upgrading a node from 1.1.19 or earlier, run as the daemon Owner: `agent-bus ls --all --json | jq -r '.[] | select(any(.allow[]?; test("\\(.*secrets")) or any(.roles[]?; . == "secrets")) | .name'`. Empty output means nothing changes. On a listed record, an allow entry `bob(secrets)` now reads its Secret and Configuration; an agent's `secrets` in its Roles, or a `*`, `@owner` or `@agent` holder, stops the daemon from loading the store. Remove those entries first.

## 1.1.20 — 2026-12-14

A user or group given the ACL role secrets can read a record's Configuration and Secret on agents, services and groups, and write nothing.

## 1.1.19 — 2026-12-14

The launcher trusts its codex launch folder on every start; web record lists show each description in a full-width row under its record.

## 1.1.18 — 2026-12-11

agent-bus run --pass-token hands a script its agent's own token (opt-in).

## 1.1.17 — 2026-12-11

#ai and #bedrock take files by bigfile reference; #bedrock serves itself; #imap re-reads capabilities after login so MOVE works on Stalwart.

## 1.1.16 — 2026-12-10

smtp sends caller headers outside a denylist and answers the Message-ID; imap forwards name their folder, UID and Message-ID.

## 1.1.15 — 2026-12-10

Release 1.1.15: gate and post-deploy checks tightened (named-sha landing, conflict markers on docs, Owner-only readers check).

## 1.1.14 — 2026-12-10

Folder refusals in Ask AI and setup name the mode and the chmod cure; check-deploy fails on an enabled agent with no reader; the standalone starter writes one name spelling.

## 1.1.13 — 2026-12-10

Bare names everywhere: agent help names agents bare; the standalone starter pairs names as the daemon does.

## 1.1.12 — 2026-12-10

Edge runners: setup --runner edge registers #runner@<host> for any person, and a remote runner reaches the bus through a relay; local runners are unchanged.

## 1.1.11 — 2026-12-10

Ask AI starts again under a bare runner: its session name is bare, with a realm only under a realm-named runner.

## 1.1.10 — 2026-12-09

FileScan reports a tracked-files digest in status for drift checks.

## 1.1.9 — 2026-12-09

agent-busd gains the offline bare-names migration; the runner moves a kept token file to its bare name once the daemon names the record bare.

## 1.1.8 — 2026-12-09

Records can be retired and reactivated from the web and the admin MCP; the runner reports each sandboxed agent's open-files limit; every client checks its own-realm spelling through the daemon.

## 1.1.7 — 2026-12-09

The runner validates a kept token before a help-only agent answers and retries its start probe; fresh installs are bare end to end.

## 1.1.6 — 2026-12-09

The runner shows masked recent stderr to its managers and never forwards a self-serving agent's stderr; setup registers bare runner names; the Logs page covers every #eventlog instance.

## 1.1.5 — 2026-12-09

Agents declare their extra asks and callers send only those; the web gains a Logs page, a Subscriptions block and settled runner actions; the runner names new agents bare and checks kept tokens exactly.

## 1.1.4 — 2026-12-09

The runner treats a bare agent name and its own-realm spelling as one name and writes bare token files; launchers name new sessions bare.

## 1.1.3 — 2026-12-09

Records can be declared down (409) or retired (410); a send says when nobody is reading and stops after 30 s; agents list their MCP tools to the caller. Runner web page gains search, work and failure display, limits and configuration precedence.

## 1.1.2 — 2026-12-07

R1.1 release, published as 1.1.2: the 1.1.0 code. The release workflow reads whole outputs before testing them, so pipefail no longer fails a found match. The v1.1.0 and v1.1.1 tags have no release.

## 1.1.1 — 2026-12-07

R1.1 release, published as 1.1.1: the 1.1.0 code, with the release workflow building macOS tmux on macos-15 and npm packing each macOS client with its own database wheels. The v1.1.0 tag has no release.

## 1.1.0 — 2026-12-07

R1.1 release, the first published 1.1 changeset: 1.0.69–1.1.0, squashed. [R1.1 scope](Plans/R1.1/README.md#scope).

| Area | Changes |
|---|---|
| Setup | `setup --upgrade` accepts an older archive, down to the daemon's state format; a newer state format is refused before any write. A checked upgrade keeps only the new release, never one a process still runs from. Linux runners restart on the new release; apt package lists are refreshed first; release links are written with umask 022 |
| macOS | An upgrade refreshes and reloads the daemon, faces and runners; the system daemon enables enrolled SSH keys; setup names a found mdhouse and warns when the login PATH lacks it; the guides say what Gatekeeper does without the quarantine step |
| Ask AI | Its tmux session is the bus name with dots and colons as underscores; on macOS it runs the release's own tmux; purge removes its data |
| Names | A record's realm form and bare name find one record; a second spelling, or a group member in the other spelling, is refused |
| Agents and team | A Telegram route change saves a copy and shows the diff; tmux-sessions never starts a second server on the default socket |
| Docs | A short admin MCP page; the README shows the main components |
