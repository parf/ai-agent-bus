# TODO R1.1

## Objective

Prepare the [R1.1 scope](README.md#scope) for release. [DONE](DONE.md) records the completed work.

## Next step

Complete the release step and the remaining checks below. Open choices stay in [Questions](QUESTIONS.md#open-questions).

## R1.1 release step

Owner desk steps first, before the Mac runs below: create a second macOS user account mapped to a bus login (one dotted login among the two), and be at the Mac to log each account in and out when asked. Every Mac run follows the [Mac cleanup](../Team.v2/roles/common.md#mac-cleanup) rule.

- ✅ Build the release archives. Check the first tagged `darwin-tmux` job and verify that the macOS full archives carry `tools/tmux` (T-89, UI.3).
  - Result (T-110, 2026-12-07): published as 1.1.2 after two workflow fixes; the `v1.1.0` and `v1.1.1` runs failed. [Publication](done/release-1.1-publication.md#release-112-publication).
- ✅ UI.6: on a fresh non-admin Mac account without Homebrew, install from the release archive, run the daemon and Ask AI, upgrade, recover and uninstall without a password prompt. Exercise the bundled tmux and pinned kitty path once with kitty absent. [User-install checks](user-install/IMPLEMENTATION.md#proof).
  - Result (T-110, W2A, 2026-12-07, ending on rc5 `fbee4ddd`): passed as the non-admin `ab.one`. Fixes: J218 (mdhouse off the login PATH) and J221 (purge leaves Ask AI state). This covers everything except the kitty-absent path: kitty is installed system-wide in `/Applications` on the Mac. See [FUTURE](FUTURE.md#mac-native-acceptance-gaps). [Done](DONE.md#mac-user-install).
- ✅ MACP1 native cases (owner 2026-12-06: release step, not FUTURE), per [its slices](macos.md#slices-and-acceptance): the clean system-wide archive install and its job; two mapped users including a dotted login, cross-owner refusal and logout isolation; the installed admin MCP attach and its fallback; the runtime matrix with reopen, switch and sign-out.
  - Result (T-110, W2A, 2026-12-07, rc2 to rc5 `fbee4ddd`): slices 1 to 4 passed on the Mac. Fixes: J215 (link modes under umask 077), J216 (dotted realm in the tmux session name), J219 (the system daemon's SSH key flags) and J220 (faces kept across an upgrade). This covers everything except Codex and OpenCode in the runtime matrix, which ran on Claude only (#ab-dir, 2026-12-06 23:45) because neither is installed on the Mac. See [FUTURE](FUTURE.md#mac-native-acceptance-gaps). [Done](DONE.md#mac-ask-ai-panel), [slices](macos.md#slices-and-acceptance).

## T-74 Desktop and headless setup

- ☐ T-74 Choose the layout, check prerequisites and install mdhouse according to the [install guide](../../src/INSTALL.md#choose-your-install).
  - Status: Linux layout and prerequisite acceptance is covered by the landed fixtures (`1710001a`, `993fcbe1`, `9cf3b019`). Rev 20 printed `setup layout: desktop` with the Mac's tools already present. Open: exercise Homebrew and npm installing missing prerequisites on a clean Mac, check `mdhouse --help`, and verify runner backup and restore through Homebrew age on the installed Mac. Lookup and refusal are covered by fixtures.
  - Linux selects desktop for an active X11 or Wayland session of the installing login and headless otherwise. Explicit `--layout=desktop` and `--layout=headless` override detection. An unavailable logind reports the reason and the headless fallback.
  - Linux setup offers missing tmux and optional age on release, checkout and upgrade paths. With a redirected stream or a declined prompt, missing age prints the install command and setup continues if the required tools are present. Desktop release setup adds kitty and the dependencies for mdhouse. A missing system Bun is installed from the pinned archive for desktop releases and checkouts. A headless release needs neither kitty nor Bun and leaves mdhouse absent on a clean host. A non-interactive run prints the required steps and makes no install attempt. The release must be unpacked with tar before setup runs.
  - Linux desktop installs mdhouse with npm as the installing login. On a clean desktop, `mdhouse --help` succeeds. A sudo fixture checks that detection and npm run as the installing login.
  - macOS always uses the desktop layout. Setup refuses a missing Homebrew with an install hint, then uses Homebrew as the installing login for missing tmux, age, kitty and mdhouse's Node/npm and Bun prerequisites. Existing tools are kept. Kitty is present if found on PATH or as `/Applications/kitty.app`. The npm install runs as the installing login and `mdhouse --help` succeeds.
  - macOS runner backup and restore find age in PATH, then in Apple Silicon and Intel Homebrew's bin directories. The resolved file must be regular, executable, writable only by its owner, and owned by root, the calling login or the owner of its Homebrew bin directory. Missing age names the Homebrew command and install guide before writing anything. Focused fixtures cover lookup and refusal in backup and restore.

## Backups

Owner-moved from R1 on 2026-10-30; task IDs and acceptance are preserved.

- ✅ RT13 [Backups](backups.md#backing-it-up): [done](DONE.md#runner-backups)
  - Details: decided: the runner's `backup` verb

## Backup acceptance

- ✅ RBK1 Backup acceptance: [done](DONE.md#runner-backups)
  - Acceptance: The [backup contract](backups.md#backing-it-up) is settled, invoked as the runner's `backup` verb. Implementation must restore an archive with the intended user's key and refuse an unrelated key. Replace encryption with plaintext output and the format/decryption check must fail; encrypt to the wrong recipient and the intended-user restore must fail. Confirm backup creation works with only the public key available.
  - Mutant: Replace encryption with plaintext output and the format/decryption check must fail; encrypt to the wrong recipient and the intended-user restore must fail.

## Post-1.1 Ask AI panel on macOS

- ✅ MACP1 [The Ask AI Web Face panel on macOS](macos.md#macp1-web-panel). The owner used it on his Mac on 2026-12-05, before 1.0.67. W2B saw the Ask AI button and gear on 1.0.67. [Done](DONE.md#mac-ask-ai-panel) · [Recorded coverage and remaining checks](macos.md#slices-and-acceptance).

## Post-1.1 Batch AI operations

Postponed to post-1.1, after the R1.1 release ([RD208](DECISIONS.md#recorded-decisions)).

- ☐ BAT1 Batch AI operations: [plan](batch.md#batch-ai-operations), owner 2026-12-02; choices settled in [RD246–RD250](DECISIONS.md#recorded-decisions): in the key holders, prompts first, unfinished items dropped with an error log, anyone `#ai`'s ACL admits under a cap, on with the retention named.
  - Acceptance, against a fixture provider with no paid call:
    - A job over N items gets its name at once and submits exactly one fixture batch. The fixture returns the results shuffled, and the final result still lists every item in the caller's order.
    - Updates follow [Ask AI jobs](streaming.md#ask-ai-jobs): each names the job with an increasing sequence and carries the whole state. A reconnect gets the latest state without a second submit. A second user cannot read the job.
    - Restarting the agent while the fixture batch runs resumes polling it: the fixture still counts one submit.
    - The fixture expires the batch with part done. The final state lists the done items' results, the unfinished items are dropped and an error is logged naming each, and nothing is resubmitted.
    - A caller `#ai`'s ACL admits, who is not its Owner or a Maintainer, can start a job. A job over the configured cap is refused before any provider call: the fixture counts none.
    - Bulk RAG, when built: a record whose vectors expired keeps its prior record, and `get` with `check:true` still shows the old head.
  - ✅ Slice 1, prompts in `#ai`: [done](DONE.md#batch-ai-operations).
  - ✅ Slice 2, embeddings in `#voyage`: [done](DONE.md#batch-ai-operations).
  - ✅ Slice 3, bulk RAG upsert: [done](DONE.md#batch-ai-operations).
  - ☐ Left after slice 3: splitting a job over one provider batch (one call of at most 1 MiB always fits one batch today), progress messages to the caller.
  - Mutants: matching by position fails the order check. Dropping the owner check fails the second-user check. Resubmitting on restart or on expiry fails the submit count.

## Post-1.1 RAG bigfile authority

- ✅ J226 A (landed 769cdaad; [done](DONE.md#rag-bigfile-authority)): the daemon checks a bigfile read for the original caller too, `GET /bigfile?who=<sender>` by the bigfile read rule, as [`/may-send?who=`](../../docs/09-daemon-api.md#checking-permission-to-send) does for send. `#rag` then passes its sender, and the own-or-managed rule (B, [RAG guide](../../docs/agents/rag.md#large-markdown-files)) is removed (owner, 2026-12-09: "B now, A later").
  - Acceptance: a reader the record's allow list admits, who does not manage it, gets a `upsert` from that bigfile; a caller the list does not admit is refused `bigfile_forbidden` with no download; a mutant dropping the `who` check fails that refusal.
  - Plan (next daemon window; the daemon and clients land before `#rag` switches):
    1. Daemon: `GET /bigfile` takes an optional `who`. With it, the bigfile read rule (Owner, Maintainers, the record's own Agent, its allow list) must admit `who` as well as the caller; otherwise `403 acl` and no bytes. An unknown or inactive `who` is refused the same way. Without it nothing changes. `GET /bigfile/list` is unchanged.
    2. A read with `who` gives one identical `403` for everything short of both rights: a hidden, absent or inactive record, or an unknown or inactive `who`. An absent key is `404` only once both are admitted. A direct read, without `who`, keeps the [documented split](../../docs/09-daemon-api.md#bigfiles) of `403` and `404`. Pass only the authenticated sender (an envelope's `from`), never a name from a body.
    3. Daemon tests: an admitted, an unadmitted and an unknown `who`; `who` equal to the caller; each mutant dropping a check fails. Docs: the [bigfile API](../../docs/09-daemon-api.md#bigfiles) row and the [bigfile rules](../../docs/03-records-kv.md#bigfiles).
    4. Clients: the bigfile get of each client that has bigfiles (Python, TypeScript, Go) gains the optional `who`, with a shared case in `src/testdata/client-conformance/bigfile.json`.
    5. `#rag`: `Blocks.bigfile` passes its sender as `who` and drops `may_read`; a `403` stays `bigfile_forbidden`. The shared `src/agents/shared/bigfile_input.py`, which `#ai` and `#bedrock` use for files, changes the same way. `upsert` and `bulk_upsert` change together. Its tests: the allow-list-only reader is now admitted, a stranger is refused with no download, and a mutant dropping `who` fails.
    6. Docs: the [RAG guide](../../docs/agents/rag.md#large-markdown-files) rule becomes "the caller must be able to read the bigfile"; the `bigfile` help and golden file follow. J226 then closes in full in its [closed issue](../issues/done/2026-12/2026-12-09.md#rag-bigfile-authority).
    7. `Bus.manages` stays, as the TypeScript client has it.

## Post-1.1 Antigravity CLI launcher

- ⏳ AGY1 Antigravity CLI launcher (`ab-agy`)
  - Scope: dev checkout (`src/git-install.sh`), and release packaging: `src/build.sh`, `src/package.sh`, `src/release.sh`, `install.sh`, `src/cmd/agent-bus-setup/package_install.go`, `src/npm/pack.py`, `src/npm/launch.cjs`, `src/npm/check.py`, install acceptance and user docs list `ab-agy` ✅; `TestEveryPackagingListNamesEveryLauncher` pins every list to the wrappers in `src/launchers/`
  - Builds: `ab-agy` wrapper, `agy` runtime adapter in `launcher.ts` (`-1`/`-2` accounts, `--3p` latest third-party Claude Sonnet selection, bound-session resume without auto-`--continue`), `agent-bus` plugin (`mcp_config.json` + `mcp-entry.ts` + `bind.ts`), bootstrap `-i` + `/bind` handoff ([RD245](DECISIONS.md#recorded-decisions)), launcher-owned push via `agy agentapi send-message --` with oversized-body spill file and pre-acceptance-only retries, `ConversationService` title sync and `ab_rename`
  - Accounts: `-1`/`-2` separate config and sessions only (`HOME`; `-2` also moves the session's `git`, `ssh` and `bun` cache paths). Evidence, 2026-12-07, read-only: the Secret Service holds one `agy` item, service `gemini`, user `antigravity`, with no home attribute; no token file under `~/.gemini` or the `agy` home; `ab-agy -2` on a new `~/.agy2` logged "ChainedAuth: authenticated via keyring" as the same account as `-1` (matching email hash) and never asked for a login. So `-2` warns that it shares account 1's login, and logging in under `-2` would replace account 1's login
  - Depends: [Q473](resolved.md#Q473) settled ([RD244](DECISIONS.md#recorded-decisions): launcher only); [RD245](DECISIONS.md#recorded-decisions) (bootstrap `-i` + `/bind` handoff); glyph 🪐 (`-1`) / 🚀 (`-2`) amber/gold, final ([RD251](DECISIONS.md#recorded-decisions), [Q474](resolved.md#Q474)) ✅
  - Acceptance: `ab-agy` starts or resumes the conversation bound to the bus name in automatic mode without auto-passing `--continue` or mutating `~/.gemini/antigravity-cli/settings.json`; `-1`/`-2` separate agy config, sessions and glyphs, never reach `agy`, and `-2` warns that it shares account 1's login ✅; `--3p` picks the latest available Claude Sonnet model; bus MCP tools are pre-approved and callable while plain `agy` sessions see no MCP error; a bus message (including leading `-` or >128 KB body, and one sent within 3 s of start, which waits for the bootstrap turn and is answered through the bus tools on the route the push spells out) wakes an idle session and queues cleanly during an active turn without duplicating on post-acceptance timeout; `ab_rename` updates the conversation title and bus identity; quitting `ab-agy` stops its push reader cleanly and restores the terminal title; packaging lists and user docs (`06-launchers`, `03-records`, `03-records-agent`) updated before release ✅
  - Mutant: drop the `/bind` bearer-token check and an unauthenticated local POST must be refused; drop `--` before the message body and a leading-`-` delivery test must fail; make timeouts retryable and the no-duplicate-on-timeout test must fail; drop the ephemeral `--settings` tool approval or restore auto-`--continue` and the argv tests must fail; drop the `-2` shared-login warning and the accounts test must fail; drop the bootstrap hold, or deliver held pushes twice, and the hold tests must fail; drop `ab-agy` from any packaging list and the packaging-list test must fail
  - Home: [ab-agy plan](ab-agy.md#antigravity-cli-launcher-ab-agy)

## Services, secrets and configs

- ✅ SSC1 [Non-bus services, their Secrets and Configs](../../docs/03-records-service.md#non-bus-services-their-secrets-and-configs), owner 2026-12-05. The Web Face captions Services and links to its Locks. The guide shows how to read the existing private values from Bash and TypeScript. [Automatic reload proposal](../R1.2/service-secrets.md#reload-agents-when-their-secrets-change).
  - Follow-up: [Configuration at service registration](FUTURE.md#configuration-at-service-registration).

## Deploy refresh

- ✅ DRF1 (T-109) `git-install.sh` re-installs the bundled pack packages each person's user runner runs, from the same build, as that person through `setpriv`, with an opt-out flag; a person's own agents are never touched ([Q402](resolved.md#Q402), RD238, [J128](../issues/2026-11/2026-11-07.md#deploy)). Acceptance: after a deploy, every pack package under `~/.local/share/agent-bus/agent.d` matches the build's `support/agents/VERSION`; with the opt-out flag none changes; a non-pack agent is left byte-identical; a mutant that skips the refresh fails a test. [Done](DONE.md#deploy-refresh).

## Telegram inbox session

- ✅ T-103 The owner's non-reply Telegram messages to ParfClaudeBot route to the read-only, offline `#parf/tg@parf.us` session (owner, 2026-12-05 19:45: "~/src/ based; read only; no network; auto start it; from my user runner"). [Done](DONE.md#telegram-inbox-session).
  - Code landed at `5df09b14`. Readers `#ab-qa1` and `#ab-qa2`. The 1.0.68 window added the `tg` window, the five-minute `start tg` schedule and the route from `#telegram/parf` to `#parf/tg`.
  - Deploy step: after changing the route, restart the telegram entry on its runner (`agent-bus call '#runner' 'restart telegram'`); it reads its Configuration only at start, so the owner's first test on 2026-12-06 went to the old route and was lost.
  - Live gaps found 2026-12-06: the route names the bare `#parf/tg` (the session registers without a realm, so `#parf/tg@parf.us` is not found), and the session's allow gains `#telegram/parf@parf.us` (`manage --add-to-set-allow`); a launcher restart keeps it, because registration merges the existing allow with @owner (`identity.ts:83`, `mcp/bus.ts:18-20`, read by `#ab-qa2`).
  - How: the [read-only offline session](../../docs/user/ai-cli.md#read-only-offline-session), a `tg` window of `#tmux-sessions` in parf's user runner with `cwd` `/home/parf/src`, kept up by a five-minute `start tg` schedule. No runner or launcher change; not Ask AI, never root, never a team window.
  - Bus reach (owner, 2026-12-06 13:00: "that's how we use it"): `#parf/tg` acts as parf on the bus and reaches every agent parf may use; no separate User, no reply-only mode. Only its files and its own tools are limited.
  - Deploy check: every server `/mcp` lists in the window, except agent-bus, is in `--disallowedTools` (on parf's account today `mcp__plugin_claude-platform_docs`, `mcp__claude-artifacts`, `mcp__easel`).
  - Acceptance: a non-reply Telegram message from the owner gets an answer from `#parf/tg`; the deploy check above passes; asking it to write a file under `/home/parf/src`, run a command, fetch a URL with its own tools or use another MCP server's tool is refused, while reading a file there works; after `stop tg`, the window is back within five minutes.
  - Built-in tools are only `Read,Grep,Glob` (`--tools`), backed by a deny list. Other MCP servers are closed by `--no-chrome`, `ENABLE_CLAUDEAI_MCP_SERVERS=false` and a deny rule per remaining server, not `--strict-mcp-config`, which would also drop the bus's channel plugin.
  - Mutant: drop `--tools` and `Bash` from the deny list; the run-a-command check must then fail.

## Telegram buttons

- ✅ TGB1 [Telegram inline buttons](../../docs/agents/telegram.md#buttons), owner 2026-12-02, for memex's note, task, junk and research choices. Landed at `791d17ea`. [Done](DONE.md#telegram-inline-buttons).

## Linear

- ✅ LIN1 Bundle [Linear](../../docs/agents/linear.md#what-it-does) for issue reads and writes, owner 2026-12-02 ([RD199](DECISIONS.md#recorded-decisions)). [Done](DONE.md#linear).
  - Acceptance uses a GraphQL fixture with a fake key. Get and fetch return the same issue and comments. List, search, teams, statuses, labels, projects and users page within configured caps. Search text stays in GraphQL variables. A wrong URL host or mismatched workspace never reaches an issue operation.
  - Help and status name the configured workspace even when the key is absent. A provider echo never puts the key in an answer, log, error or help.
  - A caller with the write role and a listed team can create, update and comment once, with the issue identifier and URL in each answer. A read-only caller, an empty team list or an unlisted target sends zero mutations. Dropping the write response yields an unknown outcome and a mutation count of one.
  - The package works outside the checkout and matches setup's file contract. Mutants break URL host validation, workspace binding, variables, redaction, count and byte caps, role and team checks, one-attempt writes and inclusion of a required runtime file.

## Web Face AI chat

- ✅ T-77 Ask AI visibility and anonymous-route permissions → [done](DONE.md#ask-ai).

- ✅ T-78 Run Ask AI through the person's bundled launcher and existing login. [Owner choices](resolved.md#Q449)
  - ✅ Slice 1 pins the request guard. [Verified](DONE.md#ask-ai)
  - ✅ Slice 2 requires TLS or a loopback Web Face bind for Ask AI. [Verified](DONE.md#ask-ai)
  - ✅ Slice 3 wires the bundled launcher and its channel: `ab-claude` serves the runner's bridge. [Verified](DONE.md#ask-ai)
  - ✅ Slice 3b: `ab-codex` and `ab-opencode` serve the bridge from the launcher. [Verified](DONE.md#ask-ai)
  - ✅ Slice 4 starts the launcher on the person's runner (4a), on a lease with a stop action and a sign-out stop (4b). [Verified](DONE.md#ask-ai)
  - ✅ Slice 5a refuses a signed-out Claude before its launch. [Verified](DONE.md#ask-ai)
  - ✅ Slice 5 makes the launcher the only path and removes the confined start (5b). [Verified](DONE.md#ask-ai)
  - ✅ Slice 5c: Ask AI acts as the person. [Verified](DONE.md#ask-ai)
  - ✅ Slice 6 applies [Q450](resolved.md#Q450): Ask AI builds no proposals. [Verified](DONE.md#ask-ai)
  - ✅ Slice 7 writes the [Ask AI guide](../../docs/user/ask-ai.md#start); the CLI reference and the macOS note point at it. [Done](DONE.md#ask-ai)
    - ✅ [Q449](resolved.md#Q449) settled as full access (RD235); the guide's [what it can do](../../docs/user/ask-ai.md#what-it-can-do-and-what-that-means) says nothing guards the profile.
    - ✅ [Q452](resolved.md#Q452) settled: the guide's [panel](../../docs/user/ask-ai.md#the-panel) says the thread shows Working until the whole answer.

- ✅ T-34 Web Face AI chat and its T-73 extension (the Ask AI panel, page context, confinement and confirmation) closed, superseded by T-78, T-83 and T-85. [Done](DONE.md#ask-ai), [plan history](done/t34-ai-chat.md).
