# Plans

For executive summaries and major changes between stages, see the [version comparison](VERSIONS.md#mvp).

## Stages

MVP (R0.8) is released and archived, complete 2026-09-23. The 0.8 feature line closed at 0.8.243; program development continues on the odd 0.9 line. Release labels name scope, not separate program versions; [versioning](../CLAUDE.md#versioning) owns the shared version policy.

| Stage | Status | Knowledge | Work |
|---|---|---|---|
| R0.8 (MVP) | Released / done | [scope](done/R0.8-MVP/README.md#scope); [current docs](../docs/00-overview.md#guides) | [completed work](done/R0.8-MVP/TODO.md#constitution-conformance) |
| R0.8 web face | Released / done; the TypeScript face replaced the Go web in 0.8.50 | [web face rewrite](done/R0.8-MVP/web/README.md#web-face-rewrite) | [steps](done/R0.8-MVP/web/TODO.md#steps) |
| R1 | Partly built ahead of the release on the 0.8 line — locks, Resource records, the key-value store, roles, record tags, the six client libraries and the runner's waves M.1–M.11 ([done](R1.0-Release/DONE.md)); 0.9 adds bundled agents, routing, method metadata, human help and distribution packaging; distribution acceptance remains pending; [proxy federation](R1.0-Release/federation.md#upstream-mount) stays in R1, its first wave built | [scope](R1.0-Release/README.md#scope) | [prerequisites](R1.0-Release/TODO.md#objective) |
| R1.1 | Released as 1.1.2 on 2026-12-07 ([publication](R1.1/done/release-1.1-publication.md#release-112-publication)): Web Face AI assistant, streaming answers, macOS and runner backups; post-1.1 scope open | [scope](R1.1/README.md#scope) | [prerequisites](R1.1/TODO.md#objective) |
| R1.2 | Tools stage and the work moved from R1.1 on 2026-12-02 | [scope](R1.2/README.md#scope) | [prerequisites](R1.2/TODO.md#objective) |
| R1.3 | Exploratory, unscheduled | [scope](R1.3/README.md#scope) | [research](R1.3/TODO.md#objective) |
| R2.0 | Undecided or unassigned, no release commitment | [ideas](R2.0-Future/README.md#topics) | [questions](R2.0-Future/QUESTIONS.md#open-questions) |

Document ownership and plan lifecycle are in [working rules](../CLAUDE.md#working-rules).

The adopted [Team v2](Team.v2/README.md#team-v2) carried out most of the 0.9 development; its roles and operating workflow are documented there.

## How an item is written

Questions, decisions and tasks are list items with a glyph, an ID and fields —
not table rows, because only a list item can carry a thread, an answer form or a
selection. [Plan markup](rules/MARKUP.md#an-item) owns the form, the glyph set and the
conversion rule; it is this project's profile of
[mdhouse's item markup](http://localhost:7777/mdhouse/doc/agent-markup.md),
which mdhouse parses and writes back. Reference tables stay tables.
