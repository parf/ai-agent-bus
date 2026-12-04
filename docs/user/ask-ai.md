# Ask AI: your own Claude, one click from the Web Face

📌 **TL;DR:**
- **Problem:** setting up or fixing the bus means knowing its commands.
- **Outcome:** you ask in plain words, in the Web Face or a terminal, and your own Claude Code looks, explains and makes the change as you.
- **Start:** open **Ask AI** in the Web Face, or run `agent-bus cli` on your runner's host ([Start](#start)).

## Why you'd want it

- 🧭 **You ask, it looks.** "Why is this agent stopped?" gets an answer from a session that reads your live bus.
- 🔧 **It does the work.** "Configure Telegram for me" ends with the agent configured, not with a list of commands.
- 🔑 **It is your own AI.** It uses the Claude Code you already installed and the sign-in you already have. There is no second login, and it bills the account you already use.
- 🖥️ **One session, two windows.** The Web Face panel and your terminal talk to the same conversation.

## What you get

- 💬 A chat panel in the Web Face, for the signed-in person only. Answers render headings, lists, code and links to Web Face pages.
- 🧵 One thread: your questions and the answers, kept even if you close the page mid-answer.
- 🧑‍💻 `agent-bus cli`, which opens the same session in your terminal.
- 🛑 A session that ends when you stop using it, and that signing out asks to stop.

## Start

1. Have a [user-account runner](../runner/setup.md#a-persons-user-account-runner) for your login. On a Mac it is the [desktop runner](../runner/setup.md#macos-desktop-runner).
2. Install Claude Code as yourself, and have tmux: `/usr/bin/tmux` on Linux, Homebrew's on a Mac. Run `ab-claude` once in a terminal on the runner's host and follow its sign-in.
3. Open **Ask AI** in the Web Face, or press `a`, and ask. Or attach from a terminal on the runner's host:

   `agent-bus cli`

The Web Face starts Ask AI only when it serves HTTPS or listens on loopback. To reach a plain-HTTP face from another machine, bind it to loopback and connect through `ssh -L`.

On a Mac, start it with `agent-bus cli`: [Ask AI on macOS](../platforms/macos.md#ask-ai) has no Web Face panel.

## What it can do, and what that means

Ask AI runs as you. It is not a sandbox.

- It reads and writes what your login can: your files, your shell, your network.
- On the bus it acts with your rights and nobody else's. The daemon checks every change as you.
- It answers as you, from your own view of the bus.
- On Linux it uses the [admin MCP](../admin-mcp.md#what-you-get) at its default address, `127.0.0.1:6782`, with your own token, kept in its environment only. At each start the launcher checks that the admin MCP's own service account alone holds that port, and fetches your token. If either fails, the session starts without the admin MCP.
- Without the admin MCP, which is always the case on macOS, it runs `agent-bus` as you, never as the session's own agent.
- It also has the bus's own MCP as you, on your account's socket with no session identity: it lists records, reads and sets key-value stores, takes locks and reads schedules, and sends to or calls any agent but a runner, as you. A call waits up to 75 seconds; an answer that comes later is collected in the session's next answer, and nothing else in your inbox is read.
- It loads your own Claude Code profile, with your settings, hooks, plugins and MCP servers, and it can write to that profile.
- Text on a page or in a record can steer an AI. Treat an Ask AI session like a terminal you left open as yourself.

### Changes it makes, and changes it hands back

Ask AI is your own Claude Code, with all your tools, started in Claude Code's auto mode. The session refuses four things.

| You ask for | Ask AI |
|---|---|
| A look: agents, logs, status, why something failed | Answers from your live view |
| A change: register an agent, edit a record, configure an agent | Makes it, and says what it did |
| A destructive change: deactivate, remove, transfer, stop, disable, replace a key | Answers with a link to that action's Web Face page, where you confirm it |
| A message to an agent: "ask #mx/ceo for its status" | Sends it as you, and shows the answer |
| A message to a runner, a `publish`, or a schedule that sends one | Answers with the Web Face link or the exact `agent-bus` command for your own terminal |
| A token, new or rotated, a Secret's value, or a mount removal | Answers with the command for your own terminal |

What the session refuses:

- **Destructive actions:** the admin MCP's destructive tools, and `agent-bus` `unregister`, `stop`, `manage`, `release`, `kv delete`, `kv json`, `bigfile rm` and `schedule delete`.
- **Messages to a runner, and messages sent later or to many:** `agent-bus` `call`, `send` or `reply` naming a `#runner/` agent, `publish`, and `schedule` `add`, `in`, `at`, `edit`, `enable` and `run`. A message can make your own runner stop or delete an agent. For `agent-bus` this is best effort: it sees a runner's name written in the command, not one the shell builds nor a reply by message id. The bus's own MCP refuses a runner by the record its name resolves to.
- **Credentials:** the admin MCP's credential issue, and `agent-bus` `token`, `secret` and `enrol`. A registration returns no token, since it registers as you; for an agent's token it gives you `agent-bus token <name>` ([getting a token](../02-access.md#getting-a-token)).
- **Another bus:** an `agent-bus` command that starts with `--addr`.

These refusals are guardrails, not a security boundary. They stop Claude Code's own attempts at those `agent-bus` commands and admin MCP tools. The session still runs as you, with your tools and your access, so another program, script or MCP server it uses can do whatever you can, these four things included.

What that leaves:

- The admin MCP's other tools, and the other `agent-bus` commands run as you, are approved in advance.
- The session runs in auto mode: anything not refused may run without asking you. Your other Claude Code settings, hooks and plugins apply as usual.
- The rules come from a file the launcher writes at each start, `~/.local/state/agent-bus/ask-ai/settings.json` (under `XDG_STATE_HOME` when set), readable by you alone, and passes to Claude Code with `--settings`. The allow and deny lists also go as launch flags, so a start that cannot write the file keeps them. Auto mode goes as a launch flag too, so without the file the session still starts in auto mode, with the allow and deny lists as launch flags. No permission rule is written to your own Claude Code profile.
- If Claude Code still asks a permission question, it shows in the terminal, not in the panel: answer it from `agent-bus cli`.

It reads the AgentBus documentation installed with a source checkout, or else the published copy.

## The panel

| Control | Does |
|---|---|
| `a` | Opens the panel, unless you are typing in a field |
| `Esc` | Closes it. The session keeps running |
| `Ctrl+Enter`, `⌘+Enter` on a Mac | Sends the question. `Enter` starts a new line |
| **(?)** | Opens a popup with examples and the terminal command for this session, `agent-bus cli`, with a copy button |
| **Include selected page text** | Sends the text you selected on the page with the question |
| **Compact** | Asks Claude Code to compact the conversation |
| **Start again** | Shown after a failed start or a stopped session: ends the old session and starts a fresh one |

- The question box stays in place and is disabled until the session is ready.
- The thread is oldest first. It shows your question when the runner accepts it, a preview while Claude Code produces visible text, then the whole answer.
- The thread follows the newest answer until you scroll up.
- Reopen or reload to see the thread again, with the questions saved for your account. If the runner restarts mid-answer, the thread keeps the saved preview and marks the question interrupted.
- Nothing restarts on its own.
- A question is at most 4,000 characters.

## Which CLI it runs

Claude Code. `AGENT_BUS_ASK_AI_RUNTIME` on your user-account runner is empty or `claude`.

- With `codex` or `opencode` Ask AI does not start, and the panel [says so](#what-the-panel-says-and-what-to-do).
- The runner takes `claude` from `~/.local/bin`, then from its own `PATH`.
- Claude Code talks to Ask AI through the bus [channel plugin](../06-launchers.md#claude-channel-plugin), which the launcher installs in your profile. Your channel policy must allow it.

## When the session ends

The session lives on a lease as long as a web sign-in's idle timeout ([signing in](../05-discovery.md#signing-in)).

| | Effect on the lease |
|---|---|
| Opening the panel, asking, **Start again**, **Compact** | Renews it |
| A panel following an answer | Holds it until the answer ends or the page closes |
| A terminal attached with `agent-bus cli` | Holds it; the lease runs again from the moment you detach |
| Checking status or reloading the thread | Nothing |

- When the lease lapses, the session and its terminal are stopped. A question still in flight is marked interrupted.
- Signing out of the Web Face asks the runner to stop the session, once, waiting two seconds. A runner that does not answer keeps the session until the lease lapses.

## For the operator

### How a session is started

- The person's own user-account runner starts it, as that person. A system runner never does, and root never does.
- The runner starts the bundled launcher in tmux, in the person's home directory: `agent-bus-ts launcher claude` from its own installation, or the checked `bun` with `launcher.ts` when it runs from a source checkout. It never runs an `ab-*` script.
- The session gets the person's own bus socket and nothing of the runner's: no runner credential and no `AGENT_BUS_*` setting is passed on.
- Each start has a tmux socket of its own in the person's private runtime directory. `agent-bus cli` attaches only to the socket the runner recorded for the current start.
- A start never takes over a session that is still running. **Start again** ends the old one first.

| | Linux | macOS |
|---|---|---|
| Private directory | `/run/user/<uid>/agent-bus-ask-ai/` | `agent-bus-ask-ai/` in the login's private temporary directory |
| tmux | `/usr/bin/tmux` | The first safe one on the runner's `PATH`, then Homebrew, MacPorts and the system directories |
| `PATH` the launcher starts with | `/usr/bin:/bin` | `/usr/bin:/bin:/usr/sbin:/sbin` |

Claude Code's own `PATH` is that one with the directory of the checked `agent-bus` CLI in front.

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
| `Set AGENT_BUS_ASK_AI_RUNTIME on your user-account runner to claude, codex, or opencode.` | Clear the setting or set it to `claude` |
| `Ask AI runs on Claude for now; Codex and OpenCode return once their sessions are closed to other agents.` | The same: clear the setting or set it to `claude` |
| `Install Claude Code (claude) on your user-account runner to use Ask AI.` | Install Claude Code as the person |
| `Install bun to run the Ask AI launcher from this checkout.` | A runner run from a source checkout needs `bun` for the launcher; install it as the person |
| `Ask AI refuses <program>: <path> is owned by uid <n>, not by you or root` | Fix the owner or mode of the named path. The same form reports a writable path, a missing file and a script line it will not run, for the launcher, Claude Code, tmux, the `agent-bus` CLI and the runner's own installation |
| `Ask AI requires the Linux login's private runtime directory at /run/user/<uid>.` | The directory exists while that person has a login session or lingering enabled (`loginctl enable-linger`). A second form names a directory another login owns |
| `Ask AI requires your private macOS temporary directory, and it is not usable: …` | Run the runner in the person's desktop login. `agent-bus cli` reports the same |
| `Ask AI requires tmux, and none is installed. …` | macOS only: `brew install tmux`. On Linux a missing `/usr/bin/tmux` is an `Ask AI refuses tmux: …` |
| ``Sign in to Claude: run `ab-claude` once in a terminal on your runner host, then reopen Ask AI.`` | Run `ab-claude` as the person and finish its sign-in |
| `Claude's sign-in check did not answer in <time>; try again.` | Open Ask AI again. If it repeats, run `ab-claude` in a terminal to see what it waits on |
| `Your Claude Code session did not connect to Ask AI. Run ab-claude once in a terminal to see why.` | Run `ab-claude` as the person. The usual cause is a channel policy that does not allow the plugin |
| `Ask AI could not find your own bus socket: …` | Check that the daemon is running and maps this login to its User |
| `Ask AI could not start your session: an Ask AI session is already running; Start again ends it` | Choose **Start again** |
| `The Ask AI session closed. Open Ask AI to start a new session.` | Claude Code's connection to Ask AI ended. Open Ask AI again |
| `Ask AI did not become ready. Reopen Ask AI to check again.` | The start took longer than the panel waits. Open Ask AI again |
| `The Ask AI session stopped after being idle. Open Ask AI to start it again.` | The lease lapsed. Open Ask AI again |
| `Ask AI stopped. Open Ask AI to start it again.` | You signed out. Sign in and open it again |

`agent-bus cli` adds its own:

| Message | Do this |
|---|---|
| `run agent-bus cli on your user-account runner's Linux host, using your local account socket` (on a Mac it says `Mac`) | Run it on that host as yourself, without a token or a remote address |
| `the bus identity must match your local runner login` | Run it as the login that owns the runner, never as root |
| `the Ask AI session did not become ready before the attach deadline` | Open the panel to read the reason |
| `the Ask AI session has no tmux server to attach to` | Open Ask AI again; the session ended |
