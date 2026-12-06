# Read-only service secrets

📌 **TL;DR:** Let people read a service's Secret and Configuration without being able to change them. Today reading needs Owner or Maintainer authority, which also grants writing. Owner, 2026-12-05: to be thought through; no design yet.

## The gap

- **Today:** a service's Secret and Configuration are read by its Owner and Maintainers only; the allow list opens the card, not these values ([private values](../../docs/constitution.md#-private-values)).
- **So:** a person who only needs a key, for a script or a tool, must be made a Maintainer, which also lets them change or remove the record.
- **Wanted:** a read-only reader of a service's Secret and Configuration. Writing stays with the Owner and Maintainers.

## Limits to keep

- **Services only.** An agent's allow list means who may call it; its callers must never get its keys.
- **The allow list stays use-only.** The owner first asked for "ACL reads the secret", then kept the [private-value rule](../../docs/constitution.md#-private-values) as is (2026-12-05); a reader grant is a separate, explicit authority.
- **No mechanism chosen.** Options to weigh when designed: a reader list on the service record, a role in the grant model, or a scoped read token. Choose with the owner.
