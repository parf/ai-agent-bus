# One sign-in layer

📌 **TL;DR:** The bus gets one common sign-in layer instead of separate code for each outside system. Google, a company sign-in, Clerk, GitHub and LDAP plug into it, and later the bus can offer the same kind of sign-in to other programs.
Idea only, not scheduled. Owner, 2026-12-25: a single authorization layer is "the right, good idea, we must not lose it".

## Why

Owner, 2026-12-25: many programs already work on the bus, and each repeats its own system of users and groups. They are clients of the bus anyway, so that system goes away and the bus's is the only one.

| Program | Users and groups on 2026-12-25 |
|---|---|
| [mdhouse](https://github.com/parf/mdhouse/blob/main/doc/access.md) | its own: local passwords, a GitHub sign-in for teams, groups and project grants |
| [memex](https://github.com/parf/memex/blob/main/Plans/mvp/Access.md) | its own tokens and groups; its later plan is to take users and groups from mdhouse |
| [TaskTrail](https://github.com/parf/tasktrail) | none yet |

**Proposed split:** the bus holds who the people are, their groups and their sign-in. Each program keeps only its own grants, such as who may write in a project, given to the bus's people and groups.

## Two directions

| Direction | Who proves the person | What it gives |
|---|---|---|
| **Outside sign-in:** people enter the bus through another system | the outside system | a person uses the account they already have; the bus still decides what they may do |
| **The bus as a sign-in system:** other programs let people in through the bus | the bus | people and groups are kept in one place |

Both are built [at the same time](#order-of-work). The OAuth2 part of outside sign-in is already planned in [R1.2](../R1.2/oauth-login.md#sign-in-with-an-outside-provider); this page adds the common layer around it.

## The common layer

The layer speaks OpenID Connect (OIDC), the standard for "who signed in" on top of OAuth2. Every way in ends with the same answer: which provider, that provider's stable ID for the person, and their name and mail.

| Source | How it fits |
|---|---|
| Google, a company sign-in, Clerk | plain OIDC: the same code, different settings ([Clerk as a provider](https://clerk.com/docs/guides/configure/auth-strategies/oauth/single-sign-on)) |
| GitHub | OAuth2 only: GitHub [does not issue ID tokens for users](https://docs.github.com/en/apps/github-authentication-discovery-endpoints), so a small adapter asks its API who signed in |
| LDAP and AD | not OAuth2: its own adapter, by the [LDAP design](ldap-ad.md#one-source-not-two) |

- **New people:** someone in the connected LDAP directory appears on the bus by themselves; for the other providers an administrator's rule decides [who gets in](../R1.2/oauth-login.md#who-gets-in).
- **For the reverse direction,** offer OIDC first. An LDAP server is worth building only for a named program that can use nothing else.

## Groups from LDAP

Owner, 2026-12-25: an LDAP group creates its mirror on the bus by itself. It is the same group in both places, and on the bus it can carry additional, bus-only access settings.

| Part of the group | Where it comes from |
|---|---|
| Name and the people from LDAP | LDAP, copied by itself; not edited on the bus |
| [Maintainers](../../docs/01-identity-and-authority.md#record-authority), extra members, the places the group gives access to | the bus; an update from LDAP never touches them |
| Owner | the daemon Owner |

Example: LDAP has `developers`, so `@developers` appears on the bus with the same people. An administrator makes the head of development its Maintainer, who can then manage the bus part without rights in LDAP, for example add a contractor who is not in LDAP.

Proposed details:

- **Only chosen groups:** an administrator says which LDAP groups are mirrored, since a company directory may hold hundreds.
- **A taken name:** a mirror never takes over a bus group that already has its name; the administrator is told.
- **A group deleted in LDAP:** its mirror loses the LDAP people and keeps the bus part.

## The bus as a sign-in system

The mirror of outside sign-in, approved by the owner on 2026-12-25.

| Outside sign-in | The bus as a sign-in system |
|---|---|
| An administrator adds a provider to the bus | An administrator adds a program to the bus, for example Grafana |
| The provider tells the bus who signed in | The bus tells the program who signed in |
| A rule decides who gets into the bus | The program's [access list](../../docs/02-access.md#acl) decides who gets into the program |

- **No new rights system:** the program is a [service](../../docs/03-records-service.md#what-a-service-is) record, and the same people and groups are allowed or refused.
- **Only chosen groups are told:** a program learns the person's name and mail, and of their groups only those an administrator marked for that program. Owner, 2026-12-25.
- **Both directions together:** a person signs in through Google or GitHub, and the programs know only the bus.

How a person proves who they are:

| Way | When |
|---|---|
| **The bus token they already hold** | Works today for the [Web Face](../../docs/05-discovery.md#signing-in). The person gets it with `agent-bus token`, over SSH with a key an administrator added, or from an administrator. A program never sees the token |
| **An outside provider** | With outside sign-in |
| **Passkey** | Later, for people with neither at hand |
| Password | Never: the bus has none and gets none |

## People who left

- **No forced sign-in, ever.** Owner, 2026-12-25: people set up their services, and those must not stop working while the person is with the company; "for us this is critical". A sign-in has no end date, and every check runs without the person.
- **Daily check, proposed by the owner:** only Users that came from an outside system are checked once a day, whether they are still active there. The bus is a secondary system, so an instant reaction is not needed.
- **Sign-in is closed, the person is not banned.** Owner, 2026-12-25: add a way to close a person's sign-in so that everything that exists keeps working but they cannot come in. The daily check uses it, and an administrator can set or undo it by hand. This is a new state between active and [inactive](../../docs/01-identity-and-authority.md#user-states), which stays for a real ban.

| | Active | Sign-in closed (new) | Inactive (today's ban) |
|---|---|---|---|
| The person comes in | yes | no | no |
| Their agents, services and groups work | yes | yes | no |

- **What "closed" refuses, proposed:** bus tokens [never expire](../../docs/02-access.md#token-lifetime) and the person's own token is a way in, so it is refused too, with their web sessions, SSH and keys. It also takes away asking for their agents' tokens.
- **What it cannot stop:** an agent's token the person copied earlier still works, because the agent does. Whoever takes the agent over rotates it, [twice](../../docs/02-access.md#token-lifetime), because one rotation keeps the previous token valid.
- **Handing over means replacing one person with another.** A transfer already [keeps the service's tokens working](../../docs/01-identity-and-authority.md#ownership), but it moves one record at a time. Moving everything a person owns in one step is part of this work. Personal records and groups named after the person need their own rule.
- **An unanswered check is not a "left" answer:** a directory that is down must not lock everybody out.
- **Where a daily check is possible:** LDAP can be asked about anyone. OIDC has no standard question "is this person still active", so each provider needs its own silent way; where there is none, an administrator closes the sign-in.

## Order of work

Owner, 2026-12-25: everything may go in parallel, by different teams, in any order. The main thing is the OIDC system that lets people sign in through the bus.

| Part | Proposed team | Waits for |
|---|---|---|
| **Sign-in through the bus (OIDC), the main part** | the bus | nothing: the token sign-in exists |
| Google, a company sign-in, Clerk, GitHub | the bus | nothing; mdhouse already has a GitHub sign-in to learn from |
| LDAP, its groups, the daily check, closed sign-in | the bus | nothing |
| mdhouse, memex and TaskTrail move to the bus's users and groups | each program's own | the agreed form of the main part, not its finished code |

## Not yet decided

- A script or service that runs on the person's own token, not an agent's: refusing that token when sign-in is closed stops it, and keeping the token leaves the person a way in.
- Which release takes the layer. Outside sign-in is in R1.2; the rest has none.
- Whether these programs must still work without the bus, and what sign-in they have then.
