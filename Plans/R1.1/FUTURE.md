# R1.1 future

📌 **TL;DR:** Follow-up not part of R1.1. The runner-backup entries name the decision that deferred them and what would start them.

- Optional configured list of extra denied names and IP addresses for [Ask AI egress](ai-setup.md#network-egress).
- Ask AI's admin MCP over a peer-checked transport (a unix socket with SO_PEERCRED) or with a per-session short-lived token replaces the launch-time check of who holds its loopback port; that check is not repeated when Claude reconnects ([J179](../issues/2026-12/2026-12-03.md#launchers)).
- A narrow admin MCP tool that issues a token only for an Agent the caller owns, checked server-side with no Owner exemption, so Ask AI can finish "add my agent" again ([RD225](DECISIONS.md#recorded-decisions)).
- Ask AI denies `manage` and `release` whole, though most of their uses are safe; releasing one's own lock hold has no MCP twin, so the session hands it back as a command.
- Runner-side confirmation of a runner verb lets Ask AI message runners too ([RD227](DECISIONS.md#recorded-decisions), [J180](../issues/2026-12/2026-12-03.md#launchers)).
- Consider an explicit setup action to merge the Ask AI channel grant into Claude's managed policy while preserving its other entries.
- Have setup check the Web Face TLS rule for remote Ask AI access and Claude's full effective channel policy, including managed-settings drop-ins and overrides.
- Extend the development Ask AI launcher's trust check to local TypeScript imports. The current check covers the launcher entry point.
- Investigate a first-use Claude sign-in flow under the installing person's account, with their approval.

## Where each package came from

- **What:** an origin record per `agent.d` package (a git URL and commit, written at install), so a [runner restore](../../docs/runner/operations.md#restoring-a-backup) could fetch each package again instead of naming it to reinstall.
- **Deferred:** RBK1 (lead1, 2026-12-02): no origin record. Nothing records an origin today: a git install strips `.git`, and a linked or hand-copied package has none.
- **To start it:** the owner asks for restores that reinstall by themselves.

## Runner backups on macOS need age

- **What:** a runner [backup](../../docs/runner/operations.md#backing-up-the-runner) on macOS, where `age` is not part of the system.
- **Deferred:** RBK1 (lead1, 2026-12-02): no new dependency. Without `age` the backup is refused by name, never written unencrypted ([macOS](macos.md#runner-backups-on-macos)).
- **To start it:** the owner chooses how a Mac gets `age`.
