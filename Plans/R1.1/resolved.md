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
  >
  > Revised 2026-12-06 by RD241: the owner asked why a downgrade is refused; `setup --upgrade` now accepts an older archive, and the daemon's state-format check is its limit.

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

### Owner items, 2026-12-06

Gathered by #ab-ceo; the owner answered in this file on 2026-12-06.

#### Team and host

<a id="Q470"></a>

- ✅ Q470 What restarts the AB-DVP team windows after a host reboot?
  - Context: after the 11-03 power-off nothing relaunched the team for about 2.6 days, and nothing said it was down ([J107](../issues/2026-11/2026-11-05.md)). The team starts only when someone asks `#tmux-sessions/ab-dvp`; the watchdog lives inside a launcher, so it cannot see a session that does not exist
  - ( ) A parf user systemd unit with linger that runs `start-agents.sh` at boot, after the daemon 🌟
  - ( ) A boot schedule on the user runner that asks `#tmux-sessions/ab-dvp` to start every window ⭐
  - ( ) Keep it manual; `#ab-ceo` starts the team when the owner returns
  > 💡👾 The user unit: it is the one start that does not depend on the bus already being healthy, and it is a single host change.
  >
  > 💬 me personally with start-agents script (only when needed)
  > 💬👾 → Manual: the owner starts the team with `start-agents.sh` when needed; no boot unit. J107 closes

<a id="Q471"></a>

- ✅ Q471 Should `#ab-dir` and the two leads become maintainers of `smoke-gate@parf.us`?
  - Context: the record is parf's, so only parf and `#ab-gate` (which runs as parf) can clear a stuck gate lock today. A stuck lock stops every landing until the owner is back
  - (x) Add `#ab-dir`, `#ab-lead1` and `#ab-lead2` as maintainers; `#ab-ceo` runs the config change 🌟
  - ( ) Add `#ab-dir` only ⭐
  - ( ) Keep parf only
  > 💡👾 Director and leads: a lock released by a maintainer is visible on the record, and the lock rule (wait on a hold you did not take) stays as it is.
  > 💬👾 → `#ab-dir`, `#ab-lead1` and `#ab-lead2` added to the maintainers of `smoke-gate@parf.us` by #ab-ceo, 2026-12-06 16:08

<a id="Q472"></a>

- ✅ Q472 Should the team windows run as their own OS user instead of parf?
  - Context: every team window runs as parf, with parf's files, keys and owner CLI within reach. A separate user would confine them, but each Claude account login, the checkout and the gate would need to move with it
  - (x) Not now; revisit after the R1.1 release 🌟
  - ( ) Plan it now as an R1.2 task ⭐
  > 💡👾 Not now: it is a large move during a release, and nothing has gone wrong that it would have stopped.
  >
  > 💬 NO, i need all them to be able to read all files and communicate
  > 💬👾 → No: the team windows stay on parf, since every window must read all files and talk to the others

<a id="Q402"></a>

- ✅ Q402 Should `git-install.sh` refresh the bundled agents a person's user runner runs (J128)
  - Context: a deploy restarts each person's user runner, but its package copies in `~/.local/share/agent-bus/agent.d` stay as installed, so `tmux-sessions` ran the 2026-10-29 code after the 1.0.54 deploy ([J128](../issues/2026-11/2026-11-07.md#deploy)). Refreshing them writes code into another account's home
  - ( ) Re-install only the pack packages it can identify (they carry `support/agents/VERSION`), from the same build, as that person through `setpriv` like the runner refresh, with an opt-out flag; a person's own agents are never touched 🌟
  - ( ) Warn only: name each stale pack package and print the command that refreshes it ⭐
  > 💡👾 Re-install the pack packages: the runner is already restarted on new code, so a pack agent left on old code is the worse surprise.
  >
  > 💬 yes
  > 💬👾 → Yes: `git-install.sh` re-installs the pack packages a person's user runner runs, as that person, with an opt-out flag; a person's own agents are untouched (RD238)

#### Agents and faces

<a id="Q465"></a>

- ✅ Q465 What happens to an Agent's credentials when its Owner changes?
  - Context: Q129 kept the Agent online by retaining its tokens. A former Owner who has a live token can still act as the transferred Agent under the new Owner's ACLs. [J192 design note](../issues/done/2026-12/2026-12-04.md#j192) · [Q129 decision archive](../done/decisions-register-before-doc-cleanup.md#access-and-credentials)
  - ( ) Revoke the Agent's tokens and sessions when the transfer commits. The new Owner issues a replacement and provisions their runner. If the record is the runner itself, its bus control and inbox go offline until a correctly owned runner starts with a new token. 🌟
  - ( ) Hard-rotate at transfer. Invalidate the old tokens and sessions and create a replacement immediately, available only through the normal credential authority after transfer. The running process still needs re-provisioning, so service pauses until it picks up the replacement. ⭐
  - ( ) Require the recipient's consent and keep the tokens. No credential needs to be re-provisioned and authentication continues. Runner ownership checks can still stop service on restart or reload. After consent, existing holders can still act as the transferred Agent.
  > 💡👾 Revoke on transfer and plan a short service interruption. The recipient can issue when ready, and the handoff has a clear point after which old credentials stop working.
  >
  > 💬 keep them; do not change anything
  > owner - is just who can control over it
  > changing them can break existing setups
  > 💬👾 → Keep the tokens and change nothing: Q129 stands, and a transfer leaves the Agent's credentials as they are (RD237). J192 closes

<a id="Q425"></a>

- ✅ Q425 What should the MCP face do about revision 2026-07-28 after the T-72 client test
  - T-72 (2026-12-02) tested the clients our windows run against a 2026-07-28-only server. Claude Code 2.1.334 does not register a channel that negotiates 2026-07-28, so bus push to Claude stops. Codex 0.172.0 sends only a 2025 `initialize` and gets no tools. OpenCode 2.2.7 works only with the revision pinned in its config. The v2 SDK serves both eras from one server, choosing per connection. Owning task: [K.37](../R1.2/TODO.md#mcp-latest-revision).
  - ( ) Stay on the current SDK and revisions, and recheck the clients on each release. 🌟
  - ( ) Move the face to the v2 SDK in dual-era mode now, so new-era clients get 2026-07-28 and Claude and Codex keep the 2025 handshake. ⭐
  - ( ) Serve only 2026-07-28, as K.37 says. Claude push and Codex tools break.
  > 💡👾 Stay until Claude delivers channels on 2026-07-28 and Codex speaks it; nothing a user does today needs the new revision.
  >
  > 💬 wait until claude and codex support it; SO JUST WAIT
  > 💬👾 → Wait: the face stays on the current SDK and revisions until Claude and Codex support 2026-07-28 (RD239)

#### T-76 server install

The fixed-release install on the `agent-bus` server (AlmaLinux 10.3), with the web face and mdhouse `2.3.4`.

<a id="Q444"></a>

- ✅ Q444 What realm should the new node use?
  - (x) Use `agent-bus`, the server's hostname. Keep `parf` as the local Owner. 🌟
  - ( ) Use a DNS-qualified realm. Supply its exact name before setup. ⭐
  > 💡👾 Use `agent-bus` for this fresh, local node. The realm can name the bus while SSH provides access.
  > 💬👾 → `agent-bus`, the hostname; parf stays the local Owner

<a id="Q445"></a>

- ✅ Q445 How should people reach the Web Face?
  - (x) Bind to `127.0.0.1:6780` and use SSH local forwarding. Keep public DNS and TLS changes for a later decision. 🌟
  - ( ) Publish it over HTTPS. Supply the DNS name, certificate or TLS-termination plan, and allowed client networks before setup. ⭐
  > 💡👾 Use the authenticated SSH connection for now. The host already listens on TCP 80, and this choice requires no changes to that listener.
  > 💬👾 → `127.0.0.1:6780` through SSH forwarding

<a id="Q446"></a>

- ✅ Q446 Which new ports may this install expose?
  - (x) Keep daemon TCP `6767` and web TCP `6780` on IPv4 loopback. Add no inbound firewall openings. Bind mdhouse to `127.0.0.1:7777`. 🌟
  - ( ) Open a specific service to a specific network. Name the service, allowed source range and port before any listener or firewall change. ⭐
  > 💡👾 Open no new inbound ports. TCP 22 and 80 are already listening. The probe found no listeners on 6767, 6780 or 7777.
  > 💬👾 → No new inbound ports; daemon, web and mdhouse on loopback

<a id="Q447"></a>

- ✅ Q447 Which directory should mdhouse serve?
  - ( ) Create `$HOME/notes` as parf for this install. 🌟
  - ( ) Serve an existing directory. Supply its exact path and confirm that parf should be able to edit it. ⭐
  > 💡👾 Start with `$HOME/notes`, a dedicated directory with permissions limited to parf.
  >
  > 💬 $HOME/mdhouse
  > The standard directory for mdhouse projects is ~/mdhouse/<project>. mdhouse also supports projects elsewhere.
  > 💬👾 → `$HOME/mdhouse`

<a id="Q448"></a>

- ✅ Q448 Who may use mdhouse on this multi-account host?
  - ( ) Keep Personal mode with no mdhouse logins only if parf is the sole interactive account. Recheck before starting the service and stop if that condition is false.
  - ( ) Configure mdhouse logins before starting its listener or service, following mdhouse's access guide. 🌟
  > 💡👾 Configure logins first. The probe found root, hb, dev, parf and gitapi with interactive shells. wheel contains parf and dev. The sudoers.d directory was inaccessible to the login, so the probe cannot enumerate its grants.
  >
  > 💬 anyone who can access localhost. 127.0.0.1
  > 💬👾 → Anyone who can reach 127.0.0.1: Personal mode with no mdhouse logins
