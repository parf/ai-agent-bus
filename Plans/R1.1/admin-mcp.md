# Admin MCP

📌 **TL;DR:** A person's AI client administers the bus by URL. It uses that person's bus token and has exactly their rights.
The admin MCP is a separate process bundled with the Web Face. It offers the same admin actions, taken from one capability list that a check keeps in step with the daemon, the CLI and the runner.
Ask AI uses it for admin work.

## Scope

The owner added this on 2026-12-03 as R1.1 scope item 8 ([T-75](DONE.md#admin-mcp)).

- A person asks their AI client to set up or fix the bus. The client does the work through tools with the person's rights instead of composing CLI lines.
- It is an admin console over MCP's Streamable HTTP transport, not an agent session. It has no inbox, and its only calls are the admin verbs of a runner or `#bus`. The [MCP face](../../src/mcp/README.md#the-mcp-face) still serves agent sessions over stdio.
- It covers every Web Face admin action on records, people, runners and mounts, with the reads behind them. Key-value, locks, schedules and bigfiles stay with the [MCP face](../../src/mcp/README.md#tools).

| Area | Starting tools |
|---|---|
| Records | register, configure, Secret, Allow and ACL, Maintainers, transfer, deactivate |
| People | users, groups, [token issuance](#secrets-and-tokens) |
| Runners | install, enable, reload, restart, status |
| Mounts | create, configure, remove ([mounts](../../docs/03-records-mount.md#mounts)) |
| Health | node status, activity, a runner's status, an agent's own events as the Web Face shows them |

## Skills

Each skill has one `SKILL.md` source. The plugin ships it as a skill and the admin MCP offers it as an MCP prompt.
The prompts return the skill text under the caller's existing authentication.
Runner changes handed to the person use a Web Face action or a CLI command.

| Skill | What the person gets |
|---|---|
| Add an agent and grant access | The record registered, its Allow set, the next step named |
| Set up a bundled agent | The package installed and enabled on their runner, its record registered |
| Rotate a Secret | A new [Secret](#secrets-and-tokens) in place and the agent restarted |
| Create a mount | Another bus's agents visible here, with the pin checked |
| Diagnose an offline agent | The cause found in status, the runner's status and the agent's events, and the fix named |

## Shape

| | |
|---|---|
| Process | Its own `agent-bus-ts` subcommand and unit, installed with the Web Face, under the Web Face's account and walls ([the web face](../../docs/08-processes.md#the-web-face)) |
| Daemon link | `/run/agent-bus/bus.sock`, as for the Web Face, or a daemon listener's address, `https://`, or `http://` on loopback only: each takes each request's own token, which never travels in the clear off loopback, nor follows a redirect: a 3xx answer is a refusal. Never an account's own socket, which answers as its account whatever token is sent ([local socket](../../docs/02-access.md#local-socket)); it refuses to start on a daemon that answers without a token |
| Runner calls | A runner tool looks the runner up as the caller and sends only to a runner. A state read is the `status` ask, never a body |
| Authority | Every HTTP request carries the caller's bus token. The daemon applies exactly that caller's ACL, with no additional admin role, connection gate or privileged fallback. The process holds no credential between requests. [Clients and auth](#clients-and-auth) |
| Listen | Loopback by default, at the path `/mcp`; off loopback only over TLS. Current: [settings](../../docs/admin-mcp.md#settings) |
| Protocol revision | Whatever the stdio MCP face serves, under one policy ([Q425](../R1.2/QUESTIONS.md#Q425)) |
| Sessions | None: each request is answered alone, as its own token's caller |
| Tool input | A read tool takes its route's existing query parameters as strings, by name ([daemon API](../../docs/09-daemon-api.md#every-route-and-its-class)); a change tool takes its route's existing JSON body, or a runner verb's `runner` and `args`; no tool has fields of its own, except that a destructive tool also takes `confirm`, its target's name repeated exactly |

## Clients and auth

The owner, 2026-12-03: the bus token in R1.1, OAuth later ([RD207](DECISIONS.md#recorded-decisions)).

| Client | In R1.1 |
|---|---|
| Claude Code, Codex, Cursor, Claude Desktop | The token goes in an `Authorization` header from the client's MCP configuration ([Claude Code][cc-mcp]). AM5 verified Claude Code and Codex on the development node; Cursor and Claude Desktop are documented ([connect your client](../../docs/admin-mcp.md#connect-your-client)) |
| claude.ai | Only through its header-token beta. An organization Owner enters one header for every member, so the token acts for the whole organization ([request headers][cl-headers]) |
| ChatGPT | Not reachable. It takes OAuth or no authentication and cannot present a custom API key ([OpenAI auth][oa-auth]) |

- The request credential travels only in the `Authorization` header. A token in the URL is refused, as claude.ai's [connector authentication][cl-auth] also requires.
- Later, as its own item: OAuth and a public HTTPS endpoint, for ChatGPT and the full claude.ai connector ([R2.0 follow-up](../R2.0-Future/FUTURE.md#admin-mcp-over-oauth)).
- The public docs were read on 2026-12-03. No connector was called.

[cc-mcp]: https://code.claude.com/docs/en/mcp
[cl-headers]: https://claude.com/docs/connectors/custom/add-unlisted#authenticate-with-request-headers
[cl-auth]: https://claude.com/docs/connectors/building/authentication
[oa-auth]: https://developers.openai.com/apps-sdk/build/auth

## Secrets and tokens

Under the caller's daemon ACL, tools accept Secret values, including mount
tokens supplied as Secrets, and issue tokens. They pass these values through
the client without a warning. A Secret write returns its result and reads can
report whether a stored Secret is set. Token issuance returns the new token to
the caller. The capability list marks issuance as an admin MCP action with
no Web Face form.

## One capability list

The owner, 2026-12-03: the Web Face and the admin MCP share one capability list that stays in step with the core API.

- Each capability is one admin action. It names the core operation it calls: a daemon route or a runner verb. It also says whether the action is destructive.
- Both faces draw from the list. Each Web Face admin form and each MCP tool names its capability. Neither face makes an admin change outside the list.
- A capability that one face alone offers names that face and says why. An AI is offered only what the MCP face offers, so the runner's `read` and `write`, which carry the host's files, stay with the person's own browser.
- Every core operation the list does not expose is listed with its reason, for example messaging, which the MCP face serves.
- Capabilities that share a route and differ in danger are told apart by `marks`, body fields applied in one place both faces call, so a plain save cannot deactivate or transfer.
- Each capability with a body names the fields it may send in `allow`; both faces refuse any other field in the same place they apply marks. A lifecycle field (`status`, `owner`, `rotate`) is sent only by the destructive capability that marks it, even across routes, so `user.save` on `/user` cannot deactivate as `user.deactivate` on `/user/state` does. Rotating a credential is `credential.rotate`, destructive; `credential.issue` only issues.
- Fields a handler decodes that no capability sends are listed in `not_exposed` with a reason. A member inside a member, such as `add.allow` or `resource.uri`, is classified and enforced by its dotted name. The daemon's drift check reads each capability route's request type from the handler's source, requires the handler to decode its body once, and fails on a field in neither place, so a field a handler gains later is refused until someone classifies it. It fails closed: a call in the handler, or in any helper it reaches, that the types cannot follow, through a func value or an interface, fails by name unless a short known list names it by package path and it is handed no request. Only the `Server`'s own read methods count as the decode. A body key with a dot is refused in the faces, since a key is a name and never a path.

### How drift is caught

The drift check covers all three core inventories.

| Core inventory | Pinned to code today by |
|---|---|
| Daemon routes: [every route and its class](../../docs/09-daemon-api.md#every-route-and-its-class) | `TestEveryRegisteredRouteHasAContractRow`, both ways, in `src/internal/api/route_contract_test.go` |
| CLI commands: the command table in `src/cmd/agent-bus/usage.go` | `TestParserFlagsMatchCommandHelp` |
| Runner verbs: `runnerVerbs` in `src/cmd/agent-bus-runner/verbs.go` | `TestRunnerHelpListsDispatchVerbs` checks the body commands in program help and in the runner's help replies for managers and other callers |

The check fails when:

- a capability names a route, command or verb that no longer exists, after a rename or removal;
- the core gains a route, command or verb that is neither a capability nor listed as not exposed;
- a capability lacks a Web Face form or an MCP tool where that face is meant to expose it. See [Secrets and tokens](#secrets-and-tokens) for token issuance.

## Ask AI uses it

History: the owner's answer to [Q450](QUESTIONS.md#Q450) ended proposals (RD222). Ask AI makes ordinary changes itself, as the person, and answers a destructive one with a link to its Web Face page. RD228 later let it make a destructive one too, after the person's yes in the chat. The proposal store, the `propose` tool and the panel's confirm card are removed; what follows on proposals is the earlier design. Ask AI still reaches the admin MCP, as [its current section](ai-setup.md#admin-mcp-and-cli-fallback) says.

The owner, 2026-12-03: [Ask AI](ai-setup.md#web-face-chat) does admin work through the admin MCP and prefers it to the CLI. This slice belongs to T-73 and team 1. This section records the dependency.

- The confined session gets the admin MCP as one more Unix socket into [its sandbox](ai-setup.md#session-confinement). The trusted bridge serves that socket.
- The bridge revalidates the session binding on each call and adds the signed-in user's credential. The sandbox never holds that credential.
- Reads return with that user's rights.
- A change returns an [S3.1 proposal](ai-setup.md#authority-and-confirmation). The Web Face executes it only after the user clicks, through the same capability list.
- The session's prompt and skills name the MCP tools first. The [CLI fallback](ai-setup.md#admin-mcp-and-cli-fallback) depends on the session's platform.
- S3.2 takes proposal actions from AM1a's shared capability list. That list replaces the local action copies in `src/internal/askai/proposal.go`, `src/mcp/ask-ai-propose.ts` and `src/web/ask-ai-proposal.ts`. Registration and runner writes use the same [proposal path](ai-setup.md#authority-and-confirmation).

## Listener trust

J179 and [Q463](QUESTIONS.md#Q463) cover how Ask AI identifies the local admin MCP
before sending the person's bearer. The daemon still decides what that person
may do. [MACP1](macos.md#macp1-web-panel) needs this check before enabling the Mac
admin path.

### What Linux checks today

- The launcher asks systemd for the effective `User=` of `agent-bus-admin-mcp.service` and resolves it through NSS. It reads LISTEN rows in `/proc/net/tcp` for the configured client destination, currently `127.0.0.1:6782`. IPv4 wildcard binds count toward the check. An IPv6 loopback row cannot prove ownership of this IPv4 endpoint. The check requires the expected UID alone. [Launcher listener check](../../src/launchers/ask-ai.ts)
- On success, the launcher gets the person's token through their account socket and gives the runtime its loopback HTTP MCP configuration. A failed check leaves the CLI available. The check runs once per launch. Claude can reconnect on its own, and no launcher check runs on that connection. The same snapshot limitation applies to the Codex and OpenCode admin clients. [Launcher](../../src/launchers/launcher.ts), [token lifetime](../../docs/02-access.md#token-lifetime)
- If the legitimate listener releases its port after the launch check, another local account can claim it before the first connection or a later reconnect. Established connections stay with the original peer. The replacement can receive the bearer from a new connection, even if it refuses the MCP request. That bearer acts with the person's bus rights wherever the holder can reach a token-taking listener. It has no time expiry and remains usable until revoked or rotated. Loopback limits network reachability, while all local accounts can still contend for an unprivileged TCP port.

### Options

| Option | Cost and residual risk |
|---|---|
| Peer-checked Unix socket | On every new connection, check Linux `SO_PEERCRED` or Darwin `getpeereid` on the connected descriptor before writing any credential, then use that descriptor for the request. The service binds after dropping to its dedicated UID and uses a socket path whose parents ordinary logins cannot replace. The check authenticates a UID, so the dedicated account and its code remain trusted. Requires a Unix-aware client that can check peer credentials, or a local relay. [Linux peer credentials](https://man7.org/linux/man-pages/man7/unix.7.html), [Darwin peer credentials](https://developer.apple.com/library/archive/documentation/System/Conceptual/ManPages_iPhoneOS/man3/getpeereid.3.html) |
| Recheck the TCP listener on each connect | Reduces the window and can improve diagnostics. External inspection and the actual dial are separate operations, even with a check immediately before the dial. A post-dial port listing also describes the listener at the time of inspection, while the accepted connection may have another peer. Runtime-owned reconnects need a new interception point. This still risks the long-lived token. |
| Daemon-minted short-lived Ask AI token | Issue for the authenticated person, limit its use to the admin MCP, cap its lifetime and revoke it when its session ends. Renewal must recheck the session and the person's current rights. This adds daemon issuance, validation and lifecycle work. A captured token is usable through the real admin MCP during its lifetime. With the full tool catalog, a caller could also issue a persistent token or make lasting changes before expiry. Expiry alone limits direct replay, while the transport still needs to authenticate the peer. |
| Pinned TLS on loopback | Setup provisions the service's private key and a protected client pin before first use. Check the pin on every TLS connection before sending any HTTP header. A replacement listener without that key can deny service and cannot obtain the bearer. Requires key and pin rotation, per-runtime pinning proof or a relay that implements pinning itself. Generic loopback HTTPS with verification disabled, a health probe, or trusting the first certificate seen does not meet the requirement. Browser TLS stays a separate choice. |
| Stdio relay owned by the launcher | Configure the runtimes to start a checked local MCP command over stdio. The relay connects to the managed Unix socket, verifies the peer, and supplies the person's daemon credential only to that peer. This keeps the long-lived bearer out of the runtime's transport configuration and spawn environment. It adds one small supervised process per session and a local listener, and must preserve cancellation, reconnect and caller authority. Same-UID compromise, service-account compromise or root access remain outside this boundary. [Existing local client command](../../src/launchers/ask-ai.ts) |

### What a Mac login can verify

- Setup can inspect the root-owned LaunchDaemon plist, resolve its service UID, and query the exact `system/<label>` with `launchctl print`. Compare the running job's PID, effective UID and executable against the checked installed job. With privileged inspection, correlate that PID with a LISTEN socket at the exact address and port. Keep these as bounded setup or operator diagnostics. Runtime trust needs neither elevated process inspection nor a parser for `launchctl` output. [Existing launchd setup](../../src/cmd/agent-bus-setup/darwin.go), [Apple launchd jobs](https://developer.apple.com/library/archive/documentation/MacOSX/Conceptual/BPSystemStartup/Chapters/CreatingLaunchdJobs.html)
- A normal login cannot rely on `lsof` to see all listeners. Apple's Darwin `lsof` uses `proc_pidfdinfo` with `PROC_PIDFDSOCKETINFO`. XNU applies a UID check to descriptor enumeration and per-descriptor inspection. A mismatched UID needs privilege or special entitlement, and MAC policies can also deny inspection. An empty or partial listing cannot clear a different-UID listener. The existing launcher use of `lsof` for its own child does not establish visibility into the admin service account. [Apple lsof socket code](https://github.com/apple-oss-distributions/lsof/blob/main/lsof/dialects/darwin/libproc/dsock.c#L448-L471), [XNU proc policy](https://github.com/apple-oss-distributions/xnu/blob/main/bsd/kern/proc_info.c#L2980-L3019), [runtime listener check](../../src/launchers/runtime-listener.ts)
- A normal login can ask `getpeereid` for the peer's effective UID and GID on its own connected Unix socket. The client sees the credentials of the listener when it called `listen`. With a launchd-activated socket those may be launchd's rather than the accepting worker's. For a service-UID check, have the unprivileged job bind the Unix socket itself and prove the result on the target Mac. TCP offers no equivalent `getpeereid` check. [Darwin peer credentials](https://developer.apple.com/library/archive/documentation/System/Conceptual/ManPages_iPhoneOS/man3/getpeereid.3.html), [launchd socket activation](https://developer.apple.com/documentation/xpc/launch_activate_socket)

### Recommendation and proof

- Prefer one local Ask AI path on Linux and Darwin. Prototype the stdio relay to the service-bound, peer-checked Unix socket. Resolve the expected service UID and socket location from root-controlled installation state. Check every new connection before obtaining or sending the bearer. The relay runs as the person, uses the verified account socket to obtain their token, and never accepts a caller-supplied identity or endpoint. The service still authorizes each request through the daemon. Keep the external HTTP admin MCP interface for external clients.
- If Q463 chooses pinned TLS, put verification in the component that sends the bearer, including on reconnect. Use the same policy on both OSes. A failed check leaves the existing CLI route available. Avoid an unchecked HTTP fallback. Consider short-lived tokens separately to limit the impact of credential leaks after a successful connection.
- Verify under a normal login on each OS. A legitimate service answers with the visitor's rights. Missing or foreign peers, unsafe socket paths, and a replacement listener between launch and first connection or between requests receive zero credential bytes. A legitimate restart requires a fresh check and resumes without elevating authority. Under TLS, a trusted pin succeeds and a changed cert or a plaintext endpoint gets zero bearer bytes. Fixtures use throwaway callers and credentials. Bypassing the connected-peer check must fail the replacement-listener assertion.

## Build slices

| Slice | Behaviour |
|---|---|
| AM1 | AM1a establishes the shared capability list. Add its drift check, draw the Web Face's admin forms from the list and make the runner's verbs one table |
| AM2 | The server with read tools: health, records, people, runners and mounts. Every request carries a token. It binds to loopback |
| AM3 | Change tools. A destructive tool needs a recheck, as the Web Face's danger zone does |
| AM3b | Allow lists: each plain capability names the body fields it sends, default-deny, checked against the daemon's named request types |
| AM4 | The five [skills](#skills) |
| AM5 | The [listener](#shape), setup and the unit, and each client's setup, verified on that client. AM3b lands first: no MCP unit ships without it |
| T-73 S3.2 | Team 1, after AM3: [Ask AI uses it](#ask-ai-uses-it) |

## Acceptance

Use fake principals and runners. No paid provider and no live connector are used. Each mutant must compile and fail on the listed assertion.

| Check | Passing evidence | Mutant |
|---|---|---|
| Token on every request | A request with no token, a wrong one or a revoked one is refused and reaches no tool. A Streamable HTTP session belongs to the token that opened it. Another person's valid token on that session is refused | Check the token only at initialize. Look up the session by its id alone |
| No token in the URL | A token in the query string is refused, and no log line shows it | Accept a query token |
| Two callers | Two people use the server at once. Each change reaches the daemon as its own caller, and the daemon's record names that caller | Keep the last request's token in a process-wide variable |
| Caller's rights | The same fixture person makes the same change through the Web Face and through the MCP. The daemon admits both or refuses both, and the MCP answer carries the daemon's refusal | Retry a refused call without the caller's token |
| Secrets and tokens | An authorized caller supplies a fixture Secret and receives a newly issued fixture token, with neither operation showing a warning. Reading a stored Secret reports whether it is set. Tool answers expose no host file, and the runner's `read` and `write` are Web-Face-only capabilities, never MCP tools | Reject a valid Secret value, drop the issued token from the answer or expose the runner's `read` verb as a tool |
| Destructive recheck | A destructive tool changes nothing unless the call repeats the target's name. With the name repeated, it changes the target once | Drop the repeated-name check |
| Drift | A fixture route row, a renamed CLI command or a dropped runner verb makes the check fail and name it. So does a missing tool or form where the capability is meant to appear | Delete one capability, so the check must name its route. Test only that the list is a subset of the core, so the added fixture route must still fail |
| Skills | The five packaged plugin files match the text returned by authenticated `prompts/get`. Each cited tool appears in the AI-offered capability list and `tools/list`. Listing or getting prompt text sends no admin action | Drop a packaged skill, omit a prompt or cite an unknown or Web-only tool |
| Parity | For each capability exposed by both faces, its Web Face form and MCP tool reach the same core operation for the same caller | Point one tool at another route |
| HTTPS off loopback | A bind to a non-loopback address without TLS refuses to start and names the setting | Allow plain HTTP on any address |
| Ask AI (T-73 S3.2) | From the confined session, the admin MCP socket answers, while a fixture credential stays unreadable and a direct bus call fails. A change tool returns a proposal. Before the click and after replay the daemon sees zero mutations. One click makes one mutation. Removing a capability from AM1a's list removes its proposal action in every caller | Pass the credential into the sandbox. Execute the change at the tool call. Keep a local copy of the action list |

## Risks

| Risk | Response |
|---|---|
| Token exposure over HTTP | The request credential travels only in a header and over TLS off loopback. The access log never records it |
| claude.ai's shared header | Every member of the organization acts with that one token's rights. Give it a dedicated identity with only the rights the organization should share |
| Tool input and output reach the model's provider | A Secret argument or a newly issued token can appear in the client's transcript. See [Secrets and tokens](#secrets-and-tokens) |
| Prompt injection | Record or page text can steer the client's model into admin calls. Each tool runs with the person's rights. Destructive tools need the repeated name, and a client that asks before each tool call shows it. Ask AI confirms a destructive step in the chat, an instruction rather than a gate ([RD228](DECISIONS.md#recorded-decisions)); the S3.1 proposal click is history |
| Parity drift | [One capability list](#one-capability-list) and its check, both an acceptance item |
| MCP revision | The stdio face's revision choice after T-72 ([Q425](../R1.2/QUESTIONS.md#Q425), K.37) binds this server too. Both serve one revision under one policy |
| Web Face source of truth | Today the Web Face is the parity reference, and its forms call routes directly. AM1 moves them onto the list before AM2, so parity is checked, not copied |
