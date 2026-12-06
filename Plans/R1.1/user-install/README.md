# User install

📌 **TL;DR:** Install and run agent-bus from a release archive entirely inside the user's home folder, with no `sudo` at any step, on macOS only for now; Linux is [follow-up](FUTURE.md#follow-up). It targets company developers whose laptops deny root. It is a second setup mode beside the root install, not a replacement. It ships in R1.1 ([UID.5](DECISIONS.md#decisions)).

## Why

| | |
|---|---|
| Who | developers on managed company Macs: no admin rights, no `sudo`, often no Homebrew |
| Problem | today's install writes `/usr/local/bin`, a LaunchDaemon or system unit and service accounts; every step needs root |
| Source | Asya, 2026-12-04, forwarded by the owner: "most real company developers have root closed and no root rights" |
| Confirmed | per-user background services install without root: LaunchAgents in `~/Library/LaunchAgents` (Asya checked, 2026-12-04) |

## Scope

| Part | Shape |
|---|---|
| Mode | `setup --user-install`, chosen explicitly; without root and without it, setup stops and names it |
| Files | release unpacked to `~/.local/lib/agent-bus/releases/<version>`, a `current` link, program links in `~/.local/bin` |
| Data | `~/Library/Application Support/agent-bus`; owner-only permissions |
| Service | a LaunchAgent; `setup --user-install start` when no GUI session or device management blocks it |
| Network | a private socket in the user's own directory; the daemon on `127.0.0.1:6768` by default, beside a root install's 6767; the web face on loopback, a port above 1024 |
| Runner, faces | run as the user; Ask AI keeps full user access ([Q463](../resolved.md#Q463) settled "local, trusted") |
| Upgrade, recover | the existing release flow, confined to `~`: switch `current`, restart the user service, roll back on failure |
| Dependencies | none installed system-wide: no Homebrew, no root-owned Node; the release carries what it needs |
| Terminals | a tmux or kitty already on `PATH` (or kitty.app in an Applications folder) is used as is; else tmux bundled in the release (static universal build, `tools/tmux`, linked into `~/.local/bin`) and kitty from its pinned `.dmg`, hash- and signature-checked, copied to `~/Applications`; never its install script ([UID.10](DECISIONS.md#decisions)) |
| Gatekeeper | setup clears the quarantine attribute on its own unpacked files; notarization comes before public distribution ([UID.6](DECISIONS.md#decisions)) |
| Uninstall | removes the service, links and release tree; data only when asked |

## Trade-offs

| Limit | Why it is acceptable |
|---|---|
| One user per install | the target is a personal laptop |
| Stops at logout (a LaunchAgent lives in the login session) | agents serve the logged-in developer |
| Much of the root mode's security is off: no service accounts, no privilege split between daemon, faces and runner, no root-owned binaries or protected data | accepted by the owner, 2026-12-04: the install trusts its one user, as a personal tool does |
| No separation between the daemon's data and the user's other processes | the user already owns everything the bus touches; the root mode remains for shared hosts |
| Moving to root mode later | a separate, explicit migration step ([FUTURE](FUTURE.md#follow-up)) |

## Work

T-89 is live on the [owner's Mac](TODO.md#owners-mac). The tagged archive build and UI.6 run on a non-admin account are on the [R1.1 release checklist](../TODO.md#r11-release-step). [Slices](TODO.md#slices) · [Decisions](DECISIONS.md#decisions).
