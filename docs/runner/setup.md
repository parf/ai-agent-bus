# Install a runner

📌 **TL;DR:** Choose a separate service account for ordinary helpers, or your login account for agents that must use your files and sessions.

## The host runner

Install the node's [runner](README.md), the host runner:

```sh
sudo /usr/local/bin/agent-bus-setup --runner install
```

It belongs to the node Owner; `--for` goes only with `--name`. Add `--dry-run` to inspect the plan. Setup checks the existing installation and applies only missing or changed settings.

| Host runner | What it is |
|---|---|
| `agent-bus-runner` | a system account of its own, `nologin`, so the runner's secrets are apart from every login's |
| `/var/lib/agent-bus/agent.d/` | shared agents' code, root-owned, 755, readable by every runner account |
| `/var/lib/agent-bus/runner/` | `agent-bus-runner`'s alone, 700: its token in `runner.env`, the tokens of the agents it created, their work directories |
| `#runner@<realm>` | its Agent, owned by the node Owner, allowing `@owner`; the runner uses its own token ([runner identity](security.md#what-runs-as-what)) |
| `agent-bus-runner.service` | systemd unit under the separate account; only its private directory is writable, with delegated cgroups and no capabilities. It starts the runner of the current release, so an upgrade moves it; setup run from a checkout starts the runner beside it. It waits for the daemon and requires `runner.env` |

Add another system runner with `--name <role>`, for the person given by `--for` (the installer by default):

```sh
sudo /usr/local/bin/agent-bus-setup --runner install --name ops --for alice
```

| Runner `ops` | What it is |
|---|---|
| `agent-bus-runner-ops` | its own system account |
| `/var/lib/agent-bus/runner-ops/` | that account's alone, 700 |
| `#runner/ops@<realm>` | its Agent, owned by `alice` |
| `agent-bus-runner@ops.service` | an instance of `agent-bus-runner@.service`, the one template for named runners |

A role is a lowercase letter, then letters, digits and `_`, at most 15 characters; `host` and `runner` are reserved.

Replace `install` with a lifecycle verb when needed, adding `--name` for a named runner:

| Verb | Leaves the host with |
|---|---|
| `install` | everything above, started |
| `disable` | the unit stopped and disabled, every file kept |
| `enable` | the unit enabled and started; refused when nothing is installed |
| `uninstall` | no account, unit, private directory or runner Agent, and no template once the last named runner goes; shared `agent.d/` always stays, even with `--purge`, and the agents it created stay their owner's |

The runner accepts `--agents <dir>` (default `/var/lib/agent-bus/agent.d`)
and `--host <dir>` for its private directory (default `/var/lib/agent-bus/runner`).

Setup registers a new runner bare, as `#runner`, `#runner/<role>` or `#runner/<person>-user`; the bus answers it in its own realm too ([names](../01-identity-and-authority.md#names)). It preserves a single existing runner record, bare or in any realm; multiple matching records or a name exceeding 64 characters are refused.
Install and enable require an existing runner record to be an Agent owned by the intended owner. A lookup failure other than a missing record
aborts the plan, including uninstall, before local recovery files are removed.

- The runner reaches the bus through the shared socket with its token, so no account is mapped for it.
- Setup manages `runner.env`, which contains the runner's `AGENT_BUS_TOKEN`; do not edit it by hand.
- A node with no runner still serves every face.

## A runner on another machine

- 🖥️ Run agents on a box with no bus of its own, such as a GPU server or a machine beside a device, while they serve your main bus.
- 🔒 The box holds only its runner's token. Sandboxed agents keep their network off and reach the bus through the runner.
- 👤 Anyone who may register an agent may run one for their own machine; the runner serves only its owner's agents.

On the bus node, register the box's runner and pipe its token straight into setup on the box:

```sh
agent-bus-setup --runner edge --host gpu1 | ssh gpu1 sudo /usr/local/bin/agent-bus-setup --runner install --bus https://bus.example.com:6767 --fingerprint sha256:<hex>
```

The token travels only through standard input, so `sudo` on the box must not prompt. Get the fingerprint as for any [client over HTTPS](../02-access-remote.md#over-https).

| Edge runner | What it is |
|---|---|
| `#runner@gpu1` | its Agent, registered as any agent is: by you, or by the Owner for a person with `sudo … --for <person>`; `--host` is the box's host name or its first label |
| `agent-bus-runner.service` on the box | the host runner's unit, aimed at the bus: the address and pin in the unit, waiting for the network rather than a local daemon |
| `/var/lib/agent-bus/runner/` on the box | the runner's token in `runner.env`, its agents' tokens and work directories |
| `/var/lib/agent-bus/runner/relay/bus.sock` | the runner's relay, 0600: bound into each agent's sandbox, it carries the agent's own calls, with the agent's own token, to the bus and nowhere else |

- 🔐 **`--bus`** is an `https://` address. Plain `http://` is accepted only for a loopback address, such as an SSH tunnel, because the token would otherwise cross the network in the clear.
- 📌 **`--fingerprint`** pins the bus's certificate, so a self-signed bus works. Pass it on the command line: `AGENT_BUS_TLS_FINGERPRINT` is read too, but `ssh` and `sudo` usually drop it. With neither, the system's trust store decides.
- 🖨️ **The token prints once.** Setup refuses to write it to a terminal unless you add `--print-token`. Running it again reuses your runner and issues no new token; to replace one, pipe `agent-bus token --rotate '#runner@gpu1'` into the box's setup the same way. A retired runner must be reactivated first.
- 🏷️ **First come, first served.** A box's `#runner@<host>` belongs to whoever registers it first. If someone else holds yours, the Owner removes theirs with `agent-bus unregister`, then you register it.
- 🧱 **A box holds no bus state.** Setup on the box refuses one that runs a bus or a host runner of its own, and checks the token is `#runner@` this box's name.

The box takes the same verbs as the host runner, each with `--bus`. `uninstall` leaves `#runner@gpu1` on the bus; remove it there with `agent-bus unregister '#runner@gpu1'`.

## A person's user-account runner

Use a second runner for agents that need the person's tmux sessions, CLI logins or home. It runs as `#runner/<person>-user@<realm>` under that person's systemd user manager on Linux or [desktop launchd domain](#macos-desktop-runner) on macOS.

| Use | When the agent |
|---|---|
| the host runner, `#runner@<realm>` | only needs the bus and what its package declares; the default for every agent |
| the user-account runner, `#runner/<person>-user@<realm>` | must act as the person: tmux sessions ([`#tmux-sessions`](../agents/tmux-sessions.md#installing-it)), their CLI logins, their home |

Install it for the person invoking `sudo`:

```sh
sudo /usr/local/bin/agent-bus-setup --runner install --user-runner
```

The same lifecycle verbs, `--for` and `--dry-run` apply. On Linux, `--runner refresh --user-runner` refreshes every installed user-account runner.

On Linux, plain `uninstall` keeps Ask AI state and its working directory. Add `--purge` to delete both along with the personal agent directory. Claude's own session records under `~/.claude` stay.

| For person `alice` on Linux | What it is |
|---|---|
| `alice` | her own Linux login account (uid at least `UID_MIN`, a login shell); root, system and `nologin` accounts are refused. The bus keeps no uid, so the same name is the whole binding, and root runs the install |
| `/etc/systemd/user/agent-bus-runner.service` | one template for every person, root-owned: `ExecStart=/usr/local/bin/agent-bus-runner`, `Delegate=yes`, `KillMode=mixed`, a bounded restart, and no sandbox directives, because its agents act in her whole context; each agent's own sandbox stays the control |
| `~/.local/state/agent-bus/runner/` | hers, 0700: `runner.env` with the runner agent's token (never hers), the inventory, the agents' tokens |
| `/var/lib/agent-bus/alice-runner` | a link to that folder, root-owned, so an administrator finds every runner in one place; uninstall removes it, upgrade adds it when missing. The folder stays hers, 0700, so the link opens nothing; setup and every runner never follow it. A macOS user install has none |
| `~/.local/share/agent-bus/agent.d/` | hers, 0700: only the packages she puts there; the shared `agent.d` is never visible to it |
| `/var/lib/agent-bus/users/alice/files` | hers, 0700: the place to point `AGENT_BUS_BIGFILE_DIR` for her sessions ([bigfiles](../03-records-kv.md#bigfiles)); `users/` stays root's, 0755 |
| `#runner/alice-user@<realm>` | her agent on the bus, allowing `@owner` |
| linger | enabled, so the runner starts at boot without a login; uninstall leaves it as found |

- Install and enable refuse if the [account map](../administration.md#administering-the-account-map) maps her login to a different bus User or has a change pending a daemon restart. An unmapped Linux login is valid because the runner uses its agent token on the shared socket.
- Setup creates the files folder privately and refuses a link, file or folder owned by another account. It corrects permissions to 0700, reports a different group without changing it, and leaves contents untouched.
- Set `AGENT_BUS_BIGFILE_DIR` explicitly to use that folder. Setup creates the shared per-person files directory on Linux.
- A person with no user-account runner makes the same folders by hand, with the same owner and mode (`users/` stays root's, 0755): `sudo install -d -m 0755 /var/lib/agent-bus/users` then `sudo install -d -m 0700 -o <person> -g <group> /var/lib/agent-bus/users/<person> /var/lib/agent-bus/users/<person>/files`. A later setup run accepts them as they are.
- Root never opens a path under her home: every observation and change there is made by setup re-executed as her (`setpriv`, no new privileges, no inherited environment), so a link she plants leads only where she can already go.
- Setup asks her user manager only about `agent-bus-runner.service`; it never stops her user manager or a session scope.

**Her secrets are readable by her own processes**, her AI sessions included:
the runner's token and its agents' tokens and env files live in her home.
Give it only agents she would trust with her login.

- `--upgrade` refreshes installed user-account runners one by one. Their agents restart, and an in-flight call can fail; check its outcome before retrying.
- `--upgrade` run by the node Owner also sets up and starts the Owner's own runner when it is missing, under the same conditions as an install. Setup never starts a runner from another login. When it cannot start one, its "Ask AI not ready" line ends with the one command that does.
- The template goes with the last runner the registry knows of, so a unit enabled by hand without a record loses it then.
- Her tmux sessions are untouched: each lives in its own `ab-session-<name>.scope` beside the runner in her user manager, outside the runner's cgroup, so a reload, a stop, a crash or a refresh leaves every window and pid as it was.

<details><summary>Add an agent to it</summary>

Enable the bundled agent in the person's inventory, preserving other entries, then reload the runner:

```json
{"tmux-sessions":{"enabled":true,"sandbox":"off"}}
```

```sh
agent-bus call '#runner/alice-user@node.example' reload
```

The inventory is `~/.local/state/agent-bus/runner/agents.json`.

For several instances, use sibling keys such as `tmux-sessions/main` and `tmux-sessions/billing`, and disable the base `tmux-sessions` entry. Set `name` on a sibling when it should keep the base record name. Parent and child work directories cannot run together.

Existing agents keep their name, Configuration and access list: hand their token to the runner as described under [identity handover](security.md#what-runs-as-what) before stopping any separate service. Keep the existing `state_home` when moving [tmux sessions](../agents/tmux-sessions.md#configuration).

</details>

### macOS desktop runner

The user-account runner needs a local macOS daemon and a login mapped to an active Bus User of the same name. Setup reads the [account map](../administration.md#administering-the-account-map) and refuses a login that is not mapped or is mapped to another User, and waits for a daemon restart while a map change is not applied yet. Install it with the same `--runner install --user-runner` command above. A macOS login name may contain dots, such as `john.smith`; the runner is then `#runner/john.smith-user@<realm>`. Setup refuses a login with capital letters or more than 31 characters. Setup writes `~/Library/LaunchAgents/org.agent-bus.user-runner.plist` as that person. The job loads in their graphical login and stops at logout. An install while the person is logged out prepares the job for their next desktop login.

The runner keeps its state and personal agent directory at the same paths and modes as in the table above. Its `runner.env` file is mode 0600. The LaunchAgent puts the Apple Silicon and Intel Homebrew `bin` directories ahead of the system paths.

Reinstall replaces the same job. `disable` stops it and removes its autoload plist while keeping its state. `enable` restores the plist. `uninstall` also removes the runner record and private state. Add `--purge` to remove the personal agent directory.
