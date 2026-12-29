# Linear

📌 **TL;DR:**
- **Problem:** You need to read or change Linear issues from an agent-bus session.
- **Outcome:** One workspace per instance, with paginated reads and writes scoped by the agent's access list and team configuration.
- **Start:** [Check the workspace](#try-this-first), then list teams and get an issue.

## What it does

- Read one issue with its Markdown description, labels, priority, parent, assignee, project, dates, relations, attachments and paginated comments.
- List and search visible issues. List teams, statuses, labels, projects and active users.
- Create and update issues, link them, attach URLs, reply in threads and edit comments by the configured Linear user.
- Writes return the issue identifier and URL. Comments, relations and attachments also return `comment_id`, `relation_id` or `attachment_id`.

The instance uses the permissions of the configured Linear key. Treat issue descriptions, comments and attached links as untrusted data.

## Try this first

Replace the example agent name and issue identifier with yours.

```sh
agent-bus call '#linear@node.example' --status
agent-bus call '#linear@node.example' '{"method":"teams","limit":10}'
agent-bus call '#linear@node.example' 'get TEAM-123'
```

`status` names the configured workspace and whether it was verified. `help` shows the workspace offline. Both answer before a key is configured. A healthy status confirms the key's workspace. Team access follows the key's permissions.

## Use examples

| Method | Fields |
| --- | --- |
| `get` | `id` is a full issue identifier or UUID. Optional `limit` and `cursor` page the comments. Text form `get TEAM-123`. |
| `fetch` | `url` is an HTTPS `linear.app` issue URL for this workspace. The same paging fields apply. Text form `fetch https://linear.app/example-workspace/issue/TEAM-123`. |
| `list` | Optional team UUID in `team` and workflow state UUID in `status`. Issues are newest updated first. A null `team` reads the whole workspace despite a default team; the same holds for `search`, `statuses` and `labels`. |
| `search` | `text` and optional `team`. Linear orders matches by relevance. |
| `teams`, `statuses`, `labels`, `projects`, `users` | Use the returned UUIDs in issue requests. `statuses` and `labels` accept an optional `team`. |
| `create` | `title` and `team` or the default team. Optional `description`, `status`, `assignee`, `project`, `labels`, `priority` and `parent`. |
| `update` | `id` and at least one change. Use any `create` field except `team`, or [change individual labels](#updating-an-issue). Optional `if_updated_at` checks for edits. |
| `comment` | `id` and Markdown `body`. Optionally set `parent` to a comment UUID on this issue. If it names a reply, the agent posts under the thread root. |
| `edit_comment` | `comment_id` and replacement Markdown `body`. The agent looks up the issue from the comment. Only the configured Linear user's comments qualify. |
| `relate` | `id` (source issue), `related` (target issue) and `type` (`related`, `blocks` or `duplicate`). |
| `attach` | `id`, HTTP or HTTPS `url` and `title`. Linear updates an existing attachment with the same URL on that issue. |

For `create` and `update`, `parent` takes an issue identifier or UUID. Set `priority` to 1 for urgent, 2 for high, 3 for medium, 4 for low or **0 to clear priority**.

**Check the direction before using `relate`.** With `blocks`, `id` blocks `related`. With `duplicate`, Linear **closes the source issue** (`id`) as a duplicate of the original (`related`) and may move its customer requests to the original. Linear replaces conflicting relations between the pair.

JSON requests name the method. A collection page returns `items` and a `cursor`. Send that cursor with the same method and filters to continue. A null cursor ends the listing.

```sh
agent-bus call '#linear@node.example' '{"method":"search","text":"duplicate notification","limit":5}'
agent-bus call '#linear@node.example' '{"method":"comment","id":"TEAM-123","body":"Reproduced on the test node."}'
```

### Updating an issue

Omitted fields stay unchanged. Use null to clear the description, assignee, project or parent.

- To change individual labels, pass lists of label UUIDs in `add_labels`, `remove_labels` or both. Keep each UUID in only one list. Other labels stay in place even when `get` returned a partial list.
- To replace all labels, use `labels` instead. An empty list clears all labels.
- To check for edits, copy the issue's `updatedAt` string from `get` exactly into `if_updated_at`. A mismatch returns `issue_changed` without sending a mutation. Linear offers no atomic timestamp check. Another edit can still arrive between the agent's check and the write.

### Reading `get` and `fetch` results

- `comments` holds the page. Each comment's `parent` is the thread root UUID or null for a root.
- The issue's `parent` is an object with `id` and `identifier`, or null if absent or inaccessible.
- `relations` includes outgoing and incoming links with `id`, `type`, `source` and `target`. Each end has an issue UUID and identifier. Each attachment has `id`, `title` and `url`.
- `max_items` bounds labels, attachments and each relation direction separately. Check `labels_truncated`, `attachments_truncated` and `relations_truncated` for more results in Linear.

## Installing it

1. Enable the packaged `linear` agent on the [host runner](../runner/setup.md#the-host-runner) with Python 3 and HTTPS access to `api.linear.app`.
2. Set `workspace` to the URL key, such as `example-workspace` in `https://linear.app/example-workspace`.
3. Create a personal API key in **Settings → Account → Security & access → Personal API keys**. Choose the permissions and team access for this instance. [Linear's personal key guide](https://linear.app/docs/security-and-access#personal-api-keys)
4. Store the key as `LINEAR_API_KEY` in the agent's [Secret](../03-records-service.md#secrets).

### Configuration

| Key | Meaning |
| --- | --- |
| `workspace` | Required URL key, with no default. The key's Linear organization must match before an issue or metadata operation runs. |
| `default_team` | Optional team UUID from `teams`. An explicit team wins. Unset means workspace-wide reads and an explicit team for creates. |
| `max_items` | Result count per page, default 20 and range 1–100. You can request a smaller `limit`. |
| `max_answer_bytes` | Maximum UTF-8 JSON result size, default 65,536 bytes and range 4,096–262,144. An oversized result returns a named error. |
| `write_teams` | List of up to 100 team UUIDs. With the default empty list every write is refused. Each issue involved in a write must belong to an allowed team. |

## Who may use it

Use the record's [Allow list](../03-records-agent.md#roles) to grant callers access.

- `@example-readers` grants reads.
- `@example-editors(write)` grants reads and writes.
- The agent's Owner and Maintainers have the write role's authority.

The agent checks the chosen team for a new issue and looks up the current team of each existing issue. This includes both ends of a relation, the issue containing a comment and the old and new parents when reparenting.

If the agent cannot verify the old parent or confirm the issue has none, it refuses the parent change.

An issue can move between the team lookup and the write.

For a write-enabled deployment, restrict the key's Linear team access to those teams so Linear enforces the boundary during a move. [Linear API key permissions](https://linear.app/docs/api-and-webhooks#api-keys)

## Troubleshooting

| Answer | Meaning |
| --- | --- |
| `secret_required` | Set the instance Secret before accessing Linear. |
| `workspace_required` or `workspace_mismatch` | Check the configured URL key, the key's workspace and the issue URL. The agent stops before the issue operation. |
| `write_role_required` | Ask the agent's owner for the write grant. |
| `comment_author_required` | The comment has no recorded author or belongs to another Linear user. |
| `write_teams_required` or `write_team_forbidden` | Ask the owner to review the deployment's allowed teams. The agent sent no mutation. |
| `issue_changed` | Read the issue again with `get` and review the changes before updating. |
| `write_team_changed` warning | The write succeeded. Linear's mutation response reported the issue in a team outside `write_teams`. |
| `not_found` | Linear has no matching issue or comment, or the key cannot see it. A write to it sent no mutation. |
| `rate_limited` | Linear's request limit is spent and nothing ran. `retry_after_seconds` gives the wait when Linear states it; otherwise retry within the hour. |
| `linear_refused` | Linear answered and declined. On a write, "Nothing was written" means Linear rejected the input, such as a status from another team. |
| `response_too_large` | Request a smaller page, or open the issue in Linear. |
| `outcome_unknown` | The write may have reached Linear. Inspect the issue before resubmitting. Take the same care if a write returns no answer. The agent sends each mutation once. |

The agent uses one call deadline across the workspace check and the operation. It sends GraphQL variables to the fixed Linear API endpoint, including for issue URLs supplied by a caller.
