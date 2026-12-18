# Tmux sessions: keep your terminal programs running

📌 **TL;DR:**
- **Problem:** after a reboot or a crash, someone has to log in and restart each AI session and monitor by hand, in the right folder with the right options.
- **Outcome:** you write the list once (window name, folder, command); the windows you mark `autostart` come back when the runner starts, and one call brings back whatever else is missing, from anywhere on the bus.
- **Start:** ask what the helper can do: `agent-bus help '#tmux-sessions@node.example'` ([Try this first](#try-this-first)).

## What it does

- ✅ **Back after a reboot:** windows marked `"autostart": true` start, if missing, when the runner starts this agent ([autostart](#autostart)).
- ✅ **Bring windows back:** start what is missing; running ones answer `already running` (`start [<name>...]`, no names means all).
- ✅ **Stop a window:** it gets ten seconds to save, then closes; missing ones answer `already stopped` (`stop [<name>...]`).
- ✅ **Restart a stuck session:** a fresh one, the others untouched (`restart [<name>...]`).
- ✅ **See what runs:** each configured window up or not, its PID, uptime and folder; extra windows are marked `unmanaged` (`list`).
- ✅ **Morning health check:** the status ask answers `ok: N/N windows up`, `degraded` when some are up, `failed` when none are or the session is absent.
- ✅ **A strict reviewer always ready:** add a [reviewer window](#reviewer-window) to the list.
- 🔒 **Only configured windows are ever stopped;** other windows and sessions are untouched.
- 🚫 **Not for:** system services (use [systemd](systemd.md#what-it-does)), or programs that should restart by themselves when they crash (it has no watchdog: a later failure shows in `list`, status or tmux).

## You'll need

- Linux, Python 3 with pidfd support, tmux and the person's systemd user manager (lingering enabled).
- Each command's own programs and logins must already work.

## Try this first

Use the complete name of your [enabled instance](#installing-it) in the commands below.

- Ask the helper what it can do, then list its windows:

```sh
agent-bus help '#tmux-sessions@node.example'
agent-bus call '#tmux-sessions@node.example' list
```

## Use examples

- **Bring everything back after a reboot:** ask for `start`, with a two-minute wait.
- **Start just two windows:** ask for `start` and their names.
- **Restart a stuck session:** ask for `restart` and its name, with a two-minute wait.
- **Stop a monitor:** ask for `stop` and its name.
- **Bring a window back after a reboot:** set `"autostart": true` on it, then reload the runner ([autostart](#autostart)). A [read-only offline session](../user/ai-cli.md#read-only-offline-session) uses this.
- **Look at the windows yourself:** `tmux attach -t <session>` (the configured `session`, default `tmux-sessions`).

## Installing it

- It belongs in the person's [user-account runner](../runner/setup.md#a-persons-user-account-runner), which runs as them.
- An administrator installs that runner once (`sudo /usr/local/bin/agent-bus-setup --runner install --user-runner --for <person>`) and the person adds this package to it.
- Running the main record and an instance in one runner takes sibling inventory keys, with the base key disabled ([how](../runner/setup.md#a-persons-user-account-runner)).
- In a runner it is one kept process: it reads Configuration when the runner starts it. **After changing Configuration, reload the runner** (`agent-bus call '#runner/<person>-user@node.example' reload`); until then calls use the old list.
- Alternatively, install it as a separate Linux service for that person:

<details>
<summary>Step by step</summary>

```sh
sudo --preserve-env=AGENT_BUS_ADDR,AGENT_BUS_TOKEN,AGENT_BUS_TLS_FINGERPRINT \
  /usr/local/lib/agent-bus/current/agents/standalone/tmux-sessions/install.py install \
  --name '#tmux-sessions@node.example' --user ann --allow '@owner'
```

- Connection settings follow the [standalone interface](../../src/agents/standalone/starter.md#interface).
- The service is `agent-bus-tmux-sessions.service`; it can stay unconfigured.
- It runs once per call and reads Configuration each time, so it has **no autostart**: `autostart` is accepted and ignored. Use the runner for autostart.
- A second instance, such as `#tmux-sessions/billing@node.example`, installs the same way with its own record, service (`agent-bus-tmux-sessions-billing.service`), Configuration and default session `billing`.
- Writing Configuration never starts a window; call `start` afterwards.

</details>

### Autostart

- **What:** when the runner starts this agent, it starts each window marked `"autostart": true` that is missing, once, before it answers any call; the same start as `start <name>...`.
- **When:** the runner's start (a reboot), a `reload` after a Configuration change, the runner control `restart <inventory key>` (such as `restart tmux-sessions/main`), and a restart after the agent's process exited. A `reload` with nothing changed starts nothing.
- **Untouched:** running windows (no duplicates), windows without `autostart`, and windows the list does not name. With no window marked, nothing is started.
- **A failure** leaves the agent serving: `list` shows `autostart failed: <reason>` on that window and status ends with `autostart failed <names>`, while the window is down. After fixing the cause, `start <window>` retries and clears it. The agent's log gets only the window name, never its output.
- **Calls wait for it:** each new window takes about two seconds, so a call right after the start can take longer than the default 30 seconds; give it `--wait=2m`. A call whose wait ends mid-start restarts the agent, which runs autostart again.
- **No watchdog:** a window that stops later stays down until `start`, or until the runner starts the agent again.

### Reviewer window

- A window can launch a strict Claude reviewer with settings and a quoted deny list.
- Use the [read-only reviewer how-to](../user/ai-cli.md#read-only-reviewer-session).

## Configuration

- **What:** the list of windows, a name, a folder and a command for each.
- **Commands are trusted settings** written by the Owner or Maintainers; validation checks folders but never runs commands.

<details>
<summary>Example and keys</summary>

Start from the shipped [config.json.dist](../../src/agents/standalone/tmux-sessions/config.json.dist) (Claude, Codex, an env-file string and `htop`) and replace `/home/me/...`.

```json
{
  "session": "billing",
  "windows": [
    {"name":"monitor", "cwd":"/home/me/billing", "command":"htop"},
    {"name":"shell", "cwd":"/home/me/billing", "env":"A=1\nB=2", "command":"printf '%s %s\\n' \"$A\" \"$B\"; exec /bin/sh"},
    {"name":"claude", "cwd":"/home/me/billing", "env":{"AGENT_BUS_NAME":"#claude/billing"}, "command":"ab-claude --restart --tag billing"}
  ]
}
```

| Key | Meaning |
|---|---|
| `session` | tmux session name, 1–32 of `A-Za-z0-9-_`; default the instance part, or `tmux-sessions` |
| `state_home` | Existing absolute directory given to every window as `XDG_STATE_HOME`; omitted means inherit the runner environment |
| `windows` | Up to 32 entries; default empty |
| `windows[].name` | Required, unique; same rule as `session`; case kept |
| `windows[].cwd` | Required existing absolute directory; `$HOME` is not expanded |
| `windows[].command` | Required one-line shell string, run by `/bin/sh -c`; quoting, `$HOME` and operators work |
| `windows[].env` | Optional [env-file](../runner/configuration.md#environment-files) string or string object, applied last |
| `windows[].autostart` | Optional `true` or `false` (default); `true` starts the window, if missing, when the runner starts this agent ([autostart](#autostart)) |

- Unknown keys are refused; put launcher flags in `command` and a bus name, if wanted, in `AGENT_BUS_NAME`.
- In a runner, a change takes effect at the runner's next `reload`, which restarts this agent and runs [autostart](#autostart).

</details>

## Secret keys

- **None.**
- `AGENT_BUS_TOKEN` and `AB_ROLE_*` are refused in `env`: Configuration is not a Secret.
- Do not put credentials in commands or `env`.

## Who may use it

- **Only the owner at first** (`@owner`).
- **Whoever the access list admits may call every method,** including stop and restart; there are no extra tiers.

## Troubleshooting

| If you see | Do this |
|---|---|
| `failed` with an output tail after `start` | The command exited at once; its window was removed. Fix it and start again. |
| `degraded` or `failed` from the status ask | `list` names missing or dead windows; start them again. |
| `unknown window; valid windows: …` | Use a configured window name. After a Configuration change in a runner, reload the runner first. |
| `autostart failed <names>` in status | `list` shows the reason on each; fix the command or folder, then `start` it (after a Configuration fix, reload the runner). |
| A Configuration change has no effect | In a runner, `reload` it; the agent reads Configuration only when it starts. |
| A window is up but its program is not working | Up proves only that the program is alive, not signed in or ready; `tmux attach -t <session>` and look. |

## Warnings and alerts

When installed as a separate Linux service, `#tmux-sessions` reports these entries itself. When managed by a runner, the [runner entries](README.md#warnings-and-alerts) also apply.

| Level | When | What to do |
|---|---|---|
| alert | A window's command exited at start: `start` answers `failed` and removes the window | Fix its command or folder, then start it again |
| alert | Configuration is invalid (not JSON, unknown keys, a missing folder) | Fix the key the entry names |
| alert | `tmux` is missing, or the session cannot be created | Install tmux; check the person's user manager |
| warning | A window could not be stopped (`failed: could not stop window`) | Look with `tmux attach`; stop it by hand |
| warning | The status ask finds some windows down (`degraded`) | `list`, then `start` them |
| warning | An autostart window failed: the agent's log names it, `list` shows why | Fix it, then `start` it |

## Technical details

<details>
<summary>Start and stop</summary>

- JSON requests use `{"method":"start","windows":["monitor"]}`; omit `windows` for all.
- In a runner, the package is a kept `jsonl` process (`processes` 1, `in_flight` 1): one start, then one call at a time. The runner forwards the status ask as an empty body, so an empty body answers status. `SIGHUP` from a settings change is ignored.
- Unknown names fail before any action and list the valid ones.
- Stop sends SIGTERM to the window's process group.
- Start creates the session with its first missing window, then adds the rest, observing each pane for two seconds before reporting `started`; an earlier exit answers `failed` with the output tail and removes the window.
- Closing a session's last window ends that session.
- No bus identity or reader is inferred from a command.
- Start never makes a second tmux server beside a live one: when the default socket's file is gone but a server of this person still listens on it, start sends that server `SIGUSR1` to recreate the file, then starts as usual. With no such server, as after a reboot, start makes the server.
- One user-manager scope is used when creating the session; added windows use that tmux server; restarting the keeper does not stop its windows.

</details>

<details>
<summary>Environment and limits</summary>

- Commands start with a stripped environment: no starter credential, Configuration, address or delivered roles.
- Base: the person's home, shell, user-manager PATH, terminal and locale settings, `state_home`, then `env` (which may override PATH and `XDG_STATE_HOME`).
- An explicit `state_home` is checked when Configuration is read; a window gets only the path string; absent TERM is `xterm-256color`; umask `0022`.
- `command`: at most 4096 UTF-8 bytes, without NUL, CR or newline.
- `env`: names match `[A-Za-z_][A-Za-z0-9_]*`; at most 64 final keys and 4096 UTF-8 bytes per value; NUL refused.
- Env-file text is capped at 512 KiB and follows the shared parser: comments, quoting, reference refusal, line-numbered errors, later duplicates win; both forms share one validation.
- Refused old keys: `sessions`, `runtime`, `args`, `tags`, `tag`, `window` and bus-name fields; the agent neither interprets `AGENT_BUS_NAME` nor waits for its reader.

</details>
