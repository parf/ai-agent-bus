# R1.1 resolved questions

📌 **TL;DR:** R1.1 answers with their original questions, choices and threads.
The linked rules are in [decisions](DECISIONS.md#recorded-decisions).

## Resolved questions

### Ask AI on macOS

<a id="Q432"></a>

- ✅ Q432 How a Mac person's runner starts
  - Context: setup has no person's runner on macOS. On Linux it is a systemd user unit with linger. On macOS, Claude keeps its login in the Keychain, which is locked in an SSH session; Claude then writes the login to a file in the profile ([the login](ai-setup.md#how-the-session-starts))
  - Settled by: the owner
  - (x) A launchd agent in the person's desktop login: it runs only while they are logged in to the Mac, and the login stays in the Keychain 🌟
  - ( ) A launchd job running as the person from boot, as linger does on Linux: the dedicated login is a 0600 file in the profile ⭐
  > 💡👾 The desktop login: Ask AI is used at the desk, and the Keychain keeps the login encrypted instead of in a file.

<a id="Q433"></a>

- ✅ Q433 Which terminal the Mac session runs in
  - Context: the session and `agent-bus cli` use tmux, taken only from `/usr/bin` or `/bin`, and macOS ships none. It ships screen 4.00.03, which T-71 drove: it needs `-p 0` for a session never attached, and a hardcopy keeps one byte per cell
  - Settled by: the owner
  - ( ) Require tmux: without it, the runner and CLI refuse by name with an install hint, as a runner backup on macOS refuses without `age`. A tmux not owned by root or the person, or writable by group or others, is refused 🌟
  - ( ) Use the system's screen: nothing to install, but a second terminal path for attach, compact and the attached check ⭐
  > 💡👾 Require tmux: one terminal path on both systems, and T-71 showed what screen 4.00.03 costs.
  >
  > 💬👾 Settled previously in [RD198](DECISIONS.md#recorded-decisions).

<a id="Q434"></a>

- ✅ Q434 How the Mac session gets past Claude's folder trust prompt
  - Context: the Mac session starts in a real directory on the person's disk. T-71 found that the dialog lists "No, exit" first and focused, so a blind Enter exits. The runner sends it no key
  - Settled by: the owner
  - ( ) The person answers it once, attached through `agent-bus cli`; until then the panel and CLI say so 🌟
  - (x) The runner records trust for the dedicated working directory in the dedicated profile before launch ⭐
  > 💡👾 The person answers: the runner never edits Claude's own state file, which also holds the login account.

<a id="Q435"></a>

- ✅ Q435 Where the Mac's Ask AI panel comes from
  - Context: the reduced macOS setup has no web job ([macOS daemon](../../docs/platforms/macos.md#the-daemon)). RD194 asks for the warning in the panel and in the CLI
  - Settled by: the owner
  - ( ) S5 ships `agent-bus cli` with the warning; the panel follows when the web job comes to macOS, as its own item 🌟
  - ( ) S5 also adds the web job to the reduced macOS setup ⭐
  > 💡👾 CLI first: S5 stays about the session. The web job needs its own account and launchd job, which the reduced setup left out until asked.
  >
  > 💬 remove warning
  >
  > 💬👾 Owner via #ab-lead1, 2026-12-03 12:20: S5 ships the CLI only, with no unconfined warning. The macOS panel becomes MACP1, the main goal for [R1.1.1](README.md#r111).

### Desktop and headless setup

<a id="Q436"></a>

- ✅ Q436 How does setup choose a desktop or headless install?
  - Context: the installer distinguishes full and client editions and OSes (`install.sh:113–145`). Setup distinguishes Linux and macOS and the runner modes (`src/cmd/agent-bus-setup/main.go:102–149`). Neither defines a desktop layout for [T-74](TODO.md#t-74-desktop-and-headless-setup)
  - Settled by: the owner
  - ( ) Ask for an explicit desktop or headless choice. Use headless when the installer receives no choice 🌟
  - (x) Use desktop when the installing account has an active graphical login. Use headless otherwise and allow an explicit override ⭐
  > 💡👾 Choose explicitly so the intended layout stays the same when the person installs over SSH or through sudo.

### Admin MCP

<a id="Q437"></a>

- ✅ Q437 How the admin MCP's skills reach a client
  - Context: the owner named five skills ([scope](admin-mcp.md#scope)). The `agent-bus` Claude Code plugin already ships skills such as `agent-bus:send`. An MCP server can also offer prompts, which reach any client that shows them, with no plugin installed
  - Settled by: the owner
  - (x) Both, from one `SKILL.md` source each: the plugin ships them as skills and the server offers them as prompts 🌟
  - ( ) Server prompts only ⭐
  - ( ) Plugin skills only
  > 💡👾 Both, from one source: a plugin reaches the clients that load skills, prompts reach the rest, and one source keeps them the same.

<a id="Q438"></a>

- ✅ Q438 Whether the admin MCP adds a right or gate of its own
  - Context: the Web Face acts with the visitor's session and has no authority of its own ([the web face](../../docs/08-processes.md#the-web-face)). `#ab-ceo` recommends the same here
  - Settled by: the owner
  - (x) Exactly the caller's daemon ACL, with no admin role and no gate of its own 🌟
  - ( ) The caller's ACL, and only members of a named group may connect ⭐
  > 💡👾 The caller's ACL alone: a second gate is a second implementation of the access rules, and the daemon already refuses what the caller may not do.

<a id="Q439"></a>

- ✅ Q439 Where the admin MCP listens, and with what TLS
  - Context: the front on the Web Face's port only tells TLS from plain HTTP and pipes TLS to the face ([the web face](../../docs/08-processes.md#the-web-face)). Routing a path to a second process would need the front to parse HTTP. A client sends the bus token on every request
  - Settled by: the owner
  - (x) Its own port, on loopback by default. Any other address requires TLS with the node's certificate, as the Web Face uses 🌟
  - ( ) A path on the Web Face's port, behind its TLS front ⭐
  > 💡👾 Its own port: the front stays a sniffer, each process keeps its own walls, and loopback keeps the token off the network until TLS is on.

<a id="Q440"></a>

- ✅ Q440 How far parity with the Web Face reaches
  - Context: the owner set parity with the Web Face and a starting scope ([scope](admin-mcp.md#scope)). The Web Face also has key-value, lock, schedule and bigfile pages, and the [MCP face](../../src/mcp/README.md#tools) already gives agent sessions tools for these
  - Settled by: the owner
  - (x) Every Web Face admin action on records, people, runners and mounts, with the reads behind them. Key-value, locks, schedules and bigfiles stay with the MCP face 🌟
  - ( ) Every Web Face page, those four included ⭐
  - ( ) The starting scope only, the rest later
  > 💡👾 Admin actions only: the other four already have tools, and a second copy adds drift without a new use.

<a id="Q441"></a>

- ✅ Q441 What the shared capability list is checked against
  - Context: the owner asked for one list kept in step with the core API, with a check and a mutant ([drift](admin-mcp.md#how-drift-is-caught)). Tests already pin the daemon's route table and the CLI's command table to code. Runner verbs travel as messages, so the route table does not see them
  - Settled by: the owner
  - (x) All three: the route table, the CLI command table and the runner's verbs 🌟
  - ( ) The route table alone ⭐
  - ( ) A list generated from the Go code at build time
  > 💡👾 All three, checked: two inventories are already under test, runner verbs are admin actions the route table cannot see, and a generator adds a build step to both faces.

<a id="Q442"></a>

- ✅ Q442 Whether a Secret value or a token passes through the admin MCP
  - Context: every tool argument and answer lands in the AI client's transcript, which the client's provider stores. The Web Face never shows a stored Secret and issues no token; it names `agent-bus token --rotate`. The starting scope has Secret, tokens and mounts, and a mount's token is a Secret
  - Settled by: the owner
  - ( ) Neither passes. Tools say whether a Secret is set and remove a credential as the Web Face does. For a new value, the skill names the Web Face page or the CLI command 🌟
  - ( ) Tools accept a Secret value and issue tokens, with a warning that the value passes through the client's provider ⭐
  > 💡👾 Neither passes: once a key is in a chat transcript, it cannot be taken back.
  >
  > 💬 allow to pass, no warnings

<a id="Q443"></a>

- ✅ Q443 What the CLI fallback means in a confined Ask AI session
  - Context: the owner wants Ask AI to prefer the admin MCP, with the CLI as a fallback ([Ask AI uses it](admin-mcp.md#ask-ai-uses-it)). On Linux the session is confined and holds no bus credential, so a CLI inside it has nothing to call with. On macOS the session runs unconfined (RD194)
  - Settled by: the owner
  - ( ) The session shows the CLI command for the person to run and runs none itself 🌟
  - (x) Where the session is unconfined, on macOS, it also runs the CLI ⭐
  > 💡👾 Show the command: then every change, on every platform, passes through the S3.1 click or the person's own hand.

<a id="Q464"></a>

- ✅ Q464 Whether `setup --upgrade` refuses a bundle older than the installed one
  - Context: Linux `--upgrade` refuses only the same release today, so an older bundle is selected like a newer one. The older daemon then opens a database the newer one has written; the design read found no daemon check that refuses such a database. The [Mac upgrade design](macos.md#mac-setup-upgrade) needs the rule before its refusal table is final
  - Settled by: the owner
  - (x) Refuse an older version on macOS and Linux alike; the way back is the rollback, which restores the state that release wrote 🌟
  - ( ) Refuse it on macOS only, and leave Linux as it is
  - ( ) Accept it on both, as Linux does today
  > 💡👾 Refuse on both: one rule for one flag, and an older daemon on newer state is the case the rollback snapshot exists to avoid. It changes Linux behaviour, which is why the owner settles it.
  > 💬 👤parf (2026-12-04, in this file) checked: refuse an older version on macOS and Linux alike

### MACP1 web panel

<a id="Q461"></a>

- ✅ Q461 Which accounts run the Mac's Web Face and admin MCP?
  - Context: both are system LaunchDaemons. Each serves the caller's bus identity, and the person's runtime stays in the [desktop runner](macos.md#risks-and-boundaries).
  - (x) Give the two jobs one dedicated non-login account, as on Linux 🌟
  - ( ) Give the jobs distinct non-login accounts so each has a separate UID ⭐
  > 💡👾 Use one service account with separate launchd jobs and checked endpoints. Both access only the shared daemon socket and their own runtime files.
  > 💬 👤parf (2026-12-04, in this file) checked: one dedicated non-login account, as on Linux

<a id="Q462"></a>

- ✅ Q462 What does a local browser use to reach the Mac's Web Face?
  - Context: MACP1 binds only loopback in either case. This choice is for the browser. The admin MCP bearer has its own [listener check](macos.md#risks-and-boundaries).
  - (x) Use local HTTP by default and offer HTTPS through setup 🌟
  - ( ) Require HTTPS, with certificate trust established before setup reports the panel ready ⭐
  > 💡👾 Start with local HTTP. The existing panel accepts loopback and a fresh install works without browser certificate enrollment.
  > 💬 👤parf (2026-12-04, in this file) checked: local HTTP by default, HTTPS offered through setup

<a id="Q463"></a>

- ✅ Q463 How does Ask AI trust the Mac's admin MCP before sending a bearer?
  - Context: Darwin has no Linux listener table. A one-time port check cannot authenticate a connection made after that check. See [Wrong local listener](macos.md#risks-and-boundaries).
  - ( ) Require a verified local job and a setup-pinned TLS identity on the admin connection. Keep CLI fallback until both checks pass 🌟
  - ( ) Use a credential-checked local transport instead, if all supported runtimes can use it through the existing admin MCP entry point ⭐
  > 💡👾 Verify the managed job and authenticate the endpoint at connection time. This keeps the existing HTTP MCP clients and prevents a replacement listener from receiving the bearer. Prove pinning in each runtime before enabling its Mac admin MCP.
  >
  > 💬 👤parf (2026-12-04, in this file) "its all local - we do trust"
  > 💬👾 → No connection-time verification: Ask AI trusts the loopback admin MCP as it does on Linux; no pinned TLS identity or job check.

<a id="Q449"></a>

- ✅ Q449 What protects the person's Claude or Codex profile in an Ask AI session
  - Context: the session is the person's own CLI with their full access. Their hooks, plugins, MCP servers and settings load into it, and it can write to them. Flags were read from `claude --help` (2.1.335) and `codex --help` (0.173.0) on this host
  - Settled by: the owner
  - (x) Full user access as is: the person's profile loads and is writable. Cost to "configure stuff": none. Nothing protects the profile 🌟
  - ( ) Launch flags that skip the person's customizations: Claude `--safe-mode`. It also disables the agent-bus channel plugin that Ask AI's bridge rides on (Claude 2.1.335, tested in a scratch profile), so it breaks Ask AI unless the channel can be passed another way (unverified). Codex has no such flag
  - ( ) The person's profile read-only with a throwaway overlay, login still shared. Cost: keeps Bubblewrap for the profile on Linux, the session cannot change Claude's own settings, and macOS has no equivalent
  > 💡👾 As is. The session has the person's uid, so it can also write `~/.bashrc` or a crontab; guarding only the Claude profile buys little, and each guard costs some of the access the owner asked for. Caveats on the flag option: `--safe-mode` also disables installed plugins, and the bus channel is one, so it needs a check that the channel still loads; `--bare` is ruled out because it never reads OAuth or the Keychain, which breaks the existing-login rule; `--restricted` removes Bash; Codex offers only `-c key=value` overrides and `--profile`, with no switch for hooks or plugins in its help.
  >
  > 💬 we need FULL access - it is needed for setup tasks; this is admin shell / session -thats intended
  > 💬👾 → Full user access as is: the person's profile loads and stays writable, nothing guards it; Ask AI is the person's admin shell (RD235).
