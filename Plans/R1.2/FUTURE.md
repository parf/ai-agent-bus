# R1.2 future

📌 **TL;DR:** Follow-up not part of an R1.2 task. Each entry names what it would add.

## Logs page instance names

- On a daemon that does not pair a bare name with its realm spelling, the [Logs page](../../src/web/web-face/node.md#logs) would list a bare `#eventlog/x` and `#eventlog/x@realm` as two instances with the same short name. Today the daemon pairs them, so only one is visible (W1B, T-117 review).

## Client identity lookup

- The identity check's `/lookup` would share each client's deadline and answer shape. Rust's lookup takes the client's per-request default rather than the connect budget its `/status` uses (W2B). TypeScript raises an unparsable 200 as `UnexpectedAnswer` where the others call it a mismatch (W1B). Both are reviews of SN1's client change.

## Unmoved names

- The SN1 runs of 2026-12-10 moved every agent and service record. Left with `@parf.us`: old `#claude`, `#codex`, `#opencode` and `#agy` session records, cleaned up 2026-12-17 except `#claude/home-parf.28`, still in use then, which a rename on itself or its end removes.
- The gate uses the bare resource name `smoke-gate`. The daemon resolves both local spellings to one lock namespace (`src/internal/core/spelling.go`, `LockRecordOf`).

## Ask AI name binding

- Nothing binds `#bus/ask-ai-<login>` to `<login>`: another person could register the name first, and the login's own Ask AI start then fails on the owner refusal. It blocks that start but never hands over the session; the same held for the `@<realm>` form (W2A, review of the bare Ask AI session name).

## FileScan tracked-file listing

- Requested by memex, 2026-12-09: a subscriber with confirms cannot catch up on deletes it never received (a watch-only gap, a `reset`, or a subscription added later). Proposal: a read-only, paged `files [path:<prefix>]` call returning the tracked files (path, sha256, size, mtime) to an allowed subscriber. Its cheaper variant, `tracked_digest` in `status`, is done ([T-122](DONE.md#filescan-drift-check)); the listing stays here. Context: the mass-delete guard paused `#filescan/memex` (56 of 194) and memex could not see it.

## Edge runners

- Ask AI on an edge runner: its launcher expects the bus at `<dir>/bus.sock`, not the relay's socket (M.6b).
- Named and user-account runners aimed at a remote bus: only the host runner opens the relay today (M.6b).
- An agent run under another account, with the [root runner](root-runner.md#what-the-starter-is-today): the relay's socket is the runner account's, 0600, so such an agent needs its own socket or an explicit refusal at start (M.6b, RT19).

## Mail sent copy

- `#smtp` would also put each sent mail into the account's Sent folder over IMAP, for providers that do not file it themselves. Raised with T-126's header item and kept out of it (T-126, 2026-12-10).

## Bedrock S3 source

- Bedrock S3 source for documents over 4.5 MB, if the app asks: Converse also reads a document, image or audio block from `s3Location`, past its inline limits; `#bedrock` takes them only inline today (T-126, #ab-lead2, 2026-12-10).

## Dedicated runner token

- `--pass-token` under a sandbox: the token passed by name like a Secret value and the bus socket mounted in, proven under a real sandbox; refused today (T-127, #ab-lead2, 2026-12-11).
- `re` on `agent-bus reply`'s answers too (T-127). Landed: the runner's and `run`'s answers carry it, and a script agent [does not run on an answer](../../docs/06-dedicated-runner.md#script-agents) (J287).
- The standalone starter passing `--pass-token` to the `run` line it builds (T-127).

## Channel registration signal

- The [light client](light-client.md#the-shape) backend could read the Claude client's own record of whether it registered the message channel and report it in the session's status, so a session whose channel was refused is named at once instead of being inferred from missed pushes. The client sends no sign of this on the wire today (W2A, T-134).

## Single-agent restart

- A runner control could restart one agent without rereading every package. Today `restart <agent>` applies the host's files as `reload` does, so any other agent whose package changed restarts with it, including one linked to a live checkout ([controlling one agent](../../docs/runner/operations.md#controlling-one-agent); #ab-lead2, T-138 deploy).

## Nextcloud Talk

- A write that is answered with a 2xx which is not Talk's own would say that it may have been done, as a write without an answer does: a proxy can pass a request on and answer for itself. Today `post`, `react`, `edit` and `delete` only say to check `server` (T-150, 2026-12-24).
- Second tries of a refused login that got no answer would be counted, and the third would be the last. Today such a try is [taken back](../../src/agents/nc-talk/README.md#the-rules-that-must-hold), so behind a proxy that gives up before the server answers (Nextcloud 31 and older) each look for messages can cost one more refused login. The smaller choice is a line in the guide: a proxy in front of the server waits at least 25 seconds (T-150, #ab-lead2, 2026-12-24).
