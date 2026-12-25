# TODO R1.2

## Objective

Prepare the [tools stage](README.md#scope). Stage extensions are not started; completed catalogue entries are marked below, and remaining extensions wait on their R1 prerequisites.

Moved from R1.1 to R1 on 2026-11-11, shipped in 1.0.x: FileScan, DBSync, T-35 tab titles and `call --body` ([R1 TODO](../R1.0-Release/TODO.md#moved-from-r11)).

## Next step

Build [Declared record state](records.md#down-and-retired) first, then [Nobody is reading](records.md#coming-back-in-a-moment-is-not-one-of-them) ([decision](DECISIONS.md#recorded-decisions)). The [catalogue and scope questions](QUESTIONS.md#open-questions) stay open for the tools after them.

## Dependencies

| Candidate | Prerequisite | Acceptance to carry into its implementation task |
|---|---|---|
| ☑ [Slack agent](done/slack/TODO.md#tasks) | the TypeScript client; runner M.9 to be kept by the runner | built 0.8.137 ahead of the stage on owner request; deployed on the dev node with real tokens 0.8.156, 2026-10-17 |
| telegram, systemd, logwatch — moved to R1 | 2026-10-17, with the runner that keeps them | acceptance is [R1's](../R1.0-Release/TODO.md#bundled-agents); their design stays [here](services.md#the-catalogue) |
| ☐ Ordinary catalogue agents | Runner, ACL and configuration contracts | Deploy and call an agent using the published ordinary agent interface; remove a required interface capability and the exercise fails. Review the daemon diff to detect hidden special handling |
| ☐ [Desktop notifications](services.md#people-and-the-world-outside) | Ordinary catalogue agents | A call to `#notify@srv1` shows the notification on that host's own display; a caller outside the instance's ACL is refused by the daemon before delivery, and a send with no desktop session comes back as a refusal — an answer, not a no-reply |
| ◐ [osd, sound, tts, say and transcribe](services.md#the-desk-screen-sound-and-speech) | Ordinary catalogue agents; a plan naming the tools each host probes for | TTS, Say and Transcribe built (owner, 2026-11-24); osd, sound and local STT engines not planned (owner, 2026-11-10). A call to each on a test host does its one thing (an alert shown, a file played, speech written to a file, a file transcribed) through a fake tool that records it; a host without any supported tool answers with a refusal naming what is missing, never a no-reply; a caller outside the ACL is refused before delivery |
| ☐ [Voice agent](voice-agent.md#voice-agent) | TTS and Transcribe; [Q419](QUESTIONS.md#open-questions) | A spoken question through the chosen way in gets a spoken answer; a function call reaches its bus agent as the voice agent and a refused one is spoken as a refusal; a fake Deepgram session drives the test, and removing the voice agent's grant on a tool makes that call refuse |
| ☐ [Google Voice agent](voice-agent.md#google-voice) | Voice agent; a carrier number with live audio; [Q419](QUESTIONS.md#open-questions) | Calling the agent's number from the owner's Google Voice test line (numbers only in the node-local `local/voice-agent-testing.md`, never tracked) reaches the voice agent, which greets, answers one spoken question with a bus call and hangs up after the caller says goodbye; the call's transcript and cost are reported; a caller the instance does not admit hears a refusal; each live call is an owner-approved send |
| ☐ [Outside sign-in](oauth-login.md#sign-in-with-an-outside-provider) | [Q475](QUESTIONS.md#open-questions); a web face reachable at the provider's callback address | Against a loopback fake provider added by an administrator under an ID: a mapped account signs in and receives its own working token; an unmapped account, a forged or replayed callback and a removed provider are each refused with no token; skip the callback check and the forged-callback case fails |
| ☐ [Asana and Linear](trackers.md#work-trackers) | [Q420, Q421](QUESTIONS.md#open-questions) | Against a loopback fake of each service: find, read, create, update and comment return the service's answer; a caller without the write role is refused before any request; the token never appears in an answer or a log; a forwarded change reaches a subscribed queue. Drop the role check and the refusal test fails |
| ☐ Agent credentials | R1 token scoping | A narrowed credential calls its target and is refused elsewhere; disable target enforcement and the negative check fails |
| ☐ Record expiry | Lifetime and peer clock decisions | An inactive ephemeral record expires while a served record and a kept control survive; removing expiry or the served-record guard fails the appropriate check |
| ☐ Catalogue image | [R1 distribution](../R1.0-Release/distribution.md#container-runtime) and selected catalogue agents | From a clean host, the supplied command boots the image and calls a bundled agent without editing a file; omit a required installed service or break the supplied defaults and the call fails |
| ☐ Contact routing | MVP profiles, contact visibility and identity linkage decisions | Reach the configured contact using its selected route; deny a caller outside its visibility. Bypass visibility and the negative check fails |
| ✅ [Declared record state](records.md#down-and-retired) | Nothing; the authority, the states, their codes, the verb and the store rename are settled | A record declared down refuses a send with `409` and retired with `410`, each in its own words, and neither answers `404` or `500`. A retired name is held against a stranger registering it, and its owner or maintainers bring it back. Collapse the two answers into one code, let a retired name answer *no such name*, or let a stranger take it: each fails its own check. A backlog present when the state was declared is still there afterwards |
| ✅ [Nobody is reading](records.md#coming-back-in-a-moment-is-not-one-of-them) | U1–U3 settled ([decisions](DECISIONS.md#recorded-decisions)); the [all-reader count](../../docs/05-discovery.md#readers) is already available in the core | A send with zero readers is accepted and queued, reports zero, and says “no read is waiting on `<name>` now”. A waiting filtered read counts too; mounted names report no count. A call ends its wait early only after more than 30 seconds continuously at zero, and its message stays queued. A reader attaching during the interval resets it, and a live call still gets its answer. Mutants refuse the send, count only unfiltered reads, and let a live call give up early. |
| ☐ [Agent runtimes](services.md#agent-runtimes) | Ordinary catalogue agents, and a name and token for each runtime | **Hermes: accepted by [HRM](#hermes) alone, not here. OpenClaw: both directions, and each falsified alone.** OpenClaw, configured against the MCP face, calls a bus service it is allowed and is refused one it is not — widen nothing and the refusal must stay. A bus service sends to `#openclaw@srv1` and the agent's answer comes back to the sender. Point the runtime at a second name with fewer grants and the first exercise fails, which is what says the runtime is a principal rather than a door |
| ☐ Visitor IP on web-face edits — the face forwards the visitor's address and the audit log records it (Q128) | a trusted way for the face to state it, since the daemon sees only its socket | |
| ☐ [Additional storage backends](storage.md#backends) | SQLite persistence contract and exclusive database access implemented in 0.7 | [K.1.2](#storage-acceptance) |
| ☐ [Peer registry](registry.md#registry-sync) | Record authenticity and clock decisions ([Q5](../R1.3/QUESTIONS.md#Q5), moved to R1.3 on 2026-11-06; [Q367](../R1.3/QUESTIONS.md#Q367) asks whether the registry follows) | Peer-registry acceptance must exercise distinct nodes. |
| ☐ [Optional dashboard extensions](discovery.md#dashboard-extensions) | Required MVP dashboard acceptance; the AUTH, health, stats, federation and runner data each additional view reports | |
| ☐ MCP from agent metadata | R1's [agent method metadata](../R1.0-Release/done/method-metadata.md#settled-so-far) (RT9) | an agent's `tools/list` is generated from its `agent.json` methods, an enum becoming a JSON Schema `enum`; an MCP client calls a generated tool and gets the agent's answer (owner, 2026-10-19: "MCP later") |
The no-daemon-change criterion applies to catalogue entries; whether the whole stage can meet it is an [open scope conflict](QUESTIONS.md#open-questions).

## macOS sandbox

- ☐ MAC.3 [macOS sandbox](macos-sandbox.md#mac3-sandbox), moved from R1.1 on 2026-12-05.
  - Acceptance: mirrors the Linux profiles; a mutant that lets a denied access through fails the owning assertion.

## Hermes

- ☐ HRM [Hermes on the bus](hermes.md#hermes-on-the-bus), owner, 2026-12-25: the Hermes part of the [agent runtimes](services.md#agent-runtimes) row above, and the only acceptance for it.
  - Depends: [Q483, Q485](QUESTIONS.md#hermes-on-the-bus); a Hermes of its own in a sandbox; an [MCP face it can start](hermes.md#the-mcp-face-it-needs), which after GO.1 means a standalone command in the Go client.
  - Acceptance, Hermes to bus: a real Hermes, set up by configuration alone, calls one allowed agent and gets its answer; a second agent that does not admit it refuses. Give Hermes the grant and the refusal check fails.
  - Acceptance, bus to Hermes, against a loopback fake of its API: a task returns its answer to the sender; a failed run, the time limit and a stop are each reported as such; a caller outside the ACL is refused before any request; the API key is in no answer and no log. After a connection lost in mid-run, exactly one run exists and the sender gets its result or "unknown".
  - Acceptance, approvals: a waiting run says so; an answer through `#hermes-approve/<name>` reaches that run only; a caller that may send tasks but is not in that name's ACL is refused by the daemon; without an answer the run is stopped.
  - Acceptance, loops: a task sent under Hermes' own bus name to `#hermes/<name>` is refused by the daemon.
  - Mutants: send a run again after a lost connection, put the task sender into the approver's ACL, put Hermes' own name into the ACL of `#hermes/<name>`: each fails its own check.
  - Live: one task each way with the real Hermes; its model costs money, so the owner approves each paid run.

## Read-only service secrets

- ✅ SSR1 [Read-only service secrets](service-secrets.md#the-gap): a universal reader level: people read a record's Secret and Configuration (services first in mind) without changing them, the same rule for every kind; owner, 2026-12-05, "think through"; granted as an ACL role `user(secrets)` / `@group(secrets)` (owner, 2026-12-14). Owner, 2026-12-14: "do it right now; then test; release", docs updated with it. Reads are not logged in this cut (writes stay audited as today); read logging stays with Q73.
  - Acceptance: `bob(secrets)` or `@devs(secrets)` in a record's ACL lets bob read that record's Secret (`agent-bus secret`) and Configuration and nothing more: every write, ACL, Maintainer and record edit is still refused; a record that does not list the role gives nothing; works on 👾, 📡 and 👥; `secrets` is refused as an application role name; a mutant that lets the role write, or reads without the ACL entry, fails. Docs: ACL and private values say it.
  - State: built on `ab-w1b/SSR1`; result in [DONE](DONE.md#read-only-service-secrets).

## Windows CLI client

Owner, 2026-10-30; plan in [Windows CLI client](windows-cli.md#steps-and-estimate), owner answers in [decisions](DECISIONS.md#recorded-decisions), [Q268](QUESTIONS.md#windows-cli). MAC.1 has landed.

| ID | Deliverable | Acceptance and mutation |
|---|---|---|
| ☐ WIN.1 | The `agent-bus` CLI builds for Windows amd64 and reaches a remote daemon over pinned HTTPS ([plan](windows-cli.md#what-you-get)); daemon, runner, sandbox and launchers stay out | `GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build ./cmd/agent-bus` succeeds in the normal `go_checks` shard, and untagging one Linux-only file fails it. On a `windows-latest` CI job: `agent-bus --version` prints the version and a `build_info:` stamp; a request and a reply complete against an in-process pinned-TLS test daemon; a wrong fingerprint is refused with nothing sent; a missing `AGENT_BUS_ADDR` says it is required; a left-out subcommand exits non-zero naming itself. The Linux and macOS builds and their normal checks are unchanged. Mutants: drop the pin check and the wrong-fingerprint check fails; send the reply-context cache to `$HOME/.cache` on Windows and the cache-location test fails |
| ☐ WIN.1b | The same request and reply against a real daemon, from a Windows machine | Prerequisite: a Windows server the owner provides when it is due (ask `#ab-ceo` through the lead), and a reachable isolated daemon with TLS and a token; not part of WIN.1's acceptance |
| ☐ WIN.2 | `package.sh` writes `agent-bus-client-<version>-windows-x86_64.zip`; `release-verify` and the npm wrapper take it | the archive holds `agent-bus.exe` and no node program; `release-verify` passes it with the build stamp read from the binary, and fails an unstamped one; the npm platform package carries those checked bytes and passes its installed CLI checks, without a signing step |
| ☐ WIN.3 | `ab-claude`, `ab-codex` and `ab-opencode` start or resume a named session on Windows with the bus tools, from one Go module meant for every OS, no bun ([launchers](windows-cli.md#launchers-on-windows)) | On `windows-latest`: the module's tests pass; a binding lock taken twice is refused on the second; a stopped runtime leaves no child; `--take-over` is refused with its reason; `ab-claude` starts a fake Claude and the face lists and sends through a pinned-TLS test daemon. The same tests pass on Linux and macOS with no `GOOS` branch in the shared packages (a grep check of the shared packages for `runtime.GOOS`). Mutants: treat a held lock as free and the double-lock test fails; skip the process-tree stop and the child test fails; put a `runtime.GOOS` branch in a shared package and the grep check fails. Real runtimes on the Windows server follow in WIN.1b |

## MCP agents

| ID | Deliverable | Depends on | Acceptance and mutation |
|---|---|---|---|
| ✅ K.46 | The [MCP ask](mcp-agents.md#mcp-agents) lists the tools the caller may use. Slack applies that same authority to direct calls. The runner maintains the `mcp` tag at start and reload. | [Q178](resolved.md#Q178) settled; [K.42](../done/R0.8-MVP/TODO.md#agent-self-description) delivered | A valid, nonempty list adds the tag and `GET /ls?tag=mcp` finds it. Invalid or empty answers remove it, as does removing native help or disabling asks. A timeout or bus failure leaves it as it was. A plain Slack caller can neither list nor call maintainer methods. Mutants accept an invalid list, keep a stale tag, or bypass either Slack permission check. |

## Storage acceptance

Owner-assigned, pending. Preserve the task ID carried from 0.7.

| Task | Done when; mutation that must fail |
|---|---|
| ☐ K.1.2 Configure backend selection and add MySQL/PostgreSQL adapters | Implement the [backend contract](storage.md#backends). Run shared storage checks against real SQLite, MySQL and PostgreSQL, covering uniqueness, transactions, restart, failed commits, statistics batching, exclusive access across competing processes/hosts, backup/restore and performance. Ignoring backend selection, bypassing a transaction or allowing two daemons to serve the same database fails the corresponding check |

## Go-only client

Linux and macOS move to Go and bun leaves the client path (owner, 2026-10-30), before Windows ([№Q481](resolved.md#Q481)), through the [light client](#light-client). Design and cost: [Windows CLI client](windows-cli.md#r12-linux-and-macos-move-to-the-go-client).

| ID | Deliverable | Acceptance and mutation |
|---|---|---|
| ☐ GO.1 | The `ab-*` launchers and the Claude channel plugin on Linux and macOS run the Go launcher and MCP face; `agent-bus-ts` remains only for the web face; the npm client package, `package.sh` and `release-verify` ship and check the Go binaries | On Linux and macOS the launcher tests and the launcher smoke run against the Go module and pass with the TypeScript launcher removed from the launcher path; a worker's window restarts by name and resumes its own session, as `launcher.ts` does today ([J34](../issues/2026-10/2026-10-30.md)); `ab-claude --version` and the channel push work from a release archive with no bun installed. A soak of a week on this team's own windows with no regression. Mutants: point a shim back at bun and the no-bun check fails; drop the resume-by-ID and the resume check fails |

## Light client

Proposed 2026-12-22; [plan](light-client.md#stages). It splits GO.1, on Linux and macOS first ([№Q481](resolved.md#Q481)). Building LC.1 may start (owner, 2026-12-22); every session reaches the backend through a connector over the Unix socket ([№Q482](resolved.md#Q482)).

| ID | Deliverable | Acceptance and mutation |
|---|---|---|
| ✅ LC.0 | The [study](light-client.md#study-results): launcher jobs, direct connections, backend start, a new estimate; no product code | Every launcher job has a named home; for each of the four runtimes a trial, not a reading, shows whether it connects directly |
| ◐ LC.1 | The [backend](light-client.md#the-shape), started on demand, with the Claude channel connector. Built and on main (`e1847e777`, T-137), off for every session. Open: the opt-in switch S6, which waits for the owner; the Mac trial with two accounts; the soak | The existing face checks pass through it. Two sessions share it and each receives only its own messages; two connectors starting together get one backend; killing it loses no queued message and both sessions reconnect. Mutants: accept one session's proof for the other and the identity check fails; take a message while no session is attached and the loss check fails |
| ☐ LC.2 | Codex, OpenCode and agy on the backend | Each runtime's tools and delivery checks pass with no bun face running. Mutant: drop the route from a delivered message and the delivery check fails |
| ☐ LC.3 | `ab-*` [connectors](light-client.md#the-shape) on Linux and macOS | GO.1's acceptance, with its mutants; the terminal is restored after a runtime crash with the backend down |

## Federation

`RF` labels federation work moved from R1; it allocates no question IDs.

- ⛔ RF1 Federation chaining across distinct nodes
  - State: superseded on 2026-11-12 by the [upstream mount](../R1.0-Release/federation.md#upstream-mount), which targets 1.0.x ([RD181](../R1.0-Release/DECISIONS.md#recorded-decisions)); moved from R1 on 2026-10-17 (№Q137)
  - Depends: the owner taking federation off hold; R1.1 signed AUTH generations, pinned peer keys and [registry contracts](registry.md#registry-sync); the namespace choice is settled (№Q20)
  - Acceptance: exercise discovery and calls across distinct daemon nodes, including local shadowing and unresolved fallthrough; a single-node exercise does not satisfy this task
  - Mutant: disable the upstream lookup and the cross-node call must fail
  - Home: [chaining](federation.md#chaining), [scope and namespace decisions](../R1.0-Release/DECISIONS.md#recorded-decisions)

## Discord

Owner-moved from R1 on 2026-10-30 ("move discord to 1.1"), then to R1.2 on 2026-11-05 ("discord => 1.2"); the task ID is preserved.

- ✅ B.27a Discord: approved methods, Configuration and gateway implemented on `ab-w1c/B27a`, fake-provider and private-bus acceptance; [guide](../../docs/agents/discord.md#discord), [plan](discord.md#discord-agent-b27a), [evidence](../R1.0-Release/DONE.md#b27a-discord). Owner application/server choice [Q244](QUESTIONS.md#messaging-agents) remains before live deployment.
- ⏳ Ship Discord in R1.2 (B.27a follow-up): add `agents/discord/package.sh` back to `src/agents/package.sh` and the file list in `src/cmd/agent-bus-setup/package_install.go`, and turn the packager test that refuses a discord tree into one that requires it
  - Acceptance: the R1.2 archive holds the discord tree and setup accepts it; the check that the R1 archive holds none is replaced, not deleted

## Messaging agents

- 🔨 T-150 Nextcloud Talk (NC Talk), `#nc-talk/<instance>` (owner approved, 2026-12-23; T-152 renamed it from `#talk`, owner, 2026-12-24): an ordinary account and long polling, text only
  - Built: v1, [the guide](../../docs/agents/nc-talk.md#what-it-does); event kinds in the shared subscription rules, and [the agent's edits, deletions, reactions and members](../../docs/agents/nc-talk.md#edits-reactions-and-members); `react` on any message, and [`edit` and `delete` on a session's own posts](../../docs/agents/nc-talk.md#edit-or-delete-a-post)
  - Not in scope: reactions to other people's messages as events, people who came by a public link, guests, files, calls
- ⏳ B.27b Google Chat, moved from [R1 B.27](../R1.0-Release/TODO.md#bundled-agents) (owner, 2026-11-01: "we need corp acct. cant use personal")
  - Builds: the [Google Chat plan](google-chat.md#proposed-methods-for-approval); technical choices decided
  - Depends: a corporate Google account and project ([Q247, Q248](QUESTIONS.md#messaging-agents))

## Runner hardening

Owner-moved from R1 to R1.1 on 2026-11-01, then to R1.2 on 2026-11-06; M.14 and Q276–Q280 keep their IDs.

- ⛔ M.14 Runner hardening — T-18b, **plan only; owner approval required before code**
  - Details: The owner named runtime-file exposure, self-serving bus access and host sharing policy; live `jsonl` work-size checks and a finite CPU default are **added from T-18 review, owner to confirm**. No mechanism or implementation is selected.
  - Depends: the five open policy questions, [Q276–Q280](runner-hardening.md#questions)
  - Home: [proposal](runner-hardening.md#runner-hardening-proposal)

| Boundary | Falsifiable acceptance after approval |
|---|---|
| 1. Runtime files | Put distinct readable markers in this agent's package, an unrelated sibling bundle under `/usr/local`, and an unrelated host directory. An approved representative agent still starts and reads its required runtime/code; unapproved sibling and unrelated markers cannot be read. Writing the runtime or package is refused, while own-work writes succeed. Repeat for per-message, `jsonl` and self-serving forms |
| 2. Self-serving bus access | A self-serving fixture receives and answers one correlated call and performs each approved supporting operation. Attempts at an unapproved operation and access to another account's socket fail without effect. Exercise the owner-approved IP behavior separately, including attempts to bypass any required restriction. An ordinary per-message child gains no bus access from this change |
| 3. Inbox sharing | Test host `share=false` and `share=true` on two readers: the first refuses a conflicting reader, the second admits sharing and handles every sent message once with no loss or duplicate. Exercise runner-issued reads and the owner-selected self-serving scope, then change the setting on reload and assert the approved transition, including in-flight work |
| 4. Work-size checks — **added from T-18 review, owner to confirm** | Keep a `jsonl` process alive, grow its work directory one byte past the approved limit, and assert the approved over-limit response within the approved deadline without a restart/reload trigger. Check work below the limit still succeeds and all processes in the pool count toward the same boundary |
| 5. CPU default — **added from T-18 review, owner to confirm** | Run a busy agent with no CPU override and measure that its whole process group stays within the approved finite default over the approved observation window/tolerance. Check explicit overrides and reload follow the approved policy; a second agent remains able to answer a bounded probe |

The question answers must state observable allowed/denied operations, bounds, transitions and compatibility requirements before implementation acceptance is final. They choose **policy**, not a technical mechanism. Tests use sandboxed fixtures and harmless markers; no real host secret or live account socket is read. Removing each implemented boundary must fail its owning assertion, rather than a setup or build failure. Until approval, no code, runtime experiment or rollout belongs to this item.

## MCP call

[T-54 result and acceptance](DONE.md#mcp-call).

## MCP latest revision

> **Waiting for Codex and OpenCode.** Postponed from R0.8 on 2026-10-16. The
> MCP face stays on 2025-11-25 until Codex and OpenCode speak MCP 2026-07-28,
> and Claude Code delivers channels on it. On 2026-10-16 Codex 0.163.0 sent
> only a 2025-06-18 `initialize`, OpenCode 2.0.30 only 2025-11-25; Claude Code
> 2.1.302 tries 2026-07-28 first. Recheck on each client release
> ([measurements](../../docs/constitution.md#external-protocols)).

| ID | Deliverable | Depends on | Acceptance and mutation |
|---|---|---|---|
| ☐ K.37 | The MCP face speaks only the latest MCP specification, under the [2025-11-25 exception](../../docs/constitution.md#external-protocols) until then (Q143). The v2 SDK (`@modelcontextprotocol/server` 2.2.0) serves 2026-07-28 and refuses a 2025 `initialize` with -32022 | Claude Code delivering channels on 2026-07-28; Codex and OpenCode speaking it | the face and its smoke checks negotiate only 2026-07-28; a 2025 `initialize` is refused; push reaches Claude Code on that revision. Pinning the old SDK or accepting an old revision fails the check. Recheck the clients on each release |

## Runner extensions

Moved by [Q299](../R1.0-Release/DECISIONS.md#recorded-decisions), owner, 2026-11-01.

- ✅ M.6b Edge runners as `#runner@<host>` ([decision](DECISIONS.md#recorded-decisions), [plan](runner.md#edge-runners)). [Landed](DONE.md#edge-runners).
  - ⏳ Live check, pending a second box: setup on that box installs `#runner@<host>` against this bus with the token piped over ssh, and a sandboxed agent there calls the bus through the relay.
  - M.6a sharing and hostname reporting stay in [R1](../R1.0-Release/TODO.md#runner-waves).

- ⏳ M.7 Named hosts (audit 2026-10-30: the network is on or off, nothing filters hosts)
  - M.7a the mechanism is chosen and its format approved (owner question); M.7b the proxy and the no-route bypass check (L)
  - Builds: the filtering proxy for `needs` hosts
  - Acceptance: a named host is reached and another refused; bypassing the proxy has no route
  - Mutant: set with the mechanism (M.7a): a request to a host outside the list reaches it, and the no-route bypass check passes without the proxy.
  - Home: [named hosts](runner.md#named-hosts); [open policy](QUESTIONS.md#runner-extensions).

- 💡 RT37 A real macOS sandbox for runner agents (owner, 2026-12-05, T-100): [a macOS sandbox](runner.md#a-macos-sandbox); nothing designed or built. Acceptance, once designed: a confined agent on macOS cannot read outside its work directory, and `say` still reaches the sound server.

- 💡 RT19 A root runner that replaces the standalone starter (owner, [Q336](QUESTIONS.md#runner-extensions)): [approach](root-runner.md#what-the-starter-is-today) for approval, [open choices](QUESTIONS.md#root-runner); no format chosen and nothing built.

## Runner web additions

Proposals to prioritize after the minimum. RT11 RW10–RW17, moved by Q299, and RW4 and RW8, moved by [Q311](../R1.0-Release/DECISIONS.md#recorded-decisions); [topic](runner-web.md#useful-additions). R1 minimum and RW19/RW21/RW27 remain in [R1](../R1.0-Release/runner/web-face.md#acceptance-checklist).

- ✅ RW10 Search and filter agents by name, tag, state and refusal reason. Count visible matches before pagination. [Landed](DONE.md#runner-web-additions).

- ✅ RW11 Show observed running processes, capacity, queued work, failures and successful status refresh for visible agents. [Landed](DONE.md#runner-web-additions).

- ✅ RW12 Show effective sandbox/resource limits and warnings when protection is
  - Details: disabled, without implying settings the running version does not enforce.

- ✅ RW13 Explain configuration precedence and whether changes need reload or a
  - Details: process restart; provide a deliberate restart action when supported.

- ✅ RW15 Offer bounded, permission-checked logs and diagnostics when available,
  - Details: with secret redaction and a clear unavailable state. [Landed](DONE.md#runner-web-additions).
  - Decided 2026-12-09 ([row](DECISIONS.md#recorded-decisions)): the runner's managing `logs <agent>` call, then the agent page's panel.
  - Acceptance: the call keeps the last 200 lines or 64 KiB, masks private values and refuses a caller who does not manage the runner, each seen to fail under a mutant; the agent page shows it to a manager and says when it is unavailable.

- ✅ RW16 Add agents from installed packages/templates, then install/update/remove
  - Details: packages when the runner supports remote management. Keep removal and interruption behind consequence confirmations. [Landed](DONE.md#runner-web-additions).

- ✅ RW17 Recheck status after an action and show the resulting agent state; refresh
  - Details: without changing a separate agent editor or overwriting a newer action result. [Landed](DONE.md#runner-web-additions).

- ✅ T-120 Show a sandboxed agent's open-files limit beside its memory and processes. [Landed](DONE.md#runner-web-additions).
  - Details: the runner's `status` reports the `prlimit` open-files value it applies, in its `limits` with the others; promoted from FUTURE (owner OK, 2026-12-09). No behaviour change.
  - Acceptance: a sandboxed agent's status `limits` carries `files`, the value the runner applies, and the runner page shows it beside memory and processes; with the sandbox off there are no limits. A mutant that drops the field fails the runner test, and one that drops it from the page fails the web test.

- ⏳ RW4 Keep the runner's last observation and show it as stale when status fails (low priority)
  - Owner, 2026-11-02 (Q311): "ideally just ignore; our values are ~ good enough for most cases". Moved from R1; today a failed status shows the runner with its agents "not known".
  - Details: the web face keeps nothing between requests, so this needs a small cache; the full text and tests are in [the R1 checklist](../R1.0-Release/runner/web-face.md#minimum-checklist).

- ⏳ RW8 Mark which settings are saved but not yet applied (low priority)
  - Owner, 2026-11-02 (Q311): "ideally just ignore; our values are ~ good enough for most cases". Moved from R1; today the page explains that a saved change takes effect at the next runner reload.
  - Details: needs a per-setting comparison between the record and the running process; the full text and tests are in [the R1 checklist](../R1.0-Release/runner/web-face.md#minimum-checklist).

## Logs page

Owner, 2026-12-09 (T-117).

- ✅ LOGW1 Web face "Logs" page for browsing `#eventlog`. [Landed](DONE.md#logs-page).
  - Builds: a "Logs" entry in the left menu; the right pane lists entries newest first (time, level, log, text, id, repeat count); a top filter bar shaped like the agents page: each log name is a tag shown as "name count", toggled on and off, plus text search; level buttons are inclusive: `alert`, `warning+`, `notice+`
  - Read-only: no write, pull or clean, and no subscription controls on this page
  - Instances: supports `#eventlog` and every `#eventlog/<instance>` the viewer can see; the instance is a tag group above the log tags, each "instance count"; the page opens on the main `#eventlog` alone, other instances are off until selected; an entry shows its instance
  - Shows only what the viewer may read on each instance (Owner, Maintainers, `read` or `write`)
  - Acceptance: with two instances (`#eventlog` and `#eventlog/x`), each with two logs holding entries at each level, the instance and log tag counts match the entries shown, a role on one instance shows only that instance, `warning+` hides notices, a log tag toggles its entries, and a viewer without a role sees no log data; mutant: drop the role check and the no-role check fails

## Subscriptions section

Owner, 2026-12-09 (T-118).

- ✅ SUBW1 Agent page section "Subscriptions" on agents that offer `sub`, highlighted when it has active rows
  - Owner, 2026-12-09: the block appears only on an agent that supports subscriptions; it is highlighted (neutral accent, never red or orange) when the viewer sees at least one subscription, and stays quiet otherwise; an agent without `sub` shows no block; on the page it sits directly below the Status and Policy blocks
  - Same landing, owner 2026-12-09: the "Package settings" block moves to the left column and is wide
  - Builds: on the agent page, a section listing that agent's subscriptions from its `sub list`, read as the viewer: id, target, selector, filter, author, created, sent and dropped, and `reason` when invalid; a delete button where the viewer may delete (their own, or all for the Owner and Maintainers); an add form with target, selector and filter
  - One generic section for all helpers: the calls and listing come from the [shared subscription contract](../../docs/agents/subscriptions.md#the-shared-behaviour); only the selector is agent-specific text. Which agents offer `sub` comes from their declared asks once [RT23](#agent-capabilities) lands, until then from their help
  - Acceptance: on an IMAP and a Slack or Telegram instance, the section lists what `sub list` returns for the viewer; a viewer deletes their own and is refused another author's; an agent without `sub` shows no block; the block is highlighted only when rows exist; mutant: show every author's rows to a plain viewer and the own-rows check fails
  - State: landed in `0a6a170d`, read by W1B. The IMAP and Slack fixtures pin viewer-scoped listings and the agent’s refusal of another author’s delete.

## Agent capabilities

- ✅ RT23 Agent capabilities: every agent answers `help` (minimum); callers learn which further asks an agent answers before sending them (owner, 2026-10-26)
  - Plus an optional `status` an agent may declare; the web shows it and may offer actions based on it (owner, 2026-10-26)
  - Exposed to bus MCP users too: `status` as an `ab_send` ask, and the capabilities line read before other asks (owner, 2026-10-26)
  - Q191 settled: status only on the agent’s own page; no mass polling or status in `ab_ls`; the web offers restart on `failed` only ([policy](agent-capabilities.md#proposal), [decision](DECISIONS.md#recorded-decisions)).
  - Acceptance: the web record page and doctor send no ask an agent did not declare; an agent that answers only `help` costs one round trip and never a timeout
  - State: the declarations landed in `644efa79` and caller checks in `96e81534`, read by W1C. The Web Face fixture checks that a help-only agent gets one `help` call and no extra probe.
  - Home: [proposal](agent-capabilities.md#proposal).

## Node cleanup

- ⏳ B.15 Node cleanup with a lasting bound (built: `src/maintenance/node-cleanup.py` and its weekly timer ran on 2026-11-01; the one-week acceptance below is still open): [proposal and observation](node-cleanup.md#lasting-bounds), [RD110](../R1.0-Release/DECISIONS.md#recorded-decisions).
  - Acceptance: after one week of normal work, none of the Go build cache, shared Rust target, abrt crash dumps, old release versions, logs, backups or test `/tmp` leftovers has grown past its stated bound, and the disk report shows it. Review the stale-session list and back up the daemon before removing records; observation itself authorizes no timer or deletion.

## Calendar

Owner, 2026-11-03 11:04 EST: "todo - add "Calendar agent, add/edit/delete/subscribe/smart-query-with-cache"; 11:09: "in R1.1". Not planned: no plan, provider or acceptance yet, and no code until the owner approves a plan.

- ☐ CAL.1 Calendar agent: add, edit and delete events, subscribe to changes, and answer smart queries from a cache
  - Next: a plan in `calendar.md` naming the provider, what the cache holds and how it stays fresh, with steps, an estimate and falsifiable acceptance against a fake provider

Owner, 2026-11-10: "add to todo - apple & google calendar integration agents". Not planned; the same plan decides whether these are separate agents or providers behind CAL.1.

- ☐ CAL.2 Google Calendar integration agent
  - Next: in the `calendar.md` plan, the Google account authorization and how the token is stored and renewed, change notification against polling, and acceptance against a fake Google Calendar API
- ☐ CAL.3 Apple Calendar integration agent
  - Next: in the `calendar.md` plan, iCloud CalDAV with an app-specific password, how changes are noticed, and acceptance against a fake CalDAV server

## Alexa

- ☐ AL.1 `#alexa`: control Alexa devices from the bus by wrapping alexacli by codenamejason (Go CLI; repository link to be confirmed) (owner, 2026-11-01: "for 1.1 - alexa integration")
  - Builds: a runner agent around the alexacli Go binary: `devices` (list), and `say <text>` mapped to `alexacli voice-command`, so "turn on the kitchen light" works as text; Alexa+ text conversation where alexacli supports it; its direct smart-home API is still a work in progress upstream
  - Depends: an owner plan for approval first (methods, Configuration, which account); alexacli talks to Amazon through an unofficial API, so the Amazon session is the record's Secret and the agent must say when Amazon breaks it
  - Risks to settle in the plan: device commands act in the physical home, so every acting method is `[destructive]` and the allow list stays owner-only by default; credentials and refresh; Linux packaging of the binary (Homebrew on macOS)

## Agent images

- ✅ IMG.1 Every agent has an optional image, shown on the web (owner, 2026-11-07); plan: [agent images](agent-images.md#rules); owner answers 2026-11-11 ([№Q395](resolved.md#Q395)–[№Q398](resolved.md#Q398)); [№Q400](resolved.md#Q400) one house style
  - Builds: `image` in `agent.json` with its hash in help, validated by type, size, shape and path at `agent_pack`, at package load and at serve; the `image` ask, answered by the runner from the package beside `help` for a runner-served agent and by the shared helpers for a self-hosted one; one web route that reads a bundled agent's file from the installed pack first and otherwise asks, caching by hash; the field and how to make an image in the agent guide and create-agent prompt; 24 bundled images after the owner OKs the model and cost.
  - Done: `c8128571` (field, checks, help hash, the `image` ask, runner and helpers, web route and header), then the TypeScript agents, packaging, list thumbnails and the 24 bundled pictures made with `openai/gpt-5.4-image-2` (about $0.21). Live once deployed: the daemon (the ask), the web face, runners and agent packages.
  - Acceptance: a mutant per refusal, each failing an assertion that names it (absolute path, `..`, a symlink, SVG renamed `.png`, a 257 KiB file, a non-square image, a PNG and an AVIF header each claiming 60 000×60 000); the web serves a bundled agent's image from disk with no ask (a fixture agent that fails if asked); with the file absent from disk it asks, and a runner-served fixture agent's script never runs for the answer; an unchanged hash is not fetched twice and a changed one is; an offline agent with a cached image still shows it, one never fetched shows the placeholder; a maximal 256 KiB image fits the reply; the web serves with `nosniff`, a CSP and the sniffed type, and a viewer the agent refuses gets the placeholder; no test makes a paid call.

## Agent versions

- ✅ AV.1 Every agent has its own version and release date (owner, 2026-11-06); plan: [agent versions](agent-versions.md#rules); owner answers settled ([№Q393](resolved.md#Q393), [№Q394](resolved.md#Q394))
  - Builds: `version` and `released` in every bundled `agent.json`; a `CHANGELOG.md` per agent; `deploy-bump.sh` bumps each changed agent once per deploy and writes the pair; `--help`, `--help-json` and the web page show both; the pack fallback and `AGENT_BUS_BUILD_AGENTS_VERSION` go; [the doc edits](agent-versions.md#doc-edits).
  - Done: shipped in 1.0.54. Every bundled agent carries `version` and `released` in its `agent.json` and its own `CHANGELOG.md`; `.ai-team/deploy-bump.sh` bumps each changed agent once per deploy; help and the web show both (team 2 `ac7bf256`); [versioning](../../CLAUDE.md#versioning) and the `#ab-ceo` [role](../Team.v2/README.md#roles) state the rule.
  - Seeding: the first per-agent bump writes `version` and `released` into every `agent.json` at once, in one `#ab-ceo` deploy step, in the same deploy window as the code that adds the check ([first bump](agent-versions.md#first-bump)).
  - Acceptance: (a) `agent_pack` fails when any agent under `src/agents` lacks `version` or `released`: two mutants, one deleting `version` from one `agent.json` and one deleting `released`, each failing the assertion that names its field; (b) `deploy-bump.sh` sets `released` to the bump's UTC date for every agent it bumps and leaves an unbumped agent's pair alone; (c) the trigger, with two agents A and B: a change only to a `src/agents/shared` file that A declares in `src/smoke-map.json` bumps A and not B; a shared file neither declares bumps neither; a change to the bundled Python client bumps exactly the agents that bundle it; mutant: drop the shared-path lookup, and (c) fails on an assertion; (d) an agent whose `released` is not `YYYY-MM-DD` fails; `--help-json` of two bundled agents reports different versions after a deploy that changed one; an outside agent without them reports neither; a repackage leaves the pair unchanged; the Bun package tests assert the bundle's own pair; `grep -r "support/agents/VERSION"` finds only the pack-marker readers listed in the plan.

## Agents split

- ⏳ AS.1 Split the daemon and the bundled agents: the bundled agents pack moves to its own repository with its own SemVer (owner, 2026-11-02: "split Daemon and Agents - separate repo & semver for bundled agents pack")
  - Before: one shared version for every program and agent ([versioning](../../CLAUDE.md#versioning)); agents live under `src/agents/` and ship with the daemon
  - State: the repository question is settled by [Q331](resolved.md#Q331): one repository. The version part of Q331 is revised by [AV.1](#agent-versions): each agent has its own SemVer, the pack's is bookkeeping. Built:
    - The pack's own `src/agents/VERSION` from 1.0.0 and `src/agents/CHANGELOG.md` (`ee19a656`).
    - Agent-only selection: a change only under `src/agents/` runs that agent's checks and the pack contract (`aeef6364`). The gate gives such a landing an agents-only receipt (J117, in the untracked `local/gate.sh`).
    - The pack's PATCH is raised once at deploy by `#ab-ceo` through `deploy-bump.sh --agents-summary`, never by a landing (T-39 `abc512b3`, usage `d45471cd`). Readers: `#ab-w1b`; earlier deltas `#ab-w1b` and `#ab-qa1`.
  - Remaining:
    - ✅ The pack declares the daemon protocols it supports in `src/agents/protocol.json` (the two identity fields, equal to what the bundled clients speak), shipped in every package and the release layout; the runner refuses a pack agent the daemon cannot serve when it loads and reloads, by name, and never checks an agent of the user's own. Each client library's own check at connect remains the second line.
    - Whether a pack-only change gets its own image tag ([Q341](QUESTIONS.md#container-image-tags)).
  - Superseded by Q331: "its own repository" in the row and in its acceptance. Superseded by AV.1: "its own SemVer" for the pack, and the built pack version above, is deploy bookkeeping only.
  - Depends: an owner-approved plan first: what stays in this repository (daemon, runner, CLI, MCP, clients), which protocol versions the pack declares it works with ([client contract](../../docs/09-daemon-api.md#the-client-contract)), and how install, packaging and the smoke gate change
  - Acceptance: the pack builds, tests and releases from its own repository at its own version; a daemon release with no agent change bumps no agent version; the pack refuses a daemon whose protocol it does not support

## IMAP large transfer

- ⏸ B.31 IMAP large transfer — **deferred (owner, 2026-11-01): parked behind [B.32](../R1.0-Release/TODO.md#bundled-agents)**; no code. [Plan](imap-large-transfer.md#help-text); questions [Q281](QUESTIONS.md#imap-large-transfer)–Q287 (Q285 settled).
  - Builds: `part` in windows, `upload begin|put|status|abort` and `append --upload`, so mail and attachments up to 25 MB pass the 256 KiB answer and 1 MiB request caps; code in `src/agents/imap` only
  - Depends: [B.30](../R1.0-Release/TODO.md#bundled-agents) steps 2 and 4
  - Acceptance: [the plan's acceptance](imap-large-transfer.md#acceptance-for-the-todo-item)
  - Mutants: [the plan's list](imap-large-transfer.md#acceptance-for-the-todo-item)
  - Whether bigfile's IMAP part/append (`1a95ec19`) supersedes B.31 is the owner's later call.

## AI agent methods

- ☐ T-36 The [AI agent](../../docs/agents/ai.md) passes more of its provider's API through (owner, 2026-11-04: "if API have it - we provide it; our idea - transparent proxy"; 2026-11-05: "delay image only", then images too).
  - Builds, step 1: `models`, `model <id>`, `balance`, `key`, `embed`, and each `ask` reporting its tokens and cost. A method the provider lacks is refused with that reason.
  - Builds, step 2 (owner, 2026-11-05: "maybe we can do all"): image generation, with the image models listing and per-endpoint parameters and prices; every image goes to [bigfile](../../docs/03-records-kv.md#bigfiles) and the answer names it.
  - Status: step 1 landed at `db97076d` (1.0.2), step 2a at `c722581c` (1.0.4), step 2c at `2b5afd82` (1.0.5): `models` answers a table of context length, price per million tokens and input kinds, a filter word or `free`, `--json`, and the default in its last line. Step 2b landed at `1bdb1a34` (1.0.11), deployed: `#ai` serves itself as two kept processes, and `image` puts each picture into its own bigfile record for 24 hours and names it; with no image model configured it is refused before any provider call ([Q333](DECISIONS.md)). The image deadline landed at `2700a811` (1.0.13): `image` gets a 90 s ceiling, 75 s of it for generation, and a shorter `--wait` is refused by name.
  - Remaining: the 1.0.13 `#ai` package deploy by `#ab-ceo` (package, runner reload, `check-deploy`; no live paid `image` call); a working provider key from the owner (the deployed one answers 401).
  - Acceptance: every method decoded from recorded provider answers, no live paid call in tests; `embed` caps its batch below the bus message limit and refuses an over-limit request by name; the provider key never appears in an answer.

## Fetch engines

- ☐ FE.1 `#fetch` engine `spider`: Spider Cloud scrape to Markdown ([plan](fetch-engines.md#the-idea)).
  - Acceptance: an instance configured for it answers `get`, `format`, `main` and `meta` in today's shapes from recorded Spider answers, with no live call in tests; free access works without a key, and a key stays out of every answer and log; the warning still leads plain answers.
- ☐ FE.2 `#fetch` engine `html2md`: the bundled fetch, converted locally by spider-rs/html2md ([plan](fetch-engines.md#not-yet-decided)).
  - Acceptance: same answer shapes and allowlist as `builtin`; a missing converter is a clear refusal, never a silent fallback.

## AI on Bedrock

- ✅ AIB.1 `ask --model=<id>` on `#ai`, landed 2026-12-18 ([AI guide](../../docs/agents/ai.md#technical-details)).
- ✅ AIB.2 An `#ai` instance with `region` serves Bedrock, landed 2026-12-18 ([AI guide](../../docs/agents/ai.md#amazon-bedrock)): ask (text, chat JSON, files), models, model, embed (Titan, Cohere) and image (Nova Canvas, Titan Image, Stability); decide, balance, key and batch refused by name; `#bedrock` marked legacy.
  - Partial: live-checked 2026-12-18 in us-east-2: `models`, `model`, `ask` (text, `--model`, chat JSON) and `embed` (Titan V2, Cohere v4 via `us.cohere.embed-v4:0`) answer correctly. `image` is unchecked: this account has no active text-to-image model in us-east-1, us-east-2 or us-west-2 (Nova Canvas v1 is end-of-life; SD3.5 Large, Image Core and Ultra are Legacy and refused after 30 idle days). It closes when an active model exists and gets the request body it needs.

## Short names

- ✅ SN1 Bare names everywhere on one node ([plan](short-names.md#shape)); each app moves later on its owner's word
  - ✅ Fresh install, landed 2026-12-09: launchers, CLI, pairing, the runner, setup, Ask AI, the web, acceptance and `check-deploy` write and take bare names; an existing record keeps its spelling ([DONE](DONE.md#short-names))
  - ✅ Client libraries, landed 2026-12-09: each accepts its expected name in the daemon's other spelling only when the daemon's lookup finds the caller's own record ([DONE](DONE.md#short-names))
  - ✅ Migration, this node's run 2026-12-10 ([DONE](DONE.md#short-names)): `agent-busd bare-names`, offline, on an explicit list of names ([bare names](../../docs/administration.md#bare-names)); the runner moves a kept token to its bare file at start and reload; this node's run follows [the runbook](short-names.md#migration-runbook)
    - Acceptance: after the migration, `ls`, the web and runner status show no `@<own realm>` on a moved record; `#x` and `#x@<realm>` reach the same record from CLI, MCP and each client; a grant written bare admits the caller; a mounted remote name keeps its ending
    - Met for every agent and service record: `agent-bus ls` after run 4, 2026-12-10 12:58, shows `@parf.us` only on two old session records, `#claude/wiki.3` and `#opencode/home-parf-wiki` ([FUTURE](FUTURE.md#unmoved-names))
    - Mutant dropped: no automated "no own realm in output" check was built; the run is checked by `ls` above and by `bare-names` refusing a second spelling (`taken`), whose mutants landed with `fe9da20d`

## Retire from the faces

Owner, 2026-12-09 (T-119): promoted from FUTURE.

- ✅ T-119 Retire a record from the MCP and the web face ([down and retired](records.md#down-and-retired)). [Landed](DONE.md#retire-from-the-faces).
  - ✅ L1 `record.retire` sets `status` `retired` through `POST /manage`; the admin MCP offers it as `record_retire`, with the name repeated, and `record_reactivate` undoes it. Acceptance: a retired record comes back active and its dropped credential stays dropped; `record_retire` without the repeated name sends nothing; each seen to fail under a mutant.
  - ✅ L2 A **Retire** card in the web Danger Zone beside **Deactivate**, confirmed by typing the name, with the same authority; the Inactive view's **Reactivate** undoes it and says a new token is needed.

## App mail and files

Owner, 2026-12-10 (T-126): three features for the centerex-removal app, `#claude/app-centerex-removal`, which answers removal requests by mail. Its answers to W1B, 2026-12-10, set the needs below.

- ✅ T-126 smtp: [`#smtp`](../../docs/agents/smtp.md#what-it-does) `send` takes headers from the caller and answers the Message-ID it sent. [Landed](DONE.md#app-mail-and-files) `ea646d75`…`316067c4`.
  - Goal: the app replies in the requester's thread, `In-Reply-To` and `References` copied from the incoming mail, with `Reply-To` and `Auto-Submitted: auto-replied` (RFC 3834) so auto-responders do not loop. It stores the answered Message-ID to link the requester's reply to the request. One instance per site address keeps From fixed, so no From override is needed now.
  - Shape: `send` gains an optional set of header names and values, one value each. Any name is taken except a denylist the agent keeps. `From` and `Sender` are allowed only if the instance's Configuration allows them, off by default. Also denied: `To`, `Cc`, `Bcc` and `Subject`, which stay parameters, since a `Bcc` header would leak; `Return-Path`, `Received`, `DKIM-*`, `ARC-*`, `Resent-*`, `Authentication-Results`, `MIME-Version` and `Content-*`. `Date` and `Message-ID` are always the agent's own. Names match the denylist case-insensitively. A name must be an RFC 5322 field name; a value is printable ASCII with no CR, LF or NUL, and the whole line must fit in 998 bytes, with no folding. The number of headers is capped. Each refusal names the header and sends nothing. The accepted answer adds the Message-ID the agent wrote.
  - Acceptance: a sent mail carries each given header byte for byte, and its `Message-ID` equals the one in the answer. Each denied name, in mixed case, is refused before connecting, and so are a CR/LF/NUL value, a non-token name, a 999-byte line and one header over the cap; nothing reaches the server. `From` is refused unless Configuration allows it. A test against the local fake server shows a refused header sends no mail. Mutants: drop the denylist, compare names case-sensitively, or allow LF, and each matching test fails.
  - Risks: header injection is the main one, covered by the byte checks above, made before the message is built. A caller-set `Reply-To` sends answers anywhere the caller likes, so it is part of what a grant to the instance means; the smtp guide says so. A duplicate name, such as two `References`, is refused rather than merged.
  - A copy to the Sent folder is [future work](FUTURE.md#mail-sent-copy).
- ✅ T-126 imap: an [`#imap` subscription forward](../../docs/agents/imap.md#what-it-does) names the mail it carries. [Landed](DONE.md#app-mail-and-files) `3bc2b291`, `288ca08d`.
  - Goal: the app moves and marks each forwarded mail and dedupes it without a lookup: today it must run `search` or `headers` per mail first.
  - Shape: the forward's first line, which already names the subscription and its creator, also names the folder, the UID and the mail's Message-ID. The body is unchanged. UIDVALIDITY is not added: the agent already refuses a stale UID, and the app keys on Message-ID plus a hash of the raw mail.
  - Acceptance: a forward from a non-default `--folder` subscription names that folder and the UID that `list` shows for the mail; `move` with them moves that mail. A mail with no Message-ID says so rather than naming one. A folder name or Message-ID with a control character is shown escaped, so it can never start a second line. Mutants: name the default folder instead of the subscription's, or drop the escaping, and each fails its test.
  - Risks: the Message-ID comes from the mail, so it is untrusted text and is bounded and escaped like the rest. The added line counts against the 256 KiB forward cap; a mail that fitted before may now be over it by a few bytes, and it is skipped as oversized, as today.
- ✅ T-126 files: [`#ai`](../../docs/agents/ai.md#what-it-does) `ask` and [`#bedrock`](../../docs/agents/bedrock.md#what-it-does) Converse take files by bigfile reference, past the 1 MiB request cap. [Landed](DONE.md#app-mail-and-files) `716796d5`, `49ceb4fe` and `8e37e282`…`b5f25d87`.
  - Goal: the app sends a scanned court order (PDF, often with no text layer), a PNG or JPG screenshot or a WAV voicemail with its question. Seen so far: about 0.9 MB each, usually one file and up to five per ask; plan for 25 MB, the `#imap` part cap. DOCX is converted to text by the app. Live mail goes through `#bedrock` with zero data retention, an owner decision; `#ai` is for experiments, ZDR where its provider offers it.
  - Shape: where the request would carry a file's bytes, it names a record and a bigfile key instead. The agent reads the file with the caller's rights by the [J226 B rule](../R1.1/DONE.md#rag-bigfile-authority), from the caller's own record or one the caller manages. It then puts the bytes into the provider's request in the provider's own form, with the media type taken from the file, not the caller's word. The bus message stays under 1 MiB.
  - Acceptance: an ask naming the caller's own PDF, PNG and WAV reaches a recorded fake provider with those exact bytes and the right types, and the model's answer comes back. A bigfile on a record the caller neither owns nor manages is refused before any download. So is a type the model does not accept, a file over the provider's per-file limit, or too many files, each by name and before any paid call. No live paid call in tests. Mutants: read with the agent's own rights, or skip the type or size check, and each refusal test fails.
  - Risks:
    - The app wanted to point at the `#imap` instance's `part --bigfile` copy. That record is the `#imap` instance's, which the app does not manage, so rule B refuses it. Settled (#ab-dir, 2026-12-10): the app downloads it and puts it on its own record first, with no authority change; [J226 A](../R1.1/TODO.md#post-11-rag-bigfile-authority) stays separate.
    - Bedrock's Converse takes documents and images with per-file size and count limits below 25 MB, and audio only on some models. A WAV for a Claude model would go through `#transcribe` first.
    - A scanned PDF with no text layer may give the model nothing in a document block; the tests need such a scan as a fixture.
    - A large file grows the request: a 25 MB file nearly fills the 85-second deadline.
  - Status: `#ai` `ask` takes them ([files](../../docs/agents/ai.md#files)), read by the shared `src/agents/shared/bigfile_input.py`; `#bedrock` Converse takes them too ([files](../../docs/agents/bedrock.md#files)), as a kept process (#ab-dir, 2026-12-10), since a per-message script holds no bus token. `#bedrock` makes no model-input check before the call: Bedrock's model list gives no document or audio input kind and lists no inference profile, so Bedrock's own refusal names an input its model does not take.
- ✅ T-127 [`agent-bus run --pass-token`](../../docs/06-dedicated-runner.md#calls-the-script-makes): the script's own calls go out as its agent. Owner, 2026-12-10; requested by `#claude/app-centerex-removal` (`#removals/mail`). [Landed](DONE.md#app-mail-and-files) `d9df2a07`…`b30e8baf`.
  - Goal: a script `agent-bus run` serves makes its own bus calls as its agent, not as the account that started it.
  - Shape: one bare flag, off by default, with no JSON field, refused beside `--sandbox=on`. The script gets the token `run` obtained for the agent, pointed at the bus `run` reads and never one the Secret names, set last and masked in the log; the inherited token, the launcher's session file, roles, configuration and what the Secret says of them stay out.
  - Acceptance: without the flag the script's environment holds no `AGENT_BUS_TOKEN` key; with it, exactly the agent's, and a call the script makes reaches the bus with that token. Mutants: the flag ignored, the token inherited, the strip skipped with the flag on, the Secret strip relaxed, the token unmasked, the address pin dropped, the Secret's address kept, a value or a sandbox accepted; each fails its test.
  - Landed (J287): an answer to a `send` the script made, or a late one, is taken off the inbox and the script does not run on it.
  - Risks: under the flag, whoever may write the Secret is trusted with the agent's identity, since a Secret can set `PATH` or `BASH_ENV`; the guide says so. The sandbox case is [future work](FUTURE.md#dedicated-runner-token).
