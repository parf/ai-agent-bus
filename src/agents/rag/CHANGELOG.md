# RAG changelog

## 0.4.18

Starts on demand: runs only while a message waits or it has work. Skips a request past its deadline. A session's token goes to its own bus alone, also from a client library.

## 0.4.17

A request is carried out even when its sender can't be told, and the log says so. A request that got no answer may have been carried out: check before you send it again.

## 0.4.16

Accepts the bus's new `relayed` field in a request; nothing else changes.

## 0.4.15

Updated together with bus 1.1.26; answers and commands are unchanged.

## 0.4.14

Reads a bigfile only when the daemon admits the caller too.

## 0.4.13

Ships the client that checks its own-realm name through the daemon.

## 0.4.12

Finished bulk jobs are kept seven days, then removed by the poll; running jobs are never pruned.

## 0.4.11

Adds bulk_upsert from a JSONL bigfile through one #voyage batch; a caller-named bigfile must be on the caller's own record or one it manages.

## 0.4.10

Ships the client update that exposes reader counts without changing send.

## 0.4.9

Packages the large-document path for inline documents over eight chunks, matching classify to upsert, and omits an empty version from help.

## 0.4.8

Inline `upsert` uses batched storage when a document needs more than eight chunks. `classify` uses the same chunk limit as `upsert`, up to 256 chunks.

## 0.4.7

A misconfiguration answer names the missing field or the fix, a call into a table without prompts names the table and how to set them, and a block refusal gives the block's own reason.

## 0.4.6

Its bundled Python client waits at the bus for a reply or the next message instead of polling.

## 0.4.5

Its bundled Python client can keep schedules: timed messages fired by the bus.

## 0.4.4

A new picture in its own vivid colors.

## 0.4.3

Ships its picture, `agent.webp`: help names it with its hash, the `image` ask returns it, and the web shows it on the agent page and in lists.

## 0.4.2

Large Markdown files: `upsert` takes a `bigfile` reference up to 1 MiB, chunked by heading with per-chunk hashes, vector reuse for unchanged text, and heading-path and line citations; `get` with `check:true` answers a free completeness check. Existing records keep answering unchanged.

## 0.4.1

Add `count` (live records and records per label for a filter), `similar` (records nearest a stored record's vectors) and `complete` (endings of a typed word from stored text, through a prefix index `keyword_index` now creates), all free, and `classify` (labels for a text without storing it), one paid `#ai` call, off unless the new `classify` setting is true.

## 0.4.0

Rerank: `search` with `rerank:true` reorders its candidate window, at most four times `limit`, in one paid Voyage rerank call with the `rerank_model` setting.
A failed or invalid rerank keeps the unreranked order and answers `reranked:false` with a named `rerank_failure`; without a model, `rerank:true` is refused as `rerank_unavailable`.

## 0.3.0

Retrieve namespaced evidence with keyword, dense semantic or Qdrant RRF hybrid search.
Require source provenance and immutable namespace model bindings; refuse legacy data.
Add free static capabilities and manager-only namespace inventory and confirmed, resumable drop.
Refuse an embedding answer that names another model than configured (`model_mismatch`), for documents and queries alike; an answer naming no model is accepted.

## 0.2.0

Add keyword search: a `keyword_search` setting (`builtin` or `external`), BM25 ingest into a
`text` sparse vector, `search` over each record's live head, and `keyword_index` to add the
vector and backfill an existing collection. A half-built index and an exhausted search window
are refused rather than answered partly. Help, status and the other asks answer on an
unconfigured instance; a plain-text call is data and is refused until it is configured.

## 0.1.0

Add JSON CRUD, one-record classification and batched embeddings through bus blocks,
revision-safe replacement, scoped cleanup, prompt caching and bounded reads.
