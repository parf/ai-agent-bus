# Changelog 1.1

📌 **TL;DR:** Changes on the stable 1.1 line, newest first.
The 1.0 line is in [changelog 1.0](Plans/changelogs/CHANGELOG.1.0.md#changelog-10).

## 1.1.48 — 2026-12-28

Fourth published 1.1 changeset: 1.1.47–1.1.48, squashed.

| Area | Change |
|---|---|
| Launchers | On macOS too, every `ab-*` command starts [the launcher inside `agent-bus`](docs/06-launchers.md#which-launcher-starts). The old launcher is gone, and with it `AB_LAUNCHER` and `AGENT_BUS_LIGHT`: both are ignored |
| Ask AI | It uses the same launcher. A start right after a stop waits for the session before it, a sign-in is asked for only when there is none, and a failed start says why |
| `ab-claude` | A conversation moved to the background with `/background` keeps its bus name and its waiting messages |
| Runner | It frees the reader of an agent that has finished and was read only for its asks |
| `#linear` | Priority, parent, thread replies, comment edits, issue links and attached URLs; single labels are added or removed; an update can be refused when the issue changed meanwhile. [Linear](docs/agents/linear.md#updating-an-issue) |

## 1.1.46 — 2026-12-27

Third published 1.1 changeset: 1.1.45–1.1.46, squashed.

| Area | Change |
|---|---|
| Runner | An agent that serves itself can [start on demand](docs/runner/configuration.md#start-on-demand): with `"start": "on-demand"` it runs only while a message waits or it has work. `#ai`, `#bedrock`, `#voyage` and `#rag` do so; `{"start": null}` in the host's override keeps one always on |
| Logins | A session's login goes to the session's own bus alone: the client libraries, the `ab-*` launchers and `agent-bus` without the session file [refuse to send it to another address](docs/06-launchers.md#a-program-with-a-client-library) |
| Calls | A call whose answer the caller's own full inbox refused ends at once, says that the answer is lost and how to empty the inbox |
| Daemon | At boot it keeps trying until its network address is there, such as a VPN's |
| `#rag` | Skips a request that is past its deadline |

## 1.1.44 — 2026-12-26

Second published 1.1 changeset: 1.1.25–1.1.44, squashed. It has five security fixes; the security note on the release page says who is affected and what to do.

| Area | Change |
|---|---|
| Logins | Rotating a token signs that name out of the web page |
| Web proxies | The launchers, `agent-bus-mcp`, the web page, the admin MCP and the PHP and Rust clients ask `127.*`, `localhost` and `::1` directly, never through a web proxy |
| Session shells | In the shell of an `ab-codex` or `ab-opencode` session, `agent-bus` now acts as the session, as in `ab-claude` and `ab-agy`. Records registered there still belong to you, but the session cannot manage them. `agent-bus` there no longer suggests a command for another bus |
| Script agents | A script agent, under `agent-bus run` or a runner, no longer runs its script on an answer: the answer is logged. A chat Reply still runs it. A script agent's answer to a name on another bus, sent through a mount, is refused |
| Messages | A message keeps the `relayed` field its sender set, and the bus sets it on what goes through a mount: `#ai`, `#bedrock` and `#rag` open no bigfile for such a request. `#webhook` marks what it hands to its `target` the same way |
| Calls | `agent-bus call` and `ab_call` say why instead of sending a request whose answer can't reach you; use `send` if you need no answer. `serve` in the Python, TypeScript, Go and Rust libraries and in the bundled agents carries out a request even when its sender can't be told: if a request got no answer, check before you send it again |
| CLI | `consume` and `status` refuse an extra argument. On/off options such as `--force`, `--share` and `--follow` refuse a value: `--force=false` used to force. `schedule --disabled` works as its help says |
| Launchers | A prompt after `--` starts with the usual settings. After `ab-claude --take-over`, the old session keeps its conversation, says that it lost the name and never takes it back by itself; its shell is refused. End sessions started before the update and start them again: an older one can't hand its name over. `ab-claude --resume <title>` opens exactly the conversation it checked. `ab-claude` leaves the conversations of Ask AI alone. |
| New launchers | On Linux, `ab-claude`, `ab-codex`, `ab-agy` and `ab-opencode` start a launcher that is part of `agent-bus`; `AB_LAUNCHER=old` starts the one before. Names, options and conversations stay. All sessions of one release share one background process. What a session of `ab-codex`, `ab-agy` or `ab-opencode` still holds when it ends goes to the next one of its name. A Mac and Ask AI keep the old launcher ([which launcher starts](docs/06-launchers.md#which-launcher-starts)) |
| Codex | `ab-codex` leaves what Codex asks to the person at the terminal instead of declining it, and brings bus tools back whose process died. Your other local tool servers therefore start with each conversation |
| `ab_reset` | It is refused while the bus does not answer, and the conversation goes on |
| Locks | A `ttl` or a wait over the limit is refused with the limit named: 24 hours and 60 seconds |
| macOS | For Apple silicon only: no archives and no npm client package for Intel Macs any more. The last version for them is 1.1.22 from the archives and 1.1.15 from npm; do not update npm there ([which Macs](docs/platforms/macos.md#which-macs)) |
| Daemon API | `GET /consume` takes `confirm`: the bus keeps the last message of such a reader until a later read names it ([confirmed hand-over](docs/04-messaging.md#confirmed-hand-over)) |
| Ask AI | It waits as long as the AI works, recovers by itself after the web page or your runner was away, and has a Stop this question button. **Start** warns when another tab has a live session. A session in your terminal can post into your panel |
| `#nc-talk`, new | Connects a Nextcloud Talk account: sessions post, read, react and subscribe to conversations, and a Reply to a session's post reaches that session |
| Go client | A program that uses `AGENT_BUS_NAME` under `agent-bus run` without `--pass-token` is refused, as in the Python, TypeScript, PHP and Java clients, until it runs with `env -u AGENT_BUS_NAME` or gives your name as `ExpectedName` |
| Administration | `agent-busd rename-record '<old>=<new>'` renames agent records while the daemon is stopped ([rename an agent record](docs/administration.md#rename-an-agent-record)) |
| Agents | FileScan, DBSync and Eventlog restart by themselves after losing the bus. `ignore_changes` in a package's `agent.json` lists files whose change restarts nothing |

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
