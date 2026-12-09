# Database proxy

📌 **TL;DR:** A runner-hosted Python proxy that runs one SQL statement per call against one MySQL,
PostgreSQL or ClickHouse database. `read` is enforced by the database, never by parsing SQL.

Password masking covers text cells only; numeric and binary cells are not masked.
Account names in results are not masked, so `SELECT current_user` shows the account.

See [calls, roles and installation](../../../docs/agents/db.md#installing-it).

`package.sh` fetches the pinned driver wheels of `requirements.txt` once into `~/.cache/agent-bus/db-wheels`, or reads them from the directory in `AB_DB_WHEELS` when offline, and checks their hashes on every build.
Tests start a MariaDB from the installed server and PostgreSQL and ClickHouse in rootless podman
(digest-pinned, loopback only); a missing fixture fails the run.
The MariaDB datadir sits on tmpfs, under `$XDG_RUNTIME_DIR/agent-bus-db`, so no check waits on a disk's fsync. With no runtime dir, one that is not tmpfs, or one with under 512 MB free, it falls back to `tmp/`. The run logs its choice as `MariaDB datadir: <path> (<why>)`.
