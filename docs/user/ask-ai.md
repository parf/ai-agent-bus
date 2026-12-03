# Ask AI: your own AI CLI, one click from the Web Face

📌 **TL;DR:**
- **Problem:** setting up or fixing the bus means knowing its commands.
- **Outcome:** you ask in plain words, in the Web Face or a terminal, and your own Claude Code, Codex or OpenCode does the work as you.
- **Start:** open **Ask AI** in the Web Face, or run `agent-bus cli` on your runner's host ([Start](#start)).

## Why you'd want it

- 🧭 **You ask, it knows the bus.** "Why is my mail agent offline?" gets an answer from a session that can look.
- 🔑 **It is your own AI.** It uses the CLI you already installed and the sign-in you already have. There is no second login, and it bills the account you already use.
- 🖥️ **One session, two windows.** The Web Face panel and your terminal talk to the same conversation.

## What you get

- 💬 A chat panel in the Web Face, for the signed-in person only.
- 🧑‍💻 `agent-bus cli`, which opens the same session in your terminal.
- 📜 **Recent questions**, with the answer kept even if you close the page mid-answer.
- 🛑 A session that ends when you sign out or stop using it.

## What it can do, and what that means

Ask AI runs as you. It is not a sandbox.

- It reads and writes what your login can: your files, your shell, your network.
- On the bus it acts with your rights and nobody else's. The daemon checks every change as you.
- It loads your own CLI profile, with your settings, hooks, plugins and MCP servers.
- Text on a page or in a record can steer an AI. Treat an Ask AI session like a terminal you left open as yourself.

> TODO Q449: say here what protects your CLI profile in an Ask AI session, once the owner answers Q449 (as is, launch flags, or a read-only profile).

> TODO Q450: say here which changes wait for your **Confirm change** click in the panel, once the owner answers Q450. Do not describe proposals on this page before that.

## Start

1. Have a [user-account runner](../runner/setup.md#a-persons-user-account-runner) for your login. On a Mac it is the [desktop runner](../runner/setup.md#macos-desktop-runner).
2. Install one AI CLI as yourself and sign in to it the ordinary way, once:

   | CLI | Sign in with |
   |---|---|
   | Claude Code | `claude`, then follow its sign-in |
   | Codex | `codex login` |
   | OpenCode | `opencode auth login` |

3. Open **Ask AI** in the Web Face and ask. Or attach from a terminal on the runner's host:

   `agent-bus cli`

The Web Face starts Ask AI only when it serves HTTPS or listens on loopback. To reach a plain-HTTP face from another machine, bind it to loopback and connect through `ssh -L`.

## Which CLI it runs

Claude Code, unless you choose another. Set `AGENT_BUS_ASK_AI_RUNTIME` on your user-account runner to `claude`, `codex` or `opencode`.

- The runner takes the CLI from `~/.local/bin`, then from its own `PATH`.
- Codex 0.173.0 and OpenCode 2.2.7 are the qualified versions.
- Claude Code talks to Ask AI through the bus [channel plugin](../06-launchers.md#claude-channel-plugin), which the launcher installs in your profile. Your channel policy must allow it.

## When the session ends

The session lives on a lease as long as a web sign-in's idle timeout ([signing in](../05-discovery.md#signing-in)).

| | Effect on the lease |
|---|---|
| Opening the panel, asking, **New conversation**, **Compact** | Renews it |
| A panel following an answer | Holds it until the answer ends or the page closes |
| A terminal attached with `agent-bus cli` | Holds it; the lease runs again from the moment you detach |
| Checking status or **Recent questions** | Nothing |

- When the lease lapses, the session and its terminal are stopped. A question still in flight is marked interrupted.
- Signing out of the Web Face stops the session at once.
- **New conversation** starts a fresh session. After a failed start it is the only control.
- **Compact** asks the CLI to compact the conversation.

## For the operator

### How a session is started

- The person's own user-account runner starts it, as that person. A system runner never does, and root never does.
- The runner starts the bundled launcher (`ab-claude`, `ab-codex` or `ab-opencode`) in tmux, in the person's home directory.
- The session gets the person's own bus socket and nothing of the runner's: no runner credential and no `AGENT_BUS_*` setting is passed on.
- Each start has a tmux socket of its own in the person's private runtime directory. `agent-bus cli` attaches only to the socket the runner recorded for the current start.
- A start never takes over a session that is still running. **New conversation** ends the old one first.

| | Linux | macOS |
|---|---|---|
| Private directory | `/run/user/<uid>/agent-bus-ask-ai/` | `agent-bus-ask-ai/` in the login's private temporary directory |
| tmux | `/usr/bin/tmux` | The first safe one on the runner's `PATH`, then Homebrew, MacPorts and the system directories |
| `PATH` the session starts with | `/usr/bin:/bin` | `/usr/bin:/bin:/usr/sbin:/sbin` |

### Programs must be safe to run

The runner checks every program the start runs: its own installation, the launcher, the CLI, a script's interpreter and tmux.

- The program is followed through links to its real file, and that file is what runs.
- The file and every directory above it belong to root or to the person, and neither group nor others may write to them.
- On a Mac, a Homebrew tmux may also belong to the administrator who owns Homebrew.
- A CLI that is a script runs under the interpreter its first line names. Only `#!/absolute/path` and `#!/usr/bin/env NAME` are accepted.

A refusal names the program and the first unsafe path:

`Ask AI refuses <program>: <path> is writable by group or others (mode <mode>)`

### What the panel says, and what to do

| Message | Do this |
|---|---|
| `Sign in to use Ask AI.` | Sign in to the Web Face |
| `Ask AI requires HTTPS or a loopback Web Face bind.` | Serve the face over TLS, or bind it to loopback and use `ssh -L` |
| `Ask AI is not enabled yet. Your user-account runner is unavailable.` | Set up or start the person's user-account runner |
| `More than one user-account runner is registered for this account.` | Remove the extra runner record |
| `Ask AI is available only to this user-account runner's owner.` | Ask from the account that owns the runner |
| `Ask AI is not available for the login <name>: it needs a login name of …` | Use a login that fits the stated rule |
| `Set AGENT_BUS_ASK_AI_RUNTIME on your user-account runner to claude, codex, or opencode.` | Correct the setting; `opencode1` is not offered |
| `Install <CLI> (<command>) on your user-account runner to use Ask AI.` | Install the CLI as the person |
| `Ask AI refuses <program>: <path> is owned by uid <n>, not by you or root` | Fix the owner or mode of the named path. The same form reports a writable path, a missing file and a script line it will not run |
| `Ask AI requires tmux, and none is installed. …` | Install tmux; on a Mac, `brew install tmux` |
| ``Sign in to Codex with `codex login` once on your runner host, then reopen Ask AI.`` | Sign in as the person; OpenCode names `opencode auth login` |
| `Your Claude Code session did not connect to Ask AI. Run ab-claude once in a terminal to see why.` | Run `ab-claude` as the person. The usual causes are no Claude sign-in and a channel policy that does not allow the plugin |
| `Ask AI could not find your own bus socket: …` | Check that the daemon is running and maps this login to its User |
| `Ask AI could not start your session: an Ask AI session is already running; Reset ends it` | Choose **New conversation** |
| `The Ask AI session closed. Open Ask AI to start a new session.` | The CLI lost its channel for 30 seconds. Open Ask AI again |
| `The Ask AI session stopped after being idle. Open Ask AI to start it again.` | The lease lapsed. Open Ask AI again |
| `Ask AI stopped. Open Ask AI to start it again.` | You signed out. Sign in and open it again |

`agent-bus cli` adds its own:

| Message | Do this |
|---|---|
| `run agent-bus cli on your user-account runner's Linux host, using your local account socket` | Run it on that host as yourself, without a token or a remote address |
| `the bus identity must match your local runner login` | Run it as the login that owns the runner, never as root |
| `the Ask AI session did not become ready before the attach deadline` | Open the panel to read the reason |
| `the Ask AI session has no tmux server to attach to` | Open Ask AI again; the session ended |
