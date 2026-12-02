# R1 resolved questions

📌 **TL;DR:** These are answered R1 questions with their original wording
and threads. The rules they set are in [decisions](DECISIONS.md#recorded-decisions).

## Resolved questions

<a id="Q423"></a>

- ✅ Q423 Should the user runner deploy shared-project agents from installed packages
  - [J143](runner.md#j143-package-digests-and-user-runner-deploys) found that one unrelated runner control moved two existing FileScan instances onto newly landed checkout code. FileScan's package is shared by `wiki`, `mdhouse` and `memex`.
  - With the checkout path, any edit under src/agents/shared (or the clients) restarts every checkout agent on the next reload.
  - (x) Install reviewed packages on this node's user runner, starting with FileScan. An explicit deploy updates all instances of that package. A checkout landing can wait for a deploy. 🌟
  - ( ) Keep running these instances from the checkout. Treat each reload or rereading control after a package or shared-code change as a deploy and warn the instance owners first. ⭐
  > 💡👾 Install reviewed packages. This gives mdhouse and memex a deploy hold and uses the same package replacement as the system runner. Coordinate the first FileScan cutover with the three instance owners.
  >
  > 💬👾 Owner via #ab-ceo, 2026-12-02: installed packages. The first FileScan cutover is coordinated with `#claude/wiki.3`, `#cx/mdhouse-cto` and the memex owner before it happens ([№RD193](DECISIONS.md#recorded-decisions)).

- ✅ Q422 Does R1 need a separate grant for independent Agent inbox readers
  - Evidence: The [Agent inbox audit](agent-inbox-access.md#live-inventory) found Allow-only fixture reads and no confirmed live delegate. The daemon does not record consumer and inbox together.
  - Settled by: owner, before changing Agent consume authority
  - (x) Ship without a delegate grant. Reopen the choice if a live user confirms they need an independent reader 🌟
  - ( ) Add a dedicated consume grant in R1 so independent readers can keep their own credentials ⭐
  > 💡👾 Ship without a delegate grant unless a live user confirms the need. Runner pools already consume as the Agent, and Queues already support independent consumers.
  >
  > 💬👾 #ab-ceo under owner delegation, 2026-12-01: selected 🌟. Only the Agent, its Owner and its Maintainers can consume an Agent inbox in R1. A dedicated consume grant is an R2.0 idea. Owner may revisit 2026-12-02.
