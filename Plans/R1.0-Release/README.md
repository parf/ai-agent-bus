# R1

## Scope

Partly built ahead of the release on the 0.8 line — shared locks in 0.8.66, Resource records in 0.8.70 and the key-value store in 0.8.77, roles in 0.8.110, the six client libraries in 0.8.100 and record tags in 0.8.143 ([done](DONE.md)); the [runner](../../docs/runner/README.md) has managed processes, per-agent controls, host-file editing and the unconfigured state ([waves](TODO.md#runner-waves)). The release's own scope: the pieces that make one bus a
connectable, installable building block — record-defined roles, its shared
extensions (locks, key-value, Resource records, method metadata), record tags, installable distribution, the runner, and the client
libraries. The selected [bundled agents](agents.md#what-moved-and-what-r1-adds)
are also R1 work.
Identity, AUTH, encryption, observability, operations, storage
backends and the peer registry are [R1.1](../R1.1/README.md#scope); the rest of
the tools stage is [R1.2](../R1.2/README.md#scope).

| Topic | Canonical knowledge |
|---|---|
| Installable distributions | [Release artifacts](distribution.md#release-artifacts) |
| Clean installation and canonical inputs | [Prerelease compatibility removal](legacy-removal.md#scope); part of R1, with current-format updates retained |
| AI-assisted installation and agent setup | [Pending final-release work](ai-setup.md#release-scope): Markdown workflow; Web Face chat is [R1.1](../R1.1/ai-setup.md#web-face-chat) |
| Federation | [Upstream mount](federation.md#upstream-mount), targets 1.0.x; the owner's go-ahead came on 2026-12-02 ([RD200](DECISIONS.md#recorded-decisions)); the first wave is built ([mounts](../../docs/03-records-mount.md#mounts)); chaining retired 2026-11-12 |
| Cron and at in the core | [Schedule in the daemon](cron-in-core.md#cron-and-at-in-the-core), moved from R1.1 on 2026-11-12; [RT35](TODO.md#cron-and-at-in-the-core) |
| Shared locks | [Shared locks](done/locks.md#shared-locks) |
| Key-value store | [Key-value store](done/kv.md#per-record-storage) |
| MCP Resource records | [Resource records](done/resources.md#resource-records) |
| Runner | Partly built, wave by wave ([runner waves](TODO.md#runner-waves)): [current user guide](../../docs/runner/README.md). Future scope: [runner](runner.md#runner), [configuration design](runner-config.md#where-an-option-lives) and [implementation](runner-implementation.md#what-the-runner-does) |
| Runners in the web face | [User journeys and checklist](runner/web-face.md#goal) |
| Record tags | [Classification and filtering](tags.md#classification-and-filtering) |
| Agents for the runner | [What R1 adds](agents.md#what-moved-and-what-r1-adds); the shared shape stays in the [catalogue](../R1.2/services.md#rules-they-all-obey) |
| RAG service | [RAG](rag/README.md#rag-service), built from agents as blocks; steps in [its TODO](rag/TODO.md#steps) |
| Record-defined roles | [Roles](../../docs/03-records-agent.md#roles) |
| Agent inbox access | [Consume authority proposal](agent-inbox-access.md#agent-inbox-access) |
| Daemon configuration | [RT22 approved plan](daemon-configuration.md#approved-plan) |
| Method metadata | [Method metadata](done/method-metadata.md#method-metadata) |
| Fetch response metadata and conditional reads | [Fetch plan](fetch-meta.md#fetch-response-metadata) |
| File scanner (FS.1–FS.3), moved from R1.1 | [FileScan plan](filescan.md#steps-and-estimate); [completed](done/filescan-dbsync.md#filescan) |
| Database sync (DS.1), moved from R1.1 | [DBSync plan](dbsync.md#steps-and-estimate); [completed](done/filescan-dbsync.md#dbsync) |
| Launcher tab titles (T-35) and `call --body`, moved from R1.1 | [completed](done/t35-and-call-body.md#launcher-tab-titles) |
| Good-agent checklist | [Three ways to run the same agent](agent-guide.md#3-ways-to-run-agents), then the minimum, suggested and optional checklist |
| Client libraries | [Current client guide](../../src/clients/README.md); [completed event examples](DONE.md#t-31-client-event-logs-and-subscriptions) |

Open choices are in [questions](QUESTIONS.md#open-questions); recorded choices
are in [decisions](DECISIONS.md#recorded-decisions). Execution prerequisites
are in [TODO](TODO.md#objective).
