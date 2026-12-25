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

Outside sign-in comes first. Its OAuth2 part is already planned in [R1.2](../R1.2/oauth-login.md#sign-in-with-an-outside-provider); this page adds the common layer around it.

## The common layer

The layer speaks OpenID Connect (OIDC), the standard for "who signed in" on top of OAuth2. Every way in ends with the same answer: which provider, that provider's stable ID for the person, and their name and mail.

| Source | How it fits |
|---|---|
| Google, a company sign-in, Clerk | plain OIDC: the same code, different settings ([Clerk as a provider](https://clerk.com/docs/guides/configure/auth-strategies/oauth/single-sign-on)) |
| GitHub | OAuth2 only: GitHub [does not issue ID tokens for users](https://docs.github.com/en/apps/github-authentication-discovery-endpoints), so a small adapter asks its API who signed in |
| LDAP and AD | not OAuth2: its own adapter, by the [LDAP design](ldap-ad.md#one-source-not-two) |

- **New people:** someone in the connected LDAP directory appears on the bus by themselves; for the other providers an administrator's rule decides [who gets in](../R1.2/oauth-login.md#who-gets-in).
- **For the reverse direction,** offer OIDC first. An LDAP server is worth building only for a named program that can use nothing else.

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
- **The check must also stop the token.** Bus tokens [never expire](../../docs/02-access.md#token-lifetime), so refusing a new sign-in alone leaves the old token working. The existing [inactive User](../../docs/01-identity-and-authority.md#user-states) state refuses all the person's tokens, and an administrator can undo it.
- **The person is turned off at once; their services keep running until handed over.** Owner, 2026-12-25, "for now". This is new work: today an [inactive User](../../docs/01-identity-and-authority.md#user-states) makes every record they own inactive too, so services others rely on would stop.
- **Handing over means replacing one person with another.** A transfer already [keeps the service's tokens working](../../docs/01-identity-and-authority.md#ownership), but it moves one record at a time. Moving everything a person owns in one step is part of this work. Personal records and groups named after the person need their own rule.
- **An unanswered check is not a "left" answer:** a directory that is down must not lock everybody out.
- **Where a daily check is possible:** LDAP can be asked about anyone. OIDC has no standard question "is this person still active", so each provider needs its own silent way; where there is none, an administrator turns the person off.

## Not yet decided

- Whether outside groups become bus groups.
- The order. The owner agreed on 2026-12-25 to outside sign-in in R1.2, then the bus as a sign-in system, then LDAP with the daily check and handover. The reason above, given right after, speaks for the bus as a sign-in system first; not confirmed.
- Whether these programs must still work without the bus, and what sign-in they have then.
- Who owns a group that comes from LDAP, and what happens to the groups of a person who left: an inactive owner makes them inactive too. Proposed: the daemon Owner owns LDAP groups and only LDAP changes their members; a leaver's groups keep working until handed over, as services do.
