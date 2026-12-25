# Hermes on the bus

📌 **TL;DR:**
- **Problem:** Hermes Agent and your bus agents cannot use each other. Hermes has its own chats, memory, skills and tools; the bus has your coding sessions and services.
- **Outcome:** you ask Hermes something in its chat and it asks a session or a service on your bus. A session sends a task to `#hermes/<name>` and gets the answer back.
- **How:** two ordinary connections and no new layer. Hermes loads the bus tools as an MCP server; one bundled agent passes tasks, not single tool calls, to Hermes' own HTTP API.
- **Status:** plan, no code. [Task](TODO.md#hermes), [open questions](QUESTIONS.md#hermes-on-the-bus).

This is the Hermes part of [agent runtimes](services.md#agent-runtimes), which owns the general rules: a runtime is one principal, its chats stay its own, and it is a peer rather than a tool.

## What you get

- **From Hermes to your bus:** Hermes finds the agents it may call, asks them and reads their answers.
- **From your bus to Hermes:** any allowed agent or session gives Hermes a task, sees how it ended and can stop it.
- **Your rules on both sides:** the bus decides who may talk to Hermes, and Hermes decides what Hermes may do.
- **No patched Hermes:** a normal installation, nothing of ours inside it.

## How it fits together

```mermaid
flowchart LR
    S["your sessions<br/>and services"] <--> B(["agent bus"])
    B -->|"task"| A["#hermes/name<br/>bundled agent"]
    A -->|"Hermes HTTP API"| H["Hermes"]
    H -->|"bus tools over MCP"| B
```

| Direction | What does it | New code |
|---|---|---|
| Hermes calls the bus | the [MCP face](../../src/mcp/README.md#loading-it), started by Hermes with the name and token of an agent registered for it | none in the bus; [see below](#the-mcp-face-it-needs) |
| the bus calls Hermes | `#hermes/<name>`, an ordinary instance; its Configuration names the Hermes profile and the conversation, its Secret holds that profile's API key | one bundled agent |

**One instance is one conversation**, as in [agent runtimes](services.md#agent-runtimes): `#hermes/ops@srv1` and `#hermes/me@srv1` may use the same profile and answer in different chats. A second profile is also just another instance. That the API can aim a run at a chosen conversation is checked in step 1.

### The MCP face it needs

Hermes starts the face as a local program, `agent-bus-ts mcp`, which needs bun and the client next to Hermes, in its container too ([№Q485](QUESTIONS.md#Q485)). [GO.1](TODO.md#go-only-client) takes bun off the client path, and the Go client has no command that starts an MCP face on its own. So one of two is needed, and step 2 names which:

- before GO.1: the container carries bun and the TypeScript client;
- after GO.1: the Go client offers the face as a command of its own. Any program that loads the face by hand, such as Codex with its `config.toml`, needs the same.

## What Hermes already offers

Read in the Hermes source at `5436459f` and in its [integration guide](https://hermesagent.com/docs/developer-guide/programmatic-integration), 2026-12-25. **Nothing has been run yet**: step 1 checks each line against a running Hermes. None of them has to be true before step 1; the last one only explains why the first version sends tasks.

- **Runs:** its API server starts a task and returns an ID at once. The caller can then read the state, follow events, answer an approval, add guidance, stop the run or withdraw a queued one.
- **Capabilities:** it reports its features in a machine-readable form, so the agent can check them instead of guessing from a version.
- **Tools:** it loads MCP servers as local programs or over HTTP.
- **Single tools are the gap:**
  - `ctx.dispatch_tool` runs the tool's handler without the `approvals.tools` rules (`tools/registry.py`, `dispatch`). Hermes' plugin guide says that approvals are wired up there; the code we read does not show it.
  - `ctx.call_tool` is the checked way, but works only inside a live Hermes tool call (`tools/calls.py`, `call_nested_tool`).

## Rules

- **A name of its own.** Hermes gets its own agent name with few grants, never its owner's: everybody who can write in its chats acts with that name.
- **Closed at first.** The ACL of `#hermes/<name>` lists the allowed names one by one, never `@owner`. The daemon applies it; the agent does not look at who is calling.
- **No loops.** Hermes' own bus name is never on that list, so a task from Hermes straight back to Hermes is refused by the daemon. A loop through a third agent stays the caller's business, as for [every runtime](services.md#agent-runtimes); the limits below keep it from growing without end.
- **A task is not an approval.** Approving is a name of its own, `#hermes-approve/<name>`, with an ACL that admits only the people or sessions that may approve. When a run waits for an approval, the sender is told so and gets the run ID; the answer goes to the second name, for that run alone. Nobody answers in time: the run is stopped. Without that second instance every run that asks for an approval is stopped at once and says so.
- **Stopping needs the run ID**, which only the sender gets.
- **An unknown result is never repeated.** After a lost connection the agent looks up the run by its ID. If Hermes does not know how it ended, the sender gets "unknown", not a second run.
- **Limits.** A bounded number of runs at a time and a time limit for each. What does not fit waits in the inbox.
- **Little in the logs:** run ID, sender, state and duration; no prompts, answers or keys.
- **Text is text.** What Hermes sends is information for the reader, never an instruction with rights.

## Not in the first version

| Left out | Why |
|---|---|
| calling single Hermes tools | no checked way in from outside, see above; asked upstream first |
| a Python plugin inside Hermes | the HTTP API covers tasks, state, events and stopping |
| a common layer for all runtimes | records, access lists and private values already do this; after [OpenClaw](services.md#agent-runtimes) works too, shared code can be taken out of two real agents |
| copying events both ways | the sender gets progress of its own run; a general event stream has no user yet |
| memory, skills and screens of Hermes | they stay in Hermes |

## Steps

| | Step | Result |
|---|---|---|
| 1 | A Hermes of its own in a sandbox, with an own profile and a spending limit | version, capabilities, API routes and the choice of conversation are written down here |
| 2 | Hermes calls the bus | by configuration alone, with the [face it needs](#the-mcp-face-it-needs) chosen |
| 3 | `#hermes/<name>` runs a task | answer, failure, time limit, stop; a run that asks for an approval is stopped |
| 4 | `#hermes-approve/<name>` | approvals from its own list of names |
| 5 | User page and catalogue entry | a new user connects both directions with it |

Steps 2 and 3 do not depend on each other. Each one is useful alone.

## Where this came from

The owner's proposal "Hermes ↔ AI-Agent-Bus Bridge v0.1" of 2026-12-25 is the first version of this file in Git, under the name `hermes-bridge.md`. It was written without our source. Kept from it: both directions, no Hermes fork, run IDs, no blind retry, loop limits and closed access. Changed: its Go bridge interface, Python plugin, second MCP server and separate policy file are gone, because the bus or Hermes already does their work.
