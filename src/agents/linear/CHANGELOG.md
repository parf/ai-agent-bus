# Linear changelog

## 1.0.4

Adds and removes single labels, and on request refuses an update when the issue changed since it was read.

## 1.0.3

Priority and parent on create and update; thread replies, comment edits, issue relations and links. get shows them.

## 1.0.2

Declares its extra asks in agent.json; callers send it only those.

## 1.0.1

Adds workspace-checked, paginated Linear reads and team-scoped writes. Reports a rate limit, an unknown issue, and an uncertain write outcome explicitly.

## 1.0.0 — 2026-12-03

- Read and search issues and comments, with paginated teams, statuses, labels, projects and users.
- Create, update and comment through the existing write role and the configured team list.
- Verify the instance's workspace before sending operations to Linear.
