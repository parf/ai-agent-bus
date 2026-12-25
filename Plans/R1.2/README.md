# R1.2

## Scope

Completed work is marked in [TODO](TODO.md#objective) and [DONE](DONE.md#mcp-call). Catalogue entries built ahead
of the stage are marked in [the catalogue](services.md#the-catalogue). Tools build on the preceding stage. Catalogue entries should work as ordinary agents; other stage extensions may need daemon changes.

| Topic | Canonical knowledge |
|---|---|
| Bundled agents | [Bundled agents](services.md#bundled-agents) |
| Discord | [Agent plan](discord.md#discord-agent-b27a), moved from R1.1 on 2026-11-05; [task](TODO.md#discord) |
| Read-only service secrets (SSR1) | ✅ Built 2026-12-14 as [the ACL role `secrets`](../../docs/02-access.md#acl); [history](service-secrets.md#the-gap), [task](TODO.md#read-only-service-secrets) |
| macOS sandbox (MAC.3) | [Plan](macos-sandbox.md#mac3-sandbox), moved from R1.1 on 2026-12-05; [task](TODO.md#macos-sandbox) |
| Runner hardening (M.14) | [Proposal](runner-hardening.md#runner-hardening-proposal), moved from R1.1 on 2026-11-06; [acceptance](TODO.md#runner-hardening) |
| Google Chat | [Agent plan](google-chat.md#google-chat-agent-b27b); corporate account required |
| Agent runtimes | [Agent runtimes](services.md#agent-runtimes) |
| Declared record state | [Down and retired](records.md#down-and-retired) |
| Short names | [Bare names everywhere](short-names.md#short-names), owner 2026-12-09; [task](TODO.md#short-names) |
| Record lifetime | [Record lifetime](records.md#how-long-a-record-lives) |
| External services and their secrets | [promoted to MVP](records.md#external-services-and-their-secrets); R1.2 keeps only storage, rotation and read recording |
| Agent credentials | [Agent-to-agent credentials](access.md#agent-to-agent) |
| Contact routes | [Contact routes](people.md#how-to-reach-a-person) |
| Voice agent | [Voice agent](voice-agent.md#voice-agent), with the owner's credit-union sample |
| One sign-in for everything | [Executive page](sign-in/README.md#one-sign-in-for-everything) and [its plans](sign-in/README.md#the-plans), owner 2026-12-25; [task](TODO.md#sign-in-layer) |
| Outside sign-in (OAuth2) | [Sign in with an outside provider](sign-in/outside.md#sign-in-with-an-outside-provider), owner 2026-12-17 |
| Asana and Linear | [Work trackers](trackers.md#work-trackers) |
| Fetch engines | [Plan](fetch-engines.md#fetch-engines), owner 2026-12-18; [FE.1–FE.2](TODO.md#fetch-engines) |
| AI agent on Bedrock | [Plan](ai-bedrock.md#ai-agent-on-bedrock), owner 2026-12-18; [AIB.1–AIB.2](TODO.md#ai-on-bedrock) |
| Catalogue image | [Catalogue image](image.md#the-image) |
| Light client | [Proposal](light-client.md#light-client), 2026-12-22; [tasks](TODO.md#light-client), [questions](QUESTIONS.md#light-client) |
| Windows CLI client | [Plan](windows-cli.md#windows-cli-client) and [WIN.1–WIN.3](TODO.md#windows-cli-client) |
| MCP agents | [Plan](mcp-agents.md#mcp-agents) and [K.46](TODO.md#mcp-agents) |
| Storage backends | [Backend contract](storage.md#backends) and [K.1.2](TODO.md#storage-acceptance) |
| Peer registry | [Registry sync](registry.md#registry-sync) |
| Dashboard extensions | [Dashboard extensions](discovery.md#dashboard-extensions) |
| Discovery and operations | [Discovery and observability](discovery.md#where-a-member-says-it-is), [operations](operations.md#reload) |
| Runner extensions, runner web and root runner | [Extensions](runner.md#edge-runners), [web additions](runner-web.md#useful-additions), [root runner](root-runner.md#what-the-starter-is-today) |
| Agent capabilities (RT23) | [Proposal](agent-capabilities.md#proposal) and [task](TODO.md#agent-capabilities) |
| Agent images and versions | [Images](agent-images.md#rules), [versions](agent-versions.md#rules) |
| Agents split | [AS.1](TODO.md#agents-split) |
| Node cleanup (B.15) | [Lasting bounds](node-cleanup.md#lasting-bounds) |
| Calendar and Alexa | [Calendar](TODO.md#calendar), [Alexa](TODO.md#alexa) |
| AI agent methods (T-36) | [Task](TODO.md#ai-agent-methods) |
| MCP latest revision and MCP call | [K.37](TODO.md#mcp-latest-revision), [T-54](DONE.md#mcp-call) |
| IMAP large transfer (B.31) | [Plan](imap-large-transfer.md#help-text) and [task](TODO.md#imap-large-transfer) |
| Visitor IP on web-face edits | [Dependency](TODO.md#dependencies) |

Open choices are in [questions](QUESTIONS.md#open-questions); recorded choices are in [decisions](DECISIONS.md#recorded-decisions).
Execution prerequisites are in [TODO](TODO.md#objective).

## External dependency

Runtime integration delivery now belongs to [MVP](../../docs/06-launchers.md#adapters).
Any vendor approval for an official listing remains external, as defined there.
