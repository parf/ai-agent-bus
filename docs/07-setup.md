# Install AgentBus

📌 **TL;DR:** Start your AI on the target computer and ask it to [read and execute AI-SETUP.md](../AI-SETUP.md#how-to-start). It checks for an existing installation, installs only when needed and helps configure the bus and its agents.

## Why

Give your tools a shared bus on one computer or across your team's hosts, without assembling accounts and services by hand.

## What you get

Choose a client for an existing bus, or a node with its own bus and web panel. Add the agents you need from the [catalogue](agents/README.md#choose-an-agent).

## Install

1. Start your AI agent on the computer you want to use.
2. Ask: **Read and execute [AI-SETUP.md](../AI-SETUP.md#how-to-start) to install AgentBus.**
3. Answer any missing choices, such as whether to join an existing bus or run your own, and which agents to enable.

Already installed? Use the same instruction to **update AgentBus or configure the bus or any agent**. Say what you want changed; the AI reads the relevant guides and preserves existing settings.

### Manual installation

| Need | Install |
|---|---|
| Client for an existing bus | `npm install -g ai-agent-bus-client` |
| Linux node | `npm install -g ai-agent-bus`, then run its `agent-bus-setup --owner <user>` with sudo |
| Checked Linux archive | Follow [Linux installation](../src/INSTALL-linux.md#from-a-release-archive) |
| macOS node for every login | Follow [system-wide Mac installation](../src/INSTALL-macos.md#install) |
| macOS, your login only | Follow [Mac user installation](../src/INSTALL-macos-user.md#install), with no `sudo` |

On a fresh system-wide macOS install, run `agent-bus status` as the login that ran setup. It uses the login's local socket.

The npm wrapper needs Node 18 or newer. Full Linux setup requires a **root-owned Node executable and global prefix**, with no group/other write access, including parent directories. Do not run setup with sudo through nvm or another user-owned Node installation. Client-only use needs no root.

Installing an npm package creates no service accounts or units until you explicitly run setup. npm installation trusts the registry; archive installation verifies its supplied checksums and manifest before setup.

### Install for one macOS login

User installation is macOS only. It gives your login a local bus and Web Face without `sudo`. Follow the [Mac user installation steps](../src/INSTALL-macos-user.md#install); paths and limits are in [macOS](platforms/macos.md#install-for-your-login).

### Check an existing installation

Print the installed version, then check the bus:

```sh
agent-bus --version
agent-bus status
```

For a Linux node, check both services:

```sh
systemctl is-active agent-busd agent-bus-web
```

Setup also starts `agent-bus-admin-mcp` beside the web face, for [your AI client](admin-mcp.md#try-this-first).

### Update or configure

For a manual archive update, unpack the new archive and run its setup with `--upgrade`; after an interrupted upgrade use `--recover` first. An older archive is a [downgrade](#downgrade). If the new release fails its check, setup rolls back and removes nothing. Once it passes, setup restarts the running runners on the new release, then removes the older releases and keeps only the new one. A release that a process still runs from, such as a runner that failed to restart, stays until the next upgrade. There is no rollback after that, and the way back is a reinstall. [Back up](user/backup.md#which-backup) before replacing node state. Never patch an installed release by hand: `--upgrade` refuses when the current release's files no longer match its `MANIFEST.sha256`, so revert any hand patch first. On macOS, see [upgrading a Mac node](platforms/macos.md#upgrading-a-mac-node).

Enable supplied agents in the [runner inventory](runner/configuration.md#inventory) with `enabled:true`, then reload the runner. Follow each agent's guide for settings, credentials and access.

#### Downgrade

Run the older archive's setup with `--upgrade`, as for an update. Setup backs up the state and checks the older release like any other; once it passes, only the older release is kept. The older archive's own setup does this, so an archive from before downgrades were accepted refuses, saying `--upgrade` never moves a node back; reach such a release by reinstalling it.

A release cannot read state in a newer format than its own. Its daemon refuses to start, naming both formats ([state format](administration.md#state-format)), and setup rolls back to the release that was running. To go further back, reinstall the older release and restore a [stopped-daemon backup](administration.md#stopped-daemon-backup) that it wrote.

## More help

- [Install a runner](runner/setup.md#the-host-runner).
- [Accounts, TLS, storage and backups](administration.md).
- [macOS service layout and limits](platforms/macos.md).
- [Command-line tools](user/cli.md).
