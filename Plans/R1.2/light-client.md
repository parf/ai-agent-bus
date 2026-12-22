# Light client

📌 **TL;DR:** Every AI session now costs two bun processes of ours. Replace them with one backend per user, started on demand, and very small connectors for the `ab-*` commands, Claude channels and other apps. It extends the settled [Go-only client](TODO.md#go-only-client). Owner direction of 2026-12-22, nothing built; the language and the order are [open questions](QUESTIONS.md#light-client).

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
| Channel connector | one per Claude session | passes messages between Claude and the backend, nothing else |
| Direct connection | no process | a runtime or app that can reach a local tool server itself |

- Connectors hold no bus rules, so an upgrade normally changes only the backend.
- A new app needs a connector or a direct connection, never its own copy of the client.

## What you get

| Five Claude sessions | Today | With the backend |
|---|---|---|
| Our processes | 10 on bun | 11 small: the backend, five `ab-*`, five channel |
| Memory | about 185 MB | about 35 MB, an estimate: 20 MB backend, 1 to 2 MB per connector |
| Bun in a client installation | yes | no |

- Other runtimes need no channel connector if they accept a direct connection.
- One place to upgrade, restart and look for a problem.
- The web face, `#slack` and `#telegram` stay on bun and are outside this plan.

## Limits found

- **Claude needs a local child.** Its [channel reference](https://code.claude.com/docs/en/channels-reference) says Claude Code starts a channel as a subprocess and speaks over stdio, so each Claude session keeps one channel connector.
- **The `ab-*` command cannot exit after start.** It relaunches the runtime after a crash or a reset and restores the terminal, which needs a parent in that terminal. Its other work can move to the backend: watching the face, reset and state hooks, delivery to Codex, OpenCode and agy.
- **Codex starts its own tool server**, separate from the process that delivers to it ([two clients](../../src/mcp/README.md#one-app-server-two-clients)). Whether Codex, OpenCode and agy accept a direct connection is unchecked.
- **One crash reaches every session.** Today it reaches one. The [rules](#rules-for-the-backend) below answer this.

## Language

Settled as Go on 2026-10-30 for the [launchers](windows-cli.md#launchers-on-windows); the owner reopened the choice on 2026-12-22 ([Q480](QUESTIONS.md#light-client)).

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

**Recommendation: Go.** Rust saves about 1 MB beside a 103 MB runtime, and costs a second implementation of our own rules. Rust stays possible for the connectors alone, since a connector holds no bus rules.

## Stages

| Stage | Work | Why in this order |
|---|---|---|
| 0 Study | Fix known delivery faults in the current face. Give every launcher job a home. Try a direct connection from each runtime. Choose how the backend starts on Linux and macOS. Re-estimate | a rewrite would copy the faults, and the [38-day estimate](windows-cli.md#what-it-costs) was made for less code and another shape |
| 1 Backend and channel connector | Tools, resources and delivery for Claude; the current launcher stays and starts the new connector | the larger memory share; a fault costs a session its bus tools, not its start |
| 2 Other runtimes | Codex, OpenCode and agy, one at a time, connected directly where they allow it | each has its own way to deliver |
| 3 `ab-*` connectors | Names, resume, restart and reset move to the backend; bun leaves the client | the riskiest part: a fault stops a session from starting or resuming |

Until stage 3 a session runs either the old face or the new one, chosen at its start, so one session can go back without touching the others.

## Rules for the backend

- One per user account, never shared between accounts, and no network port by default.
- Two connectors starting at once still get one backend.
- It stays while any session is attached, and leaves only when none is.
- Each session proves its own identity. One session can never read, answer or act as another.
- A crash or upgrade loses no waiting message. Connectors start it again and reconnect, without restarting the runtime.
- While it is down, a session says so and new messages stay queued.
- An older connector and a newer backend work together, or the connector says plainly what to restart.

## Out of scope

- The web face and bundled agents written in TypeScript.
- Any change to what a session's tools do or how messages are delivered.
