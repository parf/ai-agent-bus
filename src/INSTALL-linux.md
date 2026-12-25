# Install agent-bus on Linux

📌 **TL;DR:**
- **Problem:** you want a working bus on a Linux host without building it or assembling accounts and services by hand.
- **Outcome:** the release archive installs the daemon, web panel and CLI; your ordinary login can use them immediately.
- **Start:** follow [From a release archive](#from-a-release-archive). On a Mac, [choose a Mac install](INSTALL.md#choose-your-install) instead.

Let your AI inspect an existing installation or guide a fresh one with [AI-SETUP.md](https://github.com/parf/ai-agent-bus/blob/main/AI-SETUP.md#how-to-start).

## Why you'd want it

- 🚀 **A node in minutes.** Setup creates the accounts, tree, services and web panel for you.
- 🔁 **Keep your data when updating.** Setup upgrades an installed release with a backup and rollback.
- 🧰 **Your first agent right away.** [Try it](#try-it) runs a two-line script as an agent.

## What you get

- ✅ **A running daemon and web panel** at <http://127.0.0.1:6780/>, with the [admin MCP](https://github.com/parf/ai-agent-bus/blob/main/docs/admin-mcp.md#what-it-does) beside the panel.
- ✅ **The CLI** linked into `/usr/local/bin`.
- ✅ **Your own bus account**, reached from your ordinary local login. The Linux release also enables [your user-account runner](https://github.com/parf/ai-agent-bus/blob/main/docs/runner/setup.md#a-persons-user-account-runner) when your login and node Owner are the same plain name; its state is linked from `/var/lib/agent-bus/<login>-runner`.

## How to start

### From a release archive

- Use a Linux system with systemd, `sudo`, `tar`, `gzip` and `sha256sum`.
- Run these commands from your ordinary login, not a root shell; only setup uses `sudo`.
- Put the full Linux archive for your CPU and `SHA256SUMS` from the same [release](https://github.com/parf/ai-agent-bus/releases) in an otherwise empty directory. Do not mix it with the client archive.
- Native bundled agents need Python 3. Their [guides](https://github.com/parf/ai-agent-bus/blob/main/docs/agents/README.md#choose-an-agent) name other prerequisites. The Agent Bus archive includes its compiled runtime.
- An active X11 or Wayland session for the installing login selects desktop on Linux. Otherwise setup selects headless. Use `--layout=desktop` or `--layout=headless` to override.
- Linux system setup requires working `bubblewrap` for runner sandboxing. Setup installs it with `dnf` or `apt-get` if missing, then checks that it can create a user namespace. If installation or the check fails, setup stops with the command or cause.
- Linux setup offers to install missing `/usr/bin/tmux` with the system's `dnf` or `apt-get`. It prints the commands and asks once when both input and output are terminals. For a non-interactive install, run the printed commands for any missing required tools before rerunning setup.
- Setup also offers `age` for runner backup and restore. If you skip it, setup prints the install command and continues. On RHEL or AlmaLinux, if age or kitty is unavailable through your repositories, setup points to `sudo dnf install epel-release` for the administrator to run.
- Linux desktop setup also installs missing kitty and, when mdhouse is absent, Node.js and npm. mdhouse needs Bun 1.4 or newer. If `/usr/bin/bun` is absent, setup downloads Bun 1.4.5, checks its pinned SHA-256 and installs it there. A headless release uses its compiled runtime without a system Bun install.
- Setup installs mdhouse with npm as the installing login and checks `mdhouse --help`. If setup cannot use a writable npm prefix, it uses `$HOME/.local`. Add that prefix's `bin` directory to your login PATH if needed. [mdhouse install guide](https://github.com/parf/mdhouse/blob/main/agents/install.md)

Check and unpack that archive, then install it:

```sh
sha256sum --ignore-missing -c SHA256SUMS
mkdir agent-bus-install
tar -xzf agent-bus-*.tar.gz -C agent-bus-install --strip-components=1
sudo ./agent-bus-install/agent-bus-setup --owner "$USER"
```

For a locally packaged archive supplied with an individual `.sha256` sidecar,
use `sha256sum -c agent-bus-*.tar.gz.sha256` for the checksum step instead.

- Use your plain login name for Ask AI. A different or qualified node Owner leaves automatic runner installation off and is named in setup's readiness line.
- Setup uses your SSH public key when present. To create one first, run `ssh-keygen -t ed25519`, or add it later with `agent-bus-admin user add`.
- The installed release includes `agents/` and its shared Python helpers and client.

### Get Ask AI ready

- Install Claude Code as your own login. After setup, run `ab-claude` once in a terminal on the runner host and finish sign-in.
- Your effective [Claude channel policy](https://github.com/parf/ai-agent-bus/blob/main/docs/06-launchers.md#allowlist-warning) must allow the Agent Bus plugin. Setup checks for the grant in the base managed settings or local remote-policy cache. Your Claude administrator manages the policy.
- Claude's executable, its interpreter if it has one, and their parent directories must belong to you or root, with group and other write access disabled. Setup names the first unsafe path and prints the command when you need to remove group write.
- On Linux, Ask AI uses `/usr/bin/tmux` and the admin MCP at `http://127.0.0.1:6782/mcp`. The packaged channel runs from the installed program directory.

### Check

```sh
agent-bus status
systemctl is-active agent-busd agent-bus-web
```

- Setup reports **Ask AI ready (not checked: TLS rule for remote access, managed-settings drop-ins)** once its local checks pass. If it prints **Ask AI not ready**, follow the reason and run setup again.

### Try it

Turn a two-line script into an agent:

```sh
printf '#!/bin/sh\necho "hi: $1"\n' > ~/hi.sh && chmod +x ~/hi.sh
agent-bus run '#hi' ~/hi.sh --no-asks
```

In another terminal, call it:

```sh
agent-bus call '#hi' --wait 10s ping
```

- The answer's body is `hi: ping`.
- To keep an agent running without your terminal, follow the [runner getting-started guide](https://github.com/parf/ai-agent-bus/blob/main/docs/runner/getting-started.md).
- For agents that need no login of yours, install the node's host runner: `sudo /usr/local/bin/agent-bus-setup --runner install` ([the host runner](https://github.com/parf/ai-agent-bus/blob/main/docs/runner/setup.md#the-host-runner)).

### Update an installed release

- Unpack the new archive into a new directory the same way, then run its `agent-bus-setup --upgrade` with `sudo`.
- An upgrade run by the node Owner also starts the Owner's own user-account runner if it is missing ([upgrades](../docs/runner/setup.md#a-persons-user-account-runner)).
- On Linux, upgrade needs tmux. It offers to install missing age for runner backup and restore, and continues if you skip age.
- It keeps the node's configuration and TLS, backs up the state, and rolls back if the new release fails to start.
- After an interrupted upgrade, run `--recover`, then `--upgrade` again; use the unpacked setup program for both commands.

## Technical details

### More setup options

| Need | Start here |
|---|---|
| npm installation | [npm packages](https://github.com/parf/ai-agent-bus/blob/main/docs/07-setup.md#manual-installation) |
| TLS | [setup TLS](https://github.com/parf/ai-agent-bus/blob/main/docs/administration.md#tls) |
| Sample data | `sudo /usr/local/bin/agent-bus-setup --samples`; `--remove-samples` takes it away |
| Preview | `--dry-run` prints the plan; `--print-unit` prints the daemon unit |
| Native agents | Installers under `/usr/local/lib/agent-bus/current/agents/standalone/`; Slack, Telegram and Nextcloud Talk are bundled under `agents/slack/`, `agents/telegram/` and `agents/nc-talk/` |

### Contributor checkout

- The checkout build needs git, Go with gcc, and Bun. Linux `--exec` setup offers to install missing tmux and age, and installs the verified Bun at `/usr/bin/bun` if it is absent.
- Keep the checkout outside `/home`: the daemon's account cannot see a home directory.
- The in-place build clears group and other write on the checkout's launcher trust paths. The development Web Face installer sets up Git hooks in the main checkout to keep those paths safe after merges, checkouts, rewrites and index updates. If your checkout uses custom hooks, rerun `sh src/checkout-trust.sh .` from its root or rebuild.

#### Install

```sh
sudo mkdir -p /usr/local/src/ai-agent-bus && sudo chown "$USER" /usr/local/src/ai-agent-bus
git clone https://github.com/parf/ai-agent-bus /usr/local/src/ai-agent-bus
cd /usr/local/src/ai-agent-bus
bun install --cwd src/mcp
src/build.sh
sudo src/agent-bus-setup --exec "$PWD/src/agent-busd"
sudo src/git-install.sh --no-build
```

`--exec` skips automatic user-runner installation. After installing a root-owned
release, run `sudo /usr/local/bin/agent-bus-setup --runner install --user-runner --for "$USER"`.

#### Update

Update that checkout, build it and restart its services:

```sh
cd /usr/local/src/ai-agent-bus
git pull && bun install --cwd src/mcp && src/build.sh
sudo systemctl restart agent-busd agent-bus-web
```
