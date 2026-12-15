# Read-only service secrets

📌 **TL;DR:** Let people read a record's Secret and Configuration without being able to change them, through one universal access level for every kind. Before it, reading needed Owner or Maintainer authority, which also grants writing. Built 2026-12-14 as the reserved [ACL role `secrets`](../../docs/02-access.md#acl); read logging stays open.

## The gap

History: the gap as it stood before SSR1 (2026-12-05); the current rule is [the ACL role `secrets`](../../docs/02-access.md#acl).

- **Then:** a service's Secret and Configuration were read by its Owner and Maintainers only; the allow list opened the card, not these values ([private values](../../docs/constitution.md#-private-values)).
- **So:** a person who only needed a key, for a script or a tool, had to be made a Maintainer, which also let them change or remove the record.
- **Wanted:** a read-only reader of a service's Secret and Configuration. Writing stays with the Owner and Maintainers.

## Direction

- **One universal access level, not a services-only rule.** The [constitution](../../docs/constitution.md#-private-values) keeps one simple set of rules for every kind, with no exceptions (owner, 2026-12-05). So the answer is a new level, a reader of private values, granted the same way on any record that holds them: service, agent or group.
- **It sits between the allow list and Maintainer:** it reads Secret and Configuration and changes nothing.
- **Agents stay safe without an exception:** the allow list still means use only, so an agent's callers do not get its keys; an Owner who grants the reader level does so on purpose.
- **The allow list stays use-only.** The owner first asked for "ACL reads the secret", then kept the [private-value rule](../../docs/constitution.md#-private-values) as is (2026-12-05).
- **Owner's leading idea (2026-12-05):** a system role `secrets`, built like the existing system groups such as `@administrators`: "simple, and everything is already there". Its members read private values and change nothing. Scope (owner, 2026-12-05): only on records whose Owner or a Maintainer put it in the ACL; a record that does not list it gives its members nothing. The allow list stays the one place that says who reaches a record; the role only adds reading of private values to an ACL entry.
- **Granted as an ACL role (owner, 2026-12-14):** the usual [allow-list role](../../docs/02-access.md#acl) syntax, `user(secrets)` or `@group(secrets)`, on the record's own ACL. Groups may hold it. It works on every kind that holds private values: 👾 agent, 📡 service and 👥 group. Unlike application roles, this label is reserved by AgentBus and grants a position: read-only access to the record's Configuration and Secret, never a write.
- **Still open:** whether reads are logged ([Q73](QUESTIONS.md)).

## Reload agents when their secrets change

Proposal, owner 2026-12-05. A script sees a changed Secret on its next read. A running agent that receives it on startup picks it up after a reload. Have the runner reload that agent when a Secret it uses changes.

- Compare the authorized `secret_sha` with the digest last applied to each consuming agent. On a change, reuse the runner's reload path for the affected agent. Keep the existing private-value rule and read as the identity that already consumes the Secret.
- Acceptance: rotate a fixture Secret and observe its consumer reload once and use the new value. The same digest and changes to an unused Secret leave it running. A runner that loses read access gains neither the bytes nor the digest.
