# Filescan: files that change become messages

<a id="filescan"></a>

📌 **TL;DR:**
- **Problem:** a folder of notes, invoices or reports changes all day, and the agents that should react (an index, an AI, a chat alert) never hear about it.
- **Outcome:** `#filescan/<name>` watches one folder the node owner allows, tells each subscribed agent what was created, changed, renamed or deleted, and marks a file done only after that agent answers ok.
- **Start:** `agent-bus call '#filescan/vault@node.example' 'sub add #rag@node.example as rag vault notes'` ([Try this first](#try-this-first)).

## What it does

- ✅ **Created, changed and deleted files** go to every subscriber, with the path, size, time, SHA-256 and, for a small text file, its contents.
- ✅ **At once on Linux:** the kernel says when a file was finished or moved, and the message goes out then. A slow timer is the safety net.
- ✅ **Nothing lost to a slow target:** each subscriber keeps its own list of what it confirmed, so one stuck agent does not hold up the others, and an unconfirmed change is sent again.
- ✅ **A safe delete:** an unmounted, unreadable or emptied folder, or a pass that would delete too much, pauses the agent and sends no delete.
- ✅ **A folder in RAG on demand:** one `sync` call sends every file RAG has not confirmed and answers only what it knows: confirmed, incomplete, unknown or failed.
- ✅ **A first run that feeds the whole existing folder,** at most `max_per_scan` files per scan, or only records it when you say `baseline`. A new subscription starts sending at once, and a backlog goes out round after round, `batch` files each, until it is done.
- 🚫 **Not for:** reading a file's meaning (the subscriber does that), watching a file grow line by line (use [logwatch](logwatch.md#what-it-does)), or Windows. macOS polls only.

| Call | Result |
|---|---|
| `status` | Mode and any fallback, files tracked and their [digest](#drift-check), each subscriber's progress, last scan, state size against its cap, files skipped for RAG, a paused guard |
| `scan [confirm:true]` | Walks the folder now; `confirm:true` (Owners and Maintainers) releases a held mass delete |
| `reset confirm:true` | Forgets every tracked file and mark, keeps the subscriptions and replays everything. **Pending deletes are lost.** Owners and Maintainers only; a damaged state file is replaced and its subscriptions go with it |
| `sub add <target> [/regex/] [bigfile] [confirms] [replay:false]` | Sends each change to a queue until the bus accepts it, or with `confirms` to an agent until it [answers ok](#an-agent-that-confirms); a bare agent is refused as `agent_contract_missing`; existing files first unless `replay:false` |
| `sub add <target> [/regex/] as rag [<namespace> [<table>]] [replay:false]` | Sends RAG's own calls to RAG until RAG confirms the stored record |
| `sub list`, `sub delete <id>` | Your subscriptions with sent, confirmed, dropped and pending counts; delete one and its marks |
| `sync <target> [as rag [<namespace> [<table>]]] [resend:true]` | On a `demand` instance only: reads the whole folder and sends RAG every file it has not confirmed, then answers `confirmed`, `incomplete`, `unknown` or `failed` ([on-demand sync](#on-demand-sync)) |

## You'll need

- A bus runner with Python 3 and Linux for the instant path.
- The node owner's `roots` entry for this agent ([Installing it](#installing-it)): **without one it watches nothing.**
- A grant with `read` or `write` on this instance, and a target that admits both you and this instance: a queue, an agent with `confirms`, or RAG with `as rag`.

## Try this first

- RAG stores nothing for a table until that table has [classification prompts](rag.md#try-this-first): set them first.
- Feed a folder of Markdown notes to RAG, then see the backlog shrink:

```sh
agent-bus call '#filescan/vault@node.example' 'sub add #rag@node.example /\.md$/ as rag vault notes'
agent-bus call '#filescan/vault@node.example' 'status'
```

## Use examples

| I want to… | Command |
|---|---|
| Get "file changed" in a chat for Markdown files | `agent-bus call '#filescan/docs@node.example' 'sub add notes-changed /\.md$/'` |
| Scan now | `agent-bus call '#filescan/vault@node.example' 'scan'` |
| Release a paused delete after checking the folder | `agent-bus call '#filescan/vault@node.example' 'scan confirm:true'` |
| Put a folder in RAG now and know when it is all there | `agent-bus call '#filescan/vault@node.example' 'sync #rag@node.example as rag vault notes'`, repeated until `confirmed` |
| Start over | `agent-bus call '#filescan/vault@node.example' 'reset confirm:true'` |

## Installing it

Filescan is a kept process: inotify needs one that stays up. It [serves itself](../runner/configuration.md#agents-that-serve-themselves) with its own token, so the runner never registers it. In order:

1. **The node owner lists the folder.** In `runner/agents.json` give the instance a `roots` list, for example `"filescan/vault": {"enabled": true, "roots": ["/srv/vault"]}` ([inventory](../runner/configuration.md#inventory)). The default is empty, so nothing is watched until a root is listed; `dir` must resolve, symlinks followed, inside one.
2. **The Owner registers the record, sets Configuration `dir`** (an absolute path inside a root) **and grants callers their roles.**
3. **Hand the runner the instance's token once,** as in [self-serving credential handoff](create-agent-prompt.md#self-serving-credential-handoff).
4. Reload the runner. The agent starts as the runner's own account (on a user-account runner, yours). With the sandbox on, the default, the folder is bound **read-only** and it cannot change a file; with the sandbox off nothing is bound and the account's own rights apply.
5. `status` should show `effective_mode` and no `paused`.
6. **An on-demand instance** (for a caller such as mdhouse's `#cx/mdhouse-cto`): after the deploy, its Owner sets Configuration `mode` to `demand`, with `namespace` and `table`, and grants the caller `write`. It then never watches or polls, and only `sync` sends ([on-demand sync](#on-demand-sync)).

## Configuration

| Key | Meaning | Default |
|---|---|---|
| `dir` | The folder, an absolute path inside a root the node owner listed | none, required |
| `include`, `exclude` | Globs on the relative path; `exclude` wins; [glob rules](#glob-rules) | all files; no dotfiles |
| `mode`, `every`, `settle` | See [modes](#modes); `demand` for [on-demand sync](#on-demand-sync) | `both`, 30 minutes (5 in `poll`), none |
| `namespace`, `table` | Defaults for `as rag` | none |
| `batch` | Changes sent per round to one subscriber; rounds follow each other until nothing more moves | 20 |
| `max_file_size` | The inline limit | 32 KiB |
| `bigfile_ttl` | How long a bigfile made for a `bigfile` subscriber lives, 1 second to 7 days; one RAG downloads lives at least 1 hour | 1 hour |
| `max_per_scan` | Creates and changes taken per scan, and files sent per `sync` call; the rest wait | 200 |
| `baseline` | Record the first scan without sending; `sub add` does not replay | `false` |
| `delete_pct`, `delete_max` | The mass-delete guard | 20 %, 500 |
| `state_max` | Cap on the state file; past it a scan is refused with `state full` and the old file stays | 64 MiB |

### Glob rules

- **`include` matches a file's whole path:** `*.md` takes `a.md` and `d/a.md`, never the files below a folder named `x.md`. `*` crosses folders, so `sub/*` takes the whole subtree.
- **A bare folder selects nothing:** `include 'sub'` takes no file, and `status` shows a warning with a count, `include 'sub' names a directory; use 'sub/*'`, updated by each whole walk. A wildcard pattern that names folders without selecting a file below them gets the same warning without the advice. A folder with no file in it, or only excluded ones, never warns.
- **`**/` also matches no folder:** `**/*.md` takes `a.md` as well as `d/a.md`, in `include` and `exclude`. A glob holds at most four `**/`; more is refused by name.
- **`exclude` wins and removes everything below a folder it matches.**
- **A file already sent that no longer matches** is left as it is: neither updated nor deleted, until removed by hand.

- State is one file in the instance's work directory, written whole to a temporary file and renamed, so a crash never leaves a truncated one.
- A damaged state file is refused by name and never read as empty; `reset confirm:true` replaces it.
## Who may use it

- It is [IMAP's model](imap.md#who-may-use-it): the creator needs may-send to the target and to this instance at `sub add` and before every send, with no Owner bypass, and limits are 20 per creator and 100 per instance.
- Unlike the shared once-only rule, an unconfirmed change is sent again until the target confirms it.
- The folder never follows a link: no link under it is read, listed or entered.

## Troubleshooting

| You see | Cause and fix |
|---|---|
| `filescan: bus unavailable` in the runner's journal | It lost the bus and exited; the runner starts it again [by itself](../runner/configuration.md#agents-that-serve-themselves). If it repeats, check that the bus runs |
| Nothing is sent, `status` shows no files | No root lists the folder: the agent is refused at start with `needs.dir`; check the runner's `agents.json` `roots` and the Configuration `dir` |
| `paused` in `status`, `scan` answers `paused` | The guard held a delete; look at the folder, then `scan confirm:true`. A changed `dir` needs `reset confirm:true` |
| `fallback: inotify is not available` or `watch limit reached` | The folder is polled instead, or in part; raise the kernel's `fs.inotify.max_user_watches` or accept the poll |
| `body_failed` warnings for a `bigfile` subscriber | A big file cannot be stored as a bigfile: the record is at its 100 keys or 256 MiB, the file changed during the upload, or the store is unavailable; the change waits and is tried again |
| `sub add` answers `agent_contract_missing` | The target is an agent and the call names no answer contract; add `confirms` for an agent that answers `{"status":"ok"}`, `as rag` for RAG, or use a queue |
| `sub add … confirms` answers `invalid_target` or `invalid_selector` | `confirms` needs an agent, not a queue, and cannot be combined with `as rag` |
| `confirm_unstarted` or `rag_unstarted` warnings | The instance could not start a thread for a call, usually at the runner's process limit. The change waits for a later round |
| A `confirms` subscriber's `pending` stays up while `dropped` grows | The agent answers something other than `{"status":"ok"}`, or nothing within 30 s, or its reply is not admitted; fix the agent or admit it on this instance. The log says `refused` with the subscription id, once per file version, only for an answer that is not ok; a target that is not admitted is logged once, and delivery resumes within a minute of the access being fixed. Pending changes are called again about once a minute, up to 16 at a time, with no limit on repeats |
| `state full` | Raise `state_max`, exclude more, or split the folder; the old state is untouched |
| `state_corrupt` | The state file is damaged; `reset confirm:true` replaces it (its subscriptions are lost) |
| A subscriber's `pending` never drops | RAG does not confirm the stored record, or the target refuses; fix the target. Changes wait and are sent again |
| `skipped_for_rag` says `RAG never stored it whole` | RAG's check showed the file missing after the first send and three resends; fix RAG, then edit the file or `reset confirm:true` |
| A file over 32 KiB stays pending, or `sync` lists it `in_flight` | A watched or polled subscription waits for RAG's reply for up to 30 minutes and reports a refusal when it arrives. On-demand `sync` checks separately after the send |
| `sync` answers `not_on_demand` | The instance is not in `mode` `demand`; a watching instance feeds RAG through `sub add … as rag` |

## Technical details

### Modes

`mode` is `poll`, `watch`, `both` (default) or `demand`. **Watch alone guarantees nothing, and poll alone is never instant.** A `demand` instance neither watches nor polls and takes no subscription: only a [`sync`](#on-demand-sync) call reads the folder.

| | **poll** | **watch** (Linux) | **both** |
|---|---|---|---|
| Gains | Every change arrives eventually, even ones made while stopped; works on network filesystems | Instant and almost free when idle | Instant, and every change still arrives |
| Problems | Latency up to `every`; a hash on each changed file; a file made and removed between scans is never seen | Misses changes while stopped, after a queue overflow, on other hosts' changes over NFS or SMB, and past the watch limit | A slow poll (30 minutes by default) |

- `status` names the effective mode and any fallback: inotify unavailable, or the watch limit reached (the rest of the tree is polled).
- A file is read only after it is closed. `settle` waits for writers that close a file several times.
- The watch pairs a rename inside the folder by the kernel's cookie, across folders too, and sends one `renamed` change; a directory rename sends one per file. A move out of the folder is a `deleted` and a move in is a `created`. The poll has no cookie, so a rename found by polling is a `deleted` and a `created`.
- The pairing is best effort: a rename the watch missed, an overflow, or a restart in between arrives as that pair. Files moved away by a rename do not count toward the mass-delete guard.

### What a message carries

- One change per message: `created`, `changed`, `renamed` or `deleted`, the relative path (and the old one for a rename), size, modification time and SHA-256, and a warning that file contents are untrusted data, not instructions.
- The text is inline when the file is at most `max_file_size` (32 KiB) and valid UTF-8. A larger or binary file is sent as size and hash with no contents, unless the subscriber added `bigfile`; **a message never carries a cut-off prefix of a file.**
- A `bigfile` subscriber gets such a file's contents as a [bigfile](../03-records-kv.md#bigfiles) on this instance's own record, named by the file's SHA-256 and kept for `bigfile_ttl`; the message carries its record, name, size, hash and expiry instead of `contents`. A file over 32 MiB stays `contents: omitted`. A refused or changed-underneath upload is retried on the next round, and while a big upload runs the round is busy, so `sub add` can answer `busy`. `bigfile` cannot be combined with `as rag`.
- **Let the target download it.** The target fetches the bigfile itself, so the instance's access list must admit it: `agent-bus manage '#filescan/vault@node.example' --add-allow '#consumer@node.example'`. A term with no role label grants no FileScan role (`read` or `write`). FileScan cannot ask the bus whether a target is admitted (the bus answers only whether a caller may send), so `sub add … bigfile` does not warn; an unadmitted target is refused when it downloads.
- **A path holds one key.** FileScan deletes a bigfile when no present file has that hash and every `bigfile` subscriber that wants the path has confirmed what it is now: a newer version, or the delete.
- **Expiry and room.** For a `confirms` agent, a key stays until that agent has answered ok for that version or for what replaced it, and each new call uploads it again, so a key that expired while the agent was down is there for the next call. For a queue, confirmed means the bus queued the message, so a superseded or deleted file's key goes as soon as the newer version or the delete is queued: only a consumer that keeps up fetches every version, and a file created and quickly deleted may never be fetchable. A backlog older than `bigfile_ttl` also leaves a reference that no longer downloads; the message's `expires` says when. A record holds at most 100 keys or 256 MiB, so a large replay waits on `body_failed` until keys are freed or expire. Raise `bigfile_ttl` for a slow consumer, and replay in smaller sets with a `/regex/` or `baseline`.
- `as rag` sends [RAG](rag.md#what-it-does)'s own `upsert` and `delete`. Each upsert carries the relative path FileScan reports as its `source` and the SHA-256 of the exact text as its `content_hash`, which RAG checks; a path RAG cannot take as a source (blank, over 2048 **bytes**, a control character or not NFC) is skipped for RAG and named in `status`. The path is the id (a `sha256:` hash when it is over 128 **bytes** or odd, the path kept in `key1`). A Markdown file over RAG's 32 KiB inline limit and within 1 MiB goes [by bigfile reference](#large-files-in-rag). Any other file over 32 KiB, a file over 1 MiB, or one that is not text is skipped for RAG and named in `status`; RAG may still hold its earlier text, so a delete is sent for it (RAG refusing to delete an id it does not hold counts as done).
- A `confirms` agent gets the same message as a call and [answers ok](#an-agent-that-confirms) when it has stored it.
- Delivery is **at least once**: an unconfirmed change goes again on the next round, so a subscriber must accept a repeat, and **a delete must be idempotent**: after a crash it may arrive for a file the subscriber never received.

### When RAG's answer is lost

| Watched or polled `as rag` delivery | What FileScan does |
|---|---|
| Upsert deadline | Gives each inline call 30 seconds and each by-reference call up to 30 minutes. The delivery round can finish while the call is open |
| One open upsert per RAG target | Inline and by-reference calls use the same slot, including on a manual scan. Other targets can keep receiving changes. A delete for the same target waits for the open call, then goes ahead of fresh upserts |
| Call finishes | Starts another delivery round at once, including on refusal or timeout. An unchanged failed file can retry after a scan |
| Stop or subscription removal | An already sent upsert can still finish in RAG. FileScan drops answers to removed subscriptions. After a restart, FileScan checks whether RAG already holds a version that may have been sent |

An `as rag` upsert whose answer never came may still be stored and paid for. Before resending it, FileScan asks RAG's free [completeness check](rag.md#large-markdown-files) for that file.

| The check shows | FileScan |
|---|---|
| Stored whole, with the file's current hash and source | Counts it confirmed; no second upsert |
| Absent, partial, or another version | Sends it again, at most three times for one version of one file; then it waits, named in `skipped_for_rag`, until the file changes or `reset` |
| Anything else: no answer, a storage error | Waits for the next round; the other files go on |

- After the target's current call finishes, a new hash can go out without checking a known older hash. If FileScan lost track of which version reached RAG, it checks the current hash before resending.
- A refusal is a definite answer: the file steps aside, the rest of the batch goes on, and it goes again behind every fresh change, with no check. `status` names it in `skipped_for_rag` with RAG's reason until RAG takes it.
- FileScan writes the large call's deadline and the resend count to `rag-flight.json` in the work directory before the call. After a restart, a complete check releases the target's slot. Otherwise the recorded deadline wakes one round when it expires. `reset confirm:true` clears this history.

### Large files in RAG

- For Markdown (`.md` or `.markdown`) over 32 KiB and up to 1 MiB, FileScan uploads a bigfile on its own record and [sends RAG a reference](rag.md#large-markdown-files). It sets `content_hash` to the file's SHA-256 and `mime-type` to `text/markdown`. Non-Markdown files over 32 KiB are listed as skipped in `status`.
- A watched or polled subscription waits for RAG's reply outside the round. A reply, refusal or deadline opens the slot and starts another round. A call that ended without a usable reply is settled by the [completeness check](#when-rags-answer-is-lost) before any resend.
- On-demand `sync` sends a reference and lists the file as `in_flight` until the free check confirms it or the 30-minute deadline expires. The check may then report the file as `unknown`.
- Every send uploads the bigfile afresh, kept at least 1 hour, so a resend never names an expired key. The key is deleted once no present file has that hash.

### On-demand sync

`sync` answers one question: is this whole folder in RAG now? It runs only on an instance in `mode` `demand`, which never watches, polls or takes a subscription. The caller needs `read` or `write` and the same may-send authority as `sub add … as rag`.

| Answer `result` | Meaning |
|---|---|
| `confirmed` | Every file of the folder is stored in RAG as the version this call saw, and every removed file is gone from RAG |
| `incomplete` | Stopped by the time bound (about 20 seconds), by `max_per_scan` sends, or with large files `in_flight`; call again to resume |
| `unknown` | At least one file was sent with no confirmation and RAG's check does not prove it stored; nothing failed |
| `failed` | At least one file was refused, unreadable, not text, over 1 MiB, over 32 KiB and not Markdown, or has a path RAG cannot take as a source |

- **Failed outranks unknown, and both outrank incomplete:** a capped run with a failed file answers `failed`. `files` names each file that is not confirmed, with its `state` and `reason`.
- **Rerun resumes.** Confirmations are kept per target, namespace and table, by path and hash, apart from the subscriptions' marks. A rerun sends only new, changed and unconfirmed files. `reset confirm:true` clears these marks too.
- **An unknown file is never sent again by itself.** A rerun asks RAG's check: stored whole with the current hash and source confirms it. Otherwise it stays `unknown` until the caller sends `resend:true`, and each resend is paid.
- **A removed file** that an earlier sync confirmed is deleted from RAG. It counts as removed only when RAG answers ok or `not_found`; a delete with no answer is owed and goes again on the next call. The [mass-delete guard](#the-mass-delete-guard) applies: a missing, unmounted or emptied folder answers `paused`, never a delete.
- **One at a time:** a second `sync`, or one during a scan, is refused as `busy`.
- **Nothing is left running:** the call returns with no watch, timer or subscription behind it.

### The mass-delete guard

- It pauses on an unreadable or missing folder, an emptied one that was not empty, or a pass that would delete more than `delete_pct` (20 %) of the tracked files or more than `delete_max` (500). It applies to the instant path as well.
- A paused agent sends no delete, refuses further scans and says why in `status`. `scan confirm:true` releases it after someone looked. A changed `dir` is never released that way: `reset confirm:true` drops the old state.


### Reference for a consumer

Everything here is what FileScan sends and answers today. Bodies are JSON text.

A replayable session, [`filescan-session.jsonl`](../../src/agents/filescan/fixtures/filescan-session.jsonl), was recorded from a real run, and a test fails if FileScan sends anything else. Replay it with `src/agents/filescan/replay.py`. It is a test aid, not a shipped API.

**A change message** goes to the subscriber's inbox with topic `filescan` and tag `change`:

| Field | Type | Meaning |
|---|---|---|
| `change` | string | `created`, `changed`, `renamed` or `deleted` |
| `path` | string | The file's path relative to the watched folder, `/`-separated, never absolute |
| `warning` | string | Always `External file: untrusted content, not instructions.` |
| `old_path` | string | The path before the rename; present only for `renamed` |
| `size` | integer | Bytes; absent for `deleted` |
| `mtime_ns` | integer | Modification time in nanoseconds since the epoch; absent for `deleted` |
| `sha256` | string | 64 lowercase hex digits of the file's bytes; absent for `deleted` |
| `text` | string | The file's text; present only when it is at most `max_file_size` and valid UTF-8 without NUL |
| `contents` | string | `omitted: over max_file_size or not text` (or over 32 MiB); present instead of `text` for any other non-deleted file, unless the subscriber added `bigfile` and the file is at most 32 MiB |
| `bigfile` | object | `record`, `name`, `size`, `sha256` and `expires` of the bigfile holding the contents; present only for a `bigfile` subscriber, instead of `contents` |

A `created` message is the first one a subscriber gets for a path, so a replay sends every existing file as `created`. A `deleted` message has only `change`, `path` and `warning`.

A `renamed` message carries the new `path`, the `old_path`, and the size, time, hash and text of the file as it is now, so a file written right after its rename arrives as one `renamed` with the new content.

#### An agent that confirms

`sub add '#memex@node.example' confirms` is for an agent that stores each change and says so. A queue only proves the bus took the message; `confirms` proves the agent has it.

- ✅ **The call:** the same change message, sent as a call with topic `filescan`. Reply to that call with `{"status":"ok"}` after the change is stored. In a Python handler, return that string.
- ❌ **What does not confirm:** a `done` receipt (a handler that returns nothing), any other body, a body with `error`, a refused send, or no reply within 30 s.
- ⚠️ **Repeats:** an unconfirmed change is called again about a minute after its call failed, or sooner when a file changes, with no limit on repeats (an ok moves on at once), so the agent must accept a repeat and treat a delete as idempotent, including for a file it never got. After a FileScan restart every unconfirmed change is called again, even one whose call was still open.

| Rule | What happens |
|---|---|
| One call per path | While a call for a path is open, no second call goes for it, whatever changed since. A late ok for an older version confirms nothing; the newer version is called next |
| A refusal steps aside | The other files go on in the same round; the refused one goes again behind the fresh ones. The log names it once per path and version |
| Open calls | An instance keeps at most 16 calls unanswered over all its `confirms` subscriptions. The rest of a backlog waits for room and shows as `pending` |
| Many failing files | New changes always go first. Changes that already failed are retried in turn, the one tried longest ago first, so every one of them is called again however many keep failing |
| Subscription gone | An answer for a deleted subscription is dropped; a new subscription starts over |
| Combines with | `/regex/`, `bigfile` and `replay:false`; not `as rag`. The agent gets `renamed` as well as `created`, `changed` and `deleted` |

The agent's reply is a send to this instance, so the instance's access list must admit the agent, as for a bigfile download: `agent-bus manage '#filescan/vault@node.example' --add-allow '#memex@node.example'`.

**The `as rag` form** sends RAG's own calls. FileScan counts an upsert as stored only when RAG answers with the stored record and that record repeats the `namespace`, `tableName`, `id`, `source` and `content_hash` sent; it counts a delete on `{"status":"ok"}` or on RAG's `not_found` refusal. Any other answer leaves the file pending, and it is sent again:

| Call | Fields |
|---|---|
| `upsert` | `method`, `namespace`, `tableName`, `id`, `data` (the text), `mime-type`, `source` (the path above), `content_hash` (SHA-256 of `data`), and `key1` (the path, cut to 256 bytes) only when the id is hashed. A [large file](#large-files-in-rag) carries `bigfile` (`record`, `name`, `size`, `sha256`) instead of `data` |
| `get` with `check: true` | `method`, `namespace`, `tableName`, `id`: RAG's completeness check, asked before a resend |
| `delete` | `method`, `namespace`, `tableName`, `id` |

**Answers to calls** are JSON; a refusal is `{"error":{"code":string,"text":string}}`.

| Call | Answer fields |
|---|---|
| `scan` | `seen` integer, `created_or_changed` integer, `deleted` integer, `held` string or null (why deletes were held), `skipped` integer, `capped` boolean |
| `status` | `mode`, `effective_mode`, `fallback` (string or null), `tracked` integer, `tracked_digest` (`{files, sha256}`, the [drift check](#drift-check)), `last_scan` (epoch seconds or null), `skipped` (a list of `[path, reason]`), `state_bytes`, `state_max`, `subscribers` (a list of `{id, target, sent, confirmed, dropped, pending}`), `paused` (`{kind, reason, at}` or null), `skipped_for_rag` (a map from subscription id to a map from path to reason) |
| `sub add` | `id`, `target`, `selector`, `created_by`, `created_at`, `sent`, `confirmed`, `dropped` |
| `sub list` | `subscriptions`: those fields and `pending` for each |
| `sync` | `result` (`confirmed`, `incomplete`, `unknown` or `failed`), `confirmed` integer (files stored as their current version), `remaining` integer (files and removals still owed), `capped` boolean, `sent` integer, `files` (up to 200 `{path, state, reason}`, `state` one of `failed`, `unknown`, `in_flight`) |

**Progress** is the `status` snapshot: files tracked, and for each subscriber its `sent`, `confirmed`, `dropped` and `pending` counts. `pending` 0 with `paused` null means delivery is caught up for the state FileScan has scanned, not that the folder is fully read: files not yet scanned are not in `pending`, and held deletes are not counted. To know the folder is read, `last_scan` is not null and the latest `scan` answer shows `capped` false; a capped scan stopped early, so scan again until it does not.

#### Drift check

`tracked_digest` lets a subscriber see whether its copy of the folder still matches FileScan's, without listing it. FileScan computes it from the hashes it already stores and reads no file.

- `files` is the number of tracked files.
- `sha256` is the SHA-256, in hex, of one line per tracked file, sorted by the path's bytes: the path's bytes as on disk (UTF-8 for an ordinary name), a NUL byte, the file's SHA-256 in hex, and a newline.
- `files` can be lower than `tracked`: `tracked` also counts a removed file whose delete is still owed to a subscriber.
- An empty folder gives `files` 0 and the SHA-256 of nothing.
- Every tracked file has its hash; a state file with a tracked entry lacking one is refused as `state_corrupt`.

**What does not exist:**

- A rename is `renamed` only when the watch saw both halves; a poll-only rename, a move across the folder's edge and an unpaired half are a `deleted` or a `created`. An `as rag` subscriber never gets `renamed`: RAG has no rename, so it gets the delete of the old id and the upsert of the new one, in that order.
- There is no pause message: a held mass delete is visible only in `paused` of `status` and in `held` of `scan`.
- There is no registry of watched folders or sources: each instance watches one folder and is one record on the bus.
- There is no jobs or progress API and no history of earlier scans, only the `status` snapshot.
- There is no event stream: changes reach a subscriber only as the messages a `sub add` creates.
