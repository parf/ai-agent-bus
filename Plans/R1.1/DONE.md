# Done — R1.1

## R1.1 release

- ✅ T-110 published R1.1 as 1.1.2 on 2026-12-07: GitHub release, eight npm packages and Docker `1.1.2`/`latest`, each checked after publishing. [Publication](done/release-1.1-publication.md#release-112-publication).

## ab-agy follow-ups

- ✅ `agy`'s bootstrap hold: `deliver()` reads the binding again after the hold, and a rebind during it is a retryable error. Only `RUN_STATE_IDLE` opens it; a missing or unknown state counts as running, with one warning. Tests pin that `abortableSleep` clears its timer and that a stop after the poll loop is retryable. [Architecture](ab-agy.md#architecture).
- ✅ A launcher that quits with a message kept after a failed delivery, or one still in hand after a 2 s settle, names each one once as "may not have been delivered", with control characters stripped. Persisting them, and `ab_reply` for launcher-pushed messages, stay in [FUTURE](FUTURE.md#post-11). [Launchers](../../docs/06-launchers.md).

## Batch AI operations

- ✅ BAT1 slice 1: `#ai` `batch` and `batch-get` over OpenRouter's batch API, with one shared job helper (`src/agents/shared/batch_job.py`). Fixture acceptance in `src/agents/ai/test_batch.py`: one submit, the caller's order from shuffled results, seq updates, owner-only reads, restart, expiry and cancel drops, caps before the submit. No cancel method: OpenRouter cancels only OpenAI and Google Vertex batches ([FUTURE](FUTURE.md#batch-cancel)). [User doc](../../docs/agents/ai.md#batch-jobs).
- ✅ BAT1 slice 2: `#voyage` serves itself with two kept processes and gains `batch-embed`, `batch-get` and `batch-cancel` over Voyage's file-based batch API. The job runner moved to `src/agents/shared/batch_runner.py` with a provider adapter; `#ai` runs on it with its tests unchanged. Caps need `batch_usd_per_mtok`, since Voyage publishes no price an agent can read. Fixture acceptance in `src/agents/voyage/test_batch.py`. [User doc](../../docs/agents/voyage.md#batch-jobs).
- ✅ BAT1 per-caller results ([RD252](DECISIONS.md#recorded-decisions)): a finished job's results are pages in the agent's own KV, at most 384 KiB each as the daemon stores them, read only through `batch-get {job, page}` by the caller who started the job, refused after a week and then removed; a store refusal removes the pages no state names, retried by polling. No bigfile. Landed `b8142ed5e`…`83125216b`. Readers W1C and W2C.
- ✅ BAT1 slice 3: `#rag` `bulk_upsert` and `bulk_get`. A JSONL bigfile's records are checked as `upsert` checks them, then embedded by one `#voyage` batch job; each record is stored head last, skipped when its head changed since accept or a delete came after it, and resumed after a restart without storing one twice. Fixture acceptance in `src/agents/rag/test_bulk.py`. Landed `c56f732d5`…`6bd8e9c5c`. Readers W1C and W2C. [User doc](../../docs/agents/rag.md#bulk-upsert).
- ✅ BAT1 bulk pruning: a finished bulk job, done or failed, answers `bulk_get` for 7 days, as batch results do; then the poll removes it, in a pass of its own that a failed poll of another job never skips, retrying a failed delete. Jobs finished before this landing carry no end time and are removed by hand. Landed `996ecebe0`…`6aa53e930`. Readers W2C and W1C. [User doc](../../docs/agents/rag.md#bulk-upsert).

## RAG bigfile authority

- ✅ J226 B: `#rag` takes a bigfile only from the caller's own record or one the caller manages, for `upsert` and `bulk_upsert`; the Python client gains `Bus.manages`. Landed `cfc0f5a29`…`cae8a987e`. Readers W1C and W2C. [Closed issue](../issues/done/2026-12/2026-12-09.md#rag-bigfile-authority) · [RAG guide](../../docs/agents/rag.md#large-markdown-files).
- ✅ J226 A: a bigfile read may name the principal it is for (`who`), and the daemon admits it only when both may read the record; short of that, every answer is one `403`. The Go, Python and TypeScript clients pass it; `#rag`, `#ai` and `#bedrock` pass their sender, which replaces the own-or-managed rule of B. Landed `88c2d5dd3`…`c4e333e4d` (main 769cdaad). Readers W1C and W2B. [Closed issue](../issues/done/2026-12/2026-12-09.md#rag-bigfile-authority) · [Bigfile API](../../docs/09-daemon-api.md#bigfiles).
- ✅ J238 (T-136): `#imap` `append --bigfile` follows the J226 A rule: the daemon must admit the sender and `#imap` to the record. Landed `d54d2c9cf`, `#imap` 1.0.11. Readers W1C and W2B.

## Post-1.1 gate hardening

- ✅ The `agent_db` tests' MariaDB datadir is on tmpfs (`$XDG_RUNTIME_DIR/agent-bus-db`), with a fallback to `tmp/` when the runtime dir is short. The fast run logs `MariaDB datadir: … (tmpfs)`. [Fixture](../../src/agents/db/README.md).
- ✅ The release run's `npm_container` shard runs `src/acceptance/npm-clean-install.sh`, which covers the host acceptance and `src/npm/container-check.sh`. It never runs on a landing. [Gate sets](../../.claude/docs/testing.md#gate-sets).

- ✅ npm packing checks each macOS wheel's `WHEEL` tags against the archive CPU, refuses Linux `psycopg_binary.libs` on macOS, and rejects `..` in member names before extraction. Landed at `6c79c3ca3` with the npm-only fast check at `25deceac5`. Readers W1B and W2B.
- ✅ The release workflow's vtool summary uses `shell: bash` so `pipefail` propagates a vtool failure. Landed at `197a422d1`. Readers W1B and W2B.

## Deploy refresh

- ✅ T-109 (DRF1) landed at `5ce46b44` and `447da9cb`. Readers `#ab-qa1` and `#ab-qa2`. `git-install.sh` reinstalls each person's stale user-runner pack package as that person before the user-account runner refresh restarts it, and confirms it from their own listing; `--no-package-refresh` only names it. [Deploy row](../../.claude/docs/deployment.md#deploy-only-the-changed-component), [task](TODO.md#deploy-refresh).

## Telegram inbox session

- ✅ T-103 landed at `5df09b14`. Readers `#ab-qa1` and `#ab-qa2`. The 1.0.68 window started `tg`, set a five-minute `start tg` schedule and routed non-reply messages from `#telegram/parf` to `#parf/tg@parf.us`. [Task](TODO.md#telegram-inbox-session).

## Services, secrets and configs

- ✅ T-105 (SSC1) landed at `5df09b14`. Readers `#ab-qa1` and `#ab-qa2`. The Services caption, record Locks link and [private-value guide](../../docs/03-records-service.md#non-bus-services-their-secrets-and-configs) describe the existing service record.

## Mac user install commands over SSH

- ✅ T-106b (UI.7) landed at `5df09b14`. Readers `#ab-qa1` and `#ab-qa2`. Install and upgrade manage the user PATH block in `~/.zshenv`; uninstall keeps hand-written PATH lines. In T-91, native `ssh mac agent-bus --version` returned 1.0.68.

## Mac user install

- ✅ T-89 [Rootless macOS install](user-install/README.md#user-install). The owner confirmed it was complete and live on his Mac on 2026-12-06. The tagged build and UI.6 are on the [R1.1 release checklist](TODO.md#r11-release-step).
- ✅ T-91 [Owner's Mac acceptance](user-install/TODO.md#owners-mac). W2A verified the logged-out checks, launchd handback, upgrade to 1.0.68 and native SSH PATH.
- ✅ T-110 UI.6 on the owner's Mac (W2A, 2026-12-07, ending on rc5 `fbee4ddd`). The non-admin `ab.one`, without Homebrew, ran these with no password prompt:
  - rc3: a fresh install with its daemon and runner, then uninstall.
  - An upgrade from 1.0.68 to rc4, keeping the same database, followed by recover.
  - An upgrade from rc4 to rc5, then uninstall with `--purge`.
  - The release's `tools/tmux` is linked and installed copies carry no quarantine. J218 and J221 were fixed in the run, and the kitty-absent path was not run. [Task](TODO.md#r11-release-step).

## Mac Ask AI panel

- ✅ MACP1 slices 1–3 landed at `b59098bb`, `e50cfe27` and `306b69bb`. The owner used the panel on his Mac on 2026-12-05 before 1.0.67, and W2B saw the Ask AI button and gear on 1.0.67. [Coverage and remaining native checks](macos.md#slices-and-acceptance).
- ✅ T-110 MACP1 native cases (W2A, 2026-12-07, rc2 to rc5 `fbee4ddd`).
  - Clean system-wide archive install: its jobs listen on loopback only and its links are `lrwxr-xr-x` under umask 077 (J215).
  - Two mapped users, `parf` and the dotted `ab.two`: cross-owner refusal, and `ab.two` logging out stopped only its own runner.
  - The admin MCP attaches after the 401 probe. Ask AI falls back to the CLI without it and reattaches when it returns.
  - The runtime matrix ran on Claude only: reopen, **Start again** and sign-out. The dotted realm's tmux session is found again (J216).
  - J219 and J220 were fixed in the run. [Slices](macos.md#slices-and-acceptance).

## Runner backups

Owner, 2026-10-30: runner backups moved from R1 ([backups](backups.md#scope)). Built to lead1's decisions of 2026-12-02 on the RBK1 plan check.

- ✅ RT13 the runner's `backup` verb and RBK1 its acceptance: [backing up the runner](../../docs/runner/operations.md#backing-up-the-runner), [restoring a backup](../../docs/runner/operations.md#restoring-a-backup)
  - Backup: `runner/` without `work/`, `.deploy/`, `.merged/` and `backups/`, packed and encrypted by the shared `internal/backup` (kind `runner`), written exclusively to `runner/backups/` with its sidecar, which is the answer. A link or special file, a missing `age` or no enrolled key refuses it by name.
  - Recipients: `POST /runner/backup-keys` answers only `#runner/<person>` owned by that person, with that person's enrolled keys; the call takes no field.
  - Restore: `agent-bus-runner restore <archive> --key=<file> --host=<directory>` decrypts and checks everything first, refuses a non-empty target, writes through a temporary directory, and names each package to reinstall and `.deploy/` to re-provision.
  - Checks: a restore with the Owner's key returns `runner/` exactly; an unrelated key writes nothing; no archive holds `backups/`, `work/`, `.deploy/` or `.merged/`.
  - Mutants, each failing an assertion: plaintext instead of `age`, a wrong recipient, another user's runner answered, a key in the call accepted, `backups/` backed up, no `age` check, a restore over a non-empty target, `backups` not reserved, `backup` open to any caller, a link skipped quietly.
  - Not built: [origin records](FUTURE.md#where-each-package-came-from), [`age` on macOS](FUTURE.md#runner-backups-on-macos-need-age).

## Mac setup upgrade

- ✅ MACUPG native acceptance passed in S5-mac Rev 20 on Darwin arm64, from 1.0.63 `5ed4ec82` to 1.0.66 `515bc5bc`. [Upgrade design](macos.md#mac-setup-upgrade)
  - Recovery drill: setup wrote the journal and was interrupted before stopping either job. `--recover` cleared the journal and brought the old release and desktop runner back while keeping the existing state.
  - Real upgrade and same-release setup rerun passed with another user's GUI domain absent. The daemon plist, database identity, visible records and stored and served TLS fingerprints matched. The old release and stopped-state snapshot were retained. The native protected-path check passed for `/`, `/usr`, `/Library` and `/usr/local`.
  - Runbook phases: MACUPG drill, real upgrade, rerun and native ACL check. Reader: `#ab-w1b`. [J207 Mac proof](../issues/done/2026-12/2026-12-04.md#setup)

## Ask AI

- ✅ T-83 closed with every slice complete. The panel is a Q&A thread with whole answers, browser history, no proposals, and Markdown answers with links and quotes. [Plan history](done/t83-ask-ai-thread.md).
- ✅ T-34 and T-73 closed (#ab-dir, 2026-12-04): the Web Face AI chat is the Ask AI panel. Its slices are listed below; its confinement and the macOS dedicated-profile start were superseded by T-78, and proposals by Q450. [Plan history](done/t34-ai-chat.md).
- ✅ T-83 history: the runner's journal keeps recent jobs only (six, `jobLimit`); the thread's 20-exchange history is the browser's per-person history from T-85 (`3d3a630fa`, refused-question fix `ee572fd73`).
- ✅ T-83 slice B: nothing produces an Ask AI preview or progress any more (RD220). The runner's transcript reader, the job's progress state and preview field, the bridge's progress packet and the native readers' partial text are removed; a job is accepted until it ends. A runtime that still sends a progress packet ends its session, and a saved or served job in the retired form is refused. Readers of the old path: the Web Face only.
- ✅ T-83 slice A: the Web Face panel shows only the whole answer (RD220, [Q452](resolved.md#Q452)). The Web Face drops the runner's preview before it reaches the browser, the thread shows Working… until the answer, and an interrupted question shows no partial text. The thread test and the Web Face test fail when a preview is rendered or served. RD195 went to the archive. The runner and the launchers still produce previews.
- ✅ T-78 slice 7: the [Ask AI guide](../../docs/user/ask-ai.md#start) covers the launcher session for the person and the operator, with the start refusals of the panel and of `agent-bus cli`. The CLI reference and the macOS note point at it. RD194 went to the archive, replaced by RD224.
- ✅ T-73.1 S1 added the Ask AI panel, shared CLI session path and Claude channel. Landed at `27bd2945`. Readers `#ab-qa1` and `#ab-qa2`.
- ✅ T-73.2 S2 confined the Linux runtime and added public egress through the proxy. Landed at `edc66a1e`. Writer `#ab-w2c`. Readers `#ab-qa1` and `#ab-qa2`.
- ✅ T-73.3 S3 activated the owner-bound Claude session with a dedicated profile and lifecycle controls. Landed at `24506afc`. Readers `#ab-qa1` and `#ab-qa2`.
- ✅ T-73.4 S3.1 added one-click Web Face confirmation of Ask AI proposals under the visitor’s credential. Landed at `7f3e3c1c`. Readers `#ab-qa1` and `#ab-qa2`.
- ✅ T-73.5 S2.1 added Claude job previews, owner-only history and reconnect recovery. Landed at `c406d066`. Readers `#ab-qa1` and `#ab-qa2`.
- ✅ T-73.6 S4 added confined Codex and OpenCode sessions, CLI detection and native job previews. Landed at `f98f952e`. Readers `#ab-qa1` and `#ab-qa2`.
- ✅ T-73 hardening made the profile entries a host sign-in loads runner-owned: read-only in the session and checked before each start. Readers `#ab-qa2` and `#ab-w2a`.
- ✅ T-73.7 S5a built the macOS Ask AI session: Claude under tmux as the person, sockets in the private temp directory, trust recorded for its own working directory, and `agent-bus cli`. The person's runner in macOS setup is S5b. Readers `#ab-qa2` and a Claude reader.
- ✅ T-77 The Web Face shows Ask AI only for a daemon-verified session. The anonymous route inventory checks refusal before any daemon command and permits only a credential-free identity read. Sign-in accepts the visitor's login credential, and sign-out can clear the browser cookie without a session.
  - Verification: signed-in and signed-out frames, every registered route, and every Ask AI action including job streaming and proposal confirmation. Removing a route's sign-in guard fails the permission test for that route.

- ✅ Ask AI builds no proposals (Q450, RD222; T-78 slice 6 and T-83). The runner's proposal store and its take and dismiss actions, the channel's `propose` tool, the Codex and OpenCode proposal server with its environment pair, and the panel's confirm card are removed.
  - The retired forms fail and are not answered: a `propose` packet ends the session's read, the runner refuses `take-proposal` and `dismiss-proposal` as unknown, the channel answers `propose` as an unknown tool, and the Web Face refuses `confirm-proposal` and `dismiss-proposal` with no runner call and no write. Accepting the `propose` packet again fails the session check.
  - The web-only gate shard now runs the runner's Ask AI inbox test, since the proposal authority test it ran is gone.

- ✅ T-83 slice 1 makes the Ask AI panel one chat thread, landed as main `ed52dcdc9` on the owner's order.
  - Pure checks pin the `a` key (alone, outside a field, not ending a `g` chord), the thread order with its new-session line, the box that takes text only when ready, and following the newest message only from the bottom. Rendered-page checks pin the help and terminal line inside the thread, the always-shown box and both tooltips.
  - A headless browser run of the built script against a stubbed server opened the panel on `a`, focused the box and showed the thread. Esc, the failed state and the narrow sheet were not exercised there.

- ✅ T-78 slice 1 pins the same-origin check before Ask AI can reach a runner.
  - An authenticated fixture sends one same-origin open. Wrong scheme, host or port, missing or opaque Origin, and cross-site fetch metadata all return 403 with no runner call. The only registered route is `POST /ask-ai`, and GET and HEAD return 405. Removing the same-origin guard fails on 200 where the fixture expects 403.
  - The browser cookie has `HttpOnly`, `SameSite=Strict` and `Secure` on TLS, with no persistent lifetime. The daemon expires a web session after 30 minutes without use. A daemon restart drops its memory-only sessions. [Sign-in](../../docs/05-discovery.md#signing-in)

- ✅ T-78 slice 2 requires HTTPS or a loopback Web Face bind for Ask AI. The face uses its listener configuration. On plain HTTP with a non-loopback bind, the endpoint refuses before contacting the runner, even with a loopback Host or an HTTPS forwarding header.
  - The fixture admits a loopback address reached on a different local port, as with SSH local forwarding, and a TLS listener on a non-loopback bind. Removing the guard fails on 200 where the plaintext fixture expects 403.

- ✅ T-78 slice 3 wires `ab-claude` to the runner's Ask AI bridge (`9c0906efb`). It takes `AGENT_BUS_ASK_AI_BRIDGE` with `--session-id`, and its plugin channel connects to the bridge and sends `ready`, from a checkout and from a release's channel entry. Without a bus, for another runtime or with no session id, it refuses.
  - Claude Code 2.1.335 loaded AgentBus and completed the fixture channel handshake in the offline scratch control; under `--safe-mode` it disabled the installed plugin and never started the channel.

- ✅ T-78 slice 3b: `ab-codex` and `ab-opencode` serve the bridge on the launcher's own server connection, with the bridge loop and turn tracking shared with the native readers (`ffd4935ef`). `ready` carries the runtime's session id, and the person's login is checked first: without one, the start answers `unavailable` with the sign-in mark.
  - Later slices changed what it configures: slice 6 removed the proposal tool (Q450), and Codex and OpenCode now get the client and admin MCPs as the person (B6, `3769b1bbd` and `59f23bedb`). `ab-opencode1` is gone (T-86, `a526d5d59`).

- ✅ T-78 slice 4 starts the launcher on the person's runner.
  - 4a (`5c8946a46`, `b63a2183e`): the runner starts the launcher in tmux in the person's home, never as root, by checked canonical paths on a fixed PATH, each start on a tmux socket of its own, and keeps a peer-checked bridge for the session.
  - 4b: the session lives on a lease of the web session's idle life, renewed only by panel requests and the end of a hold (`56a8d5aea`, `7e6b17ebb`). A lapse, the runner's stop action and Web Face sign-out stop it and mark a question in flight interrupted (`d4be5dc69`, `1c03e0b77`). A failed stop is reported and keeps its socket and record (`f63de365f`), and a bare `#!/usr/bin/env` runtime is refused (`01e1e27c4`).
  - Credential probes: Codex 0.173.0 reads `$CODEX_HOME/auth.json` for file-backed credentials; OpenCode 2.2.7 opens `~/.local/share/opencode/opencode.db`, which `XDG_DATA_HOME` redirects. `ab-claude --restart=1` restarted a stand-in in the same detached tmux pane.

- ✅ T-78 slice 5a: before a Claude launch, the runner asks Claude `auth status --json` as the person and refuses a signed-out Claude with the sign-in text (`1eaecafbe`).

- ✅ T-78 slice 5 makes the launcher the only Ask AI path (`3984e5990`): `AGENT_BUS_ASK_AI_LAUNCHER` is gone from `src/` and `docs/`. Slice 5b removed the Linux confined start, its native adapter and Codex relay, and the dedicated profiles with their provisioning and guide (`3d0fcfee0`, `d72cb3008`), and the macOS dedicated-profile start (`f9379e5af`).

- ✅ T-78 slice 5c: Ask AI acts as the person, with the person's full admin rights: only `--addr` is denied, and a destructive step waits for their yes in the chat (RD228, `8200c861b`). The admin MCP gets the person's token in the MCP holder's environment alone, only while the unit's own account holds its port (`140a2fe57`). Codex and OpenCode start with no bus identity (J178, `db1fb5e4f`), and since B6 they get the admin MCP too.
  - Acceptance: the T-78 closing acceptance on this node (2026-12-03 20:49) answered as parf through the admin MCP and the stripped CLI. Open follow-ups: [J179](../issues/done/2026-12/2026-12-03.md#launchers) (the admin bearer on a loopback port) and [J181](../issues/done/2026-12/2026-12-03.md#launchers) (stuck `starting`).

## Admin MCP

- ✅ T-75 [Admin MCP](admin-mcp.md#admin-mcp), approved by the owner on 2026-12-03. Landed AM1a `553d267c`, AM1b `4339a7ae`, AM1c `7ae52832`, AM2 `6351d96b`, AM3 `beafc833`, AM3b `59d4b96a` and its key replacement `b7e3cede`, AM4 `af4c1cca`, AM5 `424db693`. Writers `#ab-w2a` and `#ab-w2c`; readers `#ab-qa1`, `#ab-qa2`, `#ab-w1c`, `#ab-w2a` and `#ab-w2c`, never a slice's own writer.
  - Slices: [AM1–AM5](admin-mcp.md#build-slices). AM1, the shared capability list and its drift check, comes first.
  - Acceptance and mutants: [admin MCP acceptance](admin-mcp.md#acceptance).
  - AM1a: the list is `src/internal/capabilities/capabilities.json`, checked both ways against the route inventory and the CLI's command table.
  - AM1b: the runner dispatches from one verb table, and both help surfaces are checked against it.
  - AM1c: the Web Face's admin forms and reads take their route or verb from the list, and a test fails on a capability it offers with no form, or a form outside the list. A destructive capability needs its danger zone's `danger=1`. The runner's `read` and `write` are Web-Face-only capabilities; `runner.install`, `credential.issue` and `mount.*` are MCP-only. The packaged tree carries the list beside `VERSION`. The runner leg checks every verb in the runner's verb table both ways, and its refusal is built from that table.
  - AM2: `agent-bus-ts admin-mcp` serves a read tool for every `aiOffered` read capability, each request as its bearer token's caller, on loopback only.
  - AM3: a change tool for every other `aiOffered` capability, so every one has a tool; a destructive tool needs its target's name in `confirm`; `marks` tell apart a shared route's capabilities in both faces; each change both faces offer is checked for parity. `credential.rotate` is destructive and `credential.issue` only issues.
  - AM3b: each body capability's `allow` list is the only set of fields it sends, enforced in the shared `withMarks` for both faces, a written `bodyJSON` included; the deny lists are gone. The daemon's handlers decode named request types, and a drift check in `internal/api` reads each capability route's type from source requires one direct decode per handler, fails on a handler call it cannot resolve statically, and fails on a field, nested members included by dotted name, that no allow list, mark or `not_exposed` entry classifies.
  - AM4: the [five skills](admin-mcp.md#skills) ship through the plugin and authenticated MCP prompts from the same files. The delivery fixtures and capability check pin their text and tool names.
  - AM5: off loopback the server answers only over TLS, and then only to the names and addresses its certificate covers, loopback names included, on the scheme's port when the Host names none. Setup and a release switch check it where systemd runs it, drop-ins included, over TLS by a certificate name. Setup installs `agent-bus-admin-mcp.service` beside the web face, as its account and inside its walls, which a check keeps equal; [the user page](../../docs/admin-mcp.md#try-this-first). Claude Code (`claude mcp list`) and Codex (app-server `mcpServerStatus/list`) connected on the development node to a fixture daemon with a fixture token and throwaway client homes, with no model call, and both refused a wrong token. Cursor and Claude Desktop are documented, not run here.
  - Revision: the face stays on the current MCP SDK and revisions; it waits for Claude and Codex to support 2026-07-28 ([Q425](resolved.md#Q425), RD239).

## Linear

- ✅ LIN1 bundled [Linear](../../docs/agents/linear.md#what-it-does) for issue reads and writes. Landed at `5f79ba78`. Readers `#ab-w2a` and `#ab-w1c`.
  - The owner still needs to register the agent with its workspace, set the `LINEAR_API_KEY` Secret, configure `write_teams`, and grant caller ACLs. [Deployment instructions](../../docs/agents/linear.md#installing-it)

## Slack subscription selectors

- ✅ T-87 (`5d5e4ccb6`, 2026-12-04): Slack [`mentions=`](../../docs/agents/slack.md#forward-only-useful-errors) and [`thread-reply=`](../../docs/agents/subscriptions.md#what-each-helper-does-today) selectors, a permalink on every copy, event-driven parent lookup with a bounded roots cache; other agents refuse both selectors by name. Writer W2B.
- ✅ T-87b (`0b639d004`, 2026-12-04): [catch-up](../../docs/agents/slack.md#catching-up-after-a-disconnect) on start and every Socket Mode connection, through the live intake's `channel:ts` dedupe, the mark saved after delivery, capped with counted gaps, no timers. Nine mutants. Writer W2A, readers QA1 and QA2.

## Telegram inline buttons

- ✅ TGB1 added [inline buttons](../../docs/agents/telegram.md#buttons) to Telegram posts. Landed at `791d17ea`. Readers `#ab-w1c` (`6d0bf443f`) and `#ab-qa2` (`7e45459bc`).
  - Fake Bot API checks covered button limits, routing to the posting session, listed-user and `anyone: true` permissions, stale links, forged callback data, and polling for callback queries.
  - Repeat, concurrent and redelivered taps sent once per post. Every tap received one answer. An uncertain send closed the keyboard and prevented another send.
  - Mutant patches and failing assertions were recorded in `tmp/tg-buttons-mutants/`. Tests made no live send.
