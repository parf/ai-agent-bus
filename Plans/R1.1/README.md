# R1.1

## Scope

1. The [Web Face AI assistant](ai-setup.md#web-face-chat) (T-34/T-73).
2. [Streaming answers](streaming.md#streaming), paired with the assistant panel.
3. [macOS as a first-class platform](../R1.0-Release/macos.md#macos), with [T-70 sockets](../R1.0-Release/macos.md#t-70-local-sockets-without-configuration), the [T-71 team agent on the Mac](../R1.0-Release/DONE.md#t-71-team-agent-on-the-mac). The MAC.3 sandbox moved to [R1.2](../R1.2/macos-sandbox.md#mac3-sandbox).
4. [Runner backups](backups.md#backing-it-up).
5. [Telegram inline buttons](../../docs/agents/telegram.md#buttons): a session asks with choices and the tap comes back to it ([TGB1](TODO.md#telegram-buttons)).
6. [Linear](TODO.md#linear), a bundled agent for issue reads and writes.
7. The [admin MCP](admin-mcp.md#admin-mcp): a person's AI client administers the bus by URL, with that person's rights (T-75).
8. [User install on macOS](user-install/README.md#user-install): from a release into the home folder, no `sudo` at any step (T-89).

## Post-1.1

R1.1 is published as [1.1.2](done/release-1.1-publication.md#release-112-publication); the `v1.1.0` and `v1.1.1` tags have no release ([RD243](DECISIONS.md#recorded-decisions)). This scope follows it, with no version number yet ([RD208](DECISIONS.md#recorded-decisions)):

1. Main goal: the Ask AI panel on macOS, in the Web Face, after the CLI-only [S5](ai-setup.md#s5-macos-session) of R1.1 (owner, 2026-12-03).
2. [Batch AI operations](batch.md#batch-ai-operations): one prompt over many items and bulk RAG indexing through provider batch APIs ([BAT1](TODO.md#post-11-batch-ai-operations)).
3. [Antigravity CLI launcher (`ab-agy`)](ab-agy.md#antigravity-cli-launcher-ab-agy): run a live `agy` session behind a bus name with tools and pushed messages ([№AGY1](TODO.md#post-11-antigravity-cli-launcher)).

## Planning

Open choices are in [questions](QUESTIONS.md#open-questions); recorded choices
are in [decisions](DECISIONS.md#recorded-decisions). Execution prerequisites
are in [TODO](TODO.md#objective).

New identity, AUTH distribution, scoped credentials, encryption and their module
boundaries wait in [R2.0](../R2.0-Future/README.md#topics) (owner, 2026-11-05).
