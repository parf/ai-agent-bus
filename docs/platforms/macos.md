# Use AgentBus on macOS

📌 **TL;DR:** Install a private bus in your macOS login account without administrator access, or use the client to reach an existing bus. For a private bus, start with the full Darwin archive.

## macOS

### Client and runner

Install the client with `npm install -g ai-agent-bus-client`. Launchers require macOS 12.3 or newer for `readlink -f`.

The runner starts agents as its own account, without a sandbox or cgroup limits. A sandbox request is refused. Use a dedicated unprivileged account; agents hold that account's rights.

Downloaded binaries are unsigned and not notarized, so Gatekeeper may warn.

### Install a user-local node

Download the full Darwin archive and `SHA256SUMS` for the same release from the [release page](https://github.com/parf/ai-agent-bus/releases). Match the archive to your Mac's CPU. Check the archive against its entry in `SHA256SUMS` with `shasum -a 256 -c`, then unpack it. From the unpacked directory, run setup as the logged-in user:

```sh
./agent-bus-setup --user-local --owner "$USER"
```

Setup checks the package manifest and installs the release, command links, database, logs and sockets under `~/.agent-bus`. The job lives in `~/Library/LaunchAgents/agent-busd.user.plist` and runs in your login session. It serves Unix sockets only. The owner socket in `~/.agent-bus/run` authenticates your login account, so the CLI needs no token.

#### Check a user-local node

```sh
"$HOME/.agent-bus/bin/agent-bus" --version
launchctl print "gui/$(id -u)/agent-busd.user"
"$HOME/.agent-bus/bin/agent-bus" status
```

The job should report `state = running` and status should show the bus owner. To use the short command in Terminal, prepend `$HOME/.agent-bus/bin` to `PATH`.

### The daemon

For a system-wide installation, run `sudo ./agent-bus-setup --owner "$USER"` from the verified full archive. The daemon runs under launchd as its own account.

| Part | macOS |
|---|---|
| Account | `_agentbusd`, a hidden role account: an id from 200 free as both user and group, no login shell, no password |
| Storage | `/usr/local/var/agent-bus/daemon`, 0700, the database and `logs/` |
| Sockets | `/usr/local/var/run/agent-bus`, 0711; the shared `bus.sock` and the account's own socket only |
| Job | `/Library/LaunchDaemons/agent-busd.plist`: `agent-busd` as `_agentbusd`, umask 077, kept alive; setup reloads it with `launchctl` |
| TLS | as on Linux ([TLS](../administration.md#tls)) |
| First user | the installer, from their key, through `agent-bus-admin` on the account's socket |

Setup reuses an existing role user only with its matching group. A missing or mismatched group, or a failed lookup, refuses setup without changing the account.

- macOS setup does not offer per-role accounts, cgroup limits, the web job, logrotate, a person's runner or `--upgrade`.
- For a system-wide node, the shared socket requires a token. Get it as the service account with `sudo -u _agentbusd agent-bus token <name>`.
- Outside Linux the bus child stops itself when its supervisor is gone, where Linux has the kernel's death signal ([how a child is started](../08-processes.md#how-a-child-is-started)).
