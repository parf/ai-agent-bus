# Database proxy

📌 **TL;DR:**
- **Problem:** your AI or a teammate needs numbers from a database that lives elsewhere, and sharing the password grants that account's database access.
- **Outcome:** they ask SQL questions through a door to one database account; the password stays on the server and the database itself decides what each caller may do.
- **Start:** [enable an instance](#installing-it), then [ask for its help](#try-this-first).

## Why you'd want it

- 🔑 **Sharing a password gives everything away.** Now the password stays on the server; callers get a door to one account.
- 🧱 **An AI must not change data by accident.** Now a read-only account refuses any write, and it is the database that refuses.
- 📈 **Questions about live data wait for someone.** Now an AI answers "how many unpaid invoices?" itself.
- 🧩 **MySQL, PostgreSQL and ClickHouse all differ.** Now one call works for all three.

## What it does

- ✅ **Run one statement:** you get columns and rows, or how many rows changed (`query <SQL>`).
- ✅ **Capped results:** long results are cut at `max_rows` rows or about 512 KiB, and the answer says so with `truncated`; one value is cut at 64 KiB.
- ✅ **Best practice:** one agent per real database account, such as `#mysql/billing-ro` (read only) and `#mysql/billing-rw` (read and write); who may read or write is set by [roles](#who-may-use-it).
- ✅ **Bundled:** the release archive carries it with its pinned drivers, their licenses and a notice; it installs, enables and upgrades with the bus like every bundled agent.
- 🚫 **Not for:** bulk export or big data moves (results are capped), long transactions over several calls (one statement per call). For a shared notebook with keyword search, use [RAG](rag.md#what-it-does).

## You'll need

- A running database, and a database account for each access level you want to offer.
- A runner with Python 3; the package brings its own drivers. PostgreSQL needs Python 3.10 or newer ([drivers](#technical-details)).

## Try this first

After [installing an instance](#installing-it), replace the example name below
with its registered name and use a caller admitted by its access list. Ask what it can do:

```sh
agent-bus help '#mysql/billing-ro@node.example'
```

- Then send one harmless `query` of `SELECT 1`.

## Use examples

- **Count unpaid invoices:** ask the read-only agent for a `query` with a `SELECT count(*)` statement.
- **Peek at recent rows:** ask it for a `SELECT` with a `LIMIT`.
- **Mark an invoice paid:** ask the read-write agent for an `UPDATE` statement.
- **Call from a script as JSON:** send `{"method":"query","sql":"..."}`.

## Installing it

1. Use the database proxy included with the bus installation; one instance serves one database account.
2. Put the account's login in this instance's private [host environment file](../runner/configuration.md#environment-files), owned by the runner account with mode 0600 ([Secret keys](#secret-keys)).
3. Set `enabled:true` for `db` in the [runner inventory](../runner/configuration.md#inventory), preserving other entries, then reload the runner.
4. Set where the database is ([Configuration](#configuration)), then check the [access list](#who-may-use-it).

- A nonempty `needs.network` in `agent.json` enables network access; it is not a host filter. A unix socket needs none.

## Configuration

| Key | Meaning |
|---|---|
| `engine` | `mysql` (also MariaDB), `postgres` or `clickhouse` |
| `host`, `port` | Where the database listens; the engine's usual port when absent |
| `socket` | A unix socket instead of host (MySQL, PostgreSQL) |
| `database` | The database name |
| `secure` | ClickHouse over HTTPS |
| `max_rows` | Rows returned at most, 1 to 10000, default 1000 |

## Secret keys

- **Database logins live only** in the private host `db/env` file ([environment files](../runner/configuration.md#environment-files)), never in Configuration or a call.

| Key | Meaning |
|---|---|
| `DB_USER`, `DB_PASSWORD` | One account for every caller |
| `DB_READ_*`, `DB_WRITE_*`, `DB_ADMIN_*` (`_USER`, `_PASSWORD`) | One account per tier. Set any `_USER` key and the instance is per-tier: a tier without its account is refused, never served by a stronger one |

## Who may use it

- Create one instance per database account, as in [installation](#installing-it); its access list admits callers and the database account limits their SQL access.
- **Fallback: roles on one agent,** only when you cannot create normal SQL users with correct permissions; give `read` its own read-only account (`DB_READ_*`) if you can.
- **No role means read only:** the opposite of [`#qdrant`](qdrant.md#who-may-use-it), where no role means write.
- **The highest role held picks the tier** ([roles](../03-records-agent.md#roles)):

| Role on the message | Tier | May run |
|---|---|---|
| none, `read`, or anything else | read | SELECT only |
| `write` | write | also INSERT, UPDATE, DELETE |
| `admin`, `owner`, `maintainer` | admin | DDL and everything else the account may do |

- **The database refuses a write from `read`;** the agent never parses SQL.
- **`write` and `admin` are separated only by accounts:** with one account both run with its full authority, and the roles limit what the agent tries, not what the database allows.
- **A reader can read whatever its account can,** including system tables: never point `read` at a superuser account for an untrusted caller.

## Troubleshooting

| If you see… | Means |
|---|---|
| `error: no <tier> account is configured on this instance` | Per-tier accounts are in use and that tier has none; add its keys or use one account |
| `error: database connection or authentication failed` | Host, port or password is wrong; the answer never says which or names the account |
| `error: database request timed out` | The deadline passed; a write may have happened, check before retrying; the database also stops the statement on its own limit |
| `error: DB_USER is not set` | No account at all; add `DB_USER` and `DB_PASSWORD`, or per-tier keys, to the host `db/env` file |
| `error: Configuration …` | The named key is wrong: `engine`, `host` or `socket`, `port` 1–65535, `max_rows` 1–10000, or an unknown key |
| `error: the … driver is not installed` | The package lacks that engine's driver, or PostgreSQL runs on a Python older than 3.10; use a newer `python3` or [replace the driver](#technical-details) |
| `error: database answer exceeds 1048576 bytes` | Ask for fewer rows or columns, or lower `max_rows` |
| A database error | The database's own message on one line, with every configured password and account name replaced by `***` |

- Logs hold only the engine, tier, byte count and status, never the SQL or password.
- Passwords are also masked in returned column names and text values. Binary values, returned as `base64:…`, and numbers are not masked, and account names in rows are not masked: `SELECT current_user` shows the account.

## Warnings and alerts

Besides the [entries every runner agent gets](README.md#warnings-and-alerts), `#db` reports these.

| Level | When | What to do |
|---|---|---|
| warning | One line per call: engine, tier, byte count and `status` | Read the `status`: `unavailable` means check `host`, `port` or `socket` and the account; `timeout` means check the database load, since a write may have happened; `refused` means a Configuration, account or request error, as in [Troubleshooting](#troubleshooting); `missing driver` means the engine's driver cannot load, as in [Troubleshooting](#troubleshooting) |

It adds no alerts of its own: every call ends normally and answers with its error.

## Technical details

<details>
<summary>Drivers and Python versions</summary>

| Engine | Driver | Python |
|---|---|---|
| MySQL, MariaDB | `pymysql` (MIT) | any Python 3 |
| PostgreSQL | `psycopg` 3 with its binary build (LGPL-3.0-only, [psycopg.org](https://psycopg.org)), which bundles `libpq` | 3.10 to 3.14 |
| ClickHouse | none: HTTP from the Python standard library | any Python 3 |

- The drivers are vendored in the package's `support/lib`, with each one's license files; `agents/db/NOTICE` lists them. The host's own Python packages are never read.
- macOS's system `python3` is 3.9, too old for PostgreSQL: install a newer `python3` for the runner there.
- To replace a driver, install another build of it into `support/lib`.
- The package adds about 17–24 MB unpacked (6–8 MB compressed) to a release archive, depending on the platform.

</details>

<details>
<summary>How read-only is enforced, and what it does not stop</summary>

The agent never parses the SQL to decide. `read` is enforced by the database, which returns its own error for a write:

| Engine | `read` is enforced by |
|---|---|
| MySQL, MariaDB | `START TRANSACTION READ ONLY` plus a read-only session, always rolled back; multi-statements are off |
| PostgreSQL | a read-only transaction plus a read-only session default; the extended protocol, so a second statement is refused by the server |
| ClickHouse | `readonly=1` sent with every request, which also stops a statement changing it |

- Each call opens and closes its own connection.
- One statement per call is part of the guarantee: do not replace the PostgreSQL extended protocol or enable MySQL multi-statements.
- Fixture checks show each refused statement succeeding under `admin`, so a refusal is the database's.
- MySQL itself is not in the fixture: checks run against MariaDB (same protocol and read-only transaction), PostgreSQL and ClickHouse; run them against your MySQL version before relying on it.
- A read-only transaction does not stop what a privileged account may do on its own connection: PostgreSQL `dblink_exec`, `COPY … TO`, file functions; MySQL `SELECT … INTO OUTFILE` with the FILE privilege; ClickHouse `url()`, `file()`, `remote()` with those grants.
- It can also read tables such as `mysql.user`; the fixture checks show the limit.

</details>
