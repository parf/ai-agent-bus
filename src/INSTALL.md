# Install agent-bus

📌 **TL;DR:**
- **Problem:** there are three ways to install a bus, and the steps differ by system and by whether you have `sudo`.
- **Outcome:** you pick the one that fits and follow one page from download to a working bus.
- **Start:** pick your install in [Choose your install](#choose-your-install).

Let your AI inspect an existing installation or guide a fresh one with [AI-SETUP.md](https://github.com/parf/ai-agent-bus/blob/main/AI-SETUP.md#how-to-start).

## Why you'd want it

- 🧭 **One page per path.** Each page holds its steps end to end and ships in the release archive, so it works offline.

## What you get

- ✅ **A running bus** with its Web Face and CLI, on Linux or macOS.

## How to start

### Choose your install

| Install | For | Page |
|---|---|---|
| Linux | A node with systemd services, set up with `sudo`; also the contributor checkout | [INSTALL-linux.md](INSTALL-linux.md#from-a-release-archive) |
| macOS for your login | Your own bus in your home folder, with no `sudo`: `agent-bus-setup --user-install` | [INSTALL-macos-user.md](INSTALL-macos-user.md#install) |
| macOS system-wide | One bus for every login of the Mac, set up with `sudo` | [INSTALL-macos.md](INSTALL-macos.md#install) |

## Technical details

To use an existing bus from another computer, install only the client: `npm install -g ai-agent-bus-client` ([setup](https://github.com/parf/ai-agent-bus/blob/main/docs/07-setup.md#manual-installation)).
