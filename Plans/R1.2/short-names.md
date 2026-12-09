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

## Work

Acceptance: [TODO](TODO.md#short-names). Open choices: none; the people and no-realm rows above are the recommended defaults.
