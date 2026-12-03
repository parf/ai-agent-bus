# Use AgentBus on macOS

📌 **TL;DR:** Use the client to reach a bus, or install a local daemon from the full archive. macOS has different service and isolation limits from Linux.

## macOS

### Client and runner

Install the client with `npm install -g ai-agent-bus-client`. Launchers require macOS 12.3 or newer for `readlink -f`.

The runner starts agents as its own account, without a sandbox or cgroup limits. A sandbox request is refused. Use a dedicated unprivileged account; agents hold that account's rights.

The CLI and runner discover local sockets automatically. For a runner, supply its own agent credential. Set `AGENT_BUS_ADDR` to connect to a different daemon.

Downloaded binaries are unsigned and not notarized, so Gatekeeper may warn.

#### The daemon

Use the full Darwin archive to install the daemon with `agent-bus-setup`. It runs under launchd as its own account. The macOS npm package supplies the client.

Install Homebrew first. The desktop layout also needs tmux, age and kitty. Setup uses Homebrew as the installing login to add missing tools. Follow the [archive installation prerequisites](../../src/INSTALL.md#from-a-release-archive) for mdhouse and its runtimes.

| Part | macOS |
|---|---|
| Account | `_agentbusd`, a hidden role account: an id from 200 free as both user and group, no login shell, no password |
| Storage | `/usr/local/var/agent-bus/daemon`, 0700, the database and `logs/` |
| Sockets | `/usr/local/var/run/agent-bus`, mode 0711. The shared `bus.sock` takes a token. Mapped logins use `user-<account>.sock` without a token |
| Job | `/Library/LaunchDaemons/agent-busd.plist`: `agent-busd` as `_agentbusd`, umask 077, kept alive; setup reloads it with `launchctl` |
| TLS | as on Linux ([TLS](../administration.md#tls)) |
| First user | Fresh setup maps the installer's login to the daemon Owner. If an SSH key is available, setup also registers it through `agent-bus-admin` |

Setup reuses an existing role user only with its matching group. A missing or mismatched group, or a failed lookup, refuses setup without changing the account.

- The [desktop runner](../runner/setup.md#macos-desktop-runner) runs under the person's own graphical login.
- Setup refuses per-role accounts, cgroup limits, the web job, logrotate, the separate-account runner and `--upgrade` on macOS.
- Run `agent-bus status` as the mapped login. The daemon owns the account socket at mode 0600 and gives that login a `read,write` ACL. For an existing install, use the [account map](../administration.md#administering-the-account-map) to add a login. The daemon creates its socket at the next start.
- A hand-started daemon puts `bus.sock` and its login's socket in a private mode-0700 `agent-bus` directory under `getconf DARWIN_USER_TEMP_DIR`. The path is the same from a login shell or SSH, even with `TMPDIR` absent. Discovery skips the temp candidate when the native directory cannot be determined.
- If the native temp path starts with `/var`, the daemon and discovery use `/private/var` after verifying that `/var` is a root-owned symlink to that exact directory. Discovery checks every component of the resulting path. A refusal for a directory owned by another user names the directory and its owner.
- Outside Linux the bus child stops itself when its supervisor is gone, where Linux has the kernel's death signal ([how a child is started](../08-processes.md#how-a-child-is-started)).

### Ask AI

`agent-bus cli` opens the Ask AI session in Terminal. The Web Face panel is not available on macOS.

- **Runner:** the session belongs to your [desktop runner](../runner/setup.md#macos-desktop-runner), so run the command at the Mac while you are logged in.
- **No sandbox:** Claude Code runs as you, in a dedicated profile and an empty working directory of its own. Codex and OpenCode are not offered.
- **tmux:** install it with Homebrew (`brew install tmux`). It must belong to root, to you or to the owner of the Homebrew directory.
- **Claude Code:** install it as yourself. A copy owned by another login, such as an administrator's Homebrew copy, is refused.
- **Sign-in:** once, from Terminal on the Mac, with the Claude command under [Ask AI session](../user/cli.md#ask-ai-session).
- **Channel policy:** an administrator allows the Ask AI [channel](../06-launchers.md#claude-channel-plugin) in `/Library/Application Support/ClaudeCode/managed-settings.json`.
- **Settings:** the runner restores the profile's settings, hooks and plugins at each start. A change the session makes to them lasts until then.
