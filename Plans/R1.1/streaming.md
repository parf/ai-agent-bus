# Streaming answers

## Streaming

General streaming for long Bus answers remains an R1.1 scope candidate. Its
framing and client contract wait for owner approval.

## Ask AI job progress

Build this in [its own slice after T-73 S2](ai-setup.md#build-slices).
The runner reads visible assistant text for the bound turn. S2.1 reads
the Claude Code transcript. S4 adds Codex App Server events and the
OpenCode event stream. Each coalesced progress message carries the
whole preview so far. The final answer arrives whole and replaces the
preview.

The Web Face panel shows only the whole answer (RD220,
[Q452](QUESTIONS.md#Q452)): the thread says the question is being worked on
until the answer arrives, and the preview never reaches the browser. The
runner and the launchers still produce previews; removing that path is
[T-83](TODO.md#web-face-ai-chat)'s next slice.

Keep recent jobs and the question audit on the trusted runner, visible to
the authenticated owner. The user can see who asked and what they asked.
An unfinished job with no surviving worker after restart is interrupted.

On first open, subscribe before fetching the owner-only job snapshot. On
reconnect, the subscription sends the latest job state, including a final
answer, failure or interruption. Each update names its job and increasing
sequence. Keep the highest sequence received for each job and discard older
or duplicate updates. A skipped sequence requires no extra fetch.

Acceptance uses fixture runtimes. Acknowledgement and progress appear while
the final answer is held. Dropping an update, reconnecting across the first
update or reloading the page recovers the same job without resubmitting it.
A restart shows the interrupted job to its owner; the panel shows no partial text for it. A
second user cannot read or subscribe to that job or its audit.
