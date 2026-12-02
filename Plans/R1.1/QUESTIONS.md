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
