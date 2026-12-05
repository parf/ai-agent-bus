# User install

📌 **TL;DR:** Install and run agent-bus from a release archive entirely inside the user's home folder, with no `sudo` at any step, on macOS and Linux. It targets company developers whose laptops deny root. It is a second setup mode beside the root install, not a replacement. Release placement is open: [Q466](QUESTIONS.md#open-questions).

## Why

| | |
|---|---|
| Who | developers on managed company Macs and Linux boxes: no admin rights, no `sudo`, often no Homebrew |
| Problem | today's install writes `/usr/local/bin`, a LaunchDaemon or system unit and service accounts; every step needs root |
| Source | Asya, 2026-12-04, forwarded by the owner: "most real company developers have root closed and no root rights" |
| Confirmed | per-user background services install without root: LaunchAgents in `~/Library/LaunchAgents`, `systemd --user` units in `~/.config/systemd/user` (Asya checked, 2026-12-04) |

## Scope

| Part | Shape |
|---|---|
| Mode | `setup --user`, chosen explicitly or offered when setup finds no root |
| Files | release unpacked to `~/.local/lib/agent-bus/releases/<version>`, a `current` link, program links in `~/.local/bin` |
| Data | `~/Library/Application Support/agent-bus` on macOS, `~/.local/state/agent-bus` on Linux; owner-only permissions |
| Service | a LaunchAgent on macOS, a `systemd --user` unit on Linux; an on-demand start when device management blocks both |
| Network | a private socket in the user's own directory; the web face on loopback, a port above 1024 |
| Runner, faces | run as the user; Ask AI keeps full user access ([Q463](../../R1.1/resolved.md#Q463) settled "local, trusted") |
| Upgrade, recover | the existing release flow, confined to `~`: switch `current`, restart the user service, roll back on failure |
| Dependencies | none installed system-wide: no Homebrew, no root-owned Node; the release carries what it needs |
| Terminals | kitty from its official per-user installer (`~/Applications/kitty.app`); tmux bundled in the release (static build); a tmux or kitty already on `PATH` is used as is |
| Gatekeeper | either notarized release archives or setup clearing the quarantine attribute on its own unpacked files: [Q467](QUESTIONS.md#open-questions) |
| Uninstall | removes the service, links and release tree; data only when asked |

## Trade-offs

| Limit | Why it is acceptable |
|---|---|
| One user per install | the target is a personal laptop |
| Stops at logout (macOS LaunchAgent; Linux unless lingering is allowed) | agents serve the logged-in developer |
| Much of the root mode's security is off: no service accounts, no privilege split between daemon, faces and runner, no root-owned binaries or protected data | accepted by the owner, 2026-12-04: the install trusts its one user, as a personal tool does |
| No separation between the daemon's data and the user's other processes | the user already owns everything the bus touches; the root mode remains for shared hosts |
| Moving to root mode later | a separate, explicit migration step ([FUTURE](FUTURE.md#follow-up)) |

## Work

Slices and acceptance: [TODO](TODO.md#slices). Choices: [QUESTIONS](QUESTIONS.md#open-questions). Decisions: [DECISIONS](DECISIONS.md#decisions).
