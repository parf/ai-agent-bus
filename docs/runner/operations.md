# Running and checking the runner

📌 **TL;DR:**
- **Problem:** a script that quietly stops answering looks fine until someone needs it, and finding out why means logging in and digging.
- **Outcome:** one call tells you which agents run and why any of them does not; one more starts, stops or reloads them.
- **Start:** ask your runner for its health line: `agent-bus call '#runner@<realm>' --status` ([Try this first](#try-this-first)).

## Why you'd want it

- 🔍 **An agent stops and nobody notices.** Now `status` lists every agent, and one it cannot serve shows with the reason in words.
- 🔁 **Restarting means a server login.** Now you start, stop, restart, enable or disable one agent with a call.
- 📝 **Changing a setting means editing files by hand.** Now you read and write the runner's settings files with a call, and the change applies at once.
- 🧾 **Nobody knows what the script said.** Now everything an agent writes to its error output is in one journal, line by line, under its name.

## What you get

- ✅ **One health line:** running counts, on-demand and unconfigured counts, and any agent that is down.
- ✅ **Full status:** one row per installed agent, with its state, sandbox, limits and last exit.
- ✅ **Per-agent controls:** `start`, `stop`, `restart`, `enable`, `disable`.
- ✅ **Settings over the bus:** `read`, `write`, `create`, `delete` on the runner's own settings files.
- ✅ **Safe reloads:** `reload` rereads the files; an unchanged agent keeps running.
- ⚠️ **A new agent refuses outsiders** until you widen its ACL, however healthy `status` looks.
- ⚠️ **Secret values never come back:** reading an env file returns its variable names and digest only.
- ✅ **Deploy over the bus:** install a bundled package or a repository pinned to a full commit; remove its code and settings while keeping data and names.
- ✅ **Encrypted backups:** `backup` writes `runner/` encrypted to your enrolled SSH key; `restore` puts it back on a new host.

## Try this first

Find your runner's name with `agent-bus ls --kind=agent`, then inspect it:

```sh
agent-bus call '#runner@<realm>' --wait 15s status
```

Replace the name with the one from your listing. The answer includes each agent's state and any refusal reason. On-demand agents start a process per message; disabled agents do not count as failures.

## Where to look

| To find out | Use |
|---|---|
| whether your runner is up | `systemctl status agent-bus-runner` |
| what it serves, and why something was refused | `agent-bus call '#runner@<realm>' status` |
| what it and its agents said | `journalctl -u agent-bus-runner` |
| what a [user-account runner](setup.md#a-persons-user-account-runner) and its agents said, as that person | Linux: `journalctl --user -u agent-bus-runner`; macOS: `~/.local/state/agent-bus/runner/stderr.log`, or `~/Library/Application Support/agent-bus/logs/runner.log` with a [user install](../platforms/macos.md) |

- **The host runner is the node Owner's agent,** `#runner@<realm>`; a named runner is `#runner/<role>@<realm>`, unit `agent-bus-runner@<role>`. They are separate records: neither name gives power over the other ([agent templates](../03-records-agent.md#agent-templates)).
- **It answers** `status`, `reload`, the [controls](#controlling-one-agent), [file calls](#the-hosts-files-over-the-bus), [deployment calls](#deploying-an-agent) and [`backup`](#backing-up-the-runner).
- **`status` is for anyone its ACL admits.** Everything else is for its Owner and Maintainers only, since it can replace your host env files ([who may manage the runner](security.md#who-may-manage-the-runner)).
- **`--status`** gives the one-line verdict; plain `status` gives the full JSON the runner page and scripts use.
- An enabled agent awaiting configuration counts separately from running agents and failures. The verdict can read `ok: 3/3 running, 1 unconfigured`.

## Reading `status`

- **The answer is JSON:** the runner's name and version, one row per installed agent, and `error` if the load failed as a whole.
- A selected package or instance appears even when refused, with its reason. Metadata-only standalone services managed outside this runner are not selected ([agent directories](configuration.md#agent-directories)).

| `state` | Means |
|---|---|
| `idle` | served, nothing running |
| `on demand` | served, off until a message waits ([start on demand](configuration.md#start-on-demand)) |
| `running` | one or more processes working; `processes.running` counts them |
| `refused` | not served; `reason` says why, in words |
| `unconfigured` | the agent exited 78; fix its configuration and use `reload` ([not configured](#not-configured)) |
| `available` | Bundled code is installed; enable it in the inventory to serve it |
| `disabled` | `"enabled": false` in `runner/agents.json` |
| `stopped` | enabled and supported, but not being served: a `stop` call (its `reason` says so), or an agent whose registration failed |
| `installing` | an install of its package is under way, from the call to its publish; a new package has a row of its own until then |

- **`agent_dir`** names the selected package directory. Shared packages override bundles of the same name; see [agent directories](configuration.md#agent-directories).
- **`processes`** reports `running`, `min` and `max`. For a per-message `args` or `json` script only `max` is in force ([configuration controls](security.md#configuration-controls)).
- **More fields** (start times, paths, sandbox, limits, last exit) are under [Technical details](#technical-details).

## Controlling one agent

- **Each control is `<verb> <agent>`,** naming the agent or its `agents.json` key.
- **It answers as `status` does,** or `error: …` naming what was wrong.
- **Only the runner's Owner and Maintainers** may make them.
- **Example:** `restart #mail/work@node.example`, sent as the body of an `agent-bus call` to your runner, restarts that one agent.

| Call | Does | Lasts |
|---|---|---|
| `stop <agent>` | stops serving it: a kept process drains as a runner stop does, a message already being run finishes, the rest waits in its inbox | until `reload` or the runner's restart |
| `start <agent>` | serves it again | — |
| `restart <agent>` | `stop`, then `start` | — |
| `disable <agent>` | writes `"enabled": false` on its `runner/agents.json` entry, keeping every other entry and field | until changed |
| `enable <agent>` | writes `"enabled": true` there | until changed |

- **Each control rereads the host's files** as `reload` does, so its answer is what is on disk.
- **Only `reload` itself** forgets what `stop` calls took down.
- **Changes run one at a time, in the order the runner took them:** `reload`, the controls, `write`, `create`, `delete`, `remove` and an install's publish. `status` and `read` answer at once, even while a change waits.
- **At most 16 changes wait.** One more is refused at once with `error: busy: …`; send it again once they are answered.
- **A stopping runner answers every waiting change** with `error: runner stopping`.

## Deploying an agent

- **Who:** the runner's Owner and Maintainers, through its ordinary ACL; forwarded roles do not grant deployment access.
- **From the Web Face:** the runner's Host settings install a package; an agent's own page updates it, or removes a writable one from its danger zone.
- **Where:** a host-provisioned writable `--agents` directory. A read-only directory is refused; the runner creates no privileged deployment root.
- **Source:** a bundled name, or an HTTPS/SSH repository and a full commit id. The host needs Git and a route to the repository.

| Call | Result |
|---|---|
| `install <agent>` | Copies and checks the bundled package, then serves it; a contributor checkout can run its trusted packager |
| `install <agent> git <url> <full-commit>` | Fetches the exact 40- or 64-hex commit, verifies its identity, checks and serves it |
| `install --replace <agent> …` | Replaces an existing writable package as a whole tree; stale files disappear and host settings stay |
| `remove <agent>` | Removes the writable package, its inventory entries, env and overrides; answers what it kept: work data, tokens and bus records |

- **Existing packages need `--replace`.** A failed fetch or package check leaves the installed tree and inventory unchanged.
- **The fetch or build waits for nothing;** the publish then waits its turn with the other changes. A second install of the same package meanwhile is refused as busy.
- **The later call wins:** a `stop` or `remove` of the package carried out while it is fetched or built drops the install. Its caller gets `error: superseded by stop: …` or `error: superseded by remove: …`, and the live package stays as the later call left it.
- **Bundled names cannot be removed,** including a writable package shadowing a bundle: disable the agent instead.
- **Repository rule:** a self-contained package with a regular `agent.json` at its root. Subdirectory layouts, special files and symbolic links escaping the package are refused.
- **Pins only:** branches, tags, shortened commits and floating `HEAD` are refused. URLs carry no username, password, query or fragment; no credential or source bytes belong in the call.
- Private env values are not returned by the [file calls](#the-hosts-files-over-the-bus). Installing code does not grant another identity or change an ACL.

<details>
<summary>Host-provisioned private Git access</summary>

| Host file | Use |
|---|---|
| `runner/.deploy/id` | SSH private key |
| `runner/.deploy/known_hosts` | Trusted SSH host keys |
| `runner/.deploy/ssh_config` | Optional host configuration, including the SSH user for a host alias |

- These private files are outside the runner's read/write namespace.
- A deployment call never supplies or returns them.

- Git uses an isolated home and configuration; no ambient credential helper or SSH agent, and no interactive prompt.
- Hooks are disabled; transports are HTTPS/SSH only, with strict SSH host-key checking.
- A failed fetch reports the operation without returning Git's remote output.
- HTTPS access uses no call-supplied credentials.

</details>

## The host's files over the bus

- **Which files:** those of [configuration](configuration.md#where-settings-belong), named from the runner's home.
- **Who:** the runner's Owner and Maintainers only.
- **Nothing else can be named:** not the kept tokens, not an agent's work.
- **Modes:** a write keeps the file's mode; a new file is `600`.
- **Secret values never come back.** A write carries them in a durable message ([the two secret stores](security.md#secrets)).
- **The web editor starts empty,** including after an invalid submission. To see values, use host access and the `runner_dir` that `status` reports.

| Call | Does |
|---|---|
| `read <file>` | Host env files answer `file`, `exists`, `sha256` (of the original bytes), `size` and variable `names`, never values. Other files answer `file`, `exists`, `content`. An absent file says `exists: false` |
| `write <file>` + the content | the content is everything after the first line. It is checked as the runner will read it — env syntax, `agents.json` an object with valid limits, an override's keys, a settings override a JSON object naming a file the agent ships — and refused with `error: …` and the file untouched, or replaces the file whole and applies it as `reload` does, answering as `status` |
| `create <agent>/<instance>` | adds its `agents.json` entry, enabled, and an empty `runner/<agent>/<instance>/env`; applied |
| `delete <agent>/<instance>` | removes the entry, its `env` and its overrides; its work directory, kept token and bus record stay |

| File | `read` | `write` |
|---|---|---|
| `agent.d/<agent>/agent.json`, `agent.d/<agent>/env.dist` | yes | no: the author's |
| `runner/agents.json` | yes | yes |
| `runner/<agent>/env`, `runner/<agent>/<instance>/env` | digest and variable names only | yes, whole replacement |
| `runner/<agent>/agent.json`, `runner/<agent>/<instance>/agent.json` | yes | yes ([overrides](configuration.md#overriding-the-authors-options)) |
| `runner/<agent>/<file>.json`, `runner/<agent>/<instance>/<file>.json` | yes | yes, for a file the agent ships ([settings overrides](configuration.md#overriding-a-settings-file)) |

- **Example:** `create mail/home` adds an instance; `write runner/mail/home/env` with `IMAP_USER=carol` on the next line sets its variable.
- **Each `status` row has a `key`,** the `<agent>` or `<agent>/<instance>` its files are named by.
- **A path through a symbolic link is refused,** except the package directory itself ([linked checkout](#install-a-custom-package)).
- **`tokens`, `work` and `backups` under `runner/` are the runner's own,** so an agent of any of those names has its author's files read and no host files or instances, and no install takes the name.

## Installing, changing and removing an agent

### Use a bundled agent

1. Choose an agent from the [catalogue](../agents/README.md#choose-an-agent).
2. Follow its guide for Configuration, credentials and access. Preserve unrelated settings.
3. Set `enabled:true` in the [inventory](configuration.md#inventory), then reload the runner.

Bundled agents stay off until explicitly enabled. Do not copy or build a second package to enable one.

### Install a custom package

Install reviewed code into the host's shared `agent.d/<agent>` directory, with its `agent.json` and `env.dist`, then configure and reload. Custom-package directories can run without an inventory entry; disable the entry while preparing credentials and access.

- **A linked checkout works:** `agent.d/<agent>` may be a symbolic link to a directory, such as a git checkout elsewhere: `sudo ln -s /home/carol/src/hello /var/lib/agent-bus/agent.d/hello`, then `reload`. The runner reads and runs the link's target.
- **Whoever can write the target changes the agent's code,** and the runner account must be able to read it.
- **A link to nothing, to a file, into the runner's own directory or back into `agent.d` is refused by name.** The file calls (`read`, `write`) refuse a link inside the package.
- **`reload` picks up a `git pull`** in the checkout. `install --replace` replaces the link with a real directory, and `remove` unlinks it; the checkout is never written to or deleted.
- **A runner that starts removes the staging a cut-off install or remove left** (`.install-*` and `.remove-*` directories, a link there only as a link); one that holds the previous package or settings is kept and named in the journal, and one a running install or remove still holds, even from another runner, is left alone: a staging directory takes its name only after its lease is locked, so a directory whose lease nobody holds is abandoned, however new.

An inventory entry can disable a package, name it explicitly or declare its instances. The [directory-selection rules](configuration.md#agent-directories) explain shared packages and bundled fallback.

What takes effect when:

| Change | Takes effect |
|---|---|
| a script's contents | the next message: each message starts a fresh process |
| `agent.json`, an env file or the inventory | `reload` |
| a code update that changes those files | `reload`; a process already handling a message is not replaced by editing its file |
| a new directory, even one added while the runner runs | `reload` |
| a kept agent's installed package files | `reload` restarts it; identical files leave it running, and `.git` is not compared |
| a kept agent's sandbox, network or limits | `reload` restarts it: a running process keeps the jail it started in |
| any other setting of a kept agent's inventory entry, with its package and env unchanged | `reload` sends its processes `SIGHUP` to reread their configuration; one that does not handle it exits and is started again at once |
| per-message to self-serving, or back | `reload` stops the old mode and starts the new one |

### Disable or remove

- To stop one instance while keeping settings and code, set `enabled:false` in its inventory entry and reload.
- Keep bundled code installed for other instances. Removing an inventory entry alone can re-enable a shared package, whose default is on.
- To remove custom shared code, disable its entries, reload, then remove that package directory and unwanted settings. A shared directory shadows a bundled package with the same name; deleting it permits fallback on the next reload, so retain `enabled:false` if it must stay stopped.
- Queued messages and bus records remain until explicitly removed. Keep work directories, tokens and subscriptions when they are needed for recovery.

## Backing up the runner

`backup` encrypts `runner/` with [age](https://github.com/FiloSottile/age#ssh-keys) to your enrolled `ssh-ed25519` keys and writes it to `runner/backups/`:

```sh
agent-bus call '#runner@<realm>' --wait 2m backup
```

- **Who:** the runner's Owner and Maintainers, or a schedule one of them sets.
- **To whom:** the keys enrolled on the daemon for the runner's Owner, under the Owner's exact name ([SSH admin](../administration.md#ssh-admin)). A system runner and a [user-account runner](setup.md#a-persons-user-account-runner) are answered alike. The runner asks the daemon for them and never holds a private key; with none enrolled the call is refused by name.
- **Where:** `runner/backups/runner-<host>-<time>.tar.gz.age` and its public `.info`, both new files, never replaced. **An archive stays on this disk until you copy it off.**
- **The answer** is the `.info` sidecar: host, time, package names, what is left out and the recipient fingerprints, never a value.
- **Needs `age` on the host:** backup and restore use absolute PATH directories on Linux. On macOS they also check `/opt/homebrew/bin` and `/usr/local/bin`. The resolved file must be a regular executable, protected from group and other writes. Its owner must be root, the calling login or, for a Homebrew path, the owner of that bin directory. Every directory above the resolved file must meet the same ownership and write rules, with a [macOS Homebrew exception](../platforms/macos.md#homebrew-executable-paths). An unsafe file or directory is refused by path.
  If an `age` executable you installed has mode `0775`, run `chmod g-w /path/to/age` on the resolved file to remove group write permission.
- **A symbolic link or special file under `runner/`** refuses the backup by name.

| In the backup | Left out |
|---|---|
| `runner.env`, `agents.json`, `tokens/`, every env file and override | `work/`: each agent's data, backed up by the agent; `.deploy/`: the host's git access; `.merged/`: rebuilt at `reload`; `backups/` |

## Restoring a backup

Run it on the host, with the private key that matches an enrolled one:

```sh
agent-bus-runner restore <archive> --key="$HOME/.ssh/id_ed25519" --host=/var/lib/agent-bus/runner
```

- **Checks first:** it decrypts, checks every file's hash and the `.info` beside the archive when present. Any other key, or a changed archive, writes nothing.
- **Empty target only:** a `--host` directory that holds anything is refused. Stop the runner and move its directory aside first.
- **As root,** the directory must exist and belong to the runner's account; restored files take its owner. Directories are `0700` and files `0600`.
- **It puts back `runner/` only.** It names each package to reinstall, with the directory it had, and `.deploy/` to re-provision; nothing is fetched.

Then [install each named package](#install-a-custom-package) and start the runner.

## Why an agent was refused

Every reason is a sentence in the `status` row and in the journal. The common ones, as they read:

| Reason | What to do |
|---|---|
| `agent.json: missing` | the directory has no `agent.json` |
| `agent.json: json: unknown field "comand"` | a misspelled key; the files are read strictly, by name |
| `agent.json: command is required` | a required field |
| `agent.json: description is required` | description is missing, empty or whitespace-only |
| `agent.json: form "x" is not args, json or jsonl` | a form that does not exist |
| `… serves itself, so the runner does not register it; its Owner registers it and hands it over once …` | register the agent yourself and put its token in the named file ([agents that serve themselves](configuration.md#agents-that-serve-themselves)) |
| `an agent that serves itself takes a fixed count of processes` | give `processes` a number, not a range |
| `a template: configure an instance under runner/mail/<instance>/env (it needs IMAP_USER)` | `env.dist` requires a variable, so the agent runs only as a configured instance |
| `needs IMAP_USER` | that instance is still missing one |
| `…/agent.d/hello is a symbolic link that leads nowhere: …` or `… which is not a directory` | point the link at the package's directory, or remove it |
| `agents.json: no agent mail is installed in agent.d` | an entry naming nothing installed — usually a typo left to look harmless |
| `the sandbox is on and this host cannot give the agent a cgroup: …` | the runner's unit lacks a delegated cgroup subtree; reinstall it with setup, or turn the sandbox off for that agent ([isolation](security.md#isolation-today)) |
| `it needs 2G of memory and this host gives it … bytes (limits.memory)` | raise the host's `limits.memory` for it, or lower its `needs.memory` ([limits](configuration.md#limits)) |
| `its work directory holds … bytes, over its disk limit of … (limits.disk); empty … and reload` | empty the named directory, then `reload` |
| `#hello@host is also the name of hello2` | two installed agents resolve to one name; both are refused |
| `agents.json: sandbox "maybe" is on or off` | those are the two settings |
| `the sandbox is on and this host cannot give one: bubblewrap is not installed` | install bubblewrap, or set `"sandbox": "off"` for that agent and read [what that gives up](security.md#isolation-today) |
| `the sandbox is on and this host cannot give one: bubblewrap cannot make a sandbox here` | usually unprivileged user namespaces turned off on the host |

- **An `agents.json` that cannot be read refuses the whole load:** `status` carries `error`, the agent list is empty, and the journal says `nothing loaded`.
- **Why:** every agent's host decisions are in that one file, so the runner will not guess at half of them.
- **Secret and Configuration:** keep secrets in Secret and settings in Configuration ([rule](../03-records-agent.md#configuring-a-template)).
- **Record Configuration is not a host file.** Each new script process reads it as `AGENT_BUS_CONFIG`; a kept process sees changes after a restart or `reload` ([record configuration](../03-records-agent.md#configuring-a-template)).

## Not configured

An agent that exits **78** (`EX_CONFIG`) is `unconfigured`:

- The runner stops application work and automatic restarts. Ordinary messages stay queued; with a stored token, its asks-only reader can still answer help and status.
- **Its last stderr line is the `reason`** in `status`, even an unterminated one; no stderr means no reason. The line is bounded by the script-answer size limit. An agent that serves itself reads `unconfigured; see the runner journal` instead: the runner cannot mask the Secret it fetched.
- **A script agent's triggering message is answered,** as that agent: `error: <agent> is not configured: <reason>`.
- **Other exit codes behave as usual:** a failed script logs its failure without an answer, and a kept process restarts with backoff.
- **To try again,** fix the settings or code, then call `reload`. Editing files alone does not resume it, and there is no timer or automatic retry.
- This rule applies to the managed runner; [dedicated scripts](../06-dedicated-runner.md#script-agents) have their own lifecycle.

## Reading the logs

The runner's log is its journal, not `agent-bus logs`. Follow it:

```sh
journalctl -u agent-bus-runner -f
```

- **`agent-bus logs` and `agent-bus stop`** belong to the dedicated `agent-bus run`, which [leaves a note](../06-dedicated-runner.md#stopping-it-and-reading-what-it-said) in the launching user's state directory. The runner leaves none, so they cannot see it.
- **`serving #hello@host, 3 at a time, sandbox bwrap`** when an agent is taken up: this names the backend; read its [isolation boundaries](security.md#isolation-today), including `sandbox off`.
- **`no longer serving …`** when it is dropped, and each refusal by name.
- **Everything the agents write on stderr,** each line prefixed with the agent's name.
- **A per-message script's stdout is its answer** and is not logged; a self-serving agent's stdout goes to the journal too.
- **Both streams pass the [private-value filter](security.md#secrets).**

### One agent's recent stderr over the bus

- **`logs <agent>`** answers what that agent wrote on stderr, as the journal got it, private values already filtered, as JSON: `{"agent": <key>, "stderr": <text>}`. A refusal is a plain `error: …` line.
- **Bounded:** the last 200 lines or 64 KiB, whichever is smaller.
- **Kept in memory since the runner started:** it outlasts the agent's restarts, not the runner's. With nothing written yet, `stderr` is empty.
- **Not for an agent that serves itself:** the runner never reads that agent's Secret, so it cannot mask it; `logs` refuses it as unavailable, and its stderr is never kept. A change of serving mode starts the kept stderr afresh.
- **Only the runner's Owner and Maintainers** may call it, through any bus call, AI sessions included; it answers at once, like `status`. The Web Face shows it on the agent's Manage page.

## When a call does not come back

| Symptom | Cause |
|---|---|
| the caller is refused | the agent's ACL still admits only you ([ACL](security.md#who-may-call-an-agent)) |
| `status` says `is <someone>'s now` or `the token kept … is not its any more` | the agent was transferred, or its token rotated: hand it over again ([what runs as what](security.md#what-runs-as-what)), or let its new person's runner serve it |
| `READERS` is `0` in `agent-bus ls` | no read is waiting at that instant; the process can be busy, starting or stopped. Inspect `status` for the actual state ([who owns what](security.md#what-runs-as-what)) |
| the caller waits, then gives up | a nonzero script exit, stalled work, connection failure or expired deadline can leave no answer; inspect status and logs before deciding whether retrying is safe |
| nothing ran at all | the caller's deadline had already passed when the message came up |
| the answer ends in `[agent-bus-runner: the answer was cut at 1048576 bytes]` | one answer is bounded at 1 MiB; the rest was dropped |
| `#runner` answers `error: … answers status, reload, start, …, not "x"` | the runner is not the agent you meant to call |
| `runner/mail/agent.json: form may not be overridden` | an override names what the code is; remove that key |

## Stopping and restarting

Stop and disable your runner, keeping every file ([the host runner](setup.md#the-host-runner)):

```sh
sudo /usr/local/bin/agent-bus-setup --runner disable --for <you>
```

- **`systemctl stop agent-bus-runner`** only stops it.
- **An abrupt stop can lose work already taken** ([durability](../04-messaging.md#durability)); everything still queued waits for the runner.
- **A restart resumes enabled agents:** they stay registered, their messages wait in their inboxes, and the runner keeps their tokens in `runner/tokens/`.
- **A daemon that goes away is not a failure:** the runner logs it and reads again.

## Technical details

<details>
<summary>Extra status fields</summary>

Optional observations describe the runner and the admitted settings, without reading the host or keeping a history:

| Field | Meaning |
|---|---|
| Runner `started_at` | when this runner process began, RFC 3339 UTC; not the deployment's saved start date |
| Runner `agent_dir`, `runner_dir` | the installed code and host-configuration paths this runner uses |
| Agent `serves` | `runner`: a script per message; `itself`: processes that read their own inbox |
| Agent `sandbox` | `on` or `off` for an agent currently being served; absent when not served |
| Agent `limits` | applied `memory_bytes`, `processes` (OS process limit), `files` (open files per process), and soft `disk_bytes`; absent with sandbox off or when not served. These are limits, not usage measurements |
| Agent `started_at` | earliest start among its currently live kept processes, RFC 3339 UTC; absent once none remain. Scripts report their current count in `processes.running`, without start times |
| Agent `last_exit` | latest kept-process exit or nonzero script exit observed since this load: `code` (`-1` for a signal), `at` after the wait completed (RFC 3339 UTC), `reason` (last stderr line, empty if none; `exited <code>; see the runner journal` for an agent that serves itself), and `signal` when one ended it, such as `killed` |

- **A fresh load clears `last_exit`;** the next real exit replaces it.
- **A failure to start a local process** does not invent an exit.
- **A successful script** does not replace its last failure.
- **Retiring processes** cannot overwrite their replacement's observation.
- **There is no** restart total, timer or exit history.

</details>

<details>
<summary>File names in the file calls</summary>

- **`agent.d/…` and `runner/…` are logical names.** The runner resolves them under `--agents` and `--host`, whatever their physical paths.
- **`status` still reports** the real `agent_dir` and `runner_dir`.
- **A message an agent had already taken as it was stopped** is run and answered, not dropped.

</details>

<details>
<summary>Process lifecycle and the unit</summary>

- **Per message:** the runner starts one process per message, up to the agent's `processes` maximum.
- **`jsonl`, kept:** each process is started once and given one message per line on its stdin, the `json` form's message JSON, up to `in_flight` at once (default 1). It writes one answer line per message, in any order: a JSON object with the `message_id` it answers and its `body`; an empty or absent body sends done. A line naming no message it holds is logged and dropped.
  - **Pool:** `processes` `min..max` starts `min`, adds one while a message waits, up to `max`, and stops a process above `min` with `SIGTERM` after `idle` (default 5 minutes) without a message.
  - **Failure:** a process past the agent's `deadline` on a message is killed; one that exits loses the messages it held, logged; either is started again with backoff. A change of its package, env, sandbox, limits, `processes` or `in_flight` restarts the pool at `reload`; any other setting change is `SIGHUP`.
- **Self-serving agents** ([agents that serve themselves](configuration.md#agents-that-serve-themselves)) are kept running, or [started on demand](configuration.md#start-on-demand): restarted with backoff when they exit, a killed one included, which `last_exit.signal` names; sent `SIGHUP` when their settings change and `SIGTERM` when they stop.
- **A message leaves the bus only when a process slot is free,** so a busy agent holds nothing back from an idle one, and work not yet taken stays queued if the runner stops.
- **The unit's first stop signal goes only to the runner** (`KillMode=mixed`), so it can drain agents itself.
- **A stopping runner starts nothing new:** an install or reload under way finishes publishing first and its agents are stopped with the rest; one published after that is served at the next start.
- **Systemd kills what is left after 30 seconds;** use a unit drop-in with a longer `TimeoutStopSec` when an agent needs a longer shutdown.

</details>
