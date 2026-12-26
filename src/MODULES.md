# Layers and modules

📌 **TL;DR:**
- **Problem:** a change in the wrong layer breaks authority or pulls a dependency into the part that decides.
- **Outcome:** core decides, ports isolate dependencies, faces translate requests, and command entry points assemble them; core never imports an adapter.
- **Start:** [see it hold](#try-this-first) with one command, then read the [module table](#what-you-get).

## Why you'd want it

- 🧭 **One place for each decision.** Authority, validation and lifecycle rules live in core, shared by every face and backend.
- 🔌 **Swappable parts.** A storage or directory implementation can be replaced behind its port.
- 🛡️ **Checked, not promised.** Smoke checks both the prohibited inward imports and actual adapter assembly.

## What you get

### Modules

| Area | Responsibility |
|---|---|
| `internal/protocol` | Names, records, envelopes and JSON representation |
| `internal/ports` | Durable-state store, activity store, key-value store, token store and credential index, directory, signature, journal, sandbox and upstream interfaces |
| `internal/core` | Registry, queues, ownership, ACL, enrolment and counters |
| `internal/auth` | Tokens and browser sessions |
| `internal/store/sqlite`, `internal/store/memory` | The SQLite store and the in-memory test store |
| `internal/directory/file`, `internal/directory/github`, `internal/signature/sshkeygen`, `internal/keyproof` | Public-key lookup, system signature verification and the client's proof of possession |
| `internal/eventlog` | Independent per-agent rings, folding, expiry and reserved IDs behind storage ports |
| `internal/subfilter` | The portable subscription filter: the regular-expression subset ECMAScript and Python share, matched with ECMAScript semantics |
| `internal/journal` | The three logs and syslog |
| `internal/activity`, `internal/callstats` | Per-record activity days and the daemon's request-rate samples |
| `internal/sandbox` | Script sandbox backends |
| `internal/envfile` | Pure ENV syntax parsing shared by secret validation, runner delivery and setup token-file reads; private input never appears in a diagnostic |
| `internal/execpath` | Trusted executable lookup shared by macOS Ask AI and runner backup and restore |
| `internal/script` | A script agent's command line, roles and inherited environment, shared by both runners |
| `internal/api` | HTTP routes and the in-process #bus reader; credentials, errors and client dial (unix, HTTP, pinned HTTPS) |
| `internal/busclient` | One identity's connection to a daemon: address, token, TLS pin, protocol check, messages, calls, records and stores. A client is all its state; it reads no environment and prints nothing. The CLI and the light client use it |
| `internal/lightclient/app` | The light client's backend put together, the only package that knows all its parts. A connector starts it as `agent-bus client-backend`; its tests run the built programs |
| `internal/lightclient/backend` | The one process per account and release behind every Claude session. It proves each session by that session's own bus and token, reads its inbox only while it is attached, holds one undelivered message for it, and leaves when nobody is left. A Codex session has a connector for each conversation: all have the tools, one reads the inbox, and when that one ends the next one does. It gets the bus client and the tools from `app` |
| `internal/lightclient/connector` | What Claude starts for one session: MCP on stdio towards Claude, the backend behind it. It starts a backend when none runs, keeps the session's state and outlives the backend. It runs as `agent-bus connector` |
| `internal/lightclient/delivery` | How the bus reaches one Claude session: the client its inbox is read with, how a message looks there, the answers a session gives about itself, and what its state keeps (pushed messages until the channel is proved, and the reply routes). `testdata/examples.ts` writes the shared examples from the running TypeScript face |
| `internal/lightclient/link` | What a connector and the backend say to each other over the account's private socket: attach, frames in pieces, confirmed deliveries, the session's state; and how one backend is found or started |
| `internal/lightclient/mcp` | One Claude session's Model Context Protocol: handshake, tools, resources, cancellation, argument and error texts. Its embedded `catalogue.json` is a copy of the TypeScript face's tools and instructions, written by `mcp/light-catalogue.ts` |
| `internal/lightclient/tools/session` | What one session does as itself: list, send, call, read, reply and receipt through its own bus client; rename, reset and tab label through its own launcher |
| `internal/lightclient/tools/stores` | One session's locks, key-value stores, schedules, bigfiles inside its allowed directory, and the resource cards it reads, all through the one bus client it is given |
| `internal/egress` | The way out one session's environment asks for: its proxies, what they are not for, and certificates beside the system's. This machine's own addresses always go direct. A route prints nothing of itself, since a proxy's address can hold a password |
| `internal/loopback` | The HTTP client for a program of this account on this machine, such as a session's launcher: no proxy, no redirect, and nothing is sent before the kernel has said that the listener is this account's |
| `internal/launcher` | What an `ab-claude` start decides: its own flags, the account, which session Claude resumes with which arguments, the name a session gets by itself, and the settings, environment and bus tools that Claude gets in an ordinary start; those of an Ask AI start are not here. It has the locks on names and conversations, shared with the TypeScript launcher, and gets a session its name on the bus: the record, a take-over from a running session, and the way back when the start fails. A session that has its name is reached at the launcher's control address and passes the name to one that takes it over. `Claim.Begin` puts a start together from its command line and locks the conversation it opens. `Foreground` runs a whole session: it takes the signals, runs Claude in the launcher's terminal, ends both in one order and gives the terminal back as it was. Nothing happens until the caller asks. `trial-launcher` runs a session with any program for Claude, for trials by hand, and `ab-claude-go` and `ab-agy-go` run `abclaude` and `abagy` alone; no build includes any of them. `abclaude` and `abagy` are `ab-claude` and `ab-agy` in Go, which `agent-bus launcher <runtime>` runs. `testdata/ascii.ts` writes `ascii.txt`, the letters behind accents, from the running bun. `testdata/examples.ts` writes the shared examples from the running TypeScript launcher What differs between Claude and another runtime is behind `Runtime` |
| `internal/agy` | What a Go launcher needs to know of agy, the Antigravity CLI: its accounts and arguments, its conversations, the plugin in its home, the command with which a session's first turn tells the launcher where it is, and how a message gets into it. Its `Runtime` is agy as a runtime of `internal/launcher`. `mcp-entry.ts` is a copy of the one in `launchers/agy-plugin.ts`, held to it by a test |
| `internal/private` | Whether a file or directory is this account's alone, and reading such a file, never through a link: a session's file and the marks beside it |
| `internal/runtimeserver` | The server that a runtime keeps beside its terminal program: started in its own process group, found by the address it prints or on a Unix socket, and ended with everything it started. Before a password goes to an address, it asks the kernel whether the listener is that server's own. It knows no runtime and nothing of the bus |
| `internal/opencode` | OpenCode as a runtime of `internal/launcher`: its server's requests about conversations, their titles and the questions that wait for the person, and the arguments and environments of its two programs, with the session's bus settings and bus tools. The password goes to that server alone, through no proxy. It makes no request to the bus itself |
| `internal/codex` | Codex as a runtime of `internal/launcher`: its App Server on a Unix socket, the launcher's own connection to it, and the arguments of its two programs, with the session's bus settings and bus tools. The launcher watches the session's conversation, so that a break in the terminal program's connection ends nothing, and leaves every question of Codex's to the person. It makes no request to the bus itself |
| `internal/duallisten` | TLS and plain HTTP on one TCP port, sniffed per connection |
| `internal/upstream` | [Mounts](../docs/03-records-mount.md#mounts) behind the upstream port: one pinned TLS connection to each mount's remote bus, its listing probe, forwarded calls, key-value and lock operations, and the answers read back |
| `internal/locks` | Shared locks: a record-namespaced in-memory lock table with ttl, wait and force-release |
| `internal/authkeys` | The daemon account's `authorized_keys`: the one-line ssh-ed25519 parser, the forced-command line, and locked updates shared by the admin program and the daemon |
| `internal/tlsdir` | The TLS directory: certificate, key, chain and the pinned fingerprint |
| `internal/display`, `internal/dashboard` | Human-facing labels and ages, and the web face's address |
| `internal/version`, `internal/proctitle` | Shared program version, build stamp and process titles |
| `internal/capabilities` | The admin capability list the Web Face and the admin MCP read, as `VERSION` is read; drift tests beside each core inventory keep it in step |
| `internal/baseline` | Performance baseline tests only |
| `cmd/`, `mcp/`, `web/` | Program entry points and client faces |

## Try this first

See that core imports no adapter:

```sh
cd src && go list -deps ./internal/core | grep -E 'internal/(store|directory|signature|sandbox|journal|upstream)'
```

- No output means core reaches no storage, directory, signature, sandbox, journal or upstream code; the daemon's own entry point is where the SQLite store and the mounts' connections are assembled.

## Technical details

### The rule

- Protocol and ports sit inward; core owns registry, queues and access decisions.
- Storage, directory, signature, journal, sandbox and upstream implementations sit behind their ports, and command entry points assemble them.
- HTTP faces translate requests, and clients may compose operations without deciding registry authority.
- Core never imports an adapter; external I/O needed by core goes through a port.
- ACL term syntax and role-name validation live in protocol so the daemon and runner use the same grammar. Authority stays in core.
- `Record.ParsedAllow` is an immutable, derived in-memory exception to the wire shape (`json:"-"`): core rebuilds it on ACL writes and restore and clears it from public and stored values. It rides the staged record value so failed commits undo it atomically.
- Process startup and listener management belong to the command that assembles the runtime, not to the domain core.

### Implementation requirements

- Share list mechanics without merging distinct permission rules.
- Evolve small, consumer-driven persistence ports for actual operations. Adapters own SQL, driver errors and database locking; commands select them. Add abstractions for shared behavior or replaceable dependencies, not one interface per type or a generic CRUD framework.
- Management writes persist affected state rather than rewriting the registry and queue backlog. Ownership transfer is one ordinary committed record update, followed by atomic publication of the new complete in-memory view; it neither reloads storage nor rewrites unrelated durable records. Agent and record removal is the explicit multi-record exception because it clears every stored reference to the removed name in one transaction.
- Serve registry and authority reads from the loaded memory view. Maintain indexes where measured access patterns justify them; keep invalidation with the corresponding state change.
- Measure latency, allocations, write volume and lock contention before and after storage changes. Use evidence to choose optimizations while preserving authorization and commit-before-publication guarantees.

#### Statistics persistence

- Counters and last-use timestamps update in memory, without a database write per request, message or increment, and are coalesced into one batch every minute, skipping unchanged values and empty batches. Runtime-only metrics stay in memory.
- Persisted statistics flush on graceful shutdown; a crash may lose updates since the last successful flush. Dirty updates are retained after failed flushes, increments arriving during a flush are preserved, and the next scheduled flush retries without double-counting committed values.
- Data changes persist immediately through write-through persistence. Queue contents and their `in`, `out`, `dropped` and `expired` counters form queue state: they flush together every minute and on graceful shutdown, preserving the [durability boundary](../docs/04-messaging.md#durability) and the distinction between a drained queue and a never-used one without a write per message.
- Other statistics batches persist [PubSub router counters](../docs/constitution.md#pubsub-routing) and may update last-use timestamps; routing counters do not create a PubSub queue. Neither batch may rewrite policy or credential material.

### Languages

- Go implements the daemon, CLI and administrative programs.
- TypeScript on bun implements the MCP face, its push adapters and the [web face](../docs/08-processes.md#the-web-face).
- The process-title helper needs cgo; [setup § build information](../.claude/docs/deployment.md#build-information) owns build requirements. This is not a claim that the executable has no native dependencies.

### External tools

- Staged Linux builds require GNU binutils `readelf` to check that ELF files require at most glibc 2.39.
- Record export and import use `age` for the [encrypted archive](../docs/administration.md#encrypted-record-backups); a missing executable is an error, never a plaintext fallback.
- Sessions uses `tmux` for [detached session sets](../docs/agents/tmux-sessions.md#installing-it); a missing executable is reported as an error.
- Server-info uses `openssl x509` for [public TLS certificate facts](../docs/agents/server-info.md#tls-certificate); absence is reported as unavailable.
- The database proxy bundles two libraries, because it needs a database client in-process: `pymysql` (MIT) and `psycopg` 3 (LGPL-3.0-only, [psycopg.org](https://psycopg.org)), copied into the package with their licenses and a notice ([database proxy drivers](../docs/agents/db.md#technical-details)). A missing driver is reported by name, never replaced by another protocol.
- Prefer the language's built-in, then an existing system tool for occasional work, then an established library for work that must stay in-process. Never write custom cryptographic primitives or invent a new protocol for convenience.

#### Our own small module

- Small shared plumbing belongs in an internal module when repeated code has established a common responsibility.
- A dependency is not needed for a line reader or a pending-request map.
- This exception does not extend to crypto or wire-format invention.

#### HTTP is built in

- Use the built-in HTTP client for API and public-key requests.
- A shell script behind an agent may use `curl`, because that is its ordinary client.

#### In-process libraries

| Work | Library |
|---|---|
| SQLite | `modernc.org/sqlite`, pure Go |
| The App Server's WebSocket in `ab-codex`'s Go launcher, over a Unix socket | `golang.org/x/net/websocket`, pure Go |
| Stored activity days, compressed | `github.com/klauspost/compress/zstd`, pure Go ([activity history](../docs/05-discovery.md#activity-history)) |
| The runner's system-call filter, compiled for bubblewrap | `github.com/elastic/go-seccomp-bpf`, pure Go, Apache-2.0 ([notices](../licenses/NOTICE.md)) |

#### What we do shell out to

| Operation | System tool |
|---|---|
| Sign or verify possession | `ssh-keygen` |
| Optional script sandbox | `systemd-run --user` |
| The runner's sandbox, and each process's open-file limit | `bwrap`, `prlimit` |
| Core smoke's local socket discovery isolation (tests only) | `bwrap`; the checks report a skip if the socket mask is unavailable |
| Install accounts, daemon and web units | Host account tools and systemd; `ldd` for the web unit's exec paths |
| Switch to the admin account | `sudo` |

### Seams

- Credential retrieval and key-proof transport for `agent-bus token` live in `internal/tokencmd`; the SSH wrapper reaches that verb only.
- `internal/backup` owns the versioned tar.gz manifest and age envelope shared by record export and runner backup. It performs no registry policy: core selects and validates records through persistence ports, and the API encrypts only to the original caller's enrolled keys. The admin command decrypts locally, keeping private keys off the daemon.
