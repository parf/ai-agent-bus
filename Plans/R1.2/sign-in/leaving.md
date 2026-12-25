# When a person leaves

📌 **TL;DR:** The person is not banned; their sign-in is closed. They cannot come in anywhere, and everything they set up keeps working until a colleague takes it over.
For people from an outside system the bus notices this by itself, once a day. Part of [one sign-in](README.md#one-sign-in-for-everything); planned for R1.2, not built.

## Why

People set up agents and services, and others come to depend on them. Today the only way to stop a person is to make them inactive, and that [stops every record they own](../../../docs/01-identity-and-authority.md#user-states) as well.

## Closed sign-in

Owner, 2026-12-25: do not ban the person, just close their way in, "so that everything that exists keeps working but they cannot come in". It is a new state between the two the bus has.

| | Active | Sign-in closed (new) | Inactive (today's ban) |
|---|---|---|---|
| The person comes in | yes | no | no |
| Their agents, services and groups work | yes | yes | no |

- **Who sets it:** the daily check or an administrator; an administrator can undo it.
- **What it refuses, proposed:** the web page, SSH, keys, sign-in to every connected program, and the person's own bus token. That token [never expires](../../../docs/02-access.md#token-lifetime), so left alone it would remain a way in. They also can no longer ask for their agents' tokens.
- **What it cannot stop:** an agent's token the person copied earlier, since the agent goes on working. Whoever takes the agent over rotates it [twice](../../../docs/02-access.md#token-lifetime), because one rotation keeps the previous token valid.

## The daily check

- **Who is checked:** only people who came from an outside system, once a day, whether they are still active there. The bus is a secondary system, so an instant reaction is not needed.
- **Nobody is asked anything.** There is [no forced sign-in, ever](through-the-bus.md#staying-signed-in).
- **Silence is not "left":** a directory that is down must not lock everybody out.

| Where the person came from | How the bus can ask |
|---|---|
| LDAP | About anyone, at any time |
| Google, a company sign-in, Clerk, GitHub | OIDC has no standard question "is this person still active", so each needs its own silent way; where there is none, an administrator closes the sign-in |

## Handing over

- **One person is replaced by another.** A transfer already [keeps the service's tokens working](../../../docs/01-identity-and-authority.md#ownership), but moves one record at a time. This work adds moving everything a person owns in one step.
- **The administrator sees what is left:** which people with a closed sign-in still own something, and what.

## Not yet decided

- **Scripts on a personal token.** A script may run on the person's own token, not an agent's. Refusing that token stops the script; keeping it leaves the person a way in. Proposed: refuse it, and show the administrator beforehand that the token was used lately. Permanent work belongs on an agent's token.
- **Personal records and groups named after the person** cannot be transferred today and need their own rule.
