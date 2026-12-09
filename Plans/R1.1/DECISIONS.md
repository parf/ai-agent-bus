# R1.1 decisions

## Recorded decisions

Migrated 2026-09-13 and split from the old R1 on 2026-09-30; the R1 rows are in [R1 decisions](../R1.0-Release/DECISIONS.md#recorded-decisions). Related historical rows are consolidated by their owning decision topic; original dates were not recorded consistently. An indexed target may still be pending implementation. The linked substance wins.

| Decision topic | Substance | Earlier rows |
|---|---|---|
| T-34 backing session: `agent-bus cli` and the Web Face chat use one runner-started `ab-*` tmux session (Codex, Claude Code or OpenCode) in the user-account runner, seeded with bus knowledge and the configured skills | [The backing session](ai-setup.md#the-backing-session) | Owner, 2026-11-03 19:31–19:42 |
| T-34 Web Face AI setup chat moves from R1; T-33 Markdown workflow stays in R1 | [Chat scope](ai-setup.md#web-face-chat) | Owner, 2026-11-03 |
| R1 cut scope: RT23, M.7, M.6b, RT11 RW10–RW17, RT19, MAC.3 and B.15 moved to R1.1 (Q299), retaining IDs | [Runner extensions](../R1.2/TODO.md#runner-extensions), [web additions](../R1.2/TODO.md#runner-web-additions), [capabilities](../R1.2/TODO.md#agent-capabilities), [cleanup](../R1.2/TODO.md#node-cleanup), [macOS](../R1.2/TODO.md#macos-sandbox) | Owner, 2026-11-01; [decision](../R1.0-Release/DECISIONS.md#recorded-decisions) |
| Runner backups (RT13 and RBK1) moved from R1 to R1.1; encrypted record export (RT29) stays in R1 | [backups](backups.md#scope), [acceptance](TODO.md#backups) | 2026-10-30 owner instruction |
| RBK1 restore names each package to reinstall; no origin record | [backing it up](backups.md#backing-it-up), [origins](FUTURE.md#where-each-package-came-from) | `#ab-lead1` (interim dir), 2026-12-02 |
| RBK1 encrypts only to the runner Owner's enrolled keys, served by a daemon route only that runner may call; no key in the call | [backup keys route](../../docs/09-daemon-api.md#people-groups-and-accounts), [backing up the runner](../../docs/runner/operations.md#backing-up-the-runner) | `#ab-lead1` (interim dir), 2026-12-02 |
| RBK1 archives `runner/` without agents' `work/` data | [backing up the runner](../../docs/runner/operations.md#backing-up-the-runner) | `#ab-lead1` (interim dir), 2026-12-02 |
| RBK1 writes the archive on the host and answers with its sidecar; restore is a local `agent-bus-runner restore` | [backing up the runner](../../docs/runner/operations.md#backing-up-the-runner), [restoring a backup](../../docs/runner/operations.md#restoring-a-backup) | `#ab-lead1` (interim dir), 2026-12-02 |
| RBK1 on macOS refuses by name without `age`; no new dependency | [macOS](FUTURE.md#runner-backups-on-macos-need-age) | `#ab-lead1` (interim dir), 2026-12-02 |
| Scope | [definition](README.md#scope) | D69 |
| R1.1 narrowed to four items on 2026-12-02 | [R1.2 decisions](../R1.2/DECISIONS.md#recorded-decisions) | Owner, 2026-12-02 |
| RD220 Ask AI shows the whole answer only; replaces RD195 (Q452) | [The panel](../../docs/user/ask-ai.md#the-panel) | Owner, 2026-12-03: "Whole answer only" |
| MACP1 faces on macOS run as one hidden role account (Q461) | [Setup and remaining gaps](macos.md#setup-and-remaining-gaps), [Mac setup](../../docs/platforms/macos.md#the-daemon) | Owner, 2026-12-04 |
| MACP1 browser reaches the Mac's Web Face over local HTTP by default; HTTPS through setup (Q462) | [Setup and remaining gaps](macos.md#setup-and-remaining-gaps) | Owner, 2026-12-04 |
| User install on macOS: a separate no-sudo mode in `~`, Mac only for now, security of the root mode accepted as off (Q466–Q469) | [User install](user-install/README.md#scope), [its decisions](user-install/DECISIONS.md#decisions) | Owner, 2026-12-04 |
| MACP1 Ask AI trusts the Mac's loopback admin MCP as on Linux, with no connection-time check (Q463) | [Risks and boundaries](macos.md#risks-and-boundaries) | Owner, 2026-12-04: "its all local - we do trust" |
| MACP1 Mac faces run with their role account's access and no confinement | [Risks and boundaries](macos.md#risks-and-boundaries) | Owner, 2026-12-04: "Ask AI - 100% user access; this is admin panel; no limitations; already discussed" |
| RD197 R1.1 adds Telegram inline buttons | [Buttons](../../docs/agents/telegram.md#buttons) | Owner, 2026-12-02 |
| RD198 macOS Ask AI requires tmux (Q433) | [Session start](ai-setup.md#how-the-session-starts) | Owner, 2026-12-02 |
| RD199 R1.1 adds the bundled Linear agent as its seventh item | [Linear](../../docs/agents/linear.md#what-it-does) | Owner, 2026-12-02 |
| RD206 R1.1 adds the admin MCP as its eighth item: a separate process bundled with the Web Face, at parity with it | [Admin MCP](admin-mcp.md#scope) | Owner, 2026-12-03 |
| RD207 The admin MCP takes the bus token in R1.1; OAuth and a public endpoint wait in R2.0 | [Clients and auth](admin-mcp.md#clients-and-auth) | Owner, 2026-12-03 10:15 |
| RD208 Batch AI operations move to post-1.1, after the R1.1 release; replaces RD196 | [post-1.1](README.md#post-11) | Owner, 2026-12-03 |
| RD243 A failed release tag is never moved: R1.1 is published as 1.1.2, after the `v1.1.0` and `v1.1.1` runs failed; the former R1.1.1 scope is post-1.1. Replaces the version in [Q136](resolved.md#Q136) | [Post-1.1](README.md#post-11) | Owner, 2026-12-07 on TG |
| RD209 macOS Ask AI runner lifecycle (Q432) | [Session start](ai-setup.md#how-the-session-starts) | Owner, 2026-12-03 |
| RD210 macOS Ask AI working-directory trust (Q434) | [Session start](ai-setup.md#how-the-session-starts) | Owner, 2026-12-03 |
| RD211 Desktop and headless layout selection (Q436) | [T-74 setup plan](TODO.md#t-74-desktop-and-headless-setup) | Owner, 2026-12-03. Clarification: layout selection applies to Linux. macOS always uses desktop. |
| RD212 Admin MCP skill delivery (Q437) | [Skills](admin-mcp.md#skills) | Owner, 2026-12-03 |
| RD213 Admin MCP authority (Q438) | [Shape](admin-mcp.md#shape) | Owner, 2026-12-03 |
| RD214 Admin MCP listener (Q439) | [Shape](admin-mcp.md#shape) | Owner, 2026-12-03 |
| RD215 Admin MCP parity scope (Q440) | [Scope](admin-mcp.md#scope) | Owner, 2026-12-03 |
| RD216 Admin MCP capability inventories (Q441) | [How drift is caught](admin-mcp.md#how-drift-is-caught) | Owner, 2026-12-03 |
| RD217 Admin MCP handling of Secrets and issued tokens (Q442) | [Secrets and tokens](admin-mcp.md#secrets-and-tokens) | Owner, 2026-12-03 |
| RD218 Ask AI CLI fallback (Q443) | [Admin MCP and CLI fallback](ai-setup.md#admin-mcp-and-cli-fallback) | Owner, 2026-12-03 |
| RD219 Ask AI may register agents (Q451) | [Admin MCP and CLI fallback](ai-setup.md#admin-mcp-and-cli-fallback) | Owner, 2026-12-03 |
| RD228 Ask AI acts with the person's full admin rights: every admin MCP tool, `agent-bus` verb and tool offered in person mode runs, only `--addr` is denied, and a destructive step waits for the person's yes in the chat; replaces RD222, RD225 and RD227 (Q450, Q456) | [Admin MCP and CLI fallback](ai-setup.md#admin-mcp-and-cli-fallback), [the guide](../../docs/user/ask-ai.md#changes-it-makes-and-what-it-confirms-first) | Owner, 2026-12-03 21:50, via #ab-dir: "Ask AI is an admin-only tool, max privileges". [RD222, RD225, RD227](../done/decisions-archive.md#web-cli-mcp-and-launchers) |
| RD242 Every Ask AI session, Claude Code, Codex or OpenCode, is `#bus/ask-ai-<login>`, one per person, a Personal agent the person owns with an empty allow list; its tmux session is that name with dots and colons as underscores, and on macOS only the release's own tmux runs it; replaces RD233 (J216) | [How a session is started](../../docs/user/ask-ai.md#how-a-session-is-started) | Found in the R1.1 release checks, 2026-12-06: tmux 3.3–3.6 (Homebrew, Debian, Ubuntu, Alma) rewrites dots in session names, so attach missed whenever the realm had a dot; #ab-dir decided the mapping, landed 726a5fe5. [RD233](../done/decisions-archive.md#ask-ai-session-names) |
| RD234 Ask AI works out of the box: it runs in its own work directory, pre-trusts it and answers the CLI's first-run questions itself, and `agent-bus cli` attaches to the session by name or starts it (T-95) | [How a session is started](../../docs/user/ask-ai.md#how-a-session-is-started) | Owner, 2026-12-05: "auto setup trust, and auto answer other questions", "customer want assistant work out of the box", "we should run ab in agent-bus folder" |
| RD235 An Ask AI session loads the person's own Claude or Codex profile with full access and nothing guards it: it is the person's admin shell, needed for setup tasks (Q449, T-78) | [What it can do](../../docs/user/ask-ai.md#what-it-can-do-and-what-that-means) | Owner, 2026-12-05, in QUESTIONS.md: "we need FULL access - it is needed for setup tasks; this is admin shell / session - thats intended" |
| RD230 Ask AI answers render as sanitized markdown and link `http` and `https` addresses; replaces RD223 (Q454, T-84) | [The panel](../../docs/user/ask-ai.md#the-panel) | Owner, 2026-12-03, asked twice: "render links as links". Risk: a link an AI wrote can lead to a phishing page or carry data in its query. Mitigation: `http` and `https` only, the host shown beside a label that hides it, a new tab with `noopener noreferrer`. [RD223](../done/decisions-archive.md#web-cli-mcp-and-launchers) |
| RD241 `setup --upgrade` accepts an older archive; the daemon refuses state in a newer format than its own, so the state format is a downgrade's limit; replaces RD231 (Q464, T-108) | [Downgrade](../../docs/07-setup.md#downgrade), [state format](../../docs/administration.md#state-format) | Owner, 2026-12-06: "downgrade - WHY we not allow this?", then "да" to the replacement |
| RD224 Ask AI runs the person's own CLI through its bundled launcher, with their login and full user access, on Linux and macOS; replaces RD194 (T-78) | [How a session is started](../../docs/user/ask-ai.md#how-a-session-is-started), [owner choices](resolved.md#ask-ai-on-the-persons-own-cli) | Owner, 2026-12-03. [RD194](../done/decisions-archive.md#web-cli-mcp-and-launchers) |
| RD237 An Agent's tokens and sessions survive an Owner transfer unchanged; Q129 stands (Q465, J192 not fixing) | [Q465](resolved.md#Q465) | Owner, 2026-12-06 |
| RD238 `git-install.sh` refreshes the bundled pack packages in each person's user runner, as that person, with an opt-out (Q402) | [DRF1](TODO.md#deploy-refresh) | Owner, 2026-12-06 |
| RD239 The MCP face stays on the current SDK and revisions until Claude and Codex support 2026-07-28 (Q425) | [K.37](../R1.2/TODO.md#mcp-latest-revision) | Owner, 2026-12-06 |
| RD240 The T-76 server install: realm `agent-bus`, web face on loopback through SSH forwarding, no new inbound ports, mdhouse serves `$HOME/mdhouse` to anyone on localhost (Q444–Q448) | [T-76 answers](resolved.md#t-76-server-install) | Owner, 2026-12-06 |
| RD244 `ab-agy` is the interactive launcher only; Web Face Ask AI for `agy` is deferred (Q473) | [AGY1](TODO.md#post-11-antigravity-cli-launcher), [Q473](resolved.md#Q473) | Owner, 2026-12-07 |
| RD245 `ab-agy` binds live push via a one-line `-i` bootstrap prompt posting the Language Server handle to `/bind`, rather than a `SessionStart` hook | [Architecture](ab-agy.md#architecture) | Owner, 2026-12-07 (spike on `agy` `cli-1.5.25`) |
| RD246 Batch jobs live in the key holders: `#ai` for prompts over OpenRouter, `#voyage` for RAG embeddings, with one shared job helper (Q427) | [A batch job](batch.md#a-batch-job), [Q427](resolved.md#Q427) | Owner, 2026-12-09 |
| RD247 Batch builds prompts over many items first, then bulk RAG on the same job pattern (Q428) | [BAT1](TODO.md#post-11-batch-ai-operations), [Q428](resolved.md#Q428) | Owner, 2026-12-09 |
| RD248 At expiry or cancel a batch job logs an error naming its unfinished items and drops them; nothing is resubmitted automatically (Q429) | [Expiry](batch.md#when-a-batch-expires-or-partly-fails), [Q429](resolved.md#Q429) | Owner, 2026-12-09 |
| RD249 Anyone `#ai`'s ACL admits may start a batch job, under a per-job cap on items and estimated cost checked before submit (Q430) | [Cost and limits](batch.md#cost-and-limits), [Q430](resolved.md#Q430) | Owner, 2026-12-09 |
| RD250 Batch is on for whoever may start a job; `#ai`'s user doc names the provider's 30-day retention (Q431) | [Cost and limits](batch.md#cost-and-limits), [Q431](resolved.md#Q431) | Owner, 2026-12-09 |
| RD251 `ab-agy`'s glyph is 🪐 (`-1`) / 🚀 (`-2`) with an amber/gold palette (Q474) | [Terminal appearance](../../docs/06-launchers.md#terminal-appearance), [Q474](resolved.md#Q474) | Owner, 2026-12-09 |
| RD252 Batch results are private to the job's caller: result pages in the agent's own KV, served only through `batch-get`, never a bigfile the allowed list can read | [Reporting back](batch.md#reporting-back) | Owner, 2026-12-09 (BAT1 slice 3) |

## Open

Unresolved choices live in [questions](QUESTIONS.md#open-questions).
The original wording and replies for settled choices are in [resolved questions](resolved.md#resolved-questions).

## History

Original wording and superseded choices are preserved in [decision history](../done/R0.8-MVP/done/decisions-before-rewrite.md#decision-history-before-the-documentation-rewrite). Original row identifiers are mapped in [migration evidence](../done/R0.8-MVP/done/document-migration.md#decision-mapping).
