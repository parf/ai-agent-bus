# Light client

📌 **TL;DR:** Every AI session now costs two bun processes of ours. Replace them with one backend per user, started on demand, and very small connectors for the `ab-*` commands, Claude channels and other apps. It extends the settled [Go-only client](TODO.md#go-only-client). Owner direction of 2026-12-22, nothing built; it is written in Go, for Linux and macOS first; every session reaches the backend through a local connector over a Unix socket.

## Why

- A session should fit a home machine or a small VPS, not only a large server.
- Many open sessions fill the process list and make a problem hard to find.
- A client-only installation should not carry a JavaScript runtime.

## What it costs today

Measured 2026-12-22 on the development node with 43 launchers and 42 faces running; averages, private memory.

| Process per session | Memory | Job |
|---|---|---|
| The runtime (`claude`) | 103 MB | not ours |
| Launcher, on bun | 12 MB | name, resume, restart, reset, delivery for three runtimes |
| MCP face, on bun | 18 MB | tools, resources, delivery to Claude |

- Bun's own code adds about 35 MB once, shared by all sessions. Its program is 159 MB on disk; the `agent-bus` CLI is 11 MB.
- Five sessions therefore cost about 185 MB of bun.

## The shape

| Part | How many | Job |
|---|---|---|
| Backend | one per user, started by the first connector that needs it, gone when idle | everything that thinks: names, resume, tools, resources, delivery, reset, watching sessions |
| `ab-*` connector | one per session | holds the terminal, starts the runtime, starts it again when the backend says so |
| Session connector | one per session, in every runtime | passes tools, and for Claude also channel messages, between the runtime and the backend over the Unix socket, nothing else |

- Connectors hold no bus rules, so an upgrade normally changes only the backend.
- A new app needs a connector, never its own copy of the client.

## What you get

| Five Claude sessions | Today | With the backend |
|---|---|---|
| Our processes | 10 on bun | 11 small: the backend, five `ab-*`, five channel |
| Memory | about 185 MB | about 35 MB, an estimate: 20 MB backend, 1 to 2 MB per connector |
| Bun in a client installation | yes | no |

- Other runtimes use the same connector for their tools; there is no network port ([№Q482](resolved.md#Q482)).
- One place to upgrade, restart and look for a problem.
- The web face, `#slack` and `#telegram` stay on bun and are outside this plan.

## Limits found

- **Claude needs a local child for channels.** Its [channel reference](https://code.claude.com/docs/en/channels-reference) says Claude Code starts a channel as a subprocess and speaks over stdio, so each Claude session keeps one thin channel connector. Direct HTTP works for ordinary tools ([trials](#direct-connection-trials)).
- **The `ab-*` command cannot exit after start.** It relaunches the runtime after a crash or a reset and restores the terminal, which needs a parent in that terminal. Its other work moves to the backend: identity, bindings, control hooks, and delivery to Codex, OpenCode and agy.
- **Codex and OpenCode connect directly to a local HTTP tool server** with per-session bearer credentials, needing no stdio tool subprocess ([trials](#direct-connection-trials)). **agy** connects over HTTP too, though its shared `mcp_config.json` needs a per-session credential mechanism before dropping its plugin connector.
- **One crash reaches every session.** Today it reaches one. The [rules](#rules-for-the-backend) below answer this.

## Study results

Completed 2026-12-22 (LC.0, no product code).

### Launcher job homes

Measured across `src/launchers/*.ts` (3,766 prod lines, 5,822 test/smoke) and `src/mcp/*.ts` (4,778 prod lines, 5,212 test/smoke).

| Current job and modules | Home | Why |
|---|---|---|
| CLI flags (`--descr`, `--tag`, `--fresh`, `--take-over`, `--restart`, `-2`..`-5`, `--3p`, `--version`, `--help`) (`launcher.ts`, `restart.ts`, `tags.ts`, `description.ts`) | `ab-*` connector | Reads caller arguments and hands validated options to the backend |
| Foreground runtime spawn, signal forwarding, `--restart` backoff, relaunch after reset, process-group cleanup (`launcher.ts`, `restart.ts`) | `ab-*` connector | Must remain the runtime's parent inside the user's terminal |
| Terminal title, palette, kitty/Konsole/tmux styling, state glyphs (`❓`, `🟥`, `🔇`), exit restore (`terminal.ts`) | `ab-*` connector | Needs direct access to the caller's TTY and mux; restores even when the backend is down |
| Pre-launch host setup: Claude folder trust, auto-mode notice, channel plugin install, agy plugin install, Codex/OpenCode local server start and listener check (`claude-trust.ts`, `claude-launch.ts`, `plugin-steps.ts`, `agy-plugin.ts`, `runtime-listener.ts`, `runtime-auth.ts`) | `ab-*` connector | Owns local child processes, private run dir and runtime binaries; backend supplies session URLs/tokens |
| Session discovery, resume selection, binding locks, identity claim, rename, fork naming, idle release (`sessions.ts`, `identity.ts`, `local.ts`, `state.ts`) | Backend | Pure bus and state-dir rules; one owner removes cross-launcher races |
| Control endpoint (`/rename`, `/fork`, `/label`, `/state`, `/bind`, `/reset`) (`control.ts`, `claude-hooks.ts`, `state-events.ts`) | Backend | Replaces one loopback HTTP listener per session; forwards terminal/TUI actions to the connector |
| MCP tools, resources, bigfile fence, person mode, session help/image asks (`server.ts`, `resources.ts`, `bigfile-fence.ts`, `person.ts`, `session-help.ts`, `session-images.ts`, `bus.ts`, `messages.ts`) | Backend | One Go server shares the CLI's bus client and TLS pinning; reached through the session connector |
| Claude channel stdio bridge (`notifications/claude/channel`) (`server.ts`) | Channel connector | Claude Code requires a local stdio subprocess for channels; connector only forwards stdio to the backend |
| Push delivery loops, retry/held notices, Codex App Server / OpenCode HTTP / agy adapters, face-absence watch (`push.ts`, `push-binding.ts`, `codex.ts`, `opencode.ts`, `agy.ts`, `face-mark.ts`) | Backend | One process watches every session's inbox and delivers; connector prints unsent notices on quit after drain |
| Ask AI bridge, native turns and `admin-mcp` (`ask-ai.ts`, `ask-ai-*.ts`, `admin-mcp.ts`) | Stays outside LC.1–LC.2 | Separate privilege/bridge lifecycle; `admin-mcp` stays beside the web face on bun; Ask AI launcher cutover decided at LC.3 |

### Direct connection trials

Tested 2026-12-22 in `tmp/` against a local Go Streamable HTTP MCP server (`http://127.0.0.1:<port>/mcp`, requiring `Authorization: Bearer <token>`, returning `405` on `GET` and `204` on `DELETE`) backed by an isolated `agent-busd`, with `AGENT_BUS_SESSION_FILE`, `AGENT_BUS_TOKEN` and `AGENT_BUS_NAME` unset and a clean throwaway `HOME` per runtime (no credentials copied or linked). All `tmp/` trial files were removed afterwards.

| Runtime (tested version) | Verdict | Command | Observed output and server log |
|---|---|---|---|
| **Claude Code** (`2.1.355`) | **HTTP handshake & `tools/list` proven;** `tools/call` unproven (needs login); channels still need stdio connector | `claude -p "hi" --strict-mcp-config --mcp-config "$HOME/mcp.json"` with `type: "http"` and `headers.Authorization: "Bearer ${LC0_TOK}"` (plus `claude mcp add --transport http`) | Client printed `Not logged in · Please run /login` (exit 1). Before exiting, server logged `auth=OK` (`${LC0_TOK}` expanded), `server/discover` (`2026-07-28`), `initialize` (`2025-11-25`, `ua="claude-code/2.1.355 (sdk-cli)"`), `notifications/initialized`, `GET /mcp` (`405`), and `tools/list`. (`claude mcp get lc0` timed out without connecting in the unauthenticated home) |
| **Codex** (`0.179.0`) | **Direct HTTP tools & resources proven** via `codex app-server`; `tools/call` unproven (needs login) | `codex mcp add lc0 --url <url> --bearer-token-env-var LC0_TOK`; `codex app-server -c 'mcp_servers.lc0={url="<url>",bearer_token_env_var="LC0_TOK",enabled=true}'` (`initialize` + `mcpServerStatus/list`); `codex exec` | `codex mcp list` showed `enabled · Bearer token`. `codex app-server` sent `auth=OK`, `initialize` (`2025-06-18`, `ua="codex-mcp-client/0.179.0"`), `notifications/initialized`, `GET` (`405`), `tools/list`, `resources/templates/list`, `resources/list`, `DELETE` (`204`); `mcpServerStatus/list` returned `lc0-trial-backend` and `lc0_bus_status`. `codex exec` exited 1 (`Not logged in`) |
| **OpenCode** (`v2.6.3`) | **Full end-to-end `tools/call` proven** (no login needed) | `OPENCODE_CONFIG_CONTENT='{"mcp":{"servers":{"lc0":{"type":"remote","url":"<url>","headers":{"Authorization":"Bearer {env:LC0_TOK}"}}}}}' opencode run "Call the lc0_bus_status MCP tool and print its exact text result."` | Client expanded `{env:LC0_TOK}` (`auth=OK`), sent `server/discover` (`2026-07-28`), `initialize` (`2025-11-25`, `ua="opencode/latest/2.6.3/cli"`), `notifications/initialized`, `GET` (`405`), `tools/list`, `tools/call` (`lc0_bus_status`), `DELETE` (`204`), and printed the isolated `agent-busd` response `http 401: {"error":"bad token","kind":"credential"}` (exit 0) |
| **Antigravity** (`agy 1.6.1`) | **Unproven without a login** (direct HTTP & `tools/list` ran only with the host keyring login; per-session credential isolation unproven) | `agy mcp add --type http --header "Authorization: Bearer <tok>" lc0 <url>`; `agy mcp list`; fresh `agy --no-server --print-timeout=15s -p="list your mcp tools"` under `env -i` in throwaway `HOME` | `agy mcp list` showed `lc0 http enabled <url>`. Fresh `agy` sent `auth=OK`, `server/discover`, `initialize` (`2025-11-25`, `ua="antigravity-client/1.6.1"`), `notifications/initialized`, `tools/list`, `DELETE` (`204`) and printed `lc0_bus_status` (exit 0). Caveats: a blank `HOME` does not separate the OS keyring ([AGY1](../R1.1/TODO.md#post-11-antigravity-cli-launcher)), so `agy` reached `tools/list` only via the host account's keyring login (no credentials were copied; without a login it is unproven), and `agy mcp add` writes a static header into shared `$HOME/.gemini/config/mcp_config.json`; per-session header isolation stays to verify in LC.2 |

#### Direct connection conclusions

History: these trials informed [№Q482](resolved.md#Q482), which chose a connector for every runtime instead.

| Runtime | Connects directly | What it means for its connector | Login step to prove the rest |
|---|---|---|---|
| **Claude Code** | **Yes** (handshake + `tools/list`) | Tools can use direct HTTP, but channels still require one thin Go stdio channel connector per session | Owner runs one logged-in `tools/call` check in LC.1 |
| **Codex** | **Yes** (handshake + `tools/list` + `resources/list` via `codex app-server`) | Zero MCP tool subprocess per session; `ab-codex` passes the backend URL and per-session `bearer_token_env_var` | Owner runs one logged-in `tools/call` check in LC.2 |
| **OpenCode** | **Yes** (end-to-end `tools/call` proven without login) | Zero MCP tool subprocess per session; `ab-opencode` passes the backend URL and `{env:...}` bearer header | None — already proven end to end |
| **Antigravity (`agy`)** | **Unproven** (reached `tools/list` only via host OS keyring; [AGY1](../R1.1/TODO.md#post-11-antigravity-cli-launcher)) | Keep a thin Go stdio connector inside the agy plugin unless per-session HTTP header isolation is proven | Owner tests per-session HTTP header isolation and one `tools/call` on a logged-in `agy` account in LC.2 |

### Backend startup

- **Linux (tested 2026-12-22):** **On-demand self-spawn under `flock` with pre-bound Unix socket handoff (`setsid` + `SO_PEERCRED`),** using `$XDG_RUNTIME_DIR/agent-bus/client.sock` (fallback `$XDG_STATE_HOME/agent-bus/client.sock` in a `0700` dir) and `client.lock`.
  - Why this over `systemd --user` socket activation: requires no unit install and works on every Linux host, including containers, headless SSH without `pam_systemd`, and degraded user managers (`systemctl --user is-system-running` reported `degraded` on this node).
  - Flow: a connector dials the socket; on refusal/absence it takes `LOCK_EX` on `client.lock`, retries the dial, unlinks any stale socket, binds and listens on a `0600` Unix socket (umask `077`), hands the listening fd to a detached (`setsid`) backend, releases the lock, and dials immediately with no startup sleep. The backend checks `SO_PEERCRED` (`uid == getuid()`) on every connection, keeps running while any session is attached, and re-acquires `flock` before unlinking the socket on idle exit so shutdown never races a new start.
  - Proof (Go trial binary in `tmp/`, deleted after):
    1. **8-way cold race:** 8 concurrent connector processes → `unique_backend_pids=1` (all 8 reached the one backend); backend `Private_Dirty` measured `1,584 kB` (~1.6 MB).
    2. **Attached hold:** holding one connection 700 ms past a 400 ms idle timeout kept the same backend PID (`peer_uid=1001`).
    3. **Idle exit:** 700 ms after last disconnect → `pid_alive=false`, `sock_exists=false`.
    4. **Crash recovery:** `SIGKILL` left a stale socket (`stale_sock_was_present=true`); the next connector cleaned it under `flock`, spawned a fresh backend PID, and succeeded, then exited cleanly on idle.
- **macOS:** **Unproven** (no Mac available for this study). The same `flock` + pre-bound Unix socket + `setsid` + `LOCAL_PEERCRED` pattern applies under `$TMPDIR` or `~/Library/Caches/agent-bus/` (keeping the socket path under 104 bytes) and must be verified on a Mac before shipping LC.1 there.

### Revised estimate

Based on measured production code (8,544 lines across `src/launchers/` and `src/mcp/`, ~7,100 excluding `admin-mcp` and `ask-ai`) and our team's actual pace: 10–40 min per scoped task, 5–10 min per review (two readers on auth, session, push and packaging paths), and ~5 min per light gate.

| Stage | Scope and main work | Tasks / reviews / gates | Agent hours | Elapsed (2–3 workers) | Owner steps |
|---|---|---|---|---|---|
| **LC.0** | This study (current-face delivery fixes are tracked separately before LC.1) | Done | Done | Done | Done ([№Q482](resolved.md#Q482)) |
| **LC.1** | Per-user Go backend (`flock` + pre-bound Unix socket, MCP over that socket, per-session auth, idle exit, crash recovery), Go tools/resources/bigfile/asks, push engine, thin Go Claude channel connector, opt-in switch in `ab-claude`, smokes + mutants | 8 tasks · 14 reviews · 3–4 gates | 8–11 h | 4–6 h | Logged-in Claude `tools/call` check; Mac startup trial; soak OK on own Claude sessions |
| **LC.2** | Codex connector + Go App Server push adapter; OpenCode connector + Go HTTP/SSE adapter; `agy` plugin connector + Go Language Server adapter; smokes + mutants | 7 tasks · 10 reviews · 3 gates | 7–9 h | 3–5 h | Logged-in Codex `tools/call` check; `agy` `tools/call` check; soak OK on Codex/OpenCode/agy |
| **LC.3** | Thin Go `ab-*` connectors (flags, foreground restart/reset, terminal/kitty/Konsole/tmux restore, local runtime setup + listener checks), move identity/resume/rename/fork/reset/control to backend, packaging + `release-verify` + drop bun from client install. Largest stage because it replaces all four runtimes' pre-launch setup, reset rollback, terminal styling and client packaging | 10 tasks · 16 reviews · 4 gates | 11–14 h (+2–3 h if Ask AI moves here) | 5–8 h (+1-week soak) | Decide Ask AI boundary (stays beside web face or moves in LC.3); 1-week team soak; release deploy |
| **Total (LC.1–LC.3)** | Linux and macOS light client, no bun in client install (Windows adds ~4–5 tasks / 3–5 h later) | **25 tasks · 40 reviews · 10–11 gates** | **26–34 h** | **12–19 h** (+soak) | Mac trial, Claude/Codex/agy checks, Ask AI choice, release soak/deploy |

Comparison with the old [38-day estimate](windows-cli.md#what-it-costs): that figure counted single-developer human working days (plus Windows shims/CI) for a per-session Go rewrite, whereas this estimate reflects parallel AI workers at 10–40 min per scoped task. The estimate predates [№Q482](resolved.md#Q482); the shared connector now also serves Codex and OpenCode.

## Language

**Go, for now** ([Q480](resolved.md#Q480)), for the backend and the connectors. The comparison behind it:

Small idle test programs, five of each running, private memory each:

| Program | Go | Rust |
|---|---|---|
| Connector: a pipe between stdio and a local socket | 1.2 MB | 0.1 MB |
| Skeleton with JSON, HTTP and TLS linked in | 1.5 MB | not measured |

A real backend will be larger; our running Go programs use about 7 MB.

| | Go | Rust |
|---|---|---|
| Memory | small | smallest; about 1 MB less per connector |
| Bus client | the CLI's own, with discovery, pinned TLS and reply handling | the published Rust client; discovery and launcher needs must be checked |
| Shared code | same module as the CLI, daemon and runner | a second copy of the rules they share |
| Build, release, Windows | already in the gate and packages | a new toolchain in both, per platform |
| Safety | garbage collected; races are possible | the compiler rules out data races |

Rust saves about 1 MB beside a 103 MB runtime, and costs a second implementation of our own rules. Rust stays possible for the connectors alone, since a connector holds no bus rules.

## Stages

| Stage | Work | Why in this order |
|---|---|---|
| 0 Study | Fix known delivery faults in the current face. Give every launcher job a home. Try a direct connection from each runtime. Choose how the backend starts on Linux and macOS. Re-estimate | a rewrite would copy the faults, and the [38-day estimate](windows-cli.md#what-it-costs) was made for less code and another shape |
| 1 Backend and channel connector | Tools, resources and delivery for Claude; the current launcher stays and starts the new connector | the larger memory share; a fault costs a session its bus tools, not its start |
| 2 Other runtimes | Codex, OpenCode and agy, one at a time, each through the connector | each has its own way to deliver |
| 3 `ab-*` connectors | Names, resume, restart and reset move to the backend; bun leaves the client | the riskiest part: a fault stops a session from starting or resuming |

Until stage 3 a session runs either the old face or the new one, chosen at its start, so one session can go back without touching the others.

## Rules for the backend

- One per user account, never shared between accounts, and no network port. Every session, in every runtime, reaches it through a small local connector over the Unix socket ([№Q482](resolved.md#Q482)).
- Two connectors starting at once still get one backend.
- It stays while any session is attached, and leaves only when none is.
- Each session proves its own identity. One session can never read, answer or act as another.
- A crash or upgrade loses no waiting message. Connectors start it again and reconnect, without restarting the runtime.
- While it is down, a session says so and new messages stay queued.
- An older connector and a newer backend work together, or the connector says plainly what to restart.

## Out of scope

- The web face and bundled agents written in TypeScript.
- Any change to what a session's tools do or how messages are delivered.
