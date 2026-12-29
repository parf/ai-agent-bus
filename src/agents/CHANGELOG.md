# Agent pack changelog

📌 **TL;DR:** Changes to the bundled agents in `src/agents/`, newest first.
The pack has its own SemVer in `src/agents/VERSION`, separate from the bus version.

## 1.0.43 — 2026-12-28

#linear changes single labels and refuses an update when the issue changed meanwhile.

## 1.0.42 — 2026-12-28

#linear gains priority, parent, thread replies, comment edits, relations and links. #eventlog loses unused code.

## 1.0.41 — 2026-12-27

`#eventlog` always runs again.

## 1.0.40 — 2026-12-27

Five agents start on demand, and a session token goes to its own bus alone.

## 1.0.39 — 2026-12-26

The db agent is packed for Macs with Apple silicon only.

## 1.0.38 — 2026-12-26

#nc-talk read says when the last 500 entries of a conversation hold no message from a person.

## 1.0.37 — 2026-12-25

Breaking: #talk is renamed #nc-talk, shown as Nextcloud Talk (NC Talk), with no alias; its forwarded messages carry the topic nc-talk. Existing instances move with agent-busd rename-record, plus a hand rename of their runner token file and agents.json entry. Its Configuration now wants `#` in front of every conversation.

## 1.0.36 — 2026-12-25

A script agent no longer runs its script on an answer. `#talk`, `#slack`, `#telegram` and `#discord` mark their notices about a Reply that was not passed on as answers.
`#talk` starts from a git checkout outside `/usr` again.

## 1.0.35 — 2026-12-24

`#webhook` marks what a route hands to its `target` as relayed. The agents now carry out a request even when its sender can't be told, and log it; a request that got no answer may have been carried out.
`#talk` can also forward edits, deletions, reactions, and who comes or goes, to a subscription that asks for them with `kinds=`. It names itself in Nextcloud's logs, and says when the server's Talk is too old or a proxy removes a header it needs.

## 1.0.34 — 2026-12-23

New agent `#talk` for Nextcloud Talk.
It stops logging in after the server refuses its login, until its Secret or server changes or it restarts.

## 1.0.33 — 2026-12-23

Telegram says what reaches the bot in a group and tells a session when a reply to its post is refused. IMAP's bigfile refusal says whom to admit.

## 1.0.32 — 2026-12-22

RAG, AI, Bedrock and IMAP are updated together with bus 1.1.26.

## 1.0.31 — 2026-12-22

FileScan, DBSync and Eventlog exit for a restart after losing the bus, and stop only for a real configuration error.

## 1.0.30 — 2026-12-22

RAG, AI, Bedrock and IMAP append read a bigfile only when the daemon admits their caller too. The bundled Python client can name who a bigfile read is for.

## 1.0.29 — 2026-12-19

#ai on Amazon Bedrock and ask --model; #bedrock marked legacy; #fetch main content; tmux-sessions autostarts marked windows; db fixtures use the bare gate lock name.

## 1.0.28 — 2026-12-11

ai, bedrock and imap: bigfile file input for ai and bedrock, bedrock self-serving, imap capability refresh.

## 1.0.27 — 2026-12-10

imap 1.0.9 and smtp 1.0.5 for in-thread replies and direct mail lookup.

## 1.0.26 — 2026-12-10

The standalone starter writes one spelling of each name everywhere.

## 1.0.25 — 2026-12-10

Eleven agents name themselves bare in help and examples; the standalone starter pairs names as the daemon does.

## 1.0.24 — 2026-12-09

FileScan status carries tracked_digest.

## 1.0.23 — 2026-12-09

#rag prunes finished bulk jobs after seven days.

## 1.0.22 — 2026-12-09

Every agent declares its asks; #rag adds bulk upsert and checks a caller-named bigfile against the caller; #imap lists subscriptions in the shared structure.

## 1.0.21 — 2026-12-09

Batch results in #ai and #voyage are private to the job owner; #bedrock joins the pack as a minimal Bedrock proxy.

## 1.0.20 — 2026-12-09

Adds batch jobs: prompt batches in #ai over OpenRouter and embedding batches in #voyage, on one shared job runner. Slack filters maintainer MCP tools per caller; agents ship the reader-count client update.

## 1.0.19 — 2026-12-07

The systemd agent test fixture counts a process gone between its reads as stopped.

## 1.0.18 — 2026-12-06

tmux-sessions repairs a lost default socket with SIGUSR1 and never starts a second server.

## 1.0.17 — 2026-12-06

Second published agent pack changeset: 1.0.14–1.0.17, squashed.

| Area | Changes |
|---|---|
| Chat agents | Slack, Discord and Telegram subscriptions gain mentions and thread-reply selectors; Slack copies carry a permalink and catch up after the saved mark on every connection; Discord gets an alpha user page |
| db | Becomes a bundled agent with its pinned drivers |
| say | Speaks on macOS, picks an output device and runs sandbox-off by default |
| Voyage | JSON embed requests are kept as JSON; a failed decode answers invalid_request with an embed hint |

## 1.0.13 — 2026-12-03

Code comments point at the testing doc sections that own their rules.

## 1.0.12 — 2026-12-03

Adds Linear, Telegram inline buttons, Fetch metadata and conditional requests, IMAP sender filtering, and FileScan confirmations and replay fixes. Updates Python metadata and the shared name and routing helpers.

## 1.0.11 — 2026-11-17

filescan 1.0.5 and rag 0.4.7: wiki RAG fixes J131–J134, J138; dbsync 1.0.5 ships the shared delivery change.

## 1.0.10 — 2026-11-17

Agents bundling the Python client wait at the bus for a reply or the next message instead of polling. Tests: the pack owns the image checks, the pack-version count is 16, tmux-sessions ships agent.webp, the server-info install check copies its image

## 1.0.9 — 2026-11-12

Packaged agents ship the picture their agent.json names; agents bundling the Python client gain its schedule calls; #cron and #at are retired

## 1.0.8 — 2026-11-11

Every bundled agent gets a colorful picture of its own

## 1.0.7 — 2026-11-11

Every bundled agent ships its picture in one house style and answers the image ask (IMG.1)

## 1.0.6 — 2026-11-07

Each bundled agent now carries its own version (1.0.0; rag 0.4.2) and released date in agent.json and its own CHANGELOG.md; the shared metadata no longer falls back to the pack version (AV.1)

## 1.0.5 — 2026-11-07

ai: models --images shows no price column; ai.md and help give the image_output unit via model <id>; free refused before any provider call (J127)

## 1.0.4 — 2026-11-06

FileScan: include matches the whole relative path, a bare-directory include is warned in status, **/ matches zero directories (J124, J125); bundled Python client: serve(on_reply) and call() refuses wait (J122)

## 1.0.3 — 2026-11-06

First published agent pack changeset: 1.0.0–1.0.3, squashed.

| Area | Changes |
|---|---|
| Pack | The bundled agents have their own version, apart from the bus; RAG keeps its own app version in its `agent.json`. Each agent declares the daemon protocol it speaks (`protocol.json`), and its method set comes from its `agent.json`. An agent change runs that agent's checks and the pack contract, not the daemon's. |
| FileScan | Reports a rename as one change, stores big files on request, confirms RAG upserts safely, runs a finite on-demand `sync` (bounded, resumable, removes files gone from the folder) and sends large Markdown files to RAG by bigfile reference. |
| RAG | 0.4.0 adds optional rerank; 0.4.1 adds count, similar, complete (a prefix index built by `keyword_index`) and classify (off unless configured); 0.4.2 upserts large Markdown files in chunks and answers a completeness `check`. |
| DBSync | Shares the fixed change-sync core with FileScan. |
