# Use AgentBus on macOS

📌 **TL;DR:** Use the client to reach an existing bus. To run your own bus and Web Face on a Mac, unpack the full Darwin archive and run setup with `--user-install` from your login. For a bus shared by several logins, use the [system-wide install](#the-daemon).

## Install for your login

Use a user install for a private bus on your Mac, including on a standard account. Setup needs no `sudo` and keeps the installation in your home folder.

1. Download the full Darwin archive for your Mac and its checksum from the same release. Use `curl` for the download. Verify the SHA-256 before unpacking.
2. If Gatekeeper blocks setup after a browser download, clear the quarantine attribute. Run this from inside the verified, unpacked release directory.

   ```sh
   xattr -dr com.apple.quarantine .
   ```

3. Run setup as your ordinary login from the unpacked release.

   ```sh
   ./agent-bus-setup --user-install
   ```

Open the Web Face at <http://127.0.0.1:6781/> while logged in at the desktop. Use your own bus token to sign in. Get it from your account socket so the CLI selects your installation even when the Mac also has a system-wide bus.

```sh
"$HOME/.local/bin/agent-bus" --addr "$HOME/.local/state/agent-bus/user-$(id -un).sock" token
```

### Start over SSH

When setup runs without a desktop login, it writes the service files for the next login. To bring the bus up immediately over SSH, run the installed setup from the same account.

```sh
"$HOME/.local/bin/agent-bus-setup" --user-install start
```

Without a desktop session, this starts a detached daemon that can outlive the SSH connection. The runner and Web Face wait for a graphical login. After logging in at the desktop, run the same command to hand the daemon back to launchd.

### Upgrade, recover and uninstall

To upgrade, verify and unpack the new full archive. Run its setup while your user daemon is serving.

```sh
./agent-bus-setup --user-install --upgrade
```

Setup saves a state snapshot before switching releases. If the new daemon fails verification, setup rolls back to the previous release and its saved state. Older archives are refused.

After an interrupted upgrade, run recovery from the same login before retrying. If the release had already switched, recovery restores the previous release and its snapshot. Writes accepted after that snapshot can be lost.

```sh
"$HOME/.local/bin/agent-bus-setup" --user-install --recover
```

Uninstall stops the jobs and removes their service files, the installed releases, and the command links that still point to the installation. Data and upgrade backups are kept by default.

```sh
"$HOME/.local/bin/agent-bus-setup" --user-install uninstall
```

To delete the data and upgrade backups too, use `--user-install --purge uninstall`. Put the flags before the `uninstall` verb.

### User install paths and limits

| What | Where |
|---|---|
| Installed releases | `~/.local/lib/agent-bus/releases/`, with the selected release at `~/.local/lib/agent-bus/current` |
| Command links | `~/.local/bin/`. Add it to your `PATH` to run commands by name |
| Data and logs | `~/Library/Application Support/agent-bus/` |
| Local sockets | `~/.local/state/agent-bus/`, with `bus.sock` and `user-<login>.sock`. Setup limits each full socket path to 103 bytes |
| LaunchAgents | `~/Library/LaunchAgents/` contains `org.agent-bus.daemon.plist`, `org.agent-bus.self-runner.plist` and `org.agent-bus.self-web.plist` |

- **Ports.** The daemon defaults to `127.0.0.1:6768`. If that port is taken, choose another loopback port above 1024 with `--addr 127.0.0.1:<port>` at setup. The Web Face needs port 6781. Both listeners use plain HTTP on loopback.
- **Login lifetime.** The LaunchAgents run in your graphical login session and stop at logout. The explicit SSH start above is for the daemon alone.
- **Isolation.** The daemon, runner, Web Face and agents share your login's permissions. User installation uses neither the system-wide install's separate service accounts nor its root-owned path checks.
- **tmux.** Setup uses your runnable tmux on `PATH` or links the archive's bundled tmux through `current` into `~/.local/bin`. A conflicting, unusable tmux path is named so you can repair it.
- **Kitty.** Setup uses an existing kitty when available. Otherwise it downloads a pinned DMG, verifies its checksum and app signature, and installs `kitty.app` in `~/Applications`. If this fails, setup warns and continues.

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

Setup stops the loaded desktop runners, then the daemon. It snapshots the daemon's state in a private directory on the same volume and switches `current` in one rename. The daemon keeps its launchd job and TLS configuration. Setup verifies the new build before restarting those runners. A user with no login session has no runner loaded: setup neither stops nor starts it, and rollback and recovery do not start it. That user gets the new runner at their next graphical login. If they log in before a rollback or recovery, launchd loads their runner, and setup stops and restarts it like any loaded runner. Only `agent-busd` may run as the daemon account. Upgrade and recovery stop its launchd job and rely on it being the sole writer to the database, WAL and daemon home.

A reboot after selecting the new release and before verifying it, or during rollback while the new release is still selected, can leave the daemon unable to start. After an interruption, run `sudo agent-bus-setup --recover`. If the selection moved, recovery returns to the previous release and its snapshot. Writes accepted by the new daemon after an interruption are lost when that snapshot is restored. Recovery refuses if the installed daemon job changed after the upgrade began.

### Protected setup paths

Setup and upgrade require root-owned directories without group or other write access along the managed installation paths. On Intel Macs, Homebrew may own `/usr/local/bin`, `/usr/local/lib` or `/usr/local/var` and give them mode 0775. Setup names the offending directory, its owner and its mode. Ask the Mac administrator to provide a root-owned, protected layout for the managed installation before continuing.

### Homebrew executable paths

For Ask AI's tmux and Claude, and for backup and restore's age, `/opt/homebrew`, `/usr/local` and their subdirectories may be writable by the `admin` group (GID 80) if the directory has the same owner as that prefix's verified `bin` directory. This trusts every administrator of the Mac with those programs. The directory must have no other-write permission. The executable itself must have no group or other write permission.

### Ask AI

`agent-bus cli` opens the Ask AI session in Terminal. A [user install](#install-for-your-login) also provides Ask AI in its local Web Face, using the same login's runner and account socket.

- **Runner:** the session belongs to your [desktop runner](../runner/setup.md#macos-desktop-runner), so run the command at the Mac while you are logged in.
- **Launcher:** the runner starts the bundled launcher with your own Claude Code, as you ([how a session is started](../user/ask-ai.md#how-a-session-is-started)).
- **tmux:** a user install can use its bundled tmux. For a system-wide install, install tmux with Homebrew (`brew install tmux`). The executable must belong to root, to you or to the owner of the Homebrew directory.
- **Claude Code:** install it as yourself. A copy owned by another login, such as an administrator's Homebrew copy, is refused.
- **Admin MCP on a system-wide install:** the session uses the admin MCP face ([Faces](#client-and-runner)) when a request with no token to `127.0.0.1:6782` gets 401 with a Bearer challenge. The probe only finds it: Ask AI trusts the loopback admin MCP and checks no listener owner on a Mac. Anything else leaves the session on `agent-bus` ([what it can do](../user/ask-ai.md#what-it-can-do-and-what-that-means)).
- **Sign-in:** run `ab-claude` once in Terminal on the Mac; the Keychain is locked over SSH.
