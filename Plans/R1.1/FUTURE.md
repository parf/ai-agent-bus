# R1.1 future

📌 **TL;DR:** Follow-up not part of R1.1. The runner-backup entries name the decision that deferred them and what would start them.

- Optional configured list of extra denied names and IP addresses for [Ask AI egress](ai-setup.md#network-egress).
- Ask AI's admin MCP over a peer-checked transport (a unix socket with SO_PEERCRED) or with a per-session short-lived token replaces the launch-time check of who holds its loopback port; that check is not repeated when Claude reconnects ([J179](../issues/2026-12/2026-12-03.md#launchers)).
- Consider an explicit setup action to merge the Ask AI channel grant into Claude's managed policy while preserving its other entries.
- Have setup check the Web Face TLS rule for remote Ask AI access and Claude's full effective channel policy, including managed-settings drop-ins and overrides.
- Extend the development Ask AI launcher's trust check to local TypeScript imports. The current check covers the launcher entry point.
- Investigate a first-use Claude sign-in flow under the installing person's account, with their approval.

## Linux Bun installation

- Pin the Bun used by `src/build.sh` to the same version and SHA-256 as setup.
- Verify the pinned hashes against Bun's signed `SHASUMS256.txt.asc`.

## SSH onboarding acceptance image

- Give the standalone `src/acceptance/ssh-onboarding.sh` fixture an image with the system tmux and Bun that its offline `--exec` setup needs. The bare Arch image lacks those tools, and the gate does not call this harness.

## Where each package came from

- **What:** an origin record per `agent.d` package (a git URL and commit, written at install), so a [runner restore](../../docs/runner/operations.md#restoring-a-backup) could fetch each package again instead of naming it to reinstall.
- **Deferred:** RBK1 (lead1, 2026-12-02): no origin record. Nothing records an origin today: a git install strips `.git`, and a linked or hand-copied package has none.
- **To start it:** the owner asks for restores that reinstall by themselves.

## Runner backups on macOS need age

- **What:** a runner [backup](../../docs/runner/operations.md#backing-up-the-runner) on macOS, where `age` is not part of the system.
- **Deferred:** RBK1 (lead1, 2026-12-02): no new dependency. Without `age` the backup is refused by name, never written unencrypted ([macOS](macos.md#runner-backups-on-macos)).
- **To start it:** the owner chooses how a Mac gets `age`.

## Mac setup upgrade

- **What:** `setup --upgrade` on macOS, moving an installed immutable bundle to a newer one. Today setup refuses another bundle while `current` points at the installed one, and refuses `--upgrade` on darwin, so a Mac moves only by remove and reinstall.
- **Deferred:** [Q460](QUESTIONS.md#Q460) (2026-12-04): the S5 Part B rerun needs the Mac on a newer bundle; the owner chooses between a reinstall and this task first.
- **Acceptance:** setup swaps `current` atomically, and the old release is kept until the new one is verified, so a reboot at any point leaves a working release. Until then a Mac reinstall has a window with no `current` (J190 rev 20).
- **Design:** [Mac setup upgrade](macos.md#mac-setup-upgrade), with one open choice ([Q464](QUESTIONS.md#Q464)).
- **To start it:** the owner approves the scope. Setup code is a ⚠️ area: two readers and a mutant.
