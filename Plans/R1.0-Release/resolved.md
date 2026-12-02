# R1 resolved questions

📌 **TL;DR:** These are answered R1 questions with their original wording
and threads. The rules they set are in [decisions](DECISIONS.md#recorded-decisions).

## Resolved questions

- ✅ Q422 Does R1 need a separate grant for independent Agent inbox readers
  - Evidence: The [Agent inbox audit](agent-inbox-access.md#live-inventory) found Allow-only fixture reads and no confirmed live delegate. The daemon does not record consumer and inbox together.
  - Settled by: owner, before changing Agent consume authority
  - (x) Ship without a delegate grant. Reopen the choice if a live user confirms they need an independent reader 🌟
  - ( ) Add a dedicated consume grant in R1 so independent readers can keep their own credentials ⭐
  > 💡👾 Ship without a delegate grant unless a live user confirms the need. Runner pools already consume as the Agent, and Queues already support independent consumers.
  >
  > 💬👾 #ab-ceo under owner delegation, 2026-12-01: selected 🌟. Only the Agent, its Owner and its Maintainers can consume an Agent inbox in R1. A dedicated consume grant is an R2.0 idea. Owner may revisit 2026-12-02.
