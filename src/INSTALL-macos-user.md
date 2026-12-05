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
- ✅ **The commands** linked into `~/.local/bin`, with tmux and kitty for Ask AI when setup can provide them.
- ✅ **Your own bus account**, reached through your private account socket.

## How to start

### Install

1. Download the full Darwin archive for your Mac and its checksum from the same [release](https://github.com/parf/ai-agent-bus/releases). Use `curl` for the download. Verify the SHA-256 before unpacking.
2. If Gatekeeper blocks setup after a browser download, clear the quarantine attribute. Run this from inside the verified, unpacked release directory.

   ```sh
   xattr -dr com.apple.quarantine .
   ```

3. Run setup as your ordinary login from the unpacked release.

   ```sh
   ./agent-bus-setup --user-install
   ```

### Sign in to the Web Face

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

### Try it

Turn a two-line script into an agent, as in [Try it](INSTALL-linux.md#try-it).

## Technical details

- Upgrade, recovery and uninstall: [upgrade, recover and uninstall](../docs/platforms/macos.md#upgrade-recover-and-uninstall).
- Where everything lives, ports and limits: [user install paths and limits](../docs/platforms/macos.md#user-install-paths-and-limits).
