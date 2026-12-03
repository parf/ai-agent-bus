# Runner

Status: **partly built.** The program, unit, `status`, `reload` and one-message
script serving are available. Read the [user guide](../../docs/runner/README.md)
for current behaviour, supported configuration and security limits.
This page describes the full target; features below are not all implemented.
Detail is in the [implementation page](runner-implementation.md#what-the-runner-does);
accepted runner choices are in [decisions](DECISIONS.md#recorded-decisions).

📌 **TL;DR:** The runner is `systemd-run` without the systemd (it still
borrows its cgroups): it starts processes, keeps pools of them, restarts the
ones that fail, and sandboxes every one. It turns a `git clone` into agents on
the bus, and is itself its person's agent: it creates every agent it runs for
that person, keeps each one's token, and reads each one's inbox as it, feeding
its messages to the processes. An agent runs on
demand, as one process, or as a pool, and a template runs one configured
instance per use.

## The rule

| | |
|---|---|
| **The runner is an agent** | its person's `#runner/<person>@<realm>`, never the person, deployed to by calls under its ACL; no ssh door and no account to be let into. Edge-runner naming (M.6b) moved to [R1.1](../R1.2/runner.md#edge-runners) |
| **It does the bus talking** | it creates each agent it runs for its person, keeping the token the creating `register` answers, and [reads each agent's own inbox](runner-implementation.md#many-names-into-one-inbox) and answers as it ([who it runs as](runner-implementation.md#who-it-runs-as)) |
| **A child holds no credential** | a script gets the message and gives back the answer |
| **A smart agent serves itself** | one whose `agent.json` says it serves itself, usually through a [client library](../../src/clients/README.md), is not registered by the runner: it holds its own token and reads its own inbox, and the runner only starts it and restarts it when it dies |
| **It mints nothing** | it serves a name only with the credential its creation answered or its Owner handed over, so deploying on a host never means impersonating a name |
| **Code is public, decisions are not** | `agent.d/` holds what an agent *is*, a checkout anyone may read; `runner/` holds what this host decided about it, secrets included |
| **Every agent is sandboxed** | each runs in its own cgroup, with limits on what it may spend and see; a sandbox that cannot be had is a refusal to start, never a quiet run without it ([sandboxing](#sandboxing)) |
| **It keeps its processes running** | a pool stays within its [`processes`](#kinds-of-agents) count, and a process that dies is restarted with backoff and reported by name |
| **A bus that is away is not a failed agent** | the runner reconnects; it restarts a child only when the child died |

## How it works

```mermaid
sequenceDiagram
    participant O as Owner
    participant R as #runner/owner@realm
    participant B as Bus
    participant C as Caller
    O->>O: git clone into agent.d/mail-fetcher
    O->>O: configure instance runner/mail-fetcher/work/
    O->>B: call #runner/owner@realm reload
    B->>R: reload
    R->>B: register #mail-fetcher/work@realm, create-only
    B->>R: created for the Owner, with its token
    C->>B: send to #mail-fetcher/work@realm
    R->>B: read #mail-fetcher/work@realm's inbox as it
    B->>R: the message
    R->>R: start or feed the process for that agent
    R->>B: reply as #mail-fetcher/work@realm
```

| Step | Who | What happens |
|---|---|---|
| 1. Install | the Owner | `git clone <agent> agent.d/<agent>`: its code, its `agent.json` and `env.dist` |
| 2. Configure | the Owner | for a template, one instance per use, each with its own `env` (and secrets) under `runner/<agent>/<instance>/` |
| 3. Reload | the Owner | `agent-bus call '#runner/owner@realm' reload`: the runner rereads what is installed and configured |
| 4. Serve | the runner | creates each new agent or instance for the Owner, keeping its token, and serves it in its kind, each process inside the agent's [sandbox](#sandboxing); one it cannot start is reported by name, never skipped |

`reload` means one thing for everything that has it: *reread your
configuration*. Sent to `#runner`, the runner rereads what is installed; a
kept process is sent [`SIGHUP`](#stop-and-reload).

## Kinds of agents

One setting, `processes`, says how many processes an agent may have: a number
is a fixed count, and `min..max` a range (owner decision, [№Q150](DECISIONS.md#recorded-decisions)).

| Kind | `processes` | Meaning |
|---|---|---|
| On demand | `0..1`, or `0..N` | nothing runs between messages; the runner starts a process for a message, at most N at once. The default |
| Single process | `1` | one process kept running, fed every message |
| Fixed pool | `33` | 33 processes kept running |
| Pool | `10..33` | at least 10 kept running, more started as messages wait, up to 33 |

The agent's form decides what a process lives for, and no second setting can
disagree with it ([forms](runner-implementation.md#additional-script-forms)):
a one-message form (`args`, `json`) runs once per message and exits, and a
stream form (`jsonl`, `msgpack`) is a kept process. A one-message form keeps
nothing, so for it `processes` caps how many run at once: `33` and `0..33` mean
the same. The author's `agent.json`
gives the default; the host's `agents.json` may change it.

### Stop and reload

The runner stops and reloads a process with the usual signals, so every agent
gets them, one that serves itself included (owner decision, [№Q150](DECISIONS.md#recorded-decisions)):

| Signal | The agent | Sent when |
|---|---|---|
| `SIGTERM` | finishes what it holds, answers it, and exits; `SIGKILL` once its deadline passes | a process above `min` has been idle; the runner is stopping |
| `SIGHUP` | rereads its configuration and keeps serving | the agent's configuration changed; `#runner` was sent `reload` |

**A configuration change waits for `reload`** (owner decision, [№Q19](DECISIONS.md#recorded-decisions)). Then the
runner signals each kept process of every agent whose env files, override
files or bus `config` changed (the record's `config_sha` moved); a one-message
form reads the new configuration at its next message. An env file or the bus
secret cannot reach a running process by a signal, since a process's
environment is set when it starts: a change to either **restarts the agent's
kept processes**, each draining what it holds as a stop does and bounded by the
same deadline, and the messages still queued wait in the daemon for the new
ones (owner decision, [№Q161](DECISIONS.md#recorded-decisions)).

**An agent that handles neither still works.** The runner sends `SIGTERM` only
to a process it knows is idle, so its default exit loses nothing; an unhandled
`SIGHUP` also exits, the runner starts it again, and a fresh start reads the
configuration. A process above `min` is idle after **5 minutes** without a
message by default; `agents.json` may change it (owner decision, [№Q154](DECISIONS.md#recorded-decisions)).

## Templates and instances

**An agent can be a template**, which runs only once configured, and then once
per configuration. `mail-fetcher` fetches one mailbox; a host runs one
instance per account, each a name of its own
([agent templates](../../docs/03-records-agent.md#agent-templates)):

| Instance | Its configuration |
|---|---|
| `#mail-fetcher/work@realm` | `runner/mail-fetcher/work/env`: the work account and its password |
| `#mail-fetcher/home@realm` | `runner/mail-fetcher/home/env`: the home account and its password |

An agent whose `env.dist` declares a variable with no default is a template:
it cannot start until an instance supplies it. One that declares none starts
as itself.

## What an agent ships

| File | Read by | May define |
|---|---|---|
| `agent.json` | the runner | what the code is and can do: command, form, whether it serves itself, `processes`, roles, what it depends on; every option is in [agent configuration](runner-config.md#the-authors-options) |
| `env.dist` | the runner | every variable the agent reads, with a default for each one that is not secret; one without a default is required, which is what makes a template |
| its own settings files | the agent | anything non-secret the code wants, shipped with it; a host [overrides](#overriding-a-shipped-file) them |

Never in any shipped file: a secret, a token, or anything this host decided.

### Overriding a shipped file

**The host overrides a shipped JSON file with its own file of the same name
and the same JSON** (owner decision, [№Q152](DECISIONS.md#recorded-decisions)). It sits in the same layers as the
env files, and the host's values win:

| Layer | Where |
|---|---|
| shipped | `agent.d/<agent>/<file>` |
| every instance on this host | `runner/<agent>/<file>` |
| one instance | `runner/<agent>/<instance>/<file>` |

The agent reads its file where it always does and sees the result, so its
code does not change. An override holds no secret, since secrets have one
home on the host, the env files ([secrets](#secrets)). It merges as a JSON
Merge Patch, may change only run options, never what the code is, and is
mounted over the shipped path inside the sandbox
([overriding a shipped file](runner-config.md#overriding-a-shipped-file), [№Q155](DECISIONS.md#recorded-decisions)).

## Secrets

The runner keeps **per-agent and per-instance env files**, injected into the
process before it starts, never as a path it could open. They duplicate and
extend the bus's own [record secret](../../docs/03-records-service.md#secrets),
which lives in the daemon:

| Layer, lowest first | Holds | Where |
|---|---|---|
| `env.dist` | declared variables and non-secret defaults | the agent's checkout |
| the record's bus secret | what the Owner set on the bus, in env-file form | the daemon |
| `runner/<agent>/env` | what every instance shares, such as one API key | this host |
| `runner/<agent>/<instance>/env` | this instance's own, such as its mailbox password | this host |

**Local wins over remote** (owner decision, [№Q153](DECISIONS.md#recorded-decisions)): a variable set in the
runner's env files overrides the same variable in the record's bus secret, and
an instance's own file overrides the agent's.

## Sandboxing

**Limiting what an agent's processes can do is one of the main reasons the
runner exists.** An agent is code from a `git clone`; the runner, not the
author, decides what it may spend and see.

| | |
|---|---|
| **One sandbox per agent** | an agent, or one instance of a template, is a cgroup; its processes are inside it, so a pool of 33 shares one ceiling and one runaway cannot starve the others |
| **Resources** | memory, CPU, number of processes, open files, disk I/O weight, and disk space in its work directory and `/tmp` |
| **Filesystem** | the system read-only, no home, a private `/tmp`; its checkout read-only, its own work directory writable |
| **Network** | none unless asked; named-host filtering (M.7) moved to [R1.1](../R1.2/runner.md#named-hosts) |
| **Privilege** | no new privileges, no capabilities, system calls limited to what a service needs, no devices |
| **Siblings** | every agent runs as the runner's one account, which alone keeps nothing apart; the sandbox must stop one agent seeing, signalling or tracing another's processes, or reading their environment |
| **The author asks, the host decides** | `agent.json` says what the code needs, such as the network or a memory size; `agents.json` sets the limits and wins. A need above the host's limit is refused at `reload`, by name |
| **On by default** | a managed agent is sandboxed unless the host turns it off for that agent, unlike the dedicated runner, where [sandboxing](../../docs/06-dedicated-runner.md#sandboxing) is opted into |
| **It fails closed** | a host that cannot sandbox refuses to start the agent; it never runs it unsandboxed |
| **What it costs is visible** | an agent killed for memory is reported as that, then restarted with backoff like any other death |

The same holds for an agent that serves itself: the runner starts it, so the
runner sandboxes it. The cgroups come from a subtree delegated to the
runner's own unit, and the sandbox is on by default (owner decision, [№Q157](DECISIONS.md#recorded-decisions));
the rest is applied by **bubblewrap**, each agent in namespaces of its own,
so no agent can see or touch another's processes; named-host network filtering
(M.7) moved to [R1.1](../R1.2/runner.md#named-hosts).
Detail is in the
[implementation page](runner-implementation.md#sandboxing).

## Runner hardening proposal

M.14 moved to [R1.2 runner hardening](../R1.2/runner-hardening.md#runner-hardening-proposal) by owner decision (to R1.1 on 2026-11-01, to R1.2 on 2026-11-06).

## J143 package digests and user-runner deploys

#ab-dir settled parts 1–2 on 2026-12-02. The owner chose installed packages for part 3 ([№RD193](DECISIONS.md#recorded-decisions)).
This belongs in R1 because it corrects the shipped runner's
reload behavior using its existing package sources and deployment interface.

[J143](../issues/done/2026-12/2026-12-02.md#runner) exposed a gap between reload
and deployment. A checkout edit can reach every kept instance of a package
on the next reload or rereading control, even during a deploy hold. Fresh
per-message processes can read the changed files sooner. A Python import
can cause a restart merely by writing bytecode. An edit to a shared module
can leave a kept process on old code because the digest walks just the agent
directory. [Source selection](../../src/cmd/agent-bus-runner/config.go#L188)
gives each instance of the selected package the same base digest, which
[reconciliation](../../src/cmd/agent-bus-runner/serve.go#L383) compares.

Until the fix is deployed, treat a user-runner reload or rereading control
after a FileScan landing as a deploy of all its checkout instances. List them
and warn their owners first, including mdhouse. Investigate from a worktree
or with `python3 -B`. Read the live checkout as text.

### 1. Ignore generated files

Apply the same digest exclusions to package and checkout support roots.
Skip directories named `__pycache__` and entries whose basename matches
`*.pyc` or `*.local*`, along with the existing `.git` exclusion. Keep the
content, relative path, mode and link-target checks for the remaining files.
Keep per-instance Configuration and env in the existing reconciliation path.

### 2. Include shared code

The import and packaging inventory covers the current bundled runtime
entry points. Standalone services run by their own units follow those units'
deployment paths.

| Entry points | Checkout dependencies | Installed form |
|---|---|---|
| FileScan and DBSync | Python client plus shared metadata, sync, subscription and filter code. | Both packagers copy these shared modules and the Python client under `support/`. [FileScan packager](../../src/agents/filescan/package.sh), [DBSync packager](../../src/agents/dbsync/package.sh) |
| AI, DB, Debug, Eventlog, Fetch, IMAP, Qdrant, RAG, Say, SMS-Telnyx, SMTP, Transcribe, TTS, Voyage and Webhook | Python shared modules for metadata and, where used, subscriptions, mail, provider calls, speech or env parsing. | The packagers copy the helpers each agent uses. [Shared modules](../../src/agents/shared/), [Eventlog packager](../../src/agents/eventlog/package.sh), [IMAP packager](../../src/agents/imap/package.sh) |
| tmux-sessions | The runner-managed standalone entry imports shared Python metadata and env parsing. Git, Logwatch, ServerInfo and Systemd also import shared Python; their manifests describe separate units. | tmux-sessions has its own self-contained runner packager. [tmux-sessions packager](../../src/agents/standalone/tmux-sessions/package.sh), [standalone selection](../../src/cmd/agent-bus-runner/directories.go#L202) |
| Slack, Telegram and Discord | Bun follows imports into `agents/shared` and the TypeScript client. | Each packager builds a single JS entry point that includes those imports. [Slack](../../src/agents/slack/package.sh), [Telegram](../../src/agents/telegram/package.sh), [Discord](../../src/agents/discord/package.sh) |

| Option | Effect |
|---|---|
| 🌟 Fold known checkout support into the digest for bundled agents selected from a Git checkout. Keep installed packages self-contained. | The supported checkout path picks up shared changes on reload. A shared change can restart several checkout agents because the digest covers shared roots, with no per-agent import graph. Installed packages continue to hash their packaged dependencies. |
| Rely on the packagers alone. | Deploys include the correct shared code because the package contains it. A user who intentionally keeps the supported checkout path still misses shared changes on reload. |
| Compute each agent's transitive imports. | Potentially restarts fewer checkout agents. Python path construction and dynamic imports, plus Bun's resolution rules, make a general loader-level scan hard to verify and maintain. |

Use the existing [checkout source boundary](../../src/cmd/agent-bus-runner/directories.go#L166)
to select the additional inputs. Hash stable relative inputs from
`src/agents/shared`, `src/clients/python/agent_bus`,
`src/clients/typescript/src`, and the runtime version files
`src/agents/VERSION` and `src/internal/version/VERSION`. Label each root in
the digest so identical relative names in different trees stay distinct.
Compute the common input digest once per load for each checkout. Scope the
walk to the repository's code inputs, outside dependency caches and build
output. Preserve the existing sandbox
read roots and symlink boundaries. Installed and release packages continue
to use their own trees and the [existing replacement path](../../docs/runner/operations.md#deploying-an-agent).
Use the existing manifests and runner commands.

### 3. Deployment choice

The owner selected installed packages ([№Q423](resolved.md#Q423)). Begin
with FileScan on this node's user runner. Its `agent.d/filescan` package
shadows the bundled checkout for all instances. Use `install filescan` for
a bundled-only agent and `install --replace filescan` if a writable entry
already exists. Start from a verified bundled release or a self-contained
package deployed with the existing full-commit form. A checkout used as the
bundled build source must be clean, fixed at the approved revision, and kept
there through staging. Verify the previous approved package can be
redeployed before the cutover.

Schedule the deployment with the owners of `wiki`, `mdhouse` and `memex`.
A package deploy is still a restart of the affected instances using that
package. Record the selected `agent_dir` and each instance's status and
start time before and after. Retain inventory, env, tokens, records and
work data. If readiness fails after publication, redeploy the previous
verified package and confirm each instance is healthy.

### Acceptance

Run against a throwaway runner and fixture packages. Check the running
worker identity or start count as well as the digest. The runner changes
need two readers.

| Part | Passing evidence | Mutant that must fail on an assertion |
|---|---|---|
| 1. Generated files | Add, change and remove `__pycache__`, `*.pyc` and `*.local*` in the package and a checkout support root. Reload and a rereading control keep a fixed worker running. An ordinary code or executable-mode change still restarts it. | Treat a new bytecode or local scratch entry as a digest input. |
| 2. Shared code | In distinct checkout fixtures, change only the shared Python sync module, a shared Bun module and a client source file. Each fresh digest causes the corresponding worker to restart. The same checkout edits leave an installed package's worker running. A package replacement carrying the new helper restarts it and yields the new fixture response. | Omit checkout support from the digest. The shared-only edit leaves the checkout worker on the old version. |
| 3. Installed deployment, if chosen | Start three FileScan fixture instances. Publish a vetted package to the writable package directory. Change the checkout and reload or operate on a different fixture. All three keep their installed code and worker identities. The next explicit replacement restarts the affected instances onto the new fixture version. Failed staging keeps the previous package and inventory, and a rollback after publication restores the old fixture version. Repeat the replacement check on a system-runner fixture. | Reverse installed and bundled source precedence. The installed-isolation case then observes the checkout version or an unwanted restart. |

## Open decisions

[№Q423](resolved.md#Q423) settled where this node's user runner gets shared-project agent code ([№RD193](DECISIONS.md#recorded-decisions)). [№Q15](DECISIONS.md#recorded-decisions), [№Q19](DECISIONS.md#recorded-decisions), [№Q33](DECISIONS.md#recorded-decisions),
[№Q139](DECISIONS.md#recorded-decisions), Q150–Q165 are settled ([decisions](DECISIONS.md#recorded-decisions)).
