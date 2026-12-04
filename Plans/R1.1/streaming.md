# Streaming answers

## Streaming

General streaming for long Bus answers remains an R1.1 scope candidate. Its
framing and client contract wait for owner approval.

## Ask AI jobs

A question is one job on the runner. It is accepted, then ends once: with
the whole answer, a failure or an interruption. No update carries partial
text, and the runner reads no transcript and takes no progress from a
runtime (RD220, [Q452](QUESTIONS.md#Q452)). The Web Face panel shows the
question as being worked on until the job ends.

Keep recent jobs and the question audit on the trusted runner, visible to
the authenticated owner. The user can see who asked and what they asked.
An unfinished job with no surviving worker after restart is interrupted.

On first open, subscribe before fetching the owner-only job snapshot. On
reconnect, the subscription sends the latest job state, including a final
answer, failure or interruption. Each update names its job and increasing
sequence. Keep the highest sequence received for each job and discard older
or duplicate updates. A skipped sequence requires no extra fetch.

Acceptance uses fixture runtimes. The acknowledgement appears while the
final answer is held, and nothing else does. Dropping an update, reconnecting
across the first update or reloading the page recovers the same job without
resubmitting it. A restart shows the interrupted job to its owner, with no
partial text. A runtime that still sends a progress packet ends its session,
and a saved or served job in the retired progress state or with a preview is
refused. A second user cannot read or subscribe to that job or its audit.
