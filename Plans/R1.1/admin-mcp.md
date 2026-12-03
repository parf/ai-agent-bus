# Admin MCP

📌 **TL;DR:** A person's AI client administers the bus by URL. It uses that person's bus token and has exactly their rights.
The admin MCP is a separate process bundled with the Web Face. It offers the same admin actions, taken from one capability list that a check keeps in step with the daemon, the CLI and the runner.
Ask AI uses it for admin work. The open choices are [Q437–Q443](QUESTIONS.md#admin-mcp).

## Scope

The owner added this on 2026-12-03 as R1.1 scope item 8 ([T-75](TODO.md#admin-mcp)).

- A person asks their AI client to set up or fix the bus. The client does the work through tools with the person's rights instead of composing CLI lines.
- It is an admin console over MCP's Streamable HTTP transport, not an agent session. It has no inbox, and its only calls are the admin verbs of a runner or `#bus`. The [MCP face](../../src/mcp/README.md#the-mcp-face) still serves agent sessions over stdio.
- It has feature parity with the Web Face: the same admin actions under the same daemon ACL. How far parity reaches is [Q440](QUESTIONS.md#Q440).

| Area | Starting tools |
|---|---|
| Records | register, configure, Secret, Allow and ACL, Maintainers, transfer, deactivate |
| People | users, groups, tokens ([Q442](QUESTIONS.md#Q442)) |
| Runners | install, enable, reload, restart, status |
| Mounts | create, configure, remove ([mounts](../../docs/03-records-mount.md#mounts)) |
| Health | node status, activity, a runner's status, an agent's own events as the Web Face shows them |

It ships these skills ([Q437](QUESTIONS.md#Q437)):

| Skill | What the person gets |
|---|---|
| Add an agent and grant access | The record registered, its Allow set, the next step named |
| Set up a bundled agent | The package installed and enabled on their runner, its record registered |
| Rotate a Secret | A new Secret in place and the agent restarted; how the value travels is [Q442](QUESTIONS.md#Q442) |
| Create a mount | Another bus's agents visible here, with the pin checked |
| Diagnose an offline agent | The cause found in status, the runner's status and the agent's events, and the fix named |

## Shape

| | |
|---|---|
| Process | Its own `agent-bus-ts` subcommand and unit, installed with the Web Face, under the Web Face's account and walls ([the web face](../../docs/08-processes.md#the-web-face)) |
| Daemon link | `/run/agent-bus/bus.sock` only, as for the Web Face |
| Authority | The caller's bus token on every HTTP request ([clients and auth](#clients-and-auth)). The daemon decides, as for the CLI. The process holds no credential between requests and has no privileged fallback |
| Rights | Exactly the caller's daemon ACL ([Q438](QUESTIONS.md#Q438)) |
| Listen | [Q439](QUESTIONS.md#Q439) |
| Protocol revision | Whatever the stdio MCP face serves, under one policy ([Q425](../R1.2/QUESTIONS.md#Q425)) |

## Clients and auth

The owner, 2026-12-03: the bus token in R1.1, OAuth later ([RD207](DECISIONS.md#recorded-decisions)).

| Client | In R1.1 |
|---|---|
| Claude Code, Codex, Cursor, Claude Desktop | The token goes in an `Authorization` header from the client's MCP configuration ([Claude Code][cc-mcp]). AM5 verifies each client's setting on that client |
| claude.ai | Only through its header-token beta. An organization Owner enters one header for every member, so the token acts for the whole organization ([request headers][cl-headers]) |
| ChatGPT | Not reachable. It takes OAuth or no authentication and cannot present a custom API key ([OpenAI auth][oa-auth]) |

- The token travels only in the `Authorization` header. A token in the URL is refused, as claude.ai's [connector authentication][cl-auth] also requires.
- Later, as its own item: OAuth and a public HTTPS endpoint, for ChatGPT and the full claude.ai connector ([R2.0 follow-up](../R2.0-Future/FUTURE.md#admin-mcp-over-oauth)).
- The public docs were read on 2026-12-03. No connector was called.

[cc-mcp]: https://code.claude.com/docs/en/mcp
[cl-headers]: https://claude.com/docs/connectors/custom/add-unlisted#authenticate-with-request-headers
[cl-auth]: https://claude.com/docs/connectors/building/authentication
[oa-auth]: https://developers.openai.com/apps-sdk/build/auth

## One capability list

The owner, 2026-12-03: the Web Face and the admin MCP share one capability list that stays in step with the core API.

- Each capability is one admin action. It names the core operation it calls: a daemon route or a runner verb. It also says whether the action is destructive.
- Both faces draw from the list. Each Web Face admin form and each MCP tool names its capability. Neither face makes an admin change outside the list.
- Ask AI's proposal actions also come from the list ([Ask AI uses it](#ask-ai-uses-it)).
- Every core operation the list does not expose is listed with its reason, for example messaging, which the MCP face serves.

### How drift is caught

The list is checked against three core inventories ([Q441](QUESTIONS.md#Q441)):

| Core inventory | Pinned to code today by |
|---|---|
| Daemon routes: [every route and its class](../../docs/09-daemon-api.md#every-route-and-its-class) | `TestEveryRegisteredRouteHasAContractRow`, both ways, in `src/internal/api/route_contract_test.go` |
| CLI commands: the command table in `src/cmd/agent-bus/usage.go` | `TestParserFlagsMatchCommandHelp` |
| Runner verbs: the dispatch and its `managing` table in `src/cmd/agent-bus-runner/main.go` | Nothing yet. AM1 makes them one table, with the help checked against it |

The check fails when:

- a capability names a route, command or verb that no longer exists, after a rename or removal;
- the core gains a route, command or verb that is neither a capability nor listed as not exposed;
- a capability lacks a Web Face form or an MCP tool, outside the exceptions Q440 allows.

## Ask AI uses it

The owner, 2026-12-03: [Ask AI](ai-setup.md#web-face-chat) does admin work through the admin MCP and prefers it to the CLI. This slice belongs to T-73 and team 1. This section records the dependency.

- The confined session gets the admin MCP as one more Unix socket into [its sandbox](ai-setup.md#session-confinement). The trusted bridge serves that socket.
- The bridge revalidates the session binding on each call and adds the signed-in user's credential. The sandbox never holds that credential.
- Reads return with that user's rights.
- A change returns an [S3.1 proposal](ai-setup.md#authority-and-confirmation). The Web Face executes it only after the user clicks, through the same capability list.
- The session's prompt and skills name the MCP tools first. The CLI is only a fallback ([Q443](QUESTIONS.md#Q443)).
- Today three files fix the proposal actions: `src/internal/askai/proposal.go`, `src/mcp/ask-ai-propose.ts` and `src/web/ask-ai-proposal.ts`. The slice draws them from the capability list.
- The [authority plan](ai-setup.md#authority-and-confirmation) currently keeps registration and runner writes outside the session's tools. This slice turns them into proposals, so that sentence changes. Team 1 makes that edit.

## Build slices

| Slice | Behaviour |
|---|---|
| AM1 | The capability list and its drift check. The Web Face's admin forms draw from the list, and the runner's verbs become one table |
| AM2 | The server with read tools: health, records, people, runners and mounts. Every request carries a token. It binds to loopback |
| AM3 | Change tools. A destructive tool needs a recheck, as the Web Face's danger zone does |
| AM4 | The five skills, delivered as [Q437](QUESTIONS.md#Q437) decides |
| AM5 | Listening beyond loopback ([Q439](QUESTIONS.md#Q439)), setup and the unit, and each client's setup, verified on that client |
| T-73 S3.2 | Team 1, after AM3: [Ask AI uses it](#ask-ai-uses-it) |

## Acceptance

Use fake principals and runners. No paid provider and no live connector are used. Each mutant must compile and fail on the listed assertion.

| Check | Passing evidence | Mutant |
|---|---|---|
| Token on every request | A request with no token, a wrong one or a revoked one is refused and reaches no tool. A Streamable HTTP session belongs to the token that opened it. Another person's valid token on that session is refused | Check the token only at initialize. Look up the session by its id alone |
| No token in the URL | A token in the query string is refused, and no log line shows it | Accept a query token |
| Two callers | Two people use the server at once. Each change reaches the daemon as its own caller, and the daemon's record names that caller | Keep the last request's token in a process-wide variable |
| Caller's rights | The same fixture person makes the same change through the Web Face and through the MCP. The daemon admits both or refuses both, and the MCP answer carries the daemon's refusal | Retry a refused call without the caller's token |
| No secrets out | No tool answer contains a Secret value or a host file, only whether a Secret is set. The runner's `read` and `write` verbs stay unexposed | Expose the runner's `read` verb as a tool |
| Destructive recheck | A destructive tool changes nothing unless the call repeats the target's name. With the name repeated, it changes the target once | Drop the repeated-name check |
| Drift | A fixture route row, a renamed CLI command or a dropped runner verb makes the check fail and name it. So does a capability with no MCP tool or no Web Face form | Delete one capability, so the check must name its route. Test only that the list is a subset of the core, so the added fixture route must still fail |
| Parity | For each capability, its Web Face form and its MCP tool reach the same core operation for the same caller | Point one tool at another route |
| HTTPS off loopback | A bind to a non-loopback address without TLS refuses to start and names the setting | Allow plain HTTP on any address |
| Ask AI (T-73 S3.2) | From the confined session, the admin MCP socket answers, while a fixture credential stays unreadable and a direct bus call fails. A change tool returns a proposal: no mutation reaches the daemon before the click, one click makes one mutation, and a replay makes none. Removing a capability removes its proposal action in all three places | Pass the credential into the sandbox. Execute the change at the tool call. Keep a local copy of the action list |

## Risks

| Risk | Response |
|---|---|
| Token exposure over HTTP | The token travels only in a header, never in the URL, and over TLS off loopback. The access log never records it |
| claude.ai's shared header | Every member of the organization acts with that one token's rights. Give it a dedicated identity with only the rights the organization should share |
| A tool answer reaches the model's provider | A Secret value or a newly issued token in an answer is stored in the client's transcript ([Q442](QUESTIONS.md#Q442)) |
| Prompt injection | Record or page text can steer the client's model into admin calls. Each tool runs with only the person's rights. Destructive tools need the repeated name, and a client that asks before each tool call shows it. In Ask AI, the S3.1 click gates every change |
| Parity drift | [One capability list](#one-capability-list) and its check, both an acceptance item |
| MCP revision | The stdio face's revision choice after T-72 ([Q425](../R1.2/QUESTIONS.md#Q425), K.37) binds this server too. Both serve one revision under one policy |
| Web Face source of truth | Today the Web Face is the parity reference, and its forms call routes directly. AM1 moves them onto the list before AM2, so parity is checked, not copied |
