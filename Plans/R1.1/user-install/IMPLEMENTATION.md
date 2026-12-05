# User install: implementation

📌 **TL;DR:** Team 1 builds UI.1, UI.2, UI.2b, UI.4 and UI.5 inside `src/cmd/agent-bus-setup`; team 2 builds UI.3 in one file of its own there. User mode reuses the darwin install and upgrade code through layout fields, so the root checks are simply not called. UI.6 is the owner's acceptance on a real Mac.

## Order

UI.1 → (UI.4 ∥ UI.2) → UI.5 → UI.2b → UI.6 (owner, on the Mac). UI.3 runs in parallel (team 2).

## Approach

| Slice | Approach |
|---|---|
| UI.1 refactor | `darwinLayout` gains root, bin, launchd domain, lock path, a `parentCheck` func and an owner mode (role account or self); the release root and bin folder become layout fields, which the root layout reads from today's install-root and bin variables; the layout is passed into the bundle install. The root layout keeps today's values and checks; its tests stay unchanged. A commit of its own |
| UI.1 user mode | `setup --user-install`: releases under `~/.local/lib/agent-bus`, links in `~/.local/bin`, data in `~/Library/Application Support/agent-bus`, the socket at a short path in `~/.local/state/agent-bus` (macOS limits a socket path to 104 bytes; longer refuses by name), owner self, domain `gui/<uid>`. No account creation, no `sudo`, no root-chain or ACL checks: they are not called. Without root and without `--user-install`, setup stops and names `--user-install` (UID.8) |
| Outside `~` | `insideHome`: the cleaned path and the resolved existing parent must lie under the home folder. It is the user layout's `parentCheck` and also guards the package and TLS writers |
| UI.2 | a LaunchAgent in `~/Library/LaunchAgents`, bootstrapped in `gui/<uid>`. Without a GUI login (an ssh run), setup writes the plist, says so and names `setup --user-install start`; the install does not fail. The fallback is that explicit verb; starting the daemon on demand from the CLI is [follow-up](FUTURE.md#follow-up) |
| UI.2b | The person’s runner and Web Face use LaunchAgents in the daemon’s GUI domain. The face listens on `127.0.0.1:6781` and uses the user install’s shared socket. The runner provisions its own credential through the login’s account socket. Ask AI uses that same account socket for its client and CLI |
| UI.4 | setup copies bytes into new files under `releases/`, so the source's quarantine attribute stays on the source. The first run of setup uses the download steps below |
| UI.5 | the upgrade journal, lock, `current` selector and launchd domain become layout fields; upgrade, switch, rollback and `--recover` run unchanged against the user layout. The per-user runner list for a system install does not apply. The user install stops its own jobs before the state snapshot and starts them after the selected daemon is healthy |
| UI.3 hook | `resolveTerminalTools()` in one team-2 file in the setup package; the user flow calls it after the database exists, with `~/.local/bin` and the `current` selector, so the tmux link survives an upgrade and uninstall removes it. A kitty it cannot install is a warning on stderr; only its error (no tmux, a write fault) fails the install. Setup accepts `tools/tmux` as an optional release artifact |

If the daemon was started without a GUI session, run `agent-bus-setup --user-install start` after logging in. Setup hands the recorded detached daemon over to its LaunchAgent. New user jobs wait 60 seconds between launch attempts while the detached daemon still holds the port.

## First run on macOS

For the UI.6 user-install check, download the release archive with `curl` and verify its SHA-256 before unpacking. If a browser download has left the unpacked release quarantined and macOS blocks setup, run `xattr -dr com.apple.quarantine <dir>` on that verified unpacked release directory before starting `agent-bus-setup --user-install`.

## Proof

| Slice | Off-Mac test | Mutant |
|---|---|---|
| UI.1 | the user flow with a fake home under `tmp/`, fake `launchctl` and a recording writer: every created path is inside the home; nothing outside it changes | the bin folder at `/usr/local/bin` must fail |
| UI.2 | fake `launchctl`: bootstrap, and exit 125 without a GUI login writes the plist and succeeds | — |
| UI.4 | the Linux fixture gives each source file a `user.com.apple.quarantine` attribute. The installed copies lack it and the sources keep it. UI.6 runs the Darwin variant with `com.apple.quarantine` and checks first launch | copy the source attributes into the release; the fixture must fail |
| UI.5 | upgrade, forced failure, rollback and `--recover` against a fake home | the rollback selector |
| UI.3 wiring | the user flow with team 2's fake terminal host, offline, and a bundle carrying `tools/tmux`: the link goes through `current`, the kitty warning is printed, uninstall removes the link, and a tmux it cannot link fails the install. UI.6 checks `which tmux` and the kitty step on the Mac | the hook a no-op, its error dropped, the resolved release folder, the warning discarded; dropping `tools/tmux` from the bundle allowlist |

Light tests only: focused named tests, mutants where listed, and `--fast` on setup. No release archives and no Mac before UI.6.

## Who

| Slice | Writer | Readers |
|---|---|---|
| UI.1 | `#ab-w1b` | `#ab-qa1`, `#ab-w1c` (refactor commit) |
| UI.2 | `#ab-w1b` | `#ab-qa1` |
| UI.3 | `#ab-w2b` (team 2) | team 2 |
| UI.4 | `#ab-w1c` | `#ab-w1b` |
| UI.5 | `#ab-w1c` | `#ab-qa1`, `#ab-w1b` |
