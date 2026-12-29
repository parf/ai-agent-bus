# src

📌 **TL;DR:**
- **Problem:** to work on the bus you need to know where each part lives and how to run a node of your own safely.
- **Outcome:** this checkout contains Go programs and internal packages for the daemon, CLI, launchers, installer and token program, and TypeScript on Bun for MCP and the web face.
- **Start:** [three terminals](#try-this-first) give you a daemon, an agent and a caller in a few minutes.

## Why you'd want it

- 🗺️ **One map.** Every program and package, with the one thing it owns.
- 🧪 **A private node.** Build it, run it under a scratch directory and call it, without touching an installed node.
- ✅ **A known gate.** `smoke.sh --fast` checks changed subsystems for landings.

## What you get

| | |
|---|---|
| `cmd/agent-busd` | the daemon: unix socket and TCP on any address, plain HTTP and, with `--tls-dir`, TLS on the same port; one token per principal |
| `cmd/agent-bus-setup` | the root-only installer: verified release, accounts, tree, daemon and web units |
| `cmd/agent-bus-admin` | what edits the `agent-busd` account's files |
| `cmd/agent-bus` | the CLI — `agent-bus help` lists every verb |
| [Client libraries](clients/README.md) | Language clients and isolated daemon conformance checks |
| `mcp/` | the MCP face and its Claude, Codex and opencode push adapters, on bun — [mcp/README.md](mcp/README.md#the-mcp-face) |
| `plugin/` | the Claude Code channel plugin: manifest, `channel.ts` and commands, kept small because Claude copies it into each account — [loading it](mcp/README.md#loading-it) |
| `web/` | the web face, TypeScript on bun under its own account and unit — [processes § the web face](../docs/08-processes.md#the-web-face) |
| `launchers/` | smart runtime launchers — [contract and usage](../docs/06-launchers.md#running-the-launchers) |
| `internal/tokencmd` | the CLI token verb, reached through the fixed wrapper behind an ordinary user’s SSH key; `--fingerprint` prints the node's TLS pin ([access § getting a token](../docs/02-access.md#getting-a-token)) |
| `smoke.sh` | the automated acceptance checks |

The [module map](MODULES.md#modules) describes internal packages and their layering.

## Try this first

From the `src/` directory, with the [build prerequisites](../.claude/docs/deployment.md#build-information) installed, build the binaries; this does not install them:

```sh
bash ./build.sh
```

**1 — the daemon**, as you, so you are its owner. A port other than 6767 and an explicit data directory keep it clear of an installed node; `--create` is for the first run only:

```sh
mkdir demo && chmod 700 demo
./agent-busd --owner "$USER" --addr 127.0.0.1:6791 --db demo/bus.db --socket "$PWD/demo/bus.sock" --create
```

Your own shell needs no token: the daemon makes your own socket beside `bus.sock`, and the CLI answers as you once it knows where:

```sh
export AGENT_BUS_ADDR=$PWD/demo/user-$USER.sock
```

**2 — an agent.** An agent *is* a name, and the shell that answers takes its credential. The name is the inbox, so two shells sharing one would read each other's messages ([messaging § one reader per inbox](../docs/04-messaging.md#one-reader-per-inbox)). An agent's name begins with `#`, so quote it:

```sh
./agent-bus register "#echo@$(hostname -s)" --kind=agent --descr="answers"
export AGENT_BUS_TOKEN=$(./agent-bus token "#echo@$(hostname -s)")
./agent-bus consume --wait 5m          # prints the envelope, with its message_id
./agent-bus ack   "<message-id>"         # got it
./agent-bus reply "<message-id>" "42"    # the answer
```

Or let a shell script be the agent, which is the same thing without the typing ([runner § script agents](../docs/06-dedicated-runner.md#script-agents)). `run` registers the name and fetches its credential itself; the script path must be absolute:

```sh
echo 'echo "Hello $1"' > hello-world.sh && chmod +x hello-world.sh
./agent-bus run "#hello@$(hostname -s)" "$PWD/hello-world.sh" -4 --descr "greets you"
```

**3 — the caller** is you, on your own socket, calling whichever of the two you started (in a shell without the agent's token):

```sh
./agent-bus ls --table --kind agent                                # find it
./agent-bus call "#echo@$(hostname -s)"  "what is 6 times 7?"  # answered by hand, above
./agent-bus call "#hello@$(hostname -s)" world                 # → Hello world
```

A queue needs nobody reading when it is sent; the consumer may start later:

```sh
./agent-bus register jobs@$(hostname -s) --kind=queue --descr "work queue"
./agent-bus publish --channel jobs@$(hostname -s) "sweep the floor"
./agent-bus consume --inbox jobs@$(hostname -s)    # later, from anywhere
```

- Claude Code, Codex and opencode sessions talk over the same daemon through the MCP face; the `ab-*` launchers load it ([agents](../docs/user/ai-cli.md)), and loading it by hand is in [mcp/README.md](mcp/README.md#loading-it).

## Technical details

### Build and check

- Build requirements and version output follow [setup § build information](../.claude/docs/deployment.md#build-information); release numbering follows [working rules § versioning](../.claude/docs/versioning.md#lines).
- With an output-directory argument, the build also bundles MCP, admin MCP and the web face with Bun, copies the web face's sources and unit (no tests), the release version, license and standalone install guide, and exposes launcher entry points at the output root.
- `package.sh` adds the exact artifact manifest and produces the supported tar archive plus its portable SHA-256 file.
- The launcher scripts require the built `agent-bus` and the selected AI runtime. The checkout dashboard uses `/usr/bin/bun`. Release archives compile the TypeScript faces into `agent-bus-ts` and need no Bun or Node at runtime.

```sh
bash ./build.sh       # build every Go program with build information
bash ./package.sh     # self-contained Linux archive under ../tmp/dist
go test -race ./...
./smoke.sh             # touched fast checks for landings
AB_RELEASE=1 ./smoke.sh --normal     # before release: changed subsystems normal
AB_RELEASE=1 ./smoke.sh --normal A,F # before release: explicit subsystem override
AB_RELEASE=1 ./smoke.sh --slow L    # before release: agents slow, others fast
AB_RELEASE=1 ./smoke.sh --slow all  # release/STABLE: every subsystem slow
```

- `smoke.sh` needs `bun` for the MCP and web shards. It builds once and runs its shards in parallel, each with a temporary socket, token and daemon of its own, so it never touches a daemon you are running.
- A run owns fifteen loopback ports for each shard on `DAEMON_SHARDS` in `smoke.sh`, the ones that use the common daemon or a port. A new shard takes none until it is on that list; `smoke_select_test.py` fails when the list is wrong. Without `PORT` it claims a free block of 1000 between 10000 and 21000 and holds its lock for the run (`smoke-port.sh`), so runs started at once never meet; `PORT=` pins the base, and two pinned runs need bases a thousand apart.
- A check here is not believed until it has been seen to fail: [working rules § verification](../.claude/docs/testing.md#mutation-first-then-belief).

### Which checks run

- Selection is printed before the build. The static `smoke-map.json` tags checks with the existing [subsystem letters](../Plans/subsystems.md); `smoke-select.py` reads that map and the diff against main.
- VERSION and CHANGELOG files never select tests. Shared dependencies and unmapped paths fall back to all sets.
- Fast allowlists in the same map run essential unit operations without building or starting a full fixture. They overlap normal; normal retains the original security, authority, delivery, durability, bounds and mutant checks.
- The fast runner refuses empty test matches and reports and fails a candidate over 15 seconds. Slow-test moves are separate and require the original production mutant to fail a faster normal check.

| Fast group | Essential operations |
|---|---|
| A–H, M | ACL, credential write refusal, KV reopen, names/env parsing, HTTP ACL, runner manifest, setup address, CLI asks, selector/mode/allowlist contracts |
| I | Web escaping, links, forms and display helpers |
| J | RPC framing, restart policy and local launcher parsing |
| K | Go client credential-safe options; every language's conformance remains normal |
| L | Telegram/Slack parsing, routing and metadata; standalone/debug metadata plus git validation/caps/roles, systemd names/scope, logwatch ring/filters, server-info commands and Slack forwarding |

- The normal set is unchanged by these fast allowlists. A fast pass is feedback, not evidence that every normal check or every client implementation ran.
- The Telegram normal set checks Receiver's real 30-second poll and the actual 40-second AbortSignal passed to fetch without waiting. The original short-HTTP-timeout production mutant fails that check; `--slow L` or `--slow all` also runs the real elapsed 30-second idle response check, and a direct Bun file run retains it.
- Independent Bun agent files use six worker processes per platform, preserving serial test order and globals inside each file. The measured longest files (Telegram t6/t9 and Slack s5) start first, so short files do not delay them.
