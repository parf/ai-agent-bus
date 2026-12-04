# R1.1 future

📌 **TL;DR:** Follow-up not part of R1.1. The runner-backup entries name the decision that deferred them and what would start them.

- Optional configured list of extra denied names and IP addresses for [Ask AI egress](ai-setup.md#network-egress).
- The admin MCP over a unix socket, peer-checked, replaces Ask AI's check of who holds its loopback port, and closes the window between that check and the connect.

## Where each package came from

- **What:** an origin record per `agent.d` package (a git URL and commit, written at install), so a [runner restore](../../docs/runner/operations.md#restoring-a-backup) could fetch each package again instead of naming it to reinstall.
- **Deferred:** RBK1 (lead1, 2026-12-02): no origin record. Nothing records an origin today: a git install strips `.git`, and a linked or hand-copied package has none.
- **To start it:** the owner asks for restores that reinstall by themselves.

## Runner backups on macOS need age

- **What:** a runner [backup](../../docs/runner/operations.md#backing-up-the-runner) on macOS, where `age` is not part of the system.
- **Deferred:** RBK1 (lead1, 2026-12-02): no new dependency. Without `age` the backup is refused by name, never written unencrypted ([macOS](macos.md#runner-backups-on-macos)).
- **To start it:** the owner chooses how a Mac gets `age`.
