# User install: TODO

📌 **TL;DR:** T-89 is done and live on the owner's Mac. The release archives and UI.6 acceptance on a non-admin account are on the [R1.1 release checklist](../TODO.md#r11-release-step).

## Slices

- ✅ UI.1 User-mode layout and setup verb
  - Builds: `setup --user-install`; paths under `~`; refuses any write outside `~`; without root and without `--user-install`, setup stops and names `--user-install`
  - Acceptance: run as a non-admin user, setup completes and `find / -newer <stamp> -user root` lists nothing it wrote
  - Mutant: point one path at `/usr/local` and the check must fail
  - Plan: [implementation](IMPLEMENTATION.md#approach)
- ✅ UI.2 Per-user service
  - Builds: a LaunchAgent; the explicit `setup --user-install start` fallback
  - Acceptance: after login the daemon is up; `agent-bus status` answers; no service file exists outside `~`
- ✅ UI.2b Runner and Web Face as the user
  - Builds: the person's runner and the web face (for Ask AI) as LaunchAgents in user mode
  - Depends: UI.2, UI.5
  - Mutant: probe the system admin MCP from a user install; the token-isolation test fails
  - Acceptance: after login the runner and web face are up as the user; Ask AI answers on loopback; no service file outside `~`
- ✅ UI.3 Bundled tools
  - Builds: our static tmux build in the release archives; kitty from its pinned, verified `.dmg`; prefer tools already on `PATH`
  - Built (T-89): `src/tools/build-tmux-darwin.sh`, the `darwin-tmux` release job, archive packaging for `tools/tmux`, notices, and `resolveTerminalTools` in setup with fake-driven tests
  - Native build (W1C on the owner's Mac, 2026-12-04, the script as in `bbf368755`): universal x86_64+arm64, `otool -L` lists only libSystem and libresolv, `tmux -V` is 3.8, a session on a private socket starts and stops; earlier runs found tmux's macOS configure choices (utf8proc, jemalloc) and an unused SDK libncurses, all fixed in the script
  - Wired (T-89): `setup --user-install` calls it and setup accepts `tools/tmux` in a release ([UI.3 hook](IMPLEMENTATION.md#approach))
  - Tagged archive and non-admin acceptance: [R1.1 release checklist](../TODO.md#r11-release-step).
- ✅ UI.4 Gatekeeper
  - Builds: pin that setup's release copies omit the source quarantine attribute, and document the [first run](IMPLEMENTATION.md#first-run-on-macos)
  - Acceptance: a downloaded archive runs with no "cannot be opened" dialog
- ✅ UI.5 Upgrade, recover, uninstall in `~`
  - Builds: `setup --user-install --upgrade` and `setup --user-install --recover` use the user layout. `setup --user-install uninstall` removes the job, managed links and releases. Use `setup --user-install --purge uninstall` to also remove data and backups
  - Acceptance: upgrade to the next release, a forced failure rolls back to the previous `current`, uninstall leaves no service and no links
- ✅ UI.7 Commands on PATH over ssh (T-106b, owner 2026-12-06 12:55)
  - Code landed at `5df09b14`. Readers `#ab-qa1` and `#ab-qa2`. T-91 verified that native `ssh mac agent-bus --version` returned 1.0.68 after upgrade. [Result](../DONE.md#mac-user-install-commands-over-ssh).
  - Why: `~/.local/bin` was only on PATH through `~/.zshrc`, which zsh reads for interactive shells, so `ssh mac agent-bus …` found no command.
  - Builds: install, and an upgrade that finds none, add a marked block to `~/.zshenv` (read by every zsh) unless a line there already puts `~/.local/bin` on PATH; uninstall removes only that block. Atomic write; mode and owner kept; a link inside the home is followed, one outside it refused.
  - Acceptance: after install, `ssh mac 'command -v agent-bus'` prints `~/.local/bin/agent-bus`; a second install adds nothing; a hand-made PATH line stops the block from being added and survives uninstall.
  - Mutants: drop the existing-line check (a hand-made line gets a duplicate block); remove every line naming `.local/bin` on uninstall (the hand-made line goes).

## Owner's Mac

- ✅ T-89 Rootless user install. The owner confirmed the live install on 2026-12-06 at 14:10. [Done](../DONE.md#mac-user-install).
- ✅ T-91 The owner's Mac passed the logged-out checks, launchd handback and upgrade to 1.0.68. Native `ssh mac agent-bus --version` returned 1.0.68. [Done](../DONE.md#mac-user-install) · [Account mapping fix](../../issues/done/2026-12/2026-12-05.md#t-91a-mac-user-install-account-mapping).
