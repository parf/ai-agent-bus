# Use AgentBus on macOS

📌 **TL;DR:** Use the client to reach an existing bus. To run your own bus and Web Face on a Mac, unpack the full Darwin archive and run setup with `--user-install` from your login. For a bus shared by several logins, use the [system-wide install](#the-daemon). AgentBus runs on [Apple silicon Macs](#which-macs).

## Which Macs

AgentBus runs on Macs with Apple silicon (M1 and later). Intel Macs are not supported. The last version for them is 1.1.22 from the release archives and 1.1.15 from npm.

**On an Intel Mac, do not update an npm install.** A plain `npm update -g` updates AgentBus too, so name the other packages instead: `npm update -g <the other packages>`. If an update has happened, bring npm's 1.1.15 back:

```sh
npm install -g ai-agent-bus-client@1.1.15   # the client
npm install -g ai-agent-bus@1.1.15          # the full package
```

| On an Intel Mac | What happens |
|---|---|
| The client install script, `sh install.sh --client` ([`install.sh`](../../install.sh)); on macOS it installs only the client | stops before it downloads anything and says that AgentBus for macOS is now made for Apple silicon only. An installed version stays as it is |
| A Darwin archive and its setup | its programs do not start: macOS refuses them with `Bad CPU type in executable` |
| A version installed from an archive or with `install.sh` | keeps working; no newer version comes for it |
| A new npm install, or an update | npm reports nothing and replaces any installed version. From then on every AgentBus command, also through `npx -p`, stops with an error that names the command above |

- The Mac release archives are built for Apple silicon only, named `darwin-aarch64`, such as `agent-bus-<version>-darwin-aarch64.tar.gz`.

## Install for your login

Use a user install for a private bus on your Mac, including on a standard account. Setup needs no `sudo` and keeps the installation in your home folder.

Follow the [user install steps](../../src/INSTALL-macos-user.md#install): download and verify the full Darwin archive, then run `./agent-bus-setup --user-install` from your login. The same page covers signing in to the Web Face and [starting over SSH](../../src/INSTALL-macos-user.md#start-over-ssh).

### Upgrade, recover and uninstall

To upgrade, verify and unpack the new full archive. Run its setup while your user daemon is serving.

```sh
./agent-bus-setup --user-install --upgrade
```

Setup saves a state snapshot before switching releases. If the new daemon fails verification, setup rolls back to the previous release and its saved state. Once it passes, setup keeps only the new release. An older archive is a [downgrade](../07-setup.md#downgrade).

After an interrupted upgrade, run recovery from the same login before retrying. If the release had already switched, recovery restores the previous release and its snapshot. Writes accepted after that snapshot can be lost.

```sh
"$HOME/.local/bin/agent-bus-setup" --user-install --recover
```

Uninstall stops the jobs and removes their service files, the installed releases, the command links that still point to the installation, and setup's own PATH block in `~/.zshenv`; it never removes a PATH line you wrote. Data and upgrade backups are kept by default.

```sh
"$HOME/.local/bin/agent-bus-setup" --user-install uninstall
```

To delete the data, upgrade backups and Ask AI state and working directory, use `--user-install --purge uninstall`. Put the flags before the `uninstall` verb. Claude's own session records under `~/.claude` stay.

### User install paths and limits

| What | Where |
|---|---|
| Installed releases | `~/.local/lib/agent-bus/releases/`, with the selected release at `~/.local/lib/agent-bus/current` |
| Command links | `~/.local/bin/`, on `PATH` for every zsh through setup's marked block in `~/.zshenv` |
| Data and logs | `~/Library/Application Support/agent-bus/` |
| Local sockets | `~/.local/state/agent-bus/`, with `bus.sock` and `user-<login>.sock`. Setup limits each full socket path to 103 bytes |
| LaunchAgents | `~/Library/LaunchAgents/` contains `org.agent-bus.daemon.plist`, `org.agent-bus.self-runner.plist` and `org.agent-bus.self-web.plist` |

- **Ports.** The daemon defaults to `127.0.0.1:6768`. If that port is taken, choose another loopback port above 1024 with `--addr 127.0.0.1:<port>` at setup. The Web Face needs port 6781. Both listeners use plain HTTP on loopback.
- **Login lifetime.** The LaunchAgents run in your graphical login session and stop at logout. The explicit [start over SSH](../../src/INSTALL-macos-user.md#start-over-ssh) is for the daemon alone.
- **Isolation.** The daemon, runner, Web Face and agents share your login's permissions. User installation uses neither the system-wide install's separate service accounts nor its root-owned path checks.
- **tmux.** Setup uses your runnable tmux on `PATH` or links the archive's bundled tmux through `current` into `~/.local/bin`. A conflicting, unusable tmux path is named so you can repair it.
- **Kitty.** Setup uses an existing kitty when available. Otherwise it downloads a pinned DMG, verifies its checksum and app signature, and installs `kitty.app` in `~/Applications`. If this fails, setup warns and continues.

## macOS

### Client and runner

Install the client with `npm install -g ai-agent-bus-client` on an [Apple silicon Mac](#which-macs). Launchers require macOS 12.3 or newer for `readlink -f`.

The runner starts agents as its own account, without a sandbox or cgroup limits: macOS has no sandbox setting, and an inventory entry with a `sandbox` key is refused by name. A user-install upgrade removes the key from that runner's `agents.json` and names the entries it changed. Use a dedicated unprivileged account; agents hold that account's rights.

The CLI and runner discover local sockets automatically. For a runner, supply its own agent credential. Set `AGENT_BUS_ADDR` to connect to a different daemon.

Downloaded binaries are unsigned and not notarized, so Gatekeeper may warn.

#### The daemon

Use the full Darwin archive to install the daemon with `agent-bus-setup`. It runs under launchd as its own account. The macOS npm package supplies the client.

Follow the [system-wide install steps](../../src/INSTALL-macos.md#install), including Homebrew and the tools setup adds with it.

| Part | macOS |
|---|---|
| Account | `_agentbusd`, a hidden role account: an id from 200 free as both user and group, no login shell, no password |
| Storage | `/usr/local/var/agent-bus/daemon`, 0700, the database and `logs/` |
| Sockets | `/usr/local/var/run/agent-bus`, mode 0711. The shared `bus.sock` takes a token. Mapped logins use `user-<account>.sock` without a token |
| Job | `/Library/LaunchDaemons/agent-busd.plist`: `agent-busd` as `_agentbusd`, umask 077, kept alive; setup reloads it with `launchctl` |
| TLS | as on Linux ([TLS](../administration.md#tls)) |
| Faces | `/Library/LaunchDaemons/agent-bus-web.plist` and `agent-bus-admin-mcp.plist`: the release's `agent-bus-ts web` and `agent-bus-ts admin-mcp` as `_agentbusweb`, a second hidden role account, on `127.0.0.1:6780` and `127.0.0.1:6782` over plain HTTP, through the shared `bus.sock`. Their home and logs are `/usr/local/var/agent-bus/web`, 0700. They come only from the installed release; a daemon installed with `--exec` gets none. A face whose port another process holds, or that does not start or answer, is named, and the daemon keeps running |
| First user | Fresh setup maps the installer's login to the daemon Owner. If an SSH key is available, setup also registers it through `agent-bus-admin` |
| Desktop runner | Setup also sets up the [desktop runner](../runner/setup.md#macos-desktop-runner) of the login that ran it through `sudo`, when sudo names that login by name and id and it is mapped to a bus User of the same name. Otherwise it names why and sets up none; another login adds its own with `--runner install --user-runner --for <login>` |

Setup reuses an existing role user only with its matching group. A missing or mismatched group, or a failed lookup, refuses setup without changing the account.

- The [desktop runner](../runner/setup.md#macos-desktop-runner) runs under the person's own graphical login.
- Setup refuses per-role accounts, cgroup limits, logrotate and the separate-account runner on macOS.
- Run `agent-bus status` as the mapped login. The daemon owns the account socket at mode 0600 and gives that login a `read,write` ACL. For an existing install, use the [account map](../administration.md#administering-the-account-map) to add a login. The daemon creates its socket at the next start.
- A hand-started daemon puts `bus.sock` and its login's socket in a private mode-0700 `agent-bus` directory under `getconf DARWIN_USER_TEMP_DIR`. The path is the same from a login shell or SSH, even with `TMPDIR` absent. Discovery skips the temp candidate when the native directory cannot be determined.
- If the native temp path starts with `/var`, the daemon and discovery use `/private/var` after verifying that `/var` is a root-owned symlink to that exact directory. Discovery checks every component of the resulting path. A refusal for a directory owned by another user names the directory and its owner.
- Outside Linux the bus child stops itself when its supervisor is gone, where Linux has the kernel's death signal ([how a child is started](../08-processes.md#how-a-child-is-started)).

### Upgrading a Mac node

Unpack the new full archive and run `sudo ./agent-bus-setup --upgrade` from it. Upgrade needs a running, archive-installed daemon and refuses an older bundle. A daemon started from a checkout with `--exec` needs an archive install first. Supply no other options with `--upgrade` or `--recover`.

Setup stops the installed Web Face and admin MCP, the loaded desktop runners, and the daemon. It snapshots the daemon's state on the same volume, saves the installed launchd plists, and switches `current` in one rename. It refreshes those plists from the new release and keeps the daemon's bind address, Owner, login mappings and TLS settings. Setup starts and verifies the daemon, then reloads the installed faces and the runners that were loaded. The user-install upgrade likewise refreshes its daemon, runner and Web Face plists and reloads its installed jobs in the login's launchd domain. Over SSH without a graphical login, the user daemon runs detached and the companions start at the next graphical login.

Setup refreshes an installed desktop runner's plist even while the user is logged out. The runner starts at their next graphical login. If they log in before rollback or recovery, setup stops and restarts the loaded runner with the restored plist. Only `agent-busd` may run as the daemon account. Upgrade and recovery rely on it being the sole writer to the database, WAL and daemon home.

A reboot after selecting the new release and before verifying it, or during rollback while the new release is still selected, can leave the daemon unable to start. After an interruption, run `sudo agent-bus-setup --recover` for a system install or `agent-bus-setup --user-install --recover` for a user install. If the selection moved, recovery returns to the previous release and its snapshot, and restores the original plists before starting the jobs. Writes accepted by the new daemon after an interruption are lost when that snapshot is restored. Recovery refuses if a managed plist was edited outside the upgrade after it began.

### Protected setup paths

Setup and upgrade require root-owned directories without group or other write access along the managed installation paths. A directory that Homebrew owns, or that has mode 0775, such as `/usr/local/bin`, `/usr/local/lib` or `/usr/local/var`, is refused. Setup names the offending directory, its owner and its mode. Ask the Mac administrator to provide a root-owned, protected layout for the managed installation before continuing.

### Homebrew executable paths

For Ask AI's tmux and Claude, and for backup and restore's age, `/opt/homebrew`, `/usr/local` and their subdirectories may be writable by the `admin` group (GID 80) if the directory has the same owner as that prefix's verified `bin` directory. This trusts every administrator of the Mac with those programs. The directory must have no other-write permission. The executable itself must have no group or other write permission.

### Ask AI

`agent-bus cli` opens the Ask AI session in Terminal. A [user install](#install-for-your-login) also provides Ask AI in its local Web Face, using the same login's runner and account socket.

- **Runner:** the session belongs to your [desktop runner](../runner/setup.md#macos-desktop-runner), so run the command at the Mac while you are logged in.
- **Launcher:** the runner starts the bundled launcher with your own Claude Code, as you ([how a session is started](../user/ask-ai.md#how-a-session-is-started)).
- **tmux:** Ask AI runs the tmux its release carries, `tools/tmux` beside the installed programs, never one from `PATH`. A release without it is refused by name. The executable must belong to root or to you.
- **Claude Code:** install it as yourself. A copy owned by another login, such as an administrator's Homebrew copy, is refused.
- **Admin MCP on a system-wide install:** the session uses the admin MCP face ([Faces](#client-and-runner)) when a request with no token to `127.0.0.1:6782` gets 401 with a Bearer challenge. The probe only finds it: Ask AI trusts the loopback admin MCP and checks no listener owner on a Mac. Anything else leaves the session on `agent-bus` ([what it can do](../user/ask-ai.md#what-it-can-do-and-what-that-means)).
- **Sign-in:** run `agent-bus cli` in Terminal on the Mac and sign in to Claude there; the Keychain is locked over SSH.
