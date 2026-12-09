# Agent capabilities

📌 **TL;DR:** Help is the starting point for discovering which extra asks an agent answers.
Packaged agents declare them in `agent.json`. The web probes only declared capabilities.

## Proposal

Every agent answers `help`. Packaged agents declare their extra asks as the `asks` array in `agent.json` and include that declaration in `help-json`. An agent without a manifest names its extra asks in its `help` answer. If the agent declares nothing, callers treat it as help-only. The web sends no status or other probe to that agent.

Q191 still applies. The web shows declared status only on the agent’s own page, while a visitor views it. It does no mass polling and `ab_ls` carries no agent status. The web offers restart on `failed` only. [Recorded decisions](DECISIONS.md#recorded-decisions)

[RT23 acceptance](TODO.md#agent-capabilities) follows that decision; today’s contract remains [agent self-description](../../docs/constitution.md#agent-self-description).
