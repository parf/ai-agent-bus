# R1.1 questions

<!-- AB: #ab-ceo -->

## Open questions

Only unresolved choices, in [agent markup](http://localhost:7777/mdhouse/doc/agent-markup.md). IDs keep their migration identity; missing numbers belong to another plan.

## Scope

- ⏸️ Q136 Final R1.1 scope
  - Context: [R1.1 scope](README.md#scope)
  - Settled by: the owner
  > 💬 👤parf (in chat, 2026-11-05) no open scope for R1.1 yet, maybe later; so far taking missing parts and fixing bugs/issues
  >
  > 💬👾 Deferred. Until it opens, work is 1.0.x: missing parts and fixes. The owner-approved T-35 (tab titles) and T-36 (`#ai` methods) continue; FileScan and DBSync wait on №Q334.

## Web Face AI chat

<a id="Q424"></a>

- ❓ Q424 What should Ask AI do on macOS until confinement is proven
  - The [confinement plan](ai-setup.md#session-confinement) keeps the user's Bus credential and account socket out of the AI session. The shipped Mac runner lacks the Linux sandbox and the person's user-account runner. An advisory launch would still need a supported per-user launch path.
  - ( ) Show Ask AI as unavailable on macOS until the same confinement, per-user login and push checks pass. 🌟
  - ( ) Allow an explicit advisory Mac mode if per-user launch works. Warn before start that prompt injection can bypass panel confirmation and act as the signed-in OS user. ⭐
  > 💡👾 Wait for equivalent confinement. Ask AI would otherwise offer a weaker confirmation guarantee on macOS.

<a id="Q426"></a>

- ❓ Q426 Which messages should Ask AI send for progress and recovery?
  - Details: S2.1 streams visible assistant text from Claude Code. Codex and OpenCode use the same contract when S4 adds their readers. The final answer arrives whole.
  - Format: Each message names the job and its increasing sequence number. With whole previews, each coalesced update carries the complete preview so far. The panel subscribes before fetching the owner-only job snapshot on first open. On reconnect, the subscription sends the latest job state, including any final answer, failure or interruption. The panel keeps the newest sequence and drops older or duplicate messages, even when numbers are skipped.
  - Acceptance: Reloading or reconnecting resumes the same job without resubmitting the question. With whole previews, dropping a progress update needs no extra fetch. The next update shows the complete preview, and the whole final answer replaces it.
  - Settled by: Owner, before S2.1 implementation.
  - Home: [Ask AI job progress](streaming.md#ask-ai-job-progress).
  - ( ) **Send the whole preview with each progress update.** Each update replaces the preview. Coalescing keeps the number of updates small, and any newer update is enough to catch up. 🌟
  - ( ) **Send only the preview change.** Appending text keeps live messages smaller. A revision replaces the preview, and a sequence gap calls for a fresh snapshot. ⭐
  > 💡👾 Pick whole previews. Coalesced updates keep traffic small for typical answers, and the newest update carries everything the panel needs.
