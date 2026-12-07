# Changelog 1.0

📌 **TL;DR:** Changes on the stable 1.0 line, newest first.
The development history is [changelog 0.9](Plans/changelogs/CHANGELOG.0.9.md#changelog-09).

## 1.0.69 — 2026-12-06

Releases now skip any version still in use and keep runners on a refreshed pack; setup restores an older archive down to the daemon state format; a group member in the other spelling of a name is refused; the team tmux socket is repaired, never replaced.

## 1.0.68 — 2026-12-06

Sixth published 1.0 changeset: 1.0.64–1.0.68, squashed.

| Area | Changes |
|---|---|
| Ask AI | Works out of the box on Linux and macOS: its own work dir, first-run prompts answered, `#bus/ask-ai-<login>` sessions, a gear panel to choose and restart the runtime; `agent-bus cli` attaches or starts it and acts as the login. Codex and OpenCode get the client and admin MCP; the preview path is gone |
| Runners | The host runner is `agent-bus-runner`, `#runner`, `/var/lib/agent-bus/runner/`; every user runner shows as `/var/lib/agent-bus/<login>-runner`; setup starts a missing Owner runner on upgrade |
| macOS | The user install needs no root and puts `~/.local/bin` on PATH for every zsh; the CLI and MCP face find every socket; setup carries TLS forward |
| Setup | Linux setup requires bubblewrap; the retired ab-opencode1 is removed |
| Agents | Slack catches up on missed channel messages at every start and reconnect; Voyage keeps a JSON embed request whose text starts with a brace; Telegram routes non-reply messages to a catch-all session |
| Web and docs | Services read as the home for company secrets and configs, with a Locks link |

## 1.0.63 — 2026-12-03

Ask AI can run the person's own Claude, Codex or OpenCode through the bundled launchers, on a lease that sign-out ends; the admin MCP server ships with its service.
Replacing a user's key needs an explicit replace, and runner setup refuses a login the daemon maps to another User.

## 1.0.62 — 2026-12-03

Agent inbox reads are restricted to their agent, Owner and Maintainers. Adds mounted federation calls and listing, macOS socket discovery, CLI inbox controls and safer checkout setup upgrades. Ask AI runner activation follows separately.

## 1.0.61 — 2026-11-17

FileScan sends a new subscription and a backlog at once and lets a refused file step aside; RAG names the missing field, the fix or the provider reason in its refusals; a scheduled firing carries its creator's current roles; the user runner retries instead of giving up at boot.

## 1.0.60 — 2026-11-17

MCP: ab_call sends a request and returns its answer in one tool call, under the reply hold, and the face recommends it over ab_send then ab_consume; ab-codex raises its tool timeout to 330 s. The CLAUDE.md trim, and tests caught up with agent images and the removed #cron and #at

## 1.0.59 — 2026-11-12

Fourth published 1.0 changeset: 1.0.56–1.0.59, squashed.

| Area | Changes |
|---|---|
| Schedules | Cron and at move into the daemon: every agent, queue and pub/sub keeps its own schedules (cron expressions with an optional seconds field, a delay, HH:MM UTC or an RFC 3339 instant), stored per record beside KV with outcomes kept seven days (schema 12), fired from `#bus` on the creator's behalf with a `schedule` stamp only the daemon sets. Caps count per holder Owner; a User record holds none; any manager may edit and becomes the creator; answers carry the holder's kind, the last outcome and the next five slots. `agent-bus schedule` (add, in, at, list, get, edit, enable, disable, run, delete), HTTP calls under KV's authority, MCP tools, record export and import. `#cron` and `#at` are retired |
| Daemon and authority | Every record admits `#bus`, and `#bus` sends only where its principal may send, checked at delivery |
| Clients | All six clients keep a record's schedules and run the shared schedule vectors. The TypeScript client is published to npm as `ai-agent-bus-sdk`. The TypeScript, Python and Go clients wait at the daemon instead of polling: a pending call holds one long filtered read, serve one read while a worker is free, and stop cancels it |
| Agents and web | Agent pictures: each bundled agent ships a colorful `agent.webp` in one house style, help names its hash, the image ask returns it; `#bus`, runners and AI sessions have built-in pictures and other agents a placeholder; agent lists show thumbnails. Schedules, Crons and Ats pages and a Schedules card on agents, queues and pubsubs; the KV page filters stores by tag |
| Plugin and plans | The Claude channel plugin moves to `src/plugin`; federation is planned as an upstream mount |

## 1.0.55 — 2026-11-09

Security: the MCP SDK rises to 1.32.2, golang.org/x/net to 0.55.0 and rustls to 0.23.46, and the Rust client reads its account through uzers instead of the unmaintained users crate (19 Dependabot alerts); git-install refreshes standalone units and names stale user-runner packages (J128); faster fast go_checks (J129)

## 1.0.54 — 2026-11-07

Agents get their own versions: every bundled agent reports its own version (1.0.0; #rag 0.4.2) and released date in --help, --help-json and the web agent page (Released row); an outside agent without them shows none (AV.1, T-51)

## 1.0.53 — 2026-11-07

Agents only: #ai models --images drops the price column the listing never had and points to model <id> for the image price; free is refused by name before any provider call (J127)

## 1.0.52 — 2026-11-06

Agents and clients: FileScan include patterns match the whole path (a directory named x.md no longer widens a scan) and **/ matches the folder root; the Python, Go, Rust, Java, PHP and TypeScript clients route late serve answers to an optional reply callback (J122–J125)

## 1.0.51 — 2026-11-06

Second published 1.0 changeset: 1.0.1–1.0.51, squashed.

| Area | Changes |
|---|---|
| Daemon and authority | `#bus` answers any asker, and any other answer needs the asker's Allow; a Personal Allow may name `#bus`. One lane rule from the parsed method serves every `#bus` call, with `sub add` and `sub delete` counted as mutations; text `#bus write` keeps its text verbatim and accepts tab and Unicode separators. `sub list` for one log shows an author their own rows, and the ring total reads its defaults from the bus settings. The daemon refuses to start when its store lacks a durable event or subscription port, when two names share one token (naming both), or when its `--ssh-token` helper is missing or not executable; by default that helper is the one beside its own resolved binary. A restore accepts another User's legal ACL edit, but group terms must still name an existing group. Only exact `agent-bus-token` or `agent-bus-admin` key lines name an owner, so `user remove` never deletes a foreign key; a key-file login ends at the first space or tab, may end in CRLF and matches without regard to ASCII case. Last-use writes no longer block calls, and a credential re-issued during a flush does not take the old one's time. Bigfile sweep, index-read and listing errors are reported instead of ignored. |
| CLI | The CLI takes its identity from the launcher session file, so a renamed session acts as its new name. `-h` is help again and `--help` after any subcommand is local help; `ls` and `bigfile ls` print a table on a terminal or with `-h`, JSON when piped, and `--json`/`--table` force either; `ls --tag` lists only agents being read now, with `--all` or `--kind` for every matching record; `call --body` prints only the reply body. |
| Runner | Controls run on one FIFO worker, so status, stop and disable answer during an install, and a stop or remove during an install's fetch supersedes its publish. Install and remove staging is claimed atomically, a package link into a guarded directory is refused, and cancelling a build kills its whole process group. A reload that changes a process count restarts the pool at the new size; the override merge keeps every number as written; shutdown waits out an in-flight apply and starts nothing more; a taken cgroup is removed only after its service has stopped and drained; the stop notice names the real cause. `needs.dir` binds read-only inside configured roots. The runner checks each bundled agent against the daemon protocol its pack declares. The root runner unit starts the current release's runner, so an upgrade moves it. |
| Launchers and MCP | Every pushed message names its reply route again, so a call to a Codex or OpenCode session gets its answer; whole-route overrides apply to all sidecar pushes. Tab titles lead with a runtime glyph and a short label (agents set it with `ab_tab_title`), show ❓ when an agent waits on the operator and 🟥 on a failed answer, and warn NO BUS after 20 s without a live bus face. A no-bus restart continues the conversation. |
| Agents | `#ai` adds `models` (a table of context, prices and inputs), `model`, `balance`, `key`, `embed` with a derived batch cap, image models and prices, per-call tokens and cost, and image generation into its own bigfile store; images get a 90 s ceiling and a too-short `--wait` names the minimum. New FileScan watches an Owner-granted directory and syncs file changes to subscribers, with renames, an on-demand sync, big files and a RAG form that confirms each upsert. New DBSync pages one MySQL or PostgreSQL table through a read-only `#db` and sends new, changed and soft-deleted rows. RAG grows from 0.3 (namespaces, keyword, semantic and hybrid search, citations) through 0.4.1 (rerank, count, similar, complete, classify) to 0.4.2, which indexes Markdown over 32 KiB in chunks with a completeness check. `#db` masks secrets only inside text. Slack and Telegram retry their startup identity without retrying a definitive refusal; the chat reply router stays under a size budget. Eventlog and logwatch check a subscription's source at creation, IMAP on every delivery. The agent pack has its own version. |
| Setup and release | Deploy restarts the active root runners and installs the logrotate rule atomically; setup from a checkout starts the runner beside it; node-cleanup skips only absent directories. Container start tightens the directories it owns to 0700 and refuses foreign or group-writable state directories. Scripts with pipefail no longer misread a closed `grep` or `head`; a rollback with no earlier release says so. Release packaging runs only in the release gate. |

## 1.0.0 — 2026-11-04

First stable release: named messaging, record-defined access, managed agents,
six client libraries, the web console and installable Linux/macOS distributions.


| Area | What ships |
|---|---|
| Messaging and access | Named calls and durable inboxes, record permissions and roles, queues, groups, tags, locks, KV and bigfiles. |
| Agents and tools | Managed runners, bundled mail/chat/server/data helpers, MCP and named AI CLI sessions. |
| Clients and web | Six MIT client libraries, exact protocol validation and the web management console. |
| Installation | Verified Linux and macOS archives, npm full/client packages, and [AI-guided setup and tuning](AI-SETUP.md#how-to-start). |
| Canonical interfaces | One supported set of commands, fields and package/state formats; retired aliases, converters and prerelease compatibility are removed. |
| Licensing | Bus and runner use PolyForm Strict 1.0.0; client libraries remain MIT. Third-party notices ship with the packages. |
