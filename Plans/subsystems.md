# Subsystems

📌 **TL;DR:** The map [/find-issues](../.claude/skills/find-issues/SKILL.md) reviews by: each path prefix
belongs to one subsystem, the first matching row wins, and the Check column is what that subsystem's
reviewer looks hardest at. ⚠️ marks a scary one, where a reviewer looks hardest; [the list](Team.v2/roles/common.md#review-triggers) says what gets two. A letter is never changed or
reused; a subsystem whose paths are gone loses its row. Built from
[src/MODULES.md § modules](../src/MODULES.md#modules) on 2026-10-17.

| Letter | Path prefix | Subsystem | Check |
|---|---|---|---|
| A | `src/internal/core/` | ⚠️ Registry core | ACL and authority, ownership, enrolment, record kinds and the restore gate (`validateKind`), queues, delivery and counters; every walk over groups |
| B | `src/internal/auth/`, `src/internal/authkeys/`, `src/internal/keyproof/`, `src/internal/signature/`, `src/internal/directory/`, `src/internal/tlsdir/`, `src/internal/tokencmd/` | ⚠️ Authentication and keys | token minting, lifetime and rotation, sessions, `authorized_keys` parsing and locking, proof of possession, TLS pinning; secrets never logged or echoed |
| C | `src/internal/store/`, `src/internal/backup/`, `src/internal/ports/`, `src/internal/journal/`, `src/internal/activity/`, `src/internal/callstats/` | ⚠️ Storage and logs | SQLite schema and migrations, transactions, what a failed write leaves, load and restore, log contents |
| D | `src/internal/envfile/`, `src/internal/protocol/`, `src/internal/jsonshape/` | ⚠️ Parsers and wire | names, records and envelopes as JSON, the env-file syntax; input bounds, refusals that name without echoing |
| E | `src/internal/api/`, `src/internal/duallisten/`, `docs/09-daemon-api.md` | HTTP API | routes, credential extraction, error contract, client dial, TLS sniffing |
| F | `src/cmd/agent-bus-runner/`, `src/internal/sandbox/`, `src/internal/cgroup/`, `src/internal/script/` | ⚠️ Runner and process boundary | exec, environment delivery, sandbox and cgroup limits, privilege, kept processes, reload and stop |
| G | `src/cmd/agent-bus-setup/`, `src/cmd/agent-bus-admin/`, `src/maintenance/`, `src/build.sh`, `src/git-install.sh`, `src/git-install-agents.sh`, `src/git-install-agents.test.sh`, `src/package.sh`, `src/release.sh`, `src/npm-pack.sh`, `src/npm-pack.test.sh`, `src/npm/`, `src/release-sign.sh`, `src/release-verify.sh`, `install.sh`, `.github/workflows/` | ⚠️ Setup, install and release | runs as root: file modes and owners, systemd units, idempotence, build stamping |
| R | `src/internal/lightclient/`, `src/internal/busclient/` | ⚠️ Light client | which session is which, tokens kept in memory only, one delivery in hand, state handed over at a crash or a stop, one session's fault kept from the others |
| H | `src/cmd/`, `src/internal/`, `docs/06-launchers.md` | Daemon, CLI and small modules | `agent-busd`, `agent-bus`, token verb, locks, display, version and process titles; CLI help against behaviour |
| I | `src/web/` | Web face | forms and redirects, `returnTo` allowlist, CSRF and caching, what a page claims against the daemon |
| J | `src/mcp/`, `src/plugin/`, `src/launchers/`, `src/internal/launcher/`, `src/internal/agy/`, `src/internal/codex/`, `src/internal/opencode/`, `src/internal/runtimeserver/` | MCP face and launchers | tool contracts, session files, receipts and routing, launcher arguments |
| K | `src/clients/` | Client libraries | the six languages against the protocol and each other, examples and KV checks run, MIT licensing |
| L | `src/agents/` | Bundled agents | Slack, Telegram, debug and the standalone agents: secrets, parsing, reconnects, root installs and what Configuration may widen; each agent has its own version and release day in its `agent.json`, the pack's `src/agents/VERSION` is deploy bookkeeping, and the pack has its own shards (`src/agents/smoke.sh`) |
| Q | `src/container/` | ⚠️ Container image | runs as root until it drops to each role's account: volume ownership, archive verification, a sandbox refused never downgraded |
| M | `src/acceptance/`, `src/smoke.sh`, `src/smoke-process.sh`, `src/` | Tests and harness | checks that cannot fail, the mutation-first shapes, shard isolation, scratch in tracked paths |
| N | `docs/`, `README.md`, `AI-SETUP.md`, `.claude/docs/WRITING.md`, `CHANGELOG`, `LICENSE.md`, `licenses/NOTICE.md` | Current docs | built against pending, canonical homes, links and anchors, docs against code |
| O | `Plans/` | Plans | lifecycle, question and decision migration, IDs, item markup, stale status |
| P | `.claude/`, `CLAUDE.md`, `AGENTS.md`, `.gitignore` | Agent configuration | skills and repo rules against how the repo actually works |
