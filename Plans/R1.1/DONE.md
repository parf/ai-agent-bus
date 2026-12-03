# Done — R1.1

## Runner backups

Owner, 2026-10-30: runner backups moved from R1 ([backups](backups.md#scope)). Built to lead1's decisions of 2026-12-02 on the RBK1 plan check.

- ✅ RT13 the runner's `backup` verb and RBK1 its acceptance: [backing up the runner](../../docs/runner/operations.md#backing-up-the-runner), [restoring a backup](../../docs/runner/operations.md#restoring-a-backup)
  - Backup: `runner/` without `work/`, `.deploy/`, `.merged/` and `backups/`, packed and encrypted by the shared `internal/backup` (kind `runner`), written exclusively to `runner/backups/` with its sidecar, which is the answer. A link or special file, a missing `age` or no enrolled key refuses it by name.
  - Recipients: `POST /runner/backup-keys` answers only `#runner/<person>` owned by that person, with that person's enrolled keys; the call takes no field.
  - Restore: `agent-bus-runner restore <archive> --key=<file> --host=<directory>` decrypts and checks everything first, refuses a non-empty target, writes through a temporary directory, and names each package to reinstall and `.deploy/` to re-provision.
  - Checks: a restore with the Owner's key returns `runner/` exactly; an unrelated key writes nothing; no archive holds `backups/`, `work/`, `.deploy/` or `.merged/`.
  - Mutants, each failing an assertion: plaintext instead of `age`, a wrong recipient, another user's runner answered, a key in the call accepted, `backups/` backed up, no `age` check, a restore over a non-empty target, `backups` not reserved, `backup` open to any caller, a link skipped quietly.
  - Not built: [origin records](FUTURE.md#where-each-package-came-from), [`age` on macOS](FUTURE.md#runner-backups-on-macos-need-age).
