# User install: TODO

📌 **TL;DR:** Six slices, macOS and Linux together. The release gate is one real non-admin Mac account that installs, runs, upgrades, recovers and uninstalls from a release archive with no password prompt anywhere.

## Slices

- ⏳ UI.1 User-mode layout and setup verb
  - Builds: `setup --user`; paths under `~`; refuses any write outside `~`
  - Acceptance: run as a non-admin user, setup completes and `find / -newer <stamp> -user root` lists nothing it wrote
  - Mutant: point one path at `/usr/local` and the check must fail
- ⏳ UI.2 Per-user service
  - Builds: LaunchAgent (macOS), `systemd --user` unit (Linux), on-demand fallback
  - Acceptance: after login the daemon is up; `agent-bus status` answers; no service file exists outside `~`
- ⏳ UI.3 Bundled tools
  - Builds: static tmux in the release archives; kitty through its per-user installer; prefer tools already on `PATH`
  - Depends: [Q468](QUESTIONS.md#open-questions)
  - Acceptance: on a Mac with no Homebrew, team windows start in kitty and tmux with no admin prompt
- ⏳ UI.4 Gatekeeper
  - Depends: [Q467](QUESTIONS.md#open-questions)
  - Acceptance: a downloaded archive runs with no "cannot be opened" dialog
- ⏳ UI.5 Upgrade, recover, uninstall in `~`
  - Builds: the existing upgrade and recover flow against the user layout
  - Acceptance: upgrade to the next release, a forced failure rolls back to the previous `current`, uninstall leaves no service and no links
- ⏳ UI.6 Acceptance on a real non-admin account
  - Depends: UI.1–UI.5
  - Acceptance: a fresh standard (non-admin) Mac account and a Linux account without `sudo` each pass install, run, Ask AI, upgrade, recover and uninstall; no password prompt is seen
