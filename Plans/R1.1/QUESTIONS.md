# R1.1 questions

<!-- AB: #ab-ceo -->

## Open questions

Only unresolved choices, in [agent markup](http://localhost:7777/mdhouse/doc/agent-markup.md). IDs keep their migration identity; missing numbers belong to another plan.

## Scope

- ⏸️ Q136 Final R1.1 scope
  - Context: [R1.1 scope](README.md#scope)
  - Settled by: the owner
  > 💬 👤parf (in chat, 2026-11-05) no open scope for R1.1 yet, maybe later; so far taking missing parts and fixing bugs/issues
  >
  > 💬👾 Deferred. Until it opens, work is 1.0.x: missing parts and fixes. The owner-approved T-35 (tab titles) and T-36 (`#ai` methods) continue; FileScan and DBSync wait on №Q334.

## Batch AI operations

Open choices for [BAT1](TODO.md#r111-batch-ai-operations) and its [plan](batch.md#batch-ai-operations).

<a id="Q427"></a>

- ❓ Q427 Where batch jobs live
  - Context: no agent can keep a job across hours today ([how it fits](batch.md#how-it-fits-today)). `#ai` holds the OpenRouter key and `#voyage` the Voyage key; RAG never holds a provider key ([how RAG is built](../../docs/agents/rag.md#how-it-is-built))
  - Settled by: the owner
  - ( ) In the agent that holds the key: `#ai` for prompts over OpenRouter's batch API, `#voyage` for RAG embeddings over Voyage's, sharing one job helper 🌟
  - ( ) One new batch agent that holds its own provider keys and runs every job ⭐
  > 💡👾 In the key holder: no new place holds a key, and each proxy already masks its provider's errors and reports the cost.

<a id="Q428"></a>

- ❓ Q428 What the first build covers
  - Context: a prompt over many items needs only `#ai` and OpenRouter. Bulk RAG also changes RAG's upsert from "answered when stored" to "accepted now, stored later", and it saves only on embeddings, since Jev has no batch path ([how it fits](batch.md#how-it-fits-today))
  - Settled by: the owner
  - ( ) Prompts over many items first, then bulk RAG on the same job pattern 🌟
  - ( ) Both in one build ⭐
  - ( ) Bulk RAG only
  > 💡👾 Prompts first: they prove the job, progress and expiry handling on one agent before RAG's storage contract changes.

<a id="Q429"></a>

- ❓ Q429 What happens to unfinished items after expiry or cancel
  - Context: a missing result does not prove the request never ran, and a resend can pay twice ([expiry](batch.md#when-a-batch-expires-or-partly-fails))
  - Settled by: the owner
  - ( ) The job ends naming them; the caller starts a new job for them 🌟
  - ( ) The job resubmits expired items once, by itself ⭐
  > 💡👾 The caller resubmits: the bus never repeats an uncertain write by itself ([uncertain outcomes](../../docs/04-messaging.md#timeouts-and-uncertain-outcomes)).

<a id="Q430"></a>

- ❓ Q430 Who may start a batch job, and how much it may spend
  - Context: the spend is committed at submit, and through OpenRouter only OpenAI and Google Vertex batches can be cancelled. At OpenRouter and OpenAI the texts stay at the provider for up to 30 days ([cost and limits](batch.md#cost-and-limits))
  - Settled by: the owner
  - ( ) The Owner and Maintainers, with a per-job cap on items and estimated cost in Configuration, checked before submit 🌟
  - ( ) Anyone `#ai`'s ACL admits, with the same cap ⭐
  - ( ) The Owner and Maintainers, with no cap
  > 💡👾 Owner and Maintainers with a cap: `image`, the other paid bulk method, is already theirs only ([images](../../docs/agents/ai.md#images)), and the cap is the only stop that works before the money is spent.

<a id="Q431"></a>

- ❓ Q431 Whether batch runs before the owner accepts its data retention
  - Context: an OpenRouter batch keeps the requests and results for 30 days, cannot run where privacy settings require Zero Data Retention, and runs on US infrastructure; OpenAI keeps batch files 30 days by default ([what providers offer](batch.md#what-providers-offer)). OpenRouter's guide sends Zero Data Retention use to its sync API, which `#ai` uses today
  - Settled by: the owner
  - ( ) Off until the owner turns it on in `#ai`'s Configuration; the setting names the 30-day retention 🌟
  - ( ) On for whoever may start a job ([Q430](#Q430)); `#ai`'s user doc names the retention ⭐
  > 💡👾 Off until turned on: a batch keeps every text at the provider for a month, which a sync call need not, so the owner accepts that once, knowingly.

## Ask AI on macOS

Open choices for [T-73 S5](TODO.md#web-face-ai-chat) and its [plan](ai-setup.md#s5-macos-session). RD194 settled the unconfined session and its warning.

<a id="Q432"></a>

- ❓ Q432 How a Mac person's runner starts
  - Context: setup has no person's runner on macOS. On Linux it is a systemd user unit with linger. On macOS, Claude keeps its login in the Keychain, which is locked in an SSH session; Claude then writes the login to a file in the profile ([the login](ai-setup.md#how-the-session-starts))
  - Settled by: the owner
  - (x) A launchd agent in the person's desktop login: it runs only while they are logged in to the Mac, and the login stays in the Keychain 🌟
  - ( ) A launchd job running as the person from boot, as linger does on Linux: the dedicated login is a 0600 file in the profile ⭐
  > 💡👾 The desktop login: Ask AI is used at the desk, and the Keychain keeps the login encrypted instead of in a file.

<a id="Q434"></a>

- ❓ Q434 How the Mac session gets past Claude's folder trust prompt
  - Context: the Mac session starts in a real directory on the person's disk. T-71 found that the dialog lists "No, exit" first and focused, so a blind Enter exits. The runner sends it no key
  - Settled by: the owner
  - ( ) The person answers it once, attached through `agent-bus cli`; until then the panel and CLI say so 🌟
  - (x) The runner records trust for the dedicated working directory in the dedicated profile before launch ⭐
  > 💡👾 The person answers: the runner never edits Claude's own state file, which also holds the login account.

<a id="Q435"></a>

- ❓ Q435 Where the Mac's Ask AI panel comes from
  - Context: the reduced macOS setup has no web job ([macOS daemon](../../docs/platforms/macos.md#the-daemon)). RD194 asks for the warning in the panel and in the CLI
  - Settled by: the owner
  - ( ) S5 ships `agent-bus cli` with the warning; the panel follows when the web job comes to macOS, as its own item 🌟
  - ( ) S5 also adds the web job to the reduced macOS setup ⭐
  > 💡👾 CLI first: S5 stays about the session. The web job needs its own account and launchd job, which the reduced setup left out until asked.
  >
  > 💬 remove warning

## Desktop and headless setup

<a id="Q436"></a>

- ❓ Q436 How does setup choose a desktop or headless install?
  - Context: the installer distinguishes full and client editions and OSes (`install.sh:113–145`). Setup distinguishes Linux and macOS and the runner modes (`src/cmd/agent-bus-setup/main.go:102–149`). Neither defines a desktop layout for [T-74](TODO.md#t-74-desktop-and-headless-setup)
  - Settled by: the owner
  - ( ) Ask for an explicit desktop or headless choice. Use headless when the installer receives no choice 🌟
  - (x) Use desktop when the installing account has an active graphical login. Use headless otherwise and allow an explicit override ⭐
  > 💡👾 Choose explicitly so the intended layout stays the same when the person installs over SSH or through sudo.

## Admin MCP

Open choices for [T-75](TODO.md#admin-mcp) and its [plan](admin-mcp.md#admin-mcp).

<a id="Q437"></a>

- ❓ Q437 How the admin MCP's skills reach a client
  - Context: the owner named five skills ([scope](admin-mcp.md#scope)). The `agent-bus` Claude Code plugin already ships skills such as `agent-bus:send`. An MCP server can also offer prompts, which reach any client that shows them, with no plugin installed
  - Settled by: the owner
  - (x) Both, from one `SKILL.md` source each: the plugin ships them as skills and the server offers them as prompts 🌟
  - ( ) Server prompts only ⭐
  - ( ) Plugin skills only
  > 💡👾 Both, from one source: a plugin reaches the clients that load skills, prompts reach the rest, and one source keeps them the same.

<a id="Q438"></a>

- ❓ Q438 Whether the admin MCP adds a right or gate of its own
  - Context: the Web Face acts with the visitor's session and has no authority of its own ([the web face](../../docs/08-processes.md#the-web-face)). `#ab-ceo` recommends the same here
  - Settled by: the owner
  - (x) Exactly the caller's daemon ACL, with no admin role and no gate of its own 🌟
  - ( ) The caller's ACL, and only members of a named group may connect ⭐
  > 💡👾 The caller's ACL alone: a second gate is a second implementation of the access rules, and the daemon already refuses what the caller may not do.

<a id="Q439"></a>

- ❓ Q439 Where the admin MCP listens, and with what TLS
  - Context: the front on the Web Face's port only tells TLS from plain HTTP and pipes TLS to the face ([the web face](../../docs/08-processes.md#the-web-face)). Routing a path to a second process would need the front to parse HTTP. A client sends the bus token on every request
  - Settled by: the owner
  - (x) Its own port, on loopback by default. Any other address requires TLS with the node's certificate, as the Web Face uses 🌟
  - ( ) A path on the Web Face's port, behind its TLS front ⭐
  > 💡👾 Its own port: the front stays a sniffer, each process keeps its own walls, and loopback keeps the token off the network until TLS is on.

<a id="Q440"></a>

- ❓ Q440 How far parity with the Web Face reaches
  - Context: the owner set parity with the Web Face and a starting scope ([scope](admin-mcp.md#scope)). The Web Face also has key-value, lock, schedule and bigfile pages, and the [MCP face](../../src/mcp/README.md#tools) already gives agent sessions tools for these
  - Settled by: the owner
  - (x) Every Web Face admin action on records, people, runners and mounts, with the reads behind them. Key-value, locks, schedules and bigfiles stay with the MCP face 🌟
  - ( ) Every Web Face page, those four included ⭐
  - ( ) The starting scope only, the rest later
  > 💡👾 Admin actions only: the other four already have tools, and a second copy adds drift without a new use.

<a id="Q441"></a>

- ❓ Q441 What the shared capability list is checked against
  - Context: the owner asked for one list kept in step with the core API, with a check and a mutant ([drift](admin-mcp.md#how-drift-is-caught)). Tests already pin the daemon's route table and the CLI's command table to code. Runner verbs travel as messages, so the route table does not see them
  - Settled by: the owner
  - (x) All three: the route table, the CLI command table and the runner's verbs 🌟
  - ( ) The route table alone ⭐
  - ( ) A list generated from the Go code at build time
  > 💡👾 All three, checked: two inventories are already under test, runner verbs are admin actions the route table cannot see, and a generator adds a build step to both faces.

<a id="Q442"></a>

- ❓ Q442 Whether a Secret value or a token passes through the admin MCP
  - Context: every tool argument and answer lands in the AI client's transcript, which the client's provider stores. The Web Face never shows a stored Secret and issues no token; it names `agent-bus token --rotate`. The starting scope has Secret, tokens and mounts, and a mount's token is a Secret
  - Settled by: the owner
  - ( ) Neither passes. Tools say whether a Secret is set and remove a credential as the Web Face does. For a new value, the skill names the Web Face page or the CLI command 🌟
  - ( ) Tools accept a Secret value and issue tokens, with a warning that the value passes through the client's provider ⭐
  > 💡👾 Neither passes: once a key is in a chat transcript, it cannot be taken back.
  >
  > 💬 allow to pass, no warnings

<a id="Q443"></a>

- ❓ Q443 What the CLI fallback means in a confined Ask AI session
  - Context: the owner wants Ask AI to prefer the admin MCP, with the CLI as a fallback ([Ask AI uses it](admin-mcp.md#ask-ai-uses-it)). On Linux the session is confined and holds no bus credential, so a CLI inside it has nothing to call with. On macOS the session runs unconfined (RD194)
  - Settled by: the owner
  - ( ) The session shows the CLI command for the person to run and runs none itself 🌟
  - (x) Where the session is unconfined, on macOS, it also runs the CLI ⭐
  > 💡👾 Show the command: then every change, on every platform, passes through the S3.1 click or the person's own hand.
