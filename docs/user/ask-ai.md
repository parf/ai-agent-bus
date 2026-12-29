# Ask AI in the Web Face and terminal

📌 **TL;DR:**
- **Problem:** setting up or fixing the bus means knowing its commands.
- **Outcome:** ask in plain words. Your AI runtime looks up information, explains what it finds and acts as you.
- **Start:** choose a runtime in **Ask AI**, or run `agent-bus cli` on your runner's host ([Start](#start)).

## Why you'd want it

- 🧭 **You ask, it looks.** "Why is this agent stopped?" gets an answer from a session that reads your live bus.
- 🔧 **It does the work.** "Configure Telegram for me" ends with the agent configured, not with a list of commands.
- 🔑 **It is your own AI.** It uses the CLI you installed and the runtime account you signed in to. Usage is billed to that runtime account.
- 🖥️ **One session, two windows.** The Web Face panel and your terminal talk to the same conversation.

## What you get

- 💬 A chat panel in the Web Face, for the signed-in person only. Answers render headings, lists, quotes, code and links.
- 🧵 One thread: your questions and the answers, kept even if you close the page mid-answer.
- 📣 Messages the AI puts in the panel when you ask it to, for example from the terminal ([Messages from the AI](#messages-from-the-ai)).
- 🧑‍💻 `agent-bus cli`, which opens the same session in your terminal.
- 🛑 A session that ends when you stop using it, and that signing out asks to stop.

## Start

1. Have a [user-account runner](../runner/setup.md#a-persons-user-account-runner) for your login. On a Mac it is the [desktop runner](../runner/setup.md#macos-desktop-runner).
2. Have tmux: `/usr/bin/tmux` on Linux, Homebrew's on a Mac. Install Claude Code as yourself. If you are not signed in to Claude, the first Start waits at Claude's sign-in: run `agent-bus cli` on the runner's host and sign in there. If you choose another available runtime, install and sign in to that CLI. See [Which CLI it runs](#which-cli-it-runs).
3. Open **Ask AI** in the Web Face, or press `a`. Choose a **Runtime** and select **Start**. A session you already started opens at its current runtime.

   From a terminal on the runner's host, start with your saved choice or join the live session:

   `agent-bus cli`

The Web Face starts Ask AI only when it serves HTTPS or listens on loopback. To reach a plain-HTTP face from another machine, bind it to loopback and connect through `ssh -L`.

On a Mac, a [user install](../platforms/macos.md#ask-ai) has the panel in its local Web Face; a system-wide install starts Ask AI with `agent-bus cli` only.

## What it can do, and what that means

Ask AI runs as you. It is not a sandbox.

- It reads and writes what your login can: your files, your shell, your network.
- On the bus it acts with your full rights, admin rights included, and nobody else's. The daemon checks every change as you.
- It answers as you, from your own view of the bus.
- On Linux it uses the [admin MCP](../admin-mcp.md#what-it-does) at its default address, `127.0.0.1:6782`, with your own token, which the launcher supplies in the runtime's environment. At each start the launcher checks that the admin MCP's own service account alone holds that port, and fetches your token. If either fails, the session starts without the admin MCP.
- On macOS it uses the same admin MCP when a request with no token to `127.0.0.1:6782` is refused with 401 and a Bearer challenge, as the admin MCP refuses one. That probe finds the admin MCP; it does not prove which process answered.
- Without the admin MCP it runs `agent-bus` as you, never as the session's own agent. The launcher names the reason once at start.
- It also has the bus's own MCP as you, on your account's socket with no session identity: it lists records, reads, sets and deletes key-value entries, takes and releases locks, manages schedules and big values, and sends to or calls any agent, a runner included, as you. A call waits up to 75 seconds; an answer that comes later is collected in the session's next answer, and nothing else in your inbox is read.
- It loads your own Claude Code profile, with your settings, hooks, plugins and MCP servers, and it can write to that profile. Nothing guards the profile: Ask AI is your admin shell, and setup tasks need that access.
- Text on a page or in a record can steer an AI. Treat an Ask AI session like a terminal you left open as yourself.

### Changes it makes, and what it confirms first

Ask AI acts with your full admin rights. It is your own Claude Code, with all your tools, started in Claude Code's auto mode.

| You ask for | Ask AI |
|---|---|
| A look: agents, logs, status, why something failed | Answers from your live view |
| A change: register an agent, edit a record, configure an agent, issue a token | Makes it, and says what it did |
| A destructive change: delete, deactivate, unregister, stop, rotate a key, drop, overwrite | Says exactly what it will do and asks you to confirm in the chat; acts only after your explicit yes |
| A message to any agent, a runner included, a `publish` or a schedule | Sends it as you, and shows the answer |

The one thing the session refuses is an `agent-bus` command that starts with `--addr`, which would point it at another bus.

The confirmation is an instruction to the AI, not a security boundary: text on a page or in a record can steer it. A registration returns no token, since it registers as you; Ask AI issues one through the admin MCP or `agent-bus token <name>` ([getting a token](../02-access.md#getting-a-token)).

What that leaves:

- Every admin MCP tool, and every `agent-bus` command run as you, is approved in advance. Claude Code also runs a chain of approved commands unasked; the instructions ask for one command per step.
- The session runs in auto mode: anything not refused may run without asking you, other than the destructive steps it confirms in the chat. Your other Claude Code settings, hooks and plugins apply as usual.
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
| **Compact** | Asks the active runtime to compact the conversation |
| **Clear history** | Clears this browser's Ask AI thread |
| **Settings** (gear at the top) | Opens the runtime settings and shows which runtime is running |
| **Runtime** | Chooses the CLI for the next **Start** or **Restart**. **Use saved choice** keeps the runner's preference |
| **Start** | Starts a session with the selected runtime |
| **Stop this question** | Shown while a question runs. Stops that question and keeps the conversation ([Long questions](#long-questions)) |
| **Restart** | Ends the running session and starts a fresh one, after a warning: the AI remembers nothing of the old conversation. Detach the terminal first |

- Settings open on their own when you have no session, need to sign in, or the runner refuses or fails to start. A failed start can show a terminal command for inspecting the session.
- **Compact** is not available while a question runs.
- The question box stays in place and is disabled until the session is ready.
- The thread is oldest first. It shows your question as soon as you send it, **Working…** until the answer is ready, then the whole answer. A question that was interrupted shows no partial text.
- The thread follows the newest answer until you scroll up.
- A link in an answer is clickable when it is a Web Face page or an `http` or `https` address. An outside address opens in a new tab, and its host is shown beside a label that does not spell it out. Check the host before you follow it: an AI wrote the answer, and text on a page can steer it. Any other kind of link stays plain text.
- Your thread is saved per person in this browser. It holds up to 20 exchanges and 200 KB, survives reloads and restarts, and is cleared when you sign out, when a page loads after your sign-in ended, or when you choose **Clear history**.
- A question the runner does not take shows the refusal as its reply, and you can ask again at once. If the runner's reply to the Web Face is lost, the question stays pending while the open panel looks up what came of it.
- After a reload, the panel checks still-pending questions with the runner. If a job is missing, its reply is marked lost. The panel never sends the question again.
- If the Web Face or your runner goes away, the open panel says so and asks again, about every 30 s at most. When it is back, the panel works again without a reload. If its session has ended, select **Start again**. A question sent meanwhile is looked up: it goes on, or is marked as lost, and is never sent again.
- While only your runner is away, a panel that nobody uses stops asking after 10 minutes and says so, because each check keeps your web sign-in alive. The same holds for looking up a question when your session has ended. Click in the panel or reopen it to check again.
- **Start** first asks whether another tab has started a session meanwhile. If one runs, it warns you as **Restart** does.
- After a [restart of the bus](../04-messaging.md#administrative-crash-recovery) you sign in again.
- An answer can contain a secret, such as a token Ask AI issued. It stays in browser storage until you clear the history, sign out, open a page signed out, or the exchange is dropped from the saved thread.
- Nothing restarts on its own.
- A question is at most 4,000 characters.

### Messages from the AI

Ask the session in your terminal to say or show something in Ask AI, and it posts a message to your panel. Such a message answers no question. The thread shows it by its time, as **Message from Ask AI**.

- An open panel shows it within about 5 seconds, or 15 seconds while the page is in the background. A closed panel shows it when you next open it. There is no browser notification.
- A message is at most 16,000 bytes, and a session posts at most 5 a minute. The AI is told when a message was refused, and why.
- A message comes from your own running session, goes only to you, and needs the session to be ready. As with everything here, a program running under your login can do what the session can. A message does not keep the session open.
- **Clear history** and signing out remove the messages from this browser, as they do answers. A browser with no saved thread shows only those of the running session.
- The runner keeps the last 10 in `~/.local/state/agent-bus/ask-ai/jobs/posts.json`, readable by you alone. If that file is damaged, the messages are missing, the runner's log says so, and Ask AI works on.
- Like an answer, a message is written by an AI: check a link's host before you follow it.

### Long questions

A question has no time limit. It ends with its answer, with a lost connection to the session, when you stop it, or when the session ends. The panel follows it to its end, also after a reload.

- After 90 seconds without an answer the thread says so. Nothing has failed: wait, or select **Stop this question**.
- A question that fails or is stopped does not end the session. You can ask again in the same conversation.
- **Restart** while a question runs warns you first, then ends the question and the conversation. If the new session does not start, the panel says that the old one has ended.

| Runtime | **Stop this question** |
|---|---|
| Codex, OpenCode | The runtime confirms the stop. Without a confirmation within a few seconds the panel says that the question could not be stopped, and it stays active |
| OpenCode, question still waiting behind a turn from the terminal | It cannot be stopped until that turn ends |
| Claude Code | Claude is asked to stop and confirms nothing, so it may still be finishing. The question ends in the panel, and a late answer to it does not appear as its answer |

- `Esc` pressed in Claude Code's terminal stops Claude's work, but the panel cannot see that: the question stays active until you select **Stop this question**.
- **Compact** sets aside text you left in Claude Code's input box and puts it back afterwards. If you had already set a draft aside with `Ctrl+S` and left the box empty, that draft is sent to Claude together with `/compact`.

## Which CLI it runs

- The runner saves your choice for its next start. The panel offers the runtimes enabled on the runner.
- Changing the selection leaves a live session running at its present runtime. Select **Start again** to apply the choice and start a new conversation.
- `agent-bus cli` joins the live session on the runner host. If it starts one, it uses your saved choice or Claude Code when you have no saved choice.
- `agent-bus cli` always acts as your login, even inside an AI session: it ignores that session's file, token and name, and uses your account socket.
- The runner takes the CLI from `~/.local/bin`, OpenCode also from its installer's `~/.opencode/bin`, then from its own `PATH`.
- **Claude Code** is the default. It uses the [channel plugin](../06-launchers.md#claude-channel-plugin), which the launcher installs in your profile. Your channel policy must allow it.
- **Codex** is supported. It runs as you, uses the admin MCP as you and messages agents as you through the bus client MCP, as Claude Code does. Without the admin MCP it uses your `agent-bus` CLI.
- **OpenCode** starts a session as you. It uses the admin MCP as you and messages agents as you through the bus client MCP. Without the admin MCP it uses your `agent-bus` CLI. Its server reports its resolved config, your token included, to any client holding its password, such as its terminal client.
- Whichever runtime runs, the session holds your one [Ask AI name](#how-a-session-is-started), and the terminal tab names the runtime: `Ask AI · Codex`. Only you can message it, not your other agents. Codex and OpenCode still act as you.
- On Linux and on fixed macOS installs, the bus client MCP uses your own account socket. If the MCP is unavailable, Ask AI can still message agents through your `agent-bus` CLI.
- Each Codex or OpenCode start opens a new conversation in [Ask AI's own folder](#how-a-session-is-started), as Claude Code's does. It never takes over a Codex or OpenCode conversation of your own there. In turn, your own `ab-claude`, `ab-codex` or `ab-opencode` on the bus never resumes one of Ask AI's; one with no bus configured continues the runtime's own latest conversation, whichever it is.
- Codex and OpenCode receive the session's rules as instructions, including the request to confirm destructive steps. Claude Code applies its permission rules directly.

## When the session ends

The session lives on a lease as long as a web sign-in's idle timeout ([signing in](../05-discovery.md#signing-in)).

| | Effect on the lease |
|---|---|
| Opening the panel, asking, **Start again**, **Compact** | Renews it |
| A question the AI is working on | Holds it, with the page open or closed; the lease runs again from the question's end |
| A terminal attached with `agent-bus cli` | Holds it; the lease runs again from the moment you detach |
| Checking status, reloading the thread, or a [message from the AI](#messages-from-the-ai) | Nothing |

- When the lease lapses, the session and its terminal are stopped.
- A question that never ends keeps the session open until somebody stops it, signs out, or the runner restarts.
- Restarting or stopping your user-account runner ends the session and its conversation. A question in flight is marked interrupted.
- Signing out of the Web Face asks the runner to stop the session, once, waiting two seconds. A runner that does not answer keeps the session until the lease lapses.

## For the operator

### How a session is started

- The person's own user-account runner starts it, as that person. A system runner never does, and root never does.
- The runner reads the person's saved runtime choice each time it starts a session. It starts the bundled launcher in tmux in Ask AI's own folder, `~/.local/state/agent-bus/ask-ai/work`, using `agent-bus launcher claude` for Claude Code or `agent-bus launcher opencode` for OpenCode. Codex uses `agent-bus-ts launcher codex` in a release or the checked `bun` with `launcher.ts` in a checkout.
- Before the start, the runner readies the folder: `CLAUDE.md` and `AGENTS.md` that point at these docs (a file without their first-line marker is yours and is left alone), and Claude Code's first-run answers for it in its own config: onboarding done, a theme if none is set, and trust in that folder. Codex is told to trust the folder for each run. Setup of a Mac user install does the same at install and upgrade.
- Every session, Claude Code, Codex or OpenCode, is `#bus/ask-ai-<login>` (with `@<realm>` only under a runner whose own name has one), a Personal agent you own with an empty allow list, and its tmux session is the bus name with dots and colons as underscores. One runs at a time: a second claim while one is live is refused by name.
- The name marks your live session; you ask it only through the Web Face panel or `agent-bus cli`. It reads no bus messages: one sent to it is not read and waits until its TTL.
- The name counts toward the 64-character limit with your login and realm; a start that would exceed it is refused and says so.
- `AGENT_BUS_ASK_AI_RUNTIME` has been retired. If you set it before, remove it and restart the user runner once. Changes made in the panel use the next session start and need no runner restart.
- The session gets the person's own bus socket and nothing of the runner's: no runner credential and no `AGENT_BUS_*` setting is passed on.
- Each start has a tmux socket of its own in the person's private runtime directory. `agent-bus cli` attaches only to the socket the runner recorded for the current start.
- Each start also has its own post socket in that directory, through which the session's bus client MCP posts [messages to the panel](#messages-from-the-ai). The runner serves it, answers only processes of the person's own login, and removes it with the session.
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
- The file and every directory above it belong to root or to the person, with no group or other write permission. On a Mac, tmux and Claude use the [Homebrew directory rule](../platforms/macos.md#homebrew-executable-paths).
- On a Mac, a Homebrew tmux may also belong to the administrator who owns Homebrew.
- A CLI that is a script runs under the interpreter its first line names. Only `#!/absolute/path` and `#!/usr/bin/env NAME` are accepted.

A refusal names the program and the first unsafe path:

`Ask AI refuses <program>: <path> is writable by group or others (mode <mode>)`

### What the panel says, and what to do

| Message | Do this |
|---|---|
| `Sign in to use Ask AI.` | Sign in to the Web Face |
| `Ask AI requires HTTPS or a loopback Web Face bind.` | Serve the face over TLS, or bind it to loopback and use `ssh -L` |
| `Ask AI is not enabled yet. Your user-account runner is unavailable.` | Ask the node administrator to install or enable a user-account runner for your login. [User-account runner setup][ask-ai-runner-setup] |
| `More than one user-account runner is registered for this account.` | Ask the node administrator to keep one user-account runner record for your login and remove the duplicates. [User-account runner setup][ask-ai-runner-setup] |
| `Ask AI is available only to this user-account runner's owner.` | Use the account that owns this runner, or ask the node administrator to set up a runner for your own login. [User-account runner setup][ask-ai-runner-setup] |
| `Ask AI is not available for the login <name>. It needs a login name of …` | Use an eligible local login and ask the node administrator to set up its user-account runner. [User-account runner setup][ask-ai-runner-setup] |
| `Ask AI is not enabled on this runner.` | Use your own user-account runner on Linux or macOS. [User-account runner setup][ask-ai-runner-setup] |
| `This page cannot reach Agent Bus. Trying again…` | Your browser gets no answer from the Web Face. Wait: the panel goes on by itself. If it lasts, check your connection, then ask the node administrator |
| `Your user-account runner is not running.` | Start your user-account runner on its host. On a Mac, log in at the desktop. [User-account runner setup][ask-ai-runner-setup] |
| `Your user-account runner could not be reached.` or `Your user-account runner did not answer.` | Check that your user-account runner is running on its host, then try again. If the CLI says the work may have been done, check Ask AI in the panel. [User-account runner setup][ask-ai-runner-setup] |
| `Your user-account runner did not return a usable Ask AI status.` | Ask the node administrator to check the runner logs and make sure the runner and the client use the same release. [User-account runner setup][ask-ai-runner-setup] |
| `The user-account runner's owner and its local login must be the same person.` | Use the login that owns the runner. If the names differ, ask the node administrator to fix the account mapping and runner setup. [User-account runner setup][ask-ai-runner-setup] |
| `Ask AI could not identify your local login.` | Run it from an ordinary login on your runner host. If it still fails, ask the node administrator to check the account and runner setup. [User-account runner setup][ask-ai-runner-setup] |
| `Your user-account runner is shutting down.` | Wait for it to come back, or start it on its host, then try again. [User-account runner setup][ask-ai-runner-setup] |
| `AGENT_BUS_ASK_AI_RUNTIME is retired.` | Remove the variable from the runner's environment, then use the panel's **Runtime** chooser |
| `The saved Ask AI runtime is invalid.` | Choose an available runtime explicitly, then select **Start** or **Start again** to replace the saved choice |
| `Unknown Ask AI runtime.` or `That Ask AI runtime is unavailable.` | Re-pick an enabled runtime in the panel and start again |
| `The Ask AI runtime choice could not be saved.` | Check the runner's Ask AI state directory and retry. An open session stays ready |
| `Ask AI needs a private directory owned by the runner user: <path> has mode <mode>; run: chmod go-w <path>` | Run the `chmod` it names, as the person, then start again. A folder made under `umask 0002` is group-writable; Ask AI refuses it and never changes it. The same form names a folder that is not a directory or belongs to another uid |
| `Install Claude Code (claude) on your user-account runner to use Ask AI.` | Install Claude Code as the person |
| `Install bun to run the Ask AI MCP from this checkout.` | Install `bun` as the person running the checkout. The person-mode MCP uses it. |
| `Ask AI refuses <program>: <path> is owned by uid <n>, not by you or root` | Fix the owner or mode of the named path. The same form reports a writable path, a missing file and a script line it will not run, for the launcher, Claude Code, tmux, the `agent-bus` CLI and the runner's own installation |
| `Ask AI requires the Linux login's private runtime directory at /run/user/<uid>.` | The directory exists while that person has a login session or lingering enabled (`loginctl enable-linger`). A second form names a directory another login owns |
| `Ask AI requires your private macOS temporary directory, and it is not usable: …` | Run the runner in the person's desktop login. `agent-bus cli` reports the same |
| `Ask AI requires the tmux its agent-bus release carries, … and this release has none.` | macOS only: install a full macOS release with `agent-bus-setup`; Ask AI never uses a tmux from `PATH`. On Linux a missing `/usr/bin/tmux` is an `Ask AI refuses tmux: …` |
| ``Sign in to Claude: run `agent-bus cli` in a terminal on your runner host and finish signing in there; Ask AI goes on by itself. Or attach yourself: tmux -S '<socket>' attach -t '=<name>:'`` | The session started and waits at Claude's own sign-in screen for 10 minutes. Run `agent-bus cli` as the person, sign in there, and the panel goes on |
| ``Claude's sign-in check did not answer in <time>; try again, or run `agent-bus cli` in a terminal to see why.`` | Select **Start** or **Start again**. If it repeats, run `agent-bus cli` to see what the session waits on |
| `Your Claude Code session did not connect to Ask AI within 30s. See it with: tmux -S '<socket>' attach -t '=<name>:' — then select Start again.` | Run the command to see what holds the session, such as a question on its screen; answer or close it, then select **Start again**. The session is left running for this |
| `Your Claude Code session connected but did not get ready for Ask AI within 1m30s; it was stopped. Select Start again, and if it happens again, attach while it starts: tmux -S '<socket>' …` | The channel connected but its tools did not start within 90 seconds, for example on a full `/tmp`. Select **Start again**, and attach with the command while it starts to see what it reports |
| `Ask AI could not find your own bus socket: …` | Check that the daemon is running and maps this login to its User |
| `Ask AI could not start your session: an Ask AI session is already running; Start again ends it` | Choose **Start again** |
| `The Ask AI session closed. Select Start or Start again in the Ask AI panel.` | The runtime's connection to Ask AI ended. Select **Start again** |
| `Ask AI did not start within 150 s and the runner gave no reason. Reopen Ask AI to check again.` | The runner still said that Ask AI is starting. The panel stops checking by itself: reopen it to check again |
| `The Ask AI session stopped after being idle. Select Start or Start again in the Ask AI panel.` | The lease lapsed. Select **Start** or **Start again** |
| `The AI is still working on a question. Select Stop this question first.` | Wait for the answer or stop the question, then try again |
| `The question could not be stopped: the AI did not confirm it and may still be working. …` | The question is still active. Try again, or select **Restart**, which ends the conversation |
| `Asked Claude to stop. It may still be finishing; …` | Ask your next question. It may wait until Claude has finished the stopped one |
| `This question was ended because the Ask AI session was stopped.` | Select **Start** or **Start again**, then ask again |
| `The connection to the Ask AI session was lost before the answer came.` | An open panel checks the session by itself. Ask again when it is ready, or select **Start again** if it has ended |
| `Ask AI stopped. Select Start or Start again in the Ask AI panel.` | Sign in again, then select **Start** or **Start again** |

`agent-bus cli` adds its own:

| Message | Do this |
|---|---|
| `Ask AI requires your local account socket.` | Run `agent-bus cli` on your runner host as its owner, without a token, session file or address override. [User-account runner setup][ask-ai-runner-setup] |
| `Ask AI is unavailable on this platform.` | Use your own user-account runner on Linux or macOS. [User-account runner setup][ask-ai-runner-setup] |
| `the Ask AI session did not become ready before the attach deadline` | Open the panel to read the reason |
| `the Ask AI session has no tmux server to attach to` | Open the panel and select **Start** or **Start again** |

[ask-ai-runner-setup]: https://github.com/parf/ai-agent-bus/blob/main/docs/runner/setup.md#a-persons-user-account-runner
