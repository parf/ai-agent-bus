# Done — R1.2

## Light client

Launcher work completed 2026-12-28. Reviewed by `#ab-lead1`.

- ✅ T-160 All four `ab-*` shims use Go on Linux and macOS (`b59b82c5f`). Hosted [macos-15 run 52418292251](https://github.com/parf/ai-agent-bus/actions/runs/52418292251) passed with stand-ins.
- ✅ T-161 Ask AI uses Go for Claude (`e4dff1592`), OpenCode (`1f42eb65d`) and Codex (`4cfd7539b`). The CEO verified live questions and answers on all three. `807ac82b5` fixed sign-in checks and checkout trust. After the CEO installed `44ec12aa7` for the CLI and both runners, successful immediate OpenCode restarts rose from 5/8 to 8/8.
- ✅ T-162 Retired the Bun launcher (`6f78c3f8f`). The web face, admin MCP, Claude channel and published client remain.

- ✅ LC.0 [light client study](light-client.md#study-results), 2026-12-22: named homes for all launcher jobs; direct Streamable HTTP MCP proven for Claude Code (handshake + `tools/list`, channel keeps stdio connector), Codex (handshake + `tools/list`/`resources/list` via `codex app-server`) and OpenCode (end-to-end `tools/call`), while `agy` is unproven without a login (keyring shared across homes); Linux `flock` + pre-bound Unix socket backend start proved (macOS unproven); revised estimate 26–34 agent-hours (12–19 h elapsed with 2–3 workers across 25 tasks, 40 reviews, 10–11 gates).

## Read-only service secrets

- ✅ SSR1 [read-only secrets](service-secrets.md#direction), built 2026-12-14 on `ab-w1b/SSR1`. `bob(secrets)` or `@devs(secrets)` in a record's ACL reads its Secret, Configuration and their digests on 👾, 📡 and 👥, and writes nothing. The check is a fallback: today's Owner and Maintainer check runs first, and a refusal there keeps its error. Only a named principal or a stored group holds the role; `*`, `@owner` and `@agent` are refused, a 👥 takes no other role, and its `(secrets)` entry is no membership and grants no use of the group: `/groups`, the group card and its count, and `agent-bus group` list it apart as a reader. An Administrator's membership edit cannot add or drop a `(secrets)` entry, and a whole-membership write keeps them. A mount reads nothing through it. No agent may declare `secrets`, and it never rides a message's roles ([A2](../issues/2026-12/2026-12-15.md), fixed on `ab-w1b/SSR1-fix`; the 12-14 build did stamp it); a queue, topic or resource refuses a new `(secrets)` entry at save and keeps a stored one, inert. Reads are not logged ([Q73](QUESTIONS.md)). The web shows Configuration to the reader without the edit link. Mutants, each failing an assertion: the role writes or manages, a read without the entry, a group-held role ignored, the fallback asked first, the entry counted as membership, the entry passing `may()` or forwarding admission on a group, the application-role refusal dropped, the wildcard refusal dropped, the Administrator guard dropped, and a whole-membership write dropping the entries.
  - Changelog note for #ab-ceo at the next bump: `secrets` is now a reserved ACL role. Before upgrading a node from 1.1.19 or earlier, run this as the daemon Owner: `agent-bus ls --all --json | jq -r '.[] | select(any(.allow[]?; test("\\(.*secrets")) or any(.roles[]?; . == "secrets")) | .name'`. Empty output means nothing changes. If a record is listed, two things can happen. An allow entry `bob(secrets)` now reads that record's Secret and Configuration. An agent's `secrets` in its Roles, or a `*`, `@owner` or `@agent` holder, stops the daemon from loading the store. Remove those entries first. A `(secrets)` entry on a queue, topic or resource stays and reads nothing. The secrets role is no longer carried on a message's roles.
  - Review fixes, 2026-12-15 on `ab-w1b/SSR1-fix` ([A1–A6, H1, N1–N3, O1](../issues/2026-12/2026-12-15.md)). A restore test pins the pre-1.1.20 shapes. Members and readers are split once (`protocol.SplitReaders`, shared with the CLI); `/groups` keeps its shape, readers last. `SetGroup` refuses a reader by name. One `readsPrivate` serves Secret, Configuration and the digests, and an allocation test replaces the call counter. On a 👥 a bare removal drops only the member. `agent-bus group` prints readers on stderr. The docs link to the ACL. Mutants, each failing an assertion: secrets stamped on the envelope, the whole grant skipped, the save refusal dropped, a stored entry blocking edits, no split, `SetGroup` taking a reader, `/groups` sending raw order, the fallback asked first, a bare group removal dropping the reader, `#bus` read through the role, a stale parse trusted by the split, and the CLI readers line on stdout.

## MCP call

Owner, 2026-11-17: "we need to add ab_call method to mcp"; "we should recommend to use ab_call - can reduce/simplify traffic"; "make it preferable (edit mcp help)". A typical model sends with `ab_send`, then waits with a filtered `ab_consume`: two tool calls and an invented topic and tag.

- ✅ T-54 `ab_call`: one MCP tool that sends and waits for the correlated answer, the face's form of [`agent-bus call`](../../docs/04-messaging.md#request-and-reply)
  - State: landed 2026-11-17 (`4a235c550`), normal gate green 1339/0; six mutants (no reply hold, no wait, ack as answer, done ignored, no cap, fixed tag) each fail an assertion; under push the real-daemon check gets the answer after an ack and push shows neither. Sessions see it after a restart
  - Arguments: `to`, `text` or `ask`, optional `topic`, `wait` (default `30s`, at most `5m`); the face makes a unique tag, and a topic when none is given, so the daemon's reply hold always applies
  - Send: like the CLI's `callTarget`, the send carries `wait` and `reply_to` naming this session with that topic and tag, so a push reader on the same inbox cannot take the answer
  - Wait: the filtered loop shared with `ab_consume` (an `ack` keeps waiting on what is left of the deadline; a session ask is answered and skipped), in slices of at most the daemon's 60 s
  - Answers: the reply; `done` says the agent finished with no answer, do not resend; a timeout or abort after the send says the message was accepted, do not resend, and names the topic and tag: under push the late answer arrives on its own, otherwise `ab_consume` with them collects it
  - Preferred: the face instructions and the `ab_send` and `ab_consume` descriptions recommend `ab_call` for any request that expects an answer, including `ask help`; `ab_send` stays for one-way messages, `ab_consume` for unsolicited ones; the user guide's recipes use `ab_call`
  - Runtimes: `ab-codex` raises the agent-bus server's tool timeout above the 5 m cap (Codex defaults to 60 s); OpenCode's limit is checked and set the same way if it has one
  - Acceptance, against the face fixture:
    - an answer is returned in one tool call; an `ack` then the answer returns the answer; `done` ends the wait early with its own words
    - with an unfiltered reader live on the same inbox, the answer still reaches `ab_call`; dropping `reply_to` or `wait` from the send fails this check on an assertion
    - two calls in flight whose answers arrive in reverse order each get their own
    - a timeout names the topic and tag, and a later `ab_consume` with them returns the answer
    - a wait over `5m` or not a duration is refused before anything is sent

## Declared record state

- ✅ [Declared record state](records.md#down-and-retired) landed 2026-12-09 (`3723bf194`), read by W2A and W1C. A record is `active`, `down` or `retired`, set by the status edit. Down refuses a new send with `409`, and retired with `410`, which also revokes its credential. Both are listed with their state; everything else serves under its own authority; and the store's format 13 renames `inactive` to `down`.

## Retire from the faces

- ✅ T-119 L1 landed 2026-12-09 (`ab04ea1c`), read by W1C and W2A. The admin MCP's `record_retire` sets `status` `retired` with the name repeated, and `record_reactivate` brings the record back without its dropped credential; its two acceptance checks, a call without the repeated name sending nothing and the dropped credential staying dropped, were each seen to fail under a mutant.
- ✅ T-119 L2 landed 2026-12-09 (`b32cbf4f`…`4e7cc2fe`), read by W2C and W2B. The web Danger Zone's **Retire** card leads to a confirmation that takes the name typed again; the Inactive view's **Reactivate** undoes it, and only for an agent says its credential was dropped and a new token is needed ([Getting a token](../../docs/02-access.md#getting-a-token)). Inactivity is checked on the name the daemon resolves, so a down record is inactive under either spelling. Mutants: a wrong name typed, no manager check, a cross-site POST, the raw-spelling inactivity check, and the token and credential text on a queue.

## Nobody is reading

- ✅ [Nobody is reading](records.md#coming-back-in-a-moment-is-not-one-of-them) landed 2026-12-09 (`23d3759a4`), read by W2A and W1C. Sends report the final inbox’s reader count, and CLI and MCP calls end their wait after a sustained gap while the request remains queued.

## MCP agents

- ✅ [K.46 MCP agents](mcp-agents.md#mcp-agents) landed 2026-12-09 (`3dfd0c89`), read by W2A and W1C. Slack lists the tools each caller may use, and the runner maintains the `mcp` tag at startup and reload.

## Agent capabilities

- ✅ [RT23 Agent capabilities](agent-capabilities.md#proposal) landed 2026-12-09 (`644efa79`, `96e81534`), read by W1C. The runner, Web Face and doctor check declared asks before sending them. A help-only agent gets one help call.

## Runner web additions

- ✅ [RW10 Runner agent search and filters](runner-web.md#useful-additions) landed 2026-12-09 (`552fc7fe`), read by W1C. The filters and counts use the visitor’s visible agent records, and the match count covers every page.

- ✅ [RW11 Runner status observations](runner-web.md#useful-additions) landed 2026-12-09 (`1488e928`), read by W1C. The runner page shows observed process capacity, queued work, nonzero exits and the last successful refresh. Agent observations and totals use the visitor’s visible records.

- ✅ [RW12 Runner sandbox and limits](runner-web.md#useful-additions) landed 2026-12-09 (`6aa711f0`), read by W1B. The runner page shows a sandboxed agent's memory and process limits as text, its disk limit apart as soft (checked at start and after each run), and a warning when the sandbox is off.

- ✅ T-120 Runner open-files limit landed 2026-12-09 (`dd69e8f4`…`b26e395b`), read by W2C, W1C and W2B. A sandboxed agent's runner status reports `limits.files`, the open-files value it applies with `prlimit`, and the runner page shows it beside memory and processes, only when reported.

- ✅ [RW13 Runner settings precedence](runner-web.md#useful-additions) landed 2026-12-09 (`09f92aba`), read by W1B. An agent's settings page lists its env and option layers in the runner's documented order (host layers only for an agent that serves itself) and says when a change applies: a Save at once, a hand edit or a Secret change at Reload or Restart.

- ✅ [RW15 Runner logs](runner-web.md#useful-additions) landed 2026-12-09 (`ac01aba7` to `6d812aea`), read by W2C and W1C. The runner's `logs` call answers an agent's last 200 lines or 64 KiB of masked stderr as JSON, to the agent's Owner and Maintainers; its Manage page shows it. An agent that serves itself is refused, since the runner never read its Secret, and its stderr stays in the journal ([J227](../issues/done/2026-12/2026-12-09.md#self-serving-agent-stderr-in-events)).

- ✅ [RW16 Runner packages](runner-web.md#useful-additions) landed 2026-12-09 (`d49a46ea` to `d8af7edf`), read by W1C and W1B, 9 mutants. A runner's Owner and Maintainers install a bundled package, update one from a repository at a full pinned commit, and remove a writable one, from same-origin forms. Repository code and removal need the package name typed again; a bundled name gets no Remove. An address with a credential, query or fragment is never sent, and a refusal shows the address cut out, before any truncation.

- ✅ [RW17 Recheck after an action](runner-web.md#useful-additions) landed 2026-12-09 (`57bf0928`, `b4f43e69`), read by W2C. After an action leaves an agent unsettled, its Manage page rechecks only that agent's state, as the visitor, within one 30 s deadline; it never starts in a hidden tab and stops when the page is left or another form is sent.

## Logs page

- ✅ LOGW1 Logs page landed 2026-12-09 (`d1084080`, read by W1C; instances `baca4b77`, `7624369e`, and list-only counts for unselected ones `eae4f401`, read by W1B). A read-only page lists the entries the visitor may read on `#eventlog` and each visible `#eventlog/<instance>`, newest first, with instance and log tags, inclusive level buttons and search; the `#eventlog` requests share one 5 s bound. Spec: [/logs](../../src/web/web-face/node.md#logs).

## Subscriptions

- ✅ [SUBW1 agent-page subscriptions](TODO.md#subscriptions-section) landed 2026-12-09 (`0a6a170d`), read by W1B. The visitor sees their permitted subscriptions, and the agent authorizes adds and deletes.

## Short names

- ✅ SN1 fresh install, landed 2026-12-09 ([plan](short-names.md#shape)). On a node whose daemon pairs a name with its own-realm spelling, new records are bare and either spelling reaches them; the store migration followed on 2026-12-10, below.
  - Launchers `4d40051a`, read by W1B; CLI `2a1d53a9`, read by W1C.
  - Pairing `0c93e1f7`, read by W1C, W2A, and its send test `ea622984`, read by W1B: an instance ending in `@something` never pairs.
  - Runner tokens `5c0697cb`, read by W2A, and `610a9972`, read by W1C, W2A: a kept token serves only the record the daemon finds for the name; files are bare, the old `@realm` file still read.
  - Runner `0d940e14`: it asks the daemon whether spellings pair, names new agents bare, keeps an unmigrated agent's spelling, and keeps the exact OriginalTo guard. Read by W1C, W1B.
  - Web `588f1ec4`: a bare runner is listed and opened. Read by W2C, W1B.
  - Setup and Ask AI `c642f42b`: a new runner is registered bare; an existing one keeps its spelling; a person with two user-runner records is left out of the refresh by name. Read by W1C, W1B.
  - Acceptance `f11733a4`, read by W2C, W2A: fresh-install checks call bare names, and `check-deploy` defaults to the bare `#debug`; its test `0d48dbda`, read by W1B.
  - Asks-only reader `f8ba8628`: a kept token is checked off the runner's lock, with the reader's context, again at each reload and after a transient failure; the pairing probe needs a valid record name. Read by W1C, W1B.
  - Client libraries: an expected name matches another spelling only when the daemon's lookup, with the same credential, finds the caller's own record; a lookup answering malformed, forbidden or not found is a mismatch, any other failure is itself. TypeScript and Python `a7d78a82`, read by W1B, W2B, after W1C's NO on a realm-string rule; Go, Rust, Java and PHP `635cbc3d`, read by W1B, W2B.
- ✅ SN1 migration, this node's run 2026-12-10 by `#ab-ceo` ([runbook](short-names.md#migration-runbook)). `agent-busd bare-names` `fe9da20d`, read by W2A after its NO on stale bare references; the runbook's agent-state check `09bd2e31`.
  - The run moved 37 records in 1108 changes and ended `the daemon loads the result`; the daemon started on it and `check-deploy` was green. Backup before it: `daemon-1.1.10-pre-sn1-20261210T174059Z.tar`.
  - The inventory names of `discord`, `rag/main`, `telegram` and `tmux-sessions/main` were renamed to bare and the runners reloaded.
  - Run 2, the same day: `#rag/memex`, `#rag/mdhouse`, `#filescan/memex` and `#filescan/mdhouse` in 40 changes; backup before it: `daemon-1.1.10-pre-sn1b-20261210T174337Z.tar`. Their user-runner inventory entries set no `name`, so none needed renaming.
  - Run 3, the same day: `#mdhouse` in 7 changes; backup before it: `daemon-1.1.10-pre-sn1c-20261210T175124Z.tar`; `check-deploy` green.
  - Run 4, the same day: the 8 `#memex` records in 59 changes; backup before it: `daemon-1.1.11-pre-sn1d-20261210T175805Z.tar`; `check-deploy` green.
  - The December 10 runs skipped old session records and the `smoke-gate` resource ([FUTURE](FUTURE.md#unmoved-names)).

## FileScan drift check

- ✅ T-122 landed 2026-12-09 (`21edd495`, `e82cfd4e`), read by W2B. FileScan's `status` carries `tracked_digest`, the tracked files' count and one hash over their paths and stored hashes, so a subscriber such as memex can see drift without a listing ([drift check](../../docs/agents/filescan.md#drift-check)). A name that is not UTF-8 hashes as its bytes on disk. Mutants: the sort and its byte key, the separators, the tombstone filter, the count and the `status` wiring.

## Edge runners

- ✅ M.6b landed 2026-12-10: setup `a606b0e6`…`157932b0`, the relay `00fee546`…`56020274`, its wiring `15489adc`, `e6d5431a`, and the guide `90fe4831`, `e82a09cb`. Code read by W2B and W1B, the guide by W2B.
  - `agent-bus-setup --runner edge --host <host>` registers `#runner@<host>` as any agent is registered: by the caller, or with `--for` by the Owner for a person. The token goes over standard input to the box's `--runner install --bus <address>`; `--fingerprint` pins the bus certificate, and plain http reaches only a loopback bus.
  - Setup refuses the bus's own realm, a retired runner and a box that holds bus state. The daemon refuses a taken name and a realm a directory backs.
  - On a TCP bus the runner opens a 0600 relay socket that carries an agent's bytes unchanged. A sandboxed agent with its network off reaches the bus through it with its own token, and the relay adds no identity of its own.
  - Mutants: setup 48, the relay 22 and one by hand, the wiring 7. Guide: [a runner on another machine](../../docs/runner/setup.md#a-runner-on-another-machine).
  - The live edge test is pending a second box ([TODO](TODO.md#runner-extensions)).

## App mail and files

- ✅ T-126 smtp landed 2026-12-10 (`ea646d75`…`316067c4`), read by W2B and W2A, 11 mutants. `send` takes up to 20 caller headers, each one exact ASCII line of at most 998 bytes, given once in any case. Date and Message-ID stay the agent's own, and To, Cc, Bcc and Subject stay fields. Resent-*, server and body headers are refused, and From and Sender need `allow_from`. Each answer that may have sent names the Message-ID. Guide: [headers](../../docs/agents/smtp.md#headers).
- ✅ T-126 imap landed 2026-12-10 (`3bc2b291`, `288ca08d`), read by QA1, 6 mutants. A subscription forward's first line names its folder, UID and Message-ID, escaped so neither can start a line; the folder and UID move exactly that mail. Guide: [imap](../../docs/agents/imap.md#what-it-does).
- ✅ T-126 files landed 2026-12-10/11: `#ai` at `716796d5`, `49ceb4fe` (13 mutants), `#bedrock` at `8e37e282`…`b5f25d87` (21 mutants), each read by W2B and QA2. A request names up to 5 files by bigfile reference, 25 MiB each and 32 MiB in all, read under the caller's rights (own record or one it manages) before any download; the type comes from the bytes. `#bedrock` serves itself as two kept processes with keys from its own Secret and keeps Bedrock's document and image limits. An S3 source for larger documents is [future work](FUTURE.md#bedrock-s3-source). Guides: [ai files](../../docs/agents/ai.md#files), [bedrock files](../../docs/agents/bedrock.md#files).
- ✅ T-127 landed 2026-12-11 (`d9df2a07`…`b30e8baf`), read by W1B and QA2, 10 mutants. `agent-bus run --pass-token`, off by default and refused beside `--sandbox=on`, hands the script its agent's own token and the runner's own bus address, set last and masked in the log; the inherited token, session file, configuration, roles and a Secret's address stay out. W1B's review closed a Secret-set address that could send the token elsewhere. Guide: [calls the script makes](../../docs/06-dedicated-runner.md#calls-the-script-makes).
