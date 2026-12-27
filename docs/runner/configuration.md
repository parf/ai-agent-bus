# Configuration: every setting and secret in its one place

📌 **TL;DR:**
- **Problem:** settings mixed into code expose secrets and make changes hard to track.
- **Outcome:** the code says how an agent runs; host files say which names run here and hold their private values; the bus keeps who may call.
- **Start:** ask an agent what it expects ([Try this first](#try-this-first)), then put each value where [the table](#where-settings-belong) says.

## Why you'd want it

- 🔄 **An update overwrites local settings.** Now host files live outside the code, so updating code never touches them.
- 🔑 **Passwords sit in the checkout.** Now they live in a private host file or the record's Secret, never in the code.
- 🎛️ **Tuning a tool means editing its code.** Now the host overrides run options such as deadlines in its own small file.
- 🧯 **A typo starts a broken agent.** Now a wrong key or a missing required value refuses that agent by name.

## What you get

- ✅ **Separate code and settings:** package defaults, host overrides and record values follow a defined precedence.
- ✅ **Enable, disable, rename and instances** from one inventory file.
- ✅ **Limits per agent:** memory, CPU, processes, open files and disk I/O, plus a soft work-directory size check.
- ✅ **Safe edits:** apply everything with one `reload`; refusals name the agent and the reason.
- ⚠️ **Access is not here:** who may call stays on the bus record, edited with ordinary bus tools.

## Try this first

Choose an enabled agent from `agent-bus ls --kind=agent`, then ask what settings and secret-key names it accepts:

```sh
agent-bus help '<agent-name>' config
agent-bus help '<agent-name>' secret
```

Replace `<agent-name>` with its complete name. Secret help shows names and requirements, never credential values.

## Where settings belong

- 📦 `agent.d/` is the shared package folder, normally `/var/lib/agent-bus/agent.d`.
- 🏠 `runner/` below means the folder given to the runner as `--host`, normally `/var/lib/agent-bus/runner`; do not add another `runner/` under it.

| File | Holds |
|---|---|
| `agent.d/<agent>/agent.json` | Command, input form and description, from the author |
| `agent.d/<agent>/env.dist` | Non-secret defaults and the list of required variables |
| `runner/agents.json` | Optional [inventory](#inventory): enable, disable, rename or declare instances |
| `runner/<agent>/env` | Host settings shared by every instance of the agent |
| `runner/<agent>/<instance>/env` | Settings for one instance |
| `runner/<agent>[/<instance>]/agent.json` | The host's [override](#overriding-the-authors-options) of run options |
| `runner/<agent>[/<instance>]/<file>.json` | The host's [override](#overriding-a-settings-file) of another JSON file the agent ships |

- 🧩 An agent-wide env file holding every required key makes the plain agent runnable without an instance.
- 🛡️ The bus record owns its access list, Maintainers and Secret.
- 🔐 File permissions and which secret wins: [security](security.md#secrets).

## Record configuration

- ⚙️ **Configuration** holds JSON settings; **Secret** holds secret values ([configuring a template](../03-records-agent.md#configuring-a-template)).
- ✏️ The Owner and Maintainers edit both on the bus or the web pages.
- 📨 Each new process gets the settings as compact `AGENT_BUS_CONFIG`, unset when none.
- 🔁 A per-message script sees a change on its next message; a kept process after a restart or `reload`.

## Agent directories

The runner reads shared packages first, then bundled packages. The first package with a name wins, even if it is refused. Removing a shared package lets the next `reload` select the bundled copy.

| Source | Default | Starts without an inventory entry? |
|---|---|---|
| Shared packages (`--agents`) | `/var/lib/agent-bus/agent.d` | Yes, once any required registration is in place |
| Bundled packages (`--bundled`) | `/usr/local/lib/agent-bus/current/agents` on a release node; the checkout's `src/agents` when running from git | No: set `enabled:true` in `agents.json` |

`--bundled=` with an empty value is refused.

- Bundled manifests under `standalone/` are included when they declare a runner `command`. Valid metadata-only services managed by their own units are skipped, as are support directories without a manifest. New bundled agents appear at the next `reload`.
- Each status row's `agent_dir` names the selected package directory.
- **Pack agents are checked against the daemon.** A bundled agent, or a package that carries the pack's `support/agents/VERSION`, must carry a `protocol.json` ([the pack's declaration](../agents/README.md#which-daemon-the-helpers-work-with)) that covers the daemon's [protocol range](../09-daemon-api.md#protocol-version). `load` and every `reload` ask the daemon, and a mismatch, a missing or a malformed file refuses that agent as `pack protocol unsupported: …` in `status`. An unreachable daemon (no answer, a 5xx, a 408 or a 429) checks nothing: the agent's own client still refuses at connect; any other 4xx answer refuses. Your own agents are never checked. **After upgrading the runner, redeploy every pack agent with its new package**: one deployed before this check has no `protocol.json` and is refused until it is.
- A bundled agent without an explicit enable is `available`, with no reader or process. Explicitly disabling it shows `disabled`.
- A shared package that serves itself appears as `unconfigured` in `status` and `reload` when it has no `agents.json` entry, no handed-over token and no record visible to the runner. The runner leaves it idle until its Owner registers it and hands over its token. An enabled inventory entry without a registration or token is `refused`. Configuration errors still show as refusals.

Deployment calls use only a host-provisioned writable shared directory; read-only roots are refused ([deploying an agent](operations.md#deploying-an-agent)). The host provisions private Git access under `runner/.deploy/`, outside the file-call namespace.

Commands, default env values and read-only author files come from the selected package. Host settings and overrides keep their paths under `runner/<agent>[/<instance>]/`.

The [isolation rules](security.md#isolation-today) define which code and support roots the child can read and which host paths remain visible.

## Package options

`agent.d/<agent>/agent.json` belongs to the author:

- ✅ `command` and `description` are required; every other key is optional.
- 🚫 An unknown key refuses the package by name.
- 📋 [agent.json.dist](agent.json.dist) shows every key with an example value.

| Key | Meaning |
|---|---|
| `command` | Shell command line; `./` paths resolve inside the package |
| `description` | Nonempty text registered on the bus; missing or blank refuses the package by name |
| `form` | `args` passes the body as an argument; `json` (default) passes one envelope on stdin; `jsonl` keeps a process and sends one envelope per line ([lifecycle](operations.md#technical-details)) |
| `serves` | `runner` (default): a script per message; `itself`: kept processes that read their own inbox ([below](#agents-that-serve-themselves)) |
| `start` | `on-demand`, only with `"serves": "itself"`: the agent runs only while it has work ([below](#start-on-demand)). Without it, the agent always runs |
| `version`, `released` | Own version and the UTC day it was released (`YYYY-MM-DD`), shown in help. A bundled agent carries both ([helper version](../agents/README.md#helper-version)); any other agent without them shows none |
| `license`, `author`, `homepage` | License (SPDX), author and documentation link shown in help |
| `docs` | Link to the agent's guide, shown in help as `Docs:` and in `help-json` |
| `image` | Optional picture: a file in the package folder, suggested `agent.avif` or `agent.webp`; square AVIF, WebP, PNG or JPEG, at most 512×512 and 256 KiB, never through a symlink. A file that breaks a rule refuses the package by name. Help names it with its SHA-256; the runner answers the `image` ask with it in base64; the web shows it |
| `body_formats`, `arguments`, `methods`, `config` | Call, method and Configuration descriptions ([package help](#package-help)) |
| `help` | `native`: the script answers the help asks itself ([package help](#package-help)); any other value refuses the package |
| `asks` | Array of extra asks, for example `["help-json","status"]`. Omit it or use `[]` for help only ([package help](#package-help)) |
| `processes` | A count or `min..max`, default `0..1`. Per-message scripts use the maximum; `jsonl` pools use both bounds. An agent that serves itself takes a fixed count |
| `in_flight` | Concurrent messages per `jsonl` process; default 1 |
| `idle` | How long an extra idle `jsonl` process waits before shrinking the pool, or an agent that [starts on demand](#start-on-demand) stays without work before it ends; default 5 minutes |
| `deadline` | Longest run, such as `30s`; this or the caller's deadline, whichever comes first, ends it. For an agent that serves itself: how long a stop waits before killing, default `10s` |
| `tags` | Labels, joined with inventory tags and the automatic `runner` label ([tag rules](../03-records.md#tags)) |
| `roles` | Roles the agent understands, registered on its record; grants no caller any role |
| `depends` | Agents started before this one, as bus names (`#db`); see below |
| `ignore_changes` | Package files and folders whose changes do not restart the agent at `reload`; see below |
| `needs.network` | A list of host names, such as `["api.example.com"]`. A nonempty list grants the host's [network reach](security.md#network-reach); the names are not an allowlist |
| `needs.dir` | `true`: the directory named by the agent's Configuration key `dir` is bound read-only into its sandbox, and its checked real path is given as `AGENT_BUS_DIR`; it must lie inside one of the node owner's [`roots`](#inventory) ([rules](security.md#isolation-today)) |
| `needs.desktop` | `true`: the agent works only in the desktop session of the person at the machine, such as its sound server, which the sandbox hides; it runs with the sandbox off unless its inventory entry says `"sandbox": "on"` |
| `needs.memory` | Memory the agent needs, as `2G`; above the host's `limits.memory` the agent is refused by name |

<details>
<summary>How <code>depends</code> works</summary>

- It orders starts among this runner's agents only.
- It does not wait for the other agent to be ready.
- A name not installed here, or a cycle, refuses the agent at `reload`, naming it.
- A realm in a name (`#db@host`) is not checked.
- An agent still starts when what it depends on is refused or disabled.
- `status` lists agents in start order.

</details>

<details>
<summary>How <code>ignore_changes</code> works</summary>

- `"ignore_changes": ["notes", "data/cache.json"]` leaves out the folder `notes`, everything below it, and one file. Without the key, every file is compared.
- The files stay in the package: installed, served and readable. Only the comparison at `reload` leaves them out.
- A path is written from the package folder, with `/` between folders, and matches exactly: `notes` covers `notes/a.md`, not `notes2` or `x/notes`.
- A link is matched by its own path. A path that does not exist does nothing.
- 🚫 Refused: an empty path, an absolute one, `.` or `..` as a part, a backslash, a doubled or trailing `/`, and the wildcards `*`, `?` and `[`.
- 🚫 Also refused: `agent.json`, `protocol.json`, `env.dist`, the `image` file, any package file `command` names, whatever these link to inside the package, and any folder that holds one of them.
- ⚠️ A bad entry refuses the package by name, with the entry and the reason. An agent that is already running stops at the next `reload` and stays stopped until the entry is fixed and the runner reloads; its messages wait in its inbox.
- To find its files, `command` is split at whitespace, with one pair of surrounding quotes removed from each word. A file it reaches another way, such as an imported module, is not protected: do not list code.

</details>

## Package help

- 📖 The runner answers `help` and any declared `help-config`, `help-secret` and `help-json` from `agent.json`, and declared `image` from the file it names, without running the script.
- 🧠 Set `"help":"native"` when the script must shape its own help from live Configuration, as `#systemd` and `#git` do.
- 🔇 Undeclared extras answer `unsupported: <ask>` without starting the script.
- 🧪 `agent-bus run --package-dir /path` loads a package the same way; the standalone starter uses it.
- ✍️ Write good descriptions with the [authoring checklist](../agents/authoring.md#checklist-writing-an-agents-description-and-help); start from the [create-agent prompt](../agents/create-agent-prompt.md#prompt-to-paste).
- 📜 The contract: [agent self-description](../constitution.md#agent-self-description).

<details>
<summary>Asks, status and tools</summary>

- With `"help":"native"`, `help` and any declared help asks run through the script with the normal context, Configuration and delivered roles.
- Without it, the runner renders package metadata itself and answers a declared `mcp` with `{"tools":[]}`.
- Offering tools needs a package with `"help":"native"`.
- Declared extras the runner cannot answer reach the script as `AGENT_BUS_ASK` with an empty body.
- An unpackaged script receives every ask except `mcp`, which is answered with `{"tools":[]}`.
- A running script handles asks before its normal flow; an unknown ask gets an ordinary unsupported reply.
- When it holds the reader for an agent that declares `status`, the runner can answer `starting`, `stopping` or `failed` itself. Normally the running agent answers its own status.
- A refused or unconfigured entry with a stored token can answer package help and declared status through the runner’s asks-only reader. Ordinary messages remain queued and no application script runs.
- An agent that serves itself answers help in its own process.

</details>

<details>
<summary>Describing calls, methods and Configuration</summary>

- `body_formats` lists accepted call bodies: `text`, `json` or both; default `["text"]`.
- It describes the call body, not help output or answer encoding.
- A JSON body has `method` and the named method arguments; a text-only agent does not advertise JSON.
- `methods` is keyed by method name, `config` by Configuration name.
- Each entry has nonempty `help` and an optional `type`: `string` (default), `int`, `bool`, `list`, `json`, or a list of enum choices.
- A method's `args` are named entries with `help`, `type`, `optional` and `rest` (last argument only).
- Methods may state `returns`, `role`, `destructive`, a usage line `text` and a copy-paste `example`.
- Shared arguments live in top-level `arguments`; a method argument without `help` points to one.
- Argument `default` documents a default; `json_only` keeps a field out of the text syntax but in machine help.
- Methods keep their written order.
- A `role` is one name or a list, any of which grants the method; tiers are spelled out, never inferred.
- Configuration keys may state `example` and `default`.
- Unknown fields, bad types and duplicate argument names are refused by name.
- Unknown Configuration keys and values outside an enum are warned about, not refused.
- These describe calls; the agent still checks every call itself.
- Help hides methods whose role the caller lacks; the Owner and Maintainers see every method.

</details>

<details>
<summary>What each help answer contains</summary>

- `help`, `help-config` and `help-secret` answer text.
- `help-json` answers one object: description, license, version, released, author, homepage, docs, methods, asks, config, secrets, `body_formats` and `hidden_methods`, plus `image` and `image_sha256` when the package names a picture.
- `hidden_methods` holds only a `count` and the sorted required role names, never method names, descriptions, arguments or examples.
- Native scope limits apply before the count; the Owner and Maintainers see zero.
- Secrets are name, help, required and has-default flags, never values.
- Optional identity fields are left out when absent.
- No host env file or stored Secret is read to build help.

</details>

## Agents that serve themselves

`"serves": "itself"` is a long-lived program that reads its own inbox through a client library, such as the [Slack agent](../../src/agents/slack/README.md). The runner keeps it running instead of starting it per message.

- 🧭 Build and check one with the [create-agent prompt](../agents/create-agent-prompt.md#prompt-to-paste).
- 🪪 Register its record yourself and hand its token once into `runner/tokens/`, as for any [existing agent](security.md#what-runs-as-what); until then it is refused by name.
- 🔁 A process that exits is restarted after 1 s, doubling to 30 s if it keeps dying.
- 🩹 An agent that reports it is [not configured](operations.md#not-configured) waits: fix its settings and `reload`.

<details>
<summary>Processes, environment, changes and stopping</summary>

| | |
|---|---|
| Processes | A fixed count (`processes` as a number), each in the agent's cgroup and sandbox |
| What it is told | `AGENT_BUS_NAME`; its own `AGENT_BUS_TOKEN`, since it talks to the bus itself; `AGENT_BUS_ADDR` with the bus socket mounted in; `AGENT_BUS_WORK`, its work folder; `AGENT_BUS_CONFIG` at start when configured; its env files. Not the bus Secret: it reads that as its record |
| A change | A changed command, package files, Configuration, env values or private env-source classification restarts it at `reload`. Package comparison skips `__pycache__` directories and entries matching `*.pyc` or `*.local*`. It also skips the package's own [`ignore_changes`](#package-options); a bad entry there stops the running agent at the next `reload` until it is fixed. The runner's log names the first changed path, never its content. A bundled agent running from a Git checkout also restarts when its shared, client or version inputs change. |
| Stopping | `SIGTERM` to its processes, then its cgroup is killed after its `deadline`, 10 s by default |
| A bus restart | Only the socket is mounted, never its folder, whose account sockets would identify it as the runner. A new socket cannot appear in the mount, so each sandboxed process is stopped and started again within about 2 s of the new socket |
| `env.dist` | Only describes its keys: no defaults are injected and no requirements enforced |

</details>

### Start on demand

With `"start": "on-demand"`, the runner starts the agent's processes when a message waits, and they end after `idle` without work.

- 📨 No message is lost: a process ends only with nothing in hand, and a message that comes meanwhile waits in the inbox and starts the agent again. The first message after a pause also waits for the start.
- 🔢 `processes` is the count while it runs. When every running process is busy and a message waits, the runner starts those that have ended.
- 🚀 The agent also starts with the runner, after a `reload` that changes it, after a bus restart and after a crash; then it ends when idle.
- 👀 While it is off, `status` says `on demand`, `agent-bus ls` still lists it, and the runner answers its help and status.
- 🧩 The process ends itself: the runner gives it `AGENT_BUS_IDLE`, in seconds, and the agent's own code exits with 0 after that long without work. An agent whose code does not do that keeps running.
- ⏰ Not for an agent that watches something or keeps a timer: while it is off, nothing runs.
- 🧠 Not for an agent that keeps something only in memory, as `#eventlog` does with notices and warnings: it is gone when the process ends.
- 📦 `#ai`, `#bedrock`, `#voyage` and `#rag` start on demand. `#ai`, `#voyage` and `#rag` stay up while a batch job of theirs is unfinished. To keep one always on, write `{"start": null}` in its [override](#overriding-the-authors-options).

### Author stop responsibilities

- When stopping, the agent stops intake, finishes or cancels bounded work, preserves progress and closes resources inside its client's documented stop/drain behavior ([client references](../../src/clients/README.md#what-you-get)). Use that behavior rather than a second independent drain loop.
- Stay inside the runner's existing [stop boundary](#agents-that-serve-themselves). An interrupted effect is not necessarily undone; stopping adds no retry or completion guarantee beyond the client's documented drain. Client-specific cancellation limits still apply, such as [Python's running handler threads](../../src/clients/python/README.md#technical-details).

## Inventory

`runner/agents.json` is a JSON object keyed by package name or `package/instance`:

- 📦 Shared packages run by default, even with no entry. Bundled packages require explicit `enabled:true` ([agent directories](#agent-directories)).
- 🔤 Each name part uses letters, digits, `_`, `.` or `-`, starts with a letter, digit or `_`, and has at most 64 characters.
- 🚫 Extra path parts, or an entry for a package not found in the agent directories, are refused.
- 📋 [agents.json.dist](agents.json.dist) shows every key with an example value.

| Key | Meaning |
|---|---|
| `enabled` | `false` keeps the entry installed but unserved; default `true` for shared packages and `false` for bundled packages. The runner's `enable` and `disable` [calls](operations.md#controlling-one-agent) write it |
| `name` | A complete bus name, taken as written; default `#<key>`, bare. An agent whose only kept token is named `#<key>@<realm>` keeps that name. So does every agent where the bus keeps a name and its own-realm spelling as two records, as in a directory-backed realm, when the runner's own name carries the realm |
| `tags` | Labels added to the package's own |
| `share` | `true` makes this agent's reads say they are one of a pool, so a second runner may read the same name beside it; default `false`. The second runner is handed the name's token once, as for any name it did not register, and its entry says `share` too. Each read also states the runner's host, the machine's hostname, which the listing shows; a hostname the daemon would refuse is left out, never failing the read ([where a pool member says it is](../05-discovery.md#where-a-pool-member-says-it-is)) |
| `sandbox` | Linux only: `on` (the default, except for an agent with `needs.desktop`) or `off` for this entry; read [security](security.md#isolation-today) first. On macOS the key is refused by name ([macOS runner](../platforms/macos.md#client-and-runner)) |
| `limits` | The whole agent's [limits](#limits) |
| `roots` | Absolute directories an agent with `needs.dir` may watch; its Configuration `dir` must resolve, symlinks followed, inside one of them. Default empty: such an agent is refused until the node owner lists a root ([`needs.dir`](security.md#isolation-today)) |

Disable a package and give an instance its own name; merge these into your existing file:

```json
{
  "hello": {"enabled": false},
  "mail/work": {"enabled": true, "name": "#work-mail@your-realm"}
}
```

## Overriding the author's options

- 🛠️ The host changes run options without touching the checkout.
- 📄 `runner/<agent>/agent.json` applies to the agent and every instance; `runner/<agent>/<instance>/agent.json` to one instance, after it.
- 🧩 Each is a JSON Merge Patch of `agent.json`; `null` removes a key, back to the built-in default.

| May override | May not |
|---|---|
| `processes`, `idle`, `deadline`, `depends`, `start` | Everything else: `command`, `form`, `serves` and the rest describe what the code is |

Give the agent three processes and two minutes per run:

```json
{"processes": 3, "deadline": "2m"}
```

- 🚫 A key that may not be overridden refuses the agent at `reload`, naming the file and the key; the runner's `write` call refuses it before writing.
- 🔗 `{"depends": []}` drops a dependency that runs elsewhere; the list replaces the author's whole list.

## Overriding a settings file

- 🛠️ An agent that ships its own settings in a JSON file reads them where it always did; the host changes them without editing the package.
- 📄 `runner/<agent>/<file>.json` applies to the agent and every instance; `runner/<agent>/<instance>/<file>.json` to one instance, after it.
- 🧩 Each is a JSON Merge Patch of the shipped file: nested objects merge, `null` removes a key, a list replaces the shipped list whole.
- 🔒 The runner mounts the merged file read-only over the shipped path inside the sandbox; the file on disk stays the author's.

Turn one nested setting off and keep the rest, in `runner/hello/settings.json`:

```json
{"retry": {"enabled": false}}
```

- 🚫 An override of a file the package does not ship refuses the agent at `reload`, naming the file.
- 🛡️ An agent running with the sandbox off is refused too: there is nowhere to mount the file.
- 🔄 A changed override restarts a kept agent at `reload`; a one-message agent reads it on its next run.
- Install validation leaves live merged files untouched; reload publishes complete merged files and discards interrupted temporary output.

## Limits

An entry's `limits` bound the whole agent, all its processes together, in its own cgroup ([isolation](security.md#isolation-today)). Each key is optional.

| Key | Means | Default |
|---|---|---|
| `memory` | Memory, as `512M` or `1G`; no swap; also the size of its `/tmp` | `512M` |
| `cpu` | A share of one CPU, as `150%` | unbounded |
| `processes` | Processes and threads at once | `64` |
| `files` | Open files, per process | `1024` |
| `io_weight` | Disk I/O weight, 1–10000 | the kernel's, 100 |
| `disk` | What its work folder may hold, measured after each run; above it the agent stops until emptied and reloaded | `1G` |

Give the work mail agent more room:

```json
{"mail/work": {"limits": {"memory": "1G", "cpu": "200%", "processes": 32}}}
```

- 🚫 A malformed limit, or a `needs.memory` above `memory`, refuses the agent by name.
- 🔁 A change applies at `reload`, to running processes too.

## Environment files

- 📝 One `KEY=value` per line, in the bus's [env-file syntax](../03-records-service.md#env-file-syntax).
- 🚫 Values are not shell code: `$VAR` is not expanded.
- ✅ In `env.dist` only a trailing `# required` comment marks a key required (the whole comment or its first word).
- 💤 An unmarked key is optional, even a bare `KEY=`; any key may have a default.
- 🔗 Layers stack; a required key must end up nonempty, and its own default counts unless a later layer empties it.
- 🩹 A missing requirement reports `needs KEY`.
- 💬 Comment lines right above a key describe it; `help-secret` shows required or optional and `has default`, never the value.
- 🔑 Real secrets go in a private host env file or the record's Secret, never in `env.dist`.
- 🔌 An agent that serves itself reads its own Secret; its `env.dist` only describes keys.

<details>
<summary>An env.dist with quoting and comments</summary>

```dotenv
# Non-secret defaults go in env.dist
HOST=mail.example.com
FOLDER="INBOX/Work"
USER= # required
OPTIONAL=
MODE=prod # required
```

</details>

## Apply and check

- 🔁 Call the runner's `reload`; a refusal names the agent and the reason.
- ⏳ It waits up to 15 seconds, or the caller's shorter deadline, for restarted kept agents to come back.
- 🟡 One not ready yet shows `starting`; check `status` before using it.
- 🌐 Author files and host settings can be inspected, and host settings edited, over the bus; env reads return names and digests rather than values ([the host's files](operations.md#the-hosts-files-over-the-bus)); a write applies at once.
- 🩺 Commands: [reading status](operations.md#reading-status); errors: [why an agent was refused](operations.md#why-an-agent-was-refused).

## Technical details

<details>
<summary>Order and precedence</summary>

- Env layers apply in order: `env.dist`, the record's Secret, `runner/<agent>/env`, then `runner/<agent>/<instance>/env`; each later one wins.
- Option overrides apply in order: the author's `agent.json`, the agent-wide override, then the instance override.
- Which secret source wins, and file permissions: [security](security.md#secrets).
- Runner-started scripts get the `env.dist` defaults and required-key checks; an agent that serves itself does not, and gets no bus Secret in its environment either: its env is the `runner/` layers alone, and it reads its Secret as its record's.

</details>
