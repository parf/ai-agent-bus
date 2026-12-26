# Install agent-bus system-wide on a Mac

📌 **TL;DR:**
- **Problem:** several logins on one Mac should share a bus that runs whether or not anyone is logged in.
- **Outcome:** the daemon and Web Face run under launchd as their own hidden accounts; each mapped login uses the bus from its own account socket.
- **Start:** follow [Install](#install) from an administrator login with `sudo`.

Without administrator rights, or for your login alone, use the [user install](INSTALL-macos-user.md#install) instead.

## Why you'd want it

- 👥 **One bus for the whole Mac.** Every mapped login reaches it without a token.
- 🔁 **Keep your data when updating.** Setup upgrades an installed release with a snapshot and rollback.

## What you get

- ✅ **A running daemon and Web Face** at <http://127.0.0.1:6780/>, with the admin MCP beside it.
- ✅ **Your own bus account**, mapped to the login that ran setup, and that login's desktop runner when its names match.

## How to start

### Before you install

- Install [Homebrew](https://brew.sh) first. Full setup always uses the desktop layout.
- Setup runs Homebrew as the installing login to install missing `tmux` and `age`, the `kitty` cask, and Node and `oven-sh/bun/bun` as needed for mdhouse. The mdhouse runtime needs Bun 1.4 or later.
- Native bundled agents need Python 3.
- Put the full Darwin archive, built for [Apple silicon Macs](../docs/platforms/macos.md#which-macs), and `SHA256SUMS` from the same [release](https://github.com/parf/ai-agent-bus/releases) in an otherwise empty directory. Verify the archive's SHA-256 against `SHA256SUMS` before unpacking.

### Install

Unpack the verified archive and run its setup from your ordinary login; only setup uses `sudo`:

```sh
mkdir agent-bus-install
tar -xzf agent-bus-*.tar.gz -C agent-bus-install --strip-components=1
sudo ./agent-bus-install/agent-bus-setup --owner "$USER"
```

- If Gatekeeper blocks setup after a browser download, run `xattr -dr com.apple.quarantine .` inside the verified, unpacked release directory. If you skip it, Gatekeeper blocks the unsigned `agent-bus-setup`: at the desktop it shows a prompt; over SSH, with no screen to show it on, setup is killed at once (exit 137) or waits on a prompt nobody sees.
- Finish with `mdhouse --help` from the same login.

### Check

Run this as the login that ran setup; it uses that login's local socket:

```sh
agent-bus status
```

### Try it

Turn a two-line script into an agent, as in [Try it](INSTALL-linux.md#try-it).

## Technical details

- Accounts, storage, sockets, launchd jobs and the desktop runner: [the daemon](../docs/platforms/macos.md#the-daemon).
- Upgrade and recovery: [upgrading a Mac node](../docs/platforms/macos.md#upgrading-a-mac-node). An upgrade through `sudo` also sets up your own desktop runner if it is missing, or prints the command that does.
- Directory ownership setup requires: [protected setup paths](../docs/platforms/macos.md#protected-setup-paths).
- Ask AI on a Mac: [Ask AI](../docs/platforms/macos.md#ask-ai).
