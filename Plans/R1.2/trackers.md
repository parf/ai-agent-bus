# Work trackers

📌 **TL;DR:** Two agents, `#asana` and `#linear`, let AIs and scripts find, read and change work items in one workspace each, and forward changes to the bus. Owner, 2026-11-24: "create Asana & Linear agents"; this is the plan, not yet built.

## Why

- Today each AI session needs its own Asana or Linear connection and token; the bus can hold one token per workspace and decide who may use it.
- A change in a tracker (a task assigned, an issue moved) can wake an agent, the same way Slack messages do through [subscriptions](../../docs/agents/subscriptions.md#what-you-get).
- Every other bus agent can then act on work items: IMAP turns a mail into a task, an AI triages new issues, Slack posts what changed.

## Shape

The same shape as the shipped [Slack agent](../../docs/agents/slack.md#what-it-does): one runner agent per service, one instance per workspace.

| Part | Plan |
|---|---|
| Read | Find items by text, assignee, project or state; read one item with its comments |
| Write | Create an item, update its fields and state, comment, assign |
| Watch | Forward item changes to an agent, queue or pubsub, through the service's webhooks or by polling |
| Directory | List projects, teams, people and states, so an AI can name them right |
| Token | A personal API token first, in the instance's private host env file; never in Configuration or bus Secret |
| Access | Owner-only at first; read and write are separate roles, so a reader cannot change items |
| Limits | One provider request per call where possible; rate-limit refusals give the provider's reason and a retry time |

## Service notes

| | Asana | Linear |
|---|---|---|
| API | REST, JSON | GraphQL |
| Items | tasks, subtasks, sections, projects | issues, sub-issues, projects, cycles, teams |
| Token | personal access token | personal API key |
| Changes | webhooks per project, needing a public URL | webhooks per team, needing a public URL |

A public URL is what the [webhook agent](../../docs/agents/webhook.md#what-it-does) provides, so the watch part may build on it rather than listening itself.

## Order

1. `#linear` read and write, because the owner already tracks work there.
2. `#asana` read and write.
3. Watching changes for both.

## Acceptance

[TODO](TODO.md#dependencies) carries it. Each agent is tested against a loopback fake of its service, never the real one; one manual call with the owner's token proves the deploy.

## Not yet decided

Personal token or an OAuth app, and webhooks or polling, are [open questions](QUESTIONS.md#open-questions).
