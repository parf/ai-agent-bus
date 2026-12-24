# Changelog 1.1

📌 **TL;DR:** Changes on the stable 1.1 line, newest first.
The 1.0 line is in [changelog 1.0](Plans/changelogs/CHANGELOG.1.0.md#changelog-10).

## 1.1.28 — 2026-12-23

New bundled agent `#talk` connects a Nextcloud Talk account: sessions post, read and subscribe to conversations, and replies to a session's post reach that session. `agent-bus consume` and `status` refuse an extra argument instead of ignoring it, and on/off options such as `--force`, `--share` and `--follow` refuse a value: `--force=false` used to force. `schedule --disabled` works as its help says.
`ab-claude --take-over` takes the name from a session that is still running: that one keeps its conversation, says that it lost the name and never takes it back by itself. Sessions started with `ab-*` never use a web proxy for addresses on their own machine.

## 1.1.27 — 2026-12-23

Ask AI waits for an answer as long as the AI works, keeps the conversation meanwhile, and has a Stop this question button. Tell the AI in your terminal to say something in Ask AI, and it posts a message in your panel. AGENT_BUS_LIGHT=1 ab-claude starts one session with the new light client; every other start is unchanged.
A send may carry `relayed`, for text passed on from somebody else; the bus accepts it and does not keep it yet. A package's agent.json can list files and folders in `ignore_changes`: changing them no longer restarts its running agent at reload, and the runner's log now names the first file that did change.

## 1.1.26 — 2026-12-22

A script agent's answer no longer starts work at another agent.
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
