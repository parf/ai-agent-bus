# macOS sandbox

📌 **TL;DR:** A real sandbox for agents on the macOS runner, built behind the existing sandbox port. Today the macOS runner has no sandbox mode: it is not offered, and an explicit "on" fails loudly. Moved from R1.1 by the owner on 2026-12-05.

## MAC.3 sandbox

- **Path:** `src/internal/sandbox/`, shared with runner work.
- **Backend:** the system's own sandbox profile mechanism, behind the existing sandbox port.
- **Acceptance:** mirrors the Linux profiles; a mutant that lets a denied access through fails the owning assertion.
- **History:** deferred from R1 ([RD166](../R1.0-Release/DECISIONS.md#recorded-decisions), Q299), then held in R1.1 until the owner moved it here.
