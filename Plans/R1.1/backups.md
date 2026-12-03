# Runner backups

## Scope

Moved from R1 by the owner on 2026-10-30; built in R1.1 ([done](DONE.md#runner-backups)).
The current contract is [backing up the runner](../../docs/runner/operations.md#backing-up-the-runner)
and [restoring a backup](../../docs/runner/operations.md#restoring-a-backup). Encrypted
record export and import stay in [R1](../R1.0-Release/TODO.md#objective).

## Backing it up

**The backup is `runner/`, encrypted, and that is the whole of it.** It is a
runner verb (owner decision, [№Q33](../R1.0-Release/DECISIONS.md#recorded-decisions)): `agent-bus call '#runner/<instance>@<host>' backup`.
It writes the archive to `runner/backups/`, which the unit already lets the
runner write, and answers with the public sidecar; an archive in an answer
would be lost when a timer calls it. `runner/` cannot be fetched again: it is
every decision this host made, and nothing else holds a copy. `agent.d` is
code. Nothing records where a package came from, so restore names each package
to reinstall ([origins](FUTURE.md#where-each-package-came-from)).

**Use the `age` command-line tool**, encrypting the archive to the user's
Ed25519 SSH public key (`ssh-ed25519`). Backup creation needs only that public
key. Restore uses the matching private SSH key on the user's restore host;
neither the daemon nor the runner stores the user's private key.
[age's SSH key support](https://github.com/FiloSottile/age#ssh-keys) provides this
without a custom encryption format or a new key type of ours.

The archive contains secrets, so encryption is required. The user's key keeps
backup recovery outside the daemon's authority and preserves the
[separate secret domains](../../docs/administration.md#the-two-accounts).

Restoring puts `runner/` back into an empty directory and **names every package
to reinstall**, with the directory it had, and the host's git access to
re-provision. It fetches nothing. A host that comes back with four agents out
of five and says nothing is worse than one that will not come back.

