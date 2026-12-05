# Database proxy: building it from a checkout

📌 **TL;DR:**
- **Problem:** the database proxy is not in the release archive, so its package must be built where its drivers can be fetched.
- **Outcome:** a checked package in the runner's `agent.d/db`, ready to enable as one instance per database account.
- **Start:** follow [Installing it](#installing-it); everything else about the agent is in the [user page](../../../docs/agents/db.md#what-it-does).

## Why you'd want it

- 📦 **Its drivers are not in the release archive.** Building it from a checkout fetches the pinned, hash-checked drivers once.

## What you get

- ✅ **A package in `agent.d/db`** with its drivers, licenses and notices, and no dependence on the host's Python packages.

## How to start

### Installing it

- Build with `src/agents/db/package.sh <agent.d/db>`.
- It installs the pinned `pymysql` (MIT) and `psycopg` 3 (LGPL-3.0-only, [psycopg.org](https://psycopg.org)) wheels of `requirements.txt`, hash-checked, into `support/lib`, with their licenses and a `NOTICE`; the host's own Python packages are never read. Packaging needs pip and the package index, or a directory of those wheels in `AB_DB_WHEELS`. Replace either driver by installing another build there.
- Enable it in the [runner inventory](../../../docs/runner/configuration.md#inventory); one instance serves one database.
- A nonempty `needs.network` in `agent.json` enables network access (it is not a host filter; replace `database` with your host). A unix socket needs none.

## Technical details

Configuration, Secret keys, roles, errors and warnings: [database proxy](../../../docs/agents/db.md#configuration).
