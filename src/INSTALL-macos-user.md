# Install agent-bus for your Mac login

📌 **TL;DR:**
- **Problem:** you want your own bus on a Mac, but you have no administrator rights or do not want a system-wide service.
- **Outcome:** a private bus, runner and Web Face for your login alone, installed in your home folder with no `sudo`.
- **Start:** follow [Install](#install) from your ordinary login.

For a bus shared by several logins of the Mac, use the [system-wide Mac install](INSTALL-macos.md#install) instead.

## Why you'd want it

- 🔓 **No administrator needed.** It works on a standard account; setup never asks for `sudo`.
- 🏠 **Everything stays in your home folder.** Uninstall removes it again without touching the rest of the Mac.

## What you get

- ✅ **A running bus and Web Face** at <http://127.0.0.1:6781/>, started at your desktop login.
- ✅ **The commands** linked into `~/.local/bin`, with tmux and kitty for Ask AI when setup can provide them. Setup puts `~/.local/bin` on PATH for every zsh, `ssh` commands included, with a marked block in `~/.zshenv`; it adds nothing when a line there already does, through `PATH` or zsh's `path=(…)` or `path+=(…)`. Each upgrade adds the block again if you delete it; to keep your own instead, write such a line in `~/.zshenv`.
- ✅ **Your own bus account**, reached through your private account socket.

## How to start

### Install

1. Download the full Darwin archive, built for [Apple silicon Macs](../docs/platforms/macos.md#which-macs), and its checksum from the same [release](https://github.com/parf/ai-agent-bus/releases). Use `curl` for the download. Verify the SHA-256 before unpacking.
2. If Gatekeeper blocks setup after a browser download, clear the quarantine attribute. Run this from inside the verified, unpacked release directory.

   ```sh
   xattr -dr com.apple.quarantine .
   ```

   If you skip it, Gatekeeper blocks the unsigned `agent-bus-setup`: at the desktop it shows a prompt; over SSH, with no screen to show it on, setup is killed at once (exit 137) or waits on a prompt nobody sees.

3. Run setup as your ordinary login from the unpacked release.

   ```sh
   ./agent-bus-setup --user-install
   ```

### Moving from a system-wide install

Remove any `AGENT_BUS_ADDR` and `AGENT_BUS_TOKEN` exports from your shell profile, such as `~/.zshrc`, and open a new shell. An explicit address always wins, so an old one points the commands at the system-wide bus instead of yours.

### Sign in to the Web Face

Open the Web Face at <http://127.0.0.1:6781/> while logged in at the desktop. Use your own bus token to sign in. The installed CLI finds your installation's socket first, even when the Mac also has a system-wide bus.

```sh
"$HOME/.local/bin/agent-bus" token
```

### Start over SSH

When setup runs without a desktop login, it writes the service files for the next login. To bring the bus up immediately over SSH, run the installed setup from the same account.

```sh
"$HOME/.local/bin/agent-bus-setup" --user-install start
```

Without a desktop session, this starts a detached daemon that can outlive the SSH connection. The runner and Web Face wait for a graphical login. After logging in at the desktop, run the same command to hand the daemon back to launchd.

### Try it

Turn a two-line script into an agent, as in [Try it](INSTALL-linux.md#try-it).

## Technical details

- Upgrade, recovery and uninstall: [upgrade, recover and uninstall](../docs/platforms/macos.md#upgrade-recover-and-uninstall).
- Where everything lives, ports and limits: [user install paths and limits](../docs/platforms/macos.md#user-install-paths-and-limits).
