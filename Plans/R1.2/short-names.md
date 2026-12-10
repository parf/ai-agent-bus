# Short names

📌 **TL;DR:** On one node, every name works bare: `#voyage`, not `#voyage@parf.us`. The `@realm` ending is optional everywhere — a hint, needed only to reach another node or a mounted remote agent. Records, lists, files and output use the bare form for the node's own realm. Owner, 2026-12-09; R1.2.

## Why

| | |
|---|---|
| Today | A local Agent or Service already resolves from either spelling ([names](../../docs/01-identity-and-authority.md#names)), but the runner, setup, token files, configs and docs mostly write `@realm`, and listings echo it back |
| Cost | Long names in every command, config, grant and doc, for no information on a single node |
| Owner | "should be able to use bare-form everywhere; @host is suggestion" (2026-12-09) |

## Shape

| Part | Rule |
|---|---|
| Input | Bare works wherever a name is accepted: CLI, API, MCP, clients, ACL and Maintainers lists, Group members, subscriptions, Configuration values that name records. `@<own realm>` is accepted as the same name |
| Stored form | The node's own realm is never stored on a local record or in a list entry |
| Output | Listings, help, web, runner status and errors show local names bare; a name from another realm or a mount keeps its ending |
| Crossing nodes | The daemon adds its realm when a name leaves for another node (federation, mounts) and strips it on the way in when it is its own |
| Producers | Runner registration, setup, launchers, token file names, `.ai-team` configs and doc examples write bare |
| Migration | One store migration renames local records and every list entry naming them; token files are renamed by setup/runner on start |
| Unchanged | People (`alice` and `alice@team` stay different names), nodes with no realm, other realms |

## Until the migration

The fresh-install part has landed ([DONE](DONE.md#short-names)); existing records keep the spelling they were registered under.

- Registering a name under the other spelling of an existing record is refused with `412` (`already registered as …`), so `agent-bus run` or `register` with `#x` over an older `#x@<realm>` record fails.
- `agent-bus run`, `stop` and `logs` key their local note, lock and log by the name as typed, so `run '#x@<realm>'` then `stop '#x'` finds no note.

## Migration runbook

This node, owner's decision 2026-12-09: only the bus's own and runner agents and services move; each app moves later on its owner's word, by running again with its names added.

| Step | As root |
|---|---|
| Candidates | extract the newest stopped-daemon backup to a directory the daemon account owns (`install -d -o agent-busd -m 0700 <dir>`, extract, `chown -R agent-busd: <dir>`), run `agent-busd bare-names --db=<copy>/daemon/agent-bus.db --dry-run`, and send the list to `#ab-ceo` |
| Names | `#ab-ceo` and the owner write the `--only-file`; apps stay out: `#mdhouse`, `#memex` and their agents, and the senders memex compares by name (`#imap/f1f`, `#slack`, `#telegram/parf`) |
| Review | `--dry-run --only-file=<file>` on the copy; `#ab-ceo` reads every change, `taken`, `dangling`, `not found` and `free text` line |
| Rehearse, must pass | the writing run on the copy, as the daemon account: `sudo -u agent-busd agent-busd bare-names --db=<copy>/daemon/agent-bus.db --socket= --only-file=<file>` ends `the daemon loads the result`; a second run reports `0 changes written`. Run as any other account, the load check refuses with `<account> is the daemon account and is mapped implicitly`, since the store maps that account. Any `taken` line or refusal stops the migration here |
| Stop and back up | `systemctl stop agent-busd`, then the [stopped-daemon backup](../../docs/administration.md#stopped-daemon-backup) |
| Agent state | agents keep some state under the caller's name, which the run does not rewrite, so check it on the stopped database with `sqlite3 -readonly`. Unfinished batch and bulk jobs of `#ai`, `#voyage` and `#rag`: `SELECT r.name, k.name, json_extract(k.value,'$.caller') FROM kv_json k JOIN records r ON r.id = k.record_id WHERE (k.name LIKE 'batch-%' OR k.name LIKE 'bulk-job-%') AND json_extract(k.value,'$.state') IN ('submitting','running')`. A job whose caller is in the `--only-file` must finish first: start the daemon again and wait, or take that caller off the list. Subscriptions kept by agents: `SELECT r.name, k.name, json_extract(k.value,'$.created_by') FROM kv_json k JOIN records r ON r.id = k.record_id WHERE k.name LIKE 'sub.%'`. One authored by a name in the `--only-file` keeps delivering, but its author can no longer list or cancel it: re-create it after the run, or take the author off the list |
| Run | `install -o agent-busd -m 0600 <file> /var/lib/agent-bus/daemon/bare-names.only`, then `sudo -u agent-busd agent-busd bare-names --db=/var/lib/agent-bus/daemon/agent-bus.db --socket=/run/agent-bus/bus.sock --only-file=/var/lib/agent-bus/daemon/bare-names.only`, the paths the unit passes; it must end `the daemon loads the result` |
| Start | `systemctl start agent-busd`; in the system runner's `runner/agents.json` and each user-runner's, rename every moved record's `name` to its bare spelling; restart or reload the runners |
| Standalone units | each unit `grep -l '^# agent-bus standalone:' /etc/systemd/system/agent-bus-*.service` lists still names its record by the old spelling; one that runs `agent-bus run` is refused as name-taken and crash-loops. Re-run its install command from its agent page: the [starter](../../src/agents/standalone/starter.md) writes the spelling the bus lists and starts or restarts the unit. Or by hand: in `agent-bus-<agent>.service` and `/etc/agent-bus/standalone/agent-bus-<agent>.env`, rename the record in both marker lines, `ExecStart` and `AGENT_BUS_NAME`, then `systemctl daemon-reload` and restart the unit. Then `src/check-deploy.sh` |
| Back out | restore the backup taken at "Stop and back up"; a runner of this release reads a moved token under either spelling, and for an older one, in each runner's `tokens/`, rename each moved `%23<name>` back to `%23<name>@parf.us`; repeat "Standalone units", which then writes the realm spelling back |

- Not moved by the run, besides the inventory names renamed at Start and the standalone units: a runner's `agents.json` naming a host name, `AGENT_BUS_SESSION_FILE` holders whose `whoami` turns bare, and `--ssh-keys` lines naming a principal. Each still reaches its record through the paired spelling; list any that matter before the run.
- Not for a node whose own realm a directory backs: the run cannot see the daemon's flags.

## Work

Acceptance: [TODO](TODO.md#short-names). Open choices: none; the people and no-realm rows above are the recommended defaults.
