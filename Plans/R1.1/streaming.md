# Streaming answers

## Streaming

General streaming for long Bus answers remains an R1.1 scope candidate. Its
framing and client contract wait for owner approval.

## Ask AI job progress

The owner approved the approach on 2026-12-02. Build this in
[its own slice after T-73 S2](ai-setup.md#build-slices).
The runner reads the native output of the bound session. Claude comes from
the transcript, Codex from App Server events, and OpenCode from its event
stream. Send partial assistant text to the Web Face as numbered progress
messages for the same job. Deliver the final answer whole.

Keep the most recent jobs and per-session question audit on the trusted
side, bound to the authenticated owner. The user can see who asked and
what they asked. After a restart, a pending job with no surviving worker is
shown as interrupted. The panel subscribes before fetching the job on open
or reconnect, then merges the numbered updates with the current job so it
can show the first event and avoid duplicates.

Acceptance uses fixture runtimes. Acknowledgement appears before a held
final answer. A reconnect overlapping the first update and a reload during
delivery recover the same job and show each part once. A runner restart
shows an interrupted job to its owner. A second user cannot read or
subscribe to the job or its audit. The exact message form goes to the
owner with this slice.
